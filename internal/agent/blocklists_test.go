package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

// reservedName is the name of a panel-owned list file, told apart by its first hex digit.
func reservedName(digit string) string {
	return "geosite_3xui_adguard_" + strings.Repeat(digit, 32) + ".dat"
}

// touch writes a file and dates its last write age ago.
func touch(t *testing.T, dir, name string, age time.Duration) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-age)
	if err := os.Chtimes(path, then, then); err != nil {
		t.Fatal(err)
	}
}

func TestStaleBlocklistsNamesTheOldFilesThatNoConfigReads(t *testing.T) {
	dir := t.TempDir()
	long := 3 * blocklistGrace
	touch(t, dir, reservedName("a"), long) // read by the running config, in upper case
	touch(t, dir, reservedName("b"), long) // read by the saved config only
	touch(t, dir, reservedName("c"), long) // read by nobody: stale
	touch(t, dir, reservedName("d"), time.Minute)
	touch(t, dir, strings.ToUpper(reservedName("e")), long) // read in lower case by the config
	touch(t, dir, "geoip.dat", long)
	touch(t, dir, "geosite_custom.dat", long)
	touch(t, dir, reservedName("a")+".stats", long)

	// The case of a name is the file system's business, not a reason to remove a file that a config reads.
	running := `{"routing":{"rules":[{"domain":["ext:` + strings.ToUpper(reservedName("a")) + `:block-1"]},{"domain":["ext:` + reservedName("e") + `:block-2"]}]}}`
	saved := `{"routing":{"rules":[{"domain":["ext:` + reservedName("b") + `:block-3"]}]}}`
	got := staleBlocklists(dir, time.Now().Add(-blocklistGrace), []byte(running), []byte(saved))
	if !slices.Equal(got, []string{reservedName("c")}) {
		t.Fatalf("stale files = %v, want %s alone: read by a config, written within the grace, or not reserved all stay",
			got, reservedName("c"))
	}
}

// A directory or a link under a reserved name is not the agent's to remove, however old it counts: the cutoff here is
// in the future, so that every entry is old.
func TestStaleBlocklistsLeavesWhatIsNotARegularFile(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, reservedName("a"), time.Minute)
	if err := os.Mkdir(filepath.Join(dir, reservedName("f")), 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "shared.dat")
	if err := os.WriteFile(elsewhere, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, reservedName("9"))); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	got := staleBlocklists(dir, time.Now().Add(time.Hour))
	if !slices.Equal(got, []string{reservedName("a")}) {
		t.Fatalf("stale files = %v, want the regular file %s alone", got, reservedName("a"))
	}
}

func TestStaleBlocklistsOfAFolderThatIsNotThereIsNothing(t *testing.T) {
	if got := staleBlocklists(filepath.Join(t.TempDir(), "gone"), time.Now()); got != nil {
		t.Fatalf("stale files of a missing folder = %v, want none", got)
	}
}
