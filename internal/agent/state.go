package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/portguard"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

const (
	guidFile      = "guid"
	lastGoodFile  = "last-good.json"
	sidecarsFile  = "sidecars.json"
	decoyFile     = "decoy.json"
	tproxyFile    = "tproxy.json"
	portGuardFile = "portguard.json"
	stateDirMode  = 0o700
	stateMode     = 0o600
)

// State is the agent's small memory on disk: its identity and the config that last ran.
type State struct {
	dir string
	mu  sync.Mutex // makes the first Guid read-or-create exclusive
}

// OpenState creates the folder if needed; everything in it is private to the agent.
func OpenState(dir string) (*State, error) {
	if err := os.MkdirAll(dir, stateDirMode); err != nil {
		return nil, err
	}
	return &State{dir: dir}, nil
}

// Guid is the agent's stable identity, created on first use. The master learns it
// from every status and uses it to tell nodes apart across address changes.
func (s *State) Guid() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, guidFile)
	raw, err := os.ReadFile(path)
	if err == nil {
		if guid, parseErr := uuid.Parse(strings.TrimSpace(string(raw))); parseErr == nil {
			return guid.String(), nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	guid := uuid.NewString()
	if err := xray.WriteFileAtomic(path, []byte(guid+"\n"), stateMode); err != nil {
		return "", err
	}
	return guid, nil
}

// Saved is a config that ran: the exact body the master sent and the policy it came
// with, from which the revision is recomputed.
type Saved struct {
	Body                 []byte `json:"config"`
	RestartOnUserRemoval bool   `json:"restartOnUserRemoval"`
}

// LastGood returns the last config that started, or nil before the first one.
func (s *State) LastGood() (*Saved, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, lastGoodFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var saved Saved
	if err := json.Unmarshal(raw, &saved); err != nil || len(saved.Body) == 0 {
		return nil, fmt.Errorf("last good config in %s is unreadable", s.dir)
	}
	return &saved, nil
}

// SaveLastGood replaces the stored config in one atomic step, so a crash leaves
// either the old one or the new one and never a torn file.
func (s *State) SaveLastGood(body []byte, restartOnUserRemoval bool) error {
	raw, err := json.Marshal(Saved{Body: body, RestartOnUserRemoval: restartOnUserRemoval})
	if err != nil {
		return err
	}
	return xray.WriteFileAtomic(filepath.Join(s.dir, lastGoodFile), raw, stateMode)
}

// Sidecars is the helper programs the master last told the agent to run, so a reboot with the master
// unreachable still brings them up. A name this build does not know, as after a downgrade, is left out.
func (s *State) Sidecars() ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, sidecarsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var spec agentproto.SidecarsSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("the helper programs in %s are unreadable", s.dir)
	}
	known := slices.DeleteFunc(spec.Enabled, func(name string) bool { return !slices.Contains(agentproto.KnownSidecars, name) })
	return agentproto.NormalizeSidecars(known)
}

// SaveSidecars replaces the stored list in one atomic step, like the config.
func (s *State) SaveSidecars(names []string) error {
	raw, err := json.Marshal(agentproto.SidecarsSpec{Enabled: append([]string{}, names...)})
	if err != nil {
		return err
	}
	return xray.WriteFileAtomic(filepath.Join(s.dir, sidecarsFile), raw, stateMode)
}

// Decoy is the decoy the master last told the agent to serve, so a reboot with the master unreachable
// still serves it; none before the first one. One this build cannot serve, as after a downgrade, is none.
func (s *State) Decoy() (agentproto.DecoySpec, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, decoyFile))
	if errors.Is(err, fs.ErrNotExist) {
		return agentproto.DecoySpec{}, nil
	}
	if err != nil {
		return agentproto.DecoySpec{}, err
	}
	var spec agentproto.DecoySpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return agentproto.DecoySpec{}, fmt.Errorf("the decoy in %s is unreadable", s.dir)
	}
	spec, err = agentproto.NormalizeDecoy(spec, decoyRules())
	if err != nil {
		return agentproto.DecoySpec{}, fmt.Errorf("the decoy in %s cannot be served: %w", s.dir, err)
	}
	return spec, nil
}

// SaveDecoy replaces the stored decoy in one atomic step, like the config.
func (s *State) SaveDecoy(spec agentproto.DecoySpec) error {
	raw, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	return xray.WriteFileAtomic(filepath.Join(s.dir, decoyFile), raw, stateMode)
}

// Tproxy is the Telegram proxy inbounds the master last told the agent to serve, so a reboot with the master
// unreachable still serves them; none before the first one.
func (s *State) Tproxy() (agentproto.TproxySpec, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, tproxyFile))
	if errors.Is(err, fs.ErrNotExist) {
		return agentproto.TproxySpec{}, nil
	}
	if err != nil {
		return agentproto.TproxySpec{}, err
	}
	var spec agentproto.TproxySpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return agentproto.TproxySpec{}, fmt.Errorf("the Telegram proxy inbounds in %s are unreadable", s.dir)
	}
	return agentproto.NormalizeTproxy(spec)
}

// SaveTproxy replaces the stored list in one atomic step, like the config; it holds the secrets of clients.
func (s *State) SaveTproxy(spec agentproto.TproxySpec) error {
	raw, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	return xray.WriteFileAtomic(filepath.Join(s.dir, tproxyFile), raw, stateMode)
}

// PortGuard is the ports closed in the firewall and the change that waits to be confirmed, none before the first one.
func (s *State) PortGuard() (portguard.State, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, portGuardFile))
	if errors.Is(err, fs.ErrNotExist) {
		return portguard.State{}, nil
	}
	if err != nil {
		return portguard.State{}, err
	}
	var st portguard.State
	if err := json.Unmarshal(raw, &st); err != nil {
		return portguard.State{}, fmt.Errorf("the closed ports in %s are unreadable", s.dir)
	}
	return st, nil
}

// SavePortGuard replaces the stored closed ports in one atomic step, like the config.
func (s *State) SavePortGuard(st portguard.State) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return xray.WriteFileAtomic(filepath.Join(s.dir, portGuardFile), raw, stateMode)
}

// Dir is the folder the state lives in, which the agent's other private files share.
func (s *State) Dir() string { return s.dir }
