package wireproxy

import (
	"context"
	"os"
	"runtime"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/util/version"
)

func versioned(release string) []byte {
	return []byte("#!/usr/bin/env bash\nVERSION=\"" + release + "\"\n")
}

// Refresh compares these: a script whose version cannot be read would never be updated.
func TestEmbeddedScriptsStateAVersion(t *testing.T) {
	for name, script := range map[string][]byte{"warpwp.sh": managerScript, "warp-wireproxy-native.sh": nativeScript} {
		if _, ok := version.Compare(scriptVersion(script), "0.0.0"); !ok {
			t.Errorf("%s states no version that can be compared (%q)", name, scriptVersion(script))
		}
	}
}

func TestRefreshReplacesOnlyOlderScripts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the files are placed by a shell script")
	}
	const absent = ""
	for _, tc := range []struct {
		name                          string
		manager, native               string
		replaceManager, replaceNative bool
	}{
		{"both older, compared as numbers", "1.3.9", "1.2.6", true, true},
		{"the same release", "1.3.10", "1.2.7", false, false},
		{"updated by hand", "1.4.0", "1.3.0", false, false},
		{"only the native script is older", "1.3.10", "1.2.6", false, true},
		{"removed, the manager left behind", "1.3.9", absent, true, false},
		{"not installed", absent, absent, false, false},
		{"a script of somebody else", "dev", "dev", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withEmbeddedStandIns(t)
			managerScript, nativeScript = versioned("1.3.10"), versioned("1.2.7")
			for path, release := range map[string]string{managerBinPath: tc.manager, nativeBinPath: tc.native} {
				if release == absent {
					continue
				}
				if err := os.WriteFile(path, versioned(release), 0o755); err != nil {
					t.Fatalf("seeding %s: %v", path, err)
				}
			}

			updated, err := Refresh(context.Background())
			if err != nil {
				t.Fatalf("Refresh: %v", err)
			}

			if want := tc.replaceManager || tc.replaceNative; updated != want {
				t.Errorf("Refresh reported %v, want %v", updated, want)
			}
			for _, script := range []struct {
				path, had, carried string
				replaced           bool
			}{
				{managerBinPath, tc.manager, "1.3.10", tc.replaceManager},
				{nativeBinPath, tc.native, "1.2.7", tc.replaceNative},
			} {
				want := script.had
				if script.replaced {
					want = script.carried
				}
				got, err := os.ReadFile(script.path)
				switch {
				case want == absent:
					if err == nil {
						t.Errorf("%s was created", script.path)
					}
				case err != nil || scriptVersion(got) != want:
					t.Errorf("%s is release %q, want %q (%v)", script.path, scriptVersion(got), want, err)
				}
			}
		})
	}
}
