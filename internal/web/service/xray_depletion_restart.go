package service

import (
	"sync/atomic"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// pendingXraySessionDrop asks the next tick to replace the core: the API removed a client's
// credential, and only a new process ends the sessions that client still has open.
var pendingXraySessionDrop atomic.Bool

// removalLeavesXraySessions reports whether dropping a client's credential from this inbound
// leaves sessions open in the Xray core. A protocol served outside Xray (MTProto, AmneziaWG,
// TUIC, NaiveProxy, Tproxy) has none, and a WireGuard session ends with its peer.
func removalLeavesXraySessions(inbound *model.Inbound) bool {
	if !inbound.Enable || servedOutsideXray(inbound.Protocol) {
		return false
	}
	return inbound.Protocol != model.WireGuard
}

func queueLocalDepletionRestart(batch *trafficMutationBatch) {
	for _, plan := range batch.localPlans {
		if plan.action != trafficRemoveUser || !removalLeavesXraySessions(&plan.inbound) {
			continue
		}
		enabled, err := (&SettingService{}).GetRestartXrayOnClientDepleted()
		if err != nil {
			logger.Warning("get restartXrayOnClientDepleted failed:", err)
		} else if enabled {
			pendingXraySessionDrop.Store(true)
		}
		return
	}
}

// ApplyPendingDepletionRestart drops sessions for a committed local depletion batch.
func (s *XrayService) ApplyPendingDepletionRestart() {
	if !pendingXraySessionDrop.Swap(false) || !s.IsXrayRunning() {
		return
	}
	if err := s.restartXrayFrom(false, XrayOriginClientDepletion, "", true); err != nil {
		logger.Error("restart xray after client depletion failed:", err)
		pendingXraySessionDrop.Store(true)
	}
}
