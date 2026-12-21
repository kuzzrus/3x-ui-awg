package service

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

const agentTooOldForTproxy = "this agent is too old to serve a Telegram web proxy: update it"

// agentTproxyEngines is how the engines of each agent node stood when it last reported: node id to
// []agentproto.TproxyEngine.
var agentTproxyEngines sync.Map

// noteAgentTproxyEngines keeps what a node reported, and forgets it when it reported nothing.
func noteAgentTproxyEngines(nodeID int, engines []agentproto.TproxyEngine) {
	if len(engines) == 0 {
		agentTproxyEngines.Delete(nodeID)
		return
	}
	agentTproxyEngines.Store(nodeID, slices.Clone(engines))
}

func agentTproxyEngineOf(nodeID, inboundID int) (agentproto.TproxyEngine, bool) {
	stored, _ := agentTproxyEngines.Load(nodeID)
	engines, _ := stored.([]agentproto.TproxyEngine)
	i := slices.IndexFunc(engines, func(e agentproto.TproxyEngine) bool { return e.InboundID == inboundID })
	if i < 0 {
		return agentproto.TproxyEngine{}, false
	}
	return engines[i], true
}

// tproxySpecOf is the Telegram proxy inbounds a node hosts, in the form the agent stores them.
func (s *AgentSyncService) tproxySpecOf(nodeID int) (agentproto.TproxySpec, error) {
	instances, err := s.inboundService.tproxyInstancesOf(&nodeID)
	if err != nil {
		return agentproto.TproxySpec{}, err
	}
	var spec agentproto.TproxySpec
	for _, inst := range instances {
		in := agentproto.TproxyInbound{Id: inst.Id, Tag: inst.Tag}
		for _, c := range inst.Clients {
			in.Clients = append(in.Clients, agentproto.TproxyClient{Name: c.Name, Secret: c.Secret})
		}
		spec.Inbounds = append(spec.Inbounds, in)
	}
	return agentproto.NormalizeTproxy(spec)
}

// syncTproxy sends an agent the Telegram proxy inbounds of its node when the agent reports another list; an agent
// that predates them reports no revision, which is what a node with none wants.
func (s *AgentSyncService) syncTproxy(ctx context.Context, rt *runtime.AgentRuntime, n *model.Node, stats *agentproto.Stats, now time.Time) error {
	if stats == nil {
		return nil
	}
	want, err := s.tproxySpecOf(n.Id)
	if err != nil {
		agentTproxyProblems.set(n.Id, err.Error())
		return fmt.Errorf("list the Telegram web proxy inbounds: %w", err)
	}
	return s.keepSetting(ctx, rt, n, now, stats.TproxyRevision == agentproto.TproxyRevision(want), agentSetting{
		what:     "Telegram web proxy inbounds",
		tooOld:   agentTooOldForTproxy,
		problems: &agentTproxyProblems,
		retry:    func(st *agentSyncState) *time.Time { return &st.tproxyRetry },
		send: func(ctx context.Context, client *runtime.AgentClient) error {
			_, err := client.PutTproxy(ctx, want)
			return err
		},
	})
}
