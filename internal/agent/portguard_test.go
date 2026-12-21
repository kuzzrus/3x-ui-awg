package agent

import (
	"context"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/hostfw"
	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
)

// memFirewall stands in for nft, so that no test reads or changes the firewall of the machine it runs on.
type memFirewall struct {
	mu     sync.Mutex
	closed []portguard.Port
}

func (f *memFirewall) Apply(_ context.Context, ports []portguard.Port) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = slices.Clone(ports)
	return nil
}

func (f *memFirewall) Remove(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = nil
	return nil
}

func (f *memFirewall) Available() bool { return true }

func (f *memFirewall) Loaded(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.closed) > 0, nil
}

func (f *memFirewall) ports() []portguard.Port {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.closed)
}

// noOpener stands in for ufw.
type noOpener struct{}

func (noOpener) Open(context.Context, int) (func(), error) { return func() {}, nil }
func (noOpener) Sweep(context.Context)                     {}

func tcpPort(n int) portguard.Port { return portguard.Port{Number: n, Proto: portguard.TCP} }

func (s *serverFixture) nft() *memFirewall {
	fw, ok := s.server.guard.firewall.(*memFirewall)
	if !ok {
		s.t.Fatalf("the guard runs %T, want the fake that TestMain puts in", s.server.guard.firewall)
	}
	return fw
}

func (s *serverFixture) postPorts(path, body string) reply {
	s.t.Helper()
	return s.authed(http.MethodPost, path, []byte(body))
}

func (s *serverFixture) guardStatus(query string) agentproto.PortGuardStatus {
	s.t.Helper()
	return decode[agentproto.PortGuardStatus](s.t, s.authed(http.MethodGet, agentproto.PathPortGuard+query, nil), http.StatusOK)
}

func TestServerClosesPortsUnderALeaseAndKeepsThemOnceConfirmed(t *testing.T) {
	s := newServerFixture(t)
	want := []portguard.Port{tcpPort(8443)}

	st := decode[agentproto.PortGuardStatus](t, s.postPorts(agentproto.PathPortGuardApply, `{"ports":[{"port":8443,"proto":"tcp"}]}`), http.StatusOK)
	if !slices.Equal(st.Closed, want) || st.Pending == nil || len(st.Pending.Previous) != 0 {
		t.Fatalf("apply answered %+v, want 8443/tcp closed and a change that waits", st)
	}
	if left := st.Pending.RemainingMs; left < 100_000 || left > 120_000 {
		t.Errorf("remainingMs = %d, want most of the two minutes", left)
	}
	if got := s.nft().ports(); !slices.Equal(got, want) {
		t.Errorf("the firewall closes %v, want %v", got, want)
	}
	saved, err := s.state.PortGuard()
	if err != nil || !slices.Equal(saved.Closed, want) || saved.Pending == nil {
		t.Fatalf("the state folder holds %+v, %v, want the change and its lease", saved, err)
	}

	st = decode[agentproto.PortGuardStatus](t, s.postPorts(agentproto.PathPortGuardConfirm, ""), http.StatusOK)
	if st.Pending != nil || !slices.Equal(st.Closed, want) {
		t.Errorf("confirm answered %+v, want 8443/tcp closed and nothing waiting", st)
	}
	if r := s.postPorts(agentproto.PathPortGuardConfirm, ""); r.status != http.StatusConflict {
		t.Errorf("a second confirm answered %d (%s), want 409", r.status, r.body)
	}
}

func TestServerRollsAChangeBackWhenAsked(t *testing.T) {
	s := newServerFixture(t)
	s.postPorts(agentproto.PathPortGuardApply, `{"ports":[{"port":8443,"proto":"tcp"}]}`)

	st := decode[agentproto.PortGuardStatus](t, s.postPorts(agentproto.PathPortGuardRollback, ""), http.StatusOK)
	if len(st.Closed) != 0 || st.Pending != nil || len(s.nft().ports()) != 0 {
		t.Errorf("rollback answered %+v and the firewall closes %v, want nothing closed", st, s.nft().ports())
	}
	if r := s.postPorts(agentproto.PathPortGuardRollback, ""); r.status != http.StatusConflict {
		t.Errorf("a second rollback answered %d (%s), want 409", r.status, r.body)
	}
}

// Closing the port the panel reaches the agent on, SSH or the Xray port would cut the admin off from the node.
func TestServerRefusesToCloseTheAgentPortSSHAndHTTPS(t *testing.T) {
	s := newServerFixture(t)
	s.server.guard.listen = 9443

	r := s.postPorts(agentproto.PathPortGuardApply, `{"ports":[{"port":9443,"proto":"tcp"},{"port":22,"proto":"tcp"},{"port":443,"proto":"tcp"},{"port":8443,"proto":"tcp"}]}`)
	if r.status != http.StatusBadRequest {
		t.Fatalf("apply answered %d (%s), want 400", r.status, r.body)
	}
	for _, port := range []string{"22/tcp", "443/tcp", "9443/tcp"} {
		if !strings.Contains(r.body, port) {
			t.Errorf("the refusal %s does not name %s", r.body, port)
		}
	}
	if got := s.nft().ports(); len(got) != 0 {
		t.Errorf("the firewall closes %v after a refusal, want nothing", got)
	}
	st := s.guardStatus("")
	for _, p := range []portguard.Port{tcpPort(22), tcpPort(443), tcpPort(9443)} {
		if !slices.Contains(st.Protected, p) {
			t.Errorf("protected = %v, want %v among them", st.Protected, p)
		}
	}
	if st.AgentPort != 9443 {
		t.Errorf("agentPort = %d, want 9443", st.AgentPort)
	}
}

func TestServerPlanSaysWhatWouldChangeAndTouchesNothing(t *testing.T) {
	s := newServerFixture(t)
	plan := decode[portguard.Plan](t, s.postPorts(agentproto.PathPortGuardPlan, `{"ports":[{"port":8443,"proto":"tcp"}]}`), http.StatusOK)
	if !slices.Equal(plan.Close, []portguard.Port{tcpPort(8443)}) || !plan.Lease || plan.WindowSeconds != 120 {
		t.Errorf("plan = %+v, want 8443/tcp to be closed under a lease of 120 s", plan)
	}
	if got := s.nft().ports(); len(got) != 0 {
		t.Errorf("the plan closed %v", got)
	}
	if saved, err := s.state.PortGuard(); err != nil || len(saved.Closed) != 0 {
		t.Errorf("the plan saved %+v, %v", saved, err)
	}
}

func TestServerSaysWhenTheSavedRulesAreNotLoaded(t *testing.T) {
	s := newServerFixture(t)
	if err := s.state.SavePortGuard(portguard.State{Closed: []portguard.Port{tcpPort(8443)}}); err != nil {
		t.Fatal(err)
	}
	if st := s.guardStatus(""); !st.RulesMissing {
		t.Errorf("status = %+v, want rulesMissing: the firewall holds nothing", st)
	}
}

func TestServerMarksAPortWhereSSHAnswersUnlessItIsClosed(t *testing.T) {
	s := newServerFixture(t)
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
			_ = c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	query := "?" + agentproto.QueryPortGuardProbe + "=" + strconv.Itoa(port)

	if st := s.guardStatus(query); !slices.Equal(st.SSHAnswering, []portguard.Port{tcpPort(port)}) {
		t.Errorf("sshAnswering = %v, want %d/tcp", st.SSHAnswering, port)
	}
	if err := s.state.SavePortGuard(portguard.State{Closed: []portguard.Port{tcpPort(port)}}); err != nil {
		t.Fatal(err)
	}
	if st := s.guardStatus(query); len(st.SSHAnswering) != 0 {
		t.Errorf("sshAnswering = %v for a closed port, want none: its box must stay tickable", st.SSHAnswering)
	}
}

// runGuard runs the guard as the agent does, until the test ends.
func runGuard(t *testing.T, g *guardHost) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		g.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

// What was read of the firewall is kept, so a request that is gone by then must not decide what is read.
func TestGuardReadsTheFirewallWhateverBecomesOfTheRequest(t *testing.T) {
	previous := detectHostFirewall
	detectHostFirewall = func(ctx context.Context) hostfw.Status {
		return hostfw.Status{Managers: []string{}, Readable: ctx.Err() == nil}
	}
	t.Cleanup(func() { detectHostFirewall = previous })
	s := newServerFixture(t)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	st, err := s.server.guard.status(gone, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Firewall.Readable {
		t.Error("a request that was gone left the firewall unreadable")
	}
}

// The kernel forgets the rules at a reboot, so the agent puts them back from what it kept.
func TestGuardPutsTheClosedPortsBackAtStart(t *testing.T) {
	s := newServerFixture(t)
	want := []portguard.Port{tcpPort(8443)}
	if err := s.state.SavePortGuard(portguard.State{Closed: want}); err != nil {
		t.Fatal(err)
	}
	runGuard(t, s.server.guard)
	waitFor(t, 5*time.Second, "putting the rules back", func() bool { return slices.Equal(s.nft().ports(), want) })
}

// The panel cannot confirm a change that cut it off, so the agent has to undo it by itself.
func TestGuardRollsBackAChangeNobodyConfirmedInTime(t *testing.T) {
	previous := portGuardEvery
	portGuardEvery = 20 * time.Millisecond
	t.Cleanup(func() { portGuardEvery = previous })
	s := newServerFixture(t)
	closed := []portguard.Port{tcpPort(8443)}
	lease := portguard.State{Closed: closed, Pending: &portguard.Pending{Deadline: time.Now().Add(300 * time.Millisecond)}}
	if err := s.state.SavePortGuard(lease); err != nil {
		t.Fatal(err)
	}
	runGuard(t, s.server.guard)
	waitFor(t, 5*time.Second, "putting the rules back", func() bool { return slices.Equal(s.nft().ports(), closed) })
	waitFor(t, 5*time.Second, "the rollback", func() bool { return len(s.nft().ports()) == 0 })
	if saved, err := s.state.PortGuard(); err != nil || len(saved.Closed) != 0 || saved.Pending != nil {
		t.Errorf("the state folder holds %+v, %v after the rollback, want nothing closed", saved, err)
	}
}

func TestServerRefusesABodyOfPortsItCannotRead(t *testing.T) {
	s := newServerFixture(t)
	if r := s.postPorts(agentproto.PathPortGuardApply, `[8443]`); r.status != http.StatusBadRequest {
		t.Errorf("apply of a list that is no object answered %d (%s), want 400", r.status, r.body)
	}
}

// countingOpener notes the ports the decoy asked to have let through.
type countingOpener struct {
	noOpener
	opened []int
}

func (o *countingOpener) Open(_ context.Context, port int) (func(), error) {
	o.opened = append(o.opened, port)
	return func() {}, nil
}

// The certificate of a decoy is obtained over port 80, which ufw may block: the agent's listener is given what lets it through.
func TestServerGivesTheDecoyListenerTheWayThroughTheFirewall(t *testing.T) {
	opener := &countingOpener{}
	previous := newHostOpener
	newHostOpener = func() certOpener { return opener }
	t.Cleanup(func() { newHostOpener = previous })
	s := newServerFixture(t)
	runner := &fakeRunner{}
	s.server.decoy.runner = runner
	if _, err := s.server.decoy.Set(page("parked")); err != nil {
		t.Fatal(err)
	}
	s.server.decoy.reconcile()

	firewall := runner.lastStart().TLS.Firewall
	if firewall == nil {
		t.Fatal("the listener of the decoy was started with no way through the firewall")
	}
	if _, err := firewall.Open(context.Background(), 80); err != nil || !slices.Equal(opener.opened, []int{80}) {
		t.Errorf("the listener asked %v of the agent's opener, %v, want port 80", opener.opened, err)
	}
}
