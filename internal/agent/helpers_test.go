package agent

import (
	"encoding/json"
	"net"
	"sync"
	"testing"
)

const (
	markerFailTest  = "FAIL_TEST"
	markerFailStart = "FAIL_START"
	markerNoAPI     = "NO_API"
)

// picked holds the ports of the running tests: the kernel gives one out twice about once in 7000 picks.
var picked sync.Map

// pickPort is a port that nothing holds at host now, and that no running test has been given already.
func pickPort(t *testing.T, host string) (int, error) {
	t.Helper()
	for {
		l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			return 0, err
		}
		port := l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
		if _, had := picked.LoadOrStore(port, true); !had {
			t.Cleanup(func() { picked.Delete(port) })
			return port, nil
		}
	}
}

// freePort was free on the IPv4 loopback just now. Other test binaries run beside this one and may take it at any
// moment, so a test that wants the code to keep it asks for that only while nothing holds it.
func freePort(t *testing.T) int {
	t.Helper()
	port, err := pickPort(t, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// testConfig is a config the agent accepts. mark lands in the env section, which a
// running core can only take by restarting.
type testConfig struct {
	apiPort  int
	logLevel string
	mark     string
	inbounds []map[string]any
}

func (c testConfig) value() map[string]any {
	level := c.logLevel
	if level == "" {
		level = "warning"
	}
	inbounds := []any{map[string]any{
		"tag": "api", "listen": "127.0.0.1", "port": c.apiPort, "protocol": "tunnel",
		"settings": map[string]any{"rewriteAddress": "127.0.0.1"},
	}}
	for _, in := range c.inbounds {
		inbounds = append(inbounds, in)
	}
	cfg := map[string]any{
		"log":       map[string]any{"loglevel": level, "access": "/var/log/x-ui/access.log", "error": "none"},
		"api":       map[string]any{"tag": "api", "services": []string{"HandlerService", "StatsService", "RoutingService"}},
		"inbounds":  inbounds,
		"outbounds": []any{map[string]any{"protocol": "freedom", "tag": "direct"}},
		"routing": map[string]any{
			"rules": []any{map[string]any{"type": "field", "inboundTag": []string{"api"}, "outboundTag": "api"}},
		},
		"stats": map[string]any{},
		"policy": map[string]any{
			"levels": map[string]any{"0": map[string]any{"statsUserUplink": true, "statsUserDownlink": true}},
			"system": map[string]any{"statsInboundUplink": true, "statsInboundDownlink": true},
		},
	}
	if c.mark != "" {
		cfg["env"] = map[string]any{"AGENT_TEST": c.mark}
	}
	return cfg
}

func (c testConfig) compact(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(c.value())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
