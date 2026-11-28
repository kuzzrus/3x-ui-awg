package service

import (
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
)

const sshBanner = "SSH-2.0-OpenSSH_9.6\r\n"

func forgetSSHVerdicts() {
	sshVerdictsMu.Lock()
	defer sshVerdictsMu.Unlock()
	clear(sshVerdicts)
}

func ageSSHVerdicts() {
	sshVerdictsMu.Lock()
	defer sshVerdictsMu.Unlock()
	for p, v := range sshVerdicts {
		v.at = v.at.Add(-sshVerdictKept - time.Second)
		sshVerdicts[p] = v
	}
}

// greeter listens on a loopback port and says greeting to whoever connects, counting the connections; stop makes the port silent.
func greeter(t *testing.T, greeting string) (port int, accepted *atomic.Int32, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	accepted = new(atomic.Int32)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte(greeting))
				time.Sleep(time.Second)
			}()
		}
	}()
	stop = func() { _ = ln.Close() }
	t.Cleanup(stop)
	return ln.Addr().(*net.TCPAddr).Port, accepted, stop
}

func seedTCPInbound(t *testing.T, tag, listen string, port int) {
	t.Helper()
	seedInboundConflict(t, tag, listen, port, model.VLESS, `{"network":"tcp"}`, `{}`)
}

// protectedPorts is what the page would show as always open.
func protectedPorts(t *testing.T) map[portguard.Port]bool {
	t.Helper()
	st, err := (&PortGuardService{}).Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	out := map[portguard.Port]bool{}
	for _, c := range st.Candidates {
		out[c.Port] = c.Protected
	}
	return out
}

func TestPortGuardStatusMarksThePortWhereSSHAnswersAsProtected(t *testing.T) {
	setupPortGuardTest(t)
	sshPort, sshAsked, _ := greeter(t, sshBanner)
	webPort, webAsked, _ := greeter(t, "HTTP/1.1 400 Bad Request\r\n\r\n")
	seedTCPInbound(t, "behind-an-ssh-port", "0.0.0.0", sshPort)
	seedInboundConflict(t, "udp-of-the-same-number", "", sshPort, model.Hysteria, ``, `{}`)
	seedTCPInbound(t, "web", "0.0.0.0", webPort)

	got := protectedPorts(t)
	want := map[portguard.Port]bool{
		{Number: sshPort, Proto: portguard.TCP}: true,
		{Number: sshPort, Proto: portguard.UDP}: false,
		{Number: webPort, Proto: portguard.TCP}: false,
	}
	for p, protected := range want {
		if v, listed := got[p]; !listed || v != protected {
			t.Errorf("%v: listed = %v, protected = %v, want protected = %v", p, listed, v, protected)
		}
	}
	if sshAsked.Load() != 1 || webAsked.Load() != 1 {
		t.Errorf("asked %d times on the port of sshd and %d on the port of the web service, want once each", sshAsked.Load(), webAsked.Load())
	}
}

// Plan probes a port by its number, whatever address its row listens on, so the page has to say what Plan will.
func TestPortGuardStatusMarksARowOnLoopbackWhereSSHAnswers(t *testing.T) {
	setupPortGuardTest(t)
	port, _, _ := greeter(t, sshBanner)
	seedTCPInbound(t, "loopback", "127.0.0.1", port)
	if !protectedPorts(t)[portguard.Port{Number: port, Proto: portguard.TCP}] {
		t.Error("a row that listens on loopback is offered as closable where sshd answers, which Plan refuses")
	}
}

// A port that is closed already must stay tickable: marked, its box is greyed out and ticked, and every Apply from the page is refused.
func TestPortGuardStatusLeavesAClosedPortWhereSSHAnswersToBeOpened(t *testing.T) {
	store, _ := setupPortGuardTest(t)
	port, asked, _ := greeter(t, sshBanner)
	seedTCPInbound(t, "ssh", "0.0.0.0", port)
	key := portguard.Port{Number: port, Proto: portguard.TCP}
	store.state = portguard.State{Closed: []portguard.Port{key}}
	if protectedPorts(t)[key] {
		t.Error("a closed port is shown as always open: the admin cannot untick it to open the port")
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("a closed port was asked %d times, want none: nothing is shown from the answer", n)
	}
}

// A change that is rolled back can close a port after its answer was kept, and the kept answer must not mark it then.
func TestPortGuardStatusDoesNotMarkAPortThatWasClosedAfterTheAnswer(t *testing.T) {
	store, _ := setupPortGuardTest(t)
	port, _, _ := greeter(t, sshBanner)
	seedTCPInbound(t, "ssh", "0.0.0.0", port)
	key := portguard.Port{Number: port, Proto: portguard.TCP}
	if !protectedPorts(t)[key] {
		t.Fatal("the port where sshd answers is not protected")
	}
	store.state = portguard.State{Closed: []portguard.Port{key}}
	if protectedPorts(t)[key] {
		t.Error("a port that is closed now is shown as always open from an answer kept before: the admin cannot untick it")
	}
}

// The page looks again every few seconds while a change waits, and each look would connect to every port of the host.
func TestPortGuardStatusKeepsTheAnswerOfSSHForAMinute(t *testing.T) {
	setupPortGuardTest(t)
	port, asked, _ := greeter(t, sshBanner)
	seedTCPInbound(t, "ssh", "0.0.0.0", port)
	for i := range 3 {
		if !protectedPorts(t)[portguard.Port{Number: port, Proto: portguard.TCP}] {
			t.Fatalf("look %d: the port where sshd answers is not protected", i+1)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times by three looks, want once", n)
	}
}

func TestPortGuardStatusAsksSSHAgainOnceTheAnswerIsOld(t *testing.T) {
	setupPortGuardTest(t)
	port, _, stop := greeter(t, sshBanner)
	seedTCPInbound(t, "ssh", "0.0.0.0", port)
	key := portguard.Port{Number: port, Proto: portguard.TCP}
	if !protectedPorts(t)[key] {
		t.Fatal("the port where sshd answers is not protected")
	}
	stop()
	if !protectedPorts(t)[key] {
		t.Error("the port is not protected any more a moment after sshd went: the answer is kept for a minute")
	}
	ageSSHVerdicts()
	if protectedPorts(t)[key] {
		t.Error("the port is still protected after the answer was old and sshd was gone")
	}
}
