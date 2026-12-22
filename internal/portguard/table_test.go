package portguard

import (
	"strings"
	"testing"
)

// An agent and a panel on one host keep their rules apart: neither may replace or remove the other's.
func TestPlanShowsTheRulesetOfTheTableOfItsFirewall(t *testing.T) {
	m := New(&fakeStore{}, NftFirewall{Table: AgentTableName}, nil)
	m.probeSSH = nil
	plan, err := m.Plan(ports(TCP, 8443))
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if !strings.Contains(plan.Ruleset, "add table inet x_ui_agent_portguard\n") || strings.Contains(plan.Ruleset, "table inet x_ui_portguard") {
		t.Errorf("the ruleset of an agent's plan =\n%s\nwant only the table x_ui_agent_portguard", plan.Ruleset)
	}
}
