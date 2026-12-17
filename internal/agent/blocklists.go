package agent

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
	"github.com/mhsanaei/3x-ui/v3/internal/xray/geodata"
)

// dropMissingBlocklists leaves out of the routing the entries that read a category the panel-owned AdGuard file in dir no
// longer holds, which a core refuses to start on; a rule left with no domain goes whole, as it would take more traffic.
func dropMissingBlocklists(cfg *xray.Config, dir string) {
	if !bytes.Contains(cfg.RouterConfig, []byte("geosite_3xui_adguard_")) {
		return
	}
	var routing map[string]any
	if json.Unmarshal(cfg.RouterConfig, &routing) != nil {
		return
	}
	rules, _ := routing["rules"].([]any)
	store := geodata.NewStore(dir)
	kept := make([]any, 0, len(rules))
	changed := false
	for _, raw := range rules {
		rule, _ := raw.(map[string]any)
		domains, _ := rule["domain"].([]any)
		if len(domains) == 0 {
			kept = append(kept, raw)
			continue
		}
		left := make([]any, 0, len(domains))
		for _, entry := range domains {
			if token, _ := entry.(string); blocklistMissing(store, token) {
				logger.Warningf("agent: the blocklist %q is not in the file it names, so the core starts without it until the master sends a config that reads the file as it is", token)
				changed = true
				continue
			}
			left = append(left, entry)
		}
		if len(left) == len(domains) {
			kept = append(kept, raw)
		} else if len(left) > 0 {
			rule["domain"] = left
			kept = append(kept, rule)
		}
	}
	if !changed {
		return
	}
	routing["rules"] = kept
	if out, err := json.Marshal(routing); err == nil {
		cfg.RouterConfig = out
	}
}

// blocklistMissing reports a token that reads a panel-owned AdGuard file in which its category is not, or that is not
// there at all. Every other token is left to the core, which refuses it loudly as it always did.
func blocklistMissing(store *geodata.Store, token string) bool {
	ref, err := geodata.ParseReference(token, geodata.KindSite)
	if err != nil || ref.File == "" || !geodata.IsAdGuardFile(ref.File) {
		return false
	}
	page, err := store.Categories(ref.File, strings.ToLower(ref.Code), 0, 64)
	if err != nil {
		return true
	}
	for _, category := range page.Items {
		if strings.EqualFold(category.Code, ref.Code) {
			return false
		}
	}
	return true
}
