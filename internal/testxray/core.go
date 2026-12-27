// Package testxray supplies a stand-in core for lifecycle tests that binds configured
// listeners and serves the read-only Xray StatsService API.
package testxray

import (
	"fmt"
	"os"
)

// A test binary that imports this package runs as the stand-in core when this is set, so
// no second binary is built and left behind: go test removes its own binaries.
const asCoreEnv = "TESTXRAY_ACT_AS_CORE"

func init() {
	if os.Getenv(asCoreEnv) == "1" {
		runCore(os.Args[1:])
	}
}

// CoreScript handles only the command lines the panel uses to run a core. It exits 99
// on any other, so a changed invocation fails the test.
func CoreScript(version string, acceptsConfig bool) string {
	return CoreScriptWithPreStart(version, acceptsConfig, "")
}

// CoreScriptWithPreStart injects shell commands right before launching the stand-in core.
func CoreScriptWithPreStart(version string, acceptsConfig bool, preStart string) string {
	self, err := os.Executable()
	if err != nil {
		panic(fmt.Sprintf("testxray: locate the test binary: %v", err))
	}
	check := "exit 0"
	if !acceptsConfig {
		check = "echo 'Failed to start: fake core refuses this config'; exit 23"
	}
	runCmd := fmt.Sprintf("export %s=1; exec %q -c \"$2\"", asCoreEnv, self)
	if preStart != "" {
		runCmd = preStart + "; " + runCmd
	}
	return "#!/bin/sh\n" +
		"case \"$*\" in\n" +
		"-version) echo 'Xray " + version + " (fake)' ;;\n" +
		"'run -test -c '*) [ \"$4\" = \"stdin:\" ] || [ -s \"$4\" ] || exit 98; " + check + " ;;\n" +
		"'-c '*) " + runCmd + " ;;\n" +
		"*) exit 99 ;;\n" +
		"esac\n"
}
