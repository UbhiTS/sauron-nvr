package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	ListenAddr, ConfigDir, DataDir, DBPath, RecordingDir, ExportDir, ThumbsDir, WebDir, TVDir string
	Go2RTCBin, Go2RTCAPIURL, Go2RTCRTSPAddr, Go2RTCAPIListen, Go2RTCRTSPListen, Go2RTCConfig, Go2RTCCustom string
	Go2RTCWebRTC, SegmentMinutes                                                                          int
	FFmpegBin, FFprobeBin, AIWorkerURL                                                                    string
	DisableGo2RTC, DisableRec, HAEnabled, Go2RTCAllowExec                                                 bool
}

func Load() *Config {
	dataDir, configDir := envStr("SAURON_DATA_DIR", "/data"), envStr("SAURON_CONFIG_DIR", "/config")
	segMin := envInt("SAURON_SEGMENT_MINUTES", 5)
	if segMin < 1 || segMin > 60 {
		segMin = 5
	}
	haEnabled := envBool("SAURON_HA_ENABLED", true)
	defaultRTSPListen := "127.0.0.1:8554"
	if haEnabled {
		// Raw go2rtc API stays strictly loopback-only; RTSP :8554 is exposed on LAN for HA Generic Cameras.
		defaultRTSPListen = ":8554"
	}
	return &Config{
		ListenAddr:       envStr("SAURON_LISTEN_ADDR", ":"+envStr("SAURON_PORT", "8090")),
		ConfigDir:        configDir,
		DataDir:          dataDir,
		DBPath:           envStr("SAURON_DB_PATH", filepath.Join(dataDir, "db", "sauron.db")),
		RecordingDir:     envStr("SAURON_RECORDING_DIR", filepath.Join(dataDir, "recordings")),
		ExportDir:        envStr("SAURON_EXPORT_DIR", filepath.Join(dataDir, "saved")),
		ThumbsDir:        envStr("SAURON_THUMBS_DIR", filepath.Join(dataDir, "thumbs")),
		WebDir:           envStr("SAURON_WEB_DIR", "/app/web"),
		TVDir:            envStr("SAURON_TV_DIR", "/app/tv-webos"),
		Go2RTCBin:        envStr("SAURON_GO2RTC_BIN", "go2rtc"),
		Go2RTCAPIURL:     strings.TrimRight(envStr("SAURON_GO2RTC_URL", "http://127.0.0.1:1984"), "/"),
		Go2RTCRTSPAddr:   envStr("SAURON_GO2RTC_RTSP", "127.0.0.1:8554"),
		Go2RTCAPIListen:  envStr("SAURON_GO2RTC_API_LISTEN", "127.0.0.1:1984"),
		Go2RTCRTSPListen: envStr("SAURON_GO2RTC_RTSP_LISTEN", defaultRTSPListen),
		Go2RTCWebRTC:     envInt("SAURON_GO2RTC_WEBRTC_PORT", 8555),
		Go2RTCConfig:     filepath.Join(configDir, "go2rtc.yaml"),
		Go2RTCCustom:     filepath.Join(configDir, "go2rtc.custom.yaml"),
		FFmpegBin:        envStr("SAURON_FFMPEG_BIN", "ffmpeg"),
		FFprobeBin:       envStr("SAURON_FFPROBE_BIN", "ffprobe"),
		AIWorkerURL:      strings.TrimRight(envStr("SAURON_AI_URL", "http://127.0.0.1:8085"), "/"),
		SegmentMinutes:   segMin,
		DisableGo2RTC:    envBool("SAURON_DISABLE_GO2RTC", false),
		DisableRec:       envBool("SAURON_DISABLE_RECORDER", false),
		HAEnabled:        haEnabled,
		Go2RTCAllowExec:  envBool("SAURON_GO2RTC_ALLOW_EXEC", haEnabled),
	}
}

func (c *Config) Validate() []string {
	var warnings []string
	if strings.TrimSpace(c.ListenAddr) == "" {
		c.ListenAddr = ":8090"
		warnings = append(warnings, "empty ListenAddr defaulted to :8090")
	}
	if !c.DisableGo2RTC && c.Go2RTCAPIURL != "" {
		if u, err := url.Parse(c.Go2RTCAPIURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			warnings = append(warnings, fmt.Sprintf("invalid SAURON_GO2RTC_URL %q", c.Go2RTCAPIURL))
		} else if h := u.Hostname(); h != "127.0.0.1" && h != "localhost" && h != "::1" {
			warnings = append(warnings, fmt.Sprintf("SAURON_GO2RTC_URL %q is non-loopback; prefer 127.0.0.1:1984", c.Go2RTCAPIURL))
		}
	}
	if c.Go2RTCWebRTC <= 0 || c.Go2RTCWebRTC > 65535 {
		c.Go2RTCWebRTC = 8555
		warnings = append(warnings, "invalid SAURON_GO2RTC_WEBRTC_PORT reset to 8555")
	}
	return warnings
}

func (c *Config) EnsureDirs() error {
	for _, d := range []string{c.ConfigDir, filepath.Dir(c.DBPath), c.RecordingDir, filepath.Join(c.RecordingDir, "saved"), c.ExportDir, c.ThumbsDir} {
		if d != "" {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
	}
	return nil
}

func envStr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(k))); err == nil {
		return n
	}
	return def
}

func envBool(k string, def bool) bool {
	if v := strings.ToLower(strings.TrimSpace(os.Getenv(k))); v != "" {
		return v == "1" || v == "true" || v == "yes"
	}
	return def
}
