package controller

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func postBody(t *testing.T, engine http.Handler, path, contentType, body string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	engine.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// Every refusal comes in the usual envelope and none of them repeats the password the page sent.
func TestNodeControllerRefusesALoginItCannotTake(t *testing.T) {
	engine := newNodeCredentialTestEngine(t)
	panel := seedNode(t, &model.Node{Name: "panel", Scheme: "https", Address: "example.com", Port: 2053, BasePath: "/", Enable: true})
	agent := seedNode(t, &model.Node{Name: "agent", Kind: model.NodeKindAgent, Address: "203.0.113.7", Port: 8443, Enable: true})
	const good = `{"user":"alice","password":"correct horse battery"}`
	path := func(id int) string { return "/panel/api/nodes/adguardLogin/" + strconv.Itoa(id) }

	tests := map[string]struct{ path, body string }{
		"an id that is no number":      {"/panel/api/nodes/adguardLogin/abc", good},
		"a body that is no JSON":       {path(agent), "user=alice&password=correct horse battery"},
		"a body past the cap":          {path(agent), `{"user":"alice","password":"` + strings.Repeat("p", adguardLoginBodyLimit) + `"}`},
		"a password that is too short": {path(agent), `{"user":"alice","password":"abc1234"}`},
		"no name":                      {path(agent), `{"user":"","password":"correct horse battery"}`},
		"a node that does not exist":   {path(9999), good},
		"a node that is not an agent":  {path(panel), good},
	}
	for name, tt := range tests {
		code, body := postBody(t, engine, tt.path, "application/json", tt.body)
		if code != http.StatusOK || !strings.Contains(body, `"success":false`) {
			t.Errorf("%s: answered %d %s, want a failure in the usual envelope", name, code, body)
		}
		for _, secret := range []string{"correct horse battery", "abc1234"} {
			if strings.Contains(body, secret) {
				t.Errorf("%s: the answer repeats a password: %s", name, body)
			}
		}
	}
}

// The page sends the login as JSON and a script may send a form, and both reach the service with the password intact:
// a panel node is refused there, for being no agent, only after the login was read.
func TestNodeControllerReadsALoginAsJSONOrAsAForm(t *testing.T) {
	engine := newNodeCredentialTestEngine(t)
	panel := seedNode(t, &model.Node{Name: "panel", Scheme: "https", Address: "example.com", Port: 2053, BasePath: "/", Enable: true})
	path := "/panel/api/nodes/adguardLogin/" + strconv.Itoa(panel)

	tests := map[string]struct{ contentType, body string }{
		"JSON":   {"application/json", `{"user":"alice","password":"correct horse battery"}`},
		"a form": {"application/x-www-form-urlencoded; charset=UTF-8", "user=alice&password=correct+horse+battery"},
	}
	for name, tt := range tests {
		code, body := postBody(t, engine, path, tt.contentType, tt.body)
		if code != http.StatusOK || !strings.Contains(body, "only an agent node") {
			t.Errorf("%s: answered %d %s, want the login read and a panel node refused for being no agent", name, code, body)
		}
	}
}
