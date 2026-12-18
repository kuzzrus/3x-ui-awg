package sub

import (
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// Telegram takes the tproxy deep link the way it takes the MTProto one, so a page that a device limit trims keeps both.
func TestImportedByHandCoversTheTelegramAndTunnelProtocols(t *testing.T) {
	for _, protocol := range []model.Protocol{model.MTProto, model.Tproxy, model.WireGuard, model.AmneziaWG} {
		if !importedByHand(protocol) {
			t.Errorf("%s is imported by hand, so a device-limited page must keep its config", protocol)
		}
	}
	for _, protocol := range []model.Protocol{model.VLESS, model.VMESS, model.Trojan, model.Shadowsocks, model.NaiveProxy, model.TUIC} {
		if importedByHand(protocol) {
			t.Errorf("%s comes through a subscription app, so a device-limited page must not keep its config", protocol)
		}
	}
}
