package runtime

import (
	"context"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// Xray's API has no handler for the tag of a sidecar inbound, so a user add or removal must never reach it
// in any form of the call: the callers read its error as a stale core and restart it.
func TestUserOperationsOfSidecarProtocolsNeverReachTheXrayAPI(t *testing.T) {
	for _, protocol := range []model.Protocol{model.MTProto, model.AmneziaWG, model.NaiveProxy, model.Tproxy} {
		t.Run(string(protocol), func(t *testing.T) {
			l := NewLocal(LocalDeps{
				APIPort: func() int {
					t.Fatalf("%s: a user operation reached the Xray API", protocol)
					return 0
				},
			})
			ib := &model.Inbound{Id: 7, Protocol: protocol, Tag: "inbound-46207"}
			ctx := context.Background()
			ops := []UserAddOp{{User: map[string]any{"email": "a"}}, {User: map[string]any{"email": "b"}}}

			if err := l.AddUser(ctx, ib, ops[0].User); err != nil {
				t.Errorf("AddUser: %v", err)
			}
			if err := l.RemoveUser(ctx, ib, "a"); err != nil {
				t.Errorf("RemoveUser: %v", err)
			}
			for i, err := range l.AddUsers(ctx, ib, ops) {
				if err != nil {
					t.Errorf("AddUsers[%d]: %v", i, err)
				}
			}
			for i, err := range l.RemoveUsers(ctx, ib, []string{"a", "b"}) {
				if err != nil {
					t.Errorf("RemoveUsers[%d]: %v", i, err)
				}
			}
		})
	}
}
