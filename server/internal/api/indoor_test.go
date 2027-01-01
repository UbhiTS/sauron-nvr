package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sauron-nvr/internal/models"
)

const indoorPath = "/api/v1/cameras/indoor/"

func setupIndoor(t *testing.T) (*indoorControls, http.Handler) {
	t.Helper()
	s, h, _ := setupTestServer(t, &models.HardwareProfile{})
	for _, id := range []string{"indoor", "other"} {
		if err := s.store.UpsertCamera(&models.Camera{ID: id, Name: id, Model: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	c := s.indoor
	c.supported = func(cam models.Camera) (bool, bool, bool) {
		ok := cam.ID == "indoor"
		return ok, ok, ok
	}
	c.set = func(context.Context, models.Camera, string, bool) error { return errors.New("private device details") }
	c.open = func(context.Context, models.Camera) (io.WriteCloser, error) {
		return nil, errors.New("private device details")
	}
	return c, h
}

func command(h http.Handler, id, media, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/v1/cameras/"+id+"/deterrence", strings.NewReader(body))
	r.RemoteAddr = "10.0.0.2:5011"
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	h.ServeHTTP(w, r)
	return w
}

func TestLiveControlsIncludedWithCameras(t *testing.T) {
	controls, h := setupIndoor(t)
	// Audio and physical outputs are independent. A camera may have just one output.
	controls.supported = func(cam models.Camera) (bool, bool, bool) {
		return false, cam.ID == "indoor", false
	}
	for _, path := range []string{"/api/v1/bootstrap", "/api/v1/cameras"} {
		checkCameraControls(t, h, controlRequest("GET", path, "", false), models.LiveControls{Light: true})
	}
}

func checkCameraControls(t *testing.T, h http.Handler, r *http.Request, indoor models.LiveControls) {
	t.Helper()
	var list struct{ Cameras []models.Camera }
	if json.Unmarshal(checkControl(t, h, r, 200), &list) != nil || len(list.Cameras) != 2 {
		t.Fatalf("%s camera list unavailable", r.URL.Path)
	}
	for _, cam := range list.Cameras {
		want := models.LiveControls{}
		if cam.ID == "indoor" {
			want = indoor
		}
		if cam.Controls == nil || *cam.Controls != want {
			t.Errorf("%s %s: controls %v, want %v", r.URL.Path, cam.ID, cam.Controls, want)
		}
	}
}

func TestIndoorLocalOrigins(t *testing.T) {
	c, h := setupIndoor(t)
	for _, tc := range []struct {
		method, path, remote, origin string
		status                       int
	}{
		{"GET", "controls", "10.0.0.2:5011", "", 200},
		{"GET", "controls", "[fd00::1]:5011", "http://recorder.local:8090", 200},
		{"GET", "controls", "10.0.0.2:5011", "file://com.sauron.nvr.tv", 200},
		{"GET", "controls", "10.0.0.2:5011", "file://com.sauron.nvr.tv-webos", 200},
		{"POST", "deterrence", "10.0.0.2:5011", "file://com.sauron.nvr.TV", 403},
		{"POST", "deterrence", "10.0.0.2:5011", "file://com.sauron.nvr.TV-webos", 403},
		{"POST", "deterrence", "10.0.0.2:5011", "null", 403},
		{"GET", "controls", "203.0.113.1:1234", "", 403},
		{"GET", "controls", "127.0.0.1:8080", "null", 403},
		{"GET", "talk", "127.0.0.1:8080", "http://other.local:8090", 403},
		{"POST", "deterrence", "127.0.0.1:8080", "https://recorder.local:8090", 403},
		{"POST", "deterrence", "127.0.0.1:8080", "file://", 403},
		{"OPTIONS", "deterrence", "127.0.0.1:8080", "http://recorder.local", 403},
		{"OPTIONS", "deterrence", "127.0.0.1:8080", "", 204},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tc.method, indoorPath+tc.path, nil)
		r.Host = "recorder.local:8090"
		r.RemoteAddr = tc.remote
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		h.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%+v returned %d %v", tc, w.Code, w.Header())
		}
		if w.Code == 200 {
			var caps map[string]bool
			if json.Unmarshal(w.Body.Bytes(), &caps) != nil || len(caps) != 3 || !caps["talk"] || !caps["light"] || !caps["siren"] {
				t.Error("expected only capability flags")
			}
		}
	}
	for k, v := range map[string]string{"Sec-Fetch-Site": "cross-site", "X-Forwarded-For": "198.51.100.1"} {
		r := httptest.NewRequest("GET", indoorPath+"controls", nil)
		r.RemoteAddr = "127.0.0.1:5000"
		r.Header.Set(k, v)
		if c.allowRequest(r) {
			t.Error("unexpected trusted request", k)
		}
	}
}

const (
	proxyTalkOnly     = `{"address":"10.0.0.9","origin":"https://nvr.example.test","talk":true}`
	proxyWarningsOnly = `{"address":"10.0.0.9","origin":"https://nvr.example.test","warnings":true}`
)

func controlRequest(method, path, body string, proxied bool) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr, r.Host = "10.0.0.2:5011", "10.0.0.1:8090"
	r.Header.Set("Origin", "http://"+r.Host)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if proxied {
		r.RemoteAddr, r.Host = "10.0.0.9:5011", "nvr.example.test"
		r.Header.Set("Origin", "https://"+r.Host)
		r.Header.Set("X-Forwarded-Host", r.Host)
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", "192.0.2.9")
		r.Header.Set("X-Real-IP", "192.0.2.9")
	}
	return r
}

func checkControl(t *testing.T, h http.Handler, r *http.Request, status int) []byte {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s%s: got %d, want %d", r.Method, r.Host, r.URL.Path, w.Code, status)
	}
	return w.Body.Bytes()
}

func TestControlProxySettings(t *testing.T) {
	_, h := setupIndoor(t)
	settings := func(proxied bool) controlProxy {
		t.Helper()
		r := controlRequest("GET", proxyPath, "", proxied)
		r.Header.Del("Origin") // Same-origin browser GET.
		var reply struct {
			Proxy    controlProxy
			Editable bool
		}
		if json.Unmarshal(checkControl(t, h, r, 200), &reply) != nil || reply.Editable == proxied {
			t.Fatal("incorrect proxy edit permissions")
		}
		return reply.Proxy
	}
	if settings(false) != (controlProxy{}) {
		t.Fatal("proxy enabled by default")
	}
	checkControl(t, h, controlRequest("GET", proxyPath, "", true), 403)
	for _, origin := range []string{"", "null", "https://nvr.example.test", "file://com.sauron.nvr.tv", "file://com.sauron.nvr.tv-webos"} {
		r := controlRequest("PUT", proxyPath, proxyTalkOnly, false)
		r.Header.Del("Origin")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		checkControl(t, h, r, 403)
	}
	for host, status := range map[string]int{
		"nvr.example.test:8090": 403, "192.0.2.9:8090": 403,
		"127.0.0.1:8090": 200, "recorder:8090": 200, "recorder.local:8090": 200,
		"recorder.lan:8090": 200, "recorder.home.arpa:8090": 200, "10.0.0.1:8090": 200,
	} {
		r := controlRequest("PUT", proxyPath, proxyTalkOnly, false)
		r.Host = host
		r.Header.Set("Origin", "http://"+host)
		checkControl(t, h, r, status)
	}
	checkControl(t, h, controlRequest("PUT", proxyPath, "{}", true), 403)
	for _, bad := range []string{
		`{"talk":true}`, proxyTalkOnly + "{}", strings.Replace(proxyTalkOnly, "https:", "http:", 1),
		strings.Replace(proxyTalkOnly, ".test", ".test/path", 1), strings.Replace(proxyTalkOnly, "nvr.", "*.", 1),
		strings.Replace(proxyTalkOnly, ".test", ".test:65536", 1),
		strings.Replace(proxyTalkOnly, "10.0.0.9", "192.0.2.9", 1), strings.Replace(proxyTalkOnly, "10.0.0.9", "127.0.0.1", 1),
	} {
		checkControl(t, h, controlRequest("PUT", proxyPath, bad, false), 400)
	}
	got := settings(false)
	if got.Address.String() != "10.0.0.9" || got.Origin != "https://nvr.example.test" || !got.Talk || got.Warnings || settings(true) != got {
		t.Fatal("saved proxy mismatch")
	}
	checkControl(t, h, controlRequest("PUT", proxyPath, "{}", false), 200)
	checkControl(t, h, controlRequest("GET", proxyPath, "", true), 403)
}

func TestControlProxyPermissions(t *testing.T) {
	c, h := setupIndoor(t)
	c.set = func(context.Context, models.Camera, string, bool) error { return nil }
	const boot = "/api/v1/bootstrap"
	checkCameraControls(t, h, controlRequest("GET", boot, "", true), models.LiveControls{})
	checkControl(t, h, controlRequest("PUT", proxyPath, proxyTalkOnly, false), 200)
	checkCameraControls(t, h, controlRequest("GET", boot, "", false), models.LiveControls{Talk: true, Light: true, Siren: true})
	checkCameraControls(t, h, controlRequest("GET", boot, "", true), models.LiveControls{Talk: true})
	untrusted := controlRequest("GET", boot, "", true)
	untrusted.RemoteAddr = "10.0.0.7:5011"
	checkCameraControls(t, h, untrusted, models.LiveControls{})
	missing := controlRequest("GET", boot, "", false)
	missing.RemoteAddr = "10.0.0.9:5011" // Known proxy without any forwarding metadata.
	checkCameraControls(t, h, missing, models.LiveControls{})
	read := controlRequest("GET", indoorPath+"controls", "", true)
	read.Header.Del("Origin")
	var caps models.LiveControls
	if json.Unmarshal(checkControl(t, h, read, 200), &caps) != nil || caps != (models.LiveControls{Talk: true}) {
		t.Fatal("capabilities differ from bootstrap")
	}
	read.Header.Del("Sec-Fetch-Site")
	checkControl(t, h, read, 403)
	checkControl(t, h, controlRequest("POST", indoorPath+"deterrence", stopLight, true), 403)
	checkControl(t, h, controlRequest("PUT", proxyPath, proxyWarningsOnly, false), 200)
	checkCameraControls(t, h, controlRequest("GET", "/api/v1/cameras", "", true), models.LiveControls{Light: true, Siren: true})
	for _, path := range []string{indoorPath + "talk", proxyTestPath} {
		r := controlRequest("GET", path, "", true)
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		checkControl(t, h, r, 403)
	}
	warning := func() *http.Request { return controlRequest("POST", indoorPath+"deterrence", stopLight, true) }
	checkControl(t, h, warning(), 200)
	for _, name := range []string{"Origin", "X-Forwarded-For", "X-Real-IP", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		r := warning()
		r.Header.Del(name)
		checkControl(t, h, r, 403)
		r = warning()
		r.Header.Add(name, r.Header.Get(name))
		checkControl(t, h, r, 403)
	}
	for name, value := range map[string]string{
		"Origin": "https://other.example.test", "X-Forwarded-For": "192.0.2.10",
		"X-Forwarded-Proto": "http", "X-Forwarded-Host": "other.example.test",
		"Forwarded": "for=192.0.2.9", "Sec-Fetch-Site": "cross-site",
	} {
		r := warning()
		r.Header.Set(name, value)
		checkControl(t, h, r, 403)
	}
	r := warning()
	r.RemoteAddr = untrusted.RemoteAddr
	checkControl(t, h, r, 403)
}

func TestPackagedTVDeterrence(t *testing.T) {
	for _, origin := range []string{"file://com.sauron.nvr.tv", "file://com.sauron.nvr.tv-webos"} {
		t.Run(strings.TrimPrefix(origin, "file://"), func(t *testing.T) {
			checkTVDeterrence(t, origin)
		})
	}
}

func checkTVDeterrence(t *testing.T, origin string) {
	c, h := setupIndoor(t)
	type change struct {
		id, kind string
		active   bool
	}
	calls := make(chan change, 4)
	c.set = func(_ context.Context, cam models.Camera, kind string, active bool) error {
		calls <- change{cam.ID, kind, active}
		return nil
	}
	request := func(body string) *http.Request {
		r := httptest.NewRequest("POST", indoorPath+"deterrence", strings.NewReader(body))
		r.RemoteAddr = "10.0.0.2:5011"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		return r
	}
	for _, tc := range []struct{ method, path string }{
		{"GET", indoorPath + "talk"}, {"GET", indoorPath + "deterrence"}, {"POST", indoorPath + "controls"},
		{"OPTIONS", indoorPath + "deterrence"}, {"GET", proxyPath}, {"GET", proxyTestPath},
	} {
		r := controlRequest(tc.method, tc.path, "", false)
		r.Header.Set("Origin", origin)
		checkControl(t, h, r, 403)
	}
	for _, suffix := range []string{".example.com", "/", "-extra", ":8090"} {
		r := request(activeLight)
		r.Header.Set("Origin", origin+suffix)
		checkControl(t, h, r, 403)
	}
	for _, r := range []*http.Request{request(activeLight), controlRequest("GET", indoorPath+"controls", "", false)} {
		r.RemoteAddr = "203.0.113.1:1234"
		r.Header.Set("Origin", origin)
		checkControl(t, h, r, 403)
	}
	for k, v := range map[string]string{
		"Origin": origin, "Sec-Fetch-Site": "cross-site", "Upgrade": "websocket",
		"Forwarded": "for=10.0.0.2", "X-Forwarded-For": "10.0.0.2", "X-Real-IP": "10.0.0.2",
	} {
		r := request(activeLight)
		r.Header.Add(k, v)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 || len(calls) != 0 {
			t.Fatalf("accepted TV request with %s", k)
		}
	}
	for _, kind := range []string{"light", "siren"} {
		for _, active := range []bool{true, false} {
			body, _ := json.Marshal(map[string]any{"kind": kind, "active": active})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, request(string(body)))
			if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatalf("TV %s %t returned %d %v", kind, active, w.Code, w.Header())
			}
			if got := indoorWait(t, calls); got != (change{"indoor", kind, active}) {
				t.Fatalf("unexpected output: %+v", got)
			}
		}
	}
}

const (
	activeLight = `{"kind":"light","active":true}`
	stopLight   = `{"kind":"light","active":false}`
	activeSiren = `{"kind":"siren","active":true}`
	stopSiren   = `{"kind":"siren","active":false}`
)

func TestIndoorValidation(t *testing.T) {
	c, h := setupIndoor(t)
	for _, id := range []string{"other", "unknown"} {
		r := httptest.NewRequest("GET", "/api/v1/cameras/"+id+"/controls", nil)
		r.RemoteAddr = "127.0.0.1:5011"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if id == "unknown" && w.Code != 404 {
			t.Fatal("missing camera accepted")
		}
		if id == "other" && (w.Code != 200 || strings.Contains(w.Body.String(), "true")) {
			t.Fatal("unsupported camera advertised controls")
		}
	}
	var calls atomic.Int32
	c.set = func(context.Context, models.Camera, string, bool) error { calls.Add(1); return nil }
	for _, tc := range []struct {
		id, media, body string
		status          int
	}{
		{"unknown", "application/json", activeLight, 404},
		{"other", "application/json", activeLight, 403},
		{"indoor", "", activeLight, 415},
		{"indoor", "text/plain", activeLight, 415},
		{"indoor", "application/jsonp", activeLight, 415},
		{"indoor", "application/json", `{"kind":"siren"}`, 400},
		{"indoor", "application/json", `{"kind":"other","active":true}`, 400},
		{"indoor", "application/json", `{"kind":"light","active":true,"url":"untrusted"}`, 400},
		{"indoor", "application/json", activeLight + stopLight, 400},
		{"indoor", "application/json", activeLight + strings.Repeat(" ", 513), 400},
	} {
		if w := command(h, tc.id, tc.media, tc.body); w.Code != tc.status {
			t.Errorf("got %d, want %d", w.Code, tc.status)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid command reached hardware")
	}
}

func indoorWait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("indoor operation timed out")
	}
	var zero T
	return zero
}

func TestDeterrenceOffWinsDuringStart(t *testing.T) {
	c, h := setupIndoor(t)
	started, stopping, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	c.set = func(ctx context.Context, cam models.Camera, kind string, on bool) error {
		if on {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		close(stopping)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return nil
	}
	result := make(chan int, 2)
	post := func(body string) { result <- command(h, "indoor", "application/json", body).Code }
	go post(activeLight)
	indoorWait(t, started)
	go post(stopLight)
	indoorWait(t, stopping)
	if w := command(h, "indoor", "application/json", activeLight); w.Code != 409 {
		t.Fatal("retriggered during stop")
	}
	close(finish)
	a, b := indoorWait(t, result), indoorWait(t, result)
	if !(a == 200 && b == 502 || b == 200 && a == 502) {
		t.Fatalf("unexpected statuses %d %d", a, b)
	}
}

func TestDeterrenceTimeoutAndRetry(t *testing.T) {
	c, h := setupIndoor(t)
	if c.hold != 10*time.Second {
		t.Fatal("unsafe hold time")
	}
	c.hold = 100 * time.Millisecond
	var calls atomic.Int32
	stopped := make(chan struct{}, 2)
	c.set = func(ctx context.Context, cam models.Camera, kind string, on bool) error {
		n := calls.Add(1)
		if on != (n == 1) || kind != "light" || cam.ID != "indoor" || ctx.Err() != nil {
			t.Error("unexpected hardware command")
		}
		if n == 2 {
			return errors.New("unconfirmed")
		}
		if !on {
			stopped <- struct{}{}
		}
		return nil
	}
	if w := command(h, "indoor", "application/json; charset=utf-8", activeLight); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := command(h, "indoor", "application/json", activeLight); w.Code != 409 {
		t.Fatal("activation extended")
	}
	indoorWait(t, stopped)
	if calls.Load() != 3 {
		t.Fatal("expected a retry")
	}
}

func TestDeterrenceExplicitOffAndFailedStart(t *testing.T) {
	c, h := setupIndoor(t)
	offs := make(chan struct{}, 2)
	c.set = func(ctx context.Context, cam models.Camera, kind string, on bool) error {
		if on {
			return errors.New("private device details")
		}
		offs <- struct{}{}
		return nil
	}
	if w := command(h, "indoor", "application/json", stopLight); w.Code != 200 {
		t.Fatal(w.Code)
	}
	indoorWait(t, offs)
	if w := command(h, "indoor", "application/json", activeLight); w.Code != 502 || strings.Contains(w.Body.String(), "private") {
		t.Fatal("unsafe activation error")
	}
	indoorWait(t, offs)
}

// Exercise Gorilla's real handshake and frame parser without opening a network listener.
type pipeRecorder struct {
	*httptest.ResponseRecorder
	conn net.Conn
	rw   *bufio.ReadWriter
}

func (p pipeRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) { return p.conn, p.rw, nil }

func dialTalk(t *testing.T, h http.Handler) *websocket.Conn {
	t.Helper()
	r := httptest.NewRequest("GET", indoorPath+"talk", nil)
	r.RemoteAddr, r.Host = "127.0.0.1:5011", "recorder.local:8090"
	return dialIndoorWS(t, h, r)
}

func dialIndoorWS(t *testing.T, h http.Handler, req *http.Request) *websocket.Conn {
	t.Helper()
	server, peer := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		rw := bufio.NewReadWriter(bufio.NewReader(server), bufio.NewWriter(server))
		r, err := http.ReadRequest(rw.Reader)
		if err != nil {
			return
		}
		r.RemoteAddr = req.RemoteAddr
		h.ServeHTTP(pipeRecorder{httptest.NewRecorder(), server, rw}, r)
	}()
	t.Cleanup(func() { peer.Close(); server.Close(); indoorWait(t, done) })
	d := websocket.Dialer{HandshakeTimeout: 2 * time.Second, NetDial: func(_, _ string) (net.Conn, error) { return peer, nil }}
	ws, _, err := d.Dial("ws://"+req.Host+req.URL.Path, req.Header)
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	_ = ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
	return ws
}

type testSpeaker struct {
	frames chan []byte
	closed chan struct{}
}

func (s *testSpeaker) Write(p []byte) (int, error) { s.frames <- bytes.Clone(p); return len(p), nil }
func (s *testSpeaker) Close() error                { close(s.closed); return nil }

func connectSpeaker(t *testing.T, c *indoorControls, h http.Handler) (*websocket.Conn, *testSpeaker) {
	t.Helper()
	speaker := &testSpeaker{make(chan []byte, 24), make(chan struct{})}
	c.open = func(context.Context, models.Camera) (io.WriteCloser, error) { return speaker, nil }
	ws := dialTalk(t, h)
	var msg struct{ Ready bool }
	if err := ws.ReadJSON(&msg); err != nil || !msg.Ready {
		t.Fatalf("not ready: %v", err)
	}
	return ws, speaker
}

func TestControlProxyWebSockets(t *testing.T) {
	c, h := setupIndoor(t)
	checkControl(t, h, controlRequest("PUT", proxyPath, proxyTalkOnly, false), 200)
	speaker := &testSpeaker{make(chan []byte, 1), make(chan struct{})}
	var opens atomic.Int32
	c.open = func(context.Context, models.Camera) (io.WriteCloser, error) {
		opens.Add(1)
		return speaker, nil
	}
	for _, path := range []string{proxyTestPath, indoorPath + "talk"} {
		ws := dialIndoorWS(t, h, controlRequest("GET", path, "", true))
		var reply struct{ Ready bool }
		if err := ws.ReadJSON(&reply); err != nil || !reply.Ready {
			t.Fatalf("%s not ready: %v", path, err)
		}
		if path == proxyTestPath {
			if opens.Load() != 0 {
				t.Fatal("probe opened a speaker")
			}
		} else {
			if err := ws.WriteMessage(websocket.BinaryMessage, make([]byte, talkFrame)); err != nil {
				t.Fatal(err)
			}
			if opens.Load() != 1 || len(indoorWait(t, speaker.frames)) != talkFrame {
				t.Fatal("missing speaker frame")
			}
		}
		ws.Close()
	}
	indoorWait(t, speaker.closed)
}

func TestTalkFramesAndExclusiveSession(t *testing.T) {
	c, h := setupIndoor(t)
	if c.deadman != time.Second || c.talkLimit != 30*time.Second || talkFrame != 640 {
		t.Fatal("unexpected production limits")
	}
	ws, speaker := connectSpeaker(t, c, h)
	other := dialTalk(t, h)
	var status struct{ Error string }
	if err := other.ReadJSON(&status); err != nil || status.Error == "" {
		t.Error("second talk session should be busy")
	}
	for i := 0; i < 6; i++ {
		p := bytes.Repeat([]byte{byte(i), 0x80}, 320)
		if err := ws.WriteMessage(websocket.BinaryMessage, p); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(indoorWait(t, speaker.frames), p) {
			t.Fatal("altered PCM")
		}
	}
	if err := ws.WriteMessage(websocket.BinaryMessage, make([]byte, 639)); err != nil {
		t.Fatal(err)
	}
	indoorWait(t, speaker.closed)
	if len(speaker.frames) != 0 {
		t.Error("malformed frame forwarded")
	}
}

func TestTalkCancellation(t *testing.T) {
	for _, mode := range []string{"disconnect", "deadman", "limit", "text"} {
		t.Run(mode, func(t *testing.T) {
			c, h := setupIndoor(t)
			if mode == "deadman" {
				c.deadman = 80 * time.Millisecond
			}
			if mode == "limit" {
				c.talkLimit = 80 * time.Millisecond
			}
			ws, speaker := connectSpeaker(t, c, h)
			switch mode {
			case "disconnect":
				ws.Close()
			case "text":
				_ = ws.WriteMessage(websocket.TextMessage, []byte("invalid"))
			}
			indoorWait(t, speaker.closed)
			if len(speaker.frames) > 0 {
				t.Fatal("unexpected audio")
			}
		})
	}
}

func TestTalkDisconnectDuringSetup(t *testing.T) {
	c, h := setupIndoor(t)
	opening, cancelled := make(chan struct{}), make(chan struct{})
	c.open = func(ctx context.Context, cam models.Camera) (io.WriteCloser, error) {
		close(opening)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	}
	ws := dialTalk(t, h)
	indoorWait(t, opening)
	ws.Close()
	indoorWait(t, cancelled)
}

func TestTalkSanitizedFailure(t *testing.T) {
	c, h := setupIndoor(t)
	c.set = func(context.Context, models.Camera, string, bool) error { return nil }
	post := func(body string) int { return command(h, "indoor", "application/json", body).Code }
	if post(activeSiren) != 200 {
		t.Fatal("siren did not start")
	}
	ws := dialTalk(t, h)
	var status map[string]string
	if err := ws.ReadJSON(&status); err != nil || len(status) != 1 || status["error"] != "could not open speaker" {
		t.Fatal("expected a sanitized error as the first message")
	}
	if post(activeSiren) != 409 || post(stopSiren) != 200 {
		t.Fatal("failed talk affected the active siren")
	}
}

func TestDeterrenceShutdown(t *testing.T) {
	c, h := setupIndoor(t)
	root, cancel := context.WithCancel(c.root)
	defer cancel()
	c.root = root
	stopped := make(chan bool, 1)
	c.set = func(ctx context.Context, _ models.Camera, _ string, active bool) error {
		if !active {
			stopped <- ctx.Err() == nil
		}
		return nil
	}
	if w := command(h, "indoor", "application/json", activeLight); w.Code != 200 {
		t.Fatal(w.Code)
	}
	cancel()
	if !indoorWait(t, stopped) {
		t.Fatal("shutdown cancelled its own stop command")
	}
}

func TestIndependentIndoorControls(t *testing.T) {
	for _, order := range [][]string{{"talk", "light", "siren"}, {"siren", "light", "talk"}} {
		t.Run(strings.Join(order, "-"), func(t *testing.T) {
			c, h := setupIndoor(t)
			type change struct {
				kind string
				on   bool
			}
			changes := make(chan change, 8)
			c.set = func(_ context.Context, _ models.Camera, kind string, on bool) error {
				changes <- change{kind, on}
				return nil
			}
			var ws *websocket.Conn
			var speaker *testSpeaker
			speak := func() {
				t.Helper()
				frame := make([]byte, talkFrame)
				if err := ws.WriteMessage(websocket.BinaryMessage, frame); err != nil || !bytes.Equal(indoorWait(t, speaker.frames), frame) {
					t.Fatal("talk interrupted by another control", err)
				}
			}
			for _, on := range []bool{true, false} {
				for _, kind := range order {
					if kind == "talk" {
						if on {
							ws, speaker = connectSpeaker(t, c, h)
						} else {
							ws.Close()
							indoorWait(t, speaker.closed)
							ws = nil
						}
					} else {
						body, _ := json.Marshal(map[string]any{"kind": kind, "active": on})
						if w := command(h, "indoor", "application/json", string(body)); w.Code != 200 {
							t.Fatalf("%s %t returned %d", kind, on, w.Code)
						}
						if got := indoorWait(t, changes); got != (change{kind, on}) {
							t.Fatalf("unexpected output %+v", got)
						}
					}
					if ws != nil {
						speak()
					}
				}
				if on {
					for _, body := range []string{activeLight, activeSiren} {
						if command(h, "indoor", "application/json", body).Code != 409 {
							t.Fatal("duplicate activation accepted")
						}
					}
				}
			}
			if len(changes) != 0 {
				t.Fatal("unexpected output after cleanup")
			}
		})
	}
}

type blockedSpeaker struct {
	ctx           context.Context
	writes        atomic.Int32
	first, closed chan struct{}
}

func (s *blockedSpeaker) Write(p []byte) (int, error) {
	if s.writes.Add(1) == 1 {
		close(s.first)
	}
	<-s.ctx.Done()
	return len(p), nil
}

func (s *blockedSpeaker) Close() error { close(s.closed); return nil }

func TestTalkDiscardsQueuedPCM(t *testing.T) {
	for _, cause := range []string{"disconnect", "flood"} {
		t.Run(cause, func(t *testing.T) {
			c, h := setupIndoor(t)
			s := &blockedSpeaker{first: make(chan struct{}), closed: make(chan struct{})}
			c.open = func(ctx context.Context, cam models.Camera) (io.WriteCloser, error) {
				s.ctx = ctx
				return s, nil
			}
			ws := dialTalk(t, h)
			var reply struct{ Ready bool }
			if err := ws.ReadJSON(&reply); err != nil || !reply.Ready {
				t.Fatal("talk not ready")
			}
			frame := make([]byte, talkFrame)
			if err := ws.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				t.Fatal(err)
			}
			indoorWait(t, s.first)
			if err := ws.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				t.Fatal(err)
			}
			if cause == "disconnect" {
				ws.Close()
			} else {
				for i := 0; i <= talkBurst; i++ {
					if ws.WriteMessage(websocket.BinaryMessage, frame) != nil {
						break
					}
				}
			}
			indoorWait(t, s.closed)
			if s.writes.Load() != 1 {
				t.Fatal("stale queued PCM reached speaker")
			}
		})
	}
}

func TestDeterrenceUnconfirmedStop(t *testing.T) {
	c, h := setupIndoor(t)
	var attempts atomic.Int32
	c.set = func(_ context.Context, _ models.Camera, kind string, active bool) error {
		if kind != "siren" || active || attempts.Add(1) > 3 {
			return nil
		}
		return errors.New("private camera details")
	}
	post := func(body string) int { return command(h, "indoor", "application/json", body).Code }
	if post(activeSiren) != 200 || post(stopSiren) != 502 || attempts.Load() != 3 {
		t.Fatal("missing stop retries")
	}
	if post(activeSiren) != 409 {
		t.Fatal("retrigger after unconfirmed stop")
	}
	ws, speaker := connectSpeaker(t, c, h)
	if post(activeLight) != 200 || post(stopLight) != 200 {
		t.Fatal("failed siren stop blocked the light")
	}
	if post(stopSiren) != 200 || attempts.Load() != 4 {
		t.Fatal("new off blocked by stale session")
	}
	ws.Close()
	indoorWait(t, speaker.closed)
}
