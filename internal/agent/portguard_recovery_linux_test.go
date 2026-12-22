package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
)

// fakeNftInPath is the only nft that can be found; it notes its arguments and fails with fail when fail is not empty.
func fakeNftInPath(t *testing.T, fail string) (args string) {
	t.Helper()
	dir := t.TempDir()
	args = filepath.Join(dir, "args")
	script := "#!/bin/sh\necho \"$@\" > '" + args + "'\n"
	if fail != "" {
		script += "echo '" + fail + "' >&2\nexit 1\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "nft"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Cleanup(portguard.SetNftSearchDirs(nil))
	return args
}

func closedState(t *testing.T) *State {
	t.Helper()
	state, err := OpenState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SavePortGuard(portguard.State{Closed: []portguard.Port{tcpPort(8443)}}); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestOpenClosedPortsForgetsThemAndRemovesTheAgentsTable(t *testing.T) {
	args := fakeNftInPath(t, "")
	state := closedState(t)
	var out strings.Builder
	if err := OpenClosedPorts(context.Background(), state.Dir(), &out); err != nil {
		t.Fatalf("OpenClosedPorts: %v", err)
	}
	if saved, err := state.PortGuard(); err != nil || len(saved.Closed) != 0 {
		t.Errorf("the state folder holds %+v, %v, want nothing closed", saved, err)
	}
	raw, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(raw)); got != "delete table inet x_ui_agent_portguard" {
		t.Errorf("nft was run with %q, want it to delete the agent's table", got)
	}
	if !strings.Contains(out.String(), "open again") {
		t.Errorf("it said %q, want that the ports are open again", out.String())
	}
}

// Without nft there is no telling whether the rules are there, so it must not be said that the ports are open.
func TestOpenClosedPortsWithoutNftSaysHowToRemoveTheRules(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Cleanup(portguard.SetNftSearchDirs(nil))
	state := closedState(t)
	var out strings.Builder
	if err := OpenClosedPorts(context.Background(), state.Dir(), &out); err == nil {
		t.Error("OpenClosedPorts succeeded without nft")
	}
	if !strings.Contains(out.String(), "nft delete table inet x_ui_agent_portguard") || strings.Contains(out.String(), "open again") {
		t.Errorf("it said %q, want the command to remove the rules and no promise that they are gone", out.String())
	}
}
