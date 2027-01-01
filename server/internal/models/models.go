package models

import "strings"

type CameraCapabilities struct {
	OnvifMotion         bool `json:"onvifMotion"`
	OnvifEncoderControl bool `json:"onvifEncoderControl"`
	PTZ                 bool `json:"ptz"`
}

type CameraEncoderCaps struct {
	Probed                bool     `json:"probed"`
	Source                string   `json:"source,omitempty"`
	Resolutions           []string `json:"resolutions,omitempty"`
	Codecs                []string `json:"codecs,omitempty"`
	MaxFPS                int      `json:"maxFps,omitempty"`
	MinBitrateKbps        int      `json:"minBitrateKbps,omitempty"`
	MaxBitrateKbps        int      `json:"maxBitrateKbps,omitempty"`
	MaxQuality            int      `json:"maxQuality,omitempty"`
	BitrateControls       []string `json:"bitrateControls,omitempty"`
	Rotate90              int      `json:"rotate90,omitempty"`
	IsPortrait            bool     `json:"isPortrait,omitempty"`
	CurrentResolution     string   `json:"currentResolution,omitempty"`
	CurrentCodec          string   `json:"currentCodec,omitempty"`
	CurrentFPS            int      `json:"currentFps,omitempty"`
	CurrentGOP            int      `json:"currentGop,omitempty"`
	CurrentBitrateKbps    int      `json:"currentBitrateKbps,omitempty"`
	CurrentBitrateControl string   `json:"currentBitrateControl,omitempty"`
	CurrentQuality        int      `json:"currentQuality,omitempty"`
}

type CameraRecording struct {
	Mode           string  `json:"mode"`
	StreamTier     string  `json:"streamTier,omitempty"`
	MotionSource   string  `json:"motionSource"`
	Resolution     string  `json:"resolution"`
	Codec          string  `json:"codec"`
	FPS            int     `json:"fps"`
	BitrateMbps    float64 `json:"bitrateMbps"`
	KeyframeSec    int     `json:"keyframeSec"`
	Quality        int     `json:"quality,omitempty"`
	BitrateControl string  `json:"bitrateControl,omitempty"`
	Audio          bool    `json:"audio"`
	PreBufferSec   int     `json:"preBufferSec"`
	PostBufferSec  int     `json:"postBufferSec"`
	OnvifSynced    bool    `json:"onvifSynced"`
	PushMethod     string  `json:"pushMethod,omitempty"`
}

type LayoutPrefs struct {
	LayoutCameraSets map[string][]string `json:"layoutCameraSets"`
	UpdatedAtMs      int64               `json:"updatedAtMs"`
}

// EffectiveStreamTier resolves the active recording tier ("dual", "main", or "sub").
func EffectiveStreamTier(rec CameraRecording, hasSub bool) string {
	switch rec.StreamTier {
	case "dual":
		if hasSub {
			return "dual"
		}
		return "main"
	case "main":
		return "main"
	case "sub":
		if hasSub {
			return "sub"
		}
		return "main"
	default:
		if rec.Mode == "smart-dual" && hasSub {
			return "sub"
		}
		return "main"
	}
}

// NormalizeGridFit normalizes a camera's multi-cam display mode to "stretch", "fit", or "crop".
func NormalizeGridFit(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "fit":
		return "fit"
	case "crop":
		return "crop"
	default:
		return "stretch"
	}
}

// LiveControls describes hardware support. The recorder authorizes each action separately.
type LiveControls struct {
	Talk  bool `json:"talk"`
	Light bool `json:"light"`
	Siren bool `json:"siren"`
}

type Camera struct {
	ID              string             `json:"id"`
	Name            string             `json:"name"`
	Location        string             `json:"location"`
	MainURL         string             `json:"mainUrl"`
	SubURL          string             `json:"subUrl"`
	Brand           string             `json:"brand"`
	Model           string             `json:"model"`
	IP              string             `json:"ip"`
	MACAddress      string             `json:"macAddress"`
	Username        string             `json:"username,omitempty"`
	Password        string             `json:"password,omitempty"`
	OnvifPort       int                `json:"onvifPort,omitempty"`
	Capabilities    CameraCapabilities `json:"capabilities"`
	Controls        *LiveControls      `json:"controls,omitempty"`
	Recording       CameraRecording    `json:"recording"`
	CreatedAt       string             `json:"createdAt"`
	Status          string             `json:"status"`
	RecordingActive bool               `json:"recordingActive"`
	Resolution      string             `json:"resolution"`
	Codec           string             `json:"codec"`
	FPS             int                `json:"fps"`
	AudioEnabled    bool               `json:"audioEnabled"`
	SnapshotURL     string             `json:"snapshotUrl"`
	GridFit         string             `json:"gridFit"`
	EncoderCaps     *CameraEncoderCaps `json:"encoderCaps,omitempty"`
}

type Segment struct {
	ID        string `json:"id"`
	CameraID  string `json:"cameraId"`
	DateISO   string `json:"dateIso"`
	StartMS   int64  `json:"startMs"`
	EndMS     int64  `json:"endMs"`
	FilePath  string `json:"filePath"`
	SizeBytes int64  `json:"sizeBytes"`
	Codec     string `json:"codec"`
	Tier      string `json:"tier"`
}

type BoundingBox struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type Event struct {
	ID            string       `json:"id"`
	CameraID      string       `json:"cameraId"`
	CameraName    string       `json:"cameraName,omitempty"`
	DateISO       string       `json:"dateIso"`
	StartMS       int64        `json:"startMs"`
	EndMS         int64        `json:"endMs"`
	StartSec      int          `json:"startSec"`
	DurationSec   int          `json:"durationSec"`
	Category      string       `json:"category"`
	Title         string       `json:"title"`
	Summary       string       `json:"summary"`
	Confidence    float64      `json:"confidence"`
	Box           *BoundingBox `json:"box,omitempty"`
	ThumbnailPath string       `json:"-"`
	Thumbnail     string       `json:"thumbnail"`
	PersonID      string       `json:"personId,omitempty"`
	PersonName    string       `json:"personName,omitempty"`
	PersonAvatar  string       `json:"personAvatar,omitempty"`
	Tags          []string     `json:"tags"`
	TimeStr       string       `json:"timeStr"`
	EndTimeStr    string       `json:"endTimeStr"`
	Unreviewed    bool         `json:"unreviewed"`
	Bookmarked    bool         `json:"bookmarked"`
	Provider      string       `json:"provider,omitempty"`
}

type Person struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	ShortName          string    `json:"shortName"`
	Role               string    `json:"role"`
	AvatarPath         string    `json:"-"`
	Avatar             string    `json:"avatar"`
	Embedding          []float64 `json:"-"`
	EmbeddingCount     int       `json:"embeddingCount"`
	Muted              bool      `json:"muted"`
	MuteAlertsWhenHome bool      `json:"muteAlertsWhenHome"`
	BlurExports        bool      `json:"blurExports"`
	AutoBlurInExports  bool      `json:"autoBlurInExports"`
	SightingsCount     int       `json:"sightingsCount"`
	LastSeen           string    `json:"lastSeen"`
	LastCameraID       string    `json:"lastCameraId,omitempty"`
	LastCameraName     string    `json:"lastCameraName,omitempty"`
	RecentEventIDs     []string  `json:"recentEventIds"`
}

type ExportRecord struct {
	ID          string `json:"id"`
	CameraID    string `json:"cameraId"`
	Filename    string `json:"filename"`
	FilePath    string `json:"savedPath"`
	SizeBytes   int64  `json:"sizeBytes"`
	FromMS      int64  `json:"fromMs"`
	ToMS        int64  `json:"toMs"`
	DurationSec int    `json:"durationSec"`
	DownloadURL string `json:"downloadUrl"`
	FromTimeStr string `json:"fromTimeStr"`
	ToTimeStr   string `json:"toTimeStr"`
	CreatedAt   string `json:"createdAt"`
}

type StorageSettings struct {
	RecordingDirectory      string `json:"recordingDirectory"`
	ExportDirectory         string `json:"exportDirectory"`
	SegmentMinutes          int    `json:"segmentMinutes"`
	RetentionDaysContinuous int    `json:"retentionDaysContinuous"`
	RetentionDaysSmartEvent int    `json:"retentionDaysSmartEvent"`
	RetentionDaysBookmarked int    `json:"retentionDaysBookmarked"`
	FreeSpaceReservePct     int    `json:"freeSpaceReservePct"`
}

type ComputeSettings struct {
	ActiveModeID  string            `json:"activeModeId"`
	CustomRouting map[string]string `json:"customRouting,omitempty"`
}

type HWEncoder struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Device string `json:"device,omitempty"`
}

type DetectedDevice struct {
	ID             string   `json:"id"`
	Kind           string   `json:"kind"`
	Name           string   `json:"name"`
	ShortName      string   `json:"shortName"`
	Vendor         string   `json:"vendor"`
	Runtime        string   `json:"runtime"`
	Spec           string   `json:"spec"`
	DevicePath     string   `json:"devicePath,omitempty"`
	UtilizationPct float64  `json:"utilizationPct"`
	TempC          float64  `json:"tempC,omitempty"`
	PowerW         float64  `json:"powerW,omitempty"`
	MemoryLabel    string   `json:"memoryLabel"`
	MemoryUsedPct  float64  `json:"memoryUsedPct"`
	Capabilities   []string `json:"capabilities"`
	LoadedModels   []string `json:"loadedModels"`
	Note           string   `json:"note"`
}

type ComputeMode struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	ShortName      string            `json:"shortName"`
	Badge          string            `json:"badge"`
	PowerEstimateW float64           `json:"powerEstimateW"`
	Summary        string            `json:"summary"`
	Routing        map[string]string `json:"routing"`
}

type HardwareProfile struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	ShortName        string            `json:"shortName"`
	HostSummary      string            `json:"hostSummary"`
	OSProbe          string            `json:"osProbe"`
	Arch             string            `json:"arch"`
	CPUModel         string            `json:"cpuModel"`
	CPUCores         int               `json:"cpuCores"`
	CPUFlags         []string          `json:"cpuFlags"`
	MemoryTotalMB    int64             `json:"memoryTotalMb"`
	MemoryAvailMB    int64             `json:"memoryAvailMb"`
	ProbeLatencyMs   int64             `json:"probeLatencyMs"`
	LastScanned      string            `json:"lastScanned"`
	DefaultModeID    string            `json:"defaultModeId"`
	ActiveModeID     string            `json:"activeModeId"`
	CustomRouting    map[string]string `json:"customRouting,omitempty"`
	HWEncoder        *HWEncoder        `json:"hwEncoder"`
	CanRunLocalAI    bool              `json:"canRunLocalAi"`
	DetectedDevices  []DetectedDevice  `json:"detectedDevices"`
	AvailableModes   []ComputeMode     `json:"availableModes"`
	AIWorkerReady    bool              `json:"aiWorkerReady"`
	AIWorkerProvider string            `json:"aiWorkerProvider,omitempty"`
}

// DefaultCameraRecording returns safe hardware-aware recording defaults.
func DefaultCameraRecording(canRunLocalAI bool, caps CameraCapabilities) CameraRecording {
	mode, motion := "continuous", "continuous-only"
	if canRunLocalAI {
		mode = "smart-dual"
		if caps.OnvifMotion {
			motion = "camera-native-ai"
		} else {
			motion = "sauron-motion"
		}
	} else if caps.OnvifMotion {
		mode, motion = "smart-dual", "camera-native"
	}
	return CameraRecording{
		Mode: mode, StreamTier: "dual", MotionSource: motion,
		Resolution: "1920x1080", Codec: "H.264", FPS: 25, BitrateMbps: 4.0,
		KeyframeSec: 2, Quality: 6, BitrateControl: "VBR", Audio: true,
		PreBufferSec: 10, PostBufferSec: 15,
	}
}
