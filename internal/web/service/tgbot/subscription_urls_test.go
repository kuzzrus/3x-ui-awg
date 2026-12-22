package tgbot

import (
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// The bot hands out the same JSON address as the panel: behind the raw subscription's reverse
// proxy when only that one has a URI, and the JSON URI itself once it is set.
func TestSubscriptionURLsFollowTheSubscriptionProxy(t *testing.T) {
	tg, _ := newLinksCallbackTgbot(t, ownerMail)

	set := func(key, value string) {
		t.Helper()
		db := database.GetDB()
		if err := db.Where("key = ?", key).Delete(&model.Setting{}).Error; err != nil {
			t.Fatalf("clear %s: %v", key, err)
		}
		if err := db.Create(&model.Setting{Key: key, Value: value}).Error; err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}
	set("subURI", "https://proxy.example.com/s/")
	set("subJsonEnable", "true")
	set("subJsonPath", "/j/")

	check := func(wantJSON string) {
		t.Helper()
		subURL, jsonURL, err := tg.buildSubscriptionURLs(ownerMail)
		if err != nil {
			t.Fatalf("buildSubscriptionURLs: %v", err)
		}
		if subURL != "https://proxy.example.com/s/sub-owned" || jsonURL != wantJSON {
			t.Fatalf("got %q and %q, want the subscription on the proxy and JSON %q", subURL, jsonURL, wantJSON)
		}
	}
	check("https://proxy.example.com/j/sub-owned")

	set("subJsonURI", "https://json.example.com/own/")
	check("https://json.example.com/own/sub-owned")
}
