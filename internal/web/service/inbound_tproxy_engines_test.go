package service

import (
	"slices"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tproxy"
)

func TestTproxyEngineSaysWhyAnEngineDoesNotRun(t *testing.T) {
	cases := []struct {
		name       string
		hasClients bool
		hostname   string
		status     tproxy.EngineStatus
		want       TproxyEngine
	}{
		{"it runs", true, "proxy.example.com", tproxy.EngineStatus{Running: true}, TproxyEngine{InboundID: 4, Running: true}},
		{"it runs, but its last start failed", true, "proxy.example.com", tproxy.EngineStatus{Running: true, Error: "port is taken"}, TproxyEngine{InboundID: 4, Running: true, Detail: "port is taken"}},
		{"no client can use it", false, "proxy.example.com", tproxy.EngineStatus{}, TproxyEngine{InboundID: 4, Reason: "noClients"}},
		{"no client, whatever the engine says", false, "proxy.example.com", tproxy.EngineStatus{Error: "stopped"}, TproxyEngine{InboundID: 4, Reason: "noClients"}},
		{"no client and no domain", false, "", tproxy.EngineStatus{}, TproxyEngine{InboundID: 4, Reason: "noClients"}},
		{"the reverse proxy has no domain", true, "", tproxy.EngineStatus{}, TproxyEngine{InboundID: 4, Reason: "noDomain"}},
		{"its start failed although there is no domain to blame", true, "", tproxy.EngineStatus{Error: "boom"}, TproxyEngine{InboundID: 4, Reason: "noDomain"}},
		{"its start failed", true, "proxy.example.com", tproxy.EngineStatus{Error: "Telegram is unreachable"}, TproxyEngine{InboundID: 4, Reason: "failed", Detail: "Telegram is unreachable"}},
		{"nothing was tried yet", true, "proxy.example.com", tproxy.EngineStatus{}, TproxyEngine{InboundID: 4, Reason: "notStarted"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := tproxyEngineOf(4, c.hasClients, c.hostname, c.status); got != c.want {
				t.Errorf("tproxyEngineOf = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestTproxyEnginesListsTheEnabledLocalTproxyInboundsOnly(t *testing.T) {
	setupConflictDB(t)
	const secret = "00112233445566778899aabbccddeeff"
	withClient := `{"clients":[{"email":"alice","tproxySecret":"` + secret + `","enable":true}]}`
	seedInboundConflict(t, "tp-served", "", 47101, model.Tproxy, "", withClient)
	seedInboundConflict(t, "tp-no-clients", "", 47102, model.Tproxy, "", `{"clients":[]}`)
	seedInboundConflict(t, "tp-off", "", 47103, model.Tproxy, "", withClient)
	disableInboundRow(t, loadInboundByTag(t, "tp-off").Id)
	node := 5
	seedInboundConflictNode(t, "tp-on-a-node", "", 47104, model.Tproxy, "", withClient, &node)
	seedInboundConflict(t, "vless", "", 47105, model.VLESS, `{"network":"tcp"}`, `{}`)
	served, empty := loadInboundByTag(t, "tp-served").Id, loadInboundByTag(t, "tp-no-clients").Id

	var asked []int
	status := tproxyEngineStatus
	tproxyEngineStatus = func(id int) tproxy.EngineStatus {
		asked = append(asked, id)
		return tproxy.EngineStatus{Running: id == served}
	}
	t.Cleanup(func() { tproxyEngineStatus = status })

	got, err := (&InboundService{}).TproxyEngines("proxy.example.com")
	if err != nil {
		t.Fatalf("TproxyEngines: %v", err)
	}
	want := []TproxyEngine{
		{InboundID: served, Running: true},
		{InboundID: empty, Reason: "noClients"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("TproxyEngines = %+v, want %+v", got, want)
	}
	if !slices.Equal(asked, []int{served, empty}) {
		t.Errorf("the manager was asked about %v, want the two enabled local tproxy inbounds, in id order", asked)
	}
}

func TestTproxyEnginesOfAHostWithoutTproxyInboundsIsAnEmptyList(t *testing.T) {
	setupConflictDB(t)
	got, err := (&InboundService{}).TproxyEngines("proxy.example.com")
	if err != nil {
		t.Fatalf("TproxyEngines: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("TproxyEngines = %#v, want an empty list that the page reads, not null", got)
	}
}
