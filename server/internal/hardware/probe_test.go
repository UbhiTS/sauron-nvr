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

func TestProbeLowPowerCeleronN3160(t *testing.T) {
	// Pre-AVX2 Celeron N3160 NAS profile (aes sse4_1 sse4_2, NO AVX/AVX2),
	// 3.84 GB RAM, /dev/dri/renderD128 Intel VAAPI present, NO Coral/NVIDIA/Hailo.
	env := &fakeEnv{
		goos:   "linux",
		goarch: "amd64",
		cores:  4,
		files: map[string]string{
			"/proc/cpuinfo":                            "model name\t: Intel(R) Celeron(R) CPU  N3160  @ 1.60GHz\nflags\t\t: fpu vme de pse tsc msr pae mce cx8 apic sep mtrr pge mca cmov pat pse36 clflush dts acpi mmx fxsr sse sse2 ss ht tm pbe syscall nx rdtscp lm constant_tsc arch_perfmon pebs bts rep_good nopl xtopology tsc_reliable nonstop_tsc cpuid tsc_known_freq pni pclmulqdq dtes64 ds_cpl vmx est tm2 ssse3 cx16 xtpr pdcm sse4_1 sse4_2 movbe popcnt tsc_deadline_timer aes rdrand lahf_lm 3dnowprefetch epb pti ibrs ibpb stibp tpr_shadow flexpriority ept vpid tsc_adjust smep erms dtherm ida arat\n",
			"/proc/meminfo":                            "MemTotal:        3932160 kB\nMemAvailable:    2201600 kB\n",
			"/sys/class/drm/renderD128/device/vendor":  "0x8086\n",
		},
		globs: map[string][]string{
			"/dev/dri/renderD*": {"/dev/dri/renderD128"},
		},
	}

	p := ProbeWithEnv(env)
	if p.CanRunLocalAI {
		t.Fatalf("expected canRunLocalAi=false on pre-AVX2 Celeron N3160, got true")
	}
	if p.HWEncoder == nil || p.HWEncoder.ID != "vaapi" {
		t.Fatalf("expected Intel VAAPI hwEncoder, got %+v", p.HWEncoder)
	}
	if len(p.AvailableModes) != 1 || p.AvailableModes[0].ID != "recorder-only" {
		t.Fatalf("expected ONLY recorder-only mode on pre-AVX2 NAS, got %+v", p.AvailableModes)
	}
	if !strings.Contains(p.CPUModel, "N3160") {
		t.Fatalf("expected real CPU model N3160, got %q", p.CPUModel)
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
			"/proc/cpuinfo": "model name\t: Intel(R) Xeon(R) CPU E5-2690 v4\nflags\t\t: sse4_2 avx avx2\n",
			"/proc/meminfo": "MemTotal:       65536000 kB\nMemAvailable:   50000000 kB\n",
		},
		globs: map[string][]string{
			"/dev/apex_*": {"/dev/apex_0", "/dev/apex_1"},
		},
		cmds: map[string]string{
			"nvidia-smi": "NVIDIA TITAN RTX, 24576, 1200, 14, 42, 24.5\n",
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
			"/proc/cpuinfo":                        "model name\t: Intel Celeron N3160\nflags\t\t: sse4_2 aes\n",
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
