package naiveproxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caddyserver/certmagic"
)

// recordingOpener notes, in order, the holes it was asked for and the ones that were ended: "open 1 on 80" and "close 1".
type recordingOpener struct {
	mu       sync.Mutex
	events   []string
	n        int
	err      error
	deadline time.Duration
}

func (r *recordingOpener) Open(ctx context.Context, port int) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	id := strconv.Itoa(r.n)
	r.events = append(r.events, "open "+id+" on "+strconv.Itoa(port))
	if d, ok := ctx.Deadline(); ok {
		r.deadline = time.Until(d)
	}
	if r.err != nil {
		return func() {}, r.err
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.events = append(r.events, "close "+id)
	}, nil
}

func (r *recordingOpener) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func (r *recordingOpener) count(prefix string) int {
	n := 0
	for _, e := range r.seen() {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}

func withFirewall(m *certManager, f PortOpener) { m.firewall = func() PortOpener { return f } }

func expectSeen(t *testing.T, f *recordingOpener, want ...string) {
	t.Helper()
	if got := f.seen(); !slices.Equal(got, want) {
		t.Fatalf("events = %q, want %q", got, want)
	}
}

// holdOrders makes every order of the issuer wait until the returned func is called.
func holdOrders(issuer *fakeIssuer) (release func()) {
	gate := make(chan struct{})
	issuer.mu.Lock()
	issuer.gate = gate
	issuer.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(gate) }) }
}

func TestAnOrderOpensPort80AndClosesItOnceTheCertificateIsIssued(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)

	m.request(CertRequest{Domain: "naive.example.com"})
	waitForStatus(t, m, "naive.example.com", CertStateObtained)

	expectSeen(t, f, "open 1 on 80", "close 1")
}

func TestAnOrderThatFailsClosesPort80Too(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	issuer.setErr(errors.New("the CA refused the challenge"))
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)

	m.request(CertRequest{Domain: "naive.example.com"})
	waitForStatus(t, m, "naive.example.com", CertStateFailed)

	expectSeen(t, f, "open 1 on 80", "close 1")
}

// The back-off between two orders is minutes or hours, which the port must not stay open through.
func TestEachOrderOpensPort80AgainAndClosesItAfter(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	issuer.setErr(errors.New("DNS has not propagated"))
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)
	m.request(CertRequest{Domain: "naive.example.com"})
	waitForStatus(t, m, "naive.example.com", CertStateFailed)

	issuer.setErr(nil)
	m.retry("naive.example.com")
	waitForStatus(t, m, "naive.example.com", CertStateObtained)

	waitUntil(t, "the second order's hole to be taken out", func() bool { return f.count("close") == 2 })
	expectSeen(t, f, "open 1 on 80", "close 1", "open 2 on 80", "close 2")
}

// Two domains ordered at once each have a hole of their own to end: the firewall shares one rule between them.
func TestOrdersThatOverlapEachOpenAndEndTheirOwnHole(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)
	open := holdOrders(issuer)
	t.Cleanup(open)

	m.request(CertRequest{Domain: "one.example.com"})
	m.request(CertRequest{Domain: "two.example.com"})
	waitUntil(t, "both orders to have their hole", func() bool { return f.count("open") == 2 })
	if n := f.count("close"); n != 0 {
		t.Fatalf("%d holes were ended while both orders were still on", n)
	}

	open()
	waitForStatus(t, m, "one.example.com", CertStateObtained)
	waitForStatus(t, m, "two.example.com", CertStateObtained)
	waitUntil(t, "both holes to be ended", func() bool { return f.count("close") == 2 })
}

// A domain that is dropped in the middle of an order has no event left to end its hole, so dropping it ends it.
func TestADroppedDomainEndsItsHole(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)
	open := holdOrders(issuer)
	t.Cleanup(open)
	m.request(CertRequest{Domain: "naive.example.com"})
	waitUntil(t, "the hole to be opened", func() bool { return f.count("open") == 1 })

	m.retain(map[string]struct{}{})

	waitUntil(t, "the hole of the dropped domain to be ended", func() bool { return f.count("close") == 1 })
}

// An order that was cancelled by a retry, or by dropping the domain, reports no failure, but its hole is still to be ended.
func TestACancelledOrderEndsItsHole(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)
	open := holdOrders(issuer)
	t.Cleanup(open)
	m.request(CertRequest{Domain: "naive.example.com"})
	waitUntil(t, "the hole to be opened", func() bool { return f.count("open") == 1 })

	_ = m.onEvent(t.Context(), "cert_failed", map[string]any{"identifier": "naive.example.com", "error": errors.New("context canceled")})

	expectSeen(t, f, "open 1 on 80", "close 1")
	if st := m.status("naive.example.com"); st.State == CertStateFailed {
		t.Errorf("state = %q: a cancelled order is not a failure", st.State)
	}
}

func TestOnlyTheDomainsOfThePanelGetAHole(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)
	m.request(CertRequest{Domain: "naive.example.com"})
	waitForStatus(t, m, "naive.example.com", CertStateObtained)
	before := len(f.seen())

	_ = m.onEvent(t.Context(), "cert_obtaining", map[string]any{"identifier": "stranger.example.com"})
	_ = m.onEvent(t.Context(), "cert_failed", map[string]any{"identifier": "stranger.example.com", "error": errors.New("boom")})

	if got := f.seen(); len(got) != before {
		t.Fatalf("events = %q, want nothing for a domain that is not the panel's own", got)
	}
}

func TestOtherEventsLeavePort80Alone(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)
	m.request(CertRequest{Domain: "naive.example.com"})
	waitForStatus(t, m, "naive.example.com", CertStateObtained)
	before := len(f.seen())

	for _, event := range []string{"tls_get_certificate", "cached_managed_cert", "cert_ocsp_revoked"} {
		_ = m.onEvent(t.Context(), event, map[string]any{"identifier": "naive.example.com"})
	}

	if got := f.seen(); len(got) != before {
		t.Fatalf("events = %q, want none for events that are not an order", got)
	}
}

// A firewall that cannot let the port through must not stop the order: it is told in the log, and the CA may still reach port 80.
func TestAnOrderGoesOnWhenThePortCannotBeLetThrough(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{err: errors.New("ufw is not readable")}
	withFirewall(m, f)

	m.request(CertRequest{Domain: "naive.example.com"})

	waitForStatus(t, m, "naive.example.com", CertStateObtained)
	expectSeen(t, f, "open 1 on 80")
}

func TestAnOrderNeedsNoFirewall(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	m.firewall = func() PortOpener { return nil }

	m.request(CertRequest{Domain: "naive.example.com"})

	waitForStatus(t, m, "naive.example.com", CertStateObtained)
}

func TestTheWaitForTheFirewallIsBounded(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)

	m.request(CertRequest{Domain: "naive.example.com"})
	waitForStatus(t, m, "naive.example.com", CertStateObtained)

	if f.deadline <= 0 || f.deadline > openTimeout {
		t.Fatalf("the deadline given to Open is %s, want a positive one of at most %s", f.deadline, openTimeout)
	}
}

// The firewall is the Manager's: the certificate manager it makes asks for it at each order, so one that is set after that counts.
func TestTheManagerGivesItsCertificateManagerTheFirewallItIsGivenEvenLater(t *testing.T) {
	dir := t.TempDir()
	mgr := &Manager{}
	cm := mgr.newCerts(dir)
	t.Cleanup(func() {
		cm.stop()
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if locks, _ := os.ReadDir(filepath.Join(dir, "locks")); len(locks) == 0 {
				return
			}
		}
	})
	issuer := newFakeIssuer(t, time.Hour)
	cm.newIssuer = func(*certmagic.Config, string) certmagic.Issuer { return issuer }
	f := &recordingOpener{}
	mgr.SetCertFirewall(f)

	cm.request(CertRequest{Domain: "naive.example.com"})
	waitForStatus(t, cm, "naive.example.com", CertStateObtained)

	expectSeen(t, f, "open 1 on 80", "close 1")
}

// An order that ended without an event must not leave its hole open behind the next one of the same domain.
func TestAnOrderThatNeverSaidItEndedIsEndedBeforeTheNextBegins(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	f := &recordingOpener{}
	withFirewall(m, f)
	open := holdOrders(issuer)
	t.Cleanup(open)
	m.request(CertRequest{Domain: "naive.example.com"})
	waitUntil(t, "the first hole", func() bool { return f.count("open") == 1 })

	_ = m.onEvent(t.Context(), "cert_obtaining", map[string]any{"identifier": "naive.example.com"})

	expectSeen(t, f, "open 1 on 80", "close 1", "open 2 on 80")
}

// Dropping a domain happens under the lock of the certificate manager, which must not wait for a firewall that is slow.
func TestDroppingADomainDoesNotWaitForTheFirewall(t *testing.T) {
	issuer := newFakeIssuer(t, time.Hour)
	m := newTestCertManager(t, issuer, 0)
	slow := make(chan struct{})
	t.Cleanup(func() { close(slow) })
	f := &slowReleaseOpener{wait: slow}
	withFirewall(m, f)
	open := holdOrders(issuer)
	t.Cleanup(open)
	m.request(CertRequest{Domain: "naive.example.com"})
	waitUntil(t, "the hole to be opened", func() bool { return f.opened() == 1 })

	dropped := make(chan struct{})
	go func() {
		m.retain(map[string]struct{}{})
		close(dropped)
	}()

	select {
	case <-dropped:
	case <-time.After(3 * time.Second):
		t.Fatal("dropping the domain waited for the firewall to take its hole out")
	}
}

// slowReleaseOpener opens at once, and takes its time to end the hole.
type slowReleaseOpener struct {
	mu   sync.Mutex
	n    int
	wait chan struct{}
}

func (s *slowReleaseOpener) Open(context.Context, int) (func(), error) {
	s.mu.Lock()
	s.n++
	s.mu.Unlock()
	return func() { <-s.wait }, nil
}

func (s *slowReleaseOpener) opened() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}
