package hardware

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"sauron-nvr/internal/models"
)

type Env interface {
	GOOS() string
	GOARCH() string
	NumCPU() int
	ReadFile(path string) ([]byte, error)
	Glob(pattern string) ([]string, error)
	Stat(path string) bool
	RunCmd(ctx context.Context, name string, args ...string) ([]byte, error)
}

type realEnv struct{}

func (realEnv) GOOS() string                      { return runtime.GOOS }
func (realEnv) GOARCH() string                    { return runtime.GOARCH }
func (realEnv) NumCPU() int                       { return runtime.NumCPU() }
func (realEnv) ReadFile(p string) ([]byte, error) { return os.ReadFile(p) }
func (realEnv) Glob(p string) ([]string, error)   { return filepath.Glob(p) }
func (realEnv) Stat(p string) bool                { _, err := os.Stat(p); return err == nil }
func (realEnv) RunCmd(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

var (
	allAICaps    = []string{"videoDecode", "primaryDetection", "faceRecognition", "semanticVlm"}
	visionAICaps = []string{"primaryDetection", "faceRecognition"}
)

func Probe() *models.HardwareProfile { return ProbeWithEnv(realEnv{}) }

func ProbeWithEnv(env Env) *models.HardwareProfile {
	start := time.Now()
	goos, goarch, cores := env.GOOS(), env.GOARCH(), env.NumCPU()
	cpuModel, cpuFlags := probeCPU(env, goos, goarch)
	memTotalMB, memAvailMB := probeMem(env, goos)
	hasAVX2 := slices.Contains(cpuFlags, "avx2")
	hasAVX512 := slices.Contains(cpuFlags, "avx512f")
	hasVNNI := slices.Contains(cpuFlags, "avx512_vnni") || slices.Contains(cpuFlags, "avx_vnni")
	hasNEON := slices.Contains(cpuFlags, "asimd") || slices.Contains(cpuFlags, "neon")

	var devices []models.DetectedDevice
	var hwEnc *models.HWEncoder
	var osParts = []string{goos + " " + goarch, ""}

	coralCount, coralPaths := probeCoral(env)
	hasCoral := coralCount > 0
	if hasCoral {
		name, short := "Google Coral Edge TPU", "Coral Edge TPU"
		if coralCount >= 2 {
			name, short = "Google Coral Dual Edge TPU", "Dual Edge TPU"
		}
		devices = append(devices, models.DetectedDevice{
			ID: "edge-tpu", Kind: "tpu", Name: name, ShortName: short, Vendor: "Google Coral",
			Runtime: "ai-edge-litert + libedgetpu.so.1", DevicePath: strings.Join(coralPaths, ", "),
			Spec: fmt.Sprintf("%d× Edge TPU • %.1f TOPS INT8 • ~%.1f W", coralCount, float64(coralCount)*4, float64(coralCount)*1.8),
			PowerW: float64(coralCount) * 1.8, MemoryLabel: fmt.Sprintf("On-Chip SRAM: %d MB", coralCount*8),
			Capabilities: visionAICaps, LoadedModels: []string{"YOLO26n-INT8 (Edge TPU)", "MobileFaceNet-INT8"},
			Note: "Ultra-low-wattage 24/7 local object & face detection.",
		})
		osParts = append(osParts, fmt.Sprintf("%d× Coral TPU", coralCount))
	}

	hailoPaths, _ := env.Glob("/dev/hailo*")
	hasHailo := len(hailoPaths) > 0
	if hasHailo {
		devices = append(devices, models.DetectedDevice{
			ID: "hailo-npu", Kind: "npu", Name: "Hailo AI Accelerator NPU", ShortName: "Hailo NPU", Vendor: "Hailo",
			Runtime: "HailoRT", Spec: fmt.Sprintf("%d× Hailo PCIe Device (%s)", len(hailoPaths), strings.Join(hailoPaths, ", ")),
			DevicePath: strings.Join(hailoPaths, ", "), PowerW: 4.5, MemoryLabel: "Dedicated NPU SRAM",
			Capabilities: visionAICaps, LoadedModels: []string{"YOLO26n HEF"},
			Note: "Low-power PCIe NPU detected for continuous local vision.",
		})
		osParts = append(osParts, "Hailo NPU")
	}

	nv := probeNVIDIA(env)
	if nv.Found {
		hwEnc = &models.HWEncoder{ID: "nvenc", Label: "NVIDIA NVENC", Device: "/dev/nvidia0"}
		memLabel, memPct := "NVIDIA CUDA VRAM", 0.0
		if nv.MemTotalMB > 0 {
			memLabel = fmt.Sprintf("VRAM: %.1f / %.1f GB", float64(nv.MemUsedMB)/1024, float64(nv.MemTotalMB)/1024)
			memPct = float64(nv.MemUsedMB) / float64(nv.MemTotalMB) * 100
		}
		if nv.Name == "" {
			nv.Name = "NVIDIA CUDA GPU"
		}
		devices = append(devices, models.DetectedDevice{
			ID: "nvidia-gpu", Kind: "gpu", Name: nv.Name, ShortName: shortGPUName(nv.Name), Vendor: "NVIDIA",
			Runtime: "CUDA / TensorRT / ONNX CUDA EP + NVDEC/NVENC", Spec: nv.Name + " • Hardware NVDEC/NVENC",
			DevicePath: "/dev/nvidia0", UtilizationPct: nv.UtilPct, TempC: nv.TempC, PowerW: nv.PowerW,
			MemoryLabel: memLabel, MemoryUsedPct: memPct, Capabilities: allAICaps,
			LoadedModels: []string{"YOLO26 TensorRT", "Local Face Embeddings"}, Note: "Hardware NVDEC/NVENC + CUDA local AI acceleration.",
		})
		osParts = append(osParts, nv.Name)
	}

	dri := probeDRI(env)
	hasIntelIGPU, hasAMDGPU := dri.Found && dri.Vendor == "Intel", dri.Found && dri.Vendor == "AMD"
	if dri.Found {
		dev, encLbl := buildDRIDevice(dri, hasAVX2)
		if hwEnc == nil {
			hwEnc = &models.HWEncoder{ID: "vaapi", Label: encLbl, Device: dri.RenderNode}
		}
		devices = append(devices, dev)
		osParts = append(osParts, fmt.Sprintf("%s (%s VAAPI)", dri.RenderNode, dri.Vendor))
	}

	isApple := goos == "darwin" && goarch == "arm64"
	if isApple {
		if hwEnc == nil {
			hwEnc = &models.HWEncoder{ID: "videotoolbox", Label: "Apple VideoToolbox"}
		}
		devices = append(devices, models.DetectedDevice{
			ID: "apple-ane", Kind: "ane", Name: "Apple Neural Engine + Metal GPU", ShortName: "Apple ANE / Metal",
			Vendor: "Apple", Runtime: "CoreML / VideoToolbox", Spec: "Unified Memory • Hardware Media Engine",
			PowerW: 12, MemoryLabel: formatMemLabel(memTotalMB, memAvailMB), Capabilities: allAICaps,
			LoadedModels: []string{"YOLO26n CoreML", "VideoToolbox HW Decode"}, Note: "Apple Silicon unified memory + hardware VideoToolbox detected.",
		})
	}

	cpuAI := (goarch == "amd64" && (hasAVX2 || hasAVX512 || hasVNNI)) || (goarch == "arm64" && (hasNEON || isApple))
	canAI := hasCoral || nv.Found || hasHailo || isApple || (hasIntelIGPU && hasAVX2) || cpuAI
	if cpuModel == "" {
		cpuModel = fmt.Sprintf("Host %d-Core %s CPU", cores, goarch)
	}
	simd := formatSIMD(hasAVX512, hasVNNI, hasAVX2, hasNEON)
	osParts[1] = fmt.Sprintf("%d-Core %s", cores, simd)
	if len(osParts) == 2 && !isApple {
		osParts = append(osParts, "No GPU/NPU Accelerators")
	}
	devices = append(devices, buildCPUDevice(cpuModel, goarch, cores, simd, memTotalMB, memAvailMB, canAI))

	modes, defMode, pID, pName, pShort, summary := buildModes(canAI, hasCoral, nv.Found, hasHailo, hasIntelIGPU && hasAVX2, hasAMDGPU, isApple, cores, simd, hwEnc)
	return &models.HardwareProfile{
		ID: pID, Name: pName, ShortName: pShort, HostSummary: summary, OSProbe: strings.Join(osParts, " • "),
		Arch: goarch, CPUModel: cpuModel, CPUCores: cores, CPUFlags: cpuFlags, MemoryTotalMB: memTotalMB, MemoryAvailMB: memAvailMB,
		ProbeLatencyMs: time.Since(start).Milliseconds(), LastScanned: time.Now().UTC().Format(time.RFC3339),
		DefaultModeID: defMode, ActiveModeID: defMode, HWEncoder: hwEnc, CanRunLocalAI: canAI,
		DetectedDevices: devices, AvailableModes: modes,
	}
}

func buildDRIDevice(dri driProbe, hasAVX2 bool) (models.DetectedDevice, string) {
	dev := models.DetectedDevice{
		ID: "vaapi-gpu", Kind: "igpu", Name: fmt.Sprintf("DRM Render Device (%s)", dri.Vendor), ShortName: "DRM VAAPI",
		Vendor: dri.Vendor, Runtime: "VAAPI", Spec: dri.RenderNode + " • Hardware H.264/HEVC Media Engine",
		DevicePath: dri.RenderNode, MemoryLabel: "Shared Memory", Capabilities: []string{"videoDecode"},
		LoadedModels: []string{"VAAPI Hardware Media Engine"}, Note: "Hardware render node detected.",
	}
	encLbl := "Linux VAAPI (" + dri.Vendor + ")"
	switch dri.Vendor {
	case "Intel":
		dev.ID, dev.Name, dev.ShortName, dev.PowerW, dev.MemoryLabel = "intel-igpu", "Intel Integrated Graphics (QuickSync / VAAPI)", "Intel iGPU", 8, "Shared System Memory"
		dev.Runtime, dev.LoadedModels, dev.Note, encLbl = "VAAPI / QuickSync", []string{"VAAPI / QuickSync Hardware Decode & Encode"}, "Hardware VAAPI / QuickSync media engine detected.", "Intel QuickSync / VAAPI"
		if hasAVX2 {
			dev.Capabilities, dev.Runtime = allAICaps, "VAAPI / QuickSync + OpenVINO GPU EP"
			dev.LoadedModels = []string{"OpenVINO GPU EP (YOLO26n-INT8)", "VAAPI / QuickSync Decode"}
			dev.Note = "Hardware QuickSync decode + OpenVINO iGPU local AI acceleration."
		}
	case "AMD":
		dev.ID, dev.Name, dev.ShortName, dev.PowerW, dev.MemoryLabel = "amd-gpu", "AMD Radeon Graphics (VAAPI)", "AMD GPU", 10, "Shared / Dedicated VRAM"
		dev.Runtime, dev.LoadedModels, dev.Note, encLbl = "Mesa VAAPI", []string{"VAAPI Hardware Video Engine"}, "Hardware VAAPI video decode/encode available.", "AMD VAAPI"
	}
	return dev, encLbl
}

func buildCPUDevice(cpuModel, goarch string, cores int, simd string, memTotalMB, memAvailMB int64, canAI bool) models.DetectedDevice {
	dev := models.DetectedDevice{
		ID: "cpu", Kind: "cpu", Name: cpuModel, ShortName: "Host CPU", Vendor: detectCPUVendor(cpuModel, goarch),
		Runtime: "ONNX Runtime INT8", Spec: fmt.Sprintf("%d Cores • %s • Zero-Decode -c copy", cores, simd),
		PowerW: 18, MemoryLabel: formatMemLabel(memTotalMB, memAvailMB), Capabilities: allAICaps,
		LoadedModels: []string{"go2rtc Zero-Transcode Router", "YOLO26n-INT8 (Motion-Gated)"},
		Note:         "Zero-decode -c copy recording (~0.4% CPU/cam) + motion-gated INT8 CPU inference.",
	}
	if memTotalMB > 0 && memAvailMB >= 0 {
		dev.MemoryUsedPct = float64(int(float64(memTotalMB-memAvailMB)/float64(memTotalMB)*1000+0.5)) / 10
	}
	if !canAI {
		dev.ID, dev.ShortName, dev.PowerW = "low-power-cpu", "Low-Power CPU", 6.5
		dev.Runtime, dev.Capabilities = "go2rtc / FFmpeg Stream Copy (-c copy)", []string{"videoRecord"}
		dev.LoadedModels = []string{"go2rtc Zero-Transcode Stream Router", "ONVIF PullPoint Camera-Native Event Listener"}
		dev.Note = "No AVX2 SIMD or AI accelerator detected. Runs lossless -c copy recording and camera-native ONVIF motion with minimal CPU."
	}
	return dev
}

func makeMode(id, name, short, badge string, w float64, summary, dec, det, face, vlm string) models.ComputeMode {
	return models.ComputeMode{
		ID: id, Name: name, ShortName: short, Badge: badge, PowerEstimateW: w, Summary: summary,
		Routing: map[string]string{"videoDecode": dec, "primaryDetection": det, "faceRecognition": face, "semanticVlm": vlm},
	}
}

func buildModes(canAI, hasCoral, hasNV, hasHailo, hasIntelAI, hasAMD, isApple bool, cores int, simd string, hwEnc *models.HWEncoder) (modes []models.ComputeMode, def, pID, pName, short, summary string) {
	if !canAI {
		dec := "low-power-cpu"
		if hwEnc != nil && hwEnc.ID == "vaapi" {
			dec = "intel-igpu"
			if hasAMD {
				dec = "amd-gpu"
			}
		}
		return []models.ComputeMode{makeMode("recorder-only", "Zero-Transcode Recorder Only", "Recorder Only", "Camera-Native Only", 6.5, "Zero local AI. Records streams losslessly (-c copy) with camera-native ONVIF motion.", dec, "none", "none", "none")},
			"recorder-only", "low-power-nas", "Low-Power NAS (No Local AI)", "Low-Power NAS (Camera Native)",
			fmt.Sprintf("Low-Power Host (%d-Core, %s) • Zero-Transcode Recorder & Camera-Native ONVIF", cores, simd)
	}
	type profileSpec struct {
		match                       bool
		pID, pName, short, def, sum string
		modes                       []models.ComputeMode
	}
	coralDec := "cpu"
	if hasIntelAI {
		coralDec = "intel-igpu"
	}
	for _, ps := range []profileSpec{
		{hasCoral && hasNV, "gpu-tpu-host", "NVIDIA GPU + Coral Edge TPU", "GPU + Edge TPU", "hybrid", "Accelerator Host • NVIDIA CUDA GPU + Google Coral Edge TPU Detected", []models.ComputeMode{
			makeMode("hybrid", "Hybrid (Coral Edge TPU + NVIDIA GPU)", "Hybrid (TPU + GPU)", "Recommended", 36.5, "Coral Edge TPU runs 24/7 detection while NVIDIA GPU handles NVDEC and face/VLM.", "nvidia-gpu", "edge-tpu", "nvidia-gpu", "nvidia-gpu"),
			makeMode("gpu-full", "NVIDIA GPU Full Local AI", "NVIDIA GPU Full", "Max Accuracy", 110, "All vision, decode, and recognition stages run on NVIDIA GPU.", "nvidia-gpu", "nvidia-gpu", "nvidia-gpu", "nvidia-gpu"),
			makeMode("tpu-low-power", "Coral Edge TPU Low-Power", "Edge TPU Only", "Low Wattage", 12, "Keeps discrete GPU parked; Coral Edge TPU handles detection & face embeddings.", "cpu", "edge-tpu", "edge-tpu", "cpu"),
		}},
		{hasNV, "nvidia-host", "NVIDIA GPU Host", "NVIDIA GPU", "gpu-full", "NVIDIA CUDA / NVENC Accelerator Detected", []models.ComputeMode{
			makeMode("gpu-full", "NVIDIA GPU Local AI (NVDEC + CUDA)", "NVIDIA GPU", "Recommended", 85, "NVIDIA GPU handles hardware NVDEC decode, object detection, and face embeddings.", "nvidia-gpu", "nvidia-gpu", "nvidia-gpu", "nvidia-gpu"),
		}},
		{hasCoral, "coral-host", "Google Coral Edge TPU Host", "Coral Edge TPU", "tpu-auto", "Google Coral Edge TPU Detected • Ultra-Low-Power Local AI", []models.ComputeMode{
			makeMode("tpu-auto", "Coral Edge TPU Local AI", "Coral Edge TPU", "Recommended", 11.5, "Google Coral Edge TPU handles continuous INT8 detection at ~3 W.", coralDec, "edge-tpu", "edge-tpu", "cpu"),
		}},
		{hasHailo, "hailo-host", "Hailo NPU Host", "Hailo NPU", "hailo-auto", "Hailo NPU Accelerator Detected", []models.ComputeMode{
			makeMode("hailo-auto", "Hailo NPU Local AI", "Hailo NPU", "Recommended", 14, "Hailo PCIe NPU runs continuous low-power object & face detection.", "cpu", "hailo-npu", "hailo-npu", "cpu"),
		}},
		{isApple, "apple-silicon", "Apple Silicon", "Apple Silicon", "apple-auto", "Apple Silicon Unified Memory + VideoToolbox + ANE Detected", []models.ComputeMode{
			makeMode("apple-auto", "Apple Silicon (Neural Engine + VideoToolbox)", "Apple Silicon", "Recommended", 16, "VideoToolbox decodes streams while CoreML / ANE runs local AI.", "apple-ane", "apple-ane", "apple-ane", "apple-ane"),
		}},
		{hasIntelAI, "igpu-host", "Intel iGPU + CPU", "Intel iGPU + CPU", "igpu-auto", "Intel QuickSync VAAPI + OpenVINO iGPU Detected", []models.ComputeMode{
			makeMode("igpu-auto", "Auto (Intel QuickSync / OpenVINO + CPU)", "Intel iGPU + CPU", "Recommended", 18, "Intel QuickSync decodes sub-streams while OpenVINO GPU EP runs local detection.", "intel-igpu", "intel-igpu", "intel-igpu", "intel-igpu"),
		}},
	} {
		if ps.match {
			modes, def, pID, pName, short, summary = ps.modes, ps.def, ps.pID, ps.pName, ps.short, ps.sum
			break
		}
	}
	cpuBadge := "Auto-Selected"
	if len(modes) > 0 {
		cpuBadge = "Fallback"
	}
	modes = append(modes,
		makeMode("cpu-only", "Pure CPU (Zero Accelerator)", "Pure CPU", cpuBadge, 20, "Local motion-gated INT8 inference on host CPU with zero-decode -c copy recording.", "cpu", "cpu", "cpu", "cpu"),
		makeMode("recorder-only", "Zero-Transcode Recorder Only", "Recorder Only", "Ultra-Low CPU", 6.5, "Disables local AI; uses zero-copy recording + camera-native ONVIF motion triggers only.", "cpu", "none", "none", "none"),
	)
	if pID == "" {
		pID, pName, short, def = "cpu-only", "CPU Only", "Pure CPU Host", "cpu-only"
		summary = fmt.Sprintf("Multi-Core CPU Host (%d Cores • %s) • No GPU/NPU Detected", cores, simd)
	}
	return
}

func probeCPU(env Env, goos, goarch string) (string, []string) {
	if goos == "linux" {
		if data, err := env.ReadFile("/proc/cpuinfo"); err == nil {
			var model string
			flagSet := map[string]bool{}
			for sc := bufio.NewScanner(bytes.NewReader(data)); sc.Scan(); {
				k, v, ok := strings.Cut(sc.Text(), ":")
				if !ok {
					continue
				}
				k, v = strings.TrimSpace(strings.ToLower(k)), strings.TrimSpace(v)
				if (k == "model name" || k == "hardware" || k == "processor") && model == "" && v != "0" {
					model = v
				}
				if k == "flags" || k == "features" {
					for _, fl := range strings.Fields(strings.ToLower(v)) {
						flagSet[fl] = true
					}
				}
			}
			var flags []string
			for _, f := range []string{"sse4_2", "avx", "avx2", "avx512f", "avx512_vnni", "avx_vnni", "asimd", "neon"} {
				if flagSet[f] {
					flags = append(flags, f)
				}
			}
			return model, flags
		}
	}
	var model string
	if goos == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, _ := env.RunCmd(ctx, "sysctl", "-n", "machdep.cpu.brand_string")
		model = strings.TrimSpace(string(out))
		if model == "" {
			model = "Apple Silicon / macOS CPU"
		}
	} else {
		model = os.Getenv("PROCESSOR_IDENTIFIER")
		if model == "" {
			model = fmt.Sprintf("%s %s CPU", goos, goarch)
		}
	}
	if goarch == "arm64" {
		return model, []string{"asimd", "neon"}
	}
	if goarch == "amd64" {
		return model, []string{"avx2"}
	}
	return model, nil
}

func probeMem(env Env, goos string) (totalMB, availMB int64) {
	if goos != "linux" {
		return 0, 0
	}
	data, err := env.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	for sc := bufio.NewScanner(bytes.NewReader(data)); sc.Scan(); {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		if kb, err := strconv.ParseInt(f[1], 10, 64); err == nil {
			if f[0] == "MemTotal:" {
				totalMB = kb / 1024
			} else if f[0] == "MemAvailable:" {
				availMB = kb / 1024
			}
		}
	}
	return
}

func probeCoral(env Env) (int, []string) {
	found, _ := env.Glob("/dev/apex_*")
	if dirs, err := env.Glob("/sys/bus/usb/devices/*"); err == nil {
		for _, d := range dirs {
			v, e1 := env.ReadFile(filepath.Join(d, "idVendor"))
			p, e2 := env.ReadFile(filepath.Join(d, "idProduct"))
			if e1 == nil && e2 == nil {
				if vp := strings.ToLower(strings.TrimSpace(string(v)) + ":" + strings.TrimSpace(string(p))); vp == "1a6e:089a" || vp == "18d1:9302" {
					found = append(found, "usb:"+filepath.Base(d))
				}
			}
		}
	}
	return len(found), found
}

type nvidiaProbe struct {
	Found                  bool
	Name                   string
	MemTotalMB, MemUsedMB  int64
	UtilPct, TempC, PowerW float64
}

func probeNVIDIA(env Env) nvidiaProbe {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if out, err := env.RunCmd(ctx, "nvidia-smi", "--query-gpu=name,memory.total,memory.used,utilization.gpu,temperature.gpu,power.draw", "--format=csv,noheader,nounits"); err == nil && len(bytes.TrimSpace(out)) > 0 {
		line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		parts := strings.Split(line, ",")
		get := func(i int) string {
			if i < len(parts) {
				return strings.TrimSpace(parts[i])
			}
			return ""
		}
		res := nvidiaProbe{Found: true, Name: get(0)}
		res.MemTotalMB, _ = strconv.ParseInt(get(1), 10, 64)
		res.MemUsedMB, _ = strconv.ParseInt(get(2), 10, 64)
		res.UtilPct, _ = strconv.ParseFloat(get(3), 64)
		res.TempC, _ = strconv.ParseFloat(get(4), 64)
		res.PowerW, _ = strconv.ParseFloat(get(5), 64)
		return res
	}
	if env.Stat("/dev/nvidia0") {
		return nvidiaProbe{Found: true, Name: "NVIDIA GPU (/dev/nvidia0)"}
	}
	return nvidiaProbe{}
}

type driProbe struct {
	Found              bool
	RenderNode, Vendor string
}

func probeDRI(env Env) driProbe {
	nodes, err := env.Glob("/dev/dri/renderD*")
	if err != nil || len(nodes) == 0 {
		return driProbe{}
	}
	vendor := "Unknown"
	vb, err := env.ReadFile("/sys/class/drm/" + filepath.Base(nodes[0]) + "/device/vendor")
	if err != nil {
		vb, err = env.ReadFile("/sys/class/drm/card0/device/vendor")
	}
	if err == nil {
		switch strings.ToLower(strings.TrimSpace(string(vb))) {
		case "0x8086":
			vendor = "Intel"
		case "0x1002", "0x1022":
			vendor = "AMD"
		case "0x10de":
			return driProbe{}
		}
	}
	return driProbe{Found: true, RenderNode: nodes[0], Vendor: vendor}
}

func formatSIMD(avx512, vnni, avx2, neon bool) string {
	var p []string
	if avx512 {
		p = append(p, "AVX-512")
	}
	if vnni {
		p = append(p, "VNNI")
	}
	if avx2 && !avx512 {
		p = append(p, "AVX2")
	}
	if neon {
		p = append(p, "ARM NEON")
	}
	if len(p) == 0 {
		return "No AVX2 SIMD"
	}
	return strings.Join(p, " / ")
}

func detectCPUVendor(model, arch string) string {
	switch m := strings.ToLower(model); {
	case strings.Contains(m, "intel"):
		return "Intel"
	case strings.Contains(m, "amd"):
		return "AMD"
	case strings.Contains(m, "apple"):
		return "Apple"
	default:
		return arch
	}
}

func shortGPUName(name string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(name, "NVIDIA "), "GeForce ")
	if r := []rune(s); len(r) > 22 {
		return string(r[:22])
	}
	return s
}

func formatMemLabel(totalMB, availMB int64) string {
	if totalMB <= 0 {
		return "System RAM"
	}
	return fmt.Sprintf("System RAM: %.1f / %.1f GB", max(0.0, float64(totalMB-availMB)/1024), float64(totalMB)/1024)
}
