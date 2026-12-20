package adguard

import (
	"errors"
	"testing"
	"time"
)

// An edit that read the file before another one wrote it would put the old content back over the other's change.
func TestEditsOfTheConfigDoNotLoseEachOther(t *testing.T) {
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	if _, err := Seed(SeedOptions{WebPort: 3000, DNSPort: 5335}); err != nil {
		t.Fatal(err)
	}
	reading, release := make(chan struct{}), make(chan struct{})
	portsDone, loginDone := make(chan error, 1), make(chan error, 1)
	go func() {
		portsDone <- editConfig(func(raw []byte) ([]byte, error) {
			close(reading)
			<-release
			return replacePorts(raw, 41000, 41001)
		})
	}()
	<-reading

	go func() { loginDone <- writeCredentials("operator", "a-much-better-password") }()
	select {
	case err := <-loginDone:
		close(release)
		t.Fatalf("the account was written while the ports were being edited: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-portsDone; err != nil {
		t.Fatalf("moving the ports: %v", err)
	}
	if err := <-loginDone; err != nil {
		t.Fatalf("setting the account: %v", err)
	}

	if user, err := CurrentUser(); err != nil || user != "operator" {
		t.Errorf("the account is %q, %v, want operator", user, err)
	}
	if web, err := WebPort(); err != nil || web != 41000 {
		t.Errorf("web port %d, %v, want 41000", web, err)
	}
	if dns, err := DNSPort(); err != nil || dns != 41001 {
		t.Errorf("DNS port %d, %v, want 41001", dns, err)
	}
}

func TestEditConfigLeavesTheFileAloneWhenTheEditFails(t *testing.T) {
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	if _, err := Seed(SeedOptions{WebPort: 3000, DNSPort: 5335}); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("the edit failed")
	if err := editConfig(func([]byte) ([]byte, error) { return nil, failed }); !errors.Is(err, failed) {
		t.Fatalf("editConfig returned %v, want the error of the edit", err)
	}
	if web, err := WebPort(); err != nil || web != 3000 {
		t.Errorf("web port %d, %v, want 3000", web, err)
	}
}
