package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"sauron-nvr/internal/ai"
	"sauron-nvr/internal/config"
	"sauron-nvr/internal/db"
	"sauron-nvr/internal/exporter"
	"sauron-nvr/internal/go2rtc"
	"sauron-nvr/internal/models"
	"sauron-nvr/internal/recorder"
)

func setupTestServer(t testing.TB, hw *models.HardwareProfile) (*Server, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	webDir := filepath.Join(dir, "web")
	tvDir := filepath.Join(dir, "tv-webos")
	recDir := filepath.Join(dir, "recordings")
	expDir := filepath.Join(dir, "saved")
	_ = os.MkdirAll(webDir, 0o755)
	_ = os.MkdirAll(tvDir, 0o755)
	_ = os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>Sauron Web</html>"), 0o644)
	_ = os.WriteFile(filepath.Join(tvDir, "index.html"), []byte("<html>Sauron TV</html>"), 0o644)

	cfg := &config.Config{
		ConfigDir:      filepath.Join(dir, "config"),
		DataDir:        dir,
		DBPath:         filepath.Join(dir, "db", "sauron.db"),
		RecordingDir:   recDir,
		ExportDir:      expDir,
		ThumbsDir:      filepath.Join(dir, "thumbs"),
		WebDir:         webDir,
		TVDir:          tvDir,
		Go2RTCConfig:   filepath.Join(dir, "config", "go2rtc.yaml"),
		Go2RTCCustom:   filepath.Join(dir, "config", "go2rtc.custom.yaml"),
		Go2RTCAPIURL:   "http://127.0.0.1:1", // offline so snapshot fallback triggers cleanly
		Go2RTCRTSPAddr: "127.0.0.1:8554",
		Go2RTCWebRTC:   8555,
		FFmpegBin:      "ffmpeg",
		FFprobeBin:     "ffprobe",
		SegmentMinutes: 5,
		DisableGo2RTC:  true,
		DisableRec:     true,
	}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	store, err := db.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	g2 := go2rtc.NewManager(cfg)
	rec := recorder.NewManager(cfg, store, func(p string) (uint64, uint64, error) {
		f, tot, _, e := DiskUsage(p)
		return f, tot, e
	})
	exp := exporter.NewService(cfg, store).WithRunner(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		return nil, os.WriteFile(args[len(args)-1], []byte("0123456789abcdef-exported-mp4"), 0o644)
	})
	aiBr := ai.NewBridge("", hw.CanRunLocalAI, cfg.ThumbsDir, store)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srv := NewServer(ctx, cfg, store, hw, g2, rec, exp, aiBr)
	return srv, srv.Handler(), dir
}

func TestHistoricalThumbnailNeverUsesLiveCamera(t *testing.T) {
	srv, h, dir := setupTestServer(t, &models.HardwareProfile{})
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/events/late/thumb", nil))
		return w
	}
	if w := get(); w.Code != http.StatusNotFound {
		t.Fatalf("unknown event returned %d", w.Code)
	}
	path := filepath.Join(dir, "thumbs", "late.jpg")
	if err := srv.store.InsertEvent(&models.Event{ID: "late", CameraID: "offline", DateISO: "2026-12-23", ThumbnailPath: path}); err != nil {
		t.Fatal(err)
	}
	if w := get(); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/svg+xml" ||
		w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "Preview unavailable") {
		t.Fatalf("missing preview returned %d %v", w.Code, w.Header())
	}
	if err := os.WriteFile(path, []byte("recorded"), 0600); err != nil {
		t.Fatal(err)
	}
	if w := get(); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.String() != "recorded" {
		t.Fatalf("late preview returned %d %v", w.Code, w.Header())
	}
}

func BenchmarkCompactTimeline(b *testing.B) {
	srv, h, _ := setupTestServer(b, &models.HardwareProfile{})
	srv.tlCache.ttl = 0
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, time.Local).UnixMilli()
	var segments []models.Segment
	for cam := 0; cam < 14; cam++ {
		for n := 0; n < 288; n++ {
			for _, tier := range []string{"main", "sub"} {
				id, ms := "segment-"+strconv.Itoa(len(segments)), start+int64(n)*300000
				segments = append(segments, models.Segment{
					ID: id, CameraID: "camera-" + strconv.Itoa(cam), DateISO: "2026-12-22",
					StartMS: ms, EndMS: ms + 300000, FilePath: id + ".mp4", SizeBytes: 1024, Codec: "h264", Tier: tier,
				})
			}
		}
	}
	if err := srv.store.UpsertSegmentsBatch(segments); err != nil {
		b.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/timeline?date=2026-12-22&compact=1", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"totalSegments":8064`)) {
			b.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestDirectoryCheckRetainsWriteProbe(t *testing.T) {
	s := &Server{dirCache: map[string]cachedDirProbe{}}
	dir := filepath.Join(t.TempDir(), "recordings")
	if s.cachedDirStatus(dir)["writable"] != true {
		t.Fatal("initial check failed to create the recording directory")
	}
	prev := s.dirCache[dir]
	prev.checkedAt = time.Now().Add(-20 * time.Second)
	prev.status["writable"] = false
	s.dirCache[dir] = prev
	if s.cachedDirStatus(dir)["writable"] != false || s.dirCache[dir].probedAt != prev.probedAt {
		t.Fatal("capacity refresh replaced the write probe")
	}
	prev.probedAt = time.Now().Add(-time.Minute)
	s.dirCache[dir] = prev
	if s.cachedDirStatus(dir)["writable"] != true || !s.dirCache[dir].probedAt.After(prev.probedAt) {
		t.Fatal("expired write probe never refreshed")
	}
}

func TestSegmentOnlyRevisionChange(t *testing.T) {
	s, h, _ := setupTestServer(t, &models.HardwareProfile{})
	seg := models.Segment{ID: "s1", CameraID: "cam", DateISO: "2026-12-22", FilePath: "s1.mp4", EndMS: 1000}
	if err := s.store.UpsertSegment(seg); err != nil {
		t.Fatal(err)
	}
	req, first := httptest.NewRequest(http.MethodGet, "/api/v1/rev", nil), httptest.NewRecorder()
	h.ServeHTTP(first, req)
	req.Header.Set("If-None-Match", first.Header().Get("ETag"))
	seg.EndMS += 1000
	if err := s.store.UpsertSegment(seg); err != nil {
		t.Fatal(err)
	}
	next := httptest.NewRecorder()
	h.ServeHTTP(next, req)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // SSE writes its initial heartbeat before checking for a disconnect.
	sse := httptest.NewRecorder()
	h.ServeHTTP(sse, httptest.NewRequest(http.MethodGet, "/api/v1/stream/events", nil).WithContext(ctx))
	for _, want := range []string{`"segmentsRev":` + strconv.FormatUint(s.store.SegmentsRev(), 10), `"startedAtMs":` + strconv.FormatInt(s.startedAt.UnixMilli(), 10)} {
		if next.Code != 200 || !strings.Contains(next.Body.String(), want) || !strings.Contains(sse.Body.String(), want) {
			t.Fatalf("missing %s in rev (%d %s) or heartbeat (%s)", want, next.Code, next.Body, sse.Body)
		}
	}
}

func TestEndToEndAPIAndByteRangePlayback(t *testing.T) {
	// Test with Low-Power NAS profile (canRunLocalAi=false, hwEncoder=nil) to verify hardware safety gates!
	hw := &models.HardwareProfile{
		ID:              "low-power-nas",
		Name:            "Low-Power NAS",
		CanRunLocalAI:   false,
		HWEncoder:       nil,
		DefaultModeID:   "recorder-only",
		ActiveModeID:    "recorder-only",
		AvailableModes:  []models.ComputeMode{{ID: "recorder-only", Name: "Recorder Only"}},
		DetectedDevices: []models.DetectedDevice{{ID: "low-power-cpu", Kind: "cpu", Name: "Quad-Core NAS CPU"}},
	}

	srv, h, dir := setupTestServer(t, hw)

	// 1. Ping + CORS header check (critical for LG webOS file:// origin)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("ping/CORS failed: code=%d cors=%q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}

	// 2. Static Web (/) and TV (/tv/) serving
	wWeb := httptest.NewRecorder()
	h.ServeHTTP(wWeb, httptest.NewRequest(http.MethodGet, "/", nil))
	if wWeb.Code != http.StatusOK || !strings.Contains(wWeb.Body.String(), "Sauron Web") {
		t.Fatalf("web root failed: %d %q", wWeb.Code, wWeb.Body.String())
	}
	wTV := httptest.NewRecorder()
	h.ServeHTTP(wTV, httptest.NewRequest(http.MethodGet, "/tv/", nil))
	if wTV.Code != http.StatusOK || !strings.Contains(wTV.Body.String(), "Sauron TV") {
		t.Fatalf("tv root failed: %d %q", wTV.Code, wTV.Body.String())
	}

	// 3. Create camera + verify invalid streamTier refusal
	camBody := `{"id":"driveway","name":"Driveway","mainUrl":"rtsp://192.168.1.50:554/main","capabilities":{"onvifMotion":true}}`
	wCam := httptest.NewRecorder()
	h.ServeHTTP(wCam, httptest.NewRequest(http.MethodPost, "/api/v1/cameras", strings.NewReader(camBody)))
	if wCam.Code != http.StatusCreated {
		t.Fatalf("create camera failed: %d %s", wCam.Code, wCam.Body.String())
	}

	wBadTier := httptest.NewRecorder()
	h.ServeHTTP(wBadTier, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/driveway/recording", strings.NewReader(`{"mode":"continuous","streamTier":"invalid"}`)))
	if wBadTier.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 refusal for invalid streamTier, got %d %s", wBadTier.Code, wBadTier.Body.String())
	}

	// 4. Write a real segment file to disk -> Rebuild Index -> Timeline -> HTTP 206 Byte-Range Playback!
	// Segment ends are capped by the file modification time. Use a completed day
	// so the synthetic 10 AM files also have a duration on morning test runs.
	fixtureDate := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	parts := strings.Split(fixtureDate, "-")
	segPath := filepath.Join(dir, "recordings", parts[0], parts[1], parts[2], "driveway", "10-00-00.mp4")
	_ = os.MkdirAll(filepath.Dir(segPath), 0o755)
	segData := bytes.Repeat([]byte("SAURON_FMP4_DATA"), 200)
	_ = os.WriteFile(segPath, segData, 0o644)

	wReb := httptest.NewRecorder()
	h.ServeHTTP(wReb, httptest.NewRequest(http.MethodPost, "/api/v1/storage/rebuild-index", nil))
	if wReb.Code != http.StatusOK || !strings.Contains(wReb.Body.String(), `"indexedSegments":1`) {
		t.Fatalf("rebuild-index failed: %d %s", wReb.Code, wReb.Body.String())
	}

	// HTTP 206 Partial Content byte-range streaming check!
	playReq := httptest.NewRequest(http.MethodGet, "/api/v1/recordings/play?camera=driveway&date="+fixtureDate+"&sec=36060", nil)
	playReq.Header.Set("Range", "bytes=0-15")
	wPlay := httptest.NewRecorder()
	h.ServeHTTP(wPlay, playReq)
	if wPlay.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d %s", wPlay.Code, wPlay.Body.String())
	}
	if wPlay.Body.String() != "SAURON_FMP4_DATA" {
		t.Fatalf("unexpected byte-range slice: %q", wPlay.Body.String())
	}
	if wPlay.Header().Get("X-Sauron-Seek-Offset-Sec") != "60" {
		t.Fatalf("expected X-Sauron-Seek-Offset-Sec=60, got %q", wPlay.Header().Get("X-Sauron-Seek-Offset-Sec"))
	}

	// 5. Export Clip + Byte-Range Download!
	expReqBody := `{"cameraId":"driveway","date":"` + fixtureDate + `","startSec":36030,"endSec":36090,"destination":"computer"}`
	wExp := httptest.NewRecorder()
	h.ServeHTTP(wExp, httptest.NewRequest(http.MethodPost, "/api/v1/export", strings.NewReader(expReqBody)))
	if wExp.Code != http.StatusCreated {
		t.Fatalf("export failed: %d %s", wExp.Code, wExp.Body.String())
	}
	var expResp models.ExportRecord
	_ = json.Unmarshal(wExp.Body.Bytes(), &expResp)
	if !strings.HasPrefix(expResp.DownloadURL, "/api/v1/exports/") {
		t.Fatalf("unexpected downloadUrl: %+v", expResp)
	}

	dlReq := httptest.NewRequest(http.MethodGet, expResp.DownloadURL, nil)
	dlReq.Header.Set("Range", "bytes=0-9")
	wDl := httptest.NewRecorder()
	h.ServeHTTP(wDl, dlReq)
	if wDl.Code != http.StatusPartialContent || wDl.Body.String() != "0123456789" {
		t.Fatalf("export range download failed: %d %q", wDl.Code, wDl.Body.String())
	}
	if !strings.Contains(wDl.Header().Get("Content-Disposition"), "attachment; filename=") {
		t.Fatalf("missing Content-Disposition attachment header: %q", wDl.Header().Get("Content-Disposition"))
	}

	// 6. Validate storage directory (must verify writable ancestor WITHOUT creating non-existent path)
	valDir := filepath.Join(dir, "validated-rec")
	valBody, _ := json.Marshal(map[string]string{"path": valDir})
	wVal := httptest.NewRecorder()
	h.ServeHTTP(wVal, httptest.NewRequest(http.MethodPost, "/api/v1/storage/validate", bytes.NewReader(valBody)))
	if wVal.Code != http.StatusOK || !strings.Contains(wVal.Body.String(), `"writable":true`) {
		t.Fatalf("storage validate failed: %d %s", wVal.Code, wVal.Body.String())
	}
	if _, err := os.Stat(valDir); !os.IsNotExist(err) {
		t.Fatalf("storage validate should NOT create non-existent directory on disk")
	}

	// 7. Custom CIDR discovery validation + response shape
	wBadCIDR := httptest.NewRecorder()
	h.ServeHTTP(wBadCIDR, httptest.NewRequest(http.MethodPost, "/api/v1/cameras/discover", strings.NewReader(`{"subnet":"10.0.0.0/16"}`)))
	if wBadCIDR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on /16 CIDR exceeding 1024 host cap, got %d %s", wBadCIDR.Code, wBadCIDR.Body.String())
	}

	wDisc := httptest.NewRecorder()
	h.ServeHTTP(wDisc, httptest.NewRequest(http.MethodPost, "/api/v1/cameras/discover", strings.NewReader(`{"subnet":"127.0.0.1/32"}`)))
	if wDisc.Code != http.StatusOK {
		t.Fatalf("custom discover failed: %d %s", wDisc.Code, wDisc.Body.String())
	}
	var discResp struct {
		OK             bool     `json:"ok"`
		ScannedSubnets []string `json:"scannedSubnets"`
		ScannedHosts   int      `json:"scannedHosts"`
		Cameras        []any    `json:"cameras"`
	}
	if err := json.Unmarshal(wDisc.Body.Bytes(), &discResp); err != nil {
		t.Fatalf("decode discover resp failed: %v", err)
	}
	if !discResp.OK || discResp.ScannedHosts != 1 || len(discResp.ScannedSubnets) != 1 || discResp.ScannedSubnets[0] != "127.0.0.1/32" || len(discResp.Cameras) != 0 {
		t.Fatalf("unexpected custom discover resp (self-IP must be skipped): %+v", discResp)
	}

	// 8. Compact Timeline (?compact=1) merges contiguous 5-min segments into 1 bar and keeps gaps separate
	seg2Path := filepath.Join(dir, "recordings", parts[0], parts[1], parts[2], "driveway", "10-05-00.mp4")
	seg3Path := filepath.Join(dir, "recordings", parts[0], parts[1], parts[2], "driveway", "11-00-00.mp4")
	_ = os.WriteFile(seg2Path, segData, 0o644)
	_ = os.WriteFile(seg3Path, segData, 0o644)
	wReb2 := httptest.NewRecorder()
	h.ServeHTTP(wReb2, httptest.NewRequest(http.MethodPost, "/api/v1/storage/rebuild-index", nil))
	if wReb2.Code != http.StatusOK {
		t.Fatalf("rebuild-index 2 failed: %d", wReb2.Code)
	}
	wTL := httptest.NewRecorder()
	h.ServeHTTP(wTL, httptest.NewRequest(http.MethodGet, "/api/v1/timeline?date="+fixtureDate+"&compact=1", nil))
	if wTL.Code != http.StatusOK {
		t.Fatalf("compact timeline failed: %d %s", wTL.Code, wTL.Body.String())
	}
	var tlResp struct {
		Segments map[string][]struct {
			StartSec     int `json:"startSec"`
			EndSec       int `json:"endSec"`
			SegmentCount int `json:"segmentCount"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(wTL.Body.Bytes(), &tlResp); err != nil {
		t.Fatalf("decode compact timeline failed: %v", err)
	}
	drvBars := tlResp.Segments["driveway"]
	if len(drvBars) != 2 || drvBars[0].SegmentCount != 2 || drvBars[1].SegmentCount != 1 {
		t.Fatalf("expected 2 merged bars (10:00-10:10 count=2, 11:00-11:05 count=1), got %+v", drvBars)
	}

	// 9. Synthetic JPEG buffer for recorded frame extraction test below
	bigImg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	bigImg.SetRGBA(0, 0, color.RGBA{R: 255, G: 120, B: 20, A: 255})
	var jBuf bytes.Buffer
	_ = jpeg.Encode(&jBuf, bigImg, &jpeg.Options{Quality: 85})

	// 10. HEAD /api/v1/recordings/play + ?format=h264 returns 415 Unsupported Media Type on HEVC (no server-side transcoding!)
	wHead := httptest.NewRecorder()
	h.ServeHTTP(wHead, httptest.NewRequest(http.MethodHead, "/api/v1/recordings/play?camera=driveway&date="+fixtureDate+"&sec=36060", nil))
	if wHead.Code != http.StatusOK || wHead.Header().Get("X-Sauron-Segment-Start-Sec") != "36000" || wHead.Header().Get("X-Sauron-Seek-Offset-Sec") != "60" {
		t.Fatalf("HEAD playback failed: %d hdr=%v", wHead.Code, wHead.Header())
	}

	// Store an HEVC segment in SQLite to verify ?format=h264 returns 415 Unsupported Media Type
	dayStart, _ := time.ParseInLocation("2006-01-02", fixtureDate, time.Local)
	hevcSegPath := filepath.Join(dir, "recordings", parts[0], parts[1], parts[2], "driveway", "sub", "12-00-00.mp4")
	_ = os.MkdirAll(filepath.Dir(hevcSegPath), 0o755)
	_ = os.WriteFile(hevcSegPath, segData, 0o644)
	_ = srv.store.UpsertSegment(models.Segment{
		ID:        "seg-hevc",
		CameraID:  "driveway",
		DateISO:   fixtureDate,
		StartMS:   dayStart.Add(12 * time.Hour).UnixMilli(),
		EndMS:     dayStart.Add(12*time.Hour + 5*time.Minute).UnixMilli(),
		FilePath:  hevcSegPath,
		SizeBytes: int64(len(segData)),
		Codec:     "hevc",
		Tier:      "sub",
	})
	wH264 := httptest.NewRecorder()
	h.ServeHTTP(wH264, httptest.NewRequest(http.MethodGet, "/api/v1/recordings/play?camera=driveway&date="+fixtureDate+"&sec=43290&format=h264", nil))
	if wH264.Code != http.StatusUnsupportedMediaType || wH264.Header().Get("X-Sauron-Codec") != "hevc" || !strings.Contains(wH264.Body.String(), `"unsupportedCodec":true`) {
		t.Fatalf("expected 415 Unsupported Media Type for HEVC ?format=h264, got %d hdr=%v body=%s", wH264.Code, wH264.Header(), wH264.Body.String())
	}

	// Ping reports the canonical release alongside the server clock.
	wPing2 := httptest.NewRecorder()
	h.ServeHTTP(wPing2, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
	if !strings.Contains(wPing2.Body.String(), `"version":"`+ServerVersion+`"`) || !strings.Contains(wPing2.Body.String(), `"todayIso"`) || !strings.Contains(wPing2.Body.String(), `"serverNowSec"`) {
		t.Fatalf("ping missing version %s or server time fields: %s", ServerVersion, wPing2.Body.String())
	}
	wAuthSt := httptest.NewRecorder()
	h.ServeHTTP(wAuthSt, httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil))
	if wAuthSt.Code != http.StatusOK || !strings.Contains(wAuthSt.Body.String(), `"trusted-lan"`) || !strings.Contains(wAuthSt.Body.String(), `"authenticated":true`) {
		t.Fatalf("GET /api/v1/auth/status stub failed: code=%d body=%s", wAuthSt.Code, wAuthSt.Body.String())
	}

	// 11. PUT /api/v1/cameras/{id}/recording with applyAll=true updates streamTier to "dual" (with subUrl) & clamps "main" cleanly
	cam2Body := `{"id":"patio","name":"Patio","mainUrl":"rtsp://192.168.1.51:554/main","subUrl":"rtsp://192.168.1.51:554/sub"}`
	wCam2 := httptest.NewRecorder()
	h.ServeHTTP(wCam2, httptest.NewRequest(http.MethodPost, "/api/v1/cameras", strings.NewReader(cam2Body)))
	if wCam2.Code != http.StatusCreated {
		t.Fatalf("create camera 2 failed: %d %s", wCam2.Code, wCam2.Body.String())
	}

	wAllDual := httptest.NewRecorder()
	h.ServeHTTP(wAllDual, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/patio/recording", strings.NewReader(`{"streamTier":"dual","applyAll":true}`)))
	if wAllDual.Code != http.StatusOK || !strings.Contains(wAllDual.Body.String(), `"appliedCount":2`) {
		t.Fatalf("recording applyAll dual failed: %d %s", wAllDual.Code, wAllDual.Body.String())
	}
	gotPatio, _ := srv.store.GetCamera("patio")
	if gotPatio == nil || gotPatio.Recording.StreamTier != "dual" {
		t.Fatalf("expected patio (with subUrl) streamTier=dual, got %+v", gotPatio)
	}
	gotDrv, _ := srv.store.GetCamera("driveway")
	if gotDrv == nil || gotDrv.Recording.StreamTier != "main" {
		t.Fatalf("expected driveway (no subUrl) clamped safely to main, got %+v", gotDrv)
	}

	// 12. Dual-stream segments (main + sub at same window):
	//     - Timeline deduplicates overlapping main+sub into 1 bar with tier="dual" (both default & compact=1)!
	//     - /api/v1/recordings/play?...&tier=sub selects sub (X-Sauron-Segment-Tier: sub)
	//     - /api/v1/recordings/play?...&tier=main selects main (X-Sauron-Segment-Tier: main)
	//     - Fallback works transparently if requested tier is missing!
	patioMainPath := filepath.Join(dir, "recordings", parts[0], parts[1], parts[2], "patio", "13-00-00.mp4")
	patioSubPath := filepath.Join(dir, "recordings", parts[0], parts[1], parts[2], "patio", "sub", "13-00-00.mp4")
	_ = os.MkdirAll(filepath.Dir(patioSubPath), 0o755)
	_ = os.WriteFile(patioMainPath, []byte("PATIO_4K_MAIN_DATA_0123456789"), 0o644)
	_ = os.WriteFile(patioSubPath, []byte("PATIO_SUB_480P_DATA_0123456789"), 0o644)
	_ = srv.store.UpsertSegment(models.Segment{
		ID: "patio-main-13", CameraID: "patio", DateISO: fixtureDate,
		StartMS: dayStart.Add(13 * time.Hour).UnixMilli(), EndMS: dayStart.Add(13*time.Hour + 5*time.Minute).UnixMilli(),
		FilePath: patioMainPath, SizeBytes: 29, Codec: "h264", Tier: "main",
	})
	_ = srv.store.UpsertSegment(models.Segment{
		ID: "patio-sub-13", CameraID: "patio", DateISO: fixtureDate,
		StartMS: dayStart.Add(13 * time.Hour).UnixMilli(), EndMS: dayStart.Add(13*time.Hour + 5*time.Minute).UnixMilli(),
		FilePath: patioSubPath, SizeBytes: 30, Codec: "h264", Tier: "sub",
	})

	// Non-compact timeline dedup
	wTLDual := httptest.NewRecorder()
	h.ServeHTTP(wTLDual, httptest.NewRequest(http.MethodGet, "/api/v1/timeline?date="+fixtureDate+"&cameras=patio", nil))
	if wTLDual.Code != http.StatusOK {
		t.Fatalf("dual timeline failed: %d", wTLDual.Code)
	}
	var tlDual struct {
		Segments map[string][]struct {
			StartSec int    `json:"startSec"`
			EndSec   int    `json:"endSec"`
			Tier     string `json:"tier"`
		} `json:"segments"`
	}
	_ = json.Unmarshal(wTLDual.Body.Bytes(), &tlDual)
	if len(tlDual.Segments["patio"]) != 1 || tlDual.Segments["patio"][0].Tier != "dual" {
		t.Fatalf("expected dual timeline dedup to 1 bar with tier=dual, got %+v", tlDual.Segments["patio"])
	}

	// Compact timeline dedup
	wTLDualC := httptest.NewRecorder()
	h.ServeHTTP(wTLDualC, httptest.NewRequest(http.MethodGet, "/api/v1/timeline?date="+fixtureDate+"&cameras=patio&compact=1", nil))
	var tlDualC struct {
		Segments map[string][]struct {
			Tier string `json:"tier"`
		} `json:"segments"`
	}
	_ = json.Unmarshal(wTLDualC.Body.Bytes(), &tlDualC)
	if len(tlDualC.Segments["patio"]) != 1 || tlDualC.Segments["patio"][0].Tier != "dual" {
		t.Fatalf("expected compact dual timeline dedup to 1 bar with tier=dual, got %+v", tlDualC.Segments["patio"])
	}

	// Tier-aware playback (?tier=sub vs ?tier=main)
	wPlaySub := httptest.NewRecorder()
	h.ServeHTTP(wPlaySub, httptest.NewRequest(http.MethodGet, "/api/v1/recordings/play?camera=patio&date="+fixtureDate+"&sec=46860&tier=sub", nil))
	if wPlaySub.Code != http.StatusOK || wPlaySub.Header().Get("X-Sauron-Segment-Tier") != "sub" || !strings.HasPrefix(wPlaySub.Body.String(), "PATIO_SUB_480P") {
		t.Fatalf("tier=sub playback failed: code=%d tier=%q body=%q", wPlaySub.Code, wPlaySub.Header().Get("X-Sauron-Segment-Tier"), wPlaySub.Body.String())
	}
	wPlayMain := httptest.NewRecorder()
	h.ServeHTTP(wPlayMain, httptest.NewRequest(http.MethodGet, "/api/v1/recordings/play?camera=patio&date="+fixtureDate+"&sec=46860&tier=main", nil))
	if wPlayMain.Code != http.StatusOK || wPlayMain.Header().Get("X-Sauron-Segment-Tier") != "main" || !strings.HasPrefix(wPlayMain.Body.String(), "PATIO_4K_MAIN") {
		t.Fatalf("tier=main playback failed: code=%d tier=%q body=%q", wPlayMain.Code, wPlayMain.Header().Get("X-Sauron-Segment-Tier"), wPlayMain.Body.String())
	}
	// Transparent fallback: driveway 10:00 only has main, requesting ?tier=sub falls back to main
	wPlayFb := httptest.NewRecorder()
	h.ServeHTTP(wPlayFb, httptest.NewRequest(http.MethodHead, "/api/v1/recordings/play?camera=driveway&date="+fixtureDate+"&sec=36060&tier=sub", nil))
	if wPlayFb.Code != http.StatusOK || wPlayFb.Header().Get("X-Sauron-Segment-Tier") != "main" {
		t.Fatalf("expected transparent fallback to main when sub missing, got code=%d tier=%q", wPlayFb.Code, wPlayFb.Header().Get("X-Sauron-Segment-Tier"))
	}

	// 13. Fast Recorded-Frame Endpoint (GET /api/v1/recordings/frame):
	//     - Returns 200 image/jpeg + X-Sauron-Segment-Tier + LRU cache miss->hit
	//     - Returns 404 cleanly on recording gap (never stale footage!)
	frameCalls := 0
	var lastFrameArgs []string
	srv.frameCmd = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		frameCalls++
		lastFrameArgs = append([]string(nil), args...)
		return jBuf.Bytes(), nil
	}

	wFr1 := httptest.NewRecorder()
	h.ServeHTTP(wFr1, httptest.NewRequest(http.MethodGet, "/api/v1/recordings/frame?camera=patio&date="+fixtureDate+"&sec=46860&w=384&tier=sub", nil))
	if wFr1.Code != http.StatusOK || wFr1.Header().Get("Content-Type") != "image/jpeg" ||
		wFr1.Header().Get("X-Sauron-Segment-Tier") != "sub" || wFr1.Header().Get("X-Sauron-Frame-Cache") != "miss" {
		t.Fatalf("frame miss failed: code=%d hdr=%v", wFr1.Code, wFr1.Header())
	}
	joinedFrameArgs := strings.Join(lastFrameArgs, " ")
	if !strings.Contains(joinedFrameArgs, "-ss 60 -i "+patioSubPath) || !strings.Contains(joinedFrameArgs, "scale='min(384,iw)':-2") {
		t.Fatalf("expected fast input-seek on sub file + scale=384, got: %s", joinedFrameArgs)
	}

	// Second identical request MUST hit LRU cache (0 extra ffmpeg invocations!)
	wFr2 := httptest.NewRecorder()
	h.ServeHTTP(wFr2, httptest.NewRequest(http.MethodGet, "/api/v1/recordings/frame?camera=patio&date="+fixtureDate+"&sec=46860&w=384&tier=sub", nil))
	if wFr2.Code != http.StatusOK || wFr2.Header().Get("X-Sauron-Frame-Cache") != "hit" || frameCalls != 1 {
		t.Fatalf("frame LRU cache hit failed: code=%d cache=%q calls=%d", wFr2.Code, wFr2.Header().Get("X-Sauron-Frame-Cache"), frameCalls)
	}

	// Recording gap (15:00 has no patio recording) MUST return 404!
	wFrGap := httptest.NewRecorder()
	h.ServeHTTP(wFrGap, httptest.NewRequest(http.MethodGet, "/api/v1/recordings/frame?camera=patio&date="+fixtureDate+"&sec=54000&w=384&tier=sub", nil))
	if wFrGap.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on recording gap for /recordings/frame, got %d %s", wFrGap.Code, wFrGap.Body.String())
	}

	// 14. Camera Rename + Push Name to Camera (PUT pushNameToCamera + POST /push-name) + Clean Name (no IP)
	mockCam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/cgi-bin/configManager.cgi") {
			if r.Header.Get("Authorization") == "" {
				w.Header().Set("WWW-Authenticate", `Digest realm="AMC", qop="auth", nonce="n1"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, "OK\r\n")
			return
		}
		if r.URL.Path == "/onvif/device_service" {
			_, _ = io.WriteString(w, `<tds:AddScopesResponse/>`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockCam.Close()
	mcURL, _ := url.Parse(mockCam.URL)
	mcPort, _ := strconv.Atoi(mcURL.Port())
	srv.allowLoopbackCameras = true
	defer func() { srv.allowLoopbackCameras = false }()

	updBody, _ := json.Marshal(map[string]any{
		"name":             "Entryway",
		"ip":               mcURL.Hostname(),
		"macAddress":       "00:40:7f:de:ad:01",
		"onvifPort":        mcPort,
		"username":         "admin",
		"password":         "Pass123",
		"pushNameToCamera": true,
	})
	wUpd := httptest.NewRecorder()
	h.ServeHTTP(wUpd, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/patio", bytes.NewReader(updBody)))
	if wUpd.Code != http.StatusOK {
		t.Fatalf("PUT camera rename+push failed: %d %s", wUpd.Code, wUpd.Body.String())
	}
	var updResp struct {
		Name       string   `json:"name"`
		MACAddress string   `json:"macAddress"`
		Pushed     bool     `json:"pushed"`
		Methods    []string `json:"methods"`
		Warning    string   `json:"warning"`
	}
	_ = json.Unmarshal(wUpd.Body.Bytes(), &updResp)
	if updResp.Name != "Entryway" || updResp.MACAddress != "00:40:7F:DE:AD:01" || !updResp.Pushed || len(updResp.Methods) != 2 {
		t.Fatalf("unexpected rename+push resp: %+v raw=%s", updResp, wUpd.Body.String())
	}

	// Unreachable camera push MUST STILL save name in SQLite without failing!
	wFailPush := httptest.NewRecorder()
	h.ServeHTTP(wFailPush, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/driveway", strings.NewReader(`{"name":"Rear Yard","ip":"127.0.0.1","onvifPort":1,"pushNameToCamera":true}`)))
	if wFailPush.Code != http.StatusOK || !strings.Contains(wFailPush.Body.String(), `"pushed":false`) || !strings.Contains(wFailPush.Body.String(), `"Rear Yard"`) {
		t.Fatalf("expected graceful local save with pushed=false on unreachable camera, got %d %s", wFailPush.Code, wFailPush.Body.String())
	}

	// 15. Live Camera Health Status + recordingActive on GET /api/v1/cameras
	wCams := httptest.NewRecorder()
	h.ServeHTTP(wCams, httptest.NewRequest(http.MethodGet, "/api/v1/cameras", nil))
	if wCams.Code != http.StatusOK {
		t.Fatalf("GET cameras failed: %d", wCams.Code)
	}
	var camsResp struct {
		Cameras []models.Camera `json:"cameras"`
	}
	_ = json.Unmarshal(wCams.Body.Bytes(), &camsResp)
	if len(camsResp.Cameras) != 2 || camsResp.Cameras[0].Status != "online" || !camsResp.Cameras[0].RecordingActive {
		t.Fatalf("expected live camera health fields populated, got %+v", camsResp.Cameras)
	}
}

func TestCameraLiveHealthStates(t *testing.T) {
	mockG2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/streams" {
			_, _ = io.WriteString(w, `{
				"cam-green": {"producers": [{"medias": ["video/hevc"], "recv": 12345}]},
				"cam-amber-off": {"producers": []},
				"cam-amber-rec": {"producers": [{"medias": ["video/hevc"], "recv": 999}]},
				"cam-red": {"producers": [{"medias": [], "recv": 0}]}
			}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockG2.Close()

	hw := &models.HardwareProfile{
		ID: "low-power-nas", DefaultModeID: "recorder-only", ActiveModeID: "recorder-only",
		AvailableModes: []models.ComputeMode{{ID: "recorder-only"}},
	}
	srv, h, _ := setupTestServer(t, hw)
	srv.cfg.DisableGo2RTC = false
	srv.cfg.Go2RTCAPIURL = mockG2.URL
	srv.cfg.DisableRec = false
	srv.startedAt = time.Now().Add(-5 * time.Minute)

	// Seed 4 cameras representing every live health dot state
	_ = srv.store.UpsertCamera(&models.Camera{ID: "cam-green", Name: "Entryway", MainURL: "rtsp://192.168.50.17/main", Recording: models.CameraRecording{Mode: "continuous", StreamTier: "dual"}})
	_ = srv.store.UpsertCamera(&models.Camera{ID: "cam-amber-off", Name: "Study", MainURL: "rtsp://192.168.50.18/main", Recording: models.CameraRecording{Mode: "off"}})
	_ = srv.store.UpsertCamera(&models.Camera{ID: "cam-amber-rec", Name: "Patio", MainURL: "rtsp://192.168.50.19/main", Recording: models.CameraRecording{Mode: "continuous", StreamTier: "main"}})
	_ = srv.store.UpsertCamera(&models.Camera{ID: "cam-red", Name: "Barn", MainURL: "rtsp://192.168.50.20/main", Recording: models.CameraRecording{Mode: "continuous", StreamTier: "main"}})

	// Inject deterministic recorder worker states covering all 3 health dot colors (Green / Amber / Red)
	srv.rec.SetWorkerStateForTest("cam-green", "main", 0)
	srv.rec.SetWorkerStateForTest("cam-green", "sub", 0)
	srv.rec.SetWorkerStateForTest("cam-amber-rec", "main", 1)
	srv.rec.SetWorkerStateForTest("cam-red", "main", 3)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/cameras", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/cameras failed: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Cameras []models.Camera `json:"cameras"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	byID := map[string]models.Camera{}
	for _, c := range resp.Cameras {
		byID[c.ID] = c
	}
	if byID["cam-green"].Status != "online" || !byID["cam-green"].RecordingActive {
		t.Fatalf("cam-green expected online + recordingActive=true (Green), got %+v", byID["cam-green"])
	}
	if byID["cam-amber-off"].Status != "online" || byID["cam-amber-off"].RecordingActive {
		t.Fatalf("cam-amber-off expected online + recordingActive=false (Amber), got %+v", byID["cam-amber-off"])
	}
	if byID["cam-amber-rec"].Status != "degraded" || byID["cam-amber-rec"].RecordingActive {
		t.Fatalf("cam-amber-rec expected degraded + recordingActive=false (Amber), got %+v", byID["cam-amber-rec"])
	}
	if byID["cam-red"].Status != "offline" || byID["cam-red"].RecordingActive {
		t.Fatalf("cam-red expected offline + recordingActive=false (Red), got %+v", byID["cam-red"])
	}

	// Verify POST /api/v1/cameras injects username:password@ into RTSP URLs, normalizes onvifPort=554->80, and defaults streamTier=dual
	addBody := `{"name":"North Gate","ip":"192.168.50.11","onvifPort":554,"username":"admin","password":"TestPass1","mainUrl":"rtsp://192.168.50.11:554/cam/realmonitor?channel=1&subtype=0","subUrl":"rtsp://192.168.50.11:554/cam/realmonitor?channel=1&subtype=1"}`
	wAdd := httptest.NewRecorder()
	h.ServeHTTP(wAdd, httptest.NewRequest(http.MethodPost, "/api/v1/cameras", strings.NewReader(addBody)))
	if wAdd.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/cameras failed: %d %s", wAdd.Code, wAdd.Body.String())
	}
	savedFL, _ := srv.store.GetCamera("north-gate")
	if savedFL == nil || savedFL.OnvifPort != 80 || savedFL.Recording.StreamTier != "dual" ||
		!strings.Contains(savedFL.MainURL, "admin:TestPass1@192.168.50.11") ||
		!strings.Contains(savedFL.SubURL, "admin:TestPass1@192.168.50.11") {
		t.Fatalf("expected creds injected, onvifPort=80, streamTier=dual; got %+v", savedFL)
	}

	// Verify PUT /api/v1/cameras/{id} credential update rewrites embedded RTSP creds AND rename without password preserves password!
	wCred := httptest.NewRecorder()
	h.ServeHTTP(wCred, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/north-gate", strings.NewReader(`{"username":"viewer2","password":"NewSecret99"}`)))
	if wCred.Code != http.StatusOK {
		t.Fatalf("PUT credentials failed: %d %s", wCred.Code, wCred.Body.String())
	}
	afterCred, _ := srv.store.GetCamera("north-gate")
	if afterCred == nil || afterCred.Username != "viewer2" || afterCred.Password != "NewSecret99" ||
		!strings.Contains(afterCred.MainURL, "viewer2:NewSecret99@192.168.50.11") ||
		!strings.Contains(afterCred.SubURL, "viewer2:NewSecret99@192.168.50.11") {
		t.Fatalf("expected embedded RTSP creds rewritten, got %+v", afterCred)
	}
	// Rename without password MUST preserve existing password!
	wRen := httptest.NewRecorder()
	h.ServeHTTP(wRen, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/north-gate", strings.NewReader(`{"name":"North Gate Porch"}`)))
	if wRen.Code != http.StatusOK {
		t.Fatalf("PUT rename failed: %d %s", wRen.Code, wRen.Body.String())
	}
	afterRen, _ := srv.store.GetCamera("north-gate")
	if afterRen == nil || afterRen.Name != "North Gate Porch" || afterRen.Password != "NewSecret99" || afterRen.GridFit != "stretch" {
		t.Fatalf("expected rename to preserve password and default gridFit=stretch, got %+v", afterRen)
	}

	// Verify per-camera gridFit ("stretch" | "fit" | "crop") partial update preserves password & streams and rejects invalid values
	wGFBad := httptest.NewRecorder()
	h.ServeHTTP(wGFBad, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/north-gate", strings.NewReader(`{"gridFit":"zoom"}`)))
	if wGFBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid gridFit, got %d %s", wGFBad.Code, wGFBad.Body.String())
	}
	wGF := httptest.NewRecorder()
	h.ServeHTTP(wGF, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/north-gate", strings.NewReader(`{"gridFit":"fit"}`)))
	if wGF.Code != http.StatusOK || !strings.Contains(wGF.Body.String(), `"gridFit":"fit"`) {
		t.Fatalf("PUT gridFit=fit failed: %d %s", wGF.Code, wGF.Body.String())
	}
	wGFCrop := httptest.NewRecorder()
	h.ServeHTTP(wGFCrop, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/north-gate", strings.NewReader(`{"gridFit":"crop"}`)))
	if wGFCrop.Code != http.StatusOK || !strings.Contains(wGFCrop.Body.String(), `"gridFit":"crop"`) {
		t.Fatalf("PUT gridFit=crop failed: %d %s", wGFCrop.Code, wGFCrop.Body.String())
	}
	afterGF, _ := srv.store.GetCamera("north-gate")
	if afterGF == nil || afterGF.GridFit != "crop" || afterGF.Password != "NewSecret99" {
		t.Fatalf("expected gridFit=crop with password preserved, got %+v", afterGF)
	}

	// Verify 24h /api/v1/timeline returns >500 events (never truncated at 200/500!) in ascending start_ms order
	evDate := "2026-12-23"
	evDayStart, _ := time.ParseInLocation("2006-01-02", evDate, time.Local)
	for i := 0; i < 550; i++ {
		stMS := evDayStart.Add(time.Duration(i*60) * time.Second).UnixMilli()
		_ = srv.store.InsertEvent(&models.Event{
			ID:          "evt-bulk-" + strconv.Itoa(i),
			CameraID:    "north-gate",
			DateISO:     evDate,
			StartMS:     stMS,
			EndMS:       stMS + 3000,
			DurationSec: 3,
			Category:    "motion",
			Title:       "Motion on North Gate",
		})
	}
	wBulk := httptest.NewRecorder()
	h.ServeHTTP(wBulk, httptest.NewRequest(http.MethodGet, "/api/v1/timeline?date="+evDate+"&cameras=north-gate&compact=1", nil))
	if wBulk.Code != http.StatusOK {
		t.Fatalf("bulk timeline failed: %d %s", wBulk.Code, wBulk.Body.String())
	}
	var bulkResp struct {
		Events      []models.Event `json:"events"`
		TotalEvents int            `json:"totalEvents"`
	}
	if err := json.Unmarshal(wBulk.Body.Bytes(), &bulkResp); err != nil {
		t.Fatalf("decode bulk timeline failed: %v", err)
	}
	if bulkResp.TotalEvents != 550 || len(bulkResp.Events) != 550 {
		t.Fatalf("expected all 550 events returned without 500-cap truncation, got total=%d len=%d", bulkResp.TotalEvents, len(bulkResp.Events))
	}
	if bulkResp.Events[0].StartMS >= bulkResp.Events[549].StartMS {
		t.Fatalf("expected timeline events ordered ascending by start_ms")
	}
}

func TestLayoutPrefsSyncAndCaps(t *testing.T) {
	hw := &models.HardwareProfile{
		ID: "low-power-nas", DefaultModeID: "recorder-only", ActiveModeID: "recorder-only",
		AvailableModes: []models.ComputeMode{{ID: "recorder-only"}},
	}
	srv, h, _ := setupTestServer(t, hw)

	// Seed 6 cameras
	for i := 1; i <= 6; i++ {
		id := "cam-" + strconv.Itoa(i)
		_ = srv.store.UpsertCamera(&models.Camera{
			ID:      id,
			Name:    "Cam " + strconv.Itoa(i),
			MainURL: "rtsp://192.168.50.1" + strconv.Itoa(i) + "/main",
		})
	}

	// PUT custom 2x2 order with duplicate, invalid ID, and 5th camera (must dedupe, prune invalid, cap at 4)
	wPut := httptest.NewRecorder()
	body := `{"layoutCameraSets":{"4":["cam-5","cam-2","cam-5","missing-id","cam-1","cam-6","cam-3"]}}`
	h.ServeHTTP(wPut, httptest.NewRequest(http.MethodPut, "/api/v1/layout-prefs", strings.NewReader(body)))
	if wPut.Code != http.StatusOK {
		t.Fatalf("PUT layout-prefs failed: %d %s", wPut.Code, wPut.Body.String())
	}

	// Partial PUT for 4x4 must preserve "4" and save "16"
	wPut16 := httptest.NewRecorder()
	body16 := `{"layoutCameraSets":{"16":["cam-6","cam-5","cam-4","cam-3","cam-2","cam-1"]}}`
	h.ServeHTTP(wPut16, httptest.NewRequest(http.MethodPut, "/api/v1/layout-prefs", strings.NewReader(body16)))
	if wPut16.Code != http.StatusOK {
		t.Fatalf("PUT layout-prefs 16 failed: %d %s", wPut16.Code, wPut16.Body.String())
	}

	// GET must return exact custom order for both "4" and "16" with non-zero updatedAtMs
	wGet := httptest.NewRecorder()
	h.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "/api/v1/layout-prefs", nil))
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET layout-prefs failed: %d %s", wGet.Code, wGet.Body.String())
	}
	var got models.LayoutPrefs
	if err := json.Unmarshal(wGet.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode layout-prefs failed: %v", err)
	}
	if got.UpdatedAtMs <= 0 {
		t.Fatalf("expected updatedAtMs > 0, got %d", got.UpdatedAtMs)
	}
	want4 := []string{"cam-5", "cam-2", "cam-1", "cam-6"}
	if len(got.LayoutCameraSets["4"]) != len(want4) {
		t.Fatalf("expected 4 cams in 2x2 set, got %v", got.LayoutCameraSets["4"])
	}
	for i := range want4 {
		if got.LayoutCameraSets["4"][i] != want4[i] {
			t.Fatalf("2x2 slot %d: want %s, got %s (full=%v)", i, want4[i], got.LayoutCameraSets["4"][i], got.LayoutCameraSets["4"])
		}
	}
	if len(got.LayoutCameraSets["16"]) != 6 || got.LayoutCameraSets["16"][0] != "cam-6" || got.LayoutCameraSets["16"][5] != "cam-1" {
		t.Fatalf("unexpected 4x4 set: %v", got.LayoutCameraSets["16"])
	}
}

func TestSecurityPerfAndNewContracts(t *testing.T) {
	hw := &models.HardwareProfile{
		ID: "low-power-nas", DefaultModeID: "recorder-only", ActiveModeID: "recorder-only",
		AvailableModes: []models.ComputeMode{{ID: "recorder-only"}},
	}
	srv, h, _ := setupTestServer(t, hw)

	// 1. Block RCE/SSRF schemes, camera IP SSRF, and snapshotUrl SSRF
	for _, bad := range []string{
		`{"name":"Evil","mainUrl":"exec:id"}`,
		`{"name":"Evil2","mainUrl":"file:///etc/passwd"}`,
		`{"name":"Evil3","mainUrl":"http://127.0.0.1:1984/api/config"}`,
		`{"name":"Evil4","mainUrl":"http://localhost.:1984/api/config"}`,
		`{"name":"Evil5","mainUrl":"http://foo.localhost:1984/api/config"}`,
		`{"name":"Evil6","mainUrl":"http://2130706433:1984/api/config"}`,
		`{"name":"EvilIP1","ip":"127.0.0.1","mainUrl":"rtsp://192.168.50.10/main"}`,
		`{"name":"EvilIP2","ip":"169.254.169.254","mainUrl":"rtsp://192.168.50.10/main"}`,
		`{"name":"EvilSnap","snapshotUrl":"http://127.0.0.1:1984/api/config","mainUrl":"rtsp://192.168.50.10/main"}`,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/cameras", strings.NewReader(bad)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 rejecting dangerous payload %s, got %d %s", bad, w.Code, w.Body.String())
		}
	}
	wSSRF := httptest.NewRecorder()
	h.ServeHTTP(wSSRF, httptest.NewRequest(http.MethodPost, "/api/v1/cameras/test-stream", strings.NewReader(`{"url":"file:///etc/passwd"}`)))
	if wSSRF.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting file:// in test-stream, got %d", wSSRF.Code)
	}

	// 2. Dynamic CORS rejects untrusted public, null, and arbitrary file:/// origins on mutations, allows exact file:// and LAN
	for _, badOrig := range []string{"https://evil.example.com", "null", "file:///tmp/evil.html"} {
		reqEvil := httptest.NewRequest(http.MethodPost, "/api/v1/cameras", strings.NewReader(`{"name":"X","mainUrl":"rtsp://192.168.1.90/main"}`))
		reqEvil.Header.Set("Origin", badOrig)
		wEvil := httptest.NewRecorder()
		h.ServeHTTP(wEvil, reqEvil)
		if wEvil.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for untrusted Origin %q on mutation, got %d", badOrig, wEvil.Code)
		}
	}
	reqSame := httptest.NewRequest(http.MethodPut, "/api/v1/cameras/bulk", strings.NewReader(`{"gridFit":"stretch"}`))
	reqSame.Host = "nvr.local:8090"
	reqSame.Header.Set("Origin", "http://nvr.local:8090")
	wSame := httptest.NewRecorder()
	h.ServeHTTP(wSame, reqSame)
	if wSame.Code != http.StatusOK || wSame.Header().Get("Access-Control-Allow-Origin") != "http://nvr.local:8090" {
		t.Fatalf("expected same-origin LAN hostname mutation allowed, got %d hdr=%v", wSame.Code, wSame.Header())
	}
	reqTV := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	reqTV.Header.Set("Origin", "file://")
	wTV := httptest.NewRecorder()
	h.ServeHTTP(wTV, reqTV)
	if wTV.Header().Get("Access-Control-Allow-Origin") != "*" || wTV.Header().Get("Access-Control-Max-Age") != "86400" || wTV.Header().Get("X-Content-Type-Options") != "nosniff" || wTV.Header().Get("Server-Timing") == "" {
		t.Fatalf("missing TV CORS/security/Server-Timing headers: %v", wTV.Header())
	}

	// 3. Camera password redaction in GET /api/v1/cameras + preservation on PUT echoing redacted URL
	wAdd := httptest.NewRecorder()
	h.ServeHTTP(wAdd, httptest.NewRequest(http.MethodPost, "/api/v1/cameras", strings.NewReader(`{"id":"porch","name":"Porch","username":"admin","password":"TopSecret99","mainUrl":"rtsp://192.168.50.50:554/main","subUrl":"rtsp://192.168.50.50:554/sub"}`)))
	if wAdd.Code != http.StatusCreated {
		t.Fatalf("add cam failed: %d %s", wAdd.Code, wAdd.Body.String())
	}
	if strings.Contains(wAdd.Body.String(), "TopSecret99") {
		t.Fatalf("plaintext camera password leaked in POST response: %s", wAdd.Body.String())
	}
	wGet := httptest.NewRecorder()
	h.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "/api/v1/cameras", nil))
	if strings.Contains(wGet.Body.String(), "TopSecret99") || !strings.Contains(wGet.Body.String(), "admin:***@") {
		t.Fatalf("expected redacted password in GET /cameras, got: %s", wGet.Body.String())
	}
	// Echoing redacted URL on rename MUST NOT clobber stored DB credentials!
	wPutRed := httptest.NewRecorder()
	h.ServeHTTP(wPutRed, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/porch", strings.NewReader(`{"name":"Front Porch","mainUrl":"rtsp://admin:***@192.168.50.50:554/main"}`)))
	if wPutRed.Code != http.StatusOK {
		t.Fatalf("PUT rename w/ redacted URL failed: %d %s", wPutRed.Code, wPutRed.Body.String())
	}
	if dbCam, _ := srv.store.GetCamera("porch"); dbCam == nil || !strings.Contains(dbCam.MainURL, "admin:TopSecret99@") {
		t.Fatalf("redacted PUT clobbered stored password: %+v", dbCam)
	}

	// 4. Bootstrap, Rev, ETag 304, Gzip, Healthz, Readyz, Diagnostics & Bulk Cameras
	reqBoot := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	reqBoot.Header.Set("Accept-Encoding", "gzip")
	wBoot := httptest.NewRecorder()
	h.ServeHTTP(wBoot, reqBoot)
	if wBoot.Code != http.StatusOK || wBoot.Header().Get("Content-Encoding") != "gzip" || wBoot.Header().Get("ETag") == "" {
		t.Fatalf("bootstrap gzip/ETag failed: code=%d hdr=%v", wBoot.Code, wBoot.Header())
	}
	gr, err := gzip.NewReader(bytes.NewReader(wBoot.Body.Bytes()))
	if err != nil {
		t.Fatalf("invalid gzip body: %v", err)
	}
	rawBoot, _ := io.ReadAll(gr)
	_ = gr.Close()
	if !strings.Contains(string(rawBoot), `"serverVersion":"`+ServerVersion+`"`) || !strings.Contains(string(rawBoot), `"layoutPrefs"`) {
		t.Fatalf("unexpected bootstrap JSON: %s", string(rawBoot))
	}
	// Second bootstrap with If-None-Match returns 304 Not Modified!
	reqBoot304 := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap", nil)
	reqBoot304.Header.Set("If-None-Match", wBoot.Header().Get("ETag"))
	wBoot304 := httptest.NewRecorder()
	h.ServeHTTP(wBoot304, reqBoot304)
	if wBoot304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on bootstrap ETag match, got %d", wBoot304.Code)
	}

	// /api/v1/rev ETag -> 304
	wRev := httptest.NewRecorder()
	h.ServeHTTP(wRev, httptest.NewRequest(http.MethodGet, "/api/v1/rev", nil))
	if wRev.Code != http.StatusOK || wRev.Header().Get("ETag") == "" {
		t.Fatalf("rev failed: %d %s", wRev.Code, wRev.Body.String())
	}
	reqRev304 := httptest.NewRequest(http.MethodGet, "/api/v1/rev", nil)
	reqRev304.Header.Set("If-None-Match", wRev.Header().Get("ETag"))
	wRev304 := httptest.NewRecorder()
	h.ServeHTTP(wRev304, reqRev304)
	if wRev304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on rev ETag match, got %d", wRev304.Code)
	}

	// Timeline omits dead cameraEvents by default, caches repeat hits in RAM, and returns 304 on repeat
	pastDate := time.Now().AddDate(0, 0, -2).Format("2006-01-02")
	timelineURL := "/api/v1/timeline?date=" + pastDate + "&compact=1&cameras=porch,driveway"
	wTL := httptest.NewRecorder()
	h.ServeHTTP(wTL, httptest.NewRequest(http.MethodGet, timelineURL, nil))
	if wTL.Code != http.StatusOK || strings.Contains(wTL.Body.String(), `"cameraEvents"`) || !strings.Contains(wTL.Header().Get("Cache-Control"), "max-age=300") || wTL.Header().Get("X-Sauron-Timeline-Cache") != "miss" {
		t.Fatalf("timeline contract check failed: code=%d cc=%q cache=%q body=%s", wTL.Code, wTL.Header().Get("Cache-Control"), wTL.Header().Get("X-Sauron-Timeline-Cache"), wTL.Body.String())
	}
	wTLHit := httptest.NewRecorder()
	h.ServeHTTP(wTLHit, httptest.NewRequest(http.MethodGet, timelineURL, nil))
	if wTLHit.Code != http.StatusOK || wTLHit.Header().Get("X-Sauron-Timeline-Cache") != "hit" {
		t.Fatalf("expected RAM timeline cache hit on repeat GET, got code=%d cache=%q", wTLHit.Code, wTLHit.Header().Get("X-Sauron-Timeline-Cache"))
	}
	reqTL304 := httptest.NewRequest(http.MethodGet, timelineURL, nil)
	reqTL304.Header.Set("If-None-Match", wTL.Header().Get("ETag"))
	wTL304 := httptest.NewRecorder()
	h.ServeHTTP(wTL304, reqTL304)
	if wTL304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on timeline ETag match, got %d", wTL304.Code)
	}

	// Healthz, Readyz, Diagnostics, Bandwidth, Recording Stats, System Metrics & Bulk update
	for _, ep := range []string{"/api/v1/healthz", "/api/v1/readyz", "/api/v1/system/diagnostics", "/api/v1/system/bandwidth", "/api/v1/system/recording-stats", "/api/v1/system/metrics"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, ep, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("endpoint %s failed: %d %s", ep, w.Code, w.Body.String())
		}
		if ep == "/api/v1/system/bandwidth" {
			if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"windowSec":60`) || !strings.Contains(w.Body.String(), `"health":`) {
				t.Fatalf("unexpected bandwidth payload/headers: cc=%q body=%s", w.Header().Get("Cache-Control"), w.Body.String())
			}
		}
		if ep == "/api/v1/system/recording-stats" {
			if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"disk":`) || !strings.Contains(w.Body.String(), `"recorder":`) || !strings.Contains(w.Body.String(), `"daily":`) {
				t.Fatalf("unexpected recording-stats payload/headers: cc=%q body=%s", w.Header().Get("Cache-Control"), w.Body.String())
			}
		}
		if ep == "/api/v1/system/metrics" {
			if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"system":`) || !strings.Contains(w.Body.String(), `"viewers":`) || !strings.Contains(w.Body.String(), `"caches":`) || !strings.Contains(w.Body.String(), `"routes":`) {
				t.Fatalf("unexpected system metrics payload/headers: cc=%q body=%s", w.Header().Get("Cache-Control"), w.Body.String())
			}
			var mResp struct {
				Routes []struct {
					Route string `json:"route"`
					Count uint64 `json:"count"`
				} `json:"routes"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &mResp); err != nil || len(mResp.Routes) == 0 || mResp.Routes[0].Count == 0 {
				t.Fatalf("expected non-zero route request counts in /api/v1/system/metrics, got %+v err=%v", mResp.Routes, err)
			}
		}
	}
	// 4b. Media containment must NEVER allow serving SQLite DB files under DataDir!
	if _, ok := srv.containedMediaPath(srv.cfg.DBPath); ok {
		t.Fatalf("CRITICAL: containedMediaPath permitted access to SQLite DB path %s", srv.cfg.DBPath)
	}
	// 4c. Static HTML must emit Content-Security-Policy header
	wHTML := httptest.NewRecorder()
	h.ServeHTTP(wHTML, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(wHTML.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("expected CSP header on HTML response, got %q", wHTML.Header().Get("Content-Security-Policy"))
	}
	wBulk := httptest.NewRecorder()
	h.ServeHTTP(wBulk, httptest.NewRequest(http.MethodPut, "/api/v1/cameras/bulk", strings.NewReader(`{"gridFit":"fit"}`)))
	if wBulk.Code != http.StatusOK || !strings.Contains(wBulk.Body.String(), `"updatedCount":1`) {
		t.Fatalf("bulk update failed: %d %s", wBulk.Code, wBulk.Body.String())
	}

	// 5. SVG Avatar escaping & UTF-8 safety
	_ = srv.store.UpsertPerson(&models.Person{ID: "p-xss", Name: "<script>alert(1)</script>"})
	wAv := httptest.NewRecorder()
	h.ServeHTTP(wAv, httptest.NewRequest(http.MethodGet, "/api/v1/people/p-xss/avatar", nil))
	if wAv.Code != http.StatusOK || !strings.Contains(wAv.Body.String(), "&lt;") || wAv.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("SVG avatar hardening failed: %d %q hdr=%v", wAv.Code, wAv.Body.String(), wAv.Header())
	}
}
