package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/util/json_util"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
	"github.com/mhsanaei/3x-ui/v3/internal/xray/geodata"
)

const testBlocklistName = "geosite_3xui_adguard_0123456789abcdef0123456789abcdef.dat"

// writeBlocklist compiles list as the panel does, stores it under the reserved name in dir as the master's upload
// does, and answers the token that reads it.
func writeBlocklist(t *testing.T, dir, list string) string {
	t.Helper()
	data, stats, err := geodata.CompileAdGuard(strings.NewReader(list))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, testBlocklistName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return "ext:" + testBlocklistName + ":" + stats.Code
}

func routingOf(t *testing.T, rules ...map[string]any) *xray.Config {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"domainStrategy": "AsIs", "rules": rules})
	if err != nil {
		t.Fatal(err)
	}
	return &xray.Config{RouterConfig: json_util.RawMessage(raw)}
}

func domainsOfRules(t *testing.T, cfg *xray.Config) [][]string {
	t.Helper()
	var routing struct {
		Rules []struct {
			Domain []string `json:"domain"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(cfg.RouterConfig, &routing); err != nil {
		t.Fatal(err)
	}
	var out [][]string
	for _, rule := range routing.Rules {
		out = append(out, rule.Domain)
	}
	return out
}

var (
	apiRule  = map[string]any{"type": "field", "inboundTag": []string{"api"}, "outboundTag": "api"}
	userRule = map[string]any{"type": "field", "domain": []string{"domain:example.com"}, "outboundTag": "direct"}
)

func blockRule(tokens ...string) map[string]any {
	return map[string]any{"type": "field", "domain": tokens, "outboundTag": "blocked"}
}

func TestWithoutMissingBlocklistsKeepsARuleWhoseCategoryIsInItsFile(t *testing.T) {
	dir := t.TempDir()
	token := writeBlocklist(t, dir, "||ads.example^\n")
	cfg := routingOf(t, apiRule, blockRule(token), userRule)

	run, dropped := withoutMissingBlocklists(cfg, dir)
	if dropped || run != cfg {
		t.Fatalf("a config whose category is there came back changed (%v)", dropped)
	}
}

func TestWithoutMissingBlocklistsLeavesOutTheRuleOfACategoryThatTheFileNoLongerHoldsAndKeepsTheConfigWhole(t *testing.T) {
	dir := t.TempDir()
	stale := writeBlocklist(t, dir, "||ads.example^\n")
	writeBlocklist(t, dir, "||tracker.example^\n||other.example^\n") // the list refreshed under the same name
	cfg := routingOf(t, apiRule, blockRule(stale), userRule)
	before := string(cfg.RouterConfig)

	run, dropped := withoutMissingBlocklists(cfg, dir)
	got := domainsOfRules(t, run)
	if !dropped || len(got) != 2 || got[0] != nil || !slices.Equal(got[1], []string{"domain:example.com"}) {
		t.Fatalf("rules to run = %v (%v), want the api rule and the manual rule, with no blocklist", got, dropped)
	}
	if string(cfg.RouterConfig) != before {
		t.Fatalf("the saved config was changed: a later start must see the file again\n%s", cfg.RouterConfig)
	}
}

func TestWithoutMissingBlocklistsLeavesOutTheRuleOfAFileThatIsNotThere(t *testing.T) {
	cfg := routingOf(t, apiRule, blockRule("ext:"+testBlocklistName+":block-0123456789abcdef01234567"), userRule)

	run, dropped := withoutMissingBlocklists(cfg, t.TempDir())
	if got := domainsOfRules(t, run); !dropped || len(got) != 2 {
		t.Fatalf("rules to run = %v (%v), want the rule of the missing file gone", got, dropped)
	}
}

func TestWithoutMissingBlocklistsKeepsTheOtherEntriesOfARuleAndWhatItDoesNotOwn(t *testing.T) {
	dir := t.TempDir()
	stale := writeBlocklist(t, dir, "||ads.example^\n")
	writeBlocklist(t, dir, "||tracker.example^\n")
	own := "ext:geosite_custom.dat:missing" // not the panel's, so the core is left to refuse it
	cfg := routingOf(t, apiRule, blockRule(stale, "domain:example.com", own, "geosite:cn"))

	run, _ := withoutMissingBlocklists(cfg, dir)
	got := domainsOfRules(t, run)
	if len(got) != 2 || !slices.Equal(got[1], []string{"domain:example.com", own, "geosite:cn"}) {
		t.Fatalf("rules to run = %v, want only the stale blocklist entry gone", got)
	}
}

// A rule whose domains are all gone must not stay as the matchers it has left: it would take more traffic than before.
func TestWithoutMissingBlocklistsDropsARuleWholeWhenNoDomainIsLeft(t *testing.T) {
	cfg := routingOf(t, apiRule, map[string]any{
		"type": "field", "network": "tcp", "outboundTag": "blocked",
		"domain": []string{"ext:" + testBlocklistName + ":block-0123456789abcdef01234567"},
	})

	run, _ := withoutMissingBlocklists(cfg, t.TempDir())
	if got := domainsOfRules(t, run); len(got) != 1 {
		t.Fatalf("rules to run = %v, want the tcp rule gone with its domain, not kept to match every tcp connection", got)
	}
}
