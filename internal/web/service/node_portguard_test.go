package service

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

// guardAgent stands in for the port guard of an agent node: it answers its status and notes what it was asked.
type guardAgent struct {
	nodeID int

	mu     sync.Mutex
	status agentproto.PortGuardStatus
	// tooOld answers every path as an agent from before the guard does.
	tooOld bool
	asked  []string // "METHOD path?query body"
}

func newGuardAgent(t *testing.T) *guardAgent {
	t.Helper()
	setupConflictDB(t)
	a := &guardAgent{}
	bundle, fingerprint, err := agentproto.NewBundle("127.0.0.1", 8443, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig, err := bundle.ServerTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(a.serve))
	srv.TLS = tlsConfig
	srv.StartTLS()
	t.Cleanup(srv.Close)

	node := &model.Node{
		Name: "agent", Kind: model.NodeKindAgent, Address: "127.0.0.1",
		Port:     srv.Listener.Addr().(*net.TCPAddr).Port,
		ApiToken: bundle.Secret, PinnedCertSha256: fingerprint, AllowPrivateAddress: true, Enable: true,
	}
	if err := database.GetDB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	a.nodeID = node.Id

	mgr := runtime.NewManager(runtime.LocalDeps{APIPort: func() int { return 0 }, SetNeedRestart: func() {}})
	prev := runtime.GetManager()
	runtime.SetManager(mgr)
	t.Cleanup(func() { runtime.SetManager(prev) })
	return a
}

func (a *guardAgent) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	target := r.URL.Path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	a.asked = append(a.asked, strings.TrimSpace(r.Method+" "+target+" "+string(body)))
	if a.tooOld {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET " + agentproto.PathPortGuard:
	case "POST " + agentproto.PathPortGuardPlan:
		_ = json.NewEncoder(w).Encode(portguard.Plan{Close: []portguard.Port{{Number: 8443, Proto: portguard.TCP}}, Lease: true, WindowSeconds: 120})
		return
	case "POST " + agentproto.PathPortGuardApply:
		var spec agentproto.PortGuardSpec
		_ = json.Unmarshal(body, &spec)
		a.status.Closed = spec.Ports
		a.status.Pending = &agentproto.PortGuardPending{DeadlineMs: 1_800_000_120_000, RemainingMs: 119_000, Previous: []portguard.Port{}}
	case "POST " + agentproto.PathPortGuardConfirm:
		if a.status.Pending == nil {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(agentproto.ErrorBody{Error: "portguard: no change waits to be confirmed"})
			return
		}
		a.status.Pending = nil
	default:
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(a.status)
}

func (a *guardAgent) requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.asked)
}

// seedNodeInbound puts an inbound on a node, or on the panel's own host when node is 0.
func seedNodeInbound(t *testing.T, node int, tag string, port int, protocol model.Protocol, streamSettings string, enable bool) {
	t.Helper()
	var nodeID *int
	if node != 0 {
		nodeID = &node
	}
	seedInboundConflictNode(t, tag, "0.0.0.0", port, protocol, streamSettings, `{}`, nodeID)
	if !enable {
		if err := database.GetDB().Model(&model.Inbound{}).Where("tag = ?", tag).Update("enable", false).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func candidateOf(t *testing.T, st PortGuardStatus, port int, proto portguard.Proto) PortGuardCandidate {
	t.Helper()
	for _, c := range st.Candidates {
		if c.Number == port && c.Proto == proto {
			return c
		}
	}
	t.Fatalf("no row for %d/%s in %+v", port, proto, st.Candidates)
	return PortGuardCandidate{}
}

func TestNodePortGuardListsThePortsOfTheNodesInbounds(t *testing.T) {
	a := newGuardAgent(t)
	seedNodeInbound(t, a.nodeID, "reality", 8443, model.VLESS, `{"network":"tcp"}`, true)
	seedNodeInbound(t, a.nodeID, "on-ssh", 2222, model.VLESS, `{"network":"tcp"}`, true)
	seedNodeInbound(t, a.nodeID, "quic", 9000, model.Hysteria, ``, true)
	seedNodeInbound(t, a.nodeID, "off", 9001, model.VLESS, `{"network":"tcp"}`, false)
	seedNodeInbound(t, a.nodeID+1, "another-node", 9002, model.VLESS, `{"network":"tcp"}`, true)
	seedNodeInbound(t, 0, "panel-host", 9003, model.VLESS, `{"network":"tcp"}`, true)
	a.status = agentproto.PortGuardStatus{
		Available:    true,
		Closed:       []portguard.Port{{Number: 8443, Proto: portguard.TCP}},
		Protected:    []portguard.Port{{Number: 22, Proto: portguard.TCP}, {Number: 443, Proto: portguard.TCP}, {Number: 9443, Proto: portguard.TCP}},
		SSHAnswering: []portguard.Port{{Number: 2222, Proto: portguard.TCP}},
		AgentPort:    9443,
		LeaseSeconds: 120,
	}

	st, err := (&NodeService{}).PortGuardStatus(context.Background(), a.nodeID)
	if err != nil {
		t.Fatalf("PortGuardStatus: %v", err)
	}
	var rows []string
	for _, c := range st.Candidates {
		rows = append(rows, c.String())
	}
	if want := []string{"2222/tcp", "8443/tcp", "9000/udp", "9443/tcp"}; !slices.Equal(rows, want) {
		t.Fatalf("rows = %v, want %v: the node's enabled inbounds and the agent's port", rows, want)
	}
	if !candidateOf(t, st, 2222, portguard.TCP).Protected {
		t.Error("the port where the node's sshd answers is offered for closing")
	}
	if c := candidateOf(t, st, 8443, portguard.TCP); !c.Closed || c.Protected || c.Label != "reality (vless)" {
		t.Errorf("row of 8443 = %+v, want the inbound, closed and not protected", c)
	}
	if c := candidateOf(t, st, 9443, portguard.TCP); !c.Protected || c.Label != "agent" {
		t.Errorf("row of the agent's port = %+v, want it named and protected", c)
	}
	asked := a.requests()
	if len(asked) != 1 || asked[0] != "GET /v1/portguard?probe=2222%2C8443" {
		t.Errorf("asked %v, want one status that probes the TCP ports of the node's inbounds", asked)
	}
}

func TestNodePortGuardAppliesExactlyTheTickedPorts(t *testing.T) {
	a := newGuardAgent(t)
	seedNodeInbound(t, a.nodeID, "reality", 8443, model.VLESS, `{"network":"tcp"}`, true)
	ports := []portguard.Port{{Number: 8443, Proto: portguard.TCP}}

	st, err := (&NodeService{}).PortGuardApply(context.Background(), a.nodeID, ports)
	if err != nil {
		t.Fatalf("PortGuardApply: %v", err)
	}
	if !slices.Equal(st.Closed, ports) || st.Pending == nil || st.Pending.RemainingMs != 119_000 || !candidateOf(t, st, 8443, portguard.TCP).Closed {
		t.Errorf("apply answered %+v, want 8443/tcp closed and waiting with what the agent said is left", st)
	}
	want := `POST /v1/portguard/apply?probe=8443 {"ports":[{"port":8443,"proto":"tcp"}]}`
	if asked := a.requests(); len(asked) != 1 || asked[0] != want {
		t.Errorf("asked %v, want %q", asked, want)
	}
	if st, err = (&NodeService{}).PortGuardConfirm(context.Background(), a.nodeID); err != nil || st.Pending != nil {
		t.Errorf("PortGuardConfirm = %+v, %v, want nothing waiting", st, err)
	}
	if _, err = (&NodeService{}).PortGuardConfirm(context.Background(), a.nodeID); err == nil || !strings.Contains(err.Error(), "no change waits") {
		t.Errorf("a second confirm = %v, want what the agent answered", err)
	}
}

func TestNodePortGuardOfAnAgentFromBeforeItSaysToUpdate(t *testing.T) {
	a := newGuardAgent(t)
	a.tooOld = true
	if _, err := (&NodeService{}).PortGuardStatus(context.Background(), a.nodeID); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("PortGuardStatus = %v, want it to say the agent is too old", err)
	}
	if _, err := (&NodeService{}).PortGuardPlan(context.Background(), a.nodeID, nil); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("PortGuardPlan = %v, want it to say the agent is too old", err)
	}
}

func TestNodePortGuardIsOnlyForAgentNodes(t *testing.T) {
	a := newGuardAgent(t)
	panel := &model.Node{Name: "panel", Scheme: "https", Address: "example.com", Port: 2053, BasePath: "/", ApiToken: "token", Enable: true}
	if err := database.GetDB().Create(panel).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := (&NodeService{}).PortGuardStatus(context.Background(), panel.Id); err == nil || !strings.Contains(err.Error(), "agent") {
		t.Errorf("PortGuardStatus of a panel node = %v, want it refused: it has its own page", err)
	}
	if asked := a.requests(); len(asked) != 0 {
		t.Errorf("the agent was asked %v for a panel node", asked)
	}
}
