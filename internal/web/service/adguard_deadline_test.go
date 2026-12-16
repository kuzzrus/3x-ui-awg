package service

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Several new lists in one save get a deadline each: together they may take longer than one.
func TestAdGuardSaveGivesEveryNewListItsOwnDeadline(t *testing.T) {
	setupSettingTestDB(t)
	source := adGuardServer(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(250 * time.Millisecond)
		fmt.Fprintln(w, "||ads.example^")
	})
	oldTimeout, oldClient := adGuardTimeout, adGuardClient.Timeout
	adGuardTimeout, adGuardClient.Timeout = 400*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { adGuardTimeout, adGuardClient.Timeout = oldTimeout, oldClient })

	lists := make([]string, 0, 3)
	for _, name := range []string{"a", "b", "c"} {
		lists = append(lists, fmt.Sprintf("%q", source+"/"+name))
	}
	raw := `{"adGuardLists":[` + strings.Join(lists, ",") + `],` +
		`"outbounds":[{"tag":"direct","protocol":"freedom"},{"tag":"blocked","protocol":"blackhole"}],` +
		`"routing":{"domainStrategy":"AsIs","rules":[{"outboundTag":"direct","network":"tcp"}]}}`
	started := time.Now()
	if err := (&XraySettingService{}).SaveXraySetting(raw); err != nil {
		t.Fatalf("three lists of 250 ms each fit a deadline of 400 ms apiece, not all together: %v", err)
	}
	if took := time.Since(started); took < 700*time.Millisecond {
		t.Fatalf("the lists were not fetched one after another, the test proves nothing: %v", took)
	}
}
