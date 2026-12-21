// Package agentproto is the wire contract between a master panel and an
// x-ui-agent node: paths, JSON bodies, the pairing bundle and TLS identity.
package agentproto

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	// PathConfig takes the rendered Xray config as the raw request body.
	PathConfig  = "/v1/config"
	PathStatus  = "/v1/status"
	PathStats   = "/v1/stats"
	PathRestart = "/v1/restart"
	// PathGeo lists the geo files the agent holds (GET) and stores one (PUT).
	PathGeo = "/v1/geo"
	// PathLogs returns the last lines of the agent's own log, which holds what its core printed too.
	PathLogs = "/v1/logs"
	// PathUpdate starts the agent's self-update (POST) and reports how the last one went (GET).
	PathUpdate = "/v1/update"
	// PathSidecars sets which helper programs the agent runs beside its core (PUT).
	PathSidecars = "/v1/sidecars"
	// PathDecoy sets the decoy site the agent serves to whoever probes it (PUT).
	PathDecoy = "/v1/decoy"
	// PathDecoySite stores the zip of a site that a decoy of mode upload serves (PUT), named by its SHA-256 in the query.
	PathDecoySite        = "/v1/decoy/site"
	QueryDecoySiteSha256 = "sha256"
	// PathAdGuardLogin sets the account the AdGuard Home of the node's decoy takes (PUT). The agent keeps only a hash of the password.
	PathAdGuardLogin = "/v1/adguard/login"
	// PathTproxy sets the Telegram web proxy inbounds the agent serves beside its core, behind its decoy (PUT).
	PathTproxy = "/v1/tproxy"

	// QueryRestartOnUserRemoval is the PathConfig query flag (a bool) that makes
	// the agent restart the core instead of dropping a removed client's credential.
	QueryRestartOnUserRemoval = "restartOnUserRemoval"

	// QueryUpdateDev is the PathUpdate query flag (a bool) that moves the agent to the rolling dev
	// channel instead of the latest release.
	QueryUpdateDev = "dev"

	// The PathGeo PUT names the file and carries the SHA-256 of its content as query parameters. The GET takes
	// QueryGeoSums, the comma-separated names whose SHA-256 it adds to the listing, at most MaxGeoSums of them.
	QueryGeoName   = "name"
	QueryGeoSha256 = "sha256"
	QueryGeoSums   = "sums"
	MaxGeoSums     = 32

	// The PathLogs query: how many lines, and the least severe level to include.
	QueryLogCount = "count"
	QueryLogLevel = "level"

	// MaxConfigBytes caps a PUT /v1/config body on the agent.
	MaxConfigBytes = 32 << 20
	// MaxGeoBytes caps one geo file, as it is stored.
	MaxGeoBytes = 256 << 20
	// MaxLogLines caps what one PathLogs request returns.
	MaxLogLines = 1000
	// MaxSidecarsBytes caps a PathSidecars body, which is a short list of names.
	MaxSidecarsBytes = 4 << 10
	// MaxDecoyBytes caps a PathDecoy body, which is a handful of short fields.
	MaxDecoyBytes = 16 << 10
	// MaxAdGuardLoginBytes caps a PathAdGuardLogin body: a name of at most 64 characters and a password of at most 128.
	MaxAdGuardLoginBytes = 4 << 10
	// MaxDecoySiteBytes caps the zip of a decoy site, the bound the archive reader puts on one too.
	MaxDecoySiteBytes = 64 << 20
	// MaxTproxyBytes caps a PathTproxy body, which holds a name and a secret for each client.
	MaxTproxyBytes = 4 << 20

	maxGeoNameLen = 100
)

// How a pushed config was applied.
const (
	AppliedNoop    = "noop"
	AppliedHot     = "hot"
	AppliedRestart = "restart"
)

// Same strings the panel reports for its own core.
const (
	XrayStateRunning = "running"
	XrayStateStopped = "stop"
	XrayStateError   = "error"
)

type ConfigResponse struct {
	Revision  string `json:"revision"`
	Applied   string `json:"applied"`
	XrayState string `json:"xrayState"`
}

type Status struct {
	AgentVersion   string  `json:"agentVersion"`
	Hostname       string  `json:"hostname"`
	Guid           string  `json:"guid"`
	ConfigRevision string  `json:"configRevision"`
	XrayVersion    string  `json:"xrayVersion"`
	XrayState      string  `json:"xrayState"`
	XrayError      string  `json:"xrayError"`
	CpuPct         float64 `json:"cpuPct"`
	MemPct         float64 `json:"memPct"`
	UptimeSecs     uint64  `json:"uptimeSecs"`
	NetUp          uint64  `json:"netUp"`
	NetDown        uint64  `json:"netDown"`
	// The figures down to Unavailable are the rest of what the node list shows of a host. A nil one was not
	// measured, and an agent that predates them sends none, so its row keeps a dash for each.
	MemUsedBytes      *uint64   `json:"memUsedBytes,omitempty"`
	MemTotalBytes     *uint64   `json:"memTotalBytes,omitempty"`
	MemAvailableBytes *uint64   `json:"memAvailableBytes,omitempty"`
	PhysicalCores     *int      `json:"physicalCores,omitempty"`
	LogicalCores      *int      `json:"logicalCores,omitempty"`
	TcpCount          *int      `json:"tcpCount,omitempty"`
	UdpCount          *int      `json:"udpCount,omitempty"`
	Loads             []float64 `json:"loads,omitempty"` // the 1, 5 and 15 minute averages
	// Unavailable names the figures above NetDown that the agent could not read, by the keys the panel's own
	// status uses: cpu, mem, uptime, netUp and netDown. An agent that predates it names none.
	Unavailable []string `json:"unavailable,omitempty"`
	// Sidecars is how each helper program the agent was told to run stands; an agent that has
	// none to run, and one that predates them, report an empty list.
	Sidecars []SidecarState `json:"sidecars"`
	// Decoy is how the decoy stands; an agent that predates it reports no state at all.
	Decoy DecoyState `json:"decoy"`
	// Tproxy is how the engine of each Telegram web proxy inbound stands; none for an agent that serves none.
	Tproxy []TproxyEngine `json:"tproxy"`
}

type Counter struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

// Counters are cumulative since XrayStartedAt (unix ms, 0 when the core is down), so a
// changed start time marks a reset. ConfigRevision tells the master whether a push is due.
type Stats struct {
	ConfigRevision string             `json:"configRevision"`
	XrayStartedAt  int64              `json:"xrayStartedAt"`
	Inbounds       map[string]Counter `json:"inbounds"`
	Users          map[string]Counter `json:"users"`
	Online         []string           `json:"online"`
	// SidecarsRevision is SidecarsRevision of the helper programs the agent was told to run, which
	// tells the master whether it must send the list again. It is empty for none, as for an old agent.
	SidecarsRevision string `json:"sidecarsRevision"`
	// DecoyRevision is DecoyRevision of the decoy the agent was told to serve, empty for none and for an old agent.
	DecoyRevision string `json:"decoyRevision"`
	// DecoySites are the SHA-256 digests of the decoy sites the agent holds whole, which tells the master whether to send one.
	DecoySites []string `json:"decoySites"`
	// TproxyRevision is TproxyRevision of the inbounds the agent was told to serve, empty for none and for an old agent.
	TproxyRevision string `json:"tproxyRevision"`
}

// The helper programs an agent runs, each a client on a loopback SOCKS port for an outbound of the
// config to send traffic through: Tor on 19050 and Psiphon on 19060, the ports the panel's own use.
const (
	SidecarTor     = "tor"
	SidecarPsiphon = "psiphon"
)

// KnownSidecars are the helper programs an agent can run, in the order they are listed.
var KnownSidecars = []string{SidecarTor, SidecarPsiphon}

// How a helper program stands on the agent; pending is one that is listed and not looked at yet.
const (
	SidecarPending    = "pending"
	SidecarInstalling = "installing"
	SidecarRunning    = "running"
	SidecarFailed     = "failed"
)

// SidecarsSpec is the body of PathSidecars: the helper programs the agent should run. The list
// replaces the one before it, and an empty one stops them all.
type SidecarsSpec struct {
	Enabled []string `json:"enabled"`
}

// SidecarState is how one helper program stands. Message is the last thing it said or why it
// failed, which for Tor tells how far it got in building a circuit.
type SidecarState struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

// Sidecars is the answer of PathSidecars: the list as the agent keeps it, and how each stands.
type Sidecars struct {
	Revision string         `json:"revision"`
	Enabled  []string       `json:"enabled"`
	States   []SidecarState `json:"states"`
}

// UnknownSidecarError is a helper program that no agent of this version runs.
type UnknownSidecarError struct{ Name string }

func (e *UnknownSidecarError) Error() string { return fmt.Sprintf("unknown helper program %q", e.Name) }

// NormalizeSidecars checks a list of helper programs against KnownSidecars and returns it without
// repeats, in their listed order, the form both ends compare and store; none is nil.
func NormalizeSidecars(names []string) ([]string, error) {
	want := make(map[string]bool, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !slices.Contains(KnownSidecars, name) {
			return nil, &UnknownSidecarError{Name: name}
		}
		want[name] = true
	}
	var out []string
	for _, name := range KnownSidecars {
		if want[name] {
			out = append(out, name)
		}
	}
	return out, nil
}

// SidecarsRevision identifies a normalized list, and is empty for none, which is what an agent
// that has never been given one reports.
func SidecarsRevision(names []string) string {
	if len(names) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(names, ",")))
	return hex.EncodeToString(sum[:])
}

// How a self-update run stands. None is what an agent that never ran one reports.
const (
	UpdateNone    = "none"
	UpdatePending = "pending"
	UpdateSuccess = "success"
	UpdateFailed  = "failed"
)

// UpdateStatus is one self-update run. RunID is a decimal string, so that no JSON reader rounds it.
type UpdateStatus struct {
	RunID      string `json:"runId"`
	State      string `json:"state"`
	ExitCode   int    `json:"exitCode"`
	StartedAt  int64  `json:"startedAt,omitempty"`
	FinishedAt int64  `json:"finishedAt,omitempty"`
}

// Logs is the answer of PathLogs, the newest line first as the panel serves its own log.
type Logs struct {
	Lines []string `json:"lines"`
}

// GeoFile is a geo database in the agent's asset folder. Sha256 is its digest, given only for the names that
// QueryGeoSums asked for; an agent from before it never gives one.
type GeoFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Sha256 string `json:"sha256,omitempty"`
}

type GeoFiles struct {
	Files []GeoFile `json:"files"`
}

var geoNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+\.dat$`)

// ValidGeoName reports whether name can be a geo file in the asset folder: plain characters, no
// path and no dot-dot, ending in .dat, the rule the panel applies to the geo files it updates.
func ValidGeoName(name string) bool {
	return len(name) <= maxGeoNameLen && !strings.Contains(name, "..") && geoNamePattern.MatchString(name)
}

type ErrorBody struct {
	Error string `json:"error"`
}

// RevisionOf identifies a push by the exact bytes sent, so no JSON re-encoding
// on either end can make the master's and the agent's values disagree.
func RevisionOf(config []byte, restartOnUserRemoval bool) string {
	flag := byte(0)
	if restartOnUserRemoval {
		flag = 1
	}
	h := sha256.New()
	h.Write([]byte{flag})
	h.Write(config)
	return hex.EncodeToString(h.Sum(nil))
}
