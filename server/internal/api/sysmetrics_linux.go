//go:build linux

package api

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func readPlatformSysSample(diskPath string) rawSysSample {
	s := rawSysSample{at: time.Now()}
	s.cpu = parseProcStatFile("/proc/stat")
	s.load1, s.load5, s.load15 = parseLoadAvgFile("/proc/loadavg")
	s.hostMemTotal, s.hostMemAvail = parseMemInfoFile("/proc/meminfo")
	readCgroupStats(&s)
	s.disk = readDiskStatsForPath(diskPath)
	return s
}

func parseProcStatFile(path string) rawCPUStat {
	b, err := os.ReadFile(path)
	if err != nil {
		return rawCPUStat{}
	}
	return parseProcStat(string(b))
}

func parseProcStat(content string) rawCPUStat {
	for _, line := range strings.Split(content, "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 6 {
			return rawCPUStat{}
		}
		var vals [10]uint64
		for i := 1; i < len(f) && i-1 < len(vals); i++ {
			vals[i-1], _ = strconv.ParseUint(f[i], 10, 64)
		}
		var total uint64
		for _, v := range vals {
			total += v
		}
		return rawCPUStat{
			total:  total,
			user:   vals[0] + vals[1],
			sys:    vals[2] + vals[5] + vals[6],
			idle:   vals[3],
			iowait: vals[4],
			ok:     total > 0,
		}
	}
	return rawCPUStat{}
}

func parseLoadAvgFile(path string) (float64, float64, float64) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, 0
	}
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return 0, 0, 0
	}
	l1, _ := strconv.ParseFloat(f[0], 64)
	l5, _ := strconv.ParseFloat(f[1], 64)
	l15, _ := strconv.ParseFloat(f[2], 64)
	return l1, l5, l15
}

func parseMemInfoFile(path string) (total, avail uint64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = v * 1024
		case "MemAvailable:":
			avail = v * 1024
		}
		if total > 0 && avail > 0 {
			break
		}
	}
	return total, avail
}

func readUintFile(path string) (uint64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	txt := strings.TrimSpace(string(b))
	if txt == "" || txt == "max" {
		return 0, false
	}
	v, err := strconv.ParseUint(txt, 10, 64)
	return v, err == nil
}

func readKeyValMap(path string) map[string]uint64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]uint64{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 {
			if v, err := strconv.ParseUint(f[1], 10, 64); err == nil {
				out[f[0]] = v
			}
		}
	}
	return out
}

func readCgroupStats(s *rawSysSample) {
	// Cgroup v2 first, then cgroup v1 (QNAP Container Station uses cgroup v1).
	if cur, ok := readUintFile("/sys/fs/cgroup/memory.current"); ok {
		s.cgroupMemUsage = cur
		if lim, ok := readUintFile("/sys/fs/cgroup/memory.max"); ok && lim < (1<<60) {
			s.cgroupMemLimit = lim
		}
		if st := readKeyValMap("/sys/fs/cgroup/memory.stat"); st != nil {
			s.cgroupMemRSS = st["anon"]
			s.cgroupMemCache = st["file"]
		}
		if sw, ok := readUintFile("/sys/fs/cgroup/memory.swap.current"); ok {
			s.cgroupMemSwap = sw
		}
		if pc, ok := readUintFile("/sys/fs/cgroup/pids.current"); ok {
			s.pidsCurrent = pc
		}
		if pm, ok := readUintFile("/sys/fs/cgroup/pids.max"); ok {
			s.pidsMax = pm
		}
		if cst := readKeyValMap("/sys/fs/cgroup/cpu.stat"); cst != nil {
			if usec, ok := cst["usage_usec"]; ok {
				s.containerCPUUsage = usec * 1000
				s.hasContainerCPU = true
			}
		}
		return
	}

	// Cgroup v1
	if cur, ok := readUintFile("/sys/fs/cgroup/memory/memory.usage_in_bytes"); ok {
		s.cgroupMemUsage = cur
	}
	if lim, ok := readUintFile("/sys/fs/cgroup/memory/memory.limit_in_bytes"); ok && lim < (1<<60) {
		s.cgroupMemLimit = lim
	}
	if st := readKeyValMap("/sys/fs/cgroup/memory/memory.stat"); st != nil {
		if v, ok := st["total_rss"]; ok {
			s.cgroupMemRSS = v
		} else {
			s.cgroupMemRSS = st["rss"]
		}
		if v, ok := st["total_cache"]; ok {
			s.cgroupMemCache = v
		} else {
			s.cgroupMemCache = st["cache"]
		}
		if v, ok := st["total_swap"]; ok {
			s.cgroupMemSwap = v
		} else {
			s.cgroupMemSwap = st["swap"]
		}
	}
	if pc, ok := readUintFile("/sys/fs/cgroup/pids/pids.current"); ok {
		s.pidsCurrent = pc
	}
	if pm, ok := readUintFile("/sys/fs/cgroup/pids/pids.max"); ok {
		s.pidsMax = pm
	}
	if ns, ok := readUintFile("/sys/fs/cgroup/cpuacct/cpuacct.usage"); ok {
		s.containerCPUUsage = ns
		s.hasContainerCPU = true
	}
}

func readDiskStatsForPath(path string) rawDiskStat {
	var wantMaj, wantMin uint64
	hasDev := false
	if path != "" {
		var st syscall.Stat_t
		if err := syscall.Stat(path, &st); err == nil {
			dev := uint64(st.Dev)
			wantMaj = (dev >> 8) & 0xfff
			wantMin = (dev & 0xff) | ((dev >> 12) & 0xfff00)
			hasDev = true
		}
	}
	b, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return rawDiskStat{}
	}
	return parseDiskStats(string(b), wantMaj, wantMin, hasDev)
}

func parseDiskStats(content string, wantMaj, wantMin uint64, hasDev bool) rawDiskStat {
	var fallback rawDiskStat
	for _, line := range strings.Split(content, "\n") {
		f := strings.Fields(line)
		if len(f) < 14 {
			continue
		}
		maj, err1 := strconv.ParseUint(f[0], 10, 64)
		min, err2 := strconv.ParseUint(f[1], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		reads, _ := strconv.ParseUint(f[3], 10, 64)
		secR, _ := strconv.ParseUint(f[5], 10, 64)
		writes, _ := strconv.ParseUint(f[7], 10, 64)
		secW, _ := strconv.ParseUint(f[9], 10, 64)
		inFlight, _ := strconv.ParseUint(f[11], 10, 64)
		ioMs, _ := strconv.ParseUint(f[12], 10, 64)
		cur := rawDiskStat{
			device: f[2], reads: reads, sectorsRead: secR, writes: writes, sectorsWrite: secW,
			inFlight: inFlight, ioTimeMs: ioMs, ok: true,
		}
		if hasDev && maj == wantMaj && min == wantMin {
			return cur
		}
		if !fallback.ok && !strings.HasPrefix(cur.device, "loop") && !strings.HasPrefix(cur.device, "ram") && (cur.reads+cur.writes > 0) {
			fallback = cur
		}
	}
	return fallback
}
