// Package amneziawg holds AmneziaWG's DB-backed shapes and derives an Instance from an inbound row, with no OS
// dependency; internal/amneziawgnet (embedded, default) and internal/amneziawgkern (opt-in kernel module) run it.
package amneziawg

import "github.com/mhsanaei/3x-ui/v3/internal/database/model"

// Obfuscation20 is an AmneziaWG 2.0 obfuscation parameter set (junk packets,
// padding, magic headers, the I1 signature packet). The same values must be
// applied on both ends of a tunnel, so the server stores them and every
// client config inherits them verbatim.
type Obfuscation20 struct {
	Jc   int    `json:"jc"`
	Jmin int    `json:"jmin"`
	Jmax int    `json:"jmax"`
	S1   int    `json:"s1"`
	S2   int    `json:"s2"`
	S3   int    `json:"s3"`
	S4   int    `json:"s4"`
	H1   string `json:"h1"`
	H2   string `json:"h2"`
	H3   string `json:"h3"`
	H4   string `json:"h4"`
	// I1-I5 are the real protocol's five CPS signature-packet slots
	// (confirmed against amneziawg-go v3.0.3's device/uapi.go: "i1"
	// through "i5" are five independent UAPI setters, device.ipackets[0..4],
	// all parsed via the identical newObfChain grammar) -- I1 shipped
	// first (Phase 3.8); I2-I5 are the same grammar, just the remaining
	// four slots.
	I1 string `json:"i1,omitempty"`
	I2 string `json:"i2,omitempty"`
	I3 string `json:"i3,omitempty"`
	I4 string `json:"i4,omitempty"`
	I5 string `json:"i5,omitempty"`

	// HeaderProtectionKey is a base64 32-byte key shared by both ends; the
	// ranges/booleans below are 3.x-only and optional.
	HeaderProtectionKey    string `json:"headerProtectionKey,omitempty"`
	ContentPaddingAddition string `json:"contentPaddingAddition,omitempty"`
	RekeyAfterTime         string `json:"rekeyAfterTime,omitempty"`
	RekeyTimeout           string `json:"rekeyTimeout,omitempty"`
	RejectAfterTime        string `json:"rejectAfterTime,omitempty"`
	KeepaliveTimeout       string `json:"keepaliveTimeout,omitempty"`
	MaxHandshakeAttempts   string `json:"maxHandshakeAttempts,omitempty"`
	RandomTrailers         bool   `json:"randomTrailers,omitempty"`
	DisableCookies         bool   `json:"disableCookies,omitempty"`
}

// Peer is one desired AmneziaWG peer: a client device the interface accepts.
// Email attributes traffic and online status back to the owning client, the
// same role SecretEntry.Name plays for mtproto.
type Peer struct {
	Email        string
	PublicKey    string
	PresharedKey string
	AllowedIPs   []string

	// ForwardedPorts is a raw, user-supplied port list ("80, 443, 8000-8100")
	// forwarded to this peer's tunnel address by internal/amneziawgnet's
	// PortForwardSet listener supervisor. Empty means no port-forwarding.
	ForwardedPorts string
}

// Instance is the desired runtime configuration of one AmneziaWG inbound: a
// single interface (e.g. awg1) with a set of peers, mirroring how one mtproto
// inbound maps to one mtg process (internal/mtproto.Instance).
type Instance struct {
	Id            int
	Tag           string
	InterfaceName string
	ListenPort    int
	// Listen is an optional host bind address (e.g. "203.0.113.10").
	// Empty/wildcard keeps dual-stack StdNetBind; a real IP pins the UDP socket.
	Listen     string
	PrivateKey string
	PublicKey  string
	// Address holds the interface's own tunnel address(es), e.g. "10.8.1.1/24".
	// Carries both the IPv4 and (when enabled) IPv6 server address.
	Address []string
	MTU     int

	// Obfuscation is the whole parameter set, the 3.x device-wide fields
	// included (internal/amneziawgkern renders it as one block). The flat
	// copies below are what internal/amneziawgnet's DeviceOptions are built
	// from; InstanceFromInbound fills both from the same ServerSettings.
	Obfuscation Obfuscation20

	// HeaderProtectionKey and ContentPaddingAddition are AmneziaWG 3.0's
	// device-wide obfuscation fields. Deliberately not part of
	// Obfuscation20 (2.0-only, see its own doc comment) --
	// InstanceFromInbound copies them from ServerSettings' identically
	// named flat fields below, and amneziawgnet.DeviceOptions is what
	// actually consumes them (see that type's own doc comment for why
	// they live outside this shared schema). HeaderProtectionKey empty
	// (the default) disables AWG 3.0 header protection entirely; unlike
	// every other obfuscation field here, it is never auto-generated --
	// turning it on is a compatibility-breaking, opt-in decision an admin
	// must make explicitly (see GenerateObfuscation20's own doc comment).
	HeaderProtectionKey    string
	ContentPaddingAddition string

	// RekeyAfterTime, RekeyTimeout, RejectAfterTime, KeepaliveTimeout, and
	// MaxHandshakeAttempts are AmneziaWG 3.0's five device-wide session-
	// timing fields -- each a "low-high" range or bare integer (identical
	// grammar/width to H1-H4 and ContentPaddingAddition above; confirmed
	// against amneziawg-go v3.0.3's device/uapi.go, which parses all of
	// these through the same UintRange.FromString), left empty (the
	// default) to keep amneziawg-go's own real-protocol defaults: 120s,
	// 5s, 180s, 10s, and 18 attempts respectively (device/constants.go).
	// Like HeaderProtectionKey, these are opt-in tuning knobs, never
	// auto-generated as part of the classic obfuscation set.
	RekeyAfterTime       string
	RekeyTimeout         string
	RejectAfterTime      string
	KeepaliveTimeout     string
	MaxHandshakeAttempts string

	// RandomTrailers and DisableCookies are AmneziaWG 3.1's two new
	// device-wide boolean toggles (confirmed against amneziawg-go
	// v3.1.20260814's device/uapi.go: "random_trailers"/"disable_cookies",
	// both strconv.ParseBool). Both default to false (amneziawg-go's own
	// zero value) and are never auto-generated, same "opt-in, explicit"
	// posture as HeaderProtectionKey above.
	//
	// RandomTrailers appends a random amount of padding after each real
	// packet, up to the peer's UDP window. Confirmed via amneziawg-go's
	// receive.go: a receiver only accepts an oversized packet when ITS OWN
	// RandomTrailers is also true (size == expectedSize, or
	// randomTrailers && size > expectedSize) -- so this is not purely
	// local/cosmetic, both ends need it enabled together or the side
	// without it starts silently dropping the other's packets.
	//
	// DisableCookies stops this device from ever sending WireGuard's
	// handshake-flood DoS-protection cookie replies. Purely local --
	// no peer-side coordination needed -- but a real security trade-off,
	// not a free obfuscation win: it removes a real DoS mitigation in
	// exchange for one less distinctive packet shape during a flood.
	RandomTrailers bool
	DisableCookies bool

	Peers []Peer

	// ExternalInterface named the host NIC PostUp/PostDown NAT rules
	// attached to under the retired kernel-module architecture. Also the
	// fallback host NIC internal/amneziawgnet's IPv6-address-alias
	// mechanism (desiredV6Aliases) uses when IPv6ExternalInterface is left
	// blank.
	ExternalInterface string

	// IPv6Enabled/IPv6ExternalInterface gate internal/amneziawgnet's
	// IPv6-address-alias mechanism (desiredV6Aliases,
	// internal/web/service/xray.go's injectAmneziawgV6Egress): each peer
	// with an IPv6 AllowedIPs entry gets that address aliased onto this
	// host NIC (ip -6 addr add) and a dedicated Xray freedom outbound bound
	// to it, giving that peer's own outbound connections a distinct public
	// source identity. Narrower in scope than these identically-named
	// fields' role under the retired kernel-module architecture, which used
	// per-peer NDP-proxy entries (ip -6 neigh add proxy) to also support
	// unsolicited inbound connections toward the peer -- that capability is
	// the separate, not-yet-built Phase 3.6 (port-forwarding).
	IPv6Enabled           bool
	IPv6ExternalInterface string

	// RouteThroughXray gated the kernel-module architecture's opt-in
	// TPROXY-into-Xray bridge. The embedded path (internal/amneziawgnet)
	// has no equivalent opt-in at all -- every peer's traffic already goes
	// through Xray's own SOCKS5 inbound unconditionally, since there's no
	// other way for decapsulated gVisor traffic to reach the real internet
	// -- so it ignores this field. The kernel datapath
	// (internal/amneziawgkern) cannot route into Xray at all: its preflight
	// refuses a kernel-mode inbound while this is set, and a value that was
	// persisted anyway leaves its NAT and FORWARD rules out.
	RouteThroughXray bool

	// KernelMode selects internal/amneziawgkern over internal/amneziawgnet as
	// this inbound's datapath. See ServerSettings.KernelMode.
	KernelMode bool

	// RouteBetweenClients lets the embedded datapath send a packet from one peer to another when its destination lies in
	// that peer's AllowedIPs; the kernel datapath always does. See ServerSettings.RouteBetweenClients.
	RouteBetweenClients bool
}

// ServerSettings is the "server" block of an AmneziaWG inbound's Settings
// JSON: the interface-level configuration shared by every client/peer. The
// listen port is deliberately not duplicated here — it lives on the inbound
// row itself (Inbound.Port), like every other protocol.
type ServerSettings struct {
	PrivateKey string `json:"privateKey"`
	PublicKey  string `json:"publicKey"`

	SubnetIP   string `json:"subnetIp"`
	SubnetCIDR int    `json:"subnetCidr"`
	MTU        int    `json:"mtu,omitempty"`

	// PrimaryDNS/SecondaryDNS seed the DNS line of downloadable client
	// configs; the server's own interface never sets one (see BuildClientConfig).
	// Blank is meaningful, so no omitempty: a dropped key resurrects frontend defaults.
	PrimaryDNS   string `json:"primaryDns"`
	SecondaryDNS string `json:"secondaryDns"`
	// ClientAllowedIPs is the export-only [Peer] AllowedIPs of client configs
	// (#7072); blank keeps the full tunnel. Never touches server-side peers.
	ClientAllowedIPs string `json:"clientAllowedIPs,omitempty"`

	// ExternalInterface, IPv6Enabled, and IPv6ExternalInterface are live
	// again as of Phase 3.5 -- see the matching fields on Instance for what
	// they gate (internal/amneziawgnet's IPv6-address-alias mechanism).
	// IPv6Subnet was never actually vestigial either: InstanceFromInbound
	// already consumes it (via serverAddressV6) to build the server's own
	// tunnel address, same as always. RouteThroughXray, below, is acted on
	// only by the kernel datapath, as a refusal (see Instance.RouteThroughXray);
	// the embedded path (internal/amneziawgnet) ignores it.
	ExternalInterface string `json:"externalInterface,omitempty"`

	IPv6Enabled           bool   `json:"ipv6Enabled,omitempty"`
	IPv6Subnet            string `json:"ipv6Subnet,omitempty"`
	IPv6ExternalInterface string `json:"ipv6ExternalInterface,omitempty"`

	RouteThroughXray bool `json:"routeThroughXray,omitempty"`

	// KernelMode runs this inbound on the AmneziaWG kernel module (internal/amneziawgkern)
	// instead of the embedded amneziawg-go + gVisor stack.
	KernelMode bool `json:"kernelMode,omitempty"`

	// RouteBetweenClients lets the clients of the embedded datapath reach each other, and a network behind one (an AllowedIPs
	// entry besides its tunnel address); off, they stay apart. The kernel datapath routes between its peers anyway.
	RouteBetweenClients bool `json:"routeBetweenClients,omitempty"`

	// Obfuscation20's fields, repeated flat (not embedded) rather than
	// nested under their own key: encoding/json would happily inline an
	// embedded Obfuscation20 the same way, but the frontend's Go->Zod/TS
	// generator (tools/openapigen) does not — it emits a genuinely nested
	// `obfuscation20` object, which would silently diverge from the real
	// wire JSON. See Obfuscation() below for the manager-facing conversion.
	Jc   int    `json:"jc"`
	Jmin int    `json:"jmin"`
	Jmax int    `json:"jmax"`
	S1   int    `json:"s1"`
	S2   int    `json:"s2"`
	S3   int    `json:"s3"`
	S4   int    `json:"s4"`
	H1   string `json:"h1"`
	H2   string `json:"h2"`
	H3   string `json:"h3"`
	H4   string `json:"h4"`
	I1   string `json:"i1,omitempty"`
	I2   string `json:"i2,omitempty"`
	I3   string `json:"i3,omitempty"`
	I4   string `json:"i4,omitempty"`
	I5   string `json:"i5,omitempty"`

	// HeaderProtectionKey and ContentPaddingAddition are AmneziaWG 3.0
	// fields, flat and top-level for the same tools/openapigen reason as
	// the block above -- deliberately NOT part of Obfuscation20/
	// Obfuscation() below, matching Instance's own separation.
	// HeaderProtectionKey is a base64 32-byte key; empty (the default)
	// disables AWG 3.0 header protection. A non-empty value requires
	// every one of S1-S4 above to be >= 12 -- ValidateHeaderProtection
	// enforces this at save time, not just at IpcSet time.
	// ContentPaddingAddition is a "low-high" range or bare integer, the
	// same grammar as H1-H4 but capped at uint16 max.
	HeaderProtectionKey    string `json:"headerProtectionKey,omitempty"`
	ContentPaddingAddition string `json:"contentPaddingAddition,omitempty"`

	// RekeyAfterTime/RekeyTimeout/RejectAfterTime/KeepaliveTimeout/
	// MaxHandshakeAttempts mirror Instance's identically named fields --
	// see that type's own doc comment for the grammar/width/real-default
	// details. Flat and top-level for the same tools/openapigen reason as
	// the rest of this struct.
	RekeyAfterTime       string `json:"rekeyAfterTime,omitempty"`
	RekeyTimeout         string `json:"rekeyTimeout,omitempty"`
	RejectAfterTime      string `json:"rejectAfterTime,omitempty"`
	KeepaliveTimeout     string `json:"keepaliveTimeout,omitempty"`
	MaxHandshakeAttempts string `json:"maxHandshakeAttempts,omitempty"`

	// RandomTrailers/DisableCookies mirror Instance's identically named
	// AmneziaWG 3.1 fields -- see that type's own doc comment for the real
	// protocol/interop details. Both real bool fields (not omitempty):
	// buildUAPIConfig always emits both lines explicitly so the
	// reconfigure-in-place diff correctly notices a true->false edit, not
	// just false->true.
	RandomTrailers bool `json:"randomTrailers"`
	DisableCookies bool `json:"disableCookies"`

	// AwgVersion is the admin-declared AmneziaWG protocol-version ceiling
	// for this inbound: AwgVersion2 (default) or AwgVersion3. Purely a
	// save-time/UI gate -- amneziawgnet's actual UAPI config never reads
	// it, only HeaderProtectionKey/ContentPaddingAddition directly -- it
	// exists so enabling either of those two fields is a deliberate,
	// visible choice instead of something that silently starts working
	// (or silently keeps working after being turned back off) with no
	// admin-facing signal at all. See EffectiveAwgVersion/ValidateAwgVersion
	// in params.go for the back-compat and consistency rules this field
	// follows.
	AwgVersion string `json:"awgVersion,omitempty"`
}

// Obfuscation extracts the Obfuscation20 parameter set from a ServerSettings
// block, for callers (the Manager, ValidateObfuscation) that want the
// grouped type rather than the flat wire fields.
func (s ServerSettings) Obfuscation() Obfuscation20 {
	return Obfuscation20{
		Jc: s.Jc, Jmin: s.Jmin, Jmax: s.Jmax,
		S1: s.S1, S2: s.S2, S3: s.S3, S4: s.S4,
		H1: s.H1, H2: s.H2, H3: s.H3, H4: s.H4,
		I1: s.I1, I2: s.I2, I3: s.I3, I4: s.I4, I5: s.I5,
	}
}

// fullObfuscation is Obfuscation() plus the 3.x device-wide fields, which the
// wire format keeps flat beside it. It is the shape upstream's
// internal/amneziawgkern renders as one block, and what Instance.Obfuscation
// holds; the validators keep taking the 2.0-only Obfuscation().
func (s ServerSettings) fullObfuscation() Obfuscation20 {
	o := s.Obfuscation()
	o.HeaderProtectionKey = s.HeaderProtectionKey
	o.ContentPaddingAddition = s.ContentPaddingAddition
	o.RekeyAfterTime = s.RekeyAfterTime
	o.RekeyTimeout = s.RekeyTimeout
	o.RejectAfterTime = s.RejectAfterTime
	o.KeepaliveTimeout = s.KeepaliveTimeout
	o.MaxHandshakeAttempts = s.MaxHandshakeAttempts
	o.RandomTrailers = s.RandomTrailers
	o.DisableCookies = s.DisableCookies
	return o
}

// InboundSettings is the full Settings JSON shape stored on an AmneziaWG
// inbound row: one server block plus the usual generic client list, so bulk
// operations, the QR modal and subscriptions all come from the same shared
// infrastructure every other protocol uses.
type InboundSettings struct {
	Server  *ServerSettings `json:"server"`
	Clients []model.Client  `json:"clients"`
}
