package service

import (
	"encoding/json"
	"fmt"

	"github.com/mhsanaei/3x-ui/v3/internal/amneziawg"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/openvpn"
	"github.com/mhsanaei/3x-ui/v3/internal/util/json_util"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// GetAgentConfig is the whole Xray config an agent node runs: the template with the rules and outbounds
// its tags pick, the subscription outbounds and its own enabled inbounds, and nothing only the master can serve.
func (s *XrayService) GetAgentConfig(nodeID int) (*xray.Config, error) {
	tags, err := (&NodeService{}).AgentTags(nodeID)
	if err != nil {
		return nil, err
	}
	db := database.GetDB()
	xrayConfig, left, templateConfig, err := s.newConfigFromTemplate(db, configScope{agent: true, tags: tags})
	if err != nil {
		return nil, err
	}
	if err := inertTunnelOutbounds(xrayConfig); err != nil {
		return nil, err
	}
	inbounds, err := s.inboundService.GetInboundsByNode(nodeID)
	if err != nil {
		return nil, err
	}
	for _, inbound := range inbounds {
		if !inbound.Enable || !isAgentEligibleProtocol(inbound.Protocol) {
			continue
		}
		// A restored/hand-edited unsafe row is left out, not allowed to take the agent's whole config down.
		if err := validateShadowsocksReality(inbound); err != nil {
			logger.Warningf("Agent config: skipping inbound %d: %v", inbound.Id, err)
			continue
		}
		inboundConfig, _, err := s.renderInboundConfig(db, inbound)
		if err != nil {
			return nil, err
		}
		xrayConfig.InboundConfigs = append(xrayConfig.InboundConfigs, *inboundConfig)
	}
	xrayConfig.InboundConfigs = dropInboundsRefusedByXDrive(xrayConfig.InboundConfigs)
	if err := mergeActiveSubscriptionOutbounds(db, xrayConfig, templateConfig, false); err != nil {
		return nil, err
	}
	// An agent hosts no tunnel, so a subscribed amneziawg or openvpn outbound goes inert like the template's.
	if err := inertTunnelOutbounds(xrayConfig); err != nil {
		return nil, err
	}
	tunnels, awaited, err := s.clientTunnels(db, xrayConfig, left, &nodeID)
	if err != nil {
		return nil, err
	}
	notes := append(awaited, expandSecondFallbacks(xrayConfig, left, tunnels)...)
	notes = append(notes, repairLeftOut(xrayConfig, left)...)
	notes = append(notes, leaveNodesOutOfBalancers(xrayConfig)...)
	xrayConfig.RouterConfig = dropRefusedScript(xrayConfig.RouterConfig, "routing", routingScriptRefused)
	xrayConfig.DNSConfig = dropRefusedScript(xrayConfig.DNSConfig, "dns", dnsScriptRefused)
	if note := bridgeBalancerFallbacks(xrayConfig, agentHopBasePort, tunnels); note != "" {
		notes = append(notes, note)
	}
	setAgentConfigProblem(nodeID, adjustedConfigProblem(notes))
	return xrayConfig, nil
}

// RenderAgentConfig is GetAgentConfig as the bytes the agent is sent and hashes.
func (s *XrayService) RenderAgentConfig(nodeID int) ([]byte, error) {
	xrayConfig, err := s.GetAgentConfig(nodeID)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(xrayConfig, "", "  ")
}

// inertTunnelOutbounds makes the outbounds an agent cannot host inert: the panel runs an amneziawg tunnel through a
// socks bridge and an openvpn client in its own process, and the core of an agent knows neither.
func inertTunnelOutbounds(cfg *xray.Config) error {
	if err := inertOutbounds(cfg, "amneziawg", amneziawg.IsAmneziaWGOutbound); err != nil {
		return err
	}
	return inertOutbounds(cfg, "openvpn", func(raw []byte) bool { return openvpn.IsOutbound(raw) })
}

// inertOutbounds swaps each outbound that matches for a same-tag blackhole, so that the rules and balancers that
// name it stay valid and what they send there goes nowhere.
func inertOutbounds(cfg *xray.Config, name string, matches func([]byte) bool) error {
	if len(cfg.OutboundConfigs) == 0 {
		return nil
	}
	var outbounds []json.RawMessage
	if err := json.Unmarshal(cfg.OutboundConfigs, &outbounds); err != nil {
		return err
	}
	changed := false
	for i, raw := range outbounds {
		if !matches(raw) {
			continue
		}
		var probe struct {
			Tag string `json:"tag"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil || probe.Tag == "" {
			return fmt.Errorf("%s outbound %d: tag must be a non-empty string", name, i)
		}
		replacement, err := json.Marshal(map[string]string{"protocol": "blackhole", "tag": probe.Tag})
		if err != nil {
			return err
		}
		outbounds[i] = replacement
		changed = true
	}
	if !changed {
		return nil
	}
	raw, err := json.Marshal(outbounds)
	if err != nil {
		return err
	}
	cfg.OutboundConfigs = json_util.RawMessage(raw)
	return nil
}
