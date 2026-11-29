package tproxy

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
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
