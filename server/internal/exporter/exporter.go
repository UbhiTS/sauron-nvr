package exporter

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/config"
	"sauron-nvr/internal/db"
	"sauron-nvr/internal/models"
)

const (
	maxExportDurationSec = 4 * 3600
	exportTimeout        = 10 * time.Minute
)

// ExportRequest represents POST /api/v1/export payload.
type ExportRequest struct {
	CameraID    string `json:"cameraId"`
	Date        string `json:"date"`
	StartSec    int    `json:"startSec"`
	EndSec      int    `json:"endSec"`
	Destination string `json:"destination"`
	Tier        string `json:"tier,omitempty"`
}

// CommandRunner executes ffmpeg (injectable for deterministic unit testing).
type CommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Service handles bounded From->To zero-copy (hvc1) clip exports.
type Service struct {
	cfg    *config.Config
	store  *db.Store
	runCmd CommandRunner
	sem    chan struct{}
}

// NewService creates a new zero-copy clip exporter bounded to 1 concurrent export on NAS hosts.
func NewService(cfg *config.Config, store *db.Store) *Service {
	return &Service{
		cfg: cfg, store: store, sem: make(chan struct{}, 1),
		runCmd: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.WaitDelay = 4 * time.Second
			var out limitedBuffer
			out.max = 16 * 1024
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()
			return out.buf, err
		},
	}
}

type limitedBuffer struct {
	max int
	buf []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if rem := b.max - len(b.buf); rem > 0 {
		if len(p) > rem {
			b.buf = append(b.buf, p[:rem]...)
		} else {
			b.buf = append(b.buf, p...)
		}
	}
	return len(p), nil
}

// WithRunner overrides the command runner (used in unit tests).
func (s *Service) WithRunner(fn CommandRunner) *Service { s.runCmd = fn; return s }

var nonAlnum = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// BuildFilename creates the canonical Sauron export filename: <Cam>_<YYYY-MM-DD>_<HH-MM-SS>_to_<HH-MM-SS>.mp4.
func BuildFilename(camNameOrID, dateISO string, startSec, endSec int) string {
	slug := strings.Trim(nonAlnum.ReplaceAllString(strings.TrimSpace(camNameOrID), "_"), "_")
	if slug == "" {
		slug = "camera"
	}
	return fmt.Sprintf("%s_%s_%s_to_%s.mp4", slug, dateISO, secToHMS(startSec, "-"), secToHMS(endSec, "-"))
}

// ExportClip finds overlapping segments, trims/concatenates atomically with zero-copy ffmpeg, and stores ExportRecord.
func (s *Service) ExportClip(ctx context.Context, req ExportRequest, storageCfg models.StorageSettings) (*models.ExportRecord, error) {
	if req.CameraID == "" {
		return nil, fmt.Errorf("cameraId is required")
	}
	if req.Date == "" {
		req.Date = time.Now().Format("2006-01-02")
	}
	req.StartSec, req.EndSec = max(0, req.StartSec), min(86400, req.EndSec)
	if req.EndSec <= req.StartSec {
		return nil, fmt.Errorf("endSec (%d) must be greater than startSec (%d)", req.EndSec, req.StartSec)
	}
	durationSec := req.EndSec - req.StartSec
	if durationSec > maxExportDurationSec {
		return nil, fmt.Errorf("export duration %ds exceeds maximum %ds (4h)", durationSec, maxExportDurationSec)
	}
	dayStart, err := time.ParseInLocation("2006-01-02", req.Date, time.Local)
	if err != nil {
		return nil, fmt.Errorf("invalid date %q (expected YYYY-MM-DD): %w", req.Date, err)
	}
	fromT, toT := dayStart.Add(time.Duration(req.StartSec)*time.Second), dayStart.Add(time.Duration(req.EndSec)*time.Second)
	fromMS, toMS := fromT.UnixMilli(), toT.UnixMilli()

	segs, err := s.store.ListOverlappingSegments(req.CameraID, fromMS, toMS)
	if err != nil {
		return nil, fmt.Errorf("query segments: %w", err)
	}
	var mainSegs, subSegs []models.Segment
	for _, seg := range segs {
		if strings.ContainsAny(seg.FilePath, "\r\n\x00") {
			continue
		}
		if info, err := os.Stat(seg.FilePath); err == nil && !info.IsDir() && info.Size() > 0 {
			if seg.Tier == "sub" {
				subSegs = append(subSegs, seg)
			} else {
				mainSegs = append(mainSegs, seg)
			}
		}
	}
	validSegs := mainSegs
	if (strings.EqualFold(req.Tier, "sub") && len(subSegs) > 0) || len(mainSegs) == 0 {
		validSegs = subSegs
	}
	if len(validSegs) == 0 {
		return nil, fmt.Errorf("no recorded segments found for camera %q on %s between %s and %s",
			req.CameraID, req.Date, secToHMS(req.StartSec, ":"), secToHMS(req.EndSec, ":"))
	}

	camLabel := req.CameraID
	if cam, _ := s.store.GetCamera(req.CameraID); cam != nil && cam.Name != "" {
		camLabel = cam.Name
	}

	outDir := storageCfg.ExportDirectory
	if outDir == "" {
		outDir = s.cfg.ExportDir
	}
	if strings.EqualFold(req.Destination, "saved") {
		recDir := storageCfg.RecordingDirectory
		if recDir == "" {
			recDir = s.cfg.RecordingDir
		}
		outDir = filepath.Join(recDir, "saved")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("create export dir: %w", err)
	}
	if s.sem != nil {
		select {
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	id := "exp-" + camnet.RandHex(6)
	filename := BuildFilename(camLabel, req.Date, req.StartSec, req.EndSec)
	outPath := filepath.Join(outDir, filename)
	tmpOut := outPath + "." + id + ".tmp.mp4"
	defer os.Remove(tmpOut)

	listFile, err := os.CreateTemp("", "sauron-concat-*.txt")
	if err != nil {
		return nil, fmt.Errorf("create concat list: %w", err)
	}
	listPath := listFile.Name()
	defer os.Remove(listPath)
	for _, seg := range validSegs {
		_, _ = fmt.Fprintf(listFile, "file '%s'\n", strings.ReplaceAll(seg.FilePath, "'", "'\\''"))
	}
	_ = listFile.Close()

	offsetSec := math.Max(0, float64(fromMS-validSegs[0].StartMS)/1000.0)
	lowCodec := strings.ToLower(validSegs[0].Codec)
	isHEVC := strings.Contains(lowCodec, "hevc") || strings.Contains(lowCodec, "265")
	args := BuildExportArgs(listPath, tmpOut, offsetSec, durationSec, isHEVC)

	execCtx, cancel := context.WithTimeout(ctx, exportTimeout)
	output, err := s.runCmd(execCtx, s.cfg.FFmpegBin, args...)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg export failed: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	if err := os.Rename(tmpOut, outPath); err != nil {
		return nil, fmt.Errorf("atomic export finalize failed: %w", err)
	}
	stat, err := os.Stat(outPath)
	if err != nil {
		return nil, fmt.Errorf("exported file missing: %w", err)
	}
	rec := &models.ExportRecord{
		ID: id, CameraID: req.CameraID, Filename: filename, FilePath: outPath, SizeBytes: stat.Size(),
		FromMS: fromMS, ToMS: toMS, DurationSec: durationSec, DownloadURL: "/api/v1/exports/" + id + "/download",
		FromTimeStr: fromT.Format("3:04:05 PM"), ToTimeStr: toT.Format("3:04:05 PM"), CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.store.InsertExport(rec); err != nil {
		return nil, fmt.Errorf("save export record: %w", err)
	}
	return rec, nil
}

// BuildExportArgs constructs zero-copy (-c copy, faststart, hvc1 for HEVC) ffmpeg arguments.
func BuildExportArgs(concatListPath, outPath string, offsetSec float64, durationSec int, isHEVC bool) []string {
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin", "-y",
		"-f", "concat", "-safe", "0", "-ss", fmt.Sprintf("%.3f", offsetSec), "-i", concatListPath,
		"-t", strconv.Itoa(durationSec), "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy",
	}
	if isHEVC {
		args = append(args, "-tag:v", "hvc1")
	}
	return append(args, "-movflags", "+faststart", "-f", "mp4", outPath)
}

func secToHMS(sec int, sep string) string {
	return fmt.Sprintf("%02d%s%02d%s%02d", sec/3600, sep, (sec%3600)/60, sep, sec%60)
}
