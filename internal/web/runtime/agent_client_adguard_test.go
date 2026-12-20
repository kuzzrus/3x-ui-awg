package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
)

func TestAgentClientSetsTheLoginOfAdGuardHome(t *testing.T) {
	agent := startStubAgent(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		var login agentproto.AdGuardLogin
		_ = json.Unmarshal(body, &login)
		writeJSONReply(w, http.StatusOK, agentproto.AdGuardLoginAnswer{User: login.User})
	})
	client, err := NewAgentClient(agent.node, "")
	if err != nil {
		t.Fatal(err)
	}

	got, err := client.PutAdGuardLogin(context.Background(), "alice", "correct horse battery")
	if err != nil || got.User != "alice" {
		t.Fatalf("PutAdGuardLogin = %+v, %v, want the name the agent now takes", got, err)
	}
	calls := agent.calls()
	if len(calls) != 1 || calls[0].method != http.MethodPut || calls[0].path != agentproto.PathAdGuardLogin ||
		calls[0].authorization != "Bearer "+agent.secret {
		t.Fatalf("agent saw %+v, want one authorised PUT of the login", calls)
	}
	var sent agentproto.AdGuardLogin
	if err := json.Unmarshal(calls[0].body, &sent); err != nil || sent.User != "alice" || sent.Password != "correct horse battery" {
		t.Fatalf("agent was sent %s (%v), want the user and the password as typed", calls[0].body, err)
	}
}

func TestAgentClientReportsWhyAdGuardHomeWillNotTakeALogin(t *testing.T) {
	agent := startStubAgent(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		writeJSONReply(w, http.StatusConflict, agentproto.ErrorBody{Error: "AdGuard Home is not installed"})
	})
	client, err := NewAgentClient(agent.node, "")
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.PutAdGuardLogin(context.Background(), "alice", "correct horse battery")
	var got *AgentError
	if !errors.As(err, &got) || got.Status != http.StatusConflict || !strings.Contains(got.Message, "not installed") {
		t.Fatalf("error = %v, want the agent's own reason as an *AgentError", err)
	}
	if strings.Contains(err.Error(), "correct horse battery") {
		t.Fatalf("the error repeats the password: %v", err)
	}
}
