package go2rtc

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sauron-nvr/internal/config"
	"sauron-nvr/internal/models"
)

func TestIndoorTalkReservation(t *testing.T) {
	cam := models.Camera{Brand: "LOREX", Model: "LNB8105X"}
	raw := "rtsp://192.168.0.5/cam/realmonitor?channel=1&subtype=1#timeout=10"
	if got := receiveURL(cam, raw+"#backchannel=1"); got != raw+"#backchannel=0" {
		t.Fatal("receive session must leave the speaker available")
	}
	if receiveURL(models.Camera{}, raw) != raw {
		t.Fatal("unrelated stream changed")
	}
}

func TestBuildYAMLHardenedAndPreservesCustomStreams(t *testing.T) {
	dir := t.TempDir()
	customPath := filepath.Join(dir, "go2rtc.custom.yaml")
	customYAML := "streams:\n  legacy_cam:\n    - rtsp://192.168.1.99:554/stream1\n"
	if err := os.WriteFile(customPath, []byte(customYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Go2RTCConfig: filepath.Join(dir, "go2rtc.yaml"),
		Go2RTCCustom: customPath,
		Go2RTCWebRTC: 8555,
	}
	mgr := NewManager(cfg)

	cams := []models.Camera{
		{
			ID:        "front-porch",
			Name:      "Front Porch",
			MainURL:   "rtsp://192.168.1.40:554/cam/realmonitor?channel=1&amp;subtype=0",
			SubURL:    "rtsp://192.168.1.40:554/cam/realmonitor?channel=1&amp;subtype=1",
			Recording: models.CameraRecording{Audio: true},
		},
		{
			ID:      "evil-exec",
			MainURL: "exec:sh -c id",
		},
	}
	out, err := mgr.BuildYAML(cams)
	if err != nil {
		t.Fatalf("BuildYAML failed: %v", err)
	}
	s := string(out)
	if strings.Contains(s, "&amp;") || strings.Contains(s, "origin:") || strings.Contains(s, "evil-exec") || strings.Contains(s, "exec:") || strings.Contains(s, "#video=h264") {
		t.Fatalf("expected hardened YAML without &amp;, origin:*, exec:, or #video=h264, got:\n%s", s)
	}
	for _, want := range []string{
		"127.0.0.1:1984",
		"127.0.0.1:8554",
		"legacy_cam",
		"front-porch",
		"front-porch_sub",
		"channel=1&subtype=0",
		"ffmpeg:front-porch#audio=aac#raw=-ar 48000 -ac 2",
		":8555",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected YAML to contain %q, got:\n%s", want, s)
		}
	}

	// Verify streamSourcesFor matrix & SDP audio parsing (no video transcoding fallback!)
	if got := strings.Join(streamSourcesFor("cam1_sub", "rtsp://192.168.50.10/sub", true, true), "|"); got != "rtsp://192.168.50.10/sub" {
		t.Fatalf("unexpected _sub sources (must pass through native video only): %s", got)
	}
	if got := strings.Join(streamSourcesFor("cam1", "rtsp://192.168.50.10/main", true, false), "|"); got != "rtsp://192.168.50.10/main|ffmpeg:cam1#audio=aac#raw=-ar 48000 -ac 2" {
		t.Fatalf("unexpected main audio sources (must NOT emit #video=h264): %s", got)
	}
	if info := ParseSDPAudioInfo("v=0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H265/90000\r\n"); info.HasAudio || info.IsAAC {
		t.Fatalf("expected video-only SDP, got %+v", info)
	}
	if info := ParseSDPAudioInfo("v=0\r\nm=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\n"); !info.HasAudio || info.IsAAC {
		t.Fatalf("expected G.711A SDP, got %+v", info)
	}
	if info := ParseSDPAudioInfo("v=0\r\nm=audio 0 RTP/AVP 97\r\na=rtpmap:97 MPEG4-GENERIC/48000\r\n"); !info.HasAudio || !info.IsAAC {
		t.Fatalf("expected native AAC SDP, got %+v", info)
	}

	// Verify SyncConfig audio auto-probe + 0o600 file perms
	mgr.audioProbeFn = func(_ context.Context, rawURL string) (AudioInfo, bool) {
		switch {
		case strings.Contains(rawURL, ".11:"):
			return AudioInfo{HasAudio: false, IsAAC: false}, true
		case strings.Contains(rawURL, ".12:"):
			return AudioInfo{HasAudio: true, IsAAC: true}, true
		default:
			return AudioInfo{HasAudio: true, IsAAC: false}, true
		}
	}
	err = mgr.SyncConfig([]models.Camera{
		{ID: "cam-video-only", MainURL: "rtsp://192.168.50.11:554/main", SubURL: "rtsp://192.168.50.11:554/sub", Recording: models.CameraRecording{Audio: true}},
		{ID: "cam-native-aac", MainURL: "rtsp://192.168.50.12:554/main", SubURL: "rtsp://192.168.50.12:554/sub", Recording: models.CameraRecording{Audio: true}},
		{ID: "cam-with-audio", MainURL: "rtsp://192.168.50.10:554/main", SubURL: "rtsp://192.168.50.10:554/sub", Recording: models.CameraRecording{Audio: true}},
	})
	if err != nil {
		t.Fatalf("SyncConfig failed: %v", err)
	}
	st, err := os.Stat(cfg.Go2RTCConfig)
	if err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Fatalf("expected 0600 perms on go2rtc.yaml, got %v err=%v", st.Mode().Perm(), err)
	}
	written, _ := os.ReadFile(cfg.Go2RTCConfig)
	ws := string(written)
	if strings.Contains(ws, "ffmpeg:cam-video-only#audio=aac") || strings.Contains(ws, "ffmpeg:cam-native-aac#audio=aac") || strings.Contains(ws, "cam-with-audio_sub#audio=aac") {
		t.Fatalf("unexpected #audio=aac transcoder:\n%s", ws)
	}
	if !mgr.HasNativeAAC("rtsp://192.168.50.12:554/main") || mgr.HasNativeAAC("rtsp://192.168.50.10:554/main") {
		t.Fatalf("unexpected HasNativeAAC results")
	}
	if !strings.Contains(ws, "ffmpeg:cam-with-audio#audio=aac#raw=-ar 48000 -ac 2") {
		t.Fatalf("expected G.711A main AAC transcoder:\n%s", ws)
	}
}

func TestBuildYAMLCustomListenAddresses(t *testing.T) {
	cfg := &config.Config{
		HAEnabled:    true,
		Go2RTCWebRTC: 8555,
	}
	mgr := NewManager(cfg)

	out, err := mgr.BuildYAML([]models.Camera{
		{ID: "cam1", Name: "North Gate", MainURL: "rtsp://192.168.50.14:554/cam/realmonitor?channel=1&subtype=0", SubURL: "rtsp://192.168.50.14:554/cam/realmonitor?channel=1&subtype=1"},
		{ID: "evil-exec", MainURL: "exec:sh -c id"},
	})
	if err != nil {
		t.Fatalf("BuildYAML failed: %v", err)
	}
	s := string(out)
	if strings.Contains(s, "127.0.0.1:8554") || strings.Contains(s, "origin:") || strings.Contains(s, "evil-exec") || strings.Contains(s, "exec:") {
		t.Fatalf("expected HA-enabled YAML with loopback API, LAN RTSP, and no exec: camera URLs, got:\n%s", s)
	}
	for _, want := range []string{"listen: 127.0.0.1:1984", "listen: :8554", "listen: :8555", "- exec"} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected YAML to contain %q, got:\n%s", want, s)
		}
	}
	if sd, ok := mgr.resolveHAStream("north_gate_camera"); !ok || sd != "cam1_sub" {
		t.Fatalf("expected north_gate_camera -> cam1_sub, got %q (%v)", sd, ok)
	}
	if hd, ok := mgr.resolveHAStream("north_gate_camera_hd"); !ok || hd != "cam1" {
		t.Fatalf("expected north_gate_camera_hd -> cam1, got %q (%v)", hd, ok)
	}
}

func TestWSOriginAndSnapTargetGuards(t *testing.T) {
	for _, badOrig := range []string{"null", "file:///etc/passwd", "https://evil.example.com"} {
		req := httptest.NewRequest(http.MethodGet, "/api/stream/mse?src=cam1", nil)
		req.Host = "192.168.50.5:8090"
		req.Header.Set("Origin", badOrig)
		if isAllowedWSOrigin(req) {
			t.Fatalf("expected WS Origin %q rejected", badOrig)
		}
	}
	for _, goodOrig := range []string{"", "file://", "file://com.sauron.nvr.tv", "file://com.sauron.nvr.tv-webos", "http://192.168.50.5:8090", "http://nvr.local:8090"} {
		req := httptest.NewRequest(http.MethodGet, "/api/stream/mse?src=cam1", nil)
		req.Host = "192.168.50.5:8090"
		req.Header.Set("Origin", goodOrig)
		if !isAllowedWSOrigin(req) {
			t.Fatalf("expected WS Origin %q allowed", goodOrig)
		}
	}
	mgr := NewManager(&config.Config{})
	if tgt := mgr.buildSnapTarget(models.Camera{SnapshotURL: "http://127.0.0.1:1984/api/config"}); tgt != nil {
		t.Fatalf("expected loopback snapshot URL blocked by default, got %+v", tgt)
	}
	if tgt := mgr.buildSnapTarget(models.Camera{SnapshotURL: "http://169.254.169.254/latest/meta-data/"}); tgt != nil {
		t.Fatalf("expected link-local snapshot URL blocked, got %+v", tgt)
	}
}

func TestProxiesAndSecurityAllowlists(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	fakeGo2RTC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config":
			_, _ = w.Write([]byte("SECRET_CREDS"))
		case "/api/webrtc":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/sdp")
			_, _ = w.Write([]byte("v=0\r\na=answer-for:" + string(body)))
		case "/api/ws":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			for {
				mt, msg, err := conn.ReadMessage()
				if err != nil || conn.WriteMessage(mt, msg) != nil {
					return
				}
			}
		case "/api/stream.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n/api/hls/playlist.m3u8?id=1\n"))
		case "/api/hls/segment.ts":
			_, _ = w.Write([]byte("SEG:" + r.URL.RawQuery))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeGo2RTC.Close()

	mgr := NewManager(&config.Config{Go2RTCAPIURL: fakeGo2RTC.URL})

	// Security: block /api/stream/hls/config traversal and src=exec:... RCE!
	for _, badPath := range []string{"/api/stream/hls/config", "/api/stream/hls/api/config", "/api/stream/hls/hls/../config", "/api/stream/hls/streams"} {
		rec := httptest.NewRecorder()
		mgr.HandleHLS(rec, httptest.NewRequest(http.MethodGet, badPath, nil))
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusBadRequest {
			t.Fatalf("expected %s blocked (400/403), got %d body=%q", badPath, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "SECRET_CREDS") {
			t.Fatalf("CRITICAL: HandleHLS leaked /api/config via %s", badPath)
		}
	}
	for _, badSrc := range []string{"exec:id", "http://169.254.169.254/latest", "ffmpeg:foo#raw=-v", "../etc"} {
		rec := httptest.NewRecorder()
		mgr.HandleSnapshot(rec, httptest.NewRequest(http.MethodGet, "/api/stream/snapshot?src="+badSrc, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected invalid src %q rejected with 400, got %d", badSrc, rec.Code)
		}
	}

	// 1. WebRTC proxy
	rec := httptest.NewRecorder()
	mgr.HandleWebRTC(rec, httptest.NewRequest(http.MethodPost, "/api/stream/webrtc?src=driveway", strings.NewReader("v=0-offer")))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "a=answer-for:v=0-offer") {
		t.Fatalf("WebRTC proxy failed: %d %q", rec.Code, rec.Body.String())
	}

	// 2. HLS playlist URL rewrite + segment query param forwarding (MUST preserve &n=!)
	rec = httptest.NewRecorder()
	mgr.HandleHLS(rec, httptest.NewRequest(http.MethodGet, "/api/stream/hls/stream.m3u8?src=driveway", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/api/stream/hls/hls/playlist.m3u8") {
		t.Fatalf("HLS rewrite failed: %d %q", rec.Code, rec.Body.String())
	}
	recSeg := httptest.NewRecorder()
	mgr.HandleHLS(recSeg, httptest.NewRequest(http.MethodGet, "/api/stream/hls/hls/segment.ts?id=abc123&n=1", nil))
	if recSeg.Code != http.StatusOK || !strings.Contains(recSeg.Body.String(), "id=abc123") || !strings.Contains(recSeg.Body.String(), "n=1") {
		t.Fatalf("HLS segment MUST forward id and n query params, got %d %q", recSeg.Code, recSeg.Body.String())
	}

	// 3. Snapshot offline returns 503 + X-Sauron-Stream-Status: offline
	rec = httptest.NewRecorder()
	mgr.HandleSnapshot(rec, httptest.NewRequest(http.MethodGet, "/api/stream/snapshot?src=driveway", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("X-Sauron-Stream-Status") != "offline" {
		t.Fatalf("Snapshot offline expected 503, got %d hdr=%q", rec.Code, rec.Header().Get("X-Sauron-Stream-Status"))
	}

	// 4. MSE WebSocket bidirectional proxy
	proxySrv := httptest.NewServer(http.HandlerFunc(mgr.HandleMSE))
	defer proxySrv.Close()
	wsURL := "ws" + strings.TrimPrefix(proxySrv.URL, "http") + "/api/stream/mse?src=driveway"
	c, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("MSE WS dial failed: %v", err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for i, msg := range [][]byte{[]byte(`{"type":"mse"}`), bytes.Repeat([]byte("video"), 52000), nil} {
		mt := websocket.BinaryMessage
		if i == 0 {
			mt = websocket.TextMessage
		}
		if err := c.WriteMessage(mt, msg); err != nil {
			t.Fatal(err)
		}
		if gotType, resp, err := c.ReadMessage(); err != nil || gotType != mt || !bytes.Equal(resp, msg) {
			t.Fatalf("MSE WS message %d: type=%d bytes=%d err=%v", i, gotType, len(resp), err)
		}
	}
}

func TestProducerProbeRespectsFirstCallerCancellation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		_, _ = io.WriteString(w, `{"cam":{"producers":[{"recv":10}]}}`)
	}))
	defer upstream.Close()
	mgr := NewManager(&config.Config{Go2RTCAPIURL: upstream.URL})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		mgr.ActiveStreamProducers(ctx)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("producer probe did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("first caller waited for the upstream timeout")
	}
	close(release)
	active, ok := mgr.ActiveStreamProducers(context.Background())
	if !ok || !active["cam"] || calls.Load() != 1 {
		t.Fatalf("expected one shared probe to succeed after cancellation: active=%v, calls=%d", active, calls.Load())
	}
}

func TestSnapshotSingleFlightSWRAndETag304(t *testing.T) {
	var upstreamHits int32
	fakeJPEG := append([]byte{0xff, 0xd8, 0xff, 0xe0}, make([]byte, 200)...)
	fakeGo2RTC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&upstreamHits, 1)
		time.Sleep(25 * time.Millisecond)
		payload := append([]byte(nil), fakeJPEG...)
		payload[len(payload)-1] = byte(n)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(payload)
	}))
	defer fakeGo2RTC.Close()

	mgr := NewManager(&config.Config{Go2RTCAPIURL: fakeGo2RTC.URL})
	mgr.snapTargets["cam1_sub"] = &snapTarget{httpURL: fakeGo2RTC.URL + "/cgi-bin/snapshot.cgi?channel=1"}
	mgr.snapTTL = 80 * time.Millisecond
	mgr.snapStaleTTL = 2 * time.Second

	// 1. 8 concurrent callers collapse into exactly 1 upstream fetch
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			mgr.HandleSnapshot(rec, httptest.NewRequest(http.MethodGet, "/api/stream/snapshot?src=cam1_sub", nil))
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
				t.Errorf("unexpected snapshot resp: %d %q", rec.Code, rec.Header().Get("Content-Type"))
			}
		}()
	}
	wg.Wait()
	if hits := atomic.LoadInt32(&upstreamHits); hits != 1 {
		t.Fatalf("expected 1 upstream fetch for 8 concurrent callers, got %d", hits)
	}

	// 2. Immediate follow-up -> RAM cache hit + ETag/304 support
	recHit := httptest.NewRecorder()
	mgr.HandleSnapshot(recHit, httptest.NewRequest(http.MethodGet, "/api/stream/snapshot?src=cam1_sub", nil))
	etag := recHit.Header().Get("ETag")
	if recHit.Header().Get("X-Sauron-Cache") != "hit" || etag == "" {
		t.Fatalf("expected cache hit with ETag, got cache=%q etag=%q", recHit.Header().Get("X-Sauron-Cache"), etag)
	}
	req304 := httptest.NewRequest(http.MethodGet, "/api/stream/snapshot?src=cam1_sub", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	mgr.HandleSnapshot(rec304, req304)
	if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
		t.Fatalf("expected 304 Not Modified with empty body, got %d len=%d", rec304.Code, rec304.Body.Len())
	}

	// 3. After freshTTL expires (within staleTTL) -> SWR serves stale immediately (<10ms) and refreshes asynchronously!
	time.Sleep(100 * time.Millisecond)
	t0 := time.Now()
	recStale := httptest.NewRecorder()
	mgr.HandleSnapshot(recStale, httptest.NewRequest(http.MethodGet, "/api/stream/snapshot?src=cam1_sub", nil))
	if elapsed := time.Since(t0); elapsed > 20*time.Millisecond {
		t.Fatalf("SWR stale response should be instant (<20ms), took %s", elapsed)
	}
	if recStale.Code != http.StatusOK || recStale.Header().Get("X-Sauron-Cache") != "stale" {
		t.Fatalf("expected SWR stale 200, got %d cache=%q", recStale.Code, recStale.Header().Get("X-Sauron-Cache"))
	}
	// Wait briefly for background refresh to complete
	time.Sleep(80 * time.Millisecond)
	if hits := atomic.LoadInt32(&upstreamHits); hits != 2 {
		t.Fatalf("expected background SWR refresh to increment upstreamHits to 2, got %d", hits)
	}
	if diag := mgr.Diagnostics(); diag["snap304s"].(int64) != 1 || diag["snapStaleHits"].(int64) != 1 {
		t.Fatalf("unexpected diagnostics counters: %+v", diag)
	}
}

// Exercise a full proxy hop with MSE messages larger than the WebSocket write buffer.
func BenchmarkMSEProxy(b *testing.B) {
	payload := bytes.Repeat([]byte("video"), 52000)
	upgrader := websocket.Upgrader{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		if _, _, err = c.ReadMessage(); err != nil {
			return
		}
		for i := 0; i < b.N; i++ {
			if err = c.WriteMessage(websocket.BinaryMessage, payload); err != nil {
				return
			}
		}
	}))
	defer upstream.Close()
	mgr := NewManager(&config.Config{Go2RTCAPIURL: upstream.URL})
	proxy := httptest.NewServer(http.HandlerFunc(mgr.HandleMSE))
	defer proxy.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(proxy.URL, "http")+"?src=cam", nil)
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	if err := c.WriteMessage(websocket.TextMessage, []byte("start")); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < b.N; i++ {
		mt, reader, err := c.NextReader()
		if err != nil || mt != websocket.BinaryMessage {
			b.Fatalf("unexpected message %d: %v", mt, err)
		}
		if n, err := io.Copy(io.Discard, reader); err != nil || n != int64(len(payload)) {
			b.Fatalf("received %d bytes: %v", n, err)
		}
	}
	b.StopTimer()
}

func TestSnapshotResizeDownscalesLargeJPEGAndBoundsCache(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1600, 900))
	for y := 0; y < 900; y++ {
		for x := 0; x < 1600; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 96, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	bigJPEG := buf.Bytes()

	fakeGo2RTC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(bigJPEG)
	}))
	defer fakeGo2RTC.Close()

	mgr := NewManager(&config.Config{Go2RTCAPIURL: fakeGo2RTC.URL})
	mgr.snapTargets["cam_sub"] = &snapTarget{httpURL: fakeGo2RTC.URL + "/cgi-bin/snapshot.cgi?channel=1"}
	mgr.snapCache.MaxItems = 4

	rec := httptest.NewRecorder()
	mgr.HandleSnapshot(rec, httptest.NewRequest(http.MethodGet, "/api/stream/snapshot?src=cam_sub&w=384", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("unexpected resized snapshot: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(rec.Body.Bytes()))
	if err != nil || cfg.Width != 384 || cfg.Height != 216 {
		t.Fatalf("expected 384x216 JPEG, got %dx%d err=%v", cfg.Width, cfg.Height, err)
	}
	if rec.Header().Get("Server-Timing") == "" {
		t.Fatalf("expected Server-Timing header")
	}

	// Verify strict LRU cap prevents unbounded memory growth
	for i := 0; i < 10; i++ {
		mgr.snapMu.Lock()
		mgr.snapPutLocked("k"+string(rune('a'+i)), make([]byte, 1024))
		mgr.snapMu.Unlock()
	}
	if diag := mgr.Diagnostics(); diag["snapCacheEntries"].(int) > 4 {
		t.Fatalf("expected snapCache bounded to <=4 entries, got %v", diag["snapCacheEntries"])
	}
}

func TestNativeHTTPSnapshotAndLeakProofFFmpegFallback(t *testing.T) {
	fakeJPEG := append([]byte{0xff, 0xd8, 0xff, 0xe0}, make([]byte, 160)...)
	var cgiHits, go2rtcFrameHits, ffmpegHits int32
	allowCGI := true

	camSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&cgiHits, 1)
		if !allowCGI {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="AMC", qop="auth", nonce="snap1"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(fakeJPEG)
	}))
	defer camSrv.Close()

	go2rtcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&go2rtcFrameHits, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer go2rtcSrv.Close()

	mgr := NewManager(&config.Config{Go2RTCAPIURL: go2rtcSrv.URL, Go2RTCRTSPAddr: "127.0.0.1:8554"})
	mgr.allowLoopbackSnap = true
	mgr.audioProbeFn = nil
	mgr.running = true
	var lastFFmpegURL string
	mgr.ffmpegSnapFn = func(_ context.Context, rtspURL string) ([]byte, error) {
		atomic.AddInt32(&ffmpegHits, 1)
		lastFFmpegURL = rtspURL
		return fakeJPEG, nil
	}

	_, err := mgr.BuildYAML([]models.Camera{{
		ID: "cam-a", SnapshotURL: camSrv.URL + "/cgi-bin/snapshot.cgi?channel=1",
		Username: "admin", Password: "secret",
		MainURL: "rtsp://192.168.50.10:554/main", SubURL: "rtsp://192.168.50.10:554/sub",
	}})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Primary path: Native HTTP Digest CGI JPEG (0 ffmpeg, 0 go2rtc /api/frame.jpeg!)
	rec := httptest.NewRecorder()
	mgr.HandleSnapshot(rec, httptest.NewRequest(http.MethodGet, "/api/stream/snapshot?src=cam-a_sub", nil))
	if rec.Code != http.StatusOK || atomic.LoadInt32(&cgiHits) != 2 || atomic.LoadInt32(&ffmpegHits) != 0 || atomic.LoadInt32(&go2rtcFrameHits) != 0 {
		t.Fatalf("expected Tier 1 native CGI snapshot (0 ffmpeg, 0 go2rtc), got code=%d cgi=%d ff=%d g2=%d",
			rec.Code, cgiHits, ffmpegHits, go2rtcFrameHits)
	}

	// 2. Unsupported CGI (404) -> caches negative backoff & falls back to leak-proof Go-owned ffmpeg on _sub (still 0 go2rtc /api/frame.jpeg!)
	allowCGI = false
	mgr.snapMu.Lock()
	mgr.snapCache.Clear()
	mgr.snapMu.Unlock()

	rec2 := httptest.NewRecorder()
	mgr.HandleSnapshot(rec2, httptest.NewRequest(http.MethodGet, "/api/stream/snapshot?src=cam-a", nil))
	if rec2.Code != http.StatusOK || atomic.LoadInt32(&ffmpegHits) != 1 || atomic.LoadInt32(&go2rtcFrameHits) != 0 {
		t.Fatalf("expected Tier 2 Go-owned ffmpeg fallback (0 go2rtc /api/frame.jpeg!), got code=%d ff=%d g2=%d",
			rec2.Code, ffmpegHits, go2rtcFrameHits)
	}
	if !strings.HasSuffix(lastFFmpegURL, "/cam-a") {
		t.Fatalf("expected Tier 2 fallback to honor exact requested main tier /cam-a (never silent downgrade), got %q", lastFFmpegURL)
	}

	// 3. Flat-gray mid-GOP concealment JPEG MUST be detected and rejected!
	grayImg := image.NewYCbCr(image.Rect(0, 0, 320, 180), image.YCbCrSubsampleRatio420)
	for i := range grayImg.Y {
		grayImg.Y[i] = 128
	}
	for i := range grayImg.Cb {
		grayImg.Cb[i], grayImg.Cr[i] = 128, 128
	}
	var grayBuf bytes.Buffer
	_ = jpeg.Encode(&grayBuf, grayImg, &jpeg.Options{Quality: 75})
	if !IsFlatGrayJPEG(grayBuf.Bytes()) {
		t.Fatalf("expected IsFlatGrayJPEG=true for flat YUV(128,128,128) JPEG (%d bytes)", grayBuf.Len())
	}
}

func TestGetStreamsRedactsEmbeddedCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/streams" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"cam1":{"producers":[{"url":"rtsp://admin:TopSecret99@192.168.50.10:554/main","source":"ffmpeg:rtsp://admin:TopSecret99@192.168.50.10:554/main#audio=aac"}]}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	mgr := NewManager(&config.Config{Go2RTCAPIURL: srv.URL})
	streams, err := mgr.GetStreams(context.Background())
	if err != nil {
		t.Fatalf("GetStreams failed: %v", err)
	}
	prods := streams["cam1"].(map[string]any)["producers"].([]any)
	p0 := prods[0].(map[string]any)
	for _, field := range []string{"url", "source"} {
		v := p0[field].(string)
		if strings.Contains(v, "TopSecret99") || !strings.Contains(v, "admin:***@") {
			t.Fatalf("expected %s credentials redacted, got %q", field, v)
		}
	}
}
