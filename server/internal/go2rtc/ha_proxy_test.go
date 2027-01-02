package go2rtc

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"

	"sauron-nvr/internal/config"
	"sauron-nvr/internal/models"
)

func TestHAGo2RTCProxyNormalizationAndSecurity(t *testing.T) {
	var putCount atomic.Int32
	var lastPutSrcs []string
	var lastMP4Query string
	streamsState := map[string]any{
		"cam1": map[string]any{
			"producers": []any{map[string]any{"url": "rtsp://admin:SuperSecret@192.168.50.11:554/main"}},
		},
		"cam1_sub": map[string]any{
			"producers": []any{map[string]any{"url": "rtsp://admin:SuperSecret@192.168.50.11:554/sub"}},
		},
	}

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	fakeGo2RTC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"1.11.0"}`))
		case "/api/schemes":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`["rtsp","http","ffmpeg","exec","echo","expr"]`))
		case "/api/preload":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		case "/api/streams":
			switch r.Method {
			case http.MethodGet:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(streamsState)
			case http.MethodPut:
				putCount.Add(1)
				name := r.URL.Query().Get("name")
				lastPutSrcs = r.URL.Query()["src"]
				streamsState[name] = map[string]any{"producers": lastPutSrcs}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			case http.MethodDelete:
				delete(streamsState, r.URL.Query().Get("src"))
				w.WriteHeader(http.StatusOK)
			}
		case "/api/webrtc":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/sdp")
			_, _ = w.Write([]byte("v=0\r\na=ok:" + r.URL.Query().Get("src") + ":" + string(body)))
		case "/api/stream.mp4":
			lastMP4Query = r.URL.RawQuery
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("MP4:" + r.URL.RawQuery))
		case "/api/ws":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			if mt, msg, err := conn.ReadMessage(); err == nil {
				_ = conn.WriteMessage(mt, append([]byte("ws:"+r.URL.Query().Get("src")+":"), msg...))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeGo2RTC.Close()

	mgr := NewManager(&config.Config{
		Go2RTCAPIURL:   fakeGo2RTC.URL,
		Go2RTCRTSPAddr: "127.0.0.1:8554",
		HAEnabled:      true,
	})
	if _, err := mgr.BuildYAML([]models.Camera{
		{
			ID:      "cam1",
			Name:    "Hallway Cam",
			MainURL: "rtsp://192.168.50.25:554/cam/realmonitor?channel=1&subtype=0",
			SubURL:  "rtsp://192.168.50.25:554/cam/realmonitor?channel=1&subtype=1",
		},
	}); err != nil {
		t.Fatalf("BuildYAML failed: %v", err)
	}

	// 1. /api & /api/schemes scrub exec/echo/expr
	rec := httptest.NewRecorder()
	mgr.HandleHAInfo(rec, httptest.NewRequest(http.MethodGet, "/api", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "1.11.0") {
		t.Fatalf("/api failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mgr.HandleHASchemes(rec, httptest.NewRequest(http.MethodGet, "/api/schemes", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "exec") || !strings.Contains(rec.Body.String(), "ffmpeg") {
		t.Fatalf("/api/schemes should keep ffmpeg and hide exec/echo/expr, got: %d %s", rec.Code, rec.Body.String())
	}

	// 2. GET /api/streams scrubs embedded credentials AND exposes auto-derived HA camera slugs
	rec = httptest.NewRecorder()
	mgr.HandleHAStreams(rec, httptest.NewRequest(http.MethodGet, "/api/streams", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "SuperSecret") {
		t.Fatalf("GET /api/streams leaked password: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"hallway_cam_camera"`) || !strings.Contains(rec.Body.String(), `"hallway_cam_camera_hd"`) {
		t.Fatalf("GET /api/streams missing auto-derived HA aliases: %s", rec.Body.String())
	}

	// 3. PUT /api/streams unwraps Sauron :8554 ffmpeg wrapper -> loopback rtsp://127.0.0.1:8554/cam1
	//    and strips #query=log_level=debug for go2rtc v1.11.0 input=nut compatibility.
	q := url.Values{
		"name": {"generic_abc123"},
		"src": {
			"ffmpeg:rtsp://192.168.1.10:8554/cam1",
			"ffmpeg:generic_abc123#audio=opus#query=log_level=debug",
		},
	}
	rec = httptest.NewRecorder()
	mgr.HandleHAStreams(rec, httptest.NewRequest(http.MethodPut, "/api/streams?"+q.Encode(), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/streams failed: %d %s", rec.Code, rec.Body.String())
	}
	want := "rtsp://127.0.0.1:8554/cam1|ffmpeg:generic_abc123#audio=opus"
	if got := strings.Join(lastPutSrcs, "|"); got != want {
		t.Fatalf("unexpected normalized srcs:\n got: %s\nwant: %s", got, want)
	}

	// 4. Duplicate PUT does not interrupt active stream (zero-drop guard)
	rec = httptest.NewRecorder()
	mgr.HandleHAStreams(rec, httptest.NewRequest(http.MethodPut, "/api/streams?"+q.Encode(), nil))
	if rec.Code != http.StatusOK || putCount.Load() != 1 {
		t.Fatalf("expected zero-drop dedup (putCount=1), got code=%d putCount=%d", rec.Code, putCount.Load())
	}

	// 5. Security blocks: exec:, #raw=, #hardware, SSRF targets, and overwriting/deleting Sauron-managed stream or HA alias
	for _, bad := range []string{
		"name=generic_bad&src=" + url.QueryEscape("exec:sh -c id"),
		"name=generic_bad&src=" + url.QueryEscape("ffmpeg:generic_bad#raw=-f null"),
		"name=generic_bad&src=" + url.QueryEscape("ffmpeg:generic_bad#video=h264#hardware"),
		"name=generic_bad&src=" + url.QueryEscape("http://127.0.0.1:1984/api/config"),
		"name=generic_bad&src=" + url.QueryEscape("http://169.254.169.254/latest/meta-data/"),
		"name=generic_bad&src=" + url.QueryEscape("http://2130706433:1984/api/config"),
		"name=cam1&src=" + url.QueryEscape("rtsp://192.168.50.11:554/main"),
		"name=hallway_cam_camera&src=" + url.QueryEscape("rtsp://192.168.50.11:554/sub"),
	} {
		rec = httptest.NewRecorder()
		mgr.HandleHAStreams(rec, httptest.NewRequest(http.MethodPut, "/api/streams?"+bad, nil))
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusForbidden {
			t.Fatalf("expected bad PUT %q rejected, got %d %s", bad, rec.Code, rec.Body.String())
		}
	}
	for _, protected := range []string{"cam1", "hallway_cam_camera", "hallway_cam_camera_hd"} {
		rec = httptest.NewRecorder()
		mgr.HandleHAStreams(rec, httptest.NewRequest(http.MethodDelete, "/api/streams?src="+protected, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected DELETE of %s rejected with 403, got %d", protected, rec.Code)
		}
	}

	// 6. GET /api/stream.mp4 resolves HA SD/HD aliases and preserves repeated video= codec params
	rec = httptest.NewRecorder()
	mgr.HandleHAMP4(rec, httptest.NewRequest(http.MethodGet, "/api/stream.mp4?src=hallway_cam_camera&video=h264", nil))
	if rec.Code != http.StatusOK || !strings.Contains(lastMP4Query, "src=cam1_sub") || !strings.Contains(lastMP4Query, "video=h264") {
		t.Fatalf("SD /api/stream.mp4 failed: code=%d query=%q body=%s", rec.Code, lastMP4Query, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mgr.HandleHAMP4(rec, httptest.NewRequest(http.MethodGet, "/api/stream.mp4?src=hallway_cam_camera_hd&video=h264&video=h265", nil))
	if rec.Code != http.StatusOK || !strings.Contains(lastMP4Query, "src=cam1") || !strings.Contains(lastMP4Query, "video=h264&video=h265") {
		t.Fatalf("HD /api/stream.mp4 failed: code=%d query=%q body=%s", rec.Code, lastMP4Query, rec.Body.String())
	}
	for _, badMP4 := range []string{
		"/api/stream.mp4?src=hallway_cam_camera&video=h264%3Brm",
		"/api/stream.mp4?src=hallway_cam_camera&video=../etc",
	} {
		rec = httptest.NewRecorder()
		mgr.HandleHAMP4(rec, httptest.NewRequest(http.MethodGet, badMP4, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected invalid codec param %q rejected, got %d", badMP4, rec.Code)
		}
	}

	// 7. WebRTC POST and WS proxy work for dynamic HA stream AND aliases
	rec = httptest.NewRecorder()
	mgr.HandleHAWebRTC(rec, httptest.NewRequest(http.MethodPost, "/api/webrtc?src=generic_abc123", strings.NewReader("offer")))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "a=ok:generic_abc123:offer") {
		t.Fatalf("POST /api/webrtc failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mgr.HandleHAWebRTC(rec, httptest.NewRequest(http.MethodPost, "/api/webrtc?src=hallway_cam_camera_hd", strings.NewReader("offer")))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "a=ok:cam1:offer") {
		t.Fatalf("POST /api/webrtc alias failed: %d %s", rec.Code, rec.Body.String())
	}
	wsSrv := httptest.NewServer(http.HandlerFunc(mgr.HandleHAWS))
	defer wsSrv.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(wsSrv.URL, "http")+"/api/ws?src=generic_abc123", nil)
	if err != nil {
		t.Fatalf("HA WS dial failed: %v", err)
	}
	defer c.Close()
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"webrtc/offer"}`))
	if _, msg, err := c.ReadMessage(); err != nil || string(msg) != `ws:generic_abc123:{"type":"webrtc/offer"}` {
		t.Fatalf("HA WS echo failed: %q err=%v", string(msg), err)
	}

	// 8. Slug derivation edge cases (no double "_camera_camera")
	if sd, hd := deriveHACameraSlugs("Front Porch Camera"); sd != "front_porch_camera" || hd != "front_porch_camera_hd" {
		t.Fatalf("unexpected slug for existing Camera suffix: sd=%q hd=%q", sd, hd)
	}
}
