package job

import (
	"context"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

// syncAgent is syncOne for an agent node, which has no state to reconcile: it accounts what the agent
// counted, sees that it runs the rendered config, and returns the emails online on the node.
func (j *NodeTrafficSyncJob) syncAgent(pollCtx context.Context, mgr *runtime.Manager, n *model.Node) []string {
	rt, err := mgr.AgentFor(n)
	if err != nil {
		logger.Warningf("node traffic sync: agent lookup failed for %s: %v", n.Name, err)
		return nil
	}
	client, err := rt.Client()
	if err != nil {
		logger.Warningf("node traffic sync: agent %s: %v", n.Name, err)
		return nil
	}
	ctx, cancel := context.WithTimeout(pollCtx, nodeTrafficSyncRequestTimeout)
	stats, err := client.Stats(ctx)
	cancel()
	if err != nil {
		// The heartbeat reports a core that does not answer; a push can still go out.
		logger.Debugf("node traffic sync: stats from agent %s failed: %v", n.Name, err)
		j.inboundService.ClearNodeOnlineClients(n.Id)
		stats = nil
	}
	var online []string
	if stats != nil {
		if err := j.inboundService.AddAgentTraffic(n.Id, stats); err != nil {
			logger.Warningf("node traffic sync: account traffic of agent %s failed: %v", n.Name, err)
		} else {
			online = stats.Online
		}
	}
	// One agent applying a config is held to the bound that a stock node's reconcile gets. The agent
	// finishes what it started either way.
	pushCtx, cancelPush := context.WithTimeout(pollCtx, nodeReconcileTimeout)
	defer cancelPush()
	if err := j.agentSync.Sync(pushCtx, rt, n, stats); err != nil {
		logger.Warningf("node traffic sync: agent %s: %v", n.Name, err)
	}
	return online
}

// recordAgentOnline hands the emails that an agent reports online to the traffic publication. The
// sample goes stale after nodeClientSampleTTL like the sample of any other node.
func (j *NodeTrafficSyncJob) recordAgentOnline(nodeID int, emails []string) {
	j.clientSpeedMu.Lock()
	defer j.clientSpeedMu.Unlock()
	if j.clientSamples == nil {
		j.clientSamples = make(map[int]nodeClientSample)
	}
	j.clientSamples[nodeID] = nodeClientSample{at: time.Now(), emails: emails}
}
