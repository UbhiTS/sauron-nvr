package api

import (
	"runtime"
	"testing"
	"time"
)

func TestSysMetricsTrackerCPUAndDiskIODeltas(t *testing.T) {
	base := time.Date(2026, 12, 29, 20, 30, 0, 0, time.UTC)
	tr := newSysMetricsTracker(nil)

	// Sample 1: baseline
	tr.ingest(rawSysSample{
		at: base,
		cpu: rawCPUStat{total: 1000, user: 200, sys: 100, idle: 650, iowait: 50, ok: true},
		containerCPUUsage: 1_000_000_000, hasContainerCPU: true,
		load1: 1.5, load5: 1.2, load15: 1.0,
		hostMemTotal: 4 << 30, hostMemAvail: 2 << 30,
		cgroupMemRSS: 512 << 20, cgroupMemCache: 700 << 20, cgroupMemLimit: 1280 << 20,
		pidsCurrent: 96, pidsMax: 1024,
		disk: rawDiskStat{device: "dm-2", reads: 100, sectorsRead: 1000, writes: 500, sectorsWrite: 20000, inFlight: 2, ioTimeMs: 1000, ok: true},
	})
	if s := tr.Snapshot(); !s.Available || len(s.Series) != 0 {
		t.Fatalf("expected available with 0 series after baseline, got %+v", s)
	}

	// Sample 2 (+2s):
	// CPU delta: total +200, user +60, sys +20, idle +100, iowait +20 -> cpuPct=40%, iowait=10%
	// Container CPU: +1s across NumCPU cores over 2s -> 50% / NumCPU
	// Disk delta: +4096 sectors read (2 MiB / 2s = 1 MiB/s), +40960 sectors write (20 MiB / 2s = 10 MiB/s), +600ms ioTimeMs over 2000ms -> 30% busy
	tr.ingest(rawSysSample{
		at: base.Add(2 * time.Second),
		cpu: rawCPUStat{total: 1200, user: 260, sys: 120, idle: 750, iowait: 70, ok: true},
		containerCPUUsage: 2_000_000_000, hasContainerCPU: true,
		load1: 2.1, load5: 1.4, load15: 1.1,
		hostMemTotal: 4 << 30, hostMemAvail: 2 << 30,
		cgroupMemRSS: 520 << 20, cgroupMemCache: 710 << 20, cgroupMemLimit: 1280 << 20,
		pidsCurrent: 98, pidsMax: 1024,
		disk: rawDiskStat{device: "dm-2", reads: 120, sectorsRead: 5096, writes: 700, sectorsWrite: 60960, inFlight: 4, ioTimeMs: 1600, ok: true},
	})

	s := tr.Snapshot()
	if s.CPUPct != 40 || s.IOWaitPct != 10 {
		t.Fatalf("expected cpu=40%% iowait=10%%, got cpu=%.1f iowait=%.1f", s.CPUPct, s.IOWaitPct)
	}
	wantCCPU := round1(50.0 / float64(max(1, runtime.NumCPU())))
	if s.ContainerCPUPct != wantCCPU {
		t.Fatalf("expected containerCpu=%.1f, got %.1f", wantCCPU, s.ContainerCPUPct)
	}
	if s.DiskDevice != "dm-2" || s.DiskReadBps != 1048576 || s.DiskWriteBps != 10485760 || s.DiskBusyPct != 30 || s.DiskReadIOPS != 10 || s.DiskWriteIOPS != 100 {
		t.Fatalf("unexpected disk IO stats: %+v", s)
	}
	if s.PIDsCurrent != 98 || s.PIDsMax != 1024 || s.CgroupMemRSS != 520<<20 {
		t.Fatalf("unexpected cgroup stats: %+v", s)
	}
	if len(s.Series) != 1 {
		t.Fatalf("expected 1 series point, got %d", len(s.Series))
	}

	// Push 35 more ticks and verify ring caps at sysWindowSamples (30)
	tCur := base.Add(2 * time.Second)
	for i := 1; i <= 35; i++ {
		tCur = tCur.Add(2 * time.Second)
		tr.ingest(rawSysSample{
			at:  tCur,
			cpu: rawCPUStat{total: 1200 + uint64(i*100), idle: 750 + uint64(i*80), ok: true},
			disk: rawDiskStat{device: "dm-2", sectorsWrite: 60960 + uint64(i*2048), ioTimeMs: 1600 + uint64(i*200), ok: true},
		})
	}
	if got := len(tr.Snapshot().Series); got != sysWindowSamples {
		t.Fatalf("expected ring cap %d, got %d", sysWindowSamples, got)
	}
}
