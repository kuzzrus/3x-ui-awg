package controller

import (
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// Tests here call AddTraffic, which leaves a depletion delivery running: it must end before
// its test's database closes. internal/web/service registers the same wait, with the reason.
func init() { dbtest.BeforeClose(service.WaitRemoteDepletionDispatch) }
