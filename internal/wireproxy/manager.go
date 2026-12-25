// Package wireproxy manages the panel's WARP-via-wireproxy sidecar: Cloudflare
// WARP reached through wireproxy (github.com/pufferffish/wireproxy), a
// userspace WireGuard-to-SOCKS5 bridge, exposed on the loopback SOCKS5 port of
// its proxy.conf for Xray to use as an outbound. Distinct from the existing WarpService
// (internal/web/service/integration/warp.go), which registers a WARP device
// against Cloudflare's own API and builds a native WireGuard outbound with no
// external process at all -- this package instead runs an actual sidecar,
// the same general shape as internal/tor and internal/psiphon, and adds
// something neither of those give: continuous, self-healing endpoint health
// checking (Cloudflare WARP endpoints periodically go bad; this notices and
// rotates automatically instead of leaving a dead outbound in place).
//
// Unlike Tor/AdGuard/Psiphon, this package does not own a process directly.
// It wraps github.com/kuzzrus/WARP_WireProxy_Manager (warpwp), the admin's
// own already-built, already-maintained installer and manager for exactly
// this setup -- a full tool in its own right (endpoint scanning with its own
// stability metric, a cron-or-systemd-timer scheduler, doctor-style
// diagnostics, a routing guard against a real footgun: a stray `wg-quick up
// warp` turning the whole VPS into a WARP client and breaking its own
// inbound connectivity). Re-deriving any of that in Go would be worse than
// what already exists, so this package is deliberately thin: place the
// vendored scripts, shell out to warpwp's own CLI for every real action, and
// parse `warpwp --status-json` -- already a rich, structured status blob --
// instead of inventing a second source of truth.
//
// warpwp.sh/warp-wireproxy-native.sh are vendored via go:embed, byte for byte
// the assets of one signed release of the manager (manager_test.go pins their
// digests). Install runs warpwp's --install-current, which sets up with the
// scripts on disk and fetches none; plain --install would first replace them
// with the latest signed release, so a panel build could run scripts it never
// shipped or reviewed. Outside that pin stay what the native script downloads
// itself (wgcf, wireproxy, OS packages) and an admin's own warpwp --update; a
// Repair that finds the native script gone (after Uninstall) refuses rather
// than let warpwp fetch the latest signed release itself.
//
// What changes the host runs through internal/hostaction as a unit of its own: the panel's unit cannot write below /usr
// and /etc.
//
// This carries real system-level blast radius none of Tor/AdGuard/Psiphon
// do: warpwp runs as root, installs OS packages via the host's own package
// manager, and writes systemd units, cron/timer files, and WireGuard
// configuration. Install and Uninstall say so plainly to the admin in the
// frontend's own confirm copy, not just here.
package wireproxy

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/hostaction"
)

// serviceName is the systemd unit warp-wireproxy-native.sh installs.
const serviceName = "wireproxy"

// managerBinPath/nativeBinPath are hardcoded absolute paths because the
// vendored scripts hardcode them too (MANAGER_BIN/NATIVE_BIN in warpwp.sh) --
// every internal warpwp codepath that shells out to the native script or
// re-execs itself assumes these exact locations, so this package cannot
// relocate them under GetBinFolderPath() the way Tor/AdGuard/Psiphon do.
// Vars, not consts, purely so tests can point them at a throwaway temp file
// instead of the real /usr/local/bin.
var (
	managerBinPath = "/usr/local/bin/warpwp"
	nativeBinPath  = "/usr/local/bin/warp-wireproxy-native.sh"
)

// systemctlPath is a var so tests can stand in for systemd.
var systemctlPath = "systemctl"

//go:embed warpwp.sh
var managerScript []byte

//go:embed warp-wireproxy-native.sh
var nativeScript []byte

// IsInstalled reports whether the manager script is in place. Mirrors
// adguard/psiphon's IsInstalled -- the settings UI checks this before
// offering Start/Status actions.
func IsInstalled() bool {
	info, err := os.Stat(managerBinPath)
	return err == nil && info.Mode().IsRegular()
}

// run runs one warpwp action that changes the host through internal/hostaction: as a unit of its own, so that it can
// write under /usr and /etc although the panel's unit may not, and outlives a restart of the panel.
func run(ctx context.Context, args ...string) ([]byte, error) {
	return runWithInput(ctx, "", args...)
}

// runWithInput is run for an action that asks a question on stdin. Without an answer the script's set -e aborts at the
// read, so --remove would exit before it stops or deletes anything.
func runWithInput(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	res, err := hostaction.Run(ctx, hostaction.Spec{
		Name:         "warpwp " + strings.Join(args, " "),
		Argv:         append([]string{"bash", managerBinPath}, args...),
		Stdin:        stdin,
		StopOnCancel: stoppable[args[0]],
		MaxRuntime:   maxRuntime[args[0]],
	})
	return res.Stdout, err
}

// stoppable are the actions that are stopped, with everything they started, when their time is up: they scan and rewrite
// what the next scan rebuilds. The others install, remove or clean up, and are left to finish.
var stoppable = map[string]bool{
	"--" + string(RepairCheck):     true,
	"--" + string(RepairQuickScan): true,
	"--" + string(RepairDeepScan):  true,
}

// maxRuntime caps how long the unit of a scan may run, should the panel be gone before it ends one.
var maxRuntime = map[string]time.Duration{
	"--" + string(RepairCheck):     15 * time.Minute,
	"--" + string(RepairQuickScan): 15 * time.Minute,
	"--" + string(RepairDeepScan):  15 * time.Minute,
}

// runLocal runs a read-only warpwp action as a child of the panel: the status is polled and writes nothing, so it needs
// no unit of its own, and a status that hangs is stopped with its whole process group.
func runLocal(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "bash", append([]string{managerBinPath}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	finished := stopGroupOnCancel(cmd)
	err := cmd.Run()
	finished()
	if err != nil {
		return nil, fmt.Errorf("warpwp %v: %w: %s", args, err, bytes.TrimSpace(stderr.Bytes()))
	}
	return stdout.Bytes(), nil
}

// Start enables the service again and starts it. systemd is asked directly: warpwp's CLI has no "just start" action
// short of a full install.
func Start(ctx context.Context) error {
	if !IsInstalled() {
		return fmt.Errorf("wireproxy is not installed")
	}
	return systemctl(ctx, "enable", "--now", serviceName)
}

// Stop switches the service off and leaves the installation in place. Disabled, not only stopped: warpwp's scheduled
// check starts a stopped service again within minutes and skips a disabled one.
func Stop(ctx context.Context) error {
	return systemctl(ctx, "disable", "--now", serviceName)
}

func systemctl(ctx context.Context, args ...string) error {
	if out, err := exec.CommandContext(ctx, systemctlPath, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}

// switchedOff is whether the service is stopped and disabled, as Stop leaves it: warpwp's check then does nothing.
func switchedOff(ctx context.Context) bool {
	if exec.CommandContext(ctx, systemctlPath, "is-active", "--quiet", serviceName).Run() == nil {
		return false
	}
	state, _ := exec.CommandContext(ctx, systemctlPath, "is-enabled", serviceName).Output()
	switch strings.TrimSpace(string(state)) {
	case "disabled", "masked", "masked-runtime":
		return true
	}
	return false
}

// RepairMode selects how hard Repair looks for a working Cloudflare
// endpoint, mirroring warpwp's own --check/--quick-scan/--deep-scan.
type RepairMode string

const (
	RepairCheck     RepairMode = "check"
	RepairQuickScan RepairMode = "quick-scan"
	RepairDeepScan  RepairMode = "deep-scan"
)

// Repair re-runs warpwp's own endpoint scan/repair -- the same action its
// cron/timer scheduler already performs periodically, exposed here for an
// admin who does not want to wait for the next tick.
func Repair(ctx context.Context, mode RepairMode) error {
	switch mode {
	case RepairCheck, RepairQuickScan, RepairDeepScan:
	default:
		return fmt.Errorf("unknown repair mode %q", mode)
	}
	if !nativeScriptPlaced() {
		return fmt.Errorf("%s is not in place: warpwp would replace both scripts with the latest release instead of scanning with the vendored ones -- run Install first", nativeBinPath)
	}
	if switchedOff(ctx) {
		return fmt.Errorf("wireproxy is stopped: start it first")
	}
	_, err := run(ctx, "--"+string(mode))
	return err
}

// nativeScriptPlaced reports whether the script warpwp execs is on disk and executable. Where it is not, a scan makes
// warpwp replace both scripts with the latest release first: the fetch Install exists to avoid.
func nativeScriptPlaced() bool {
	info, err := os.Stat(nativeBinPath)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// FixRouting clears dangerous system-wide WARP routing outside wireproxy's
// own management (see Status.RoutingGuard.Danger and this package's own doc
// comment) without touching wireproxy's own SOCKS5 setup -- the UI exposes
// this specifically so clearing it never requires SSH either. The manager
// only cleans up when told --force and otherwise warns and succeeds.
func FixRouting(ctx context.Context) error {
	_, err := run(ctx, actionFixRouting, "--force")
	return err
}
