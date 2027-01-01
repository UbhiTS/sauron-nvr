package recorder

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sauron-nvr/internal/config"
	"sauron-nvr/internal/db"
	"sauron-nvr/internal/models"
)

func TestBuildFFmpegArgsCrashSafeFMP4(t *testing.T) {
	args := BuildFFmpegArgsForTierAndAudio("rtsp://127.0.0.1:8554/driveway", "/data/recordings/%Y/%m/%d/driveway/%H-%M-%S.mp4", 5, "main", false)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-nostdin",
		"-rtsp_transport tcp",
		"-timeout 15000000",
		"-map 0:v:0 -map 0:a:0?",
		"-c:v copy",
		"-c:a aac -ar 16000 -ac 1 -b:a 32k",
		"-f segment",
		"-segment_time 300",
		"-segment_atclocktime 1",
		"-reset_timestamps 1",
		"-strftime 1",
		"movflags=+frag_keyframe+empty_moov+default_base_moof",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected main ffmpeg args to include %q, got: %s", want, joined)
		}
	}

	aacJoined := strings.Join(BuildFFmpegArgsForTierAndAudio("rtsp://127.0.0.1:8554/driveway", "/data/recordings/%Y/%m/%d/driveway/%H-%M-%S.mp4", 5, "main", true), " ")
	if !strings.Contains(aacJoined, "-map 0:v:0 -map 0:a:0? -c:v copy -c:a copy") || strings.Contains(aacJoined, "-c:a aac") {
		t.Fatalf("expected native-AAC main tier to use -c:a copy, got: %s", aacJoined)
	}

	subJoined := strings.Join(BuildFFmpegArgsForTierAndAudio("rtsp://127.0.0.1:8554/driveway_sub", "/data/recordings/%Y/%m/%d/driveway/sub/%H-%M-%S.mp4", 5, "sub", false), " ")
	if !strings.Contains(subJoined, "-map 0:v:0 -an -c:v copy") || strings.Contains(subJoined, "-c:a aac") {
		t.Fatalf("expected sub tier video-only copy with -an, got: %s", subJoined)
	}
}

func TestRebuildIndexIncrementalSkipRetentionAndHoverTraversal(t *testing.T) {
	dir := t.TempDir()
	recDir := filepath.Join(dir, "recordings")
	thumbsDir := filepath.Join(dir, "thumbs")
	savedDir := filepath.Join(recDir, "saved")

	oldDay := time.Now().AddDate(0, 0, -45)
	recentDay := time.Now().AddDate(0, 0, -1)

	oldSeg := filepath.Join(recDir, oldDay.Format("2006"), oldDay.Format("01"), oldDay.Format("02"), "driveway", "08-00-00.mp4")
	recentSeg := filepath.Join(recDir, recentDay.Format("2006"), recentDay.Format("01"), recentDay.Format("02"), "driveway", "14-05-00.mp4")
	recentSubSeg := filepath.Join(recDir, recentDay.Format("2006"), recentDay.Format("01"), recentDay.Format("02"), "driveway", "sub", "14-05-00.mp4")
	savedClip := filepath.Join(savedDir, "important-incident.mp4")
	oldThumb := filepath.Join(thumbsDir, oldDay.Format("2006-01-02"), "driveway", "08-00.jpg")
	recentThumb := filepath.Join(thumbsDir, recentDay.Format("2006-01-02"), "driveway", "14-05.jpg")

	for _, p := range []string{oldSeg, recentSeg, recentSubSeg, savedClip, oldThumb, recentThumb} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("fake-payload-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	store, err := db.Open(filepath.Join(dir, "sauron.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cfg := &config.Config{RecordingDir: recDir, ThumbsDir: thumbsDir, SegmentMinutes: 5}
	mgr := NewManager(cfg, store, func(string) (uint64, uint64, error) {
		return 500_000_000_000, 1_000_000_000_000, nil
	})
	mgr.UpdateStorageConfig(models.StorageSettings{
		RecordingDirectory: recDir, SegmentMinutes: 5,
		RetentionDaysContinuous: 30, FreeSpaceReservePct: 10,
	})

	// 1. Full rebuild indexes 3 segments (excluding saved/) and populates incremental cache
	res, err := mgr.RebuildIndexFromDisk()
	if err != nil || res.IndexedSegments != 3 {
		t.Fatalf("expected 3 indexed segments, got %+v err=%v", res, err)
	}
	// 2. Only recent files are cached for the periodic scan.
	if len(mgr.indexedFiles) != 2 {
		t.Fatalf("unexpected incremental cache size: %d", len(mgr.indexedFiles))
	}
	incRes, err := mgr.scanDirectoryTree(recDir, filepath.Dir(filepath.Dir(recentSeg)), 5, true)
	if err != nil || incRes.IndexedSegments != 0 {
		t.Fatalf("expected incremental scan to skip unchanged files (0 DB writes), got %+v err=%v", incRes, err)
	}

	// 3. PruneRetention deletes 45-day-old segment + legacy old thumb dir, keeps recent + saved/
	removed, err := mgr.PruneRetention()
	if err != nil || removed != 1 {
		t.Fatalf("expected 1 pruned segment, got %d err=%v", removed, err)
	}
	if _, err := os.Stat(oldSeg); !os.IsNotExist(err) {
		t.Fatalf("expected old segment deleted")
	}
	if _, err := os.Stat(oldThumb); !os.IsNotExist(err) {
		t.Fatalf("expected old hover thumbnail directory pruned")
	}
	if _, err := os.Stat(recentSeg); err != nil {
		t.Fatalf("expected recent segment preserved: %v", err)
	}
	if _, err := os.Stat(savedClip); err != nil {
		t.Fatalf("CRITICAL: saved/ clip touched: %v", err)
	}

	// Rebuilding a non-empty tree should remove only stale entries.
	if err := os.Remove(recentSubSeg); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.RebuildIndexFromDisk(); err != nil {
		t.Fatal(err)
	}
	if days, err := store.ListRecordedDays(); err != nil || len(days) != 1 || days[0].SegmentCount != 1 {
		t.Fatalf("stale rows survived a completed walk: %+v, %v", days, err)
	}
	// Losing the recording volume must not clear the existing SQLite index.
	mgr.recordingDir = t.TempDir()
	if _, err := mgr.RebuildIndexFromDisk(); err == nil {
		t.Fatal("rebuild on an empty mount succeeded")
	}
	mgr.recordingDir = filepath.Join(dir, "missing")
	if _, err := mgr.RebuildIndexFromDisk(); err == nil {
		t.Fatal("rebuild with missing recording directory succeeded")
	}
	if days, err := store.ListRecordedDays(); err != nil || len(days) != 1 || days[0].SegmentCount != 1 {
		t.Fatalf("missing recording volume changed the index: %+v, %v", days, err)
	}
	// A blocked SQLite write must leave the file eligible for the next scan.
	delete(mgr.indexedFiles, recentSeg)
	_ = store.Close()
	if _, err := mgr.scanDirectoryTree(recDir, recDir, 5, true); err == nil {
		t.Fatal("failed index write was ignored")
	}
	if _, cached := mgr.indexedFiles[recentSeg]; cached {
		t.Fatal("failed index write poisoned the incremental scan cache")
	}
}

func TestPeriodicIndexDoesNotBlockWatchdogDuringRebuild(t *testing.T) {
	mgr := NewManager(&config.Config{RecordingDir: t.TempDir()}, nil, nil)
	mgr.indexMu.Lock()
	defer mgr.indexMu.Unlock()
	done := make(chan struct{})
	go func() {
		mgr.indexRecentDays()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("periodic watchdog blocked on a manual rebuild")
	}
}

func makeMP4Box(boxType string, payload []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(8+len(payload)))
	b.WriteString(boxType)
	b.Write(payload)
	return b.Bytes()
}

func makeSyntheticMP4(fourcc string, fragmented, moovAfterMdat bool) []byte {
	var out bytes.Buffer
	out.Write(makeMP4Box("ftyp", []byte("isom\x00\x00\x02\x00isom")))
	moovPayload := append(append([]byte("trak-mdia-stsd-"), []byte(fourcc)...), bytes.Repeat([]byte{0}, 300)...)
	moovBox := makeMP4Box("moov", moovPayload)
	mdatBox := makeMP4Box("mdat", bytes.Repeat([]byte{2}, 256))
	if moovAfterMdat {
		out.Write(mdatBox)
		out.Write(moovBox)
		return out.Bytes()
	}
	out.Write(moovBox)
	if fragmented {
		out.Write(makeMP4Box("moof", bytes.Repeat([]byte{1}, 64)))
	}
	out.Write(mdatBox)
	return out.Bytes()
}

func BenchmarkInspectMP4(b *testing.B) {
	path := filepath.Join(b.TempDir(), "clip.mp4")
	moov := make([]byte, 128<<10)
	copy(moov[65534:], "hvc1")
	if err := os.WriteFile(path, makeMP4Box("moov", moov), 0600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if info, err := InspectMP4(path); err != nil || !info.HasHVC1Tag {
			b.Fatalf("MP4 probe returned %+v, %v", info, err)
		}
	}
}

func TestInspectMP4FaststartAndActiveSnapLeakCleanup(t *testing.T) {
	dir := t.TempDir()
	fragHEVC := filepath.Join(dir, "closed_hev1_frag.mp4")
	activeHEVC := filepath.Join(dir, "active_hev1_frag.mp4")
	cleanHVC1 := filepath.Join(dir, "already_faststart_hvc1.mp4")
	slowAVC := filepath.Join(dir, "moov_after_mdat_avc1.mp4")

	_ = os.WriteFile(fragHEVC, makeSyntheticMP4("hev1", true, false), 0o644)
	_ = os.WriteFile(activeHEVC, makeSyntheticMP4("hev1", true, false), 0o644)
	_ = os.WriteFile(cleanHVC1, makeSyntheticMP4("hvc1", false, false), 0o644)
	_ = os.WriteFile(slowAVC, makeSyntheticMP4("avc1", false, true), 0o644)

	oldTime := time.Now().Add(-2 * time.Minute)
	_ = os.Chtimes(fragHEVC, oldTime, oldTime)

	if info, err := InspectMP4(fragHEVC); err != nil || !info.IsFragmented || !info.IsHEVC || !info.NeedsFaststartRemux() {
		t.Fatalf("unexpected fragHEVC inspect: %+v err=%v", info, err)
	}
	if info, err := InspectMP4(cleanHVC1); err != nil || info.NeedsFaststartRemux() {
		t.Fatalf("unexpected cleanHVC1 inspect: %+v err=%v", info, err)
	}
	if info, err := InspectMP4(slowAVC); err != nil || !info.MoovAfterMdat || !info.NeedsFaststartRemux() {
		t.Fatalf("expected moov-after-mdat H.264 to need faststart remux, got %+v err=%v", info, err)
	}

	var calls int32
	mgr := NewManager(&config.Config{FFmpegBin: "ffmpeg"}, nil, nil).WithRemuxRunner(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		return nil, os.WriteFile(args[len(args)-1], makeSyntheticMP4("hvc1", false, false), 0o644)
	})

	// 1. Closed fragmented hev1 -> atomic in-place remux; second call = 0 ffmpeg calls
	if p, _, err := mgr.EnsurePlayableMP4(context.Background(), fragHEVC); err != nil || p != fragHEVC || atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("expected 1 in-place remux, got p=%q calls=%d err=%v", p, calls, err)
	}
	_, _, _ = mgr.EnsurePlayableMP4(context.Background(), fragHEVC)
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("expected 0 new remuxes on finalized file, got %d", calls)
	}

	// 2. Active writing segment -> temp snapshot; CleanupActiveSnaps(0) sweeps it cleanly (no leak!)
	pAct, _, err := mgr.EnsurePlayableMP4(context.Background(), activeHEVC)
	if err != nil || pAct == activeHEVC || atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("expected temp snapshot for active segment, got pAct=%q calls=%d err=%v", pAct, calls, err)
	}
	mgr.CleanupActiveSnaps(0)
	if _, err := os.Stat(pAct); !os.IsNotExist(err) {
		t.Fatalf("expected active temp snapshot removed by CleanupActiveSnaps(0)")
	}
}

func TestDesiredStreamTierHotSwitchAndHealth(t *testing.T) {
	camDual := models.Camera{
		ID: "lorex-1", MainURL: "rtsp://192.168.2.210/main", SubURL: "rtsp://192.168.2.210/sub",
		Recording: models.CameraRecording{Mode: "smart-dual", StreamTier: "dual"},
	}
	if specs := DesiredWorkerSpecs(camDual); len(specs) != 2 {
		t.Fatalf("expected 2 dual worker specs, got %+v", specs)
	}
	// Unsafe camera ID with path traversal / strftime % MUST be rejected
	if specs := DesiredWorkerSpecs(models.Camera{ID: "../evil%Y", MainURL: "rtsp://192.168.2.210/main", Recording: models.CameraRecording{Mode: "continuous"}}); len(specs) != 0 {
		t.Fatalf("expected unsafe cam ID rejected, got %+v", specs)
	}

	mgr := NewManager(&config.Config{DisableRec: true, SegmentMinutes: 5, RecordingDir: t.TempDir()}, nil, nil)
	mainCtx, cancelMain := context.WithCancel(context.Background())
	subCtx, cancelSub := context.WithCancel(context.Background())
	mgr.workers["lorex-1:main"] = &activeWorker{cancel: cancelMain, camID: "lorex-1", tier: "main", streamName: "lorex-1", mode: "smart-dual", segMin: 5, recDir: mgr.recordingDir, mainURL: camDual.MainURL, subURL: camDual.SubURL, running: true, runningSince: time.Now().Add(-10 * time.Second), consecutiveFails: 1}
	mgr.workers["lorex-1:sub"] = &activeWorker{cancel: cancelSub, camID: "lorex-1", tier: "sub", streamName: "lorex-1_sub", mode: "smart-dual", segMin: 5, recDir: mgr.recordingDir, mainURL: camDual.MainURL, subURL: camDual.SubURL}

	// Health auto-recovers after >=8s stable run
	if h := mgr.CameraHealth("lorex-1"); h.HealthyWorkers != 2 || h.FailingWorkers != 0 {
		t.Fatalf("expected auto-recovery after 8s run, got %+v", h)
	}

	camMain := camDual
	camMain.Recording.StreamTier = "main"
	mgr.SyncCameras([]models.Camera{camMain})
	if subCtx.Err() == nil || mainCtx.Err() != nil {
		t.Fatalf("expected ONLY :sub canceled on dual->main hot switch")
	}
	if diag := mgr.Diagnostics(); diag["activeWorkers"].(int) != 1 {
		t.Fatalf("unexpected diagnostics: %+v", diag)
	}

	// Stall watchdog MUST verify live disk mtime before bouncing a healthy worker!
	now := time.Now()
	liveDir := filepath.Join(mgr.recordingDir, now.Format("2006"), now.Format("01"), now.Format("02"), "lorex-1")
	_ = os.MkdirAll(liveDir, 0o755)
	_ = os.WriteFile(filepath.Join(liveDir, now.Format("15-04-05")+".mp4"), []byte("live-writing-data"), 0o644)
	bounced := false
	mgr.mu.Lock()
	mgr.lastSegmentWrite["lorex-1:main"] = now.Add(-10 * time.Minute)
	mgr.workers["lorex-1:main"].runningSince = now.Add(-10 * time.Minute)
	mgr.workers["lorex-1:main"].attemptCancel = func() { bounced = true }
	mgr.mu.Unlock()
	mgr.checkStalledWorkers()
	if bounced || mgr.stallRestarts.Load() != 0 {
		t.Fatalf("stall watchdog falsely bounced active worker with fresh disk file!")
	}
	subBounced := false
	mgr.workers["lorex-1:sub"] = &activeWorker{
		camID: "lorex-1", tier: "sub", recDir: mgr.recordingDir, running: true,
		runningSince: now.Add(-10 * time.Minute), attemptCancel: func() { subBounced = true },
	}
	mgr.checkStalledWorkers()
	if bounced || !subBounced || mgr.stallRestarts.Load() != 1 {
		t.Fatalf("expected only the never-writing sub worker to restart: main=%v sub=%v", bounced, subBounced)
	}
}
