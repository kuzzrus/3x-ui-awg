package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/xtls/xray-core/infra/conf"

	"github.com/mhsanaei/3x-ui/v3/internal/amneziawgnet"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	wgutil "github.com/mhsanaei/3x-ui/v3/internal/util/wireguard"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func seedAgentRow(t *testing.T, name string) int {
	t.Helper()
	node := &model.Node{Name: name, Kind: model.NodeKindAgent, Address: "192.0.2.10", Port: 8443, Enable: true}
	if err := database.GetDB().Create(node).Error; err != nil {
		t.Fatalf("seed node %s: %v", name, err)
	}
	return node.Id
}

func seedInboundOn(t *testing.T, nodeID *int, tag string, protocol model.Protocol, enable bool, clients []model.Client) *model.Inbound {
	t.Helper()
	in := &model.Inbound{
		Tag:      tag,
		Enable:   enable,
		Port:     40000 + len(tag),
		Protocol: protocol,
		Settings: `{"clients":[],"decryption":"none"}`,
		NodeID:   nodeID,
	}
	if err := database.GetDB().Create(in).Error; err != nil {
		t.Fatalf("create inbound %s: %v", tag, err)
	}
	if err := (&ClientService{}).SyncInbound(nil, in.Id, clients); err != nil {
		t.Fatalf("SyncInbound %s: %v", tag, err)
	}
	return in
}

func inboundTags(cfg *xray.Config) []string {
	tags := make([]string, 0, len(cfg.InboundConfigs))
	for _, in := range cfg.InboundConfigs {
		tags = append(tags, in.Tag)
	}
	slices.Sort(tags)
	return tags
}

func TestGetAgentConfigHoldsOnlyTheNodesOwnInbounds(t *testing.T) {
	setupSettingTestDB(t)
	mine, other := seedAgentRow(t, "mine"), seedAgentRow(t, "other")
	live := []model.Client{
		{Email: "live@x", ID: "11111111-1111-1111-1111-111111111111", Enable: true},
		{Email: "off@x", ID: "22222222-2222-2222-2222-222222222222", Enable: true},
	}
	seedInboundOn(t, &mine, "n1-vless-a", model.VLESS, true, live)
	seedInboundOn(t, &mine, "n1-vless-off", model.VLESS, false, nil)
	seedInboundOn(t, &other, "n2-vless-b", model.VLESS, true, nil)
	seedInboundOn(t, nil, "local-vless", model.VLESS, true, nil)
	seedInboundOn(t, &mine, "n1-mtproto", model.MTProto, true, nil)
	disableClients(t, "off@x")

	cfg, err := (&XrayService{}).GetAgentConfig(mine)
	if err != nil {
		t.Fatalf("GetAgentConfig: %v", err)
	}
	if got, want := inboundTags(cfg), []string{"api", "n1-vless-a"}; !slices.Equal(got, want) {
		t.Fatalf("inbounds = %v, want the template's api inbound and the node's one enabled, eligible inbound: %v", got, want)
	}

	var emitted map[string]any
	for _, in := range cfg.InboundConfigs {
		if in.Tag == "n1-vless-a" {
			if err := json.Unmarshal([]byte(in.Settings), &emitted); err != nil {
				t.Fatal(err)
			}
		}
	}
	clients, _ := emitted["clients"].([]any)
	if len(clients) != 1 || clients[0].(map[string]any)["email"] != "live@x" {
		t.Fatalf("clients = %#v, want only the enabled one", emitted["clients"])
	}
}

func TestGetAgentConfigLeavesOutWhatOnlyTheMasterCanServe(t *testing.T) {
	setupSettingTestDB(t)
	node := seedAgentRow(t, "agent")
	if err := (&SettingService{}).SetPanelOutbound("direct"); err != nil {
		t.Fatal(err)
	}

	svc := &XrayService{}
	local, err := svc.GetXrayConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(inboundTags(local), PanelEgressInboundTag) {
		t.Fatalf("setup: the master's own config has no %s inbound: %v", PanelEgressInboundTag, inboundTags(local))
	}

	agent, err := svc.GetAgentConfig(node)
	if err != nil {
		t.Fatal(err)
	}
	if got := inboundTags(agent); slices.Contains(got, PanelEgressInboundTag) {
		t.Fatalf("the agent's config carries the master's panel egress: %v", got)
	}
}

// An agent's core refuses what the panel's does since xray-core 26.10.17, and a config it refuses stops
// every inbound of the node, so the agent's config leaves out the same: an XDRIVE inbound without encryption and the Lua scripts.
func TestGetAgentConfigLeavesOutWhatTheNewCoreRefuses(t *testing.T) {
	setupSettingTestDB(t)
	node := seedAgentRow(t, "agent")
	seedInboundOn(t, &node, "n1-vless", model.VLESS, true, nil)
	seedInboundOn(t, &node, "n1-drive", model.VLESS, true, nil)
	if err := database.GetDB().Model(&model.Inbound{}).Where("tag = ?", "n1-drive").
		Update("stream_settings", `{"network":"xdrive","security":"none","xdriveSettings":{"service":"local","remoteFolder":"/tmp/shared"}}`).Error; err != nil {
		t.Fatalf("set stream: %v", err)
	}
	template := `{"outbounds":[{"protocol":"freedom","tag":"direct"}],
		"routing":{"domainStrategy":"AsIs","script":"route.lua","rules":[{"type":"field","inboundTag":["api"],"outboundTag":"api"}]},
		"dns":{"script":"dns.lua","servers":[{"address":"1.1.1.1","domains":["example.com"]}]}}`
	if err := (&SettingService{}).saveSetting("xrayTemplateConfig", template); err != nil {
		t.Fatalf("seed template: %v", err)
	}

	cfg, err := (&XrayService{}).GetAgentConfig(node)
	if err != nil {
		t.Fatalf("GetAgentConfig: %v", err)
	}
	if got := inboundTags(cfg); !slices.Contains(got, "n1-vless") || slices.Contains(got, "n1-drive") {
		t.Fatalf("inbounds = %v, want the plain one and not the XDRIVE inbound without encryption", got)
	}
	router := new(conf.RouterConfig)
	if err := json.Unmarshal(cfg.RouterConfig, router); err != nil {
		t.Fatalf("decode routing: %v", err)
	}
	if _, err := router.Build(); err != nil {
		t.Fatalf("xray-core refuses the agent's routing: %v", err)
	}
	dns := new(conf.DNSConfig)
	if err := json.Unmarshal(cfg.DNSConfig, dns); err != nil {
		t.Fatalf("decode dns: %v", err)
	}
	if _, err := dns.Build(); err != nil {
		t.Fatalf("xray-core refuses the agent's dns: %v", err)
	}
}

func TestRenderAgentConfigIsTheSameBytesEveryTime(t *testing.T) {
	setupSettingTestDB(t)
	node := seedAgentRow(t, "agent")
	for i, email := range []string{"a@x", "b@x", "c@x"} {
		seedInboundOn(t, &node, "n1-in-"+email, model.VLESS, true, []model.Client{
			{Email: email, ID: "3333333" + string(rune('0'+i)) + "-3333-3333-3333-333333333333", Enable: true},
		})
	}

	svc := &XrayService{}
	first, err := svc.RenderAgentConfig(node)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		again, err := svc.RenderAgentConfig(node)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, again) {
			t.Fatal("rendering the same state twice gave different bytes, so the master would push on every tick")
		}
	}
}

// The master bridges an amneziawg outbound through a socks password that is new with every
// master process; an agent has no such sidecar, so its render must not carry it.
func TestGetAgentConfigMakesAnAmneziaWGOutboundInert(t *testing.T) {
	setupSettingTestDB(t)
	node := seedAgentRow(t, "agent")
	settings := &SettingService{}
	template, err := settings.GetXrayConfigTemplate()
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(template), &parsed); err != nil {
		t.Fatal(err)
	}
	parsed["outbounds"] = append(parsed["outbounds"].([]any),
		map[string]any{"protocol": "amneziawg", "tag": "awg-hop", "settings": map[string]any{"secretKey": "x"}})
	raw, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.saveSetting("xrayTemplateConfig", string(raw)); err != nil {
		t.Fatal(err)
	}

	protocolOf := func(cfg *xray.Config, tag string) string {
		var outbounds []struct{ Protocol, Tag string }
		if err := json.Unmarshal(cfg.OutboundConfigs, &outbounds); err != nil {
			t.Fatal(err)
		}
		for _, out := range outbounds {
			if out.Tag == tag {
				return out.Protocol
			}
		}
		return ""
	}
	svc := &XrayService{}
	master, err := svc.GetXrayConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got := protocolOf(master, "awg-hop"); got != "socks" {
		t.Fatalf("setup: the master bridges the outbound as %q, want socks", got)
	}

	agent, err := svc.GetAgentConfig(node)
	if err != nil {
		t.Fatal(err)
	}
	if got := protocolOf(agent, "awg-hop"); got != "blackhole" {
		t.Fatalf("the agent's outbound is %q, want a blackhole that keeps the tag", got)
	}
	body, err := svc.RenderAgentConfig(node)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), amneziawgnet.SocksPassword()) {
		t.Fatal("the agent's render carries the master's per-process socks password")
	}
}

// A refresh keeps a subscribed amneziawg outbound now, and an agent hosts no tunnel for it.
func TestGetAgentConfigMakesASubscribedAmneziaWGOutboundInert(t *testing.T) {
	setupSettingTestDB(t)
	node := seedAgentRow(t, "agent")
	priv, pub, err := wgutil.GenerateWireguardKeypair()
	if err != nil {
		t.Fatal(err)
	}
	conf := "[Interface]\nPrivateKey = " + priv + "\nAddress = 10.8.1.2/32\nJc = 4\nJmin = 10\nJmax = 50\nS1 = 30\nS2 = 40\n" +
		"H1 = 1\nH2 = 2\nH3 = 3\nH4 = 4\n# awg\n[Peer]\nPublicKey = " + pub + "\nAllowedIPs = 0.0.0.0/0\nEndpoint = 8.8.8.8:51820"
	subID := serveOutboundSubscription(t, "p-", func(int) string {
		return "vpn://" + base64.RawURLEncoding.EncodeToString([]byte(conf))
	})
	obs, err := (&OutboundSubscriptionService{}).Refresh(subID)
	if err != nil || len(obs) != 1 {
		t.Fatalf("Refresh = %v, %v, want the amneziawg outbound kept", obs, err)
	}
	tag, _ := obs[0].(map[string]any)["tag"].(string)
	if err := database.GetDB().Model(&model.OutboundSubscription{}).Where("id = ?", subID).Update("enabled", true).Error; err != nil {
		t.Fatalf("enable: %v", err)
	}

	agent, err := (&XrayService{}).GetAgentConfig(node)
	if err != nil {
		t.Fatal(err)
	}
	var outbounds []struct{ Protocol, Tag string }
	if err := json.Unmarshal(agent.OutboundConfigs, &outbounds); err != nil {
		t.Fatal(err)
	}
	for _, out := range outbounds {
		if out.Tag == tag {
			if out.Protocol != "blackhole" {
				t.Fatalf("the agent's subscribed outbound is %q, want a blackhole that keeps the tag", out.Protocol)
			}
			return
		}
	}
	t.Fatalf("outbound %q missing from the agent config", tag)
}

// The panel runs an openvpn outbound in its own process behind a bridge, and the core of an agent does not know the
// protocol at all, so the config it is sent keeps the tag as a blackhole instead of a line its core would refuse.
func TestGetAgentConfigMakesAnOpenVPNOutboundInert(t *testing.T) {
	setupSettingTestDB(t)
	node := seedAgentRow(t, "agent")
	settings := &SettingService{}
	template, err := settings.GetXrayConfigTemplate()
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(template), &parsed); err != nil {
		t.Fatal(err)
	}
	parsed["outbounds"] = append(parsed["outbounds"].([]any),
		map[string]any{"protocol": "OpenVPN", "tag": "ovpn-hop", "settings": map[string]any{"profile": "client\ndev tun\n"}})
	raw, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.saveSetting("xrayTemplateConfig", string(raw)); err != nil {
		t.Fatal(err)
	}

	svc := &XrayService{}
	agent, err := svc.GetAgentConfig(node)
	if err != nil {
		t.Fatal(err)
	}
	var outbounds []struct{ Protocol, Tag string }
	if err := json.Unmarshal(agent.OutboundConfigs, &outbounds); err != nil {
		t.Fatal(err)
	}
	var got string
	for _, out := range outbounds {
		if out.Tag == "ovpn-hop" {
			got = out.Protocol
		}
	}
	if got != "blackhole" {
		t.Fatalf("the agent's outbound is %q, want a blackhole that keeps the tag", got)
	}
	body, err := svc.RenderAgentConfig(node)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(body)), "openvpn") || strings.Contains(string(body), "dev tun") {
		t.Fatal("the agent's render carries the openvpn outbound or its profile")
	}
}

// The shared rules that a master sent to this panel are for its own core. An agent node that this panel serves is
// not one of that master's nodes: it takes its routing from the template alone, whatever the master asked of the panel.
func TestGetAgentConfigLeavesOutTheRulesAMasterSentToThisPanel(t *testing.T) {
	setupSettingTestDB(t)
	node := seedAgentRow(t, "agent")
	const sent = `[{"type":"field","domain":["geosite:category-ads-all"],"outboundTag":"blocked"}]`
	if err := database.GetDB().Create(&model.MasterRouting{MasterGuid: "upper-master", Rules: sent, Hash: "h"}).Error; err != nil {
		t.Fatal(err)
	}

	svc := &XrayService{}
	own, err := svc.GetXrayConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(own.RouterConfig), "geosite:category-ads-all") {
		t.Fatalf("setup: the panel's own core lost the master's rule: %s", own.RouterConfig)
	}
	agent, err := svc.GetAgentConfig(node)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(agent.RouterConfig), "geosite:category-ads-all") {
		t.Fatalf("the agent got a rule that a master sent to the panel: %s", agent.RouterConfig)
	}
}
