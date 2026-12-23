package main

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// GitHub may answer on one line, where a greedy match picks the last string of the body instead of the tag.
func TestInstallAgentResolvesTheTagFromACompactAPIResponse(t *testing.T) {
	bash := requireBash(t)
	driver := `REPO=owner/repo
curl() {
    case "$*" in
        *api.github.com*) printf '%s' "$TEST_API_BODY" ;;
        *) printf 'https://github.com/owner/repo/releases/latest' ;;
    esac
}
` + scriptFunction(t, "install-agent.sh", "resolve_latest_tag") + `printf '%s' "$(resolve_latest_tag)"` + "\n"
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "-c", driver)
	cmd.Env = append(filterEnv(os.Environ(), "XUI_", "TEST_"), `TEST_API_BODY={"url":"x","tag_name":"v3.13.0-awg.1","body":"y","mentions_count":3}`)
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != "v3.13.0-awg.1" {
		t.Fatalf("resolve_latest_tag = %q (err=%v), want v3.13.0-awg.1", out, err)
	}
}
