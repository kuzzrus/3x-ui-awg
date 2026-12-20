package service

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/agentproto"
)

func ptr[T any](v T) *T { return &v }

func fullAgentStatus() *agentproto.Status {
	return &agentproto.Status{
		CpuPct: 12.5, MemPct: 50, UptimeSecs: 3600, NetUp: 1024, NetDown: 2048,
		MemUsedBytes: ptr(uint64(2 << 30)), MemTotalBytes: ptr(uint64(4 << 30)), MemAvailableBytes: ptr(uint64(1 << 30)),
		PhysicalCores: ptr(2), LogicalCores: ptr(4), TcpCount: ptr(75), UdpCount: ptr(12),
		Loads: []float64{0.25, 0.18, 0.12},
	}
}

func TestAgentTelemetryCarriesEveryFigureTheAgentSent(t *testing.T) {
	at := time.UnixMilli(1_700_000_000_000)
	got := agentTelemetry(fullAgentStatus(), at)

	if got.SampledAt != at.UnixMilli() {
		t.Fatalf("SampledAt = %d, want the time the answer came, %d", got.SampledAt, at.UnixMilli())
	}
	if got.CpuPct == nil || *got.CpuPct != 12.5 || got.UptimeSecs == nil || *got.UptimeSecs != 3600 {
		t.Fatalf("cpu %v and uptime %v, want 12.5 and 3600", got.CpuPct, got.UptimeSecs)
	}
	if got.NetUp == nil || *got.NetUp != 1024 || got.NetDown == nil || *got.NetDown != 2048 {
		t.Fatalf("network %v up and %v down, want 1024 and 2048", got.NetUp, got.NetDown)
	}
	if got.MemUsedBytes == nil || *got.MemUsedBytes != 2<<30 || got.MemTotalBytes == nil || *got.MemTotalBytes != 4<<30 ||
		got.MemAvailableBytes == nil || *got.MemAvailableBytes != 1<<30 {
		t.Fatalf("memory = %v used of %v with %v available", got.MemUsedBytes, got.MemTotalBytes, got.MemAvailableBytes)
	}
	if got.TCPCount == nil || *got.TCPCount != 75 || got.UDPCount == nil || *got.UDPCount != 12 {
		t.Fatalf("connections = %v tcp and %v udp, want 75 and 12", got.TCPCount, got.UDPCount)
	}
	if got.Load1 == nil || *got.Load1 != 0.25 || got.Load5 == nil || *got.Load5 != 0.18 || got.Load15 == nil || *got.Load15 != 0.12 {
		t.Fatalf("loads = %v %v %v, want 0.25 0.18 0.12", got.Load1, got.Load5, got.Load15)
	}
	if got.PhysicalCores == nil || *got.PhysicalCores != 2 || got.LogicalCores == nil || *got.LogicalCores != 4 {
		t.Fatalf("cores = %v physical and %v logical, want 2 and 4", got.PhysicalCores, got.LogicalCores)
	}
}

func TestAgentTelemetryOfAnAgentThatPredatesTheNewFiguresKeepsWhatItSent(t *testing.T) {
	old := &agentproto.Status{CpuPct: 7, MemPct: 40, UptimeSecs: 90, NetUp: 5, NetDown: 6}
	got := agentTelemetry(old, time.Now())

	if got.CpuPct == nil || got.UptimeSecs == nil || got.NetUp == nil || got.NetDown == nil {
		t.Fatalf("sample = %+v, want the cpu, the uptime and the network the old agent sent", got)
	}
	if got.MemUsedBytes != nil || got.MemTotalBytes != nil || got.TCPCount != nil || got.UDPCount != nil ||
		got.Load1 != nil || got.PhysicalCores != nil || got.LogicalCores != nil {
		t.Fatalf("sample = %+v, want a dash for what the old agent did not send", got)
	}
}

func TestAgentTelemetryLeavesOutWhatTheAgentCouldNotRead(t *testing.T) {
	status := fullAgentStatus()
	status.Unavailable = []string{"cpu", "uptime", "netUp", "netDown", "mem"}
	got := agentTelemetry(status, time.Now())

	if got.CpuPct != nil || got.UptimeSecs != nil || got.NetUp != nil || got.NetDown != nil {
		t.Fatalf("sample = %+v, want no figure the agent named unavailable", got)
	}
	if got.MemUsedBytes != nil || got.MemTotalBytes != nil || got.MemAvailableBytes != nil {
		t.Fatalf("memory = %v of %v, want none once the agent could not read it", got.MemUsedBytes, got.MemTotalBytes)
	}
	if got.TCPCount == nil || got.Load1 == nil {
		t.Fatalf("sample = %+v, want the figures that were read to stay", got)
	}
}

func TestAgentTelemetryRefusesFiguresNoHostCanHave(t *testing.T) {
	status := fullAgentStatus()
	status.CpuPct = 140
	status.UptimeSecs = 0
	status.Loads = []float64{0.1, -1, 0.3}
	status.MemUsedBytes = ptr(uint64(5 << 30))
	status.TcpCount = ptr(-3)
	status.PhysicalCores = ptr(0)
	got := agentTelemetry(status, time.Now())

	switch {
	case got.CpuPct != nil:
		t.Fatalf("cpu = %v, want none above 100", *got.CpuPct)
	case got.UptimeSecs != nil:
		t.Fatalf("uptime = %v, want none for a host that has been up for no seconds", *got.UptimeSecs)
	case got.Load1 != nil || got.Load5 != nil || got.Load15 != nil:
		t.Fatalf("loads = %v %v %v, want none when one of the three is negative", got.Load1, got.Load5, got.Load15)
	case got.MemUsedBytes != nil || got.MemTotalBytes != nil:
		t.Fatalf("memory = %v of %v, want none when more is used than there is", got.MemUsedBytes, got.MemTotalBytes)
	case got.TCPCount != nil:
		t.Fatalf("tcp = %v, want none below zero", *got.TCPCount)
	case got.PhysicalCores != nil:
		t.Fatalf("physical cores = %v, want none for zero", *got.PhysicalCores)
	}
}

func TestAgentTelemetryDoesNotShareMemoryWithTheStatus(t *testing.T) {
	status := fullAgentStatus()
	got := agentTelemetry(status, time.Now())
	*status.MemUsedBytes, status.Loads[0], status.CpuPct = 1, 99, 99

	if *got.MemUsedBytes != 2<<30 || *got.Load1 != 0.25 || *got.CpuPct != 12.5 {
		t.Fatalf("sample changed with the status it was made from: used %d, load %v, cpu %v", *got.MemUsedBytes, *got.Load1, *got.CpuPct)
	}
}

func TestProbeAgentFillsTheSampleTheNodeListShows(t *testing.T) {
	node, _ := startIdleAgent(t)

	time.Sleep(20 * time.Millisecond)
	patch, err := (&NodeService{}).Probe(context.Background(), node)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	sample := patch.Telemetry
	if sample == nil || sample.UptimeSecs == nil || sample.MemTotalBytes == nil || sample.MemUsedBytes == nil ||
		sample.TCPCount == nil || sample.UDPCount == nil || sample.Load1 == nil || sample.LogicalCores == nil {
		t.Fatalf("telemetry = %+v, want the figures of the host the agent runs on", sample)
	}
	// The agent took its first sample when it started, so this probe has a rate to report.
	if sample.NetUp == nil || sample.NetDown == nil || slices.Contains(patch.UnavailableMetrics, "netUp") {
		t.Fatalf("telemetry = %+v, unavailable %v, want the network rates", sample, patch.UnavailableMetrics)
	}
}
