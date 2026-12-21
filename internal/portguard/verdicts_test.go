package portguard

import (
	"slices"
	"testing"
	"time"
)

// askCounter answers for one port only, and counts what it was asked about.
type askCounter struct {
	sshOn Port
	asked []Port
}

func (a *askCounter) ask(ports []Port) []Port {
	a.asked = append(a.asked, ports...)
	if slices.Contains(ports, a.sshOn) {
		return []Port{a.sshOn}
	}
	return nil
}

func TestSSHVerdictsAsksOnceWithinTheTimeItKeepsAnAnswer(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	v := &SSHVerdicts{Now: func() time.Time { return now }}
	a := &askCounter{sshOn: Port{9022, TCP}}
	open := []Port{{9022, TCP}, {8443, TCP}}
	for i := range 3 {
		if got := v.Answering(open, time.Minute, a.ask); !slices.Equal(got, []Port{{9022, TCP}}) {
			t.Fatalf("look %d: Answering = %v, want 9022/tcp", i+1, got)
		}
		now = now.Add(10 * time.Second)
	}
	if !slices.Equal(a.asked, open) {
		t.Errorf("asked about %v, want each port once", a.asked)
	}
}

func TestSSHVerdictsAsksAgainOnceAnAnswerIsOld(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	v := &SSHVerdicts{Now: func() time.Time { return now }}
	a := &askCounter{sshOn: Port{9022, TCP}}
	v.Answering([]Port{{9022, TCP}}, time.Minute, a.ask)
	a.sshOn = Port{}
	now = now.Add(time.Minute)
	if got := v.Answering([]Port{{9022, TCP}}, time.Minute, a.ask); len(got) != 0 {
		t.Errorf("Answering = %v after the answer was old and sshd was gone, want nothing", got)
	}
}

// A port that was not asked about before is asked at once, whatever is kept about the others.
func TestSSHVerdictsAsksOnlyAboutThePortsItDoesNotKnow(t *testing.T) {
	v := &SSHVerdicts{}
	a := &askCounter{sshOn: Port{9022, TCP}}
	v.Answering([]Port{{9022, TCP}}, time.Minute, a.ask)
	a.asked = nil
	got := v.Answering([]Port{{9022, TCP}, {2222, TCP}}, time.Minute, a.ask)
	if !slices.Equal(a.asked, []Port{{2222, TCP}}) || !slices.Equal(got, []Port{{9022, TCP}}) {
		t.Errorf("asked %v and answered %v, want only 2222/tcp asked and 9022/tcp answered", a.asked, got)
	}
}
