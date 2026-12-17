//go:build !windows

package main

// The setting command opens the database once, under the maintenance lease, and every flag works on that
// connection; a helper that initializes it again runs schema work and migrations outside the lease.

import (
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
)

func TestFrontProxyAndClosedPortsFlagsWorkOnTheDatabaseTheWrapperOpened(t *testing.T) {
	newTokenCLIEnv(t)
	fakeNftForCLI(t, "")
	opened := database.GetDB()

	if err := disableFrontProxySetting(); err != nil {
		t.Fatalf("disableFrontProxySetting: %v", err)
	}
	if database.GetDB() != opened {
		t.Error("disableFrontProxySetting initialized the database again instead of using the connection the wrapper opened under the lease")
	}

	if err := openClosedPortsSetting(); err != nil {
		t.Fatalf("openClosedPortsSetting: %v", err)
	}
	if database.GetDB() != opened {
		t.Error("openClosedPortsSetting initialized the database again instead of using the connection the wrapper opened under the lease")
	}
}
