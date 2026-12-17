package agentproto

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// bs is a single backslash and lineSeps are U+2028 and U+2029, spelled with \x
// escapes so the source stays readable.
const (
	bs       = "\x5c"
	lineSeps = "\xe2\x80\xa8\xe2\x80\xa9"
)

func TestRevisionOf(t *testing.T) {
	base := RevisionOf([]byte(`{"a":1,"b":[1,2]}`), false)

	tests := []struct {
		name    string
		config  []byte
		restart bool
		same    bool
	}{
		{"same bytes", []byte(`{"a":1,"b":[1,2]}`), false, true},
		{"restart policy is part of the revision", []byte(`{"a":1,"b":[1,2]}`), true, false},
		{"whitespace is part of the bytes", []byte(`{"a": 1,"b":[1,2]}`), false, false},
		{"different content", []byte(`{"a":2,"b":[1,2]}`), false, false},
		{"empty body differs from a config", nil, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RevisionOf(tt.config, tt.restart); (got == base) != tt.same {
				t.Fatalf("revision equal to base = %v, want %v", got == base, tt.same)
			}
		})
	}

	if RevisionOf(nil, false) != RevisionOf([]byte{}, false) {
		t.Fatal("a nil and an empty body must share a revision")
	}
	if RevisionOf([]byte{1}, false) == RevisionOf(nil, true) {
		t.Fatal("a content byte must not be able to stand in for the restart flag")
	}
}

// The agent hashes what it reads off the connection, so the revision has to
// survive a real request for the bytes JSON encoders rewrite (& < > U+2028/9).
func TestRevisionSurvivesTheWire(t *testing.T) {
	tests := []struct {
		name   string
		config string
	}{
		{"indented", "{\n  \"inbounds\": [\n    {\"tag\": \"in-1\"}\n  ]\n}"},
		{"html sensitive bytes", `{"path":"/ws?ed=2048&x=1","host":"<h>","sep":"` + lineSeps + `"}`},
		{"escape sequences", `{"path":"/ws?ed=2048` + bs + `u0026x=1","host":"` + bs + `u003ch` + bs + `u003e","sep":"` + bs + `u2028"}`},
	}
	for _, tt := range tests {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restart=%v", tt.name, restart), func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxConfigBytes))
					if err != nil {
						http.Error(w, err.Error(), http.StatusBadRequest)
						return
					}
					flag, _ := strconv.ParseBool(r.URL.Query().Get(QueryRestartOnUserRemoval))
					_ = json.NewEncoder(w).Encode(ConfigResponse{Revision: RevisionOf(body, flag), Applied: AppliedNoop})
				}))
				defer srv.Close()

				url := srv.URL + PathConfig + "?" + QueryRestartOnUserRemoval + "=" + strconv.FormatBool(restart)
				req, err := http.NewRequest(http.MethodPut, url, strings.NewReader(tt.config))
				if err != nil {
					t.Fatalf("NewRequest: %v", err)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("Do: %v", err)
				}
				defer resp.Body.Close()
				var out ConfigResponse
				if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
					t.Fatalf("Decode: %v", err)
				}
				if want := RevisionOf([]byte(tt.config), restart); out.Revision != want {
					t.Fatalf("agent revision = %q, master revision = %q", out.Revision, want)
				}
			})
		}
	}
}

func TestWireFieldNames(t *testing.T) {
	tests := []struct {
		name string
		v    any
		want string
	}{
		{
			"config response",
			ConfigResponse{Revision: "r", Applied: AppliedHot, XrayState: XrayStateRunning},
			`{"revision":"r","applied":"hot","xrayState":"running"}`,
		},
		{
			"status",
			Status{
				AgentVersion: "v1", Hostname: "h", Guid: "g", ConfigRevision: "r",
				XrayVersion: "26.1.1", XrayState: XrayStateError, XrayError: "e",
				CpuPct: 1.5, MemPct: 2.5, UptimeSecs: 3, NetUp: 4, NetDown: 5,
				Sidecars: []SidecarState{{Name: SidecarTor, State: SidecarRunning, Message: "Bootstrapped 100%"}},
				Decoy:    DecoyState{State: DecoyStateRunning, Cert: DecoyCertObtained, CertNotAfter: 9},
			},
			`{"agentVersion":"v1","hostname":"h","guid":"g","configRevision":"r",` +
				`"xrayVersion":"26.1.1","xrayState":"error","xrayError":"e",` +
				`"cpuPct":1.5,"memPct":2.5,"uptimeSecs":3,"netUp":4,"netDown":5,` +
				`"sidecars":[{"name":"tor","state":"running","message":"Bootstrapped 100%"}],` +
				`"decoy":{"state":"running","cert":"obtained","certNotAfter":9}}`,
		},
		{
			"stats",
			Stats{
				ConfigRevision:   "r",
				XrayStartedAt:    7,
				Inbounds:         map[string]Counter{"in-1": {Up: 1, Down: 2}},
				Users:            map[string]Counter{"a@x": {Up: 3, Down: 4}},
				Online:           []string{"a@x"},
				SidecarsRevision: "s",
				DecoyRevision:    "d",
				DecoySites:       []string{siteDigest},
			},
			`{"configRevision":"r","xrayStartedAt":7,"inbounds":{"in-1":{"up":1,"down":2}},` +
				`"users":{"a@x":{"up":3,"down":4}},"online":["a@x"],"sidecarsRevision":"s","decoyRevision":"d",` +
				`"decoySites":["` + siteDigest + `"]}`,
		},
		{"sidecars spec", SidecarsSpec{Enabled: []string{SidecarTor}}, `{"enabled":["tor"]}`},
		{
			"decoy",
			Decoy{
				Revision: "r",
				Spec:     DecoySpec{Mode: DecoyTemplate, Template: "parked", Domain: "a.example", Cert: DecoyCertAuto, Port: 7443},
				State:    DecoyState{State: DecoyStateFailed, Message: "port in use"},
			},
			`{"revision":"r","spec":{"mode":"template","template":"parked","domain":"a.example","cert":"auto","port":7443},` +
				`"state":{"state":"failed","message":"port in use"}}`,
		},
		{
			"decoy of a site",
			Decoy{Revision: "r", Spec: DecoySpec{Mode: DecoyUpload, Site: siteDigest, Domain: "a.example", Port: 7443}},
			`{"revision":"r","spec":{"mode":"upload","site":"` + siteDigest + `","domain":"a.example","port":7443},` +
				`"state":{"state":""}}`,
		},
		{"decoy site", DecoySite{Sha256: siteDigest, Size: 3}, `{"sha256":"` + siteDigest + `","size":3}`},
		{
			"sidecars",
			Sidecars{Revision: "r", Enabled: []string{SidecarTor}, States: []SidecarState{{Name: SidecarTor, State: SidecarInstalling}}},
			`{"revision":"r","enabled":["tor"],"states":[{"name":"tor","state":"installing"}]}`,
		},
		{"error body", ErrorBody{Error: "bad"}, `{"error":"bad"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.v)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if string(got) != tt.want {
				t.Fatalf("wire form changed:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestValidGeoName(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"geoip.dat", true},
		{"geosite_runet.dat", true},
		{"geoip-IR.v2.dat", true},
		{"", false},
		{".dat", false},
		{"geoip", false},
		{"geoip.DAT", false},
		{"geoip.dat.bak", false},
		{"../geoip.dat", false},
		{"..dat", false},
		{"a..b.dat", false},
		{"dir/geoip.dat", false},
		{"dir" + bs + "geoip.dat", false},
		{"/etc/geoip.dat", false},
		{"geo ip.dat", false},
		{"geoip.dat\n", false},
		{strings.Repeat("a", 97) + ".dat", false},
		{strings.Repeat("a", 96) + ".dat", true},
	}
	for _, tt := range tests {
		if got := ValidGeoName(tt.name); got != tt.ok {
			t.Errorf("ValidGeoName(%q) = %v, want %v", tt.name, got, tt.ok)
		}
	}
}

// A listing carries a digest only for the files that were asked for, and an answer from before the digests, with no
// such key at all, still reads: the master then falls back to the size.
func TestGeoFileCarriesADigestOnlyWhenItHasOne(t *testing.T) {
	without, err := json.Marshal(GeoFile{Name: "geoip.dat", Size: 5})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(without), "sha256") {
		t.Fatalf("a file with no digest is written as %s, want no sha256 key", without)
	}
	with, err := json.Marshal(GeoFile{Name: "geosite_3xui_adguard_x.dat", Size: 7, Sha256: "ab12"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(with), `"sha256":"ab12"`) {
		t.Fatalf("a file with a digest is written as %s, want the sha256 key", with)
	}
	var old GeoFiles
	if err := json.Unmarshal([]byte(`{"files":[{"name":"geoip.dat","size":5}]}`), &old); err != nil || len(old.Files) != 1 || old.Files[0].Sha256 != "" {
		t.Fatalf("an answer from before the digests reads as %+v, %v, want the file with no digest", old, err)
	}
}

func TestNormalizeSidecars(t *testing.T) {
	tests := []struct {
		name    string
		in      []string
		want    []string
		unknown string
	}{
		{"nil", nil, nil, ""},
		{"empty", []string{}, nil, ""},
		{"blank names are dropped", []string{"", "  "}, nil, ""},
		{"one", []string{SidecarTor}, []string{SidecarTor}, ""},
		{"each in the order they are listed", []string{SidecarPsiphon, " tor"}, []string{SidecarTor, SidecarPsiphon}, ""},
		{"repeats and spaces", []string{" tor", "tor ", SidecarTor}, []string{SidecarTor}, ""},
		{"unknown", []string{SidecarTor, "no-such-program"}, nil, "no-such-program"},
		{"case matters", []string{"Tor"}, nil, "Tor"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeSidecars(tt.in)
			if tt.unknown != "" {
				var unknown *UnknownSidecarError
				if !errors.As(err, &unknown) || unknown.Name != tt.unknown {
					t.Fatalf("NormalizeSidecars(%q) error = %v, want the unknown helper program %q", tt.in, err, tt.unknown)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeSidecars(%q): %v", tt.in, err)
			}
			if !slices.Equal(got, tt.want) || (got == nil) != (tt.want == nil) {
				t.Fatalf("NormalizeSidecars(%q) = %#v, want %#v", tt.in, got, tt.want)
			}
		})
	}
}

func TestSidecarsRevision(t *testing.T) {
	if got := SidecarsRevision(nil); got != "" {
		t.Fatalf("no helper programs have revision %q, want none, which is what an agent that predates them reports", got)
	}
	if got := SidecarsRevision([]string{}); got != "" {
		t.Fatalf("an empty list has revision %q, want none", got)
	}
	one := SidecarsRevision([]string{SidecarTor})
	if one == "" || one != SidecarsRevision([]string{SidecarTor}) {
		t.Fatalf("the revision of a list is %q, want a value that is the same each time", one)
	}
	if one == SidecarsRevision([]string{SidecarTor, SidecarPsiphon}) || one == SidecarsRevision([]string{SidecarPsiphon}) {
		t.Fatal("two different lists have the same revision")
	}
}
