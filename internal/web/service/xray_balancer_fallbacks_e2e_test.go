package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	statsService "github.com/xtls/xray-core/app/stats/command"

	"github.com/mhsanaei/3x-ui/v3/internal/testport"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

const (
	fallbackUser   = "u@e2e"
	fallbackExitID = "11111111-1111-4111-8111-111111111111"
)

// fallbackExits are VLESS outbounds to a server on the same core: a freedom exit would be spliced past the
// counters this test reads. A dead one dials a port nothing listens on.
func fallbackExits(t *testing.T, server int, alive ...string) []any {
	t.Helper()
	closed := testport.TCP(t)
	exits := []any{map[string]any{"tag": "direct", "protocol": "freedom"}}
	for _, tag := range []string{"lv_up", "ee_up", "wireproxy"} {
		port := closed
		if slices.Contains(alive, tag) {
			port = server
		}
		exits = append(exits, map[string]any{"tag": tag, "protocol": "vless", "settings": map[string]any{
			"address": "127.0.0.1", "port": port, "id": fallbackExitID, "encryption": "none",
		}})
	}
	return append(exits, map[string]any{"tag": "exit-server-out", "protocol": "freedom", "settings": map[string]any{
		"finalRules": []any{map[string]any{"action": "allow"}},
	}})
}

// TestBalancerFallbacksOnARealCore drives the config the panel builds: which exit carries a user's traffic, over
// TCP and UDP, and that the user is charged for it once.
func TestBalancerFallbacksOnARealCore(t *testing.T) {
	bin := os.Getenv("XRAY_E2E_BINARY")
	if bin == "" {
		t.Skip("set XRAY_E2E_BINARY to an xray built from go.mod's xray-core (go build github.com/xtls/xray-core/main)")
	}
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(probe.Close)
	payload := bytes.Repeat([]byte{'x'}, 1<<20)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(payload) }))
	t.Cleanup(site.Close)
	echo := startUDPEcho(t)

	leastPing := map[string]any{"type": "leastPing"}
	threeSteps := []any{map[string]any{
		"tag": "ee-lv", "selector": []any{"lv_up"}, "strategy": leastPing,
		"fallbackTag": "ee_up", "fallbackTag2": "wireproxy",
	}}
	// What the panel's page writes for a balancer that falls back to another balancer.
	chained := []any{
		map[string]any{"tag": "ee-lv", "selector": []any{"lv_up"}, "strategy": leastPing, "fallbackTag": "_bl_ee-wp"},
		map[string]any{"tag": "ee-wp", "selector": []any{"ee_up"}, "strategy": leastPing, "fallbackTag": "wireproxy"},
	}

	for _, tc := range []struct {
		name      string
		balancers []any
		observed  []any
		alive     []string
		want      string
	}{
		{"the selector carries it while it answers", threeSteps, []any{"lv_up"}, []string{"lv_up", "ee_up", "wireproxy"}, "lv_up"},
		{"the fallback carries it when the selector does not answer", threeSteps, []any{"lv_up"}, []string{"ee_up", "wireproxy"}, "ee_up"},
		{"the second fallback carries it when neither answers", threeSteps, []any{"lv_up"}, []string{"wireproxy"}, "wireproxy"},
		{"a balancer as fallback charges the user once", chained, []any{"lv_up", "ee_up"}, []string{"ee_up", "wireproxy"}, "ee_up"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupSettingTestDB(t)
			apiPort, socksPort, exitPort := testport.TCP(t), testport.TCP(t), testport.TCP(t)
			editTemplate(t, func(template map[string]any) {
				delete(template, "metrics")
				template["inbounds"] = []any{
					map[string]any{
						"tag": "api", "listen": "127.0.0.1", "port": apiPort, "protocol": "tunnel",
						"settings": map[string]any{"rewriteAddress": "127.0.0.1"},
					},
					map[string]any{
						"tag": "e2e-in", "listen": "127.0.0.1", "port": socksPort, "protocol": "socks",
						"settings": map[string]any{
							"auth": "password", "udp": true, "ip": "127.0.0.1",
							"accounts": []any{map[string]any{"user": fallbackUser, "pass": "p"}},
						},
					},
					map[string]any{
						"tag": "exit-server", "listen": "127.0.0.1", "port": exitPort, "protocol": "vless",
						"settings": map[string]any{"decryption": "none", "clients": []any{map[string]any{"id": fallbackExitID}}},
					},
				}
				template["outbounds"] = fallbackExits(t, exitPort, tc.alive...)
				template["policy"] = map[string]any{
					"levels": map[string]any{"0": map[string]any{"statsUserUplink": true, "statsUserDownlink": true}},
					"system": map[string]any{"statsOutboundUplink": true, "statsOutboundDownlink": true},
				}
				rules := []any{
					map[string]any{"type": "field", "inboundTag": []any{"api"}, "outboundTag": "api"},
					map[string]any{"type": "field", "inboundTag": []any{"exit-server"}, "outboundTag": "exit-server-out"},
				}
				if len(tc.balancers) == 2 {
					template["outbounds"] = append(template["outbounds"].([]any), map[string]any{
						"tag": "_bl_ee-wp", "protocol": "loopback", "settings": map[string]any{"inboundTag": "_bl_ee-wp"},
					})
					rules = append(rules, map[string]any{"type": "field", "inboundTag": []any{"_bl_ee-wp"}, "balancerTag": "ee-wp"})
				}
				rules = append(rules, map[string]any{"type": "field", "inboundTag": []any{"e2e-in"}, "balancerTag": "ee-lv"})
				template["routing"] = map[string]any{"domainStrategy": "AsIs", "rules": rules, "balancers": tc.balancers}
				template["observatory"] = map[string]any{
					"subjectSelector": tc.observed, "probeURL": probe.URL,
					"probeInterval": "200ms", "enableConcurrency": true,
				}
			})
			cfg, err := (&XrayService{}).GetXrayConfig()
			if err != nil {
				t.Fatalf("GetXrayConfig: %v", err)
			}
			stats := startFallbackCore(t, bin, cfg, apiPort)

			proxy := &url.URL{Scheme: "socks5", User: url.UserPassword(fallbackUser, "p"), Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort))}
			client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
			deadline := time.Now().Add(20 * time.Second)
			var counters map[string]int64
			for {
				stats()
				got, err := download(client, site.URL)
				counters = stats()
				carried := ""
				for _, tag := range []string{"direct", "lv_up", "ee_up", "wireproxy"} {
					if counters["outbound>>>"+tag+">>>traffic>>>downlink"] >= int64(len(payload)) {
						carried += tag
					}
				}
				if err == nil && got == len(payload) && carried == tc.want {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the download went through %q (%d bytes, %v), want %q", carried, got, err, tc.want)
				}
				time.Sleep(200 * time.Millisecond)
			}
			charged := counters["user>>>"+fallbackUser+">>>traffic>>>downlink"]
			if charged < int64(len(payload)) || charged > int64(len(payload))*3/2 {
				t.Fatalf("the user was charged %d bytes for a download of %d", charged, len(payload))
			}
			if err := udpEchoThrough(proxy, echo); err != nil {
				t.Fatalf("UDP through %q: %v", tc.want, err)
			}
		})
	}
}

// TestBalancerHopKeepsPrivateAddressesShut: behind both steps, the client of a VLESS inbound still cannot reach the
// server's own addresses through a freedom exit that says nothing about them.
func TestBalancerHopKeepsPrivateAddressesShut(t *testing.T) {
	bin := os.Getenv("XRAY_E2E_BINARY")
	if bin == "" {
		t.Skip("set XRAY_E2E_BINARY to an xray built from go.mod's xray-core (go build github.com/xtls/xray-core/main)")
	}
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(probe.Close)
	open := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("open")) }))
	t.Cleanup(open.Close)
	var reached atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	t.Cleanup(private.Close)

	setupSettingTestDB(t)
	apiPort, frontPort, vlessPort, closed := testport.TCP(t), testport.TCP(t), testport.TCP(t), testport.TCP(t)
	vless := func(tag string, port int) map[string]any {
		return map[string]any{"tag": tag, "protocol": "vless", "settings": map[string]any{
			"address": "127.0.0.1", "port": port, "id": fallbackExitID, "encryption": "none",
		}}
	}
	editTemplate(t, func(template map[string]any) {
		delete(template, "metrics")
		template["inbounds"] = []any{
			map[string]any{
				"tag": "api", "listen": "127.0.0.1", "port": apiPort, "protocol": "tunnel",
				"settings": map[string]any{"rewriteAddress": "127.0.0.1"},
			},
			map[string]any{"tag": "front", "listen": "127.0.0.1", "port": frontPort, "protocol": "socks", "settings": map[string]any{}},
			map[string]any{
				"tag": "clients", "listen": "127.0.0.1", "port": vlessPort, "protocol": "vless",
				"settings": map[string]any{"decryption": "none", "clients": []any{map[string]any{"id": fallbackExitID}}},
			},
		}
		// The one private address the exit is told to allow shows that the chain reaches it at all.
		template["outbounds"] = []any{
			map[string]any{"tag": "direct", "protocol": "freedom"},
			vless("to-clients", vlessPort), vless("lv_up", closed), vless("ee_up", closed),
			map[string]any{"tag": "plain", "protocol": "freedom", "settings": map[string]any{
				"finalRules": []any{map[string]any{"action": "allow", "port": open.Listener.Addr().(*net.TCPAddr).Port}},
			}},
		}
		template["routing"] = map[string]any{
			"domainStrategy": "AsIs",
			"rules": []any{
				map[string]any{"type": "field", "inboundTag": []any{"api"}, "outboundTag": "api"},
				map[string]any{"type": "field", "inboundTag": []any{"front"}, "outboundTag": "to-clients"},
				map[string]any{"type": "field", "inboundTag": []any{"clients"}, "balancerTag": "ee-lv"},
			},
			"balancers": []any{map[string]any{
				"tag": "ee-lv", "selector": []any{"lv_up"}, "strategy": map[string]any{"type": "leastPing"},
				"fallbackTag": "ee_up", "fallbackTag2": "plain",
			}},
		}
		template["observatory"] = map[string]any{
			"subjectSelector": []any{"lv_up"}, "probeURL": probe.URL, "probeInterval": "200ms", "enableConcurrency": true,
		}
	})
	cfg, err := (&XrayService{}).GetXrayConfig()
	if err != nil {
		t.Fatalf("GetXrayConfig: %v", err)
	}
	startFallbackCore(t, bin, cfg, apiPort)

	proxy := &url.URL{Scheme: "socks5", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(frontPort))}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err = download(client, open.URL); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the chain never reached the exit: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if _, err := download(client, private.URL); err == nil || reached.Load() != 0 {
		t.Fatalf("a client reached a private address behind the chain: %v, %d requests", err, reached.Load())
	}
}

// startFallbackCore runs cfg on a real core and returns a reader of its traffic counters that resets them.
func startFallbackCore(t *testing.T, bin string, cfg *xray.Config, apiPort int) func() map[string]int64 {
	t.Helper()
	binDir := t.TempDir()
	if err := os.Symlink(bin, filepath.Join(binDir, xray.GetBinaryName())); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XUI_BIN_FOLDER", binDir)
	process := xray.NewTestProcess(cfg, filepath.Join(binDir, "config.json"))
	if err := process.Start(); err != nil {
		t.Fatalf("start xray: %v", err)
	}
	t.Cleanup(func() { _ = process.Stop() })

	api := &xray.XrayAPI{}
	deadline := time.Now().Add(15 * time.Second)
	for {
		err := api.Init(apiPort)
		if err == nil {
			_, err = api.GetBalancerInfo("ee-lv")
		}
		if err == nil {
			break
		}
		if time.Now().After(deadline) || !process.IsRunning() {
			t.Fatalf("xray never answered: %v (%s)", err, process.GetResult())
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Cleanup(api.Close)
	return func() map[string]int64 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		response, err := (*api.StatsServiceClient).QueryStats(ctx, &statsService.QueryStatsRequest{Reset_: true})
		if err != nil {
			t.Fatalf("query stats: %v", err)
		}
		counters := map[string]int64{}
		for _, stat := range response.GetStat() {
			counters[stat.Name] = stat.Value
		}
		return counters
	}
}

func download(client *http.Client, from string) (int, error) {
	response, err := client.Get(from)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	return len(body), err
}

func startUDPEcho(t *testing.T) *net.UDPAddr {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = conn.WriteToUDP(buf[:n], from)
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr)
}

// udpEchoThrough sends one datagram to echo through the SOCKS5 proxy and waits for it to come back.
func udpEchoThrough(proxy *url.URL, echo *net.UDPAddr) error {
	control, err := net.DialTimeout("tcp", proxy.Host, 5*time.Second)
	if err != nil {
		return err
	}
	defer func() { _ = control.Close() }()
	_ = control.SetDeadline(time.Now().Add(5 * time.Second))
	password, _ := proxy.User.Password()
	name := proxy.User.Username()
	login := append(append([]byte{1, byte(len(name))}, name...), byte(len(password)))
	reply := make([]byte, 10)
	for _, step := range []struct {
		send []byte
		want int
	}{{[]byte{5, 1, 2}, 2}, {append(login, password...), 2}, {[]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}, 10}} {
		if _, err := control.Write(step.send); err != nil {
			return err
		}
		if _, err := io.ReadFull(control, reply[:step.want]); err != nil {
			return err
		}
	}
	relay := &net.UDPAddr{IP: net.IP(reply[4:8]), Port: int(binary.BigEndian.Uint16(reply[8:10]))}
	conn, err := net.DialUDP("udp", nil, relay)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	datagram := append([]byte{0, 0, 0, 1}, echo.IP.To4()...)
	datagram = binary.BigEndian.AppendUint16(datagram, uint16(echo.Port))
	datagram = append(datagram, "ping"...)
	answer := make([]byte, 2048)
	for range 5 {
		if _, err = conn.Write(datagram); err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		var n int
		if n, err = conn.Read(answer); err == nil && bytes.HasSuffix(answer[:n], []byte("ping")) {
			return nil
		}
	}
	return err
}
