//go:build !windows

package agent

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/frontproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/tproxy"
)

const (
	secretA = "00112233445566778899aabbccddeeff"
	secretB = "ffeeddccbbaa99887766554433221100"
)

// fakeEngines is internal/tproxy as the agent sees it, which keeps what it was asked to run.
type fakeEngines struct {
	mu       sync.Mutex
	prepare  error
	addr     string
	runs     []engineRun
	statuses map[int]tproxy.EngineStatus
	stopped  int
}

type engineRun struct {
	hostname  string
	instances []tproxy.Instance
}

func (f *fakeEngines) Prepare(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prepare
}

func (f *fakeEngines) Reconcile(hostname string, instances []tproxy.Instance) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, engineRun{hostname, instances})
}

func (f *fakeEngines) ServerAddr() (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addr, f.addr != ""
}

func (f *fakeEngines) EngineStatus(id int) tproxy.EngineStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.statuses[id]
}

func (f *fakeEngines) StopAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped++
}

func (f *fakeEngines) lastRun() engineRun {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs[len(f.runs)-1]
}

func (f *fakeEngines) runCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

type tproxyFixture struct {
	t       *testing.T
	state   *State
	engines *fakeEngines
	domain  string
	routed  int
	host    *tproxyHost
}

func newTproxyFixture(t *testing.T) *tproxyFixture {
	t.Helper()
	state, err := OpenState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &tproxyFixture{t: t, state: state, engines: &fakeEngines{addr: "127.0.0.1:41000"}, domain: "node.example"}
	f.host = newTproxyHost(state, f.engines, func() string { return f.domain }, func() { f.routed++ })
	return f
}

func (f *tproxyFixture) set(spec agentproto.TproxySpec) {
	f.t.Helper()
	if _, err := f.host.Set(spec); err != nil {
		f.t.Fatalf("Set(%+v): %v", spec, err)
	}
}

func (f *tproxyFixture) reconcile() { f.host.reconcile(context.Background()) }

func twoInbounds() agentproto.TproxySpec {
	return agentproto.TproxySpec{Inbounds: []agentproto.TproxyInbound{
		{Id: 9, Tag: "tg-9", Clients: []agentproto.TproxyClient{{Name: "bob", Secret: secretB}}},
		{Id: 5, Tag: "tg-5", Clients: []agentproto.TproxyClient{{Name: "alice", Secret: secretA}}},
	}}
}

// capabilitiesOf is what a client's browser-style request must carry for the decoy to pass it to the relay.
func capabilitiesOf(t *testing.T, domain string, secrets ...string) []string {
	t.Helper()
	var out []string
	for _, secret := range secrets {
		capability, err := tproxy.DeriveCapability(domain, secret)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, capability)
	}
	return out
}

func TestTproxyHostRunsTheInboundsBehindTheDomainOfTheDecoy(t *testing.T) {
	f := newTproxyFixture(t)
	f.set(twoInbounds())
	f.reconcile()

	want := []tproxy.Instance{
		{Id: 5, Tag: "tg-5", Clients: []tproxy.ClientSecret{{Name: "alice", Secret: secretA}}},
		{Id: 9, Tag: "tg-9", Clients: []tproxy.ClientSecret{{Name: "bob", Secret: secretB}}},
	}
	if got := f.engines.lastRun(); got.hostname != "node.example" || !reflect.DeepEqual(got.instances, want) {
		t.Fatalf("ran %+v, want node.example with %+v", got, want)
	}
	routes := f.host.Routes()
	wantRoutes := frontproxy.Config{TproxyTarget: "127.0.0.1:41000", TproxyCapabilities: capabilitiesOf(t, "node.example", secretA, secretB)}
	if !reflect.DeepEqual(routes, wantRoutes) {
		t.Fatalf("routes = %+v, want %+v", routes, wantRoutes)
	}
	if f.routed != 1 {
		t.Fatalf("the decoy was told %d times, want once", f.routed)
	}

	// The next pass keeps the engines in step and has nothing new to tell the decoy.
	f.reconcile()
	if f.engines.runCount() != 2 || f.routed != 1 {
		t.Fatalf("second pass: %d runs, decoy told %d times; want 2 and 1", f.engines.runCount(), f.routed)
	}
}

func TestTproxyHostStartsNothingWithoutADecoyDomain(t *testing.T) {
	f := newTproxyFixture(t)
	f.domain = ""
	f.set(twoInbounds())
	f.reconcile()

	if f.engines.runCount() != 0 {
		t.Fatalf("started %d times with no domain to serve", f.engines.runCount())
	}
	engines := f.host.Engines()
	if len(engines) != 2 || engines[0].InboundID != 5 || engines[0].Running || engines[0].Error == "" || engines[1].Error == "" {
		t.Fatalf("engines = %+v, want both inbounds stopped with the reason", engines)
	}
	if routes := f.host.Routes(); routes.TproxyTarget != "" || len(routes.TproxyCapabilities) != 0 {
		t.Fatalf("routes = %+v, want none", routes)
	}
}

func TestTproxyHostReportsWhyTheEnginesCannotBePrepared(t *testing.T) {
	f := newTproxyFixture(t)
	f.engines.prepare = errors.New("fetching the Telegram proxy secret: cannot reach it")
	f.set(twoInbounds())
	f.reconcile()

	if f.engines.runCount() != 0 {
		t.Fatalf("started %d times without what the engines need", f.engines.runCount())
	}
	if got := f.host.Engines(); len(got) != 2 || got[0].Error != f.engines.prepare.Error() {
		t.Fatalf("engines = %+v, want the reason for both", got)
	}
}

func TestTproxyHostStopsWhatItRanWhenTheListIsEmptied(t *testing.T) {
	f := newTproxyFixture(t)
	f.set(twoInbounds())
	f.reconcile()

	f.set(agentproto.TproxySpec{})
	f.reconcile()
	if got := f.engines.lastRun(); len(got.instances) != 0 {
		t.Fatalf("last run = %+v, want one with nothing to serve, which stops the engines", got)
	}
	if routes := f.host.Routes(); routes.TproxyTarget != "" || f.routed != 2 {
		t.Fatalf("routes = %+v after the list was emptied, decoy told %d times; want none and 2", routes, f.routed)
	}
	f.reconcile()
	if f.engines.runCount() != 2 {
		t.Fatalf("%d runs; an idle agent must not keep running the manager", f.engines.runCount())
	}
}

func TestTproxyHostStopsTheEnginesWhenTheDecoyGoes(t *testing.T) {
	f := newTproxyFixture(t)
	f.set(twoInbounds())
	f.reconcile()

	f.domain = ""
	f.reconcile()
	if got := f.engines.lastRun(); len(got.instances) != 0 {
		t.Fatalf("last run = %+v, want the engines stopped once nothing can reach them", got)
	}
	if routes := f.host.Routes(); routes.TproxyTarget != "" {
		t.Fatalf("routes = %+v, want none", routes)
	}
}

// A reboot with the master out of reach must bring the engines back from what was stored.
func TestTproxyHostKeepsItsListAcrossARestart(t *testing.T) {
	f := newTproxyFixture(t)
	f.set(twoInbounds())
	want := f.host.Revision()
	if want == "" {
		t.Fatal("a list with inbounds has a revision")
	}

	again := newTproxyHost(f.state, f.engines, func() string { return "node.example" }, func() {})
	if got := again.Revision(); got != want {
		t.Fatalf("revision after a restart = %q, want %q", got, want)
	}
}
