package unattendedupgrades

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/hostaction"
)

// runName is what hostaction calls the run, which lets it tell whether the run still goes.
const runName = "unattended-upgrade -v"

// runTimeout is how long RunNow waits for a run, long enough for a real batch of security updates. One still going then
// is left to finish, since apt stopped halfway leaves dpkg unfinished, and no other starts beside it.
const runTimeout = 15 * time.Minute

// RunState is the terminal (or in-progress) state of the most recent RunNow.
type RunState string

const (
	RunPending RunState = "pending"
	RunRunning RunState = "running"
	RunSuccess RunState = "success"
	RunFailed  RunState = "failed"
)

// RunStatus is RunNow's own durable record of its most recent invocation,
// written to StatusPath so it survives a panel restart -- mirroring
// panel.PanelService's own "read the status file back, treat missing/stale
// as pending" shape for its self-update job.
type RunStatus struct {
	RunID     string   `json:"runId"`
	State     RunState `json:"state"`
	StartedAt int64    `json:"startedAt"`
	EndedAt   int64    `json:"endedAt,omitempty"`
	Tail      string   `json:"tail,omitempty"`
}

var runMu sync.Mutex

// RunNow launches `unattended-upgrade` in the background and returns
// immediately with a run ID -- a real run can take minutes, far too long
// for a single blocking HTTP request. Refuses to start a second run while
// one is already in flight rather than letting two invocations race over
// the same dpkg lock (the second would just fail on the lock anyway, but
// failing fast here gives a clearer error than dpkg's own).
func RunNow() (string, error) {
	runMu.Lock()
	defer runMu.Unlock()

	if current, err := readRunStatus(); err == nil && current.State == RunRunning &&
		!staleRunning(current) {
		return "", fmt.Errorf("an unattended-upgrade run is already in progress (started %s)",
			time.Unix(current.StartedAt, 0).Format(time.RFC3339))
	}

	runID := fmt.Sprintf("%d", time.Now().UnixNano())
	startedAt := time.Now().Unix()
	if err := writeRunStatus(RunStatus{RunID: runID, State: RunRunning, StartedAt: startedAt}); err != nil {
		return "", err
	}

	go execute(context.Background(), runID, startedAt)
	return runID, nil
}

func execute(parent context.Context, runID string, startedAt int64) {
	ctx, cancel := context.WithTimeout(parent, runTimeout)
	defer cancel()

	// A run that outlives the wait ends later, and then says how: its record must not stay one that nobody can read.
	var mu sync.Mutex
	endedLater := false

	// -v: enough output for the panel's log view without --debug's volume; never --dry-run, RunNow means run it.
	// The shell merges stderr into stdout, so the log keeps both in the order they were written.
	res, runErr := hostaction.Run(ctx, hostaction.Spec{
		Name: runName,
		Argv: []string{"sh", "-c", "exec unattended-upgrade -v 2>&1"},
		Env:  noninteractiveEnv,
		OnEnd: func(res hostaction.Result, err error) {
			mu.Lock()
			defer mu.Unlock()
			endedLater = true
			recordRun(runID, startedAt, res, err)
		},
	})

	// A run that ended in the instant between the wait and this line has said how it ended already.
	mu.Lock()
	defer mu.Unlock()
	var detached *hostaction.DetachedError
	if endedLater && errors.As(runErr, &detached) {
		return
	}
	recordRun(runID, startedAt, res, runErr)
}

// recordRun writes how a run ended, with what it printed, or that it goes on when the panel stopped waiting for it.
func recordRun(runID string, startedAt int64, res hostaction.Result, runErr error) {
	out := string(res.Stdout)
	status := RunStatus{
		RunID:     runID,
		State:     RunSuccess,
		StartedAt: startedAt,
		EndedAt:   time.Now().Unix(),
	}
	var detached *hostaction.DetachedError
	switch {
	case errors.As(runErr, &detached):
		// The record says the run goes on, until it says how it ended, or GetRunStatus finds that nothing runs any more.
		status.State, status.EndedAt = RunRunning, 0
		out = fmt.Sprintf("The panel stopped waiting after %s and left the run to finish, as stopping apt halfway can leave dpkg unfinished. How it ends is in the panel log.", runTimeout)
	case runErr != nil:
		status.State = RunFailed
		out = strings.TrimRight(out, "\n")
		if out != "" {
			out += "\n"
		}
		out += runErr.Error()
	}
	status.Tail = tail(out, 4000)
	_ = os.MkdirAll(logDir(), 0o700)
	_ = os.WriteFile(LogPath(), []byte(out), 0o600)
	_ = writeRunStatus(status)
}

// staleRunning reports whether a recorded "running" status is an abandoned record: nothing runs any more, the panel having
// restarted mid-run or the run having ended after the panel stopped waiting. The minute is for a run that just started.
func staleRunning(status RunStatus) bool {
	return time.Now().Unix()-status.StartedAt > 60 && !hostaction.Running(runName)
}

// GetRunStatus reports the most recent RunNow invocation, read back from
// disk so it survives a panel restart. A missing file (never run yet) reads
// as RunPending, not an error, mirroring panel.PanelService.GetUpdateStatus.
func GetRunStatus() RunStatus {
	status, err := readRunStatus()
	if err != nil {
		return RunStatus{State: RunPending}
	}
	if status.State == RunRunning && staleRunning(status) {
		status.State = RunFailed
		status.Tail = "run status unknown: the run ended after the panel stopped waiting for it, or the panel restarted before it could report its own outcome; the panel log says how it ended"
	}
	return status
}

func readRunStatus() (RunStatus, error) {
	data, err := os.ReadFile(StatusPath())
	if err != nil {
		return RunStatus{}, err
	}
	var status RunStatus
	if err := json.Unmarshal(data, &status); err != nil {
		return RunStatus{}, err
	}
	return status, nil
}

func writeRunStatus(status RunStatus) error {
	if err := os.MkdirAll(logDir(), 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", logDir(), err)
	}
	data, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(StatusPath(), data, 0o600)
}

// tail returns at most the last max bytes of s, so a very verbose run's
// output doesn't bloat the status file or the API response.
func tail(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[len(s)-max:]
}
