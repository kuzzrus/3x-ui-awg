package service

import (
	"encoding/json"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/util/json_util"
)

// rulesOf unmarshals a router config and returns its rules for assertions.
func rulesOf(t *testing.T, raw json_util.RawMessage) []map[string]any {
	t.Helper()
	var parsed struct {
		Rules []map[string]any `json:"rules"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	return parsed.Rules
}

const blocklistToken = "ext:geosite_3xui_adguard_00000000000000000000000000000000.dat:block-1"

// The routing of a template can hold no rules, or be missing altogether, and the lists it has still block.
func TestBlocklistRuleIsAddedToRoutingWithoutRules(t *testing.T) {
	cases := []struct{ name, routing, strategy string }{
		{"no routing at all", "", ""},
		{"a routing of null", "null", ""},
		{"no rules key", `{"domainStrategy":"AsIs"}`, "AsIs"},
		{"an empty list of rules", `{"domainStrategy":"AsIs","rules":[]}`, "AsIs"},
		{"rules of null", `{"domainStrategy":"AsIs","rules":null}`, "AsIs"},
	}
	for _, c := range cases {
		t.Run(c.name+" gets the rule", func(t *testing.T) {
			got := runtimeRouting(json_util.RawMessage(c.routing), configScope{}, []string{blocklistToken})
			rules := rulesOf(t, got)
			if len(rules) != 1 || rules[0]["type"] != "field" || rules[0]["outboundTag"] != "blocked" {
				t.Fatalf("want the one blocklist rule, got %s", got)
			}
			if domain, _ := rules[0]["domain"].([]any); len(domain) != 1 || domain[0] != blocklistToken {
				t.Fatalf("the rule reads %v, want the token %s", rules[0]["domain"], blocklistToken)
			}
			var parsed map[string]any
			if err := json.Unmarshal(got, &parsed); err != nil {
				t.Fatal(err)
			}
			if strategy, _ := parsed["domainStrategy"].(string); strategy != c.strategy {
				t.Fatalf("the routing's own keys changed: %s", got)
			}
		})
		t.Run(c.name+" stays as it is without lists", func(t *testing.T) {
			if got := runtimeRouting(json_util.RawMessage(c.routing), configScope{}, nil); string(got) != c.routing {
				t.Fatalf("routing %q became %s", c.routing, got)
			}
		})
	}

	t.Run("rules that are not a list are left to the template", func(t *testing.T) {
		for _, routing := range []string{`{"rules":"all"}`, `{"rules":{"outboundTag":"direct"}}`, `{"rules":`} {
			in := json_util.RawMessage(routing)
			if got := runtimeRouting(in, configScope{}, []string{blocklistToken}); string(got) != routing {
				t.Fatalf("routing %q became %s", routing, got)
			}
		}
	})
}

func TestStripDisabledRules(t *testing.T) {
	t.Run("empty config is returned untouched", func(t *testing.T) {
		if got := runtimeRouting(nil, configScope{}, nil); got != nil {
			t.Fatalf("expected nil passthrough, got %s", got)
		}
	})

	t.Run("missing or empty rules is a no-op", func(t *testing.T) {
		in := json_util.RawMessage(`{"domainStrategy":"AsIs"}`)
		if got := runtimeRouting(in, configScope{}, nil); string(got) != string(in) {
			t.Fatalf("config without rules was modified: %s", got)
		}
	})

	t.Run("drops disabled rules and strips the enabled key from the rest", func(t *testing.T) {
		in := json_util.RawMessage(`{"rules":[
			{"outboundTag":"direct","domain":["a.com"],"enabled":true},
			{"outboundTag":"block","domain":["b.com"],"enabled":false},
			{"outboundTag":"proxy","domain":["c.com"]}
		]}`)
		rules := rulesOf(t, runtimeRouting(in, configScope{}, nil))
		if len(rules) != 2 {
			t.Fatalf("expected 2 active rules, got %d: %v", len(rules), rules)
		}
		for _, r := range rules {
			if _, ok := r["enabled"]; ok {
				t.Fatalf("enabled key must not survive into the runtime config: %v", r)
			}
		}
		if rules[0]["outboundTag"] != "direct" || rules[1]["outboundTag"] != "proxy" {
			t.Fatalf("kept rules or their order are wrong: %v", rules)
		}
	})

	t.Run("never drops the api rule even when marked disabled", func(t *testing.T) {
		in := json_util.RawMessage(`{"rules":[
			{"inboundTag":["api"],"outboundTag":"api","enabled":false},
			{"outboundTag":"block","domain":["b.com"],"enabled":false}
		]}`)
		rules := rulesOf(t, runtimeRouting(in, configScope{}, nil))
		if len(rules) != 1 {
			t.Fatalf("expected only the api rule to survive, got %d: %v", len(rules), rules)
		}
		if rules[0]["outboundTag"] != "api" {
			t.Fatalf("api rule was dropped: %v", rules)
		}
		if _, ok := rules[0]["enabled"]; ok {
			t.Fatalf("enabled key must be stripped from the api rule too: %v", rules[0])
		}
	})

	t.Run("strips the panel-only comment key from every rule", func(t *testing.T) {
		in := json_util.RawMessage(`{"rules":[
			{"outboundTag":"direct","domain":["a.com"],"comment":"1C server subnet"},
			{"outboundTag":"block","domain":["b.com"]}
		]}`)
		rules := rulesOf(t, runtimeRouting(in, configScope{}, nil))
		if len(rules) != 2 {
			t.Fatalf("expected 2 rules, got %d: %v", len(rules), rules)
		}
		for _, r := range rules {
			if _, ok := r["comment"]; ok {
				t.Fatalf("comment key must not survive into the runtime config: %v", r)
			}
		}
		if rules[0]["outboundTag"] != "direct" || rules[1]["outboundTag"] != "block" {
			t.Fatalf("kept rules or their order are wrong: %v", rules)
		}
		if domain, _ := rules[0]["domain"].([]any); len(domain) != 1 || domain[0] != "a.com" {
			t.Fatalf("annotated rule lost its domain: %v", rules[0])
		}
	})

	t.Run("non-object rules pass through, disabled object is dropped", func(t *testing.T) {
		in := json_util.RawMessage(`{"rules":["weird",{"outboundTag":"block","enabled":false}]}`)
		var parsed struct {
			Rules []any `json:"rules"`
		}
		if err := json.Unmarshal(runtimeRouting(in, configScope{}, nil), &parsed); err != nil {
			t.Fatal(err)
		}
		if len(parsed.Rules) != 1 {
			t.Fatalf("expected 1 surviving rule (the string), got %v", parsed.Rules)
		}
		if s, _ := parsed.Rules[0].(string); s != "weird" {
			t.Fatalf("non-object rule should be preserved, got %v", parsed.Rules[0])
		}
	})
}
