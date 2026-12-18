package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
)

// The asset store lists a category in lower case, whatever case the compiler wrote.
var adGuardTokenPattern = regexp.MustCompile(`(?i)ext:geosite_3xui_adguard_[0-9a-f]{32}\.dat:block-[0-9a-f]+`)

// importedAdGuardTemplate saves a template with one imported list and the given outbounds, and answers the
// token of the blocklist as a core reads it.
func importedAdGuardTemplate(t *testing.T, outbounds string) string {
	t.Helper()
	return importedAdGuardTemplateRouting(t, outbounds, `{"domainStrategy":"AsIs","rules":[{"outboundTag":"direct","network":"tcp"}]}`)
}

// importedAdGuardTemplateRouting is importedAdGuardTemplate for a template with the given routing section.
func importedAdGuardTemplateRouting(t *testing.T, outbounds, routing string) string {
	t.Helper()
	setupSettingTestDB(t)
	source := adGuardServer(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "||ads.example^")
	})
	const template = `{"adGuardLists":[%q],"outbounds":%s,"routing":%s}`
	if err := (&XraySettingService{}).SaveXraySetting(fmt.Sprintf(template, source+"/list", outbounds, routing)); err != nil {
		t.Fatal(err)
	}
	panelCfg, err := (&XrayService{}).GetXrayConfig()
	if err != nil {
		t.Fatal(err)
	}
	token := adGuardTokenPattern.FindString(string(panelCfg.RouterConfig))
	if token == "" {
		t.Fatalf("the panel's own core lost the blocklist rule: %s", panelCfg.RouterConfig)
	}
	return token
}

// The rule names a geo file of the panel's asset folder, which the panel sends to an agent with its config (and sends
// again when the list refreshes), so every agent config carries the rule the panel's own core does.
func TestAdGuardRuleReachesThePanelsCoreAndEveryAgentConfig(t *testing.T) {
	token := importedAdGuardTemplate(t, `[{"tag":"direct","protocol":"freedom"},{"tag":"blocked","protocol":"blackhole"}]`)
	file := strings.Split(token, ":")[1]

	for name, scope := range map[string]configScope{
		"an agent without node tags": {agent: true},
		"an agent with node tags":    {agent: true, tags: []string{"eu"}},
	} {
		agentCfg, _, _, err := (&XrayService{}).newConfigFromTemplate(database.GetDB(), scope)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := adGuardTokenPattern.FindString(string(agentCfg.RouterConfig)); got != token {
			t.Fatalf("%s reads %q, want the token of the panel's core %q: %s", name, got, token, agentCfg.RouterConfig)
		}
		body, err := json.Marshal(agentCfg)
		if err != nil {
			t.Fatal(err)
		}
		if names, _ := agentGeoFilesNeeded(body); !slices.Contains(names, file) {
			t.Fatalf("%s: the files its config needs are %q, want %s among them, so that the panel sends it", name, names, file)
		}
	}
}

// A template whose routing holds no rule is no reason to leave the lists out of a config, the panel's own or an agent's.
func TestAdGuardRuleReachesAConfigWhoseTemplateHasNoRoutingRules(t *testing.T) {
	const outbounds = `[{"tag":"direct","protocol":"freedom"},{"tag":"blocked","protocol":"blackhole"}]`
	for _, routing := range []string{`{"domainStrategy":"AsIs","rules":[]}`, `{"domainStrategy":"AsIs"}`, `null`} {
		t.Run(routing, func(t *testing.T) {
			// The helper has the panel's own core read the rule back, and fails when it does not.
			token := importedAdGuardTemplateRouting(t, outbounds, routing)
			agentCfg, _, _, err := (&XrayService{}).newConfigFromTemplate(database.GetDB(), configScope{agent: true})
			if err != nil {
				t.Fatal(err)
			}
			if got := adGuardTokenPattern.FindString(string(agentCfg.RouterConfig)); got != token {
				t.Fatalf("an agent config reads %q, want %q: %s", got, token, agentCfg.RouterConfig)
			}
		})
	}
}

// An agent that a nodeTags filter leaves without the blocked outbound still blocks the matches: they go to the
// blackhole that stands in for a missing outbound, as for any rule whose outbound the node lacks.
func TestAdGuardRuleOfAnAgentWithoutTheBlockedOutboundGoesToTheBlackhole(t *testing.T) {
	token := importedAdGuardTemplate(t, `[{"tag":"direct","protocol":"freedom"},{"tag":"blocked","protocol":"blackhole","nodeTags":["eu"]}]`)

	ruleTarget := func(tags []string) string {
		t.Helper()
		cfg, left, _, err := (&XrayService{}).newConfigFromTemplate(database.GetDB(), configScope{agent: true, tags: tags})
		if err != nil {
			t.Fatal(err)
		}
		repairLeftOut(cfg, left)
		var routing struct {
			Rules []struct {
				Domain      []string `json:"domain"`
				OutboundTag string   `json:"outboundTag"`
			} `json:"rules"`
		}
		if err := json.Unmarshal(cfg.RouterConfig, &routing); err != nil {
			t.Fatal(err)
		}
		for _, rule := range routing.Rules {
			if slices.Contains(rule.Domain, token) {
				return rule.OutboundTag
			}
		}
		t.Fatalf("an agent tagged %q has no blocklist rule: %s", tags, cfg.RouterConfig)
		return ""
	}
	if got := ruleTarget([]string{"eu"}); got != "blocked" {
		t.Fatalf("an agent that has the blocked outbound sends the matches to %q, want blocked", got)
	}
	if got := ruleTarget([]string{"us"}); got != missingOutboundTag {
		t.Fatalf("an agent without the blocked outbound sends the matches to %q, want the blackhole %q", got, missingOutboundTag)
	}
}
