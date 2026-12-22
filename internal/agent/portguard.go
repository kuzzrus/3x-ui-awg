package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/frontproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/hostaction"
	"github.com/mhsanaei/3x-ui/v3/internal/hostfw"
	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
)

const (
	// hostFirewallKept is how long what was read of the host's firewall is kept, as a page looks every few seconds.
	hostFirewallKept = 15 * time.Second
	// sshVerdictKept is how long the answer of a probe for sshd on a port is kept.
	sshVerdictKept = time.Minute
)

// guardFirewall is what the guard asks of the host's firewall, which nft is.
type guardFirewall interface {
	portguard.Firewall
	Available() bool
	Loaded(context.Context) (bool, error)
}

// certOpener lets the challenge port of the decoy's certificate through ufw, and takes out what a round left behind.
type certOpener interface {
	frontproxy.PortOpener
	Sweep(context.Context)
}

var (
	// portGuardEvery is how often a change that waits is checked against its deadline, and a ufw rule that was left is taken out.
	portGuardEvery = 5 * time.Second

	// What the agent asks of the host's firewalls; a test puts its own in, so that it never touches the machine's.
	newGuardFirewall   = func() guardFirewall { return portguard.NftFirewall{Table: portguard.AgentTableName} }
	newHostOpener      = func() certOpener { return hostfw.NewOpener(hostActionExec) }
	detectHostFirewall = func(ctx context.Context) hostfw.Status {
		return hostfw.Detect(ctx, hostfw.ExecRunner, portguard.TableName, portguard.AgentTableName)
	}
)

// hostActionExec makes a change of the firewall as a unit of its own, as the panel does.
func hostActionExec(ctx context.Context, name string, argv, env []string) ([]byte, error) {
	res, err := hostaction.Run(ctx, hostaction.Spec{Name: name, Argv: argv, Env: env})
	return res.Stdout, err
}

// guardStore keeps the closed ports in the state folder, so that a restart or a reboot closes them again.
type guardStore struct{ state *State }

func (s guardStore) Load() (portguard.State, error) { return s.state.PortGuard() }

func (s guardStore) Save(st portguard.State) error { return s.state.SavePortGuard(st) }

// guardHost closes ports of this server as the master asks, and keeps the lease of a change as the panel does for its own.
type guardHost struct {
	mgr *portguard.Manager
	// listen is the TCP port the agent waits for the master on, 0 for one that dials it. It is set before Run.
	listen   int
	firewall guardFirewall
	opener   certOpener
	verdicts portguard.SSHVerdicts

	detectMu sync.Mutex
	detected hostfw.Status
	detectAt time.Time
}

func newGuardHost(state *State, firewall guardFirewall, opener certOpener) *guardHost {
	g := &guardHost{firewall: firewall, opener: opener}
	g.mgr = portguard.New(guardStore{state}, firewall, g.protected)
	return g
}

// protected is what a closed port must never cut off: sshd, 443 where Xray answers, and the port the master reaches the agent on.
func (g *guardHost) protected() []portguard.Port {
	ports := append(portguard.SSHPorts(), portguard.Port{Number: 443, Proto: portguard.TCP})
	if g.listen > 0 {
		ports = append(ports, portguard.Port{Number: g.listen, Proto: portguard.TCP})
	}
	return ports
}

// Run puts the rules back, which the kernel forgets at a reboot, then rolls back a change that nobody confirmed in time.
func (g *guardHost) Run(ctx context.Context) {
	g.mgr.Restore(ctx)
	ticker := time.NewTicker(portGuardEvery)
	defer ticker.Stop()
	for {
		g.opener.Sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			g.mgr.Tick(ctx)
		}
	}
}

// hostFirewall is what the host's firewall was last read to be. Not under the request's context: a request that
// went away would leave "unreadable" behind, kept for everyone who asks next.
func (g *guardHost) hostFirewall() hostfw.Status {
	g.detectMu.Lock()
	defer g.detectMu.Unlock()
	if time.Since(g.detectAt) >= hostFirewallKept {
		g.detected, g.detectAt = detectHostFirewall(context.Background()), time.Now()
	}
	return g.detected
}

// status reports what is closed, what waits, and, of the probed ports, those where sshd answers.
func (g *guardHost) status(ctx context.Context, probe []portguard.Port) (agentproto.PortGuardStatus, error) {
	st, err := g.mgr.State()
	if err != nil {
		return agentproto.PortGuardStatus{}, err
	}
	// A closed port is not asked: marked, its box would be greyed out and ticked, and it could not be opened.
	open := slices.DeleteFunc(slices.Clone(probe), func(p portguard.Port) bool { return slices.Contains(st.Closed, p) })
	out := agentproto.PortGuardStatus{
		Available:    g.firewall.Available(),
		Closed:       listOf(st.Closed),
		Protected:    g.mgr.Protected(),
		SSHAnswering: listOf(g.verdicts.Answering(open, sshVerdictKept, g.mgr.SSHAnswering)),
		AgentPort:    g.listen,
		LeaseSeconds: int(portguard.LeaseWindow / time.Second),
		Firewall:     g.hostFirewall(),
	}
	// A host that cannot be asked has not said that the rules are gone, so only a clear no counts.
	if out.Available && len(st.Closed) > 0 {
		if loaded, err := g.firewall.Loaded(ctx); err == nil && !loaded {
			out.RulesMissing = true
		}
	}
	if st.Pending != nil {
		out.Pending = &agentproto.PortGuardPending{
			DeadlineMs:  st.Pending.Deadline.UnixMilli(),
			RemainingMs: max(0, time.Until(st.Pending.Deadline).Milliseconds()),
			Previous:    listOf(st.Pending.Previous),
		}
	}
	return out, nil
}

// listOf makes a list of no ports an empty one in the JSON, not null.
func listOf(ports []portguard.Port) []portguard.Port {
	if ports == nil {
		return []portguard.Port{}
	}
	return ports
}

// probedPorts reads the TCP ports a status is asked about; what is no port is left out.
func probedPorts(query string) []portguard.Port {
	var out []portguard.Port
	for _, field := range strings.Split(query, ",") {
		if n, err := strconv.Atoi(field); err == nil && n >= 1 && n <= 65535 && len(out) < agentproto.MaxPortGuardProbe {
			out = append(out, portguard.Port{Number: n, Proto: portguard.TCP})
		}
	}
	return out
}

func (s *Server) getPortGuard(w http.ResponseWriter, r *http.Request) {
	view, err := s.guard.status(r.Context(), probedPorts(r.URL.Query().Get(agentproto.QueryPortGuardProbe)))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read the closed ports: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// wantedPorts reads the list of a plan or an apply, and answers the request itself when it cannot.
func wantedPorts(w http.ResponseWriter, r *http.Request) ([]portguard.Port, bool) {
	var spec agentproto.PortGuardSpec
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, agentproto.MaxPortGuardBytes)).Decode(&spec); err != nil {
		writeError(w, http.StatusBadRequest, "the ports are not a JSON object: "+err.Error())
		return nil, false
	}
	return spec.Ports, true
}

func replyPortGuard(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, portguard.ErrRefused):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, portguard.ErrNothingPending):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("change the closed ports: %v", err))
	}
}

func (s *Server) postPortGuardPlan(w http.ResponseWriter, r *http.Request) {
	ports, ok := wantedPorts(w, r)
	if !ok {
		return
	}
	plan, err := s.guard.mgr.Plan(ports)
	if err != nil {
		replyPortGuard(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) postPortGuardApply(w http.ResponseWriter, r *http.Request) {
	ports, ok := wantedPorts(w, r)
	if !ok {
		return
	}
	// The change is not cut off with the connection that asked for it, which would leave rules that nothing remembers.
	if _, err := s.guard.mgr.Apply(context.WithoutCancel(r.Context()), ports); err != nil {
		replyPortGuard(w, err)
		return
	}
	s.getPortGuard(w, r)
}

func (s *Server) postPortGuardConfirm(w http.ResponseWriter, r *http.Request) {
	if err := s.guard.mgr.Confirm(); err != nil {
		replyPortGuard(w, err)
		return
	}
	s.getPortGuard(w, r)
}

func (s *Server) postPortGuardRollback(w http.ResponseWriter, r *http.Request) {
	if err := s.guard.mgr.Rollback(context.WithoutCancel(r.Context())); err != nil {
		replyPortGuard(w, err)
		return
	}
	s.getPortGuard(w, r)
}

// OpenClosedPorts forgets the ports the agent closed and removes its rules, so that it works over SSH when a closed port
// has made the server unreachable. The state goes first, so that an agent that restarts does not close them again.
func OpenClosedPorts(ctx context.Context, stateDir string, out io.Writer) error {
	state, err := OpenState(stateDir)
	if err != nil {
		return err
	}
	if err := state.SavePortGuard(portguard.State{}); err != nil {
		return fmt.Errorf("forget the closed ports: %w", err)
	}
	fw := portguard.NftFirewall{Table: portguard.AgentTableName}
	const byHand = "nft delete table inet " + portguard.AgentTableName
	// Without nft there is no telling whether the rules are there, so it must not be said that they are gone.
	if !fw.Installed() {
		fmt.Fprintf(out, "The closed ports are forgotten, but nft was not found, so the rules could not be looked for.\n"+
			"If ports are still closed, remove the rules as root: %s (nft is in /usr/sbin)\n", byHand)
		return errors.New("nft was not found")
	}
	if err := fw.Remove(ctx); err != nil {
		fmt.Fprintf(out, "The closed ports are forgotten, but the rules could not be removed. Remove them by hand: %s\n", byHand)
		return err
	}
	_, err = fmt.Fprintln(out, "Every port the agent closed is open again.")
	return err
}
