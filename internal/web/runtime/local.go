package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mhsanaei/3x-ui/v3/internal/amneziawg"
	"github.com/mhsanaei/3x-ui/v3/internal/amneziawgkern"
	"github.com/mhsanaei/3x-ui/v3/internal/amneziawgnet"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/mtproto"
	"github.com/mhsanaei/3x-ui/v3/internal/naiveproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/tproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

type LocalDeps struct {
	APIPort          func() int
	SetNeedRestart   func()
	RequestReconcile func()
	// ScheduleAmneziaWGRelayResync: SetNeedRestart plus a fast, rate-limited
	// timer -- see XrayService.ScheduleAmneziaWGRelayResync. AmneziaWG-only.
	ScheduleAmneziaWGRelayResync func()
	// TproxyDomain is frontproxy's own public TLS domain -- tproxy's shared
	// relay shares that single domain rather than getting its own.
	TproxyDomain func() (string, error)
	// ReloadFrontProxy refreshes the running reverse proxy's bridge-capability
	// list after a tproxy client changes, so a revoked client stops routing.
	ReloadFrontProxy func()
	// InboundApplied and InboundRemoved report what an op changed in the running core,
	// so the config snapshot a reconcile diffs against stays true.
	InboundApplied func(*xray.InboundConfig)
	InboundRemoved func(tag string)
}

type Local struct {
	deps LocalDeps
	mu   sync.Mutex
}

func NewLocal(deps LocalDeps) *Local {
	return &Local{deps: deps}
}

func (l *Local) Name() string { return "local" }

// scheduleAmneziaWGRelayResync prefers the fast hook, falling back to
// SetNeedRestart so a caller missing the former still sets the flag.
func (l *Local) scheduleAmneziaWGRelayResync() {
	if l.deps.ScheduleAmneziaWGRelayResync != nil {
		l.deps.ScheduleAmneziaWGRelayResync()
	} else if l.deps.SetNeedRestart != nil {
		l.deps.SetNeedRestart()
	}
}

// reloadFrontProxy is a no-op when the hook was not supplied (e.g. in tests).
func (l *Local) reloadFrontProxy() {
	if l.deps.ReloadFrontProxy != nil {
		l.deps.ReloadFrontProxy()
	}
}

func (l *Local) withAPI(fn func(api *xray.XrayAPI) error) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	port := l.deps.APIPort()
	if port <= 0 {
		return errors.New("local xray is not running")
	}
	api, err := localAPIForPort(port)
	if err != nil {
		return err
	}
	err = fn(api)
	if status.Code(err) != codes.Unavailable {
		return err
	}
	// A pooled channel keeps grpc-go's reconnect backoff after a core restart and fails fast for
	// seconds; drop it and dial again, as a client per call did.
	evictLocalAPIClient(api)
	api, err = localAPIForPort(port)
	if err != nil {
		return err
	}
	return fn(api)
}

func (l *Local) AddInbound(_ context.Context, ib *model.Inbound) error {
	if ib.Protocol == model.MTProto {
		inst, ok := mtproto.InstanceFromInbound(ib)
		if !ok {
			return nil
		}
		return mtproto.GetManager().Ensure(inst)
	}
	if ib.Protocol == model.Tproxy {
		return l.ensureTproxy(ib)
	}
	if ib.Protocol == model.NaiveProxy {
		return l.ensureNaiveProxy(ib)
	}
	if ib.Protocol == model.AmneziaWG {
		inst, ok := amneziawg.InstanceFromInbound(ib)
		if !ok {
			return nil
		}
		err := ensureAmneziaWG(inst)
		// A brand new inbound can be the first to qualify for the relay --
		// schedule a fast resync instead of waiting up to 30s for it to appear.
		l.scheduleAmneziaWGRelayResync()
		return err
	}
	if ib.Protocol == model.TUIC {
		inst, ok := tuic.InstanceFromInbound(ib)
		if !ok {
			return nil
		}
		err := tuic.GetManager().Ensure(inst)
		if l.deps.RequestReconcile != nil {
			l.deps.RequestReconcile()
		}
		return err
	}
	config := ib.GenXrayInboundConfig()
	body, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	err = l.withAPI(func(api *xray.XrayAPI) error {
		return api.AddInbound(body)
	})
	if err == nil && l.deps.InboundApplied != nil {
		l.deps.InboundApplied(config)
	}
	return err
}

// CheckAddInbound reports why AddInbound could not hand ib to the core, without
// touching the core: a replace asks it before removing the handler that still serves.
func (l *Local) CheckAddInbound(ib *model.Inbound) error {
	switch ib.Protocol {
	case model.MTProto, model.AmneziaWG, model.TUIC:
		return nil
	}
	body, err := json.MarshalIndent(ib.GenXrayInboundConfig(), "", "  ")
	if err != nil {
		return err
	}
	return xray.CheckAddInbound(body)
}

func (l *Local) DelInbound(_ context.Context, ib *model.Inbound) error {
	if ib.Protocol == model.MTProto {
		mtproto.GetManager().Remove(ib.Id)
		return nil
	}
	if ib.Protocol == model.Tproxy {
		l.removeTproxy(ib.Id)
		return nil
	}
	if ib.Protocol == model.NaiveProxy {
		l.removeNaiveProxy(ib.Id)
		return nil
	}
	if ib.Protocol == model.AmneziaWG {
		removeAmneziaWG(ib.Id)
		// This may have been the only inbound backing the relay -- schedule
		// a fast resync so the now-stale relay gets torn down promptly.
		l.scheduleAmneziaWGRelayResync()
		return nil
	}
	if ib.Protocol == model.TUIC {
		tuic.GetManager().Remove(ib.Id)
		if l.deps.RequestReconcile != nil {
			l.deps.RequestReconcile()
		}
		return nil
	}
	err := l.withAPI(func(api *xray.XrayAPI) error {
		return api.DelInbound(ib.Tag)
	})
	if err == nil && l.deps.InboundRemoved != nil {
		l.deps.InboundRemoved(ib.Tag)
	}
	return err
}

func (l *Local) UpdateInbound(ctx context.Context, oldIb, newIb *model.Inbound) error {
	if oldIb.Protocol == model.MTProto || newIb.Protocol == model.MTProto {
		return l.updateMtprotoInbound(ctx, oldIb, newIb)
	}
	if oldIb.Protocol == model.Tproxy || newIb.Protocol == model.Tproxy {
		return l.updateTproxyInbound(ctx, oldIb, newIb)
	}
	if oldIb.Protocol == model.NaiveProxy || newIb.Protocol == model.NaiveProxy {
		return l.updateNaiveProxyInbound(ctx, oldIb, newIb)
	}
	if oldIb.Protocol == model.AmneziaWG || newIb.Protocol == model.AmneziaWG {
		return l.updateAmneziaWGInbound(ctx, oldIb, newIb)
	}
	if oldIb.Protocol == model.TUIC || newIb.Protocol == model.TUIC {
		return l.updateTuicInbound(ctx, oldIb, newIb)
	}
	_ = l.DelInbound(ctx, oldIb)
	if !newIb.Enable {
		return nil
	}
	return l.AddInbound(ctx, newIb)
}

// ensureTproxy applies ib and always reloads frontproxy afterward, even for
// a no-op instance -- a client's last secret leaving must reach it too.
func (l *Local) ensureTproxy(ib *model.Inbound) error {
	hostname, err := l.deps.TproxyDomain()
	if err != nil {
		return err
	}
	if hostname == "" {
		return errors.New("tproxy: front proxy domain is not configured")
	}
	defer l.reloadFrontProxy()
	inst, ok := tproxy.InstanceFromInbound(ib)
	if !ok {
		tproxy.GetManager().Remove(hostname, ib.Id)
		return nil
	}
	return tproxy.GetManager().Ensure(hostname, inst)
}

func (l *Local) removeTproxy(id int) {
	hostname, err := l.deps.TproxyDomain()
	if err != nil {
		return
	}
	tproxy.GetManager().Remove(hostname, id)
	l.reloadFrontProxy()
}

// updateTproxyInbound mirrors updateMtprotoInbound: skips Del+Add so
// Ensure's own fingerprint check can keep the engine's live connections.
func (l *Local) updateTproxyInbound(ctx context.Context, oldIb, newIb *model.Inbound) error {
	if oldIb.Protocol == model.Tproxy && newIb.Protocol != model.Tproxy {
		l.removeTproxy(oldIb.Id)
		if !newIb.Enable {
			return nil
		}
		return l.AddInbound(ctx, newIb)
	}
	if oldIb.Protocol != model.Tproxy {
		_ = l.DelInbound(ctx, oldIb)
	}
	if !newIb.Enable {
		l.removeTproxy(newIb.Id)
		return nil
	}
	return l.ensureTproxy(newIb)
}

// ensureNaiveProxy applies ib and always reloads frontproxy afterward, even
// for a no-op instance -- unlike tproxy, its domain lives in ib's own Settings.
func (l *Local) ensureNaiveProxy(ib *model.Inbound) error {
	defer l.reloadFrontProxy()
	inst, ok := naiveproxy.InstanceFromInbound(ib)
	if !ok {
		naiveproxy.GetManager().Remove(ib.Id)
		return nil
	}
	return naiveproxy.GetManager().Ensure(inst)
}

func (l *Local) removeNaiveProxy(id int) {
	naiveproxy.GetManager().Remove(id)
	l.reloadFrontProxy()
}

// updateNaiveProxyInbound mirrors updateTproxyInbound: skips Del+Add so
// Ensure's own fingerprint check can keep the running Caddy process.
func (l *Local) updateNaiveProxyInbound(ctx context.Context, oldIb, newIb *model.Inbound) error {
	if oldIb.Protocol == model.NaiveProxy && newIb.Protocol != model.NaiveProxy {
		l.removeNaiveProxy(oldIb.Id)
		if !newIb.Enable {
			return nil
		}
		return l.AddInbound(ctx, newIb)
	}
	if oldIb.Protocol != model.NaiveProxy {
		_ = l.DelInbound(ctx, oldIb)
	}
	if !newIb.Enable {
		l.removeNaiveProxy(newIb.Id)
		return nil
	}
	return l.ensureNaiveProxy(newIb)
}

// updateMtprotoInbound applies an inbound update without the Del+Add sequence
// the xray path uses: Remove would drop the manager's fingerprint state, which
// is what lets Ensure keep the running mtg process (and its live connections)
// when nothing in the generated config changed. The sidecar is only stopped
// when the inbound is disabled, loses its last active secret, or moves to a
// different protocol.
func (l *Local) updateMtprotoInbound(ctx context.Context, oldIb, newIb *model.Inbound) error {
	if oldIb.Protocol == model.MTProto && newIb.Protocol != model.MTProto {
		mtproto.GetManager().Remove(oldIb.Id)
		if !newIb.Enable {
			return nil
		}
		return l.AddInbound(ctx, newIb)
	}
	if oldIb.Protocol != model.MTProto {
		_ = l.DelInbound(ctx, oldIb)
	}
	if !newIb.Enable {
		mtproto.GetManager().Remove(newIb.Id)
		return nil
	}
	inst, ok := mtproto.InstanceFromInbound(newIb)
	if !ok {
		mtproto.GetManager().Remove(newIb.Id)
		return nil
	}
	return mtproto.GetManager().Ensure(inst)
}

// updateAmneziaWGInbound routes AmneziaWG CRUD through the active datapath managers.
func (l *Local) updateAmneziaWGInbound(ctx context.Context, oldIb, newIb *model.Inbound) error {
	l.scheduleAmneziaWGRelayResync()
	if oldIb.Protocol == model.AmneziaWG && newIb.Protocol != model.AmneziaWG {
		removeAmneziaWG(oldIb.Id)
		if !newIb.Enable {
			return nil
		}
		return l.AddInbound(ctx, newIb)
	}
	if oldIb.Protocol != model.AmneziaWG {
		_ = l.DelInbound(ctx, oldIb)
	}
	if !newIb.Enable {
		removeAmneziaWG(newIb.Id)
		return nil
	}
	inst, ok := amneziawg.InstanceFromInbound(newIb)
	if !ok {
		removeAmneziaWG(newIb.Id)
		return nil
	}
	return ensureAmneziaWG(inst)
}

// ensureAmneziaWG routes an inbound to its own datapath's manager and clears
// the other's: both bind the inbound's UDP port, so they must never overlap.
func ensureAmneziaWG(inst amneziawg.Instance) error {
	if inst.KernelMode {
		amneziawgnet.GetManager().Remove(inst.Id)
		return amneziawgkern.GetManager().Ensure(amneziawgkern.Desired{
			Instance:         inst,
			EgressInterface:  inst.ExternalInterface,
			RouteThroughXray: inst.RouteThroughXray,
		})
	}
	if err := amneziawgkern.GetManager().Remove(inst.Id); err != nil {
		return err
	}
	return amneziawgnet.GetManager().Ensure(amneziawgnet.Desired{
		Instance: inst,
		Options: amneziawgnet.DeviceOptions{
			HeaderProtectionKey:    inst.HeaderProtectionKey,
			ContentPaddingAddition: inst.ContentPaddingAddition,
			RekeyAfterTime:         inst.RekeyAfterTime,
			RekeyTimeout:           inst.RekeyTimeout,
			RejectAfterTime:        inst.RejectAfterTime,
			KeepaliveTimeout:       inst.KeepaliveTimeout,
			MaxHandshakeAttempts:   inst.MaxHandshakeAttempts,
			RandomTrailers:         inst.RandomTrailers,
			DisableCookies:         inst.DisableCookies,
		},
	})
}

// removeAmneziaWG tears the inbound down on whichever datapath is holding it.
func removeAmneziaWG(id int) {
	amneziawgnet.GetManager().Remove(id)
	if err := amneziawgkern.GetManager().Remove(id); err != nil {
		logger.Warning("amneziawgkern: removing inbound ", id, ": ", err)
	}
}

func (l *Local) updateTuicInbound(ctx context.Context, oldIb, newIb *model.Inbound) error {
	// Account changes also need the generated Xray SOCKS relay refreshed after commit.
	if l.deps.RequestReconcile != nil {
		l.deps.RequestReconcile()
	}
	if oldIb.Protocol == model.TUIC && newIb.Protocol != model.TUIC {
		tuic.GetManager().Remove(oldIb.Id)
		if !newIb.Enable {
			return nil
		}
		return l.AddInbound(ctx, newIb)
	}
	if oldIb.Protocol != model.TUIC {
		_ = l.DelInbound(ctx, oldIb)
	}
	if !newIb.Enable {
		tuic.GetManager().Remove(newIb.Id)
		return nil
	}
	inst, ok := tuic.InstanceFromInbound(newIb)
	if !ok {
		tuic.GetManager().Remove(newIb.Id)
		return nil
	}
	return tuic.GetManager().Ensure(inst)
}

func (l *Local) AddUser(_ context.Context, ib *model.Inbound, userMap map[string]any) error {
	if ib.Protocol == model.TUIC {
		if l.deps.RequestReconcile != nil {
			l.deps.RequestReconcile()
		}
		return nil
	}
	if ib.Protocol == model.MTProto || ib.Protocol == model.AmneziaWG || ib.Protocol == model.Tproxy || ib.Protocol == model.NaiveProxy {
		return nil
	}
	return l.withAPI(func(api *xray.XrayAPI) error {
		if ib.Protocol == model.WireGuard {
			if keepAlive, ok := userMap["keepAlive"].(string); ok {
				userMap = maps.Clone(userMap)
				delete(userMap, "keepAlive")
				if keepAlive != "" {
					value := model.KeepAliveValue(keepAlive)
					if err := value.Validate(false); err != nil {
						return err
					}
					userMap["keepAlive"] = value.Seconds()
				}
			}
			data, err := json.Marshal(userMap)
			if err != nil {
				return err
			}
			var client model.Client
			if err := json.Unmarshal(data, &client); err != nil {
				return err
			}
			for _, peer := range model.WireguardClients(client) {
				user := model.WireguardPeerFromClient(peer)
				user["keepAlive"] = wgKeepAlive(peer.KeepAliveSeconds())
				if err := api.AddUser(string(ib.Protocol), ib.Tag, user); err != nil {
					return err
				}
			}
			return nil
		}
		return api.AddUser(string(ib.Protocol), ib.Tag, userMap)
	})
}

func (l *Local) RemoveUser(_ context.Context, ib *model.Inbound, email string) error {
	if ib.Protocol == model.TUIC {
		if l.deps.RequestReconcile != nil {
			l.deps.RequestReconcile()
		}
		return nil
	}
	if ib.Protocol == model.MTProto || ib.Protocol == model.AmneziaWG || ib.Protocol == model.Tproxy || ib.Protocol == model.NaiveProxy {
		return nil
	}
	return l.withAPI(func(api *xray.XrayAPI) error {
		if ib.Protocol == model.WireGuard {
			return api.RemoveWireguardUsers(ib.Tag, email)
		}
		return api.RemoveUser(ib.Tag, email)
	})
}

func (l *Local) AddClient(ctx context.Context, ib *model.Inbound, client model.Client) error {
	if !client.Enable {
		return nil
	}
	user := map[string]any{
		"email":            client.Email,
		"id":               client.ID,
		"security":         client.Security,
		"flow":             client.Flow,
		"auth":             client.Auth,
		"password":         client.Password,
		"publicKey":        client.PublicKey,
		"allowedIPs":       client.AllowedIPs,
		"preSharedKey":     client.PreSharedKey,
		"keepAlive":        wgKeepAlive(client.KeepAliveSeconds()),
		"wireguardDevices": client.WireguardDevices,
	}
	return l.AddUser(ctx, ib, user)
}

func (l *Local) DeleteUser(ctx context.Context, ib *model.Inbound, email string) error {
	if email == "" {
		return nil
	}
	if err := l.RemoveUser(ctx, ib, email); err != nil {
		if strings.Contains(err.Error(), "not found") {
			return nil
		}
		return err
	}
	return nil
}

func (l *Local) DeleteClient(context.Context, string) error {
	return nil
}

func (l *Local) UpdateUser(ctx context.Context, ib *model.Inbound, oldEmail string, payload model.Client) error {
	if oldEmail != "" {
		if err := l.RemoveUser(ctx, ib, oldEmail); err != nil && !strings.Contains(err.Error(), "not found") {
			return err
		}
	}
	if !payload.Enable {
		return nil
	}
	user := map[string]any{
		"email":            payload.Email,
		"id":               payload.ID,
		"security":         payload.Security,
		"flow":             payload.Flow,
		"auth":             payload.Auth,
		"password":         payload.Password,
		"publicKey":        payload.PublicKey,
		"allowedIPs":       payload.AllowedIPs,
		"preSharedKey":     payload.PreSharedKey,
		"keepAlive":        wgKeepAlive(payload.KeepAliveSeconds()),
		"wireguardDevices": payload.WireguardDevices,
	}
	return l.AddUser(ctx, ib, user)
}

func wgKeepAlive(seconds int) string {
	if seconds <= 0 {
		return ""
	}
	return strconv.Itoa(seconds)
}

func (l *Local) RestartXray(_ context.Context) error {
	if l.deps.SetNeedRestart != nil {
		l.deps.SetNeedRestart()
	}
	return nil
}

func (l *Local) ResetClientTraffic(_ context.Context, _ *model.Inbound, _ string) error {
	return nil
}

func (l *Local) ResetAllTraffics(_ context.Context) error {
	return nil
}

func (l *Local) ResetInboundTraffic(_ context.Context, _ *model.Inbound) error {
	return nil
}
