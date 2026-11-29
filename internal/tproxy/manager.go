package tproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// managedMTProxy is one tproxy inbound's running engine.
type managedMTProxy struct {
	proc        *childProcess
	clientPort  int
	statsPort   int
	fingerprint string
}

// managedServer is the one panel-wide tproxy-server process.
type managedServer struct {
	proc        *childProcess
	listenAddr  string
	adminAddr   string
	fingerprint string
	hostname    string        // the domain that it was started for
	specs       []profileSpec // the profiles that it was started with
}

// Manager owns every tproxy-related process: the one shared tproxy-server
// relay and one MTProxy engine per tproxy inbound.
type Manager struct {
	mu        sync.Mutex
	instances map[int]Instance
	mtproxies map[int]*managedMTProxy
	server    *managedServer
	swept     bool
	// lastEgressFingerprint gates applyEgressRedirectsLocked the same way
	// managedMTProxy.fingerprint/managedServer.fingerprint already gate
	// their own nft/process calls -- see that method's doc comment.
	lastEgressFingerprint string
	// reach is the last verdict of the probe that a fresh engine start waits for; see reachability.go.
	reach dcReachability
	// hostname is the domain that the last Ensure, Reconcile or Remove asked the shared relay to serve.
	hostname string
	// failed is why the last start of an inbound's engine failed, and relayFailed the same for the shared relay.
	failed      map[int]string
	relayFailed string
}

// platformCheck is checkPlatform for this host, a seam for the tests.
var platformCheck = func() error { return checkPlatform(runtime.GOOS, runtime.GOARCH) }

var (
	managerOnce sync.Once
	manager     *Manager
)

// GetManager returns the process-wide tproxy manager singleton.
func GetManager() *Manager {
	managerOnce.Do(func() {
		manager = &Manager{instances: map[int]Instance{}, mtproxies: map[int]*managedMTProxy{}}
	})
	return manager
}

// ServerAddr returns the loopback address the shared relay is listening on,
// for frontproxy to reverse-proxy a bridge-authenticated request to.
func (m *Manager) ServerAddr() (addr string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.server == nil || !m.server.proc.IsRunning() {
		return "", false
	}
	return m.server.listenAddr, true
}

func (m *Manager) sweepOrphansLocked() {
	if m.swept {
		return
	}
	m.swept = true
	killed := killStrayProcesses(tproxyServerBinaryPath()) + killStrayProcesses(mtproxyBinaryPath())
	if killed > 0 {
		logger.Warningf("tproxy: terminated %d orphaned process(es) from a previous run", killed)
	}
}

func (inst Instance) secretsFingerprint() string {
	pairs := make([]string, 0, len(inst.Clients))
	for _, c := range inst.Clients {
		pairs = append(pairs, c.Name+"="+c.Secret)
	}
	slices.Sort(pairs)
	return strings.Join(pairs, "|")
}

// InstanceFromInbound derives a desired Instance from a tproxy inbound,
// mirroring internal/mtproto's InstanceFromInbound. Secret format validation
// happens downstream in ensureMTProxyLocked, not here.
func InstanceFromInbound(ib *model.Inbound) (Instance, bool) {
	if ib == nil || ib.Protocol != model.Tproxy {
		return Instance{}, false
	}
	var parsed struct {
		Clients []struct {
			Email        string `json:"email"`
			TproxySecret string `json:"tproxySecret"`
			Enable       bool   `json:"enable"`
		} `json:"clients"`
		RouteThroughXray bool `json:"routeThroughXray"`
		RouteXrayPort    int  `json:"routeXrayPort"`
	}
	if err := json.Unmarshal([]byte(ib.Settings), &parsed); err != nil {
		return Instance{}, false
	}
	clients := make([]ClientSecret, 0, len(parsed.Clients))
	for _, c := range parsed.Clients {
		if !c.Enable || c.TproxySecret == "" || c.Email == "" {
			continue
		}
		clients = append(clients, ClientSecret{Name: c.Email, Secret: c.TproxySecret})
	}
	if len(clients) == 0 {
		return Instance{}, false
	}
	return Instance{
		Id:               ib.Id,
		Clients:          clients,
		Tag:              ib.Tag,
		RouteThroughXray: parsed.RouteThroughXray,
		RouteXrayPort:    parsed.RouteXrayPort,
	}, true
}

// Ensure brings inst's MTProxy engine and the shared relay's profile set in
// line with it. hostname is frontproxy's own public TLS domain.
func (m *Manager) Ensure(hostname string, inst Instance) error {
	if err := platformCheck(); err != nil {
		return err
	}
	// An admin who has just repaired the route to Telegram is not held to the failure that was seen before it.
	m.probeBeforeStart([]Instance{inst}, true)
	m.mu.Lock()
	m.sweepOrphansLocked()
	mtproxyStarted, err := m.ensureMTProxyLocked(inst)
	m.noteEngineLocked(inst.Id, err)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	serverStarted, _, err := m.recomputeSharedServerLocked(hostname)
	m.noteRelayLocked(err)
	// Independent of the two calls above and of their own error -- an
	// egress-routing preference is not something a shared relay's own
	// trouble should block from applying. See applyEgressRedirectsLocked's
	// doc comment for why this runs here rather than inside either of them.
	if egErr := m.applyEgressRedirectsLocked(); egErr != nil {
		logger.Warningf("tproxy: egress routing: %v", egErr)
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if mtproxyStarted != nil {
		if err := mtproxyStarted.WaitReady(); err != nil {
			m.Remove(hostname, inst.Id)
			err = fmt.Errorf("tproxy: inbound %d: %w", inst.Id, err)
			m.failEngine(inst.Id, err)
			return err
		}
	}
	if serverStarted != nil {
		if err := serverStarted.WaitReady(); err != nil {
			return fmt.Errorf("tproxy: shared relay: %w", err)
		}
	}
	return nil
}

// noteEngineLocked keeps why inbound id's engine could not start, and forgets it once the engine could.
func (m *Manager) noteEngineLocked(id int, err error) {
	if err == nil {
		delete(m.failed, id)
		return
	}
	if m.failed == nil {
		m.failed = map[int]string{}
	}
	m.failed[id] = reasonText(err)
}

// noteRelayLocked is noteEngineLocked for the shared relay.
func (m *Manager) noteRelayLocked(err error) {
	m.relayFailed = ""
	if err != nil {
		m.relayFailed = reasonText(err)
	}
}

// reasonText is err for the admin to read.
func reasonText(err error) string { return trimReason(err.Error()) }

// trimReason leaves no colon dangling at the end of a reason whose "what it said last" is empty.
func trimReason(s string) string { return strings.TrimSuffix(strings.TrimSpace(s), ":") }

func (m *Manager) failEngine(id int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.noteEngineLocked(id, err)
}

// ensureMTProxyLocked is Ensure's non-blocking half for the per-inbound
// engine; returns the freshly spawned process to await, or nil if a noop.
func (m *Manager) ensureMTProxyLocked(inst Instance) (*childProcess, error) {
	if len(inst.Clients) == 0 {
		m.removeMTProxyLocked(inst.Id)
		delete(m.instances, inst.Id)
		return nil, nil
	}
	if !isRegularFile(proxySecretPath()) || !isRegularFile(proxyMultiConfPath()) {
		return nil, fmt.Errorf("tproxy: Telegram's proxy-secret/proxy-multi.conf are not provisioned yet -- call EnsureTelegramConfigFiles first")
	}

	// Validated before commit to m.instances -- a rejected client must not
	// leave a half-updated instance for an unrelated later Ensure to read.
	normalizedClients := make([]ClientSecret, len(inst.Clients))
	for i, c := range inst.Clients {
		secret, err := normalizeSecret(c.Secret)
		if err != nil {
			return nil, fmt.Errorf("tproxy: inbound %d client %q: %w", inst.Id, c.Name, err)
		}
		normalizedClients[i] = ClientSecret{Name: c.Name, Secret: secret}
	}
	inst.Clients = normalizedClients

	m.instances[inst.Id] = inst
	fp := inst.secretsFingerprint()
	if cur, ok := m.mtproxies[inst.Id]; ok {
		if cur.proc.IsRunning() && cur.fingerprint == fp {
			return nil, nil
		}
	}

	// Before anything is bound or started: an engine that cannot reach Telegram only floods the host's network. The verdict was
	// taken before the lock (probeBeforeStart), so this does not wait on the network.
	if m.gatedStartLocked(inst) {
		if err := m.reach.err(); err != nil {
			return nil, err
		}
	}

	clientPort, statsPort, err := m.mtproxyPortsLocked(inst.Id)
	if err != nil {
		return nil, err
	}
	secrets := make([]string, 0, len(inst.Clients))
	for _, c := range inst.Clients {
		secrets = append(secrets, c.Secret)
	}
	args, err := mtproxyArgs(clientPort, statsPort, secrets)
	if err != nil {
		return nil, fmt.Errorf("tproxy: inbound %d: %w", inst.Id, err)
	}

	// Must be in place before Start -- -H binds every interface immediately.
	if err := ensureFirewall(context.Background(), append(m.mtproxyPortsSetLocked(), clientPort, statsPort)); err != nil {
		return nil, fmt.Errorf("tproxy: firewall: %w", err)
	}

	if cur, ok := m.mtproxies[inst.Id]; ok {
		_ = cur.proc.Stop()
	}
	proc := newChildProcess(mtproxyBinaryPath(), args, fmt.Sprintf("127.0.0.1:%d", clientPort), fmt.Sprintf("mtproxy inbound %d", inst.Id), mtproxyEgressGID(inst.Id))
	if err := proc.Start(); err != nil {
		return nil, err
	}
	m.mtproxies[inst.Id] = &managedMTProxy{proc: proc, clientPort: clientPort, statsPort: statsPort, fingerprint: fp}
	return proc, nil
}

// gatedStartLocked reports whether starting inst's engine waits for Telegram: not one that runs (its restart follows an edit of its
// secrets), nor one whose dials go through Xray, since this host's route is not the one it takes.
func (m *Manager) gatedStartLocked(inst Instance) bool {
	if inst.RouteThroughXray || len(inst.Clients) == 0 {
		return false
	}
	cur, ok := m.mtproxies[inst.Id]
	return !ok || !cur.proc.IsRunning()
}

// probeBeforeStart takes the verdict ensureMTProxyLocked reads, outside the lock; it dials only for a start that is gated and a
// verdict that is stale. force looks again at a failure that is not stale yet.
func (m *Manager) probeBeforeStart(insts []Instance, force bool) {
	m.mu.Lock()
	gated := slices.ContainsFunc(insts, m.gatedStartLocked)
	m.mu.Unlock()
	if gated {
		m.reach.refresh(context.Background(), force)
	}
}

// mtproxyPortsLocked reuses inbound id's already-assigned ports across a
// restart, allocating fresh ones only the first time.
func (m *Manager) mtproxyPortsLocked(id int) (clientPort, statsPort int, err error) {
	if cur, ok := m.mtproxies[id]; ok {
		return cur.clientPort, cur.statsPort, nil
	}
	clientPort, err = freeLocalPort()
	if err != nil {
		return 0, 0, err
	}
	statsPort, err = freeLocalPort()
	if err != nil {
		return 0, 0, err
	}
	return clientPort, statsPort, nil
}

func (m *Manager) removeMTProxyLocked(id int) {
	cur, ok := m.mtproxies[id]
	if !ok {
		return
	}
	_ = cur.proc.Stop()
	delete(m.mtproxies, id)
	logger.Infof("tproxy: stopped mtproxy for inbound %d", id)
}

// recomputeSharedServerLocked restarts the shared relay when the aggregate
// profile set changed (or stops it once empty). changed reports whether the
// relay's running/stopped state actually moved, so a caller ticking on a
// timer (unlike an admin-triggered CRUD call) can skip reacting when nothing
// did.
func (m *Manager) recomputeSharedServerLocked(hostname string) (*childProcess, bool, error) {
	m.hostname = hostname
	specs := m.profileSpecsLocked()

	if len(specs) == 0 {
		wasRunning := m.server != nil
		if m.server != nil {
			_ = m.server.proc.Stop()
			m.server = nil
			logger.Info("tproxy: stopped shared relay (no clients on any inbound)")
		}
		removeFirewall(context.Background())
		return nil, wasRunning, nil
	}

	profilesJSON, err := renderProfiles(specs)
	if err != nil {
		return nil, false, err
	}
	fp := hostname + "\x00" + string(profilesJSON)

	if m.server != nil && m.server.proc.IsRunning() && m.server.fingerprint == fp {
		return nil, false, nil
	}

	if err := ensureFirewall(context.Background(), m.mtproxyPortsSetLocked()); err != nil {
		return nil, false, fmt.Errorf("tproxy: firewall: %w", err)
	}

	listenAddr, adminAddr := "", ""
	if m.server != nil {
		listenAddr, adminAddr = m.server.listenAddr, m.server.adminAddr
	} else {
		listenAddr, err = freeLocalAddr()
		if err != nil {
			return nil, false, err
		}
		adminAddr, err = freeLocalAddr()
		if err != nil {
			return nil, false, err
		}
	}

	if err := os.MkdirAll(dir(), dirPerm); err != nil {
		return nil, false, fmt.Errorf("tproxy: cannot create %s: %w", dir(), err)
	}
	// MkdirAll's mode only applies when it actually creates the directory --
	// an upgrade from a version that predates dirPerm left it 0700, which
	// would block mtproxyUser's own traversal despite chownForMTProxy having
	// given it the files themselves.
	if err := os.Chmod(dir(), dirPerm); err != nil {
		return nil, false, fmt.Errorf("tproxy: cannot chmod %s: %w", dir(), err)
	}
	if err := os.MkdirAll(publicDirPath(), 0o755); err != nil {
		return nil, false, fmt.Errorf("tproxy: cannot create %s: %w", publicDirPath(), err)
	}
	if err := ensurePublicPlaceholder(); err != nil {
		return nil, false, err
	}
	if err := ensureTokenKey(tokenKeyPath()); err != nil {
		return nil, false, fmt.Errorf("tproxy: token key: %w", err)
	}
	if err := os.WriteFile(profilesPath(), profilesJSON, 0o600); err != nil {
		return nil, false, fmt.Errorf("tproxy: cannot write %s: %w", profilesPath(), err)
	}
	cfgJSON, err := renderServerConfig(hostname, listenAddr, adminAddr)
	if err != nil {
		return nil, false, err
	}
	if err := os.WriteFile(serverConfigPath(), cfgJSON, 0o600); err != nil {
		return nil, false, fmt.Errorf("tproxy: cannot write %s: %w", serverConfigPath(), err)
	}

	if m.server != nil {
		_ = m.server.proc.Stop()
	}
	proc := newChildProcess(tproxyServerBinaryPath(), []string{"-config", serverConfigPath()}, listenAddr, "tproxy-server", 0)
	if err := proc.Start(); err != nil {
		return nil, false, err
	}
	m.server = &managedServer{proc: proc, listenAddr: listenAddr, adminAddr: adminAddr, fingerprint: fp, hostname: hostname, specs: specs}
	logger.Info("tproxy: started shared relay")
	return proc, true, nil
}

// profileSpecsLocked builds the cross-inbound profile list from m.instances;
// a client whose inbound has no running engine yet is skipped, not emitted.
func (m *Manager) profileSpecsLocked() []profileSpec {
	var specs []profileSpec
	for id, inst := range m.instances {
		mp, ok := m.mtproxies[id]
		if !ok {
			continue
		}
		backend := fmt.Sprintf("127.0.0.1:%d", mp.clientPort)
		for _, c := range inst.Clients {
			specs = append(specs, profileSpec{Name: c.Name, Secret: c.Secret, Backend: backend})
		}
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs
}

func (m *Manager) mtproxyPortsSetLocked() []int {
	ports := make([]int, 0, len(m.mtproxies)*2)
	for _, mp := range m.mtproxies {
		ports = append(ports, mp.clientPort, mp.statsPort)
	}
	return ports
}

// egressRedirectsLocked builds the current desired egress_redirect ruleset
// from every instance with RouteThroughXray set, regardless of whether its
// engine is currently running -- m.instances (not m.mtproxies) is the
// source of truth here, same as mtproxyPortsSetLocked uses m.mtproxies for
// its own concern. Each entry's GID is that specific inbound's own
// mtproxyEgressGID, not a value shared across inbounds -- see that
// function's doc comment (privdrop.go) for why a shared identifier can't
// work here the way it does for mtproxyUser's UID half of the same
// credential. No error return: unlike resolving mtproxyUser's UID/GID
// (unprivilegedIDs, a real /etc/passwd lookup that can fail), this is a
// pure function of an id already in hand.
func (m *Manager) egressRedirectsLocked() []egressRedirect {
	var redirects []egressRedirect
	for _, inst := range m.instances {
		if inst.RouteThroughXray && inst.RouteXrayPort > 0 {
			redirects = append(redirects, egressRedirect{GID: mtproxyEgressGID(inst.Id), ToPort: inst.RouteXrayPort})
		}
	}
	return redirects
}

// egressFingerprint is applyEgressRedirectsLocked's own change-detection
// key, independent of managedMTProxy.fingerprint/managedServer.fingerprint
// (those gate engine/relay restarts, an unrelated concern egress routing
// must never trigger -- toggling routeThroughXray alone must not restart a
// client-facing engine that hasn't otherwise changed).
func egressFingerprint(redirects []egressRedirect) string {
	sorted := append([]egressRedirect(nil), redirects...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].GID != sorted[j].GID {
			return sorted[i].GID < sorted[j].GID
		}
		return sorted[i].ToPort < sorted[j].ToPort
	})
	parts := make([]string, len(sorted))
	for i, r := range sorted {
		parts[i] = fmt.Sprintf("%d:%d", r.GID, r.ToPort)
	}
	return strings.Join(parts, ",")
}

// applyEgressRedirectsLocked reconciles the egress_redirect nftables chain
// (firewall.go) against the current routeThroughXray state of every known
// instance. Called once per Ensure/Reconcile pass -- not from inside
// ensureMTProxyLocked/recomputeSharedServerLocked the way the block-list
// side is, deliberately: both of those already skip their own nft call via
// an engine/relay fingerprint that must stay scoped to secrets and process
// state, not grow a third, unrelated concern. Skips the actual nft call
// when nothing has changed since the last application (egressFingerprint
// unchanged) -- an unconditional reapply on every 10s reconcile tick would
// be wasteful, the same lesson TproxyJob's own changed-gated frontproxy
// reload already encodes (see tproxy_job.go), even though unlike that bug
// this couldn't corrupt unrelated state: egress_redirect is flushed and
// rebuilt independently of local_backend (firewall.go's own doc comments),
// so a redundant call here could only ever be wasteful, never incorrect.
func (m *Manager) applyEgressRedirectsLocked() error {
	redirects := m.egressRedirectsLocked()
	fp := egressFingerprint(redirects)
	if fp == m.lastEgressFingerprint {
		return nil
	}
	if err := applyEgressRedirects(context.Background(), redirects); err != nil {
		return err
	}
	m.lastEgressFingerprint = fp
	return nil
}

func ensurePublicPlaceholder() error {
	path := publicDirPath() + "/index.html"
	if isRegularFile(path) {
		return nil
	}
	return os.WriteFile(path, []byte(placeholderIndexHTML), 0o644)
}

// Remove stops inbound id's engine and drops its clients from the shared
// relay. hostname must match what Ensure/Reconcile elsewhere already use.
func (m *Manager) Remove(hostname string, id int) {
	m.mu.Lock()
	m.removeMTProxyLocked(id)
	delete(m.instances, id)
	delete(m.failed, id)
	_, _, err := m.recomputeSharedServerLocked(hostname)
	// A removed instance may have been the last (or only) one with
	// routeThroughXray set -- see Ensure's identical call.
	if egErr := m.applyEgressRedirectsLocked(); egErr != nil {
		logger.Warningf("tproxy: egress routing: %v", egErr)
	}
	m.mu.Unlock()
	if err != nil {
		logger.Warningf("tproxy: remove inbound %d: relay recompute failed: %v", id, err)
	}
}

// Reconcile drives the running set toward desired, awaiting readiness outside
// the lock so one slow instance cannot stall the others. changed reports
// whether anything actually started, stopped, or restarted -- a caller that
// ticks on a timer rather than reacting to an admin action should gate any
// downstream reload on it, instead of reloading on every tick regardless.
func (m *Manager) Reconcile(hostname string, desired []Instance) (changed bool) {
	if err := platformCheck(); err != nil {
		if len(desired) > 0 {
			logger.Warningf("tproxy: reconcile skipped: %v", err)
		}
		return false
	}
	m.probeBeforeStart(desired, false)
	m.mu.Lock()
	m.sweepOrphansLocked()

	want := make(map[int]struct{}, len(desired))
	for _, inst := range desired {
		want[inst.Id] = struct{}{}
	}
	for id := range m.mtproxies {
		if _, ok := want[id]; !ok {
			m.removeMTProxyLocked(id)
			delete(m.instances, id)
			changed = true
		}
	}
	for id := range m.failed {
		if _, ok := want[id]; !ok {
			delete(m.failed, id)
		}
	}

	type pending struct {
		id   int
		proc readyWaiter
	}
	var toAwait []pending
	for _, inst := range desired {
		proc, err := m.ensureMTProxyLocked(inst)
		m.noteEngineLocked(inst.Id, err)
		if err != nil {
			// A refused start is said once, when the verdict changes; it would otherwise be repeated every tick.
			if !errors.Is(err, errTelegramUnreachable) {
				logger.Warningf("tproxy: reconcile failed for inbound %d: %v", inst.Id, err)
			}
			continue
		}
		if proc != nil {
			toAwait = append(toAwait, pending{inst.Id, proc})
			changed = true
		}
	}

	serverProc, serverChanged, err := m.recomputeSharedServerLocked(hostname)
	m.noteRelayLocked(err)
	// See Ensure's identical call: independent of everything else in this
	// pass, applied once per tick rather than once per instance.
	if egErr := m.applyEgressRedirectsLocked(); egErr != nil {
		logger.Warningf("tproxy: egress routing: %v", egErr)
	}
	m.mu.Unlock()
	if err != nil {
		logger.Warningf("tproxy: reconcile: shared relay recompute failed: %v", err)
	}
	changed = changed || serverChanged

	for _, p := range toAwait {
		if err := p.proc.WaitReady(); err != nil {
			logger.Warningf("tproxy: inbound %d: %v", p.id, err)
		}
	}
	if serverProc != nil {
		if err := serverProc.WaitReady(); err != nil {
			logger.Warningf("tproxy: shared relay: %v", err)
		}
	}
	return changed
}

// CollectOnlineInbounds scrapes every running engine's /stats and returns the
// Instance IDs of inbounds with at least one connection open right now.
//
// This is the ceiling of what the vendored MTProxy binary's own stats
// surface supports (see tproxy-status.md gap 2): one engine serves every
// client secret on an inbound, and the binary's stats are a process-wide
// aggregate with no per-secret breakdown and no traffic-byte counter of any
// kind -- so this reports "this inbound has a live connection", never which
// client, and never any byte count. Callers must not treat the return value
// as a set of online clients.
func (m *Manager) CollectOnlineInbounds() []int {
	m.mu.Lock()
	type snap struct{ id, port int }
	snaps := make([]snap, 0, len(m.mtproxies))
	for id, mp := range m.mtproxies {
		if mp.proc.IsRunning() {
			snaps = append(snaps, snap{id, mp.statsPort})
		}
	}
	m.mu.Unlock()

	var online []int
	for _, s := range snaps {
		if n, ok := scrapeActiveConnections(s.port); ok && n > 0 {
			online = append(online, s.id)
		}
	}
	return online
}

// StopAll stops every managed process and drops the firewall table. Called on
// panel shutdown.
func (m *Manager) StopAll() {
	m.mu.Lock()
	for id := range m.mtproxies {
		m.removeMTProxyLocked(id)
	}
	m.instances = map[int]Instance{}
	m.failed, m.relayFailed = nil, ""
	if m.server != nil {
		_ = m.server.proc.Stop()
		m.server = nil
	}
	m.mu.Unlock()
	removeFirewall(context.Background())
}

// IsRunning reports whether inbound id's MTProxy engine is currently running.
func (m *Manager) IsRunning(id int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.mtproxies[id]
	return ok && cur.proc.IsRunning()
}

// EngineStatus is what is known of the engine of one tproxy inbound.
type EngineStatus struct {
	// Running is true while the engine and the shared relay that serves it both run, and listened when the panel waited for them.
	Running bool
	// Error is why the last start failed, what stopped the engine or the relay since, or that one never listened. Empty when nothing was tried yet.
	Error string
}

// EngineStatus reports inbound id's engine, and the shared relay that it needs.
func (m *Manager) EngineStatus(id int) EngineStatus {
	if err := platformCheck(); err != nil {
		return EngineStatus{Error: err.Error()}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := EngineStatus{Error: m.failed[id]}
	cur, ok := m.mtproxies[id]
	if st.Error == "" && ok {
		if st.Error = servingProblem("the engine", cur.proc); st.Error == "" {
			st.Error = m.relayProblemLocked(id, cur.clientPort)
		}
	}
	st.Running = ok && st.Error == ""
	return st
}

// relayProblemLocked is why the shared relay does not serve inbound id, whose engine listens at clientPort, and empty when it does.
func (m *Manager) relayProblemLocked(id, clientPort int) string {
	switch {
	case m.server != nil && m.server.proc.IsRunning():
		if why := servingProblem("the shared relay", m.server.proc); why != "" {
			return why
		}
		// A relay that could not be renewed keeps the domain it was started for, which it answers alone, and the clients of that time.
		if m.server.hostname != m.hostname || !m.relayCarriesLocked(id, clientPort) {
			return trimReason("the shared relay was not updated: " + m.relayFailed)
		}
		return ""
	case m.relayFailed != "":
		return m.relayFailed
	case m.server == nil:
		return "the shared relay is not running"
	}
	return stoppedReason("the shared relay", m.server.proc)
}

// relayCarriesLocked reports whether the running relay holds inbound id's clients as they are now: a relay that could not be renewed
// keeps those of the time it started. clientPort is where the engine of the inbound listens, which is how the relay names it.
func (m *Manager) relayCarriesLocked(id, clientPort int) bool {
	backend := fmt.Sprintf("127.0.0.1:%d", clientPort)
	want := make(map[profileSpec]struct{})
	for _, c := range m.instances[id].Clients {
		want[profileSpec{Name: c.Name, Secret: c.Secret, Backend: backend}] = struct{}{}
	}
	held := 0
	for _, s := range m.server.specs {
		if s.Backend != backend {
			continue
		}
		if _, ok := want[s]; !ok {
			return false
		}
		held++
	}
	return held == len(want)
}

// servingProblem is why p does not serve: it stopped, or it is alive and gave no sign of listening when the panel waited for it.
// Empty when it does serve.
func servingProblem(what string, p *childProcess) string {
	if !p.IsRunning() {
		return stoppedReason(what, p)
	}
	if err := p.ReadyErr(); err != nil {
		return what + " " + reasonText(err)
	}
	return ""
}

// stoppedReason says that p stopped, with the last thing it said when it did.
func stoppedReason(what string, p *childProcess) string {
	if last := p.GetResult(); last != "" {
		return what + " stopped: " + last
	}
	return what + " stopped"
}
