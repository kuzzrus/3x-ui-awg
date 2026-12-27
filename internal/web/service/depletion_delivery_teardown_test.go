package service

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
)

// AddTraffic leaves a depletion delivery running. It must end before its test's database closes,
// or it opens files in the TempDir being removed, and the next test's delivery is skipped.
func init() { dbtest.BeforeClose(WaitRemoteDepletionDispatch) }

// An unjoined delivery opens SQLite files in the TempDir being removed: "directory not empty".
func TestDepletionDeliveryEndsBeforeItsTestDatabaseCloses(t *testing.T) {
	// Read while the node has not answered yet, so the delivery is certainly still in flight.
	inFlight := make(chan *chan struct{}, 1)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case inFlight <- remoteDepletionDispatch.Load():
		default:
		}
		// The node answers long after the subtest's cleanups would end if nothing waited.
		time.Sleep(500 * time.Millisecond)
		w.Header().Set(wirecodec.CapsHeader, wirecodec.CapDepletionCutoff)
		fmt.Fprint(w, `{"success":true,"obj":[]}`)
	}))
	defer receiver.Close()

	var delivery *chan struct{}
	if !t.Run("returns with its delivery still out", func(t *testing.T) {
		setupConflictDB(t)
		nodeID, _ := setupNodeRuntime(t)
		if err := database.GetDB().Model(&model.Node{}).Where("id = ?", nodeID).
			Updates(map[string]any{
				"scheme": "http", "port": receiver.Listener.Addr().(*net.TCPAddr).Port,
				"allow_private_address": true, "guid": "slow-receiver",
			}).Error; err != nil {
			t.Fatal(err)
		}
		seedDepletedNodeClient(t, nodeID, 46315)
		if _, _, err := (&InboundService{}).AddTraffic(nil, nil); err != nil {
			t.Fatalf("AddTraffic: %v", err)
		}
		select {
		case delivery = <-inFlight:
		case <-time.After(5 * time.Second):
			t.Fatal("the depletion delivery never reached the node")
		}
	}) {
		return
	}
	select {
	case <-*delivery:
	default:
		t.Fatal("the test database closed while its depletion delivery was still running")
	}
}
