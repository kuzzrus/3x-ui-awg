package naiveproxy

import (
	"context"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// PortOpener lets a port through the firewall of the host for a while.
type PortOpener interface {
	// Open lets the port through and returns the func that ends this order's need of it, never nil. The error says why nothing was
	// done: it is for the log, and the order goes on without the hole.
	Open(ctx context.Context, port int) (release func(), err error)
}

// challengePort is where the HTTP-01 challenge is answered: :443 belongs to Xray, so a TLS-ALPN challenge could never reach this process.
const challengePort = 80

// openTimeout bounds the wait for the firewall to let the port through, which an order waits for.
const openTimeout = 25 * time.Second

// SetCertFirewall gives the manager the firewall that is to let port 80 through while a certificate is ordered; nil leaves it alone.
func (m *Manager) SetCertFirewall(f PortOpener) {
	m.fwMu.Lock()
	m.certFirewall = f
	m.fwMu.Unlock()
}

func (m *Manager) certFirewallOpener() PortOpener {
	m.fwMu.Lock()
	defer m.fwMu.Unlock()
	return m.certFirewall
}

// rounds keeps the challenge port open for each domain from the start of an order for its certificate to its end. Its lock guards
// the map alone and is never held while the firewall is waited for, so that no order, and no caller that holds a lock of the
// manager, waits for another's.
type rounds struct {
	mu      sync.Mutex
	release map[string]func()
}

// begin lets the port through for domain. An order that never said it ended is ended first, so that no hole is left behind it.
func (r *rounds) begin(opener PortOpener, domain string) {
	if opener == nil {
		return
	}
	r.end(domain)
	ctx, cancel := context.WithTimeout(context.Background(), openTimeout)
	defer cancel()
	release, err := opener.Open(ctx, challengePort)
	if err != nil {
		logger.Warningf("naiveproxy: cannot let %d/tcp through the firewall for the certificate of %s: %v", challengePort, domain, err)
	}
	r.mu.Lock()
	if r.release == nil {
		r.release = map[string]func(){}
	}
	r.release[domain] = release
	r.mu.Unlock()
}

// take removes the func that ends the hole of domain from the map and returns it, nil when none is open.
func (r *rounds) take(domain string) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	release := r.release[domain]
	delete(r.release, domain)
	return release
}

// end takes the hole of domain out. It is safe to call when none is open.
func (r *rounds) end(domain string) {
	if release := r.take(domain); release != nil {
		release()
	}
}

// endAsync is end for a caller that holds a lock of the manager, which the firewall must not be waited for under. The hole that is
// open now is the one it ends, whatever order begins after it.
func (r *rounds) endAsync(domain string) {
	if release := r.take(domain); release != nil {
		go release()
	}
}

// newCerts makes the certificate manager of this Manager, which asks the Manager for the firewall at each order.
func (m *Manager) newCerts(dir string) *certManager {
	cm := newCertManager(dir)
	cm.firewall = m.certFirewallOpener
	return cm
}
