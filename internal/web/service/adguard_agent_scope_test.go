package service

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
)

// The lists are compiled into geo files of the panel's own asset folder. The rule that names one must
// reach the panel's own core, and no agent node's config, which would otherwise ask its core for a
// category it does not hold (the panel sends an agent a geo file only while the agent lacks the name,
// so a refreshed list could never reach it).
func TestAdGuardRuleReachesThePanelsCoreAndNoAgentConfig(t *testing.T) {
	setupSettingTestDB(t)
	source := adGuardServer(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "||ads.example^")
	})
	const template = `{"adGuardLists":[%q],"outbounds":[{"tag":"direct","protocol":"freedom"},{"tag":"blocked","protocol":"blackhole"}],` +
		`"routing":{"domainStrategy":"AsIs","rules":[{"outboundTag":"direct","network":"tcp"}]}}`
	if err := (&XraySettingService{}).SaveXraySetting(fmt.Sprintf(template, source+"/list")); err != nil {
		t.Fatal(err)
	}

	panelCfg, err := (&XrayService{}).GetXrayConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(panelCfg.RouterConfig), `"ext:geosite_3xui_adguard_`) {
		t.Fatalf("the panel's own core lost the blocklist rule: %s", panelCfg.RouterConfig)
	}

	for name, scope := range map[string]configScope{
		"an agent without node tags": {agent: true},
		"an agent with node tags":    {agent: true, tags: []string{"eu"}},
	} {
		agentCfg, _, _, err := (&XrayService{}).newConfigFromTemplate(database.GetDB(), scope)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(agentCfg.RouterConfig), "ext:") || strings.Contains(string(agentCfg.RouterConfig), "geosite_3xui_adguard") {
			t.Fatalf("%s got the blocklist rule, whose geo file it does not hold: %s", name, agentCfg.RouterConfig)
		}
	}
}
