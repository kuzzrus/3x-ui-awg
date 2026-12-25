package service

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"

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
func expandSecondFallbacks(cfg *xray.Config, left map[string][]string) []string {
	var routing map[string]any
	if len(cfg.RouterConfig) == 0 || json.Unmarshal(cfg.RouterConfig, &routing) != nil {
		return nil
	}
	balancers, _ := routing["balancers"].([]any)
	have := outboundTagSet(cfg.OutboundConfigs)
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

// bridgeBalancerFallbacks replaces every loopback from one balancer to another with a VLESS hop on this host, as the
// core counts a user's traffic once more each time a loopback dispatches it anew. It returns why it did not.
func bridgeBalancerFallbacks(cfg *xray.Config, basePort int) string {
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
	needy, keepLoopbacks := outboundUsingClientAddress(outbounds)
	hops := map[string]bool{}
	port := basePort
	for i, raw := range outbounds {
		tag := balancerLoopbackOutbound(raw)
		if tag == "" || inboundTags[tag] {
			continue
		}
		if keepLoopbacks {
			return fmt.Sprintf("outbound %q uses the client's address, which only a loopback carries: a balancer that falls back "+
				"to another balancer charges the client once more for that step", needy)
		}
		for usedPorts[port] {
			port++
		}
		// VLESS, because freedom shuts private addresses to the client of a VLESS inbound by default, not of a SOCKS one.
		id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("3x-ui balancer hop "+tag)).String()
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
		return ""
	}
	if raw, err := json.Marshal(outbounds); err == nil {
		cfg.OutboundConfigs = raw
	}
	putHopRulesFirst(cfg, hops)
	return ""
}

// outboundUsingClientAddress finds an outbound that sends from, or passes on, the address of the client it serves,
// which a hop would replace with its own.
func outboundUsingClientAddress(outbounds []json.RawMessage) (string, bool) {
	for _, raw := range outbounds {
		var outbound struct {
			Tag         string `json:"tag"`
			Protocol    string `json:"protocol"`
			SendThrough string `json:"sendThrough"`
			Settings    struct {
				ProxyProtocol int            `json:"proxyProtocol"`
				Headers       map[string]any `json:"headers"`
			} `json:"settings"`
			StreamSettings struct {
				Finalmask struct {
					TCP []struct {
						Type string `json:"type"`
					} `json:"tcp"`
				} `json:"finalmask"`
			} `json:"streamSettings"`
		}
		// A field of an unexpected type is skipped, and the rest is still read.
		_ = json.Unmarshal(raw, &outbound)
		via, _, _ := strings.Cut(outbound.SendThrough, "/")
		via = strings.TrimSpace(via)
		proxyMask := false
		for _, mask := range outbound.StreamSettings.Finalmask.TCP {
			proxyMask = proxyMask || strings.EqualFold(mask.Type, "proxy-protocol")
		}
		// The HTTP outbound fills {{.Source}} in its headers with the client's address.
		templated := strings.EqualFold(outbound.Protocol, "http") && strings.Contains(fmt.Sprint(outbound.Settings.Headers), ".Source")
		if via == "origin" || via == "srcip" || outbound.Settings.ProxyProtocol > 0 || proxyMask || templated {
			return outbound.Tag, true
		}
	}
	return "", false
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
