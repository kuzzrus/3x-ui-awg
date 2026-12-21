package agent

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/frontproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/tproxy"
)

const (
	// How often the Telegram web proxy is looked at, which is how soon an engine that died is started again.
	tproxyCheckEvery = 10 * time.Second
	// tproxyConfigTimeout bounds the fetch of the two files Telegram publishes for the engine.
	tproxyConfigTimeout = 30 * time.Second
	// noDecoyDomain is why nothing runs while the node serves no decoy, which is the public door of the proxy.
	noDecoyDomain = "the node has no decoy domain, which the Telegram web proxy needs: set the decoy of the node"
)

// tproxyEngines is what the agent asks of internal/tproxy, a seam for the tests.
type tproxyEngines interface {
	// Prepare readies what a start needs, which is Telegram's files and the binaries of the release.
	Prepare(ctx context.Context) error
	Reconcile(hostname string, instances []tproxy.Instance)
	ServerAddr() (string, bool)
	EngineStatus(id int) tproxy.EngineStatus
	StopAll()
}

// localEngines is the one tproxy manager a process may have.
type localEngines struct{ client *http.Client }

func newLocalEngines() localEngines {
	return localEngines{client: &http.Client{Timeout: tproxyConfigTimeout}}
}

func (e localEngines) Prepare(ctx context.Context) error {
	if err := tproxy.Supported(); err != nil {
		return err
	}
	if !tproxy.IsInstalled() {
		return errors.New("the Telegram web proxy programs are not on this node: update the agent")
	}
	return tproxy.EnsureTelegramConfigFiles(ctx, e.client)
}

func (localEngines) Reconcile(hostname string, instances []tproxy.Instance) {
	tproxy.GetManager().Reconcile(hostname, instances)
}

func (localEngines) ServerAddr() (string, bool) { return tproxy.GetManager().ServerAddr() }
func (localEngines) EngineStatus(id int) tproxy.EngineStatus {
	return tproxy.GetManager().EngineStatus(id)
}
func (localEngines) StopAll() { tproxy.GetManager().StopAll() }

// tproxyHost serves the Telegram web proxy inbounds the master asks for, behind the decoy, whose domain the
// links of their clients name, and remembers them across a restart since the master may be out of reach then.
type tproxyHost struct {
	state   *State
	engines tproxyEngines
	domain  func() string // the domain of the decoy, empty while the node serves none
	routed  func()        // tells the decoy that where it routes has changed
	wake    chan struct{}

	mu      sync.Mutex
	spec    agentproto.TproxySpec
	problem string            // why no engine runs at all
	routes  frontproxy.Config // only the Telegram fields, which the decoy adds to its own
	ran     bool              // something was asked to run, so one pass with nothing to serve is still due
}

func newTproxyHost(state *State, engines tproxyEngines, domain func() string, routed func()) *tproxyHost {
	h := &tproxyHost{state: state, engines: engines, domain: domain, routed: routed, wake: make(chan struct{}, 1)}
	spec, err := state.Tproxy()
	if err != nil {
		logger.Warning("agent: the Telegram proxy inbounds are unreadable, serving none until the master says:", err)
	}
	h.spec = spec
	return h
}

// Set makes spec the inbounds served and answers at once with how they stand, which the loop then brings about.
// A list that is already the stored one changes nothing.
func (h *tproxyHost) Set(spec agentproto.TproxySpec) (agentproto.Tproxy, error) {
	spec, err := agentproto.NormalizeTproxy(spec)
	if err != nil {
		return agentproto.Tproxy{}, err
	}
	h.mu.Lock()
	changed := agentproto.TproxyRevision(h.spec) != agentproto.TproxyRevision(spec)
	if changed {
		if err := h.state.SaveTproxy(spec); err != nil {
			h.mu.Unlock()
			return agentproto.Tproxy{}, err
		}
		h.spec, h.problem = spec, ""
	}
	h.mu.Unlock()
	if changed {
		h.Wake()
	}
	return agentproto.Tproxy{Revision: h.Revision(), Engines: h.Engines()}, nil
}

// Wake asks the loop to look again, as when the list or the domain of the decoy changed.
func (h *tproxyHost) Wake() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// Revision is what the master compares with the list it wants the agent to serve.
func (h *tproxyHost) Revision() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return agentproto.TproxyRevision(h.spec)
}

// Engines is how the engine of each listed inbound stands.
func (h *tproxyHost) Engines() []agentproto.TproxyEngine {
	h.mu.Lock()
	spec, problem := h.spec, h.problem
	h.mu.Unlock()
	out := make([]agentproto.TproxyEngine, 0, len(spec.Inbounds))
	for _, in := range spec.Inbounds {
		one := agentproto.TproxyEngine{InboundID: in.Id, Error: problem}
		if problem == "" {
			st := h.engines.EngineStatus(in.Id)
			one.Running, one.Error = st.Running, st.Error
		}
		out = append(out, one)
	}
	return out
}

// Routes is what the decoy passes to the shared relay: the capabilities of the clients and where the relay listens.
func (h *tproxyHost) Routes() frontproxy.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.routes
}

// Run keeps the engines as the list says until ctx ends, and stops them then.
func (h *tproxyHost) Run(ctx context.Context) {
	defer h.engines.StopAll()
	ticker := time.NewTicker(tproxyCheckEvery)
	defer ticker.Stop()
	for {
		h.reconcile(ctx)
		select {
		case <-ctx.Done():
			return
		case <-h.wake:
		case <-ticker.C:
		}
	}
}

func (h *tproxyHost) reconcile(ctx context.Context) {
	h.mu.Lock()
	spec, ran := h.spec, h.ran
	h.mu.Unlock()
	if len(spec.Inbounds) == 0 {
		if ran {
			h.engines.Reconcile(h.domain(), nil)
		}
		h.settle(false, "", frontproxy.Config{})
		return
	}

	domain := h.domain()
	problem := ""
	if domain == "" {
		problem = noDecoyDomain
	} else if err := h.engines.Prepare(ctx); err != nil {
		problem = err.Error()
	}
	if problem != "" {
		if ran {
			h.engines.Reconcile(domain, nil)
		}
		h.settle(false, problem, frontproxy.Config{})
		return
	}
	h.engines.Reconcile(domain, instancesOf(spec))
	h.settle(true, "", h.routesFor(domain, spec))
}

// settle records what a pass did, and tells the decoy when where it routes changed.
func (h *tproxyHost) settle(ran bool, problem string, routes frontproxy.Config) {
	h.mu.Lock()
	changed := h.routes.TproxyTarget != routes.TproxyTarget || !slices.Equal(h.routes.TproxyCapabilities, routes.TproxyCapabilities)
	h.ran, h.problem, h.routes = ran, problem, routes
	h.mu.Unlock()
	if changed {
		h.routed()
	}
}

func (h *tproxyHost) routesFor(domain string, spec agentproto.TproxySpec) frontproxy.Config {
	var routes frontproxy.Config
	for _, in := range spec.Inbounds {
		for _, c := range in.Clients {
			capability, err := tproxy.DeriveCapability(domain, c.Secret)
			if err != nil {
				logger.Warningf("agent: Telegram proxy client %q: %v", c.Name, err)
				continue
			}
			routes.TproxyCapabilities = append(routes.TproxyCapabilities, capability)
		}
	}
	if target, ok := h.engines.ServerAddr(); ok {
		routes.TproxyTarget = target
	}
	return routes
}

func instancesOf(spec agentproto.TproxySpec) []tproxy.Instance {
	out := make([]tproxy.Instance, 0, len(spec.Inbounds))
	for _, in := range spec.Inbounds {
		clients := make([]tproxy.ClientSecret, 0, len(in.Clients))
		for _, c := range in.Clients {
			clients = append(clients, tproxy.ClientSecret{Name: c.Name, Secret: c.Secret})
		}
		out = append(out, tproxy.Instance{Id: in.Id, Tag: in.Tag, Clients: clients})
	}
	return out
}
