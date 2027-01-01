package api

import (
	"math"
	"runtime"
	"sync"
	"time"
)

const (
	sysSampleInterval = 2 * time.Second
	sysWindowSamples  = 30 // 30 x 2s = 60s rolling history
)

type rawCPUStat struct {
	total, idle, iowait, user, sys uint64
	ok                             bool
}

type rawDiskStat struct {
	device       string
	reads        uint64
	sectorsRead  uint64
	writes       uint64
	sectorsWrite uint64
	inFlight     uint64
	ioTimeMs     uint64
	ok           bool
}

type rawSysSample struct {
	at                time.Time
	cpu               rawCPUStat
	containerCPUUsage uint64 // nanoseconds
	hasContainerCPU   bool
	load1, load5, load15 float64
	hostMemTotal      uint64
	hostMemAvail      uint64
	cgroupMemRSS      uint64
	cgroupMemCache    uint64
	cgroupMemUsage    uint64
	cgroupMemLimit    uint64
	cgroupMemSwap     uint64
	pidsCurrent       uint64
	pidsMax           uint64
	disk              rawDiskStat
}

// SysSeriesPoint is one 2-second sample for the 60-second CPU and Disk I/O graphs.
type SysSeriesPoint struct {
	T               int64   `json:"t"`
	CPUPct          float64 `json:"cpuPct"`
	ContainerCPUPct float64 `json:"containerCpuPct"`
	IOWaitPct       float64 `json:"iowaitPct"`
	DiskReadBps     int64   `json:"diskReadBps"`
	DiskWriteBps    int64   `json:"diskWriteBps"`
	DiskBusyPct     float64 `json:"diskBusyPct"`
}

// SysMetricsSnapshot is the live container + host resource and Disk I/O payload.
type SysMetricsSnapshot struct {
	Available         bool             `json:"available"`
	WindowSec         int              `json:"windowSec"`
	SampleIntervalSec int              `json:"sampleIntervalSec"`
	CPUs              int              `json:"cpus"`
	CPUPct            float64          `json:"cpuPct"`
	UserPct           float64          `json:"userPct"`
	SysPct            float64          `json:"sysPct"`
	IOWaitPct         float64          `json:"iowaitPct"`
	ContainerCPUPct   float64          `json:"containerCpuPct"`
	Load1             float64          `json:"load1"`
	Load5             float64          `json:"load5"`
	Load15            float64          `json:"load15"`
	HostMemTotal      uint64           `json:"hostMemTotal"`
	HostMemAvail      uint64           `json:"hostMemAvail"`
	CgroupMemRSS      uint64           `json:"cgroupMemRss"`
	CgroupMemCache    uint64           `json:"cgroupMemCache"`
	CgroupMemUsage    uint64           `json:"cgroupMemUsage"`
	CgroupMemLimit    uint64           `json:"cgroupMemLimit"`
	CgroupMemSwap     uint64           `json:"cgroupMemSwap"`
	PIDsCurrent       uint64           `json:"pidsCurrent"`
	PIDsMax           uint64           `json:"pidsMax"`
	DiskDevice        string           `json:"diskDevice"`
	DiskReadBps       int64            `json:"diskReadBps"`
	DiskWriteBps      int64            `json:"diskWriteBps"`
	DiskReadIOPS      float64          `json:"diskReadIops"`
	DiskWriteIOPS     float64          `json:"diskWriteIops"`
	DiskBusyPct       float64          `json:"diskBusyPct"`
	DiskQueueDepth    uint64           `json:"diskQueueDepth"`
	Series            []SysSeriesPoint `json:"series"`
}

type sysMetricsTracker struct {
	mu       sync.Mutex
	diskPath func() string
	readFn   func(diskPath string) rawSysSample
	hasPrev  bool
	prev     rawSysSample
	latest   SysMetricsSnapshot
	series   []SysSeriesPoint
}

func newSysMetricsTracker(diskPath func() string) *sysMetricsTracker {
	return &sysMetricsTracker{
		diskPath: diskPath,
		readFn:   readPlatformSysSample,
		series:   make([]SysSeriesPoint, 0, sysWindowSamples),
		latest: SysMetricsSnapshot{
			WindowSec:         int((sysWindowSamples * sysSampleInterval).Seconds()),
			SampleIntervalSec: int(sysSampleInterval.Seconds()),
			CPUs:              runtime.NumCPU(),
			Series:            []SysSeriesPoint{},
		},
	}
}

// SampleIfStale samples host/cgroup/diskstats strictly on demand (zero background load when idle).
func (t *sysMetricsTracker) SampleIfStale(minAge time.Duration) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.hasPrev && minAge > 0 && time.Since(t.prev.at) < minAge {
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()
	t.SampleOnce()
}

func (t *sysMetricsTracker) SampleOnce() {
	path := ""
	if t.diskPath != nil {
		path = t.diskPath()
	}
	cur := t.readFn(path)
	if cur.at.IsZero() {
		cur.at = time.Now()
	}
	t.ingest(cur)
}

func (t *sysMetricsTracker) ingest(cur rawSysSample) {
	t.mu.Lock()
	defer t.mu.Unlock()

	snap := t.latest
	snap.CPUs = runtime.NumCPU()
	snap.Load1, snap.Load5, snap.Load15 = round2(cur.load1), round2(cur.load5), round2(cur.load15)
	snap.HostMemTotal, snap.HostMemAvail = cur.hostMemTotal, cur.hostMemAvail
	snap.CgroupMemRSS, snap.CgroupMemCache = cur.cgroupMemRSS, cur.cgroupMemCache
	snap.CgroupMemUsage, snap.CgroupMemLimit = cur.cgroupMemUsage, cur.cgroupMemLimit
	snap.CgroupMemSwap = cur.cgroupMemSwap
	snap.PIDsCurrent, snap.PIDsMax = cur.pidsCurrent, cur.pidsMax
	if cur.disk.ok {
		snap.DiskDevice = cur.disk.device
		snap.DiskQueueDepth = cur.disk.inFlight
	}
	if cur.cpu.ok || cur.hostMemTotal > 0 || cur.disk.ok {
		snap.Available = true
	}

	if !t.hasPrev {
		t.hasPrev = true
		t.prev = cur
		t.latest = snap
		return
	}

	dt := cur.at.Sub(t.prev.at)
	dtSec := dt.Seconds()
	prev := t.prev
	t.prev = cur
	if dtSec <= 0.05 || dtSec > 30 {
		if dtSec > 30 {
			t.series = t.series[:0]
		}
		t.latest = snap
		return
	}

	var cpuPct, userPct, sysPct, ioPct, cCpuPct float64
	if cur.cpu.ok && prev.cpu.ok && cur.cpu.total > prev.cpu.total {
		dTot := float64(cur.cpu.total - prev.cpu.total)
		dIdle := float64(safeSubU64(cur.cpu.idle, prev.cpu.idle))
		dIO := float64(safeSubU64(cur.cpu.iowait, prev.cpu.iowait))
		dUser := float64(safeSubU64(cur.cpu.user, prev.cpu.user))
		dSys := float64(safeSubU64(cur.cpu.sys, prev.cpu.sys))
		cpuPct = clampPct((dTot - dIdle - dIO) * 100.0 / dTot)
		ioPct = clampPct(dIO * 100.0 / dTot)
		userPct = clampPct(dUser * 100.0 / dTot)
		sysPct = clampPct(dSys * 100.0 / dTot)
	}
	if cur.hasContainerCPU && prev.hasContainerCPU && cur.containerCPUUsage >= prev.containerCPUUsage {
		dNs := float64(cur.containerCPUUsage - prev.containerCPUUsage)
		cpus := math.Max(1, float64(runtime.NumCPU()))
		cCpuPct = clampPct(dNs * 100.0 / (float64(dt.Nanoseconds()) * cpus))
	}

	var readBps, writeBps int64
	var readIOPS, writeIOPS, busyPct float64
	if cur.disk.ok && prev.disk.ok && cur.disk.device == prev.disk.device {
		dSecR := safeSubU64(cur.disk.sectorsRead, prev.disk.sectorsRead)
		dSecW := safeSubU64(cur.disk.sectorsWrite, prev.disk.sectorsWrite)
		dReads := safeSubU64(cur.disk.reads, prev.disk.reads)
		dWrites := safeSubU64(cur.disk.writes, prev.disk.writes)
		dIOMs := safeSubU64(cur.disk.ioTimeMs, prev.disk.ioTimeMs)
		readBps = int64(math.Round(float64(dSecR*512) / dtSec))
		writeBps = int64(math.Round(float64(dSecW*512) / dtSec))
		readIOPS = round1(float64(dReads) / dtSec)
		writeIOPS = round1(float64(dWrites) / dtSec)
		busyPct = clampPct(float64(dIOMs) * 100.0 / (dtSec * 1000.0))
	}

	snap.CPUPct, snap.UserPct, snap.SysPct, snap.IOWaitPct = round1(cpuPct), round1(userPct), round1(sysPct), round1(ioPct)
	snap.ContainerCPUPct = round1(cCpuPct)
	snap.DiskReadBps, snap.DiskWriteBps = readBps, writeBps
	snap.DiskReadIOPS, snap.DiskWriteIOPS = readIOPS, writeIOPS
	snap.DiskBusyPct = round1(busyPct)

	pt := SysSeriesPoint{
		T:               cur.at.UnixMilli(),
		CPUPct:          snap.CPUPct,
		ContainerCPUPct: snap.ContainerCPUPct,
		IOWaitPct:       snap.IOWaitPct,
		DiskReadBps:     snap.DiskReadBps,
		DiskWriteBps:    snap.DiskWriteBps,
		DiskBusyPct:     snap.DiskBusyPct,
	}
	if len(t.series) >= sysWindowSamples {
		copy(t.series, t.series[1:])
		t.series[sysWindowSamples-1] = pt
	} else {
		t.series = append(t.series, pt)
	}
	t.latest = snap
}

func (t *sysMetricsTracker) Snapshot() SysMetricsSnapshot {
	if t == nil {
		return SysMetricsSnapshot{Series: []SysSeriesPoint{}}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := t.latest
	out.Series = append([]SysSeriesPoint(nil), t.series...)
	return out
}

func safeSubU64(a, b uint64) uint64 {
	if a >= b {
		return a - b
	}
	return 0
}

func clampPct(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
