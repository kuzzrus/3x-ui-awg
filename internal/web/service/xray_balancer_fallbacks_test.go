package service

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func balancerWithTwoFallbacks() map[string]any {
	return map[string]any{
		"tag": "ee-lv", "selector": []any{"lv_up"}, "strategy": map[string]any{"type": "leastPing"},
		"fallbackTag": "ee_up", "fallbackTag2": "wireproxy",
	}
}

func useObservatory(t *testing.T, observatory any) {
	t.Helper()
	editTemplate(t, func(template map[string]any) { template["observatory"] = observatory })
}

// bothCores are the two builds a template goes through: the panel's own core and an agent's.
func bothCores(node int) map[string]func() (*xray.Config, error) {
	svc := &XrayService{}
	return map[string]func() (*xray.Config, error){
		"panel": svc.GetXrayConfig,
		"agent": func() (*xray.Config, error) { return svc.GetAgentConfig(node) },
	}
}

func outboundNamed(t *testing.T, cfg *xray.Config, tag string) map[string]any {
	t.Helper()
	var list []map[string]any
	if err := json.Unmarshal(cfg.OutboundConfigs, &list); err != nil {
		t.Fatal(err)
	}
	for _, outbound := range list {
		if outbound["tag"] == tag {
			return outbound
		}
	}
	t.Fatalf("the config has no outbound %q", tag)
	return nil
}

func inboundNamed(cfg *xray.Config, tag string) *xray.InboundConfig {
	for i := range cfg.InboundConfigs {
		if cfg.InboundConfigs[i].Tag == tag {
			return &cfg.InboundConfigs[i]
		}
	}
	return nil
}

func TestSecondFallbackReachesThePanelsCoreAndAnAgents(t *testing.T) {
	setupSettingTestDB(t)
	node := seedAgentRow(t, "agent")
	addTemplateOutbounds(t, hop("lv_up", nil), hop("ee_up", nil), hop("wireproxy", nil))
	useBalancers(t, []any{balancerWithTwoFallbacks()}, ruleToBalancer("example.com", "ee-lv"))
	useObservatory(t, map[string]any{"subjectSelector": []any{"lv_up"}, "probeURL": "https://www.google.com/generate_204"})

	const step = "_bl_2_ee-lv"
	for name, build := range bothCores(node) {
		t.Run(name, func(t *testing.T) {
			cfg, err := build()
			if err != nil {
				t.Fatal(err)
			}
			main := balancerNamed(t, cfg, "ee-lv")
			if main["fallbackTag"] != step || main["fallbackTag2"] != nil {
				t.Fatalf("the balancer the core got is %v", main)
			}
			want := map[string]any{"tag": step, "selector": []any{"ee_up"}, "strategy": map[string]any{"type": "leastPing"}, "fallbackTag": "wireproxy"}
			if got := balancerNamed(t, cfg, step); !reflect.DeepEqual(got, want) {
				t.Fatalf("the second step is %v, want %v", got, want)
			}
			port := map[string]int{"panel": 62850, "agent": 62950}[name]
			link := outboundNamed(t, cfg, step)
			settings, _ := link["settings"].(map[string]any)
			id, _ := settings["id"].(string)
			wantLink := map[string]any{"tag": step, "protocol": "vless", "settings": map[string]any{
				"address": "127.0.0.1", "port": float64(port), "id": id, "encryption": "none",
			}}
			if uuid.Validate(id) != nil || !reflect.DeepEqual(link, wantLink) {
				t.Fatalf("the hop's outbound is %v, want %v", link, wantLink)
			}
			in := inboundNamed(cfg, step)
			if in == nil || in.Port != port || in.Protocol != "vless" || string(in.Listen) != `"127.0.0.1"` {
				t.Fatalf("the hop's inbound is %+v", in)
			}
			if want := `{"clients":[{"id":"` + id + `"}],"decryption":"none"}`; string(in.Settings) != want {
				t.Fatalf("the hop's inbound takes %s, want %s", in.Settings, want)
			}
			rules, _ := routingOf(t, cfg)["rules"].([]any)
			wantRule := map[string]any{"type": "field", "inboundTag": []any{step}, "balancerTag": step}
			if !reflect.DeepEqual(rules[0], wantRule) {
				t.Fatalf("the first rule is %v, want %v", rules[0], wantRule)
			}
			var observatory struct {
				SubjectSelector []string `json:"subjectSelector"`
			}
			if err := json.Unmarshal(cfg.Observatory, &observatory); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(observatory.SubjectSelector, []string{"lv_up", "ee_up"}) {
				t.Fatalf("the observatory probes %v", observatory.SubjectSelector)
			}
		})
	}

	// A hand-edited template may hold a null observatory, which must not take the panel down.
	useObservatory(t, nil)
	if _, err := (&XrayService{}).GetXrayConfig(); err != nil {
		t.Fatal(err)
	}
}

func TestSecondFallbackTakesTheFirstOnesPlaceOnACoreWithoutIt(t *testing.T) {
	setupSettingTestDB(t)
	node := seedAgentRow(t, "agent")
	t.Cleanup(func() { setAgentConfigProblem(node, "") })
	addTemplateOutbounds(t, hop("lv_up", nil), hop("ee_up", map[string]any{"nodeTags": []any{"eu"}}), hop("wireproxy", nil))
	useBalancers(t, []any{balancerWithTwoFallbacks()}, ruleToBalancer("example.com", "ee-lv"))
	useObservatory(t, map[string]any{"subjectSelector": []any{"lv_up"}})

	for name, build := range bothCores(node) {
		t.Run(name, func(t *testing.T) {
			cfg, err := build()
			if err != nil {
				t.Fatal(err)
			}
			if got := balancerNamed(t, cfg, "ee-lv")["fallbackTag"]; got != "wireproxy" {
				t.Fatalf("the balancer falls back to %v, want the second fallback", got)
			}
			if got := balancerFallbackTags(cfg)["ee-lv"]; got != "wireproxy" {
				t.Fatalf("the page is told the balancer falls back to %q", got)
			}
			if in := inboundNamed(cfg, "_bl_2_ee-lv"); in != nil {
				t.Fatalf("a hop was built for a step the core does not have: %+v", in)
			}
		})
	}
	if problem := agentConfigProblem(node); !strings.Contains(problem, `its second fallback "wireproxy" takes that place`) {
		t.Fatalf("the node's row says %q", problem)
	}
}

// A fallback that nothing carries, a subscription outbound that is gone for one, leaves no step behind: a step into
// it would charge the client twice.
func TestAFallbackThatNothingCarriesLeavesNoStep(t *testing.T) {
	for _, tc := range []struct{ name, first, second string }{
		{"first fallback", "sub-gone", "direct"},
		{"second fallback", "direct", "sub-gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupSettingTestDB(t)
			node := seedAgentRow(t, "agent")
			t.Cleanup(func() { setAgentConfigProblem(node, "") })
			addTemplateOutbounds(t, hop("lv_up", nil))
			useBalancers(t, []any{map[string]any{
				"tag": "lv", "selector": []any{"lv_up"}, "fallbackTag": tc.first, "fallbackTag2": tc.second,
			}})
			for name, build := range bothCores(node) {
				cfg, err := build()
				if err != nil {
					t.Fatal(err)
				}
				step := balancerNamed(t, cfg, "_bl_2_lv")
				if got := balancerNamed(t, cfg, "lv")["fallbackTag"]; step != nil || got != "direct" {
					t.Fatalf("%s: the balancer falls back to %v, with the step %v", name, got, step)
				}
			}
		})
	}
}

// The hop must not take a port an inbound has, its rule must stand before a master's catch-all, and a loopback the
// operator wrote for something else stays one.
func TestLoopbackHopKeepsClearOfTheRestOfTheConfig(t *testing.T) {
	setupSettingTestDB(t)
	addTemplateOutbounds(t, hop("ee_up", nil),
		map[string]any{"tag": "_bl_ee-wp", "protocol": "loopback", "settings": map[string]any{"inboundTag": "_bl_ee-wp"}},
		map[string]any{"tag": "mine", "protocol": "loopback", "settings": map[string]any{"inboundTag": "mine"}})
	editTemplate(t, func(template map[string]any) {
		template["inbounds"] = append(template["inbounds"].([]any),
			map[string]any{"tag": "taken", "listen": "127.0.0.1", "port": 62850, "protocol": "socks", "settings": map[string]any{}})
	})
	useBalancers(t, []any{map[string]any{"tag": "ee-wp", "selector": []any{"ee_up"}}},
		map[string]any{"type": "field", "inboundTag": []any{"_bl_ee-wp"}, "balancerTag": "ee-wp"},
		map[string]any{"type": "field", "inboundTag": []any{"mine"}, "outboundTag": "ee_up"})
	pushed := model.MasterRouting{MasterGuid: "master", Rules: `[{"type":"field","network":"tcp,udp","outboundTag":"direct"}]`, Hash: "h"}
	if err := database.GetDB().Create(&pushed).Error; err != nil {
		t.Fatal(err)
	}

	cfg, err := (&XrayService{}).GetXrayConfig()
	if err != nil {
		t.Fatal(err)
	}
	if in := inboundNamed(cfg, "_bl_ee-wp"); in == nil || in.Port != 62851 {
		t.Fatalf("the hop's inbound is %+v, want it on the next free port", in)
	}
	rules, _ := routingOf(t, cfg)["rules"].([]any)
	if first, _ := rules[0].(map[string]any); !reflect.DeepEqual(first["inboundTag"], []any{"_bl_ee-wp"}) {
		t.Fatalf("the first rule is %v: a catch-all before the hop's rule takes its traffic", rules[0])
	}
	if got := outboundNamed(t, cfg, "mine")["protocol"]; got != "loopback" || inboundNamed(cfg, "mine") != nil {
		t.Fatalf("the operator's loopback became %v", got)
	}
}

// A hop takes the place of the client's address with its own, so an exit that uses that address keeps the loopback.
func TestAnExitThatUsesTheClientsAddressKeepsTheLoopback(t *testing.T) {
	for _, tc := range []struct {
		name    string
		exit    map[string]any
		bridged bool
	}{
		{"sends from the address the client reached", map[string]any{"sendThrough": "origin"}, false},
		{"sends from the client's address", map[string]any{"sendThrough": "srcip"}, false},
		{"tells it in a PROXY header", map[string]any{"settings": map[string]any{"proxyProtocol": 2}}, false},
		{"tells it through a mask", map[string]any{"streamSettings": map[string]any{
			"finalmask": map[string]any{"tcp": []any{map[string]any{"type": "proxy-protocol"}}},
		}}, false},
		{"tells it in a header", map[string]any{"protocol": "http", "settings": map[string]any{
			"address": "192.0.2.1", "port": 8080, "headers": map[string]any{"X-Real-IP": "{{.Source}}"},
		}}, false},
		{"sends from an address of its own", map[string]any{"sendThrough": "127.0.0.2"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupSettingTestDB(t)
			node := seedAgentRow(t, "agent")
			t.Cleanup(func() { setAgentConfigProblem(node, "") })
			addTemplateOutbounds(t, hop("ee_up", tc.exit),
				map[string]any{"tag": "_bl_ee-wp", "protocol": "loopback", "settings": map[string]any{"inboundTag": "_bl_ee-wp"}})
			useBalancers(t, []any{map[string]any{"tag": "ee-wp", "selector": []any{"ee_up"}}},
				map[string]any{"type": "field", "inboundTag": []any{"_bl_ee-wp"}, "balancerTag": "ee-wp"})

			want := map[bool]string{true: "vless", false: "loopback"}[tc.bridged]
			for name, build := range bothCores(node) {
				cfg, err := build()
				if err != nil {
					t.Fatal(err)
				}
				got := outboundNamed(t, cfg, "_bl_ee-wp")["protocol"]
				if got != want || (inboundNamed(cfg, "_bl_ee-wp") != nil) != tc.bridged {
					t.Fatalf("%s: the step is a %v, want a %s", name, got, want)
				}
			}
			if told := strings.Contains(agentConfigProblem(node), `outbound "ee_up" uses the client's address`); told == tc.bridged {
				t.Fatalf("the node's row says %q", agentConfigProblem(node))
			}
		})
	}
}

func TestOnlyWhatTheStepCanReachKeepsTheLoopback(t *testing.T) {
	fromClient := func(tag string) map[string]any { return hop(tag, map[string]any{"sendThrough": "origin"}) }
	tunnel := map[string]any{"tag": "office", "protocol": "vless", "settings": map[string]any{
		"address": "192.0.2.1", "port": 443, "id": "11111111-1111-4111-8111-111111111111", "encryption": "none",
		"reverse": map[string]any{"tag": "from-office"},
	}}
	everything := map[string]any{"type": "field", "network": "tcp,udp", "balancerTag": "lv-ee"}
	for _, tc := range []struct {
		name    string
		exit    map[string]any
		rules   []any
		bridged bool
	}{
		{
			"an exit no balancer reaches", fromClient("multi_ip"),
			[]any{map[string]any{"type": "field", "domain": []any{"example.com"}, "outboundTag": "multi_ip"}},
			true,
		},
		{"a dialer proxy behind the step", fromClient("front"), nil, false},
		{"a reverse tunnel with its own exit", tunnel, []any{
			map[string]any{"type": "field", "inboundTag": []any{"from-office"}, "outboundTag": "direct"}, everything,
		}, true},
		{"a reverse tunnel that the step takes", tunnel, []any{everything}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupSettingTestDB(t)
			node := seedAgentRow(t, "agent")
			t.Cleanup(func() { setAgentConfigProblem(node, "") })
			exit := map[string]any{}
			if tc.exit["tag"] == "front" {
				exit["streamSettings"] = map[string]any{"sockopt": map[string]any{"dialerProxy": "front"}}
			}
			addTemplateOutbounds(t, hop("ee_up", exit), tc.exit,
				map[string]any{"tag": "_bl_ee-wp", "protocol": "loopback", "settings": map[string]any{"inboundTag": "_bl_ee-wp"}})
			useBalancers(t, []any{
				map[string]any{"tag": "lv-ee", "selector": []any{"lv_up"}, "fallbackTag": "_bl_ee-wp"},
				map[string]any{"tag": "ee-wp", "selector": []any{"ee_up"}},
			}, append([]any{map[string]any{"type": "field", "inboundTag": []any{"_bl_ee-wp"}, "balancerTag": "ee-wp"}}, tc.rules...)...)

			want := map[bool]string{true: "vless", false: "loopback"}[tc.bridged]
			for name, build := range bothCores(node) {
				cfg, err := build()
				if err != nil {
					t.Fatal(err)
				}
				if got := outboundNamed(t, cfg, "_bl_ee-wp")["protocol"]; got != want {
					t.Fatalf("%s: the step is a %v, want a %s", name, got, want)
				}
			}
		})
	}
}

// The core makes the outbound of a client's reverse tunnel itself, and that tunnel hands the client's address on.
// A switched-off client's tunnel counts, as switching the client on rebuilds no config.
func TestAClientsReverseTunnelIsAnExit(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		switchedOff         bool
	}{
		{"first fallback", "office", "direct", false},
		{"first fallback of a switched-off client", "office", "direct", true},
		{"second fallback of a switched-off client", "direct", "office", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupSettingTestDB(t)
			node := seedAgentRow(t, "agent")
			addTemplateOutbounds(t, hop("lv_up", nil))
			useBalancers(t, []any{map[string]any{
				"tag": "lv", "selector": []any{"lv_up"}, "fallbackTag": tc.first, "fallbackTag2": tc.second,
			}})
			seedInboundOn(t, nil, "local-vless", model.VLESS, true, []model.Client{{
				Email: "office@x", ID: "11111111-1111-1111-1111-111111111111", Enable: true,
				Reverse: &model.ClientReverse{Tag: "office"},
			}})
			if tc.switchedOff {
				disableClients(t, "office@x")
			}

			// The core that hosts the client keeps the tunnel in the chain, behind a loopback.
			cfg, err := (&XrayService{}).GetXrayConfig()
			if err != nil {
				t.Fatal(err)
			}
			step := balancerNamed(t, cfg, "_bl_2_lv")
			if !reflect.DeepEqual(step["selector"], []any{tc.first}) || step["fallbackTag"] != tc.second {
				t.Fatalf("the second step is %v", step)
			}
			if got := outboundNamed(t, cfg, "_bl_2_lv")["protocol"]; got != "loopback" {
				t.Fatalf("the step is a %v, which loses the client's address", got)
			}

			// Any other core never gets that outbound.
			cfg, err = (&XrayService{}).GetAgentConfig(node)
			if err != nil {
				t.Fatal(err)
			}
			if step := balancerNamed(t, cfg, "_bl_2_lv"); step != nil || balancerNamed(t, cfg, "lv")["fallbackTag"] != "direct" {
				t.Fatalf("the agent has %v and %v", balancerNamed(t, cfg, "lv"), step)
			}
		})
	}
}

// A tunnel client is created through the core's API, which rebuilds nothing, so the panel has to notice the tunnel
// and restart the core where its balancers would do something else with it.
func TestAReverseTunnelThatChangesTheBalancersAsksForARestart(t *testing.T) {
	for _, tc := range []struct {
		name      string
		outbounds []map[string]any
		balancers []any
		rules     []any
	}{
		{"a fallback", []map[string]any{hop("lv_up", nil)}, []any{
			map[string]any{"tag": "lv", "selector": []any{"lv_up"}, "fallbackTag": "office", "fallbackTag2": "direct"},
		}, nil},
		{"the second balancer of a chain", []map[string]any{
			hop("lv_up", nil), {"tag": "_bl_rv", "protocol": "loopback", "settings": map[string]any{"inboundTag": "_bl_rv"}},
		}, []any{
			map[string]any{"tag": "lv", "selector": []any{"lv_up"}, "fallbackTag": "_bl_rv"},
			map[string]any{"tag": "rv", "selector": []any{"office"}},
		}, []any{map[string]any{"type": "field", "inboundTag": []any{"_bl_rv"}, "balancerTag": "rv"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupSettingTestDB(t)
			givenReverseTunnels.Store(nil)
			t.Cleanup(func() { givenReverseTunnels.Store(nil) })
			addTemplateOutbounds(t, tc.outbounds...)
			useBalancers(t, tc.balancers, tc.rules...)
			svc := &XrayService{}
			// start stands in for a restart: the core is given a config, and the panel records its tunnels.
			start := func() *xray.Config {
				t.Helper()
				cfg, err := svc.GetXrayConfig()
				if err != nil {
					t.Fatal(err)
				}
				givenReverseTunnels.Store(&cfg.ReverseTunnels)
				return cfg
			}
			tunnel := func(tag string) {
				seedInboundOn(t, nil, tag+"-vless", model.VLESS, true, []model.Client{{
					Email: tag + "@x", ID: uuid.NewString(), Enable: true, Reverse: &model.ClientReverse{Tag: tag},
				}})
			}

			running := start()
			tunnel("spare")
			if svc.reverseTunnelsChangeBalancing(running) {
				t.Fatal("a tunnel that no balancer uses asks for a restart")
			}
			tunnel("office")
			if !svc.reverseTunnelsChangeBalancing(running) {
				t.Fatal("a tunnel that a balancer uses asks for no restart")
			}
			if running = start(); svc.reverseTunnelsChangeBalancing(running) {
				t.Fatal("the restarted core is asked to restart again")
			}
		})
	}
}

func TestCheckXrayConfigRefusesASecondFallbackThatCannotWork(t *testing.T) {
	setupSettingTestDB(t)
	for _, tc := range []struct {
		name          string
		first, second any
		refused       bool
	}{
		{"no first fallback", nil, "blocked", true},
		{"the first is a balancer", "_bl_other", "blocked", true},
		{"the first once more", "direct", "direct", true},
		{"not a tag", "direct", []any{"blocked"}, true},
		{"another outbound", "direct", "blocked", false},
		{"left empty", "direct", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			balancer := map[string]any{"tag": "b", "selector": []any{"direct"}, "fallbackTag2": tc.second}
			if tc.first != nil {
				balancer["fallbackTag"] = tc.first
			}
			raw, err := json.Marshal(map[string]any{
				"outbounds": []any{hop("direct", nil), map[string]any{"tag": "blocked", "protocol": "blackhole"}},
				"routing":   map[string]any{"balancers": []any{balancer}},
			})
			if err != nil {
				t.Fatal(err)
			}
			err = (&XraySettingService{}).CheckXrayConfig(string(raw))
			refused := err != nil && strings.Contains(err.Error(), "balancer 1: fallbackTag2")
			if refused != tc.refused || (!tc.refused && err != nil) {
				t.Fatalf("CheckXrayConfig: %v", err)
			}
		})
	}
}
