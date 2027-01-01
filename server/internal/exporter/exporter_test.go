package exporter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sauron-nvr/internal/config"
	"sauron-nvr/internal/db"
	"sauron-nvr/internal/models"
)

func TestBuildFilenameAndExportClip(t *testing.T) {
	fn := BuildFilename("Front Porch", "2026-12-22", 3665, 3725)
	if fn != "Front_Porch_2026-12-22_01-01-05_to_01-02-05.mp4" {
		t.Fatalf("unexpected filename: %q", fn)
	}

	dir := t.TempDir()
	recDir, expDir := filepath.Join(dir, "recordings"), filepath.Join(dir, "exports")
	segPath := filepath.Join(recDir, "2026", "12", "22", "front-porch", "01-00-00.mp4")
	subPath := filepath.Join(recDir, "2026", "12", "22", "front-porch", "sub", "01-00-00.mp4")
	for _, p := range []string{segPath, subPath} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("mock-fmp4-stream-data"), 0o644)
	}

	store, err := db.Open(filepath.Join(dir, "sauron.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	_ = store.UpsertCamera(&models.Camera{
		ID: "front-porch", Name: "Front Porch", MainURL: "rtsp://127.0.0.1/fp",
	})
	dayStart, _ := time.ParseInLocation("2006-01-02", "2026-12-22", time.Local)
	_ = store.UpsertSegment(models.Segment{
		ID: "seg-1-main", CameraID: "front-porch", DateISO: "2026-12-22",
		StartMS: dayStart.Add(1 * time.Hour).UnixMilli(), EndMS: dayStart.Add(65 * time.Minute).UnixMilli(),
		FilePath: segPath, SizeBytes: 21, Codec: "hevc", Tier: "main",
	})
	_ = store.UpsertSegment(models.Segment{
		ID: "seg-1-sub", CameraID: "front-porch", DateISO: "2026-12-22",
		StartMS: dayStart.Add(1 * time.Hour).UnixMilli(), EndMS: dayStart.Add(65 * time.Minute).UnixMilli(),
		FilePath: subPath, SizeBytes: 18, Codec: "h264", Tier: "sub",
	})

	var capturedArgs []string
	var capturedConcat string
	svc := NewService(&config.Config{FFmpegBin: "ffmpeg", ExportDir: expDir, RecordingDir: recDir}, store).
		WithRunner(func(_ context.Context, _ string, args ...string) ([]byte, error) {
			capturedArgs = args
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "-i" {
					if b, err := os.ReadFile(args[i+1]); err == nil {
						capturedConcat = string(b)
					}
				}
			}
			return nil, os.WriteFile(args[len(args)-1], []byte("exported-mp4-bytes"), 0o644)
		})

	rec, err := svc.ExportClip(context.Background(), ExportRequest{
		CameraID: "front-porch", Date: "2026-12-22", StartSec: 3665, EndSec: 3725,
	}, models.StorageSettings{RecordingDirectory: recDir, ExportDirectory: expDir})
	if err != nil {
		t.Fatalf("ExportClip failed: %v", err)
	}
	if rec.Filename != fn || rec.DurationSec != 60 || rec.SizeBytes != 18 {
		t.Fatalf("unexpected export record: %+v", rec)
	}
	if !strings.Contains(capturedConcat, segPath) || strings.Contains(capturedConcat, subPath) {
		t.Fatalf("expected homogeneous 4K main concat list, got %q", capturedConcat)
	}
	joined := strings.Join(capturedArgs, " ")
	for _, want := range []string{"-nostdin", "-ss 65.000", "-t 60", "-map 0:v:0 -map 0:a:0? -c copy", "-tag:v hvc1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in export args: %s", want, joined)
		}
	}

	// Verify >4h export duration rejected
	if _, err := svc.ExportClip(context.Background(), ExportRequest{
		CameraID: "front-porch", Date: "2026-12-22", StartSec: 0, EndSec: 20000,
	}, models.StorageSettings{RecordingDirectory: recDir, ExportDirectory: expDir}); err == nil {
		t.Fatalf("expected >4h export rejected")
	}
}
