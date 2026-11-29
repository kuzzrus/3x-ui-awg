package tproxy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestEngineStatusOfAnEngineThatRuns(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	m := newTestManager()
	t.Cleanup(m.StopAll)
	if err := m.Ensure(reachabilityHost, aliceInstance()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if got := m.EngineStatus(1); got != (EngineStatus{Running: true}) {
		t.Errorf("EngineStatus = %+v, want it running and with nothing to say against it", got)
	}
}

func TestEngineStatusKnowsNothingOfAnInboundThatWasNeverTried(t *testing.T) {
	if err := platformCheck(); err != nil {
		t.Skip(err.Error())
	}
	m := newTestManager()
	if got := m.EngineStatus(7); got != (EngineStatus{}) {
		t.Errorf("EngineStatus = %+v, want a stopped engine with no reason", got)
	}
}

func TestEngineStatusSaysWhyAnEnsureFailed(t *testing.T) {
	installFakeBinaries(t)
	m := newTestManager()
	t.Cleanup(m.StopAll)
	if err := m.Ensure(reachabilityHost, aliceInstance()); err == nil {
		t.Fatal("Ensure succeeded without the files of Telegram")
	}
	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "EnsureTelegramConfigFiles") {
		t.Errorf("EngineStatus = %+v, want it stopped, with what Ensure said as the reason", got)
	}
}

// A refused edit leaves the engine of the old secrets running, and the inbound still is not what the admin asked for.
func TestEngineStatusBlamesARefusedEditOfAnEngineThatKeepsRunning(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	m := newTestManager()
	t.Cleanup(m.StopAll)
	if err := m.Ensure(reachabilityHost, aliceInstance()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	edited := Instance{Id: 1, Clients: []ClientSecret{{Name: "alice", Secret: "too short"}}}

	m.Reconcile(reachabilityHost, []Instance{edited})

	if !m.IsRunning(1) {
		t.Fatal("the engine of the old secrets does not run any more")
	}
	if got := m.EngineStatus(1); got.Running || !strings.Contains(got.Error, "alice") {
		t.Errorf("EngineStatus = %+v, want it stopped, with the refused secret of alice as the reason", got)
	}
}

// A relay that could not be renewed keeps the clients of the time it started: it serves the inbounds that did not change as they were,
// and the one that changed not at all.
func TestEngineStatusBlamesOnlyTheInboundsThatARelayThatCouldNotBeRenewedDoesNotCarry(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	m := newTestManager()
	t.Cleanup(m.StopAll)
	first := aliceInstance()
	if err := m.Ensure(reachabilityHost, first); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	// Two inbounds with a client of the same name, which the relay does not take.
	second := Instance{Id: 2, Clients: []ClientSecret{{Name: "alice", Secret: "ffeeddccbbaa99887766554433221100"}}}

	for tick := 1; tick <= 2; tick++ {
		m.Reconcile(reachabilityHost, []Instance{first, second})
		if got := m.EngineStatus(1); got != (EngineStatus{Running: true}) {
			t.Fatalf("tick %d: EngineStatus of the inbound that did not change = %+v, want it running", tick, got)
		}
		got := m.EngineStatus(2)
		if got.Running || !strings.HasPrefix(got.Error, "the shared relay was not updated: ") || !strings.Contains(got.Error, "duplicate tproxy client name") {
			t.Fatalf("tick %d: EngineStatus of the new inbound = %+v, want it stopped, with the failure to renew the relay as the reason", tick, got)
		}
	}

	second.Clients[0].Name = "bob"
	m.Reconcile(reachabilityHost, []Instance{first, second})
	for _, id := range []int{1, 2} {
		if got := m.EngineStatus(id); got != (EngineStatus{Running: true}) {
			t.Errorf("EngineStatus of inbound %d once the relay was renewed = %+v, want it running and the reason forgotten", id, got)
		}
	}
}

// A relay answers the domain it was started for and no other: after a change of the domain that it could not follow, no client of any
// inbound gets through, though none of the clients changed.
func TestEngineStatusBlamesEveryInboundWhenARelayThatCouldNotBeRenewedKeepsTheOldDomain(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	m := newTestManager()
	t.Cleanup(m.StopAll)
	desired := []Instance{aliceInstance()}
	if err := m.Ensure(reachabilityHost, desired[0]); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	apply := applyFirewall
	applyFirewall = func(context.Context, []int) error { return errors.New("nft is not available") }
	t.Cleanup(func() { applyFirewall = apply })

	for tick := 1; tick <= 2; tick++ {
		m.Reconcile("other.example.com", desired)
		got := m.EngineStatus(1)
		if got.Running || !strings.HasPrefix(got.Error, "the shared relay was not updated: ") || !strings.Contains(got.Error, "nft is not available") {
			t.Fatalf("tick %d: EngineStatus = %+v, want it stopped, with the failure to renew the relay as the reason", tick, got)
		}
	}

	applyFirewall = apply
	m.Reconcile("other.example.com", desired)
	if got := m.EngineStatus(1); got != (EngineStatus{Running: true}) {
		t.Errorf("EngineStatus = %+v once the relay follows the domain, want it running and the reason forgotten", got)
	}
}

func TestRelayCarriesTheClientsOfAnInboundAsTheyAre(t *testing.T) {
	const backend = "127.0.0.1:4000"
	alice := profileSpec{Name: "alice", Secret: "aa", Backend: backend}
	cases := []struct {
		name  string
		relay []profileSpec
		want  bool
	}{
		{"the same client", []profileSpec{alice}, true},
		{"the same client and those of another inbound", []profileSpec{alice, {Name: "bob", Secret: "bb", Backend: "127.0.0.1:5000"}}, true},
		{"no client", nil, false},
		{"a secret that was edited", []profileSpec{{Name: "alice", Secret: "cc", Backend: backend}}, false},
		{"an engine that moved to another port", []profileSpec{{Name: "alice", Secret: "aa", Backend: "127.0.0.1:4001"}}, false},
		{"a client that was removed", []profileSpec{alice, {Name: "carol", Secret: "dd", Backend: backend}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newTestManager()
			m.instances[1] = Instance{Id: 1, Clients: []ClientSecret{{Name: "alice", Secret: "aa"}}}
			m.server = &managedServer{specs: c.relay}
			if got := m.relayCarriesLocked(1, 4000); got != c.want {
				t.Errorf("relayCarriesLocked = %v, want %v", got, c.want)
			}
		})
	}
}

func TestEngineStatusSaysWhyAReconcileRefusedTheStartAndForgetsItOnceTheEngineRuns(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	clock := stubClock(t)
	dials := recordDials(t, errors.New("no route to host"))
	m := newTestManager()
	t.Cleanup(m.StopAll)
	desired := []Instance{aliceInstance()}

	m.Reconcile(reachabilityHost, desired)
	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "unreachable") {
		t.Fatalf("EngineStatus = %+v, want it stopped, with the unreachable Telegram as the reason", got)
	}

	dials.set(nil)
	clock.advance(dcProbeFailTTL)
	m.Reconcile(reachabilityHost, desired)
	if got := m.EngineStatus(1); got != (EngineStatus{Running: true}) {
		t.Errorf("EngineStatus = %+v after Telegram answered, want it running and the reason forgotten", got)
	}
}

func TestEngineStatusForgetsTheReasonOfAnInboundThatIsRemovedOrNotDesiredAnyMore(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	recordDials(t, errors.New("no route to host"))
	m := newTestManager()
	t.Cleanup(m.StopAll)
	other := Instance{Id: 2, Clients: aliceInstance().Clients}

	m.Reconcile(reachabilityHost, []Instance{aliceInstance(), other})
	if m.EngineStatus(1).Error == "" || m.EngineStatus(2).Error == "" {
		t.Fatal("no reason was kept for the starts that were refused")
	}
	m.Reconcile(reachabilityHost, []Instance{other})
	if got := m.EngineStatus(1); got != (EngineStatus{}) {
		t.Errorf("EngineStatus of an inbound that is not desired any more = %+v, want nothing", got)
	}
	m.Remove(reachabilityHost, 2)
	if got := m.EngineStatus(2); got != (EngineStatus{}) {
		t.Errorf("EngineStatus of a removed inbound = %+v, want nothing", got)
	}
}

func TestEngineStatusOfAnEngineThatStoppedOnItsOwn(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	m := newTestManager()
	t.Cleanup(m.StopAll)
	if err := m.Ensure(reachabilityHost, aliceInstance()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	m.mu.Lock()
	_ = m.mtproxies[1].proc.Stop()
	m.mu.Unlock()

	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "engine") || !strings.Contains(got.Error, "stopped") {
		t.Errorf("EngineStatus = %+v, want it stopped, with a reason that says the engine stopped", got)
	}
}

func TestEngineStatusOfAnEngineWhoseRelayDoesNotRun(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	m := newTestManager()
	t.Cleanup(m.StopAll)
	if err := m.Ensure(reachabilityHost, aliceInstance()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	m.mu.Lock()
	_ = m.server.proc.Stop()
	m.mu.Unlock()

	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "relay") {
		t.Errorf("EngineStatus = %+v, want it stopped, with the relay named as the reason", got)
	}
}

func TestEngineStatusSaysWhyTheRelayFailedToStartAndForgetsItOnceItRuns(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	m := newTestManager()
	t.Cleanup(m.StopAll)
	desired := []Instance{aliceInstance()}
	if err := m.Ensure(reachabilityHost, desired[0]); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	m.mu.Lock()
	_ = m.server.proc.Stop()
	m.mu.Unlock()
	apply := applyFirewall
	applyFirewall = func(context.Context, []int) error { return errors.New("nft is not available") }
	t.Cleanup(func() { applyFirewall = apply })

	m.Reconcile(reachabilityHost, desired)
	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "nft is not available") {
		t.Fatalf("EngineStatus = %+v, want it stopped, with the failure of the relay as the reason", got)
	}

	applyFirewall = apply
	m.Reconcile(reachabilityHost, desired)
	if got := m.EngineStatus(1); got != (EngineStatus{Running: true}) {
		t.Errorf("EngineStatus = %+v once the relay runs again, want it running and the reason forgotten", got)
	}
}

func TestEngineStatusOnAPlatformWithoutTheEngine(t *testing.T) {
	platform := platformCheck
	platformCheck = func() error {
		return errors.New("the Telegram web proxy is only available on linux/amd64 (this host is linux/arm64)")
	}
	t.Cleanup(func() { platformCheck = platform })

	got := newTestManager().EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "linux/amd64") {
		t.Errorf("EngineStatus = %+v, want it stopped, with the platform as the reason", got)
	}
}

// installExitingBinary puts a program that says "boom" and exits at the place of a fake binary, so that the start of its process is
// seen to fail while the panel waits for it to listen.
func installExitingBinary(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho boom >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatalf("install a program that exits at once: %v", err)
	}
}

func TestEngineStatusSaysWhyAnEngineThatExitedAtStartDoesNotRun(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	installExitingBinary(t, mtproxyBinaryPath())
	m := newTestManager()
	t.Cleanup(m.StopAll)

	m.Reconcile(reachabilityHost, []Instance{aliceInstance()})

	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "boom") {
		t.Errorf("EngineStatus = %+v, want it stopped, with what the engine said when it exited as the reason", got)
	}
}

// Ensure takes an engine that did not come up out of the manager, which forgets what it knew of the inbound, and the reason has to
// be kept after that.
func TestEngineStatusKeepsWhyAnEnsureThatFoundTheEngineDeadFailed(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	installExitingBinary(t, mtproxyBinaryPath())
	m := newTestManager()
	t.Cleanup(m.StopAll)

	if err := m.Ensure(reachabilityHost, aliceInstance()); err == nil {
		t.Fatal("Ensure succeeded for an engine that exited at once")
	}

	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "boom") {
		t.Errorf("EngineStatus = %+v, want it stopped, with what the engine said when it exited as the reason", got)
	}
}

// installDeafBinary puts a program that stays alive and never listens at the place of a fake binary, so that the panel gives up waiting
// for it while it still runs.
func installDeafBinary(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatalf("install a program that never listens: %v", err)
	}
	waited := startupTimeout
	startupTimeout = 300 * time.Millisecond
	t.Cleanup(func() { startupTimeout = waited })
}

func TestEngineStatusSaysAnEngineThatLivesButNeverListensIsStopped(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	installDeafBinary(t, mtproxyBinaryPath())
	m := newTestManager()
	t.Cleanup(m.StopAll)
	desired := []Instance{aliceInstance()}

	m.Reconcile(reachabilityHost, desired)
	m.mu.Lock()
	want := fmt.Sprintf("the engine did not start listening on 127.0.0.1:%d", m.mtproxies[1].clientPort)
	m.mu.Unlock()
	if got := m.EngineStatus(1); got.Running || got.Error != want {
		t.Fatalf("EngineStatus = %+v, want it stopped, with %q as the reason", got, want)
	}

	// The next tick finds the same engine alive, and must not take it for one that works.
	m.Reconcile(reachabilityHost, desired)
	if got := m.EngineStatus(1); got.Running || got.Error != want {
		t.Errorf("EngineStatus = %+v on the next tick, want it still stopped, with %q as the reason", got, want)
	}
}

func TestEngineStatusSaysARelayThatLivesButNeverListensIsStopped(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	installDeafBinary(t, tproxyServerBinaryPath())
	m := newTestManager()
	t.Cleanup(m.StopAll)
	desired := []Instance{aliceInstance()}

	m.Reconcile(reachabilityHost, desired)
	m.mu.Lock()
	want := "the shared relay did not start listening on " + m.server.listenAddr
	m.mu.Unlock()
	if got := m.EngineStatus(1); got.Running || got.Error != want {
		t.Fatalf("EngineStatus = %+v, want it stopped, with %q as the reason", got, want)
	}

	m.Reconcile(reachabilityHost, desired)
	if got := m.EngineStatus(1); got.Running || got.Error != want {
		t.Errorf("EngineStatus = %+v on the next tick, want it still stopped, with %q as the reason", got, want)
	}
}

// Ensure takes an engine that never listened out of the manager, and the next tick starts it again: the reason has to survive both.
func TestEngineStatusKeepsWhyAnEnsureThatFoundTheEngineDeafFailed(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	installDeafBinary(t, mtproxyBinaryPath())
	m := newTestManager()
	t.Cleanup(m.StopAll)

	if err := m.Ensure(reachabilityHost, aliceInstance()); err == nil {
		t.Fatal("Ensure succeeded for an engine that never listens")
	}
	got := m.EngineStatus(1)
	if got.Running || !strings.HasPrefix(got.Error, "tproxy: inbound 1: did not start listening on 127.0.0.1:") || strings.HasSuffix(got.Error, ":") {
		t.Errorf("EngineStatus = %+v, want it stopped, with the engine that never listened as the reason, ending in no colon", got)
	}

	m.Reconcile(reachabilityHost, []Instance{aliceInstance()})
	got = m.EngineStatus(1)
	if got.Running || !strings.HasPrefix(got.Error, "the engine did not start listening on 127.0.0.1:") {
		t.Errorf("EngineStatus = %+v after the tick that started it again, want it stopped, with the engine that never listened as the reason", got)
	}
}

func TestEngineStatusKeepsWhyAnEnsureThatFoundTheRelayDeafFailed(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	installDeafBinary(t, tproxyServerBinaryPath())
	m := newTestManager()
	t.Cleanup(m.StopAll)

	if err := m.Ensure(reachabilityHost, aliceInstance()); err == nil {
		t.Fatal("Ensure succeeded for a relay that never listens")
	}

	got := m.EngineStatus(1)
	if got.Running || !strings.HasPrefix(got.Error, "the shared relay did not start listening on 127.0.0.1:") {
		t.Errorf("EngineStatus = %+v, want it stopped, with the relay that never listened as the reason", got)
	}
}

func TestEngineStatusSaysWhyARelayThatExitedAtStartDoesNotServe(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	installExitingBinary(t, tproxyServerBinaryPath())
	m := newTestManager()
	t.Cleanup(m.StopAll)

	m.Reconcile(reachabilityHost, []Instance{aliceInstance()})

	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "boom") || !strings.Contains(got.Error, "relay") {
		t.Errorf("EngineStatus = %+v, want it stopped, with the relay and what it said as the reason", got)
	}
}

func TestEngineStatusKeepsWhyAnEnsureThatFoundTheRelayDeadFailed(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	installExitingBinary(t, tproxyServerBinaryPath())
	m := newTestManager()
	t.Cleanup(m.StopAll)

	if err := m.Ensure(reachabilityHost, aliceInstance()); err == nil {
		t.Fatal("Ensure succeeded for a relay that exited at once")
	}

	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "boom") || !strings.Contains(got.Error, "relay") {
		t.Errorf("EngineStatus = %+v, want it stopped, with the relay and what it said as the reason", got)
	}
}

// The engine's own firewall step is the first call, and the relay's the second.
func TestEngineStatusKeepsWhyAnEnsureThatCouldNotSetUpTheRelay(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	var calls int
	apply := applyFirewall
	applyFirewall = func(context.Context, []int) error {
		calls++
		if calls > 1 {
			return errors.New("nft is not available")
		}
		return nil
	}
	t.Cleanup(func() { applyFirewall = apply })
	m := newTestManager()
	t.Cleanup(m.StopAll)

	if err := m.Ensure(reachabilityHost, aliceInstance()); err == nil {
		t.Fatal("Ensure succeeded although the relay could not be set up")
	}

	got := m.EngineStatus(1)
	if got.Running || !strings.Contains(got.Error, "nft is not available") {
		t.Errorf("EngineStatus = %+v, want it stopped, with the failure of the relay as the reason", got)
	}
}

func TestEngineStatusIsClearedWhenEverythingStops(t *testing.T) {
	installFakeBinaries(t)
	seedTelegramConfigFiles(t)
	recordDials(t, errors.New("no route to host"))
	m := newTestManager()
	m.Reconcile(reachabilityHost, []Instance{aliceInstance()})
	if m.EngineStatus(1).Error == "" {
		t.Fatal("no reason was kept for the start that was refused")
	}

	m.StopAll()

	if got := m.EngineStatus(1); got != (EngineStatus{}) {
		t.Errorf("EngineStatus = %+v after everything stopped, want nothing", got)
	}
}
