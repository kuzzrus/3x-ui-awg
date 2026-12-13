package job

import (
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/mtproto"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// MtprotoJob reconciles the running mtg sidecar processes against the enabled
// mtproto inbounds in the database, restarts any that crashed, and folds the
// per-client traffic scraped from each mtg /stats endpoint into the usual client
// and inbound traffic accounting.
type MtprotoJob struct {
	inboundService service.InboundService
}

// NewMtprotoJob creates a new mtproto reconcile/traffic job instance.
func NewMtprotoJob() *MtprotoJob {
	return new(MtprotoJob)
}

// mtprotoTrafficRows turns deltas into AddTraffic's rows: one per client email (it keeps one row per email), and inbound
// totals without routedTags, which their Xray bridge counts. Fronted bytes join every total: mtg dials past Xray.
func mtprotoTrafficRows(deltas []mtproto.Traffic, fronted []mtproto.FrontedTraffic, routedTags map[string]bool) ([]*xray.Traffic, []*xray.ClientTraffic) {
	clients := make(clientTrafficByEmail)
	inboundUp := make(map[string]int64)
	inboundDown := make(map[string]int64)
	for _, d := range deltas {
		clients.add(d.Email, d.Up, d.Down)
		if !routedTags[d.Tag] {
			inboundUp[d.Tag] += d.Up
			inboundDown[d.Tag] += d.Down
		}
	}
	for _, f := range fronted {
		inboundUp[f.Tag] += f.Up
		inboundDown[f.Tag] += f.Down
	}

	traffics := make([]*xray.Traffic, 0, len(inboundUp))
	for tag, up := range inboundUp {
		traffics = append(traffics, &xray.Traffic{
			IsInbound: true,
			Tag:       tag,
			Up:        up,
			Down:      inboundDown[tag],
		})
	}
	return traffics, clients.sortedRows()
}

// Run reconciles desired mtproto inbounds with running mtg processes and records
// per-client traffic deltas and online status.
func (j *MtprotoJob) Run() {
	desired, err := j.inboundService.DesiredMtprotoInstances()
	if err != nil {
		logger.Warning("mtproto job: get desired instances failed:", err)
		return
	}

	routedTags := make(map[string]bool)
	activeTags := make([]string, 0, len(desired))
	for _, inst := range desired {
		activeTags = append(activeTags, inst.Tag)
		if inst.RouteThroughXray {
			routedTags[inst.Tag] = true
		}
	}

	mgr := mtproto.GetManager()
	mgr.Reconcile(desired)

	deltas, fronted, onlineEmails := mgr.CollectTraffic()
	traffics, clientTraffics := mtprotoTrafficRows(deltas, fronted, routedTags)

	if len(traffics) > 0 || len(clientTraffics) > 0 {
		if _, _, err := j.inboundService.AddTraffic(traffics, clientTraffics); err != nil {
			logger.Warning("mtproto job: add traffic failed:", err)
		}
	}

	// Live speed: mtproto's mtg sidecar never runs inside xray-core, so
	// XrayTrafficJob's own 5s broadcast never mentions these tags. traffics
	// here already excludes routed-through-xray inbound tags (existing
	// logic above, for cumulative-totals reasons) -- reused as-is, not
	// recomputed. See sidecar_traffic.go.
	broadcastSidecarTraffic(string(model.MTProto), traffics, clientTraffics)

	j.inboundService.RefreshLocalOnlineClients(onlineEmails, activeTags)
}
