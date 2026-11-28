package integration

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/naiveproxy"
)

// What NaiveProxy's manager is given lets port 80 through under the switch of the reverse proxy, read at each order: a switch that is
// turned off takes effect at the next one, without a restart.
func TestNaiveProxyIsGivenTheFirewallUnderTheSameSwitch(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	rec := useOpener(t)
	var given naiveproxy.PortOpener
	before := giveCertFirewall
	giveCertFirewall = func(f naiveproxy.PortOpener) { given = f }
	t.Cleanup(func() { giveCertFirewall = before })

	(&NaiveProxyService{}).WireCertFirewall()

	if given == nil {
		t.Fatal("NaiveProxy's manager was given no firewall")
	}
	release, err := given.Open(context.Background(), 80)
	release()
	if err != nil || len(rec.ports) != 1 || rec.ports[0] != 80 || rec.released != 1 {
		t.Fatalf("with the switch at its default: error %v, ports opened %v, released %d, want 80 opened and released", err, rec.ports, rec.released)
	}

	setSetting(t, "frontProxyAcmeFirewall", "false")
	release, err = given.Open(context.Background(), 80)
	release()
	if err != nil || len(rec.ports) != 1 {
		t.Fatalf("with the switch off: error %v, ports opened %v, want nothing more opened", err, rec.ports)
	}
}
