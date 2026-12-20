package agent

import (
	"math"
	"runtime"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	psnet "github.com/shirou/gopsutil/v4/net"

	"github.com/mhsanaei/3x-ui/v3/internal/util/sys"
)

// sysSample is the host's load as the master shows it on the node. A pointer that is nil, a key in
// unavailable and a list of loads that is empty each mean that the figure could not be read.
type sysSample struct {
	cpu         float64
	mem         float64
	uptime      uint64
	netUp       uint64
	netDown     uint64
	unavailable []string

	memUsed, memTotal, memAvailable *uint64
	physicalCores, logicalCores     *int
	tcp, udp                        *int
	loads                           []float64
}

// sysSampler turns the host's counters into rates, so it needs to be asked regularly.
type sysSampler struct {
	cpu  sys.CPUSampler
	mu   sync.Mutex
	at   time.Time
	sent uint64
	recv uint64

	coresOnce sync.Once
	physical  *int
	logical   *int
}

func (s *sysSampler) sample() sysSample {
	var out sysSample
	// The same figure the panel charts for itself, so a node's line is comparable to the master's.
	if pct, err := s.cpu.Percent(); err == nil {
		out.cpu = pct
	} else if raw, err := cpu.Percent(0, false); err == nil && len(raw) == 1 {
		out.cpu = raw[0]
	} else {
		out.unavailable = append(out.unavailable, "cpu")
	}
	if vm, err := mem.VirtualMemory(); err == nil {
		out.mem = vm.UsedPercent
		out.memUsed, out.memTotal, out.memAvailable = &vm.Used, &vm.Total, &vm.Available
	} else {
		out.unavailable = append(out.unavailable, "mem")
	}
	if up, err := host.Uptime(); err == nil {
		out.uptime = up
	} else {
		out.unavailable = append(out.unavailable, "uptime")
	}
	out.physicalCores, out.logicalCores = s.cores()
	if n, err := sys.GetTCPCount(); err == nil {
		out.tcp = &n
	}
	if n, err := sys.GetUDPCount(); err == nil {
		out.udp = &n
	}
	if avg, err := load.Avg(); err == nil && validLoad(avg.Load1) && validLoad(avg.Load5) && validLoad(avg.Load15) {
		out.loads = []float64{avg.Load1, avg.Load5, avg.Load15}
	}
	var ok bool
	if out.netUp, out.netDown, ok = s.rates(); !ok {
		out.unavailable = append(out.unavailable, "netUp", "netDown")
	}
	return out
}

// cores counts the processors once: they do not change while the agent runs, and counting reads the host's
// description of them each time.
func (s *sysSampler) cores() (physical, logical *int) {
	s.coresOnce.Do(func() {
		if n, err := cpu.Counts(false); err == nil && n > 0 {
			s.physical = &n
		}
		if n := runtime.NumCPU(); n > 0 {
			s.logical = &n
		}
	})
	return s.physical, s.logical
}

// validLoad accepts an average that a host can have.
func validLoad(v float64) bool { return v >= 0 && !math.IsInf(v, 0) }

// rates is the throughput of the host's real interfaces since the last call. The first call has no earlier
// one to measure against, and a counter that went down was reset, so neither gives a rate.
func (s *sysSampler) rates() (up, down uint64, ok bool) {
	counters, err := psnet.IOCounters(true)
	if err != nil {
		return 0, 0, false
	}
	var sent, recv uint64
	for _, c := range counters {
		if !sys.IsVirtualInterface(c.Name) {
			sent += c.BytesSent
			recv += c.BytesRecv
		}
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if secs := now.Sub(s.at).Seconds(); !s.at.IsZero() && secs > 0 && sent >= s.sent && recv >= s.recv {
		up = uint64(float64(sent-s.sent) / secs)
		down = uint64(float64(recv-s.recv) / secs)
		ok = true
	}
	s.at, s.sent, s.recv = now, sent, recv
	return up, down, ok
}
