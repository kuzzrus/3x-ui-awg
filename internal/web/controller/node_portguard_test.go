package controller

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// Every refusal comes in the usual envelope, and none of these reaches an agent.
func TestNodeControllerRefusesToClosePortsItCannot(t *testing.T) {
	engine := newNodeCredentialTestEngine(t)
	panel := seedNode(t, &model.Node{Name: "panel", Scheme: "https", Address: "example.com", Port: 2053, BasePath: "/", Enable: true})
	agent := seedNode(t, &model.Node{Name: "agent", Kind: model.NodeKindAgent, Address: "203.0.113.7", Port: 8443, Enable: true})
	path := func(id int, action string) string { return "/panel/api/nodes/portguard/" + strconv.Itoa(id) + action }

	tests := map[string]struct{ method, path, body, want string }{
		"an id that is no number":     {http.MethodGet, "/panel/api/nodes/portguard/abc", "", `"success":false`},
		"a node that does not exist":  {http.MethodGet, path(9999, ""), "", `"success":false`},
		"a node that is not an agent": {http.MethodPost, path(panel, "/apply"), `{"ports":[]}`, "only an agent node"},
		"a confirm of a panel node":   {http.MethodPost, path(panel, "/confirm"), "", "only an agent node"},
		"a body that is no JSON":      {http.MethodPost, path(agent, "/apply"), "ports=8443", `"success":false`},
		"a body past the cap":         {http.MethodPost, path(agent, "/plan"), `{"ports":[` + strings.Repeat(`{"port":8443,"proto":"tcp"},`, 4000) + `{"port":1,"proto":"tcp"}]}`, `"success":false`},
	}
	for name, tt := range tests {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tt.want) || !strings.Contains(w.Body.String(), `"success":false`) {
			t.Errorf("%s: answered %d %s, want a failure that says %q in the usual envelope", name, w.Code, w.Body.String(), tt.want)
		}
	}
}
