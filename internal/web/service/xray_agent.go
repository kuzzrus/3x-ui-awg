package service

import (
	"encoding/json"
	"fmt"

	"github.com/mhsanaei/3x-ui/v3/internal/amneziawg"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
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
	if err := inertAmneziaWGOutbounds(xrayConfig); err != nil {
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
	// An agent hosts no tunnel, so a subscribed amneziawg outbound goes inert like the template's.
	if err := inertAmneziaWGOutbounds(xrayConfig); err != nil {
		return nil, err
	}
	notes := append(repairLeftOut(xrayConfig, left), leaveNodesOutOfBalancers(xrayConfig)...)
	setAgentConfigProblem(nodeID, adjustedConfigProblem(notes))
	xrayConfig.RouterConfig = dropRefusedScript(xrayConfig.RouterConfig, "routing", routingScriptRefused)
	xrayConfig.DNSConfig = dropRefusedScript(xrayConfig.DNSConfig, "dns", dnsScriptRefused)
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

// inertAmneziaWGOutbounds swaps each amneziawg outbound for a same-tag blackhole: the master's socks
// bridge needs a sidecar an agent lacks and a password that is new with every master process.
func inertAmneziaWGOutbounds(cfg *xray.Config) error {
	if len(cfg.OutboundConfigs) == 0 {
		return nil
	}
	var outbounds []json.RawMessage
	if err := json.Unmarshal(cfg.OutboundConfigs, &outbounds); err != nil {
		return err
	}
	changed := false
	for i, raw := range outbounds {
		if !amneziawg.IsAmneziaWGOutbound(raw) {
			continue
		}
		var probe struct {
			Tag string `json:"tag"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil || probe.Tag == "" {
			return fmt.Errorf("amneziawg outbound %d: tag must be a non-empty string", i)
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
