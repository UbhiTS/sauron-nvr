package hardware

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

type fakeEnv struct {
	goos   string
	goarch string
	cores  int
	files  map[string]string
	globs  map[string][]string
	stats  map[string]bool
	cmds   map[string]string
}

func (f *fakeEnv) GOOS() string   { return f.goos }
func (f *fakeEnv) GOARCH() string { return f.goarch }
func (f *fakeEnv) NumCPU() int    { return f.cores }
func (f *fakeEnv) ReadFile(p string) ([]byte, error) {
	if v, ok := f.files[filepath.ToSlash(p)]; ok {
		return []byte(v), nil
	}
	return nil, errors.New("not found")
}
func (f *fakeEnv) Glob(pattern string) ([]string, error) {
	return f.globs[pattern], nil
}
func (f *fakeEnv) Stat(p string) bool {
	return f.stats[p]
}
func (f *fakeEnv) RunCmd(_ context.Context, name string, args ...string) ([]byte, error) {
	if out, ok := f.cmds[name]; ok {
		return []byte(out), nil
	}
	return nil, errors.New("cmd not found")
}

func TestProbeLowPowerPreAVX2NAS(t *testing.T) {
	// Pre-AVX2 4-core NAS profile (sse4_1/sse4_2, NO AVX2) without NVIDIA/ROCm/Coral/Hailo.
	// Even if /dev/dri/renderD128 exists, VAAPI is not used; host stays in recorder-only mode.
	env := &fakeEnv{
		goos:   "linux",
		goarch: "amd64",
		cores:  4,
		files: map[string]string{
			"/proc/cpuinfo": "model name\t: Intel(R) Celeron(R) CPU J3455 @ 1.50GHz\nflags\t\t: sse sse2 sse4_1 sse4_2 aes\n",
			"/proc/meminfo": "MemTotal:        4096000 kB\nMemAvailable:    2400000 kB\n",
		},
		globs: map[string][]string{
			"/dev/dri/renderD*": {"/dev/dri/renderD128"},
		},
	}

	p := ProbeWithEnv(env)
	if p.CanRunLocalAI {
		t.Fatalf("expected canRunLocalAi=false on pre-AVX2 CPU, got true")
	}
	if p.HWEncoder != nil {
		t.Fatalf("expected hwEncoder=nil (VAAPI dropped), got %+v", p.HWEncoder)
	}
	if len(p.AvailableModes) != 1 || p.AvailableModes[0].ID != "recorder-only" {
		t.Fatalf("expected ONLY recorder-only mode on pre-AVX2 NAS, got %+v", p.AvailableModes)
	}
	if !strings.Contains(p.CPUModel, "J3455") {
		t.Fatalf("expected real CPU model, got %q", p.CPUModel)
	}
}

func TestProbeAMDRadeonROCm(t *testing.T) {
	env := &fakeEnv{
		goos:   "linux",
		goarch: "amd64",
		cores:  8,
		files: map[string]string{
			"/proc/cpuinfo": "model name\t: AMD Ryzen 7 7700\nflags\t\t: sse4_2 avx avx2\n",
			"/proc/meminfo": "MemTotal:       32768000 kB\nMemAvailable:   24000000 kB\n",
		},
		stats: map[string]bool{"/dev/kfd": true},
	}
	p := ProbeWithEnv(env)
	if !p.CanRunLocalAI || p.DefaultModeID != "rocm-full" || p.ID != "amd-rocm-host" {
		t.Fatalf("expected AMD ROCm profile, got id=%q mode=%q canAI=%v", p.ID, p.DefaultModeID, p.CanRunLocalAI)
	}
}

func TestProbePureCPUAVX2(t *testing.T) {
	env := &fakeEnv{
		goos:   "linux",
		goarch: "amd64",
		cores:  8,
		files: map[string]string{
			"/proc/cpuinfo": "model name\t: AMD Ryzen 7 5700X\nflags\t\t: sse4_2 avx avx2\n",
			"/proc/meminfo": "MemTotal:       32768000 kB\nMemAvailable:   24000000 kB\n",
		},
	}

	p := ProbeWithEnv(env)
	if !p.CanRunLocalAI {
		t.Fatalf("expected canRunLocalAi=true on AVX2 CPU")
	}
	if p.HWEncoder != nil {
		t.Fatalf("expected hwEncoder=nil on pure CPU without GPU/DRI, got %+v", p.HWEncoder)
	}
	if p.DefaultModeID != "cpu-only" {
		t.Fatalf("expected default mode cpu-only, got %q", p.DefaultModeID)
	}
}

func TestProbeHybridCoralAndNVIDIA(t *testing.T) {
	env := &fakeEnv{
		goos:   "linux",
		goarch: "amd64",
		cores:  16,
		files: map[string]string{
			"/proc/cpuinfo": "model name\t: Server x86_64 CPU\nflags\t\t: sse4_2 avx avx2\n",
			"/proc/meminfo": "MemTotal:       65536000 kB\nMemAvailable:   50000000 kB\n",
		},
		globs: map[string][]string{
			"/dev/apex_*": {"/dev/apex_0", "/dev/apex_1"},
		},
		cmds: map[string]string{
			"nvidia-smi": "NVIDIA GeForce RTX 4090, 24576, 1200, 14, 42, 24.5\n",
		},
	}

	p := ProbeWithEnv(env)
	if !p.CanRunLocalAI {
		t.Fatalf("expected canRunLocalAi=true")
	}
	if p.HWEncoder == nil || p.HWEncoder.ID != "nvenc" {
		t.Fatalf("expected nvenc hwEncoder, got %+v", p.HWEncoder)
	}
	if p.DefaultModeID != "hybrid" {
		t.Fatalf("expected hybrid default mode, got %q", p.DefaultModeID)
	}
	if len(p.DetectedDevices) != 3 {
		t.Fatalf("expected 3 devices (Coral, NVIDIA, CPU), got %d", len(p.DetectedDevices))
	}
}

func TestProbeUSBCoralOverridesPreAVX2CPU(t *testing.T) {
	env := &fakeEnv{
		goos:   "linux",
		goarch: "amd64",
		cores:  4,
		files: map[string]string{
			"/proc/cpuinfo":                        "model name\t: Low-Power x86 CPU\nflags\t\t: sse4_2 aes\n",
			"/sys/bus/usb/devices/1-2/idVendor":    "18d1\n",
			"/sys/bus/usb/devices/1-2/idProduct":   "9302\n",
		},
		globs: map[string][]string{
			"/sys/bus/usb/devices/*": {"/sys/bus/usb/devices/1-2"},
		},
	}

	p := ProbeWithEnv(env)
	if !p.CanRunLocalAI {
		t.Fatalf("expected USB Coral to enable canRunLocalAi=true even on pre-AVX2 CPU")
	}
	if p.DefaultModeID != "tpu-auto" {
		t.Fatalf("expected tpu-auto mode, got %q", p.DefaultModeID)
	}
}
