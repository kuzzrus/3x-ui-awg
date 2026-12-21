//go:build !windows

package agent

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
)

const servableTproxy = `{"inbounds":[{"id":5,"tag":"tg-5","clients":[{"name":"alice","secret":"00112233445566778899aabbccddeeff"}]}]}`

func (s *serverFixture) putTproxy(body string) reply {
	s.t.Helper()
	return s.authed(http.MethodPut, agentproto.PathTproxy, []byte(body))
}

func TestServerSetsTheTelegramProxyAndReportsIt(t *testing.T) {
	s := newServerFixture(t)

	got := decode[agentproto.Tproxy](t, s.putTproxy(servableTproxy), http.StatusOK)
	if got.Revision == "" || len(got.Engines) != 1 || got.Engines[0].InboundID != 5 || got.Engines[0].Running {
		t.Fatalf("answer = %+v, want the inbound listed and not running, since the host has no loop in this test", got)
	}
	stats := decode[agentproto.Stats](t, s.authed(http.MethodGet, agentproto.PathStats, nil), http.StatusOK)
	if stats.TproxyRevision != got.Revision {
		t.Fatalf("stats tproxyRevision = %q, want %q", stats.TproxyRevision, got.Revision)
	}
	status := decode[agentproto.Status](t, s.authed(http.MethodGet, agentproto.PathStatus, nil), http.StatusOK)
	if len(status.Tproxy) != 1 || status.Tproxy[0].InboundID != 5 {
		t.Fatalf("status tproxy = %+v, want the engine of inbound 5", status.Tproxy)
	}
	stored, err := os.ReadFile(filepath.Join(s.state.Dir(), tproxyFile))
	if err != nil || !strings.Contains(string(stored), `"alice"`) {
		t.Fatalf("stored list = %q, %v; want it kept for a restart", stored, err)
	}
	info, err := os.Stat(filepath.Join(s.state.Dir(), tproxyFile))
	if err != nil || info.Mode().Perm() != stateMode {
		t.Fatalf("stored list mode = %v, %v; it holds secrets and only the agent may read it", info.Mode().Perm(), err)
	}

	none := decode[agentproto.Tproxy](t, s.putTproxy(`{"inbounds":[]}`), http.StatusOK)
	if none.Revision != "" || len(none.Engines) != 0 {
		t.Fatalf("answer to no inbounds = %+v", none)
	}
}

func TestServerRefusesTelegramProxyInboundsItCannotServe(t *testing.T) {
	s := newServerFixture(t)
	s.putTproxy(servableTproxy)
	kept := s.server.tproxy.Revision()

	for name, body := range map[string]string{
		"not json":                `inbounds`,
		"an inbound with no id":   `{"inbounds":[{"clients":[{"name":"a","secret":"b"}]}]}`,
		"a client with no secret": `{"inbounds":[{"id":1,"clients":[{"name":"a"}]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got := s.putTproxy(body); got.status != http.StatusBadRequest {
				t.Fatalf("PUT %s = %d %s, want 400", body, got.status, got.body)
			}
		})
	}
	if got := s.server.tproxy.Revision(); got != kept {
		t.Fatalf("revision = %q after refusals, want %q from before", got, kept)
	}
}
