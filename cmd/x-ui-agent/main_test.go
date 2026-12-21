package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agent"
	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
)

func TestRunPrintsTheVersion(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"-version"}, &out); err != nil {
		t.Fatal(err)
	}
	if want := config.GetPanelVersion() + "\n"; out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}

func TestAgentListensOverPlainTCP(t *testing.T) {
	var lc net.ListenConfig
	if lc.MultipathTCP() {
		t.Fatal("a listener of the agent uses MPTCP: main.go lost its //go:debug multipathtcp=0 line")
	}
}

func TestRunChecksABundleWithoutServing(t *testing.T) {
	bundle, _, err := agentproto.NewBundle("2001:db8::7", 8443, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	token, err := bundle.Encode()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "bundle")
	if err := os.WriteFile(file, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := run(context.Background(), []string{"-check-bundle", "-bundle-file", file}, &out); err != nil {
		t.Fatal(err)
	}
	if want := "[2001:db8::7]:8443\n"; out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}

	if err := os.WriteFile(file, []byte(token[:len(token)-4]), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), []string{"-check-bundle", "-bundle-file", file}, &bytes.Buffer{}); err == nil {
		t.Fatal("a truncated bundle was accepted")
	}
}

func TestRunNeedsAUsableBundle(t *testing.T) {
	dir := t.TempDir()
	garbage := filepath.Join(dir, "garbage")
	if err := os.WriteFile(garbage, []byte("not a bundle"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		file string
		want string
	}{
		{"no file", filepath.Join(dir, "missing"), "read the pairing bundle"},
		{"not a bundle", garbage, "unknown format"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := run(context.Background(), []string{"-bundle-file", tt.file}, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestRunServesTheMasterUntilStopped(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()

	bundle, fingerprint, err := agentproto.NewBundle("127.0.0.1", port, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	token, err := bundle.Encode()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bundleFile := filepath.Join(dir, "bundle")
	if err := os.WriteFile(bundleFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// run points the core's folders at the flags through the environment.
	t.Setenv("XUI_BIN_FOLDER", "")
	t.Setenv("XUI_LOG_FOLDER", "")
	// run adds multipathtcp=0 for the programs it starts; the test puts the variable back as it was.
	t.Setenv("GODEBUG", "")
	// A host action that ended while the agent was away: starting up settles it and drops its folder.
	leftover := filepath.Join(dir, "bin", "hostaction", "earlier-run")
	if err := os.MkdirAll(leftover, 0o700); err != nil {
		t.Fatal(err)
	}
	record := `{"name":"tor install","started":` + strconv.FormatInt(time.Now().Unix(), 10) + `,"maxRuntime":7200}`
	for name, content := range map[string]string{"meta.json": record, "status": "0\n"} {
		if err := os.WriteFile(filepath.Join(leftover, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		finished <- run(ctx, []string{
			"-bundle-file", bundleFile,
			"-state-dir", filepath.Join(dir, "state"),
			"-bin-dir", filepath.Join(dir, "bin"),
			"-log-dir", filepath.Join(dir, "log"),
		}, &bytes.Buffer{})
	}()

	pin, err := hex.DecodeString(fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS, err := agentproto.ClientTLSConfig(bundle.Secret, pin)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: clientTLS}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()

	var status agentproto.Status
	url := "https://127.0.0.1:" + strconv.Itoa(port) + agentproto.PathStatus
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bundle.Secret)
		resp, err := client.Do(req)
		if err == nil {
			decodeErr := json.NewDecoder(resp.Body).Decode(&status)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || decodeErr != nil {
				t.Fatalf("status endpoint answered %d, decode error %v", resp.StatusCode, decodeErr)
			}
			break
		}
		select {
		case err := <-finished:
			t.Fatalf("run ended before it served: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent never answered: %v", err)
		}
	}
	if status.Guid == "" || status.XrayState != agentproto.XrayStateStopped || status.ConfigRevision != "" {
		t.Fatalf("status of a fresh agent = %+v, want an identity and no core", status)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Errorf("the folder of the host action that ended while the agent was away is still there (%v)", err)
	}
	if got := os.Getenv("GODEBUG"); got != "multipathtcp=0" {
		t.Errorf("GODEBUG = %q after the agent started, so its core and helper programs may listen over MPTCP", got)
	}

	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("run returned %v after it was told to stop", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run did not return after its context ended")
	}
}

// Whoever is locked out runs this over SSH, so it must work where the pairing bundle cannot be read.
func TestRunOpensTheClosedPortsWithoutReadingTheBundle(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Cleanup(portguard.SetNftSearchDirs(nil))
	state, err := agent.OpenState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SavePortGuard(portguard.State{Closed: []portguard.Port{{Number: 8443, Proto: "tcp"}}}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = run(context.Background(), []string{"-open-closed-ports", "-state-dir", state.Dir(), "-bundle-file", filepath.Join(t.TempDir(), "missing")}, &out)
	// No nft can be found here, so the ports are forgotten and the way to remove the rules by hand is said.
	if err == nil || !strings.Contains(err.Error(), "nft") || !strings.Contains(out.String(), "nft delete table inet x_ui_agent_portguard") {
		t.Fatalf("error = %v, output %q, want the recovery of the ports, not a complaint about the bundle", err, out.String())
	}
	if saved, err := state.PortGuard(); err != nil || len(saved.Closed) != 0 {
		t.Errorf("the state folder holds %+v, %v, want nothing closed", saved, err)
	}
}
