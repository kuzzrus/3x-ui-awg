package service

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"gorm.io/gorm"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/util/json_util"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

const (
	// secondFallbackKey is the panel-only key of a balancer naming the outbound for when its fallback is dead too.
	secondFallbackKey = "fallbackTag2"
	// balancerLoopbackPrefix starts the tags of the loopbacks that lead from a balancer to another one.
	balancerLoopbackPrefix = xray.BalancerLoopbackPrefix
	// balancerHopBasePort is the first port tried for the VLESS hop that stands in for such a loopback.
	balancerHopBasePort = 62850
	// agentHopBasePort keeps an agent's hops apart from those of a panel that shares its server.
	agentHopBasePort = 62950
)

// checkBalancerSecondFallbacks refuses a second fallback that could never take over from the first one.
func checkBalancerSecondFallbacks(routerCfg json_util.RawMessage) error {
	var routing struct {
		Balancers []map[string]any `json:"balancers"`
	}
	if len(routerCfg) == 0 || json.Unmarshal(routerCfg, &routing) != nil {
		return nil
	}
	for i, balancer := range routing.Balancers {
		value := balancer[secondFallbackKey]
		if value == nil || value == "" {
			continue
		}
		second, isString := value.(string)
		first, _ := balancer["fallbackTag"].(string)
		if !isString || first == "" || first == second || strings.HasPrefix(first, balancerLoopbackPrefix) {
			return common.NewErrorf("xray template config invalid: balancer %d: fallbackTag2 needs a fallbackTag that is another outbound, not a balancer", i+1)
		}
	}
	return nil
}

// expandSecondFallbacks writes what the core can run for a second fallback: a balancer over the first fallback alone
// that falls back to the second, reached from the main one through a loopback. It returns what it had to give up.
func expandSecondFallbacks(cfg *xray.Config, left map[string][]string, tunnels []string) []string {
	var routing map[string]any
	if len(cfg.RouterConfig) == 0 || json.Unmarshal(cfg.RouterConfig, &routing) != nil {
		return nil
	}
	balancers, _ := routing["balancers"].([]any)
	have := outboundTagSet(cfg.OutboundConfigs)
	for _, tag := range tunnels {
		have[tag] = true
	}
	taken := maps.Clone(have)
	for _, raw := range balancers {
		if balancer, ok := raw.(map[string]any); ok {
			tag, _ := balancer["tag"].(string)
			taken[tag] = true
		}
	}
	for _, inbound := range cfg.InboundConfigs {
		taken[inbound.Tag] = true
	}

	var notes, observed []string
	var helpers, rules []any
	var loopbacks []json.RawMessage
	changed := false
	for _, raw := range balancers {
		balancer, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		value, has := balancer[secondFallbackKey]
		if !has {
			continue
		}
		delete(balancer, secondFallbackKey)
		changed = true
		tag, _ := balancer["tag"].(string)
		first, _ := balancer["fallbackTag"].(string)
		second, _ := value.(string)
		switch {
		case second == "" || first == "" || first == second:
		case !have[first] && have[second]:
			balancer["fallbackTag"] = second
			notes = append(notes, fmt.Sprintf("balancer %q falls back to outbound %q, which this config does not have%s: its second fallback %q takes that place",
				tag, first, onlyNodesTagged(left[first]), second))
		case !have[first] || strings.HasPrefix(first, balancerLoopbackPrefix):
		case !have[second]:
			notes = append(notes, fmt.Sprintf("balancer %q has the second fallback %q, which this config does not have%s: only the first one is used",
				tag, second, onlyNodesTagged(left[second])))
		default:
			helper := balancerLoopbackPrefix + "2_" + tag
			for taken[helper] {
				helper += "_"
			}
			taken[helper] = true
			loopback, err := json.Marshal(map[string]any{"tag": helper, "protocol": "loopback", "settings": map[string]any{"inboundTag": helper}})
			if err != nil {
				continue
			}
			balancer["fallbackTag"] = helper
			loopbacks = append(loopbacks, loopback)
			helpers = append(helpers, map[string]any{
				"tag": helper, "selector": []any{first}, "strategy": map[string]any{"type": "leastPing"}, "fallbackTag": second,
			})
			rules = append(rules, map[string]any{"type": "field", "inboundTag": []any{helper}, "balancerTag": helper})
			observed = append(observed, first)
		}
	}
	if !changed {
		return nil
	}
	if len(helpers) > 0 {
		existing, _ := routing["rules"].([]any)
		routing["rules"] = append(rules, existing...)
		routing["balancers"] = append(balancers, helpers...)
		appendOutbounds(cfg, loopbacks...)
		// The page observes what balancers select; a first fallback is selected by the panel's balancer alone.
		cfg.Observatory = extendSubjectSelector(cfg.Observatory, observed)
		cfg.BurstObservatory = extendSubjectSelector(cfg.BurstObservatory, observed)
	}
	if raw, err := json.Marshal(routing); err == nil {
		cfg.RouterConfig = raw
	}
	return notes
}

// bridgeBalancerFallbacks replaces the loopbacks from one balancer to another with VLESS hops on this host, as the
// core counts a user's traffic once more each time a loopback dispatches it anew. It returns why it left one.
func bridgeBalancerFallbacks(cfg *xray.Config, basePort int, tunnels []string) string {
	var outbounds []json.RawMessage
	if len(cfg.OutboundConfigs) == 0 || json.Unmarshal(cfg.OutboundConfigs, &outbounds) != nil {
		return ""
	}
	usedPorts := map[int]bool{}
	inboundTags := map[string]bool{}
	for _, inbound := range cfg.InboundConfigs {
		usedPorts[inbound.Port] = true
		inboundTags[inbound.Tag] = true
	}
	exits := readExits(outbounds)
	for _, tag := range tunnels {
		exits = append(exits, exitOutbound{Tag: tag, tunnel: true})
	}
	hops := map[string]bool{}
	note := ""
	port := basePort
	for i, raw := range outbounds {
		tag := balancerLoopbackOutbound(raw)
		if tag == "" || inboundTags[tag] {
			continue
		}
		if why := whyLoopbackStays(cfg.RouterConfig, exits, tag); why != "" {
			note = why + ": a balancer that falls back to another balancer charges the client once more for that step"
			continue
		}
		for usedPorts[port] {
			port++
		}
		// VLESS, because freedom shuts private addresses to the client of a VLESS inbound by default, not of a SOCKS one.
		id := xray.BalancerHopID(tag)
		hop, err := json.Marshal(map[string]any{"tag": tag, "protocol": "vless", "settings": map[string]any{
			"address": "127.0.0.1", "port": port, "id": id, "encryption": "none",
		}})
		if err != nil {
			continue
		}
		settings, err := json.Marshal(map[string]any{"decryption": "none", "clients": []any{map[string]any{"id": id}}})
		if err != nil {
			continue
		}
		outbounds[i] = hop
		usedPorts[port] = true
		hops[tag] = true
		cfg.InboundConfigs = append(cfg.InboundConfigs, xray.InboundConfig{
			Listen:   json_util.RawMessage(`"127.0.0.1"`),
			Port:     port,
			Protocol: "vless",
			Settings: settings,
			Tag:      tag,
		})
	}
	if len(hops) == 0 {
		return note
	}
	if raw, err := json.Marshal(outbounds); err == nil {
		cfg.OutboundConfigs = raw
	}
	putHopRulesFirst(cfg, hops)
	return note
}

// reverseTunnels names the outbounds a core makes itself for the reverse tunnels of its clients. Switched-off ones
// count too: switching one on goes through the core's API and rebuilds no config.
func (s *XrayService) reverseTunnels(db *gorm.DB, inbounds []*model.Inbound) ([]string, error) {
	var ids []int
	for _, inbound := range inbounds {
		if inbound.Protocol == model.VLESS {
			ids = append(ids, inbound.Id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var stored []string
	if err := db.Model(&model.ClientRecord{}).
		Joins("JOIN client_inbounds ON client_inbounds.client_id = clients.id").
		Where("client_inbounds.inbound_id IN ? AND clients.reverse <> ?", ids, "").
		Order("clients.id ASC").
		Pluck("clients.reverse", &stored).Error; err != nil {
		return nil, err
	}
	var tags []string
	for _, raw := range stored {
		var reverse model.ClientReverse
		if json.Unmarshal([]byte(raw), &reverse) == nil && reverse.Tag != "" && !slices.Contains(tags, reverse.Tag) {
			tags = append(tags, reverse.Tag)
		}
	}
	return tags, nil
}

// givenReverseTunnels are the reverse tunnels of the config the panel's core was last given.
var givenReverseTunnels atomic.Pointer[[]string]

// RefreshReverseTunnels asks for a restart when a tunnel the running core lacks would change what its balancers do:
// a client is created or attached through the core's API, which rebuilds nothing.
func (s *XrayService) RefreshReverseTunnels() {
	process := currentXrayProcess()
	if isManuallyStopped.Load() || process == nil || !process.IsRunning() {
		return
	}
	if s.reverseTunnelsChangeBalancing(process.GetConfig()) {
		s.SetToNeedRestart()
	}
}

// reverseTunnelsChangeBalancing builds the config anew when the panel has a tunnel that the running one lacks, and
// reports whether the balancers would then do something else; if not, the tunnel is taken as known.
func (s *XrayService) reverseTunnelsChangeBalancing(running *xray.Config) bool {
	var routing struct {
		Balancers []json.RawMessage `json:"balancers"`
	}
	if running == nil || json.Unmarshal(running.RouterConfig, &routing) != nil || len(routing.Balancers) == 0 {
		return false
	}
	var local []*model.Inbound
	if err := database.GetDB().Select("id", "protocol").Where("node_id IS NULL").Find(&local).Error; err != nil {
		return false
	}
	tunnels, err := s.reverseTunnels(database.GetDB(), local)
	given := givenReverseTunnels.Load()
	unknown := func(tag string) bool { return given == nil || !slices.Contains(*given, tag) }
	if err != nil || !slices.ContainsFunc(tunnels, unknown) {
		return false
	}
	built, err := s.GetRedactedXrayConfig()
	if err != nil {
		return false
	}
	if balancing(built) != balancing(running) {
		return true
	}
	givenReverseTunnels.CompareAndSwap(given, &tunnels)
	return false
}

// balancing is what the balancers of a config do: its routing, and whether each step between them is a loopback.
func balancing(cfg *xray.Config) string {
	var outbounds []struct {
		Tag      string `json:"tag"`
		Protocol string `json:"protocol"`
	}
	_ = json.Unmarshal(cfg.OutboundConfigs, &outbounds)
	does := string(cfg.RouterConfig)
	for _, outbound := range outbounds {
		if strings.HasPrefix(outbound.Tag, balancerLoopbackPrefix) {
			does += "\n" + outbound.Tag + " " + outbound.Protocol
		}
	}
	return does
}

// exitOutbound is what a hop needs to know of an outbound.
type exitOutbound struct {
	// tunnel marks a client's reverse tunnel, which hands the client's address to its far end.
	tunnel      bool
	Tag         string `json:"tag"`
	Protocol    string `json:"protocol"`
	SendThrough string `json:"sendThrough"`
	Settings    struct {
		InboundTag    string         `json:"inboundTag"`
		ProxyProtocol int            `json:"proxyProtocol"`
		Headers       map[string]any `json:"headers"`
		Reverse       struct {
			Tag string `json:"tag"`
		} `json:"reverse"`
	} `json:"settings"`
	ProxySettings struct {
		Tag string `json:"tag"`
	} `json:"proxySettings"`
	StreamSettings struct {
		Sockopt struct {
			DialerProxy string `json:"dialerProxy"`
		} `json:"sockopt"`
		Finalmask struct {
			TCP []struct {
				Type string `json:"type"`
			} `json:"tcp"`
		} `json:"finalmask"`
	} `json:"streamSettings"`
}

func readExits(outbounds []json.RawMessage) []exitOutbound {
	exits := make([]exitOutbound, len(outbounds))
	for i, raw := range outbounds {
		// A field of an unexpected type is skipped, and the rest is still read.
		_ = json.Unmarshal(raw, &exits[i])
	}
	return exits
}

// usesClientAddress reports an outbound that sends from, or passes on, the address of the client it serves,
// which a hop would replace with its own.
func (o *exitOutbound) usesClientAddress() bool {
	via, _, _ := strings.Cut(o.SendThrough, "/")
	via = strings.TrimSpace(via)
	proxyMask := false
	for _, mask := range o.StreamSettings.Finalmask.TCP {
		proxyMask = proxyMask || strings.EqualFold(mask.Type, "proxy-protocol")
	}
	// The HTTP outbound fills {{.Source}} in its headers with the client's address.
	templated := strings.EqualFold(o.Protocol, "http") && strings.Contains(fmt.Sprint(o.Settings.Headers), ".Source")
	return via == "origin" || via == "srcip" || o.Settings.ProxyProtocol > 0 || proxyMask || templated
}

// whyLoopbackStays is what a hop in place of this loopback would change for the traffic that takes it, if anything.
func whyLoopbackStays(routerCfg json_util.RawMessage, exits []exitOutbound, loopback string) string {
	behind := routedFrom(routerCfg, exits, loopback)
	for i := range exits {
		if !behind[exits[i].Tag] {
			continue
		}
		if exits[i].tunnel {
			return fmt.Sprintf("the reverse tunnel %q hands on the client's address, which only a loopback carries", exits[i].Tag)
		}
		if exits[i].usesClientAddress() {
			return fmt.Sprintf("outbound %q uses the client's address, which only a loopback carries", exits[i].Tag)
		}
	}
	// A direct exit refuses the traffic of a reverse tunnel, but takes it once it has come through a hop.
	for _, exit := range exits {
		if tunnel := exit.Settings.Reverse.Tag; tunnel != "" && routedFrom(routerCfg, exits, tunnel)[loopback] {
			return fmt.Sprintf("the reverse tunnel %q can take this step, and only a loopback keeps its direct exits shut", tunnel)
		}
	}
	return ""
}

// routedFrom names the outbounds that traffic arriving under an inbound tag can end up in, the loopbacks and dialer
// proxies on the way included. Rules are tried in order, a loopback's own first, as bridging puts them there.
func routedFrom(routerCfg json_util.RawMessage, exits []exitOutbound, source string) map[string]bool {
	var routing struct {
		Rules     []map[string]any `json:"rules"`
		Balancers []struct {
			Tag         string   `json:"tag"`
			Selector    []string `json:"selector"`
			FallbackTag string   `json:"fallbackTag"`
		} `json:"balancers"`
	}
	_ = json.Unmarshal(routerCfg, &routing)
	byTag := make(map[string]*exitOutbound, len(exits))
	for i := range exits {
		byTag[exits[i].Tag] = &exits[i]
	}

	reached, arrived := map[string]bool{}, map[string]bool{}
	var arrive, enter func(string)
	enter = func(tag string) {
		exit := byTag[tag]
		if tag == "" || exit == nil || reached[tag] {
			return
		}
		reached[tag] = true
		if strings.EqualFold(exit.Protocol, "loopback") {
			arrive(exit.Settings.InboundTag)
		}
		enter(exit.ProxySettings.Tag)
		enter(exit.StreamSettings.Sockopt.DialerProxy)
	}
	// The core sends what nothing else takes to the first outbound.
	byDefault := func() {
		if len(exits) > 0 {
			enter(exits[0].Tag)
		}
	}
	arrive = func(source string) {
		if arrived[source] {
			return
		}
		arrived[source] = true
		var own, rest []map[string]any
		for _, rule := range routing.Rules {
			named := readInboundTags(rule["inboundTag"])
			switch {
			case len(named) > 0 && !slices.Contains(named, source):
			case len(named) > 0 && !slices.ContainsFunc(named, func(tag string) bool { return !strings.HasPrefix(tag, balancerLoopbackPrefix) }):
				own = append(own, rule)
			default:
				rest = append(rest, rule)
			}
		}
		for _, rule := range append(own, rest...) {
			if tag, _ := rule["outboundTag"].(string); tag != "" {
				enter(tag)
			}
			name, _ := rule["balancerTag"].(string)
			for _, balancer := range routing.Balancers {
				if name == "" || balancer.Tag != name {
					continue
				}
				for _, exit := range exits {
					if slices.ContainsFunc(balancer.Selector, func(prefix string) bool { return strings.HasPrefix(exit.Tag, prefix) }) {
						enter(exit.Tag)
					}
				}
				if balancer.FallbackTag == "" {
					byDefault()
				}
				enter(balancer.FallbackTag)
			}
			if takesEverything(rule) {
				return
			}
		}
		byDefault()
	}
	arrive(source)
	return reached
}

// takesEverything reports a rule that asks nothing of a connection beyond the inbound it came from.
func takesEverything(rule map[string]any) bool {
	for key := range rule {
		switch key {
		case "type", "inboundTag", "outboundTag", "balancerTag", "ruleTag":
		default:
			return false
		}
	}
	return true
}

// balancerFallbackTags is what each balancer of a config falls back to there.
func balancerFallbackTags(cfg *xray.Config) map[string]string {
	var routing struct {
		Balancers []struct {
			Tag         string `json:"tag"`
			FallbackTag string `json:"fallbackTag"`
		} `json:"balancers"`
	}
	if cfg == nil || json.Unmarshal(cfg.RouterConfig, &routing) != nil {
		return nil
	}
	fallbacks := make(map[string]string, len(routing.Balancers))
	for _, balancer := range routing.Balancers {
		fallbacks[balancer.Tag] = balancer.FallbackTag
	}
	return fallbacks
}

// balancerLoopbackOutbound is the tag of a loopback as the page writes it for a balancer that falls back to another,
// one that dispatches under its own tag, and empty for any other outbound.
func balancerLoopbackOutbound(raw json.RawMessage) string {
	var outbound struct {
		Tag      string         `json:"tag"`
		Protocol string         `json:"protocol"`
		Settings map[string]any `json:"settings"`
	}
	if json.Unmarshal(raw, &outbound) != nil || !strings.EqualFold(outbound.Protocol, "loopback") ||
		!strings.HasPrefix(outbound.Tag, balancerLoopbackPrefix) ||
		len(outbound.Settings) != 1 || outbound.Settings["inboundTag"] != outbound.Tag {
		return ""
	}
	return outbound.Tag
}

// putHopRulesFirst moves the rules of the hops ahead of every other: what comes out of a hop is routed already,
// and a rule that matches anything, such as one a master pushed, must not take it elsewhere.
func putHopRulesFirst(cfg *xray.Config, hops map[string]bool) {
	var routing map[string]any
	if len(cfg.RouterConfig) == 0 || json.Unmarshal(cfg.RouterConfig, &routing) != nil {
		return
	}
	rules, _ := routing["rules"].([]any)
	var first, rest []any
	for _, raw := range rules {
		rule, _ := raw.(map[string]any)
		tags := readInboundTags(rule["inboundTag"])
		if len(tags) > 0 && !slices.ContainsFunc(tags, func(tag string) bool { return !hops[tag] }) {
			first = append(first, raw)
		} else {
			rest = append(rest, raw)
		}
	}
	if len(first) == 0 {
		return
	}
	routing["rules"] = append(first, rest...)
	if raw, err := json.Marshal(routing); err == nil {
		cfg.RouterConfig = raw
	}
}
