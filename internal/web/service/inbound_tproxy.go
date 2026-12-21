package service

import (
	"context"

	"gorm.io/gorm"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/tproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// TproxyEngine is the state of the engine of one enabled tproxy inbound, for the inbounds list.
type TproxyEngine struct {
	InboundID int  `json:"inboundId" example:"3"`
	Running   bool `json:"running" example:"false"`
	// Reason is why it does not run: noClients, noDomain and noDecoy are for the admin to put right, notStarted and
	// nodeUnreported pass by themselves.
	Reason string `json:"reason,omitempty" example:"failed"`
	// Detail is the engine's own error, when it failed to start or stopped.
	Detail string `json:"detail,omitempty" example:"tproxy: Telegram's data centers are unreachable from this host"`
}

// tproxyEngineStatus is what the manager knows of an inbound's engine, a seam for the tests.
var tproxyEngineStatus = func(id int) tproxy.EngineStatus { return tproxy.GetManager().EngineStatus(id) }

// TproxyEngines reports the engine of every enabled tproxy inbound, this panel's own and those of its agent nodes as
// each last reported; hostname is the domain of the reverse proxy, which serves the local ones.
func (s *InboundService) TproxyEngines(hostname string) ([]TproxyEngine, error) {
	var inbounds []model.Inbound
	err := database.GetDB().Model(model.Inbound{}).
		Select("id", "node_id").
		Where("protocol = ? AND enable = ?", model.Tproxy, true).
		Order("id").
		Find(&inbounds).Error
	if err != nil {
		return nil, err
	}
	local, err := s.tproxyClientInbounds(nil)
	if err != nil {
		return nil, err
	}
	agents, err := agentNodesOf(inbounds)
	if err != nil {
		return nil, err
	}
	served := map[int]map[int]bool{}
	for id := range agents {
		if served[id], err = s.tproxyClientInbounds(&id); err != nil {
			return nil, err
		}
	}
	out := make([]TproxyEngine, 0, len(inbounds))
	for _, ib := range inbounds {
		if ib.NodeID == nil {
			out = append(out, tproxyEngineOf(ib.Id, local[ib.Id], hostname, tproxyEngineStatus(ib.Id)))
			continue
		}
		// A panel node runs its own engines and reports them on its own panel, and a node that is gone runs none.
		node, ok := agents[*ib.NodeID]
		if !ok {
			continue
		}
		reported, known := agentTproxyEngineOf(node.Id, ib.Id)
		out = append(out, nodeTproxyEngineOf(ib.Id, served[node.Id][ib.Id], node, reported, known))
	}
	return out, nil
}

// agentNodesOf is the agent nodes that host any of inbounds, by id.
func agentNodesOf(inbounds []model.Inbound) (map[int]*model.Node, error) {
	var ids []int
	for _, ib := range inbounds {
		if ib.NodeID != nil {
			ids = append(ids, *ib.NodeID)
		}
	}
	agents := map[int]*model.Node{}
	if len(ids) == 0 {
		return agents, nil
	}
	var rows []*model.Node
	err := database.GetDB().Select("id", "kind", "enable", "decoy").
		Where("id IN ? AND kind = ?", ids, model.NodeKindAgent).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, n := range rows {
		agents[n.Id] = n
	}
	return agents, nil
}

// tproxyClientInbounds is the ids of a node's inbounds, or this panel's, that have a client the engine can serve.
func (s *InboundService) tproxyClientInbounds(nodeID *int) (map[int]bool, error) {
	instances, err := s.tproxyInstancesOf(nodeID)
	if err != nil {
		return nil, err
	}
	ids := make(map[int]bool, len(instances))
	for _, inst := range instances {
		ids[inst.Id] = true
	}
	return ids, nil
}

// nodeTproxyEngineOf is tproxyEngineOf for an agent node: what it reported counts only while it is enabled.
func nodeTproxyEngineOf(id int, hasClients bool, node *model.Node, reported agentproto.TproxyEngine, ok bool) TproxyEngine {
	out := TproxyEngine{InboundID: id}
	switch {
	case !hasClients:
		out.Reason = "noClients"
	case node.DecoyDomain() == "":
		out.Reason = "noDecoy"
	case !ok || !node.Enable:
		out.Reason = "nodeUnreported"
	case reported.Running:
		out.Running, out.Detail = true, reported.Error
	case reported.Error != "":
		out.Reason, out.Detail = "failed", reported.Error
	default:
		out.Reason = "notStarted"
	}
	return out
}

func tproxyEngineOf(id int, hasClients bool, hostname string, st tproxy.EngineStatus) TproxyEngine {
	out := TproxyEngine{InboundID: id, Running: st.Running, Detail: st.Error}
	switch {
	case st.Running:
	case !hasClients:
		out.Reason, out.Detail = "noClients", ""
	case hostname == "":
		out.Reason, out.Detail = "noDomain", ""
	case st.Error != "":
		out.Reason = "failed"
	default:
		out.Reason = "notStarted"
	}
	return out
}

// DesiredTproxyInstances derives the tproxy engine configs this panel should
// run: one per enabled local inbound, excluding depleted clients.
func (s *InboundService) DesiredTproxyInstances() ([]tproxy.Instance, error) {
	return s.tproxyInstancesOf(nil)
}

// tproxyInstancesOf is DesiredTproxyInstances for the inbounds of one node, or of this panel when nodeID is nil.
func (s *InboundService) tproxyInstancesOf(nodeID *int) ([]tproxy.Instance, error) {
	db := database.GetDB()
	hostedBy := func(q *gorm.DB) *gorm.DB {
		if nodeID == nil {
			return q.Where("node_id IS NULL")
		}
		return q.Where("node_id = ?", *nodeID)
	}
	var inbounds []*model.Inbound
	err := hostedBy(db.Model(model.Inbound{}).Where("protocol = ? AND enable = ?", model.Tproxy, true)).
		Order("id").
		Find(&inbounds).Error
	if err != nil {
		return nil, err
	}
	if len(inbounds) == 0 {
		return nil, nil
	}

	ids := make([]int, 0, len(inbounds))
	for _, ib := range inbounds {
		ids = append(ids, ib.Id)
	}
	var disabledRows []xray.ClientTraffic
	err = db.Model(xray.ClientTraffic{}).
		Where("inbound_id IN ? AND enable = ?", ids, false).
		Select("inbound_id", "email").
		Find(&disabledRows).Error
	if err != nil {
		return nil, err
	}
	disabled := make(map[int]map[string]struct{}, len(disabledRows))
	for _, row := range disabledRows {
		if disabled[row.InboundId] == nil {
			disabled[row.InboundId] = map[string]struct{}{}
		}
		disabled[row.InboundId][row.Email] = struct{}{}
	}

	instances := make([]tproxy.Instance, 0, len(inbounds))
	for _, ib := range inbounds {
		inst, ok := tproxy.InstanceFromSettings(ib.Id, ib.Tag, ib.Settings)
		if !ok {
			continue
		}
		if off := disabled[ib.Id]; len(off) > 0 {
			kept := make([]tproxy.ClientSecret, 0, len(inst.Clients))
			for _, c := range inst.Clients {
				if _, skip := off[c.Name]; !skip {
					kept = append(kept, c)
				}
			}
			inst.Clients = kept
		}
		if len(inst.Clients) == 0 {
			continue
		}
		instances = append(instances, inst)
	}
	return instances, nil
}

// applyLocalTproxy pushes a single local tproxy inbound's current client set
// to its MTProxy engine right after a client edit commits. Mirrors
// applyLocalMtproto exactly, including its no-op conditions and the
// swallow-and-log-on-failure contract (the reconcile job is the backstop).
func (s *InboundService) applyLocalTproxy(inboundId int) {
	inbound, err := s.GetInbound(inboundId)
	if err != nil || inbound == nil || inbound.Protocol != model.Tproxy || inbound.NodeID != nil {
		return
	}
	rt, err := s.runtimeFor(inbound)
	if err != nil {
		return
	}
	payload := inbound
	if inbound.Enable {
		if built, bErr := s.buildInboundForLocalRuntime(database.GetDB(), inbound); bErr == nil {
			payload = built
		}
	}
	if err := rt.UpdateInbound(context.Background(), inbound, payload); err != nil {
		logger.Debug("tproxy: immediate client apply failed for inbound", inboundId, ":", err)
	}
}
