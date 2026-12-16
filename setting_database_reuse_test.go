//go:build !windows

package main

// The setting command opens the database once, under the maintenance lease (withCLIWorkingDatabase),
// and every flag works on that connection. A helper that initializes the database again closes the pool
// the wrapper published and runs the schema work and the data migrations outside the lease, beside a
// live panel or a pending restore.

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
