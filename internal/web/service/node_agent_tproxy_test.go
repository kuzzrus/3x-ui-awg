package service

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

const (
	tproxySecretAlice = "00112233445566778899aabbccddeeff"
	tproxySecretBob   = "ffeeddccbbaa99887766554433221100"
)

// syncTproxyAgent is the Telegram proxy endpoint of the stand-in agent, which the fixture answers with a 404 until a test
// sets one, as an agent that predates it would.
type syncTproxyAgent struct {
	puts []agentproto.TproxySpec
}

// serveTproxy answers the Telegram proxy endpoint, with f.mu held; false means the request is not for it.
func (f *syncAgentFixture) serveTproxy(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != agentproto.PathTproxy || r.Method != http.MethodPut || f.tproxy == nil {
		return false
	}
	var spec agentproto.TproxySpec
	_ = json.NewDecoder(r.Body).Decode(&spec)
	f.tproxy.puts = append(f.tproxy.puts, spec)
	_ = json.NewEncoder(w).Encode(agentproto.Tproxy{Revision: agentproto.TproxyRevision(spec)})
	return true
}

func (f *syncAgentFixture) tproxyPuts() []agentproto.TproxySpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agentproto.TproxySpec(nil), f.tproxy.puts...)
}

const twoTproxyClients = `{"clients":[{"email":"alice","tproxySecret":"` + tproxySecretAlice + `","enable":true},` +
	`{"email":"bob","tproxySecret":"` + tproxySecretBob + `","enable":true}]}`

func TestAgentSyncSendsTheTelegramProxyInboundsOfItsNodeOnly(t *testing.T) {
	f := newSyncAgentFixture(t)
	f.tproxy = &syncTproxyAgent{}
	t.Cleanup(func() { agentTproxyProblems.set(f.nodeID, "") })
	seedInboundConflictNode(t, "tg-node", "", 47201, model.Tproxy, "", twoTproxyClients, &f.nodeID)
	other := f.nodeID + 1
	seedInboundConflictNode(t, "tg-other-node", "", 47202, model.Tproxy, "", twoTproxyClients, &other)
	seedInboundConflict(t, "tg-local", "", 47203, model.Tproxy, "", twoTproxyClients)
	id := loadInboundByTag(t, "tg-node").Id
	seedClientTraffic(t, id, "bob", false)

	if err := f.sync(&AgentSyncService{}, &agentproto.Stats{}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	want := agentproto.TproxySpec{Inbounds: []agentproto.TproxyInbound{
		{Id: id, Tag: "tg-node", Clients: []agentproto.TproxyClient{{Name: "alice", Secret: tproxySecretAlice}}},
	}}
	if puts := f.tproxyPuts(); len(puts) != 1 || !reflect.DeepEqual(puts[0], want) {
		t.Fatalf("PUTs = %+v, want one carrying %+v", puts, want)
	}

	// An agent that holds the list is not sent it again.
	if err := f.sync(&AgentSyncService{}, &agentproto.Stats{TproxyRevision: agentproto.TproxyRevision(want)}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if puts := f.tproxyPuts(); len(puts) != 1 {
		t.Fatalf("sent the list again to an agent that holds it: %d PUTs", len(puts))
	}
}

func TestAgentSyncEmptiesTheTelegramProxyOfANodeWithNoInboundsLeft(t *testing.T) {
	f := newSyncAgentFixture(t)
	f.tproxy = &syncTproxyAgent{}
	t.Cleanup(func() { agentTproxyProblems.set(f.nodeID, "") })

	if err := f.sync(&AgentSyncService{}, &agentproto.Stats{TproxyRevision: "what it held before"}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if puts := f.tproxyPuts(); len(puts) != 1 || len(puts[0].Inbounds) != 0 {
		t.Fatalf("PUTs = %+v, want one with no inbounds, which stops the engines", puts)
	}
}

func TestAgentSyncSaysAnAgentIsTooOldForTheTelegramProxy(t *testing.T) {
	f := newSyncAgentFixture(t) // no syncTproxyAgent: the endpoint answers 404, as an older agent would
	t.Cleanup(func() { agentTproxyProblems.set(f.nodeID, "") })
	seedInboundConflictNode(t, "tg-node", "", 47201, model.Tproxy, "", twoTproxyClients, &f.nodeID)

	if err := f.sync(&AgentSyncService{}, &agentproto.Stats{}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if got := agentProblems(f.nodeID); !strings.Contains(got, agentTooOldForTproxy) {
		t.Fatalf("problems = %q, want the one about an old agent", got)
	}
}

// A node with no inbound of the kind must not be told anything, so an agent that predates it is left alone.
func TestAgentSyncSaysNothingToAnOldAgentWithNoTelegramProxy(t *testing.T) {
	f := newSyncAgentFixture(t)
	t.Cleanup(func() { agentTproxyProblems.set(f.nodeID, "") })

	if err := f.sync(&AgentSyncService{}, &agentproto.Stats{}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if got := agentProblems(f.nodeID); strings.Contains(got, agentTooOldForTproxy) {
		t.Fatalf("problems = %q, want nothing about the Telegram proxy", got)
	}
}

// The inbounds list reads what the heartbeat learned, and a node that stops answering is believed no longer.
func TestProbeAgentKeepsWhatAnAgentSaysOfItsEngines(t *testing.T) {
	bundle, fingerprint, err := agentproto.NewBundle("127.0.0.1", 8443, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig, err := bundle.ServerTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(agentproto.Status{Tproxy: []agentproto.TproxyEngine{{InboundID: 3, Running: true}}})
	}))
	srv.TLS = tlsConfig
	srv.StartTLS()
	t.Cleanup(srv.Close)
	node := &model.Node{
		Id: 31, Name: "agent-31", Kind: model.NodeKindAgent, Address: "127.0.0.1",
		Port:     srv.Listener.Addr().(*net.TCPAddr).Port,
		ApiToken: bundle.Secret, PinnedCertSha256: fingerprint, AllowPrivateAddress: true,
	}
	t.Cleanup(func() { noteAgentTproxyEngines(node.Id, nil) })

	if _, err := (&NodeService{}).Probe(context.Background(), node); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if got, ok := agentTproxyEngineOf(node.Id, 3); !ok || !got.Running {
		t.Fatalf("engine after a heartbeat = %+v, %v; want it kept as running", got, ok)
	}
	srv.Close()
	if _, err := (&NodeService{}).Probe(context.Background(), node); err == nil {
		t.Fatal("Probe of a closed agent answered")
	}
	if got, ok := agentTproxyEngineOf(node.Id, 3); ok {
		t.Fatalf("engine after a failed heartbeat = %+v, want nothing kept", got)
	}
}

var nodeDecoyWithDomain = model.NodeDecoy{Mode: agentproto.DecoyTemplate, Template: "parked", Domain: "node.example.net"}

func seedAgentNode(t *testing.T, name string, port int, decoy model.NodeDecoy) *model.Node {
	t.Helper()
	node := &model.Node{Name: name, Address: "127.0.0.1", Port: port, Kind: model.NodeKindAgent, Enable: true, Decoy: decoy}
	if err := database.GetDB().Create(node).Error; err != nil {
		t.Fatalf("create node %s: %v", name, err)
	}
	return node
}

// The engines of a node's inbounds are what its agent last reported, and the panel's own reverse proxy domain has nothing to do with them.
func TestTproxyEnginesSaysWhatAgentNodesReport(t *testing.T) {
	setupConflictDB(t)
	with := seedAgentNode(t, "with", 2091, nodeDecoyWithDomain)
	silent := seedAgentNode(t, "silent", 2092, nodeDecoyWithDomain)
	bare := seedAgentNode(t, "bare", 2093, model.NodeDecoy{})
	seed := func(tag string, port int, nodeID int, settings string) int {
		seedInboundConflictNode(t, tag, "", port, model.Tproxy, "", settings, &nodeID)
		return loadInboundByTag(t, tag).Id
	}
	running := seed("running", 47301, with.Id, twoTproxyClients)
	failed := seed("failed", 47302, with.Id, twoTproxyClients)
	empty := seed("empty", 47303, with.Id, `{"clients":[]}`)
	quiet := seed("quiet", 47304, silent.Id, twoTproxyClients)
	homeless := seed("homeless", 47305, bare.Id, twoTproxyClients)
	noteAgentTproxyEngines(with.Id, []agentproto.TproxyEngine{
		{InboundID: running, Running: true},
		{InboundID: failed, Error: "Telegram is unreachable"},
	})
	t.Cleanup(func() { noteAgentTproxyEngines(with.Id, nil) })

	got, err := (&InboundService{}).TproxyEngines("")
	if err != nil {
		t.Fatalf("TproxyEngines: %v", err)
	}
	want := []TproxyEngine{
		{InboundID: running, Running: true},
		{InboundID: failed, Reason: "failed", Detail: "Telegram is unreachable"},
		{InboundID: empty, Reason: "noClients"},
		{InboundID: quiet, Reason: "nodeUnreported"},
		{InboundID: homeless, Reason: "noDecoy"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("TproxyEngines = %+v, want %+v", got, want)
	}
}

// What a node reported before it was switched off says nothing about what runs there now.
func TestTproxyEnginesDoesNotBelieveADisabledNode(t *testing.T) {
	setupConflictDB(t)
	node := seedAgentNode(t, "off", 2094, nodeDecoyWithDomain)
	seedInboundConflictNode(t, "tg-off", "", 47401, model.Tproxy, "", twoTproxyClients, &node.Id)
	id := loadInboundByTag(t, "tg-off").Id
	noteAgentTproxyEngines(node.Id, []agentproto.TproxyEngine{{InboundID: id, Running: true}})
	t.Cleanup(func() { noteAgentTproxyEngines(node.Id, nil) })
	if err := database.GetDB().Model(node).Update("enable", false).Error; err != nil {
		t.Fatal(err)
	}

	got, err := (&InboundService{}).TproxyEngines("")
	if err != nil {
		t.Fatalf("TproxyEngines: %v", err)
	}
	if want := []TproxyEngine{{InboundID: id, Reason: "nodeUnreported"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("TproxyEngines = %+v, want %+v", got, want)
	}
}

func TestCheckNodeCanHostProtocolTelegramProxyNeedsAnAgentWithADecoy(t *testing.T) {
	setupConflictDB(t)
	agent := seedAgentNode(t, "with", 2091, nodeDecoyWithDomain)
	bare := seedAgentNode(t, "bare", 2092, model.NodeDecoy{})
	panelNode := &model.Node{Name: "panel", Address: "127.0.0.1", Port: 2093, PanelVersion: "v3.12.0"}
	if err := database.GetDB().Create(panelNode).Error; err != nil {
		t.Fatal(err)
	}

	if err := checkNodeCanHostProtocol(database.GetDB(), agent.Id, model.Tproxy); err != nil {
		t.Errorf("an agent with a decoy refused tproxy: %v", err)
	}
	if err := checkNodeCanHostProtocol(database.GetDB(), bare.Id, model.Tproxy); err == nil || !strings.Contains(err.Error(), "decoy") {
		t.Errorf("an agent with no decoy: err = %v, want the decoy named", err)
	}
	if err := checkNodeCanHostProtocol(database.GetDB(), panelNode.Id, model.Tproxy); err == nil || !strings.Contains(err.Error(), "agent node") {
		t.Errorf("a panel node: err = %v, want only an agent node", err)
	}
}

// The bridge that routes a proxy through Xray runs on the panel's host, and cannot serve a node's engine.
func TestAnAgentNodeRefusesTelegramProxyRoutedThroughXray(t *testing.T) {
	setupBulkDB(t)
	node := seedAgentNode(t, "with", 2091, nodeDecoyWithDomain)
	add := func(port int, settings string) (*model.Inbound, error) {
		ib, _, err := (&InboundService{}).AddInbound(&model.Inbound{Enable: true, Port: port, Protocol: model.Tproxy, NodeID: &node.Id, Settings: settings})
		return ib, err
	}

	if _, err := add(47501, `{"clients":[],"routeThroughXray":true}`); err == nil || !strings.Contains(err.Error(), "routed through Xray") {
		t.Fatalf("AddInbound routed through Xray = %v, want it refused", err)
	}
	stored, err := add(47502, `{"clients":[]}`)
	if err != nil {
		t.Fatalf("AddInbound of a plain Telegram proxy on the node: %v", err)
	}
	edited := *stored
	edited.Settings = `{"clients":[],"routeThroughXray":true}`
	if _, _, err := (&InboundService{}).UpdateInbound(&edited); err == nil || !strings.Contains(err.Error(), "routed through Xray") {
		t.Fatalf("UpdateInbound turning routing on = %v, want it refused", err)
	}
}
