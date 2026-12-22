package portguard

import (
	"slices"
	"sync"
	"time"
)

// SSHVerdicts keeps whether sshd answers on a port for a while, so that a page that looks every few seconds does not connect
// to the admin's services over and over. The zero value is ready to use.
type SSHVerdicts struct {
	// Now is the clock, time.Now unless a test sets another.
	Now func() time.Time

	mu    sync.Mutex
	known map[Port]sshVerdict
}

type sshVerdict struct {
	answers bool
	at      time.Time
}

// Answering returns which of ports sshd answers on. It asks, with Manager.SSHAnswering, only about those whose answer it
// does not hold or that is older than keep.
func (v *SSHVerdicts) Answering(ports []Port, keep time.Duration, ask func([]Port) []Port) []Port {
	now := time.Now
	if v.Now != nil {
		now = v.Now
	}
	var due []Port
	v.mu.Lock()
	for _, p := range ports {
		if last, held := v.known[p]; !held || now().Sub(last.at) >= keep {
			due = append(due, p)
		}
	}
	v.mu.Unlock()

	var found []Port
	if len(due) > 0 {
		found = ask(due)
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.known == nil {
		v.known = map[Port]sshVerdict{}
	}
	for _, p := range due {
		v.known[p] = sshVerdict{answers: slices.Contains(found, p), at: now()}
	}
	var out []Port
	for _, p := range ports {
		if v.known[p].answers {
			out = append(out, p)
		}
	}
	return out
}
