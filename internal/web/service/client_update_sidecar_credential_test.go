package service

import (
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// A sidecar learns a client's credential only from the inbound it is reconciled with. The
// comparison that lets an unchanged client skip the push reads the fields of an Xray user, so an
// edit that changes nothing but a sidecar credential must still push the inbound; otherwise the
// old credential keeps working on the device and the new one is refused.
func TestEditingOnlyTheCredentialOfASidecarClientReachesTheDevice(t *testing.T) {
	cases := []struct {
		proto  model.Protocol
		port   int
		client model.Client
		edit   func(*model.Client)
		want   string
	}{
		{
			model.MTProto, 51871,
			model.Client{Secret: "ee1234567890abcdef1234567890abcd7777772e636c6f7564666c6172652e636f6d"},
			func(c *model.Client) {
				c.Secret = "ee00112233445566778899aabbccddeeff7777772e636c6f7564666c6172652e636f6d"
			},
			"ee00112233445566778899aabbccddeeff",
		},
		{
			model.Tproxy, 51872,
			model.Client{TproxySecret: "00112233445566778899aabbccddeeff"},
			func(c *model.Client) { c.TproxySecret = "ffeeddccbbaa99887766554433221100" },
			"ffeeddccbbaa99887766554433221100",
		},
		{
			model.NaiveProxy, 51873,
			model.Client{NaiveProxyPassword: "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4"},
			func(c *model.Client) { c.NaiveProxyPassword = "0f0e0d0c0b0a09080706050403020100" },
			"0f0e0d0c0b0a09080706050403020100",
		},
	}
	for _, tc := range cases {
		t.Run(string(tc.proto), func(t *testing.T) {
			email := string(tc.proto) + "-credential@x"
			c := tc.client
			c.Email, c.SubID, c.Enable, c.TotalGB = email, "sub-"+email, true, 1000
			setupBulkDB(t)
			startSerializedWriter(t)
			probe := &coreReAddProbe{}
			useTestRuntimeManager(t).SetLocalRuntimeOverride(probe)
			svc := &ClientService{}
			ib := mkInbound(t, tc.port, tc.proto, clientsSettings(t, []model.Client{c}))
			if err := svc.SyncInbound(nil, ib.Id, []model.Client{c}); err != nil {
				t.Fatalf("SyncInbound: %v", err)
			}
			mkTraffic(t, ib.Id, email, 0, 0, 1000, 0, true)

			rec := lookupClientRecord(t, email)
			edited := *rec.ToClient()
			tc.edit(&edited)
			probe.mu.Lock()
			probe.updated = nil
			probe.mu.Unlock()
			if _, err := svc.Update(&InboundService{}, rec.Id, edited, rec.LimitHwid); err != nil {
				t.Fatalf("Update: %v", err)
			}

			probe.mu.Lock()
			updated := probe.updated
			probe.mu.Unlock()
			for _, pushed := range updated {
				if pushed.Id == ib.Id && strings.Contains(pushed.Settings, tc.want) {
					return
				}
			}
			t.Fatalf("the new %s credential never reached the sidecar; pushed %d updates", tc.proto, len(updated))
		})
	}
}
