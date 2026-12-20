package agent

import (
	"slices"
	"testing"
)

func TestSysSamplerReportsFiguresInRange(t *testing.T) {
	var s sysSampler
	first := s.sample()
	if first.netUp != 0 || first.netDown != 0 {
		t.Fatalf("the first sample has no earlier one to measure a rate against, got up %d down %d", first.netUp, first.netDown)
	}
	second := s.sample()
	for _, sample := range []sysSample{first, second} {
		if sample.mem <= 0 || sample.mem > 100 || sample.cpu < 0 || sample.cpu > 100 || sample.uptime == 0 {
			t.Fatalf("sample = %+v is out of range", sample)
		}
	}
}

func TestSysSamplerNamesTheRatesItCannotMeasureYet(t *testing.T) {
	var s sysSampler
	first := s.sample()
	if !slices.Contains(first.unavailable, "netUp") || !slices.Contains(first.unavailable, "netDown") {
		t.Fatalf("unavailable = %v, want the rates named in the first sample, which has none to measure against", first.unavailable)
	}
	second := s.sample()
	if slices.Contains(second.unavailable, "netUp") || slices.Contains(second.unavailable, "netDown") {
		t.Fatalf("unavailable = %v, want the rates measured in the second sample", second.unavailable)
	}
}

func TestSysSamplerReportsTheFiguresOfTheNodeList(t *testing.T) {
	var s sysSampler
	sample := s.sample()
	if sample.memTotal == nil || sample.memUsed == nil || sample.memAvailable == nil ||
		*sample.memTotal == 0 || *sample.memUsed > *sample.memTotal || *sample.memAvailable > *sample.memTotal {
		t.Fatalf("memory = used %v, available %v of %v, want a total that holds both", sample.memUsed, sample.memAvailable, sample.memTotal)
	}
	if sample.logicalCores == nil || *sample.logicalCores < 1 {
		t.Fatalf("logical cores = %v, want at least one", sample.logicalCores)
	}
	if sample.tcp == nil || sample.udp == nil || *sample.tcp < 0 || *sample.udp < 0 {
		t.Fatalf("connections = %v tcp and %v udp, want counts", sample.tcp, sample.udp)
	}
	if len(sample.loads) != 3 {
		t.Fatalf("loads = %v, want the 1, 5 and 15 minute averages", sample.loads)
	}
	for _, load := range sample.loads {
		if load < 0 {
			t.Fatalf("loads = %v, want none below zero", sample.loads)
		}
	}
}

func TestSysSamplerCountsTheCoresOnce(t *testing.T) {
	var s sysSampler
	_, first := s.cores()
	_, second := s.cores()
	if first == nil || first != second {
		t.Fatal("cores counted the processors again instead of keeping the count")
	}
}
