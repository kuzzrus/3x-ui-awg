package service

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

// probeAgent reads an agent node's status the way probe reads a panel's, into the same
// patch, so the node list and the heartbeat job treat both kinds alike.
func (s *NodeService) probeAgent(ctx context.Context, n *model.Node, proxyURL string) (HeartbeatPatch, error) {
	patch := HeartbeatPatch{LastHeartbeat: time.Now().Unix()}
	client, err := runtime.NewAgentClient(n, proxyURL)
	if err != nil {
		patch.LastError = err.Error()
		return patch, err
	}
	start := time.Now()
	status, err := client.Status(ctx)
	// Like the panel probe, an answer that is not a success still tells how fast it came.
	var answered *runtime.AgentError
	if err == nil || errors.As(err, &answered) {
		patch.LatencyMs = int(time.Since(start) / time.Millisecond)
	}
	if err != nil {
		patch.LastError = err.Error()
		if n.Id > 0 {
			noteAgentTproxyEngines(n.Id, nil)
		}
		return patch, err
	}
	if n.Id > 0 {
		noteAgentTproxyEngines(n.Id, status.Tproxy)
	}
	patch.XrayVersion = status.XrayVersion
	patch.PanelVersion = status.AgentVersion
	patch.Guid = status.Guid
	patch.CpuPct = status.CpuPct
	patch.MemPct = status.MemPct
	patch.UptimeSecs = status.UptimeSecs
	patch.NetUp = status.NetUp
	patch.NetDown = status.NetDown
	patch.UnavailableMetrics = slices.Clone(status.Unavailable)
	patch.Telemetry = agentTelemetry(status, time.Now())
	patch.XrayState = status.XrayState
	patch.XrayError = status.XrayError
	patch.SidecarStates = sidecarStatesFrom(status.Sidecars)
	decoy := decoyStateFrom(status.Decoy)
	patch.DecoyState = &decoy
	patch.LastError = agentProblems(n.Id)
	return patch, nil
}

// agentTelemetry is the sample of the node list, from what an agent reported. A figure sent as a plain number counts
// unless the agent names it unavailable; the others count when sent, so an old agent leaves dashes.
func agentTelemetry(status *agentproto.Status, received time.Time) *model.NodeTelemetry {
	measured := func(key string) bool { return !slices.Contains(status.Unavailable, key) }
	sample := &model.NodeTelemetry{
		SampledAt:         received.UnixMilli(),
		MemUsedBytes:      copyOf(status.MemUsedBytes),
		MemTotalBytes:     copyOf(status.MemTotalBytes),
		MemAvailableBytes: copyOf(status.MemAvailableBytes),
		PhysicalCores:     copyIf(status.PhysicalCores, func(n int) bool { return n > 0 }),
		LogicalCores:      copyIf(status.LogicalCores, func(n int) bool { return n > 0 }),
		TCPCount:          copyIf(status.TcpCount, func(n int) bool { return n >= 0 }),
		UDPCount:          copyIf(status.UdpCount, func(n int) bool { return n >= 0 }),
	}
	if measured("cpu") && status.CpuPct >= 0 && status.CpuPct <= 100 {
		sample.CpuPct = new(status.CpuPct)
	}
	// An agent that predates the list of unavailable figures reports 0 for an uptime it could not read, and no
	// host has been up for no seconds.
	if measured("uptime") && status.UptimeSecs > 0 {
		sample.UptimeSecs = new(status.UptimeSecs)
	}
	if measured("netUp") && measured("netDown") {
		sample.NetUp, sample.NetDown = new(status.NetUp), new(status.NetDown)
	}
	if len(status.Loads) == 3 && !slices.ContainsFunc(status.Loads, func(load float64) bool { return !validNodeLoad(load) }) {
		sample.Load1, sample.Load5, sample.Load15 = new(status.Loads[0]), new(status.Loads[1]), new(status.Loads[2])
	}
	if !measured("mem") || sample.MemTotalBytes == nil || *sample.MemTotalBytes == 0 ||
		sample.MemUsedBytes == nil || *sample.MemUsedBytes > *sample.MemTotalBytes {
		sample.MemUsedBytes, sample.MemTotalBytes, sample.MemAvailableBytes = nil, nil, nil
	} else if sample.MemAvailableBytes != nil && *sample.MemAvailableBytes > *sample.MemTotalBytes {
		sample.MemAvailableBytes = nil
	}
	return sample
}

// copyOf is a pointer to a copy of what v points at, so a sample does not share memory with the status it came from.
func copyOf[T any](v *T) *T {
	if v == nil {
		return nil
	}
	return new(*v)
}

// copyIf is copyOf for a figure that is only one when ok accepts it.
func copyIf[T any](v *T, ok func(T) bool) *T {
	if v == nil || !ok(*v) {
		return nil
	}
	return new(*v)
}
