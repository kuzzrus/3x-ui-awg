package wireproxy

import (
	"context"
	"fmt"
	"os"
	"regexp"

	"github.com/mhsanaei/3x-ui/v3/internal/hostaction"
	"github.com/mhsanaei/3x-ui/v3/internal/util/version"
)

// versionLine is the release a script says it is.
var versionLine = regexp.MustCompile(`(?m)^VERSION="([^"\n]+)"`)

// Refresh replaces each installed script that is older than the one this build carries, which is how the fixes of a
// release reach a server that already has them. A newer, missing or unreadable script is left alone.
func Refresh(ctx context.Context) (bool, error) {
	updated := false
	for _, script := range []struct {
		path    string
		content []byte
	}{{nativeBinPath, nativeScript}, {managerBinPath, managerScript}} {
		if !olderThan(script.path, script.content) {
			continue
		}
		if err := hostaction.WriteFile(ctx, script.path, script.content, 0o755); err != nil {
			return updated, fmt.Errorf("replacing %s: %w", script.path, err)
		}
		updated = true
	}
	return updated, nil
}

// olderThan is whether the script at path states a version below the one content states.
func olderThan(path string, content []byte) bool {
	installed, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	order, ok := version.Compare(scriptVersion(installed), scriptVersion(content))
	return ok && order < 0
}

func scriptVersion(script []byte) string {
	if match := versionLine.FindSubmatch(script); match != nil {
		return string(match[1])
	}
	return ""
}
