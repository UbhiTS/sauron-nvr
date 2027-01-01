package go2rtc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"gopkg.in/yaml.v3"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/config"
	"sauron-nvr/internal/models"
)

const (
	defaultSnapFreshTTL = 1200 * time.Millisecond
	defaultSnapStaleTTL = 30 * time.Second
	defaultSnapErrTTL   = 60 * time.Second
	defaultSnapCapItems = 192
	defaultSnapCapBytes = 12 << 20
	audioCacheTTL       = 30 * time.Minute
	cgiCooldownTTL      = 10 * time.Minute
)

var (
	reSafeStreamSrc = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)
	reSafeHLSFile   = regexp.MustCompile(`^[a-zA-Z0-9._-]+\.(m3u8|ts|m4s|mp4)$`)
	streamBufPool   = sync.Pool{New: func() any { b := make([]byte, 32*1024); return &b }}
	wsWriteBufPool  = &sync.Pool{}
)

// AudioInfo describes a camera's probed RTSP SDP audio track.
type AudioInfo struct{ HasAudio, IsAAC bool }

type cachedAudio struct {
	info      AudioInfo
	fetchedAt time.Time
}
type snapTarget struct {
	httpURL, user, pass string
	unsupportedUntil    time.Time
}
type snapEntry struct {
	etag      string
	data      []byte
	fetchedAt time.Time
}
type snapFlight struct {
	done chan struct{}
	data []byte
	etag string
	err  error
}
type healthFlight struct {
	done      chan struct{}
	active    map[string]bool
	reachable bool
}

// ParseSDPAudioInfo inspects an RTSP SDP payload for m=audio presence and native AAC codec.
func ParseSDPAudioInfo(sdp string) AudioInfo {
	low := strings.ToLower(sdp)
	idx := strings.Index(low, "m=audio")
	if idx < 0 {
		return AudioInfo{}
	}
	sec := low[idx:]
	if nextM := strings.Index(sec[7:], "\nm="); nextM >= 0 {
		sec = sec[:7+nextM]
	}
	return AudioInfo{
		HasAudio: true,
		IsAAC:    strings.Contains(sec, "mpeg4-generic") || strings.Contains(sec, "mp4a-latm") || strings.Contains(sec, "aac/"),
	}
}

// Manager supervises embedded go2rtc, writes hardened loopback YAML, and serves zero-leak SWR snapshots.
type Manager struct {
	cfg           *config.Config
	httpClient    *http.Client
	camHTTPClient *http.Client
	streamClient  *http.Client
	upgrader      websocket.Upgrader

	mu                sync.Mutex
	running           bool
	state, lastErr    string
	startedAt         time.Time
	restartCount      int64
	registeredStreams map[string]bool
	pushedStreams     map[string]bool
	haNormSrcs        map[string][]string
	haAliases         map[string]string
	snapTargets       map[string]*snapTarget

	syncMu       sync.Mutex
	vaapiOnce    sync.Once
	vaapiOK      atomic.Bool
	vaapiDev     string
	vaapiProbeFn func() bool

	snapMu       sync.Mutex
	snapTTL      time.Duration
	snapStaleTTL time.Duration
	snapCache    *camnet.ByteLRU[snapEntry]
	snapFlight   map[string]*snapFlight
	snapSem      chan struct{} // strict 2-slot cap for fallback ffmpeg grabs
	ffmpegSnapFn func(ctx context.Context, rtspURL string) ([]byte, error)

	snapHits, snapStaleHits, snapMisses, snap304s, snapErrors, snapNativeOK, snapFFmpegOK atomic.Int64

	audioMu      sync.Mutex
	audioCache   map[string]cachedAudio
	audioProbeFn func(ctx context.Context, rtspURL string) (AudioInfo, bool)

	healthMu        sync.Mutex
	healthFetchedAt time.Time
	healthReachable bool
	healthActive    map[string]bool
	healthFly       *healthFlight

	bwMu sync.Mutex
	bw   *bwTracker
}

// NewManager creates a hardened go2rtc supervisor and zero-leak snapshot/stream proxy manager.
func NewManager(cfg *config.Config) *Manager {
	apiTr := &http.Transport{
		Proxy: nil, DisableCompression: true,
		DialContext:  (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns: 64, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 8 * time.Second,
	}
	streamTr := apiTr.Clone()
	streamTr.ResponseHeaderTimeout = 10 * time.Second
	camTr := &http.Transport{
		Proxy: nil, DisableCompression: true, DisableKeepAlives: true,
		DialContext:           (&net.Dialer{Timeout: 2500 * time.Millisecond, KeepAlive: 15 * time.Second}).DialContext,
		ResponseHeaderTimeout: 4500 * time.Millisecond,
	}
	state := "stopped"
	if cfg != nil && cfg.DisableGo2RTC {
		state = "disabled"
	}
	return &Manager{
		cfg: cfg, state: state,
		httpClient:   &http.Client{Transport: apiTr, Timeout: 10 * time.Second},
		streamClient: &http.Client{Transport: streamTr, Timeout: 0},
		camHTTPClient: &http.Client{
			Transport: camTr, Timeout: 4500 * time.Millisecond,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		upgrader: websocket.Upgrader{
			ReadBufferSize: 32 * 1024, WriteBufferSize: 64 * 1024,
			WriteBufferPool: wsWriteBufPool, CheckOrigin: isAllowedWSOrigin,
		},
		registeredStreams: map[string]bool{}, pushedStreams: map[string]bool{}, snapTargets: map[string]*snapTarget{},
		snapTTL: defaultSnapFreshTTL, snapStaleTTL: defaultSnapStaleTTL,
		snapCache:  camnet.NewByteLRU[snapEntry](defaultSnapCapItems, defaultSnapCapBytes),
		snapFlight: map[string]*snapFlight{}, snapSem: make(chan struct{}, 2),
		audioCache: map[string]cachedAudio{}, audioProbeFn: probeRTSPAudioInfo,
		bw: newBWTracker(),
	}
}

func writeJSONErr(w http.ResponseWriter, code int, msg string) {
	http.Error(w, fmt.Sprintf(`{"error":%q}`, msg), code)
}

func isAllowedWSOrigin(r *http.Request) bool {
	orig := strings.TrimSpace(r.Header.Get("Origin"))
	if orig == "" || orig == "null" || strings.HasPrefix(strings.ToLower(orig), "file://") {
		return true
	}
	u, err := url.Parse(orig)
	if err != nil {
		return false
	}
	host, reqHost := strings.ToLower(u.Hostname()), strings.ToLower(r.Host)
	if h, _, e := net.SplitHostPort(reqHost); e == nil {
		reqHost = h
	}
	if host == "" || host == reqHost || host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

func (m *Manager) supportsVAAPIEncode() bool {
	m.vaapiOnce.Do(func() {
		ok, dev := false, ""
		if m.vaapiProbeFn != nil {
			ok = m.vaapiProbeFn()
			if ok {
				dev = "/dev/dri/renderD128"
			}
		} else {
			ok, dev = probeVAAPIEncode(m.cfg)
		}
		m.mu.Lock()
		m.vaapiDev = dev
		m.mu.Unlock()
		m.vaapiOK.Store(ok)
	})
	return m.vaapiOK.Load()
}

// SupportsVAAPIEncode reports whether verified hardware h264_vaapi encoding passed self-test on this host.
func (m *Manager) SupportsVAAPIEncode() bool {
	return m != nil && m.supportsVAAPIEncode()
}

// VAAPIDevice returns the verified DRM render node path (e.g. /dev/dri/renderD128) if VAAPI encode passed.
func (m *Manager) VAAPIDevice() string {
	if m == nil || !m.supportsVAAPIEncode() {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.vaapiDev
}

func probeVAAPIEncode(cfg *config.Config) (bool, string) {
	nodes, err := filepath.Glob("/dev/dri/renderD*")
	if err != nil || len(nodes) == 0 {
		return false, ""
	}
	bin := "ffmpeg"
	if cfg != nil && cfg.FFmpegBin != "" {
		bin = cfg.FFmpegBin
	}
	ffmpegPath, err := exec.LookPath(bin)
	if err != nil {
		return false, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-hide_banner", "-loglevel", "error", "-nostdin", "-vaapi_device", nodes[0],
		"-f", "lavfi", "-i", "color=c=black:s=128x128:d=0.05",
		"-vf", "format=nv12,hwupload", "-c:v", "h264_vaapi", "-frames:v", "1", "-f", "null", "-",
	)
	if err := cmd.Run(); err != nil {
		log.Printf("[go2rtc] VAAPI h264_vaapi self-test failed on %s (%v) - disabling #hardware", nodes[0], err)
		return false, ""
	}
	log.Printf("[go2rtc] VAAPI h264_vaapi self-test passed on %s (hardware transcoding enabled)", nodes[0])
	return true, nodes[0]
}

func isAllowedCameraStreamURL(raw string) bool {
	clean := html.UnescapeString(strings.TrimSpace(raw))
	if clean == "" || strings.ContainsAny(clean, "\r\n\x00") {
		return false
	}
	u, err := url.Parse(clean)
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "rtsp", "rtsps", "rtspx", "http", "https", "rtmp", "onvif", "isapi", "dvrip", "bubble", "tapo":
		return true
	}
	return false
}

func buildSnapTarget(cam models.Camera) *snapTarget {
	host, user, pass := camnet.CameraCredentials(cam)
	snapURL := ""
	if rawSnap := strings.TrimSpace(cam.SnapshotURL); strings.HasPrefix(strings.ToLower(rawSnap), "http://") || strings.HasPrefix(strings.ToLower(rawSnap), "https://") {
		if u, err := url.Parse(rawSnap); err == nil && u.Hostname() != "" {
			if ip := net.ParseIP(u.Hostname()); ip == nil || (!ip.IsLinkLocalUnicast() && !ip.IsMulticast()) {
				snapURL = u.String()
			}
		}
	}
	if snapURL == "" && host != "" {
		snapURL = camnet.BaseHTTPURL(host, cam.OnvifPort) + "/cgi-bin/snapshot.cgi?channel=1"
	}
	if snapURL == "" {
		return nil
	}
	return &snapTarget{httpURL: snapURL, user: user, pass: pass}
}

// Even a DESCRIBE with ONVIF backchannel support can reserve the only speaker
// on an LNB8105X. Let the dedicated, short-lived talk session own that slot.
func receiveURL(cam models.Camera, rawURL string) string {
	if !camnet.IsLorexDeterrence(cam) {
		return rawURL
	}
	base, fragment, _ := strings.Cut(rawURL, "#")
	parts := []string{base}
	for _, part := range strings.Split(fragment, "#") {
		if part != "" && !strings.HasPrefix(part, "backchannel=") {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "#") + "#backchannel=0"
}

func streamSourcesFor(streamName, rawURL string, includeAudio, isSub, hwAccel bool) []string {
	sources := []string{html.UnescapeString(strings.TrimSpace(rawURL))}
	if includeAudio && !isSub {
		sources = append(sources, fmt.Sprintf("ffmpeg:%s#audio=aac#raw=-ar 48000 -ac 2", streamName))
	}
	if hwAccel {
		sources = append(sources, fmt.Sprintf("ffmpeg:%s#video=h264#hardware", streamName))
	} else if isSub {
		sources = append(sources, fmt.Sprintf("ffmpeg:%s#video=h264#raw=-threads 1", streamName))
	}
	return sources
}

func (m *Manager) mainAudioNeedsTranscode(cam models.Camera, audioMap map[string]AudioInfo) bool {
	if !cam.Recording.Audio {
		return false
	}
	if p, ok := audioMap[cam.ID]; ok {
		return p.HasAudio && !p.IsAAC
	}
	return true
}

func (m *Manager) probeCameraAudioMap(cameras []models.Camera) map[string]AudioInfo {
	res, now := map[string]AudioInfo{}, time.Now()
	var toProbe []models.Camera
	m.audioMu.Lock()
	for _, cam := range cameras {
		if cam.ID == "" || strings.TrimSpace(cam.MainURL) == "" {
			continue
		}
		if !cam.Recording.Audio {
			res[cam.ID] = AudioInfo{}
			continue
		}
		clean := html.UnescapeString(strings.TrimSpace(cam.MainURL))
		if c, ok := m.audioCache[clean]; ok && now.Sub(c.fetchedAt) < audioCacheTTL {
			res[cam.ID] = c.info
		} else {
			res[cam.ID] = AudioInfo{HasAudio: true}
			toProbe = append(toProbe, cam)
		}
	}
	probeFn := m.audioProbeFn
	m.audioMu.Unlock()
	if len(toProbe) == 0 || probeFn == nil {
		return res
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, cam := range toProbe {
		wg.Add(1)
		go func(c models.Camera) {
			defer wg.Done()
			clean := html.UnescapeString(strings.TrimSpace(c.MainURL))
			if info, known := probeFn(ctx, clean); known {
				m.audioMu.Lock()
				m.audioCache[clean] = cachedAudio{info: info, fetchedAt: time.Now()}
				m.audioMu.Unlock()
				mu.Lock()
				res[c.ID] = info
				mu.Unlock()
			}
		}(cam)
	}
	wg.Wait()
	return res
}

// KnownHasAudio returns (hasAudio, known) from cached RTSP SDP audio probes.
func (m *Manager) KnownHasAudio(rawURL string) (bool, bool) {
	if m == nil {
		return false, false
	}
	m.audioMu.Lock()
	defer m.audioMu.Unlock()
	v, ok := m.audioCache[html.UnescapeString(strings.TrimSpace(rawURL))]
	return v.info.HasAudio, ok
}

// HasNativeAAC returns true when rawURL was confirmed by RTSP SDP to carry native AAC audio.
func (m *Manager) HasNativeAAC(rawURL string) bool {
	if m == nil {
		return false
	}
	m.audioMu.Lock()
	defer m.audioMu.Unlock()
	v, ok := m.audioCache[html.UnescapeString(strings.TrimSpace(rawURL))]
	return ok && v.info.HasAudio && v.info.IsAAC
}

func probeRTSPAudioInfo(ctx context.Context, rawURL string) (AudioInfo, bool) {
	code, sdp, err := camnet.RTSPDescribe(ctx, rawURL, 1200*time.Millisecond, 1800*time.Millisecond)
	if err != nil || code != 200 || sdp == "" {
		return AudioInfo{HasAudio: true}, false
	}
	return ParseSDPAudioInfo(sdp), true
}

// BuildYAML generates a hardened loopback-only go2rtc.yaml (exec/echo/expr disabled for external API).
func (m *Manager) BuildYAML(cameras []models.Camera) ([]byte, error) {
	return m.buildYAMLWithAudio(cameras, nil)
}

func (m *Manager) buildYAMLWithAudio(cameras []models.Camera, audioMap map[string]AudioInfo) ([]byte, error) {
	apiListen := strings.TrimSpace(m.cfg.Go2RTCAPIListen)
	if apiListen == "" {
		apiListen = "127.0.0.1:1984"
	}
	rtspListen := strings.TrimSpace(m.cfg.Go2RTCRTSPListen)
	if rtspListen == "" {
		if m.cfg.HAEnabled {
			rtspListen = ":8554"
		} else {
			rtspListen = "127.0.0.1:8554"
		}
	}
	modules := []string{"api", "ws", "http", "rtsp", "webrtc", "mp4", "hls", "mjpeg", "rtmp", "onvif", "isapi", "dvrip", "bubble", "tapo", "ffmpeg", "srtp"}
	if m.cfg.Go2RTCAllowExec || m.cfg.HAEnabled {
		// Loopback-only internal exec module required by go2rtc's ffmpeg module for HA WebRTC #audio=opus and H.264 fallback.
		modules = append(modules, "exec")
	}
	doc := map[string]any{
		"app":    map[string]any{"modules": modules},
		"api":    map[string]any{"listen": apiListen},
		"rtsp":   map[string]any{"listen": rtspListen},
		"webrtc": map[string]any{"listen": fmt.Sprintf(":%d", m.cfg.Go2RTCWebRTC)},
		"log":    map[string]any{"level": "info"},
	}
	streams, reg, aliases, targets := map[string]any{}, map[string]bool{}, map[string]string{}, map[string]*snapTarget{}
	if m.cfg.Go2RTCCustom != "" {
		if raw, err := os.ReadFile(m.cfg.Go2RTCCustom); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			var custom map[string]any
			if yaml.Unmarshal(raw, &custom) == nil {
				if cs, ok := custom["streams"].(map[string]any); ok {
					for k, v := range cs {
						if reSafeStreamSrc.MatchString(k) {
							streams[k], reg[k] = v, true
						}
					}
				}
				if wr, ok := custom["webrtc"].(map[string]any); ok {
					for k, v := range wr {
						doc["webrtc"].(map[string]any)[k] = v
					}
				}
			}
		}
	}
	hwAccel := m.supportsVAAPIEncode()
	for _, cam := range cameras {
		if !reSafeStreamSrc.MatchString(cam.ID) || !isAllowedCameraStreamURL(cam.MainURL) {
			continue
		}
		hasSub := isAllowedCameraStreamURL(cam.SubURL)
		streams[cam.ID], reg[cam.ID] = streamSourcesFor(cam.ID, receiveURL(cam, cam.MainURL), m.mainAudioNeedsTranscode(cam, audioMap), false, hwAccel), true
		tgt := buildSnapTarget(cam)
		if tgt != nil {
			targets[cam.ID] = tgt
		}
		sub := cam.ID + "_sub"
		if hasSub {
			streams[sub], reg[sub] = streamSourcesFor(sub, receiveURL(cam, cam.SubURL), false, true, hwAccel), true
			if tgt != nil {
				targets[sub] = tgt
			}
		}
		if sdSlug, hdSlug := deriveHACameraSlugs(cam.Name); sdSlug != "" {
			sdTarget := cam.ID
			if hasSub {
				sdTarget = sub
			}
			if !reg[sdSlug] && aliases[sdSlug] == "" {
				aliases[sdSlug] = sdTarget
			}
			if !reg[hdSlug] && aliases[hdSlug] == "" {
				aliases[hdSlug] = cam.ID
			}
		}
	}
	m.mu.Lock()
	for k, nt := range targets {
		if prev, ok := m.snapTargets[k]; ok && prev.httpURL == nt.httpURL {
			nt.unsupportedUntil = prev.unsupportedUntil
		}
	}
	m.registeredStreams, m.haAliases, m.snapTargets = reg, aliases, targets
	m.mu.Unlock()
	doc["streams"] = streams
	return yaml.Marshal(doc)
}

// SyncConfig atomically writes 0o600 go2rtc.yaml and hot-updates active streams when running.
func (m *Manager) SyncConfig(cameras []models.Camera) error {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	if m.cfg.Go2RTCConfig != "" && m.cfg.Go2RTCCustom != "" {
		if _, errC := os.Stat(m.cfg.Go2RTCCustom); os.IsNotExist(errC) {
			if raw, errO := os.ReadFile(m.cfg.Go2RTCConfig); errO == nil && len(bytes.TrimSpace(raw)) > 0 && !bytes.Contains(raw, []byte("# Managed by Sauron NVR")) {
				_ = os.MkdirAll(filepath.Dir(m.cfg.Go2RTCCustom), 0o755)
				_ = atomicWriteFile(m.cfg.Go2RTCCustom, raw, 0o600)
			}
		}
	}
	audioMap := m.probeCameraAudioMap(cameras)
	yamlBytes, err := m.buildYAMLWithAudio(cameras, audioMap)
	if err != nil {
		return fmt.Errorf("marshal go2rtc yaml: %w", err)
	}
	if m.cfg.Go2RTCConfig != "" {
		if err := os.MkdirAll(filepath.Dir(m.cfg.Go2RTCConfig), 0o755); err != nil {
			return err
		}
		full := append([]byte("# Managed by Sauron NVR - place manual overrides in go2rtc.custom.yaml\n"), yamlBytes...)
		if err := atomicWriteFile(m.cfg.Go2RTCConfig, full, 0o600); err != nil {
			return fmt.Errorf("write go2rtc.yaml: %w", err)
		}
	}
	m.hotPushStreams(cameras, audioMap)
	return nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	_ = os.Chmod(tmp, perm)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (m *Manager) hotPushStreams(cameras []models.Camera, audioMap map[string]AudioInfo) {
	if m.cfg.Go2RTCAPIURL == "" {
		return
	}
	m.mu.Lock()
	running, prevPushed := m.running, maps.Clone(m.pushedStreams)
	m.mu.Unlock()
	if !running {
		return
	}
	type job struct {
		name string
		srcs []string
	}
	hwAccel, desired := m.supportsVAAPIEncode(), map[string]bool{}
	var jobs []job
	for _, cam := range cameras {
		if !reSafeStreamSrc.MatchString(cam.ID) || !isAllowedCameraStreamURL(cam.MainURL) {
			continue
		}
		desired[cam.ID] = true
		jobs = append(jobs, job{cam.ID, streamSourcesFor(cam.ID, receiveURL(cam, cam.MainURL), m.mainAudioNeedsTranscode(cam, audioMap), false, hwAccel)})
		if isAllowedCameraStreamURL(cam.SubURL) {
			sub := cam.ID + "_sub"
			desired[sub] = true
			jobs = append(jobs, job{sub, streamSourcesFor(sub, receiveURL(cam, cam.SubURL), false, true, hwAccel)})
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	doReq := func(method, reqURL string) {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if req, err := http.NewRequestWithContext(ctx, method, reqURL, nil); err == nil {
				if resp, err := m.httpClient.Do(req); err == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
			}
		}()
	}
	for _, j := range jobs {
		q := url.Values{"name": {j.name}, "src": j.srcs}
		doReq(http.MethodPut, m.cfg.Go2RTCAPIURL+"/api/streams?"+q.Encode())
	}
	for old := range prevPushed {
		if !desired[old] {
			doReq(http.MethodDelete, m.cfg.Go2RTCAPIURL+"/api/streams?src="+url.QueryEscape(old))
		}
	}
	wg.Wait()
	m.mu.Lock()
	m.pushedStreams = desired
	m.mu.Unlock()
}

// Start supervises embedded go2rtc with graceful SIGTERM shutdown and jittered backoff.
func (m *Manager) Start(ctx context.Context) {
	if m.cfg.DisableGo2RTC {
		log.Printf("[go2rtc] supervision disabled by configuration")
		return
	}
	binPath, err := exec.LookPath(m.cfg.Go2RTCBin)
	if err != nil {
		m.mu.Lock()
		m.state, m.lastErr = "missing", fmt.Sprintf("go2rtc binary %q not found in PATH", m.cfg.Go2RTCBin)
		m.mu.Unlock()
		log.Printf("[go2rtc] %s", m.lastErr)
		return
	}
	go func() {
		backoff := time.Second
		for ctx.Err() == nil {
			procCtx, cancel := context.WithCancel(ctx)
			cmd := exec.CommandContext(procCtx, binPath, "-config", m.cfg.Go2RTCConfig)
			cmd.Stdout, cmd.Stderr, cmd.WaitDelay = os.Stdout, os.Stderr, 4*time.Second
			cmd.Cancel = func() error {
				if cmd.Process != nil {
					return cmd.Process.Signal(syscall.SIGTERM)
				}
				return nil
			}
			startTime := time.Now()
			m.mu.Lock()
			m.startedAt, m.running, m.state, m.lastErr = startTime, true, "running", ""
			m.haNormSrcs = map[string][]string{}
			m.mu.Unlock()

			log.Printf("[go2rtc] starting %s -config %s", binPath, m.cfg.Go2RTCConfig)
			runErr := cmd.Run()
			cancel()
			if time.Since(startTime) >= 30*time.Second {
				backoff = time.Second
			}
			m.mu.Lock()
			m.running = false
			if ctx.Err() != nil {
				m.state = "stopped"
			} else {
				m.state = "restarting"
				m.restartCount++
				if runErr != nil {
					m.lastErr = runErr.Error()
				}
			}
			m.mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			wait := camnet.JitteredBackoff(backoff)
			log.Printf("[go2rtc] exited (%v), restarting in %s", runErr, wait.Round(time.Millisecond))
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			backoff = min(15*time.Second, backoff*2)
		}
	}()
}

func (m *Manager) getJSON(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.cfg.Go2RTCAPIURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("go2rtc status %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(dst)
}

// GetStreams queries go2rtc /api/streams and recursively redacts any embedded URL credentials.
func (m *Manager) GetStreams(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	if err := m.getJSON(ctx, "/api/streams", &out); err != nil {
		return nil, err
	}
	if out != nil {
		camnet.ScrubCredsRecursive(out)
	}
	return out, nil
}

// ActiveStreamProducers returns a 2-second single-flight cached snapshot of active go2rtc producers.
func (m *Manager) ActiveStreamProducers(ctx context.Context) (map[string]bool, bool) {
	if m == nil || m.cfg.DisableGo2RTC || m.cfg.Go2RTCAPIURL == "" {
		return nil, false
	}
	m.healthMu.Lock()
	if !m.healthFetchedAt.IsZero() && time.Since(m.healthFetchedAt) < 2*time.Second {
		active, ok := m.healthActive, m.healthReachable
		m.healthMu.Unlock()
		return maps.Clone(active), ok
	}
	fl := m.healthFly
	if fl == nil {
		fl = &healthFlight{done: make(chan struct{})}
		m.healthFly = fl
		go m.refreshProducers(fl)
	}
	m.healthMu.Unlock()
	// Even the first bootstrap request can time out without aborting the shared probe.
	select {
	case <-fl.done:
		return maps.Clone(fl.active), fl.reachable
	case <-ctx.Done():
		return nil, false
	}
}

func (m *Manager) refreshProducers(fl *healthFlight) {
	qCtx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	var parsed map[string]struct {
		Producers []struct {
			Medias []any `json:"medias"`
			Recv   int64 `json:"recv"`
		} `json:"producers"`
	}
	err := m.getJSON(qCtx, "/api/streams", &parsed)
	cancel()
	var active map[string]bool
	reachable := err == nil
	if reachable {
		active = make(map[string]bool, len(parsed))
		for name, st := range parsed {
			for _, p := range st.Producers {
				if len(p.Medias) > 0 || p.Recv > 0 {
					active[name] = true
					break
				}
			}
		}
	}
	m.healthMu.Lock()
	m.healthFetchedAt, m.healthReachable, m.healthActive = time.Now(), reachable, active
	fl.active, fl.reachable = active, reachable
	close(fl.done)
	m.healthFly = nil
	m.healthMu.Unlock()
}

// Status returns lightweight supervision status for telemetry.
func (m *Manager) Status() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	uptimeSec := 0
	if m.running && !m.startedAt.IsZero() {
		uptimeSec = int(time.Since(m.startedAt).Seconds())
	}
	return map[string]any{
		"version": "go2rtc v1.11.0 (Embedded Core)", "running": m.running, "state": m.state,
		"apiUrl": m.cfg.Go2RTCAPIURL, "rtspAddr": m.cfg.Go2RTCRTSPAddr,
		"uptimeSec": uptimeSec, "restartCount": m.restartCount, "lastError": m.lastErr,
	}
}

// Diagnostics exposes detailed go2rtc, VAAPI, and zero-leak SWR snapshot metrics.
func (m *Manager) Diagnostics() map[string]any {
	st := m.Status()
	m.mu.Lock()
	st["registeredStreams"] = len(m.registeredStreams)
	m.mu.Unlock()
	m.snapMu.Lock()
	st["snapCacheEntries"], st["snapCacheBytes"], st["snapInFlight"] = m.snapCache.Len(), m.snapCache.CurBytes, len(m.snapFlight)
	m.snapMu.Unlock()
	st["vaapiEncodeSupported"] = m.vaapiOK.Load()
	st["snapHits"], st["snapStaleHits"], st["snapMisses"] = m.snapHits.Load(), m.snapStaleHits.Load(), m.snapMisses.Load()
	st["snap304s"], st["snapErrors"] = m.snap304s.Load(), m.snapErrors.Load()
	st["snapNativeHTTP"], st["snapFFmpegFallback"] = m.snapNativeOK.Load(), m.snapFFmpegOK.Load()
	return st
}

func (m *Manager) isValidStreamSrc(src string) bool {
	if !reSafeStreamSrc.MatchString(src) {
		return false
	}
	m.mu.Lock()
	ok := len(m.registeredStreams) == 0 || m.registeredStreams[src]
	m.mu.Unlock()
	return ok
}

// proxyWebRTC forwards an SDP offer POST to go2rtc /api/webrtc?src=<resolvedSrc>.
func (m *Manager) proxyWebRTC(w http.ResponseWriter, r *http.Request, resolvedSrc string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 256*1024))
	if err != nil {
		writeJSONErr(w, http.StatusBadRequest, "failed reading sdp offer")
		return
	}
	ctIn := r.Header.Get("Content-Type")
	if ctIn == "" {
		ctIn = "application/sdp"
	}
	status, respBody, ctOut, err := m.forwardUpstream(r.Context(), http.MethodPost, "/api/webrtc", url.Values{"src": {resolvedSrc}}.Encode(), body, ctIn)
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, "go2rtc unreachable")
		return
	}
	if ctOut == "" {
		ctOut = "application/sdp"
	}
	w.Header().Set("Content-Type", ctOut)
	w.WriteHeader(status)
	_, _ = w.Write(respBody)
}

// proxyWS bridges a client WebSocket to go2rtc /api/ws?<upQuery> with Ping/Pong keepalive and deadlines.
func (m *Manager) proxyWS(w http.ResponseWriter, r *http.Request, upQuery url.Values) {
	wsBase := strings.Replace(strings.Replace(m.cfg.Go2RTCAPIURL, "http://", "ws://", 1), "https://", "wss://", 1)
	dialer := websocket.Dialer{HandshakeTimeout: 6 * time.Second, WriteBufferSize: m.upgrader.WriteBufferSize, WriteBufferPool: wsWriteBufPool}
	upConn, resp, err := dialer.DialContext(r.Context(), fmt.Sprintf("%s/api/ws?%s", wsBase, upQuery.Encode()), nil)
	if err != nil {
		status := http.StatusBadGateway
		if resp != nil && resp.StatusCode >= 400 {
			status = resp.StatusCode
		}
		writeJSONErr(w, status, "go2rtc ws dial failed")
		return
	}
	defer upConn.Close()
	clientConn, err := m.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer clientConn.Close()

	_ = clientConn.SetReadDeadline(time.Now().Add(65 * time.Second))
	clientConn.SetPongHandler(func(string) error { return clientConn.SetReadDeadline(time.Now().Add(65 * time.Second)) })
	done := make(chan struct{}, 2)
	pump := func(dst, src *websocket.Conn) {
		defer func() { done <- struct{}{} }()
		for {
			mt, reader, err := src.NextReader()
			if err != nil {
				return
			}
			if src == clientConn {
				_ = src.SetReadDeadline(time.Now().Add(65 * time.Second))
			}
			_ = dst.SetWriteDeadline(time.Now().Add(15 * time.Second))
			writer, err := dst.NextWriter(mt)
			if err != nil {
				return
			}
			// Gorilla streams into its pooled buffer. Never finalize a partial message.
			if _, err := io.Copy(writer, reader); err != nil || writer.Close() != nil {
				return
			}
		}
	}
	go pump(upConn, clientConn)
	go pump(clientConn, upConn)
	tk := time.NewTicker(25 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-done:
			return
		case <-tk.C:
			// WriteControl may run concurrently with the data writer.
			if clientConn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)) != nil {
				return
			}
		}
	}
}

// HandleWebRTC proxies POST /api/stream/webrtc?src=<camId> -> go2rtc /api/webrtc?src=<camId>.
func (m *Manager) HandleWebRTC(w http.ResponseWriter, r *http.Request) {
	src := r.URL.Query().Get("src")
	if !m.isValidStreamSrc(src) {
		writeJSONErr(w, http.StatusBadRequest, "invalid or unknown src")
		return
	}
	m.proxyWebRTC(w, r, src)
}

// HandleMSE upgrades GET /api/stream/mse?src=<camId> to a WebSocket bridged to go2rtc /api/ws.
func (m *Manager) HandleMSE(w http.ResponseWriter, r *http.Request) {
	src := r.URL.Query().Get("src")
	if !m.isValidStreamSrc(src) {
		writeJSONErr(w, http.StatusBadRequest, "invalid or unknown src")
		return
	}
	m.proxyWS(w, r, url.Values{"src": {src}})
}

// HandleHLS strictly proxies ONLY go2rtc HLS playlists & segments (blocks /api/config & traversal).
func (m *Manager) HandleHLS(w http.ResponseWriter, r *http.Request) {
	rawSub := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/stream/hls"), "/")
	if strings.Contains(rawSub, "..") || strings.ContainsAny(rawSub, "\\\r\n\x00") {
		writeJSONErr(w, http.StatusBadRequest, "invalid hls path")
		return
	}
	var subPath string
	switch {
	case rawSub == "" || rawSub == "stream.m3u8" || rawSub == "api/stream.m3u8":
		if !m.isValidStreamSrc(r.URL.Query().Get("src")) {
			writeJSONErr(w, http.StatusBadRequest, "invalid or unknown src")
			return
		}
		subPath = "api/stream.m3u8"
	case strings.HasPrefix(rawSub, "hls/") && reSafeHLSFile.MatchString(strings.TrimPrefix(rawSub, "hls/")):
		subPath = "api/" + rawSub
	case strings.HasPrefix(rawSub, "api/hls/") && reSafeHLSFile.MatchString(strings.TrimPrefix(rawSub, "api/hls/")):
		subPath = rawSub
	case reSafeHLSFile.MatchString(rawSub):
		subPath = "api/hls/" + rawSub
	default:
		writeJSONErr(w, http.StatusForbidden, "forbidden hls path")
		return
	}
	q := url.Values{}
	for _, k := range []string{"src", "id", "n", "mp4", "m4s", "ts", "video", "audio", "codecs", "keepalive", "wait"} {
		if v := r.URL.Query().Get(k); v != "" {
			if k == "src" && !m.isValidStreamSrc(v) {
				writeJSONErr(w, http.StatusBadRequest, "invalid src")
				return
			}
			q.Set(k, v)
		}
	}
	target := m.cfg.Go2RTCAPIURL + "/" + subPath
	if enc := q.Encode(); enc != "" {
		target += "?" + enc
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		writeJSONErr(w, http.StatusBadRequest, "invalid hls request")
		return
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, "go2rtc hls unreachable")
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-cache")
	if strings.HasSuffix(subPath, ".m3u8") || strings.Contains(strings.ToLower(ct), "mpegurl") {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		if err != nil {
			writeJSONErr(w, http.StatusBadGateway, "hls playlist read failed")
			return
		}
		lines := strings.Split(string(body), "\n")
		for i, line := range lines {
			switch {
			case strings.Contains(line, "/api/hls/"):
				lines[i] = strings.ReplaceAll(line, "/api/hls/", "/api/stream/hls/hls/")
			case strings.HasPrefix(strings.TrimSpace(line), "hls/"):
				lines[i] = strings.Replace(line, "hls/", "/api/stream/hls/hls/", 1)
			case strings.Contains(line, `URI="hls/`):
				lines[i] = strings.ReplaceAll(line, `URI="hls/`, `URI="/api/stream/hls/hls/`)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.WriteString(w, strings.Join(lines, "\n"))
		return
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// --- Zero-Leak 2-Tier Snapshot Engine + Bounded Byte-Capped LRU + SWR ---

func quantizeWidth(w int) int {
	if w <= 0 {
		return 0
	}
	return max(128, min(1920, ((w+16)/32)*32))
}

func (m *Manager) snapPutLocked(key string, data []byte) snapEntry {
	ent := snapEntry{data: data, etag: camnet.WeakETag("", len(data), data), fetchedAt: time.Now()}
	m.snapCache.Put(key, ent, int64(len(data)))
	return ent
}

// FetchSnapshotResized returns a cached raw or downscaled JPEG for src with SWR and strict RAM cap.
func (m *Manager) FetchSnapshotResized(ctx context.Context, src string, maxW int) ([]byte, bool, error) {
	data, _, st, err := m.fetchSnapshotSWR(ctx, src, maxW, false)
	return data, st == "hit" || st == "stale", err
}

func (m *Manager) fetchSnapshotSWR(ctx context.Context, src string, maxW int, forceFresh bool) ([]byte, string, string, error) {
	if !reSafeStreamSrc.MatchString(src) {
		return nil, "", "miss", fmt.Errorf("invalid src")
	}
	qw := quantizeWidth(maxW)
	key := src
	if qw > 0 {
		key = fmt.Sprintf("%s@w=%d", src, qw)
	}
	freshTTL, staleTTL := m.snapTTL, m.snapStaleTTL
	if freshTTL <= 0 {
		freshTTL = defaultSnapFreshTTL
	}
	if staleTTL < 0 {
		staleTTL = 0
	}

	m.snapMu.Lock()
	if ent, ok := m.snapCache.Get(key); ok {
		age := time.Since(ent.fetchedAt)
		if age < freshTTL {
			m.snapMu.Unlock()
			m.snapHits.Add(1)
			return ent.data, ent.etag, "hit", nil
		}
		if !forceFresh && staleTTL > 0 && age < staleTTL {
			if _, inFlight := m.snapFlight[key]; !inFlight {
				fl := &snapFlight{done: make(chan struct{})}
				m.snapFlight[key] = fl
				go m.runSnapshotFlight(key, src, qw, fl)
			}
			m.snapMu.Unlock()
			m.snapStaleHits.Add(1)
			return ent.data, ent.etag, "stale", nil
		}
	}
	fl, inFlight := m.snapFlight[key]
	if !inFlight {
		fl = &snapFlight{done: make(chan struct{})}
		m.snapFlight[key] = fl
		m.snapMu.Unlock()
		go m.runSnapshotFlight(key, src, qw, fl)
	} else {
		m.snapMu.Unlock()
	}

	select {
	case <-fl.done:
		if fl.err != nil {
			if !inFlight {
				m.snapErrors.Add(1)
			}
			return nil, "", "miss", fl.err
		}
		if inFlight {
			m.snapHits.Add(1)
			return fl.data, fl.etag, "hit", nil
		}
		m.snapMisses.Add(1)
		return fl.data, fl.etag, "miss", nil
	case <-ctx.Done():
		return nil, "", "miss", ctx.Err()
	}
}

func (m *Manager) runSnapshotFlight(key, src string, qw int, fl *snapFlight) {
	fetchCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	var data []byte
	var err error
	if qw == 0 {
		data, err = m.fetchSnapshotRaw(fetchCtx, src)
	} else if raw, _, _, rErr := m.fetchSnapshotSWR(fetchCtx, src, 0, true); rErr != nil {
		err = rErr
	} else {
		data, _ = ResizeJPEG(raw, qw, 72)
	}
	cancel()

	m.snapMu.Lock()
	var etag string
	if err == nil && len(data) >= 64 {
		etag = m.snapPutLocked(key, data).etag
	} else if stale, ok := m.snapCache.Get(key); ok && time.Since(stale.fetchedAt) <= defaultSnapErrTTL {
		data, etag, err = stale.data, stale.etag, nil
	}
	fl.data, fl.etag, fl.err = data, etag, err
	close(fl.done)
	delete(m.snapFlight, key)
	m.snapMu.Unlock()
}

// fetchSnapshotRaw uses a 2-tier zero-leak strategy (NEVER invoking go2rtc's leaky mjpeg frame endpoint):
//  1. Native camera HTTP Digest JPEG snapshot (0% NAS CPU, 0 ffmpeg).
//  2. Leak-proof Go-owned ffmpeg against local rtsp://127.0.0.1:8554/<exact src> (IDR keyframe only, SIGKILL + 2-slot sem).
func (m *Manager) fetchSnapshotRaw(ctx context.Context, src string) ([]byte, error) {
	m.mu.Lock()
	tgt, localRunning := m.snapTargets[src], m.running
	var httpURL, user, pass string
	var tryHTTP bool
	if tgt != nil {
		httpURL, user, pass = tgt.httpURL, tgt.user, tgt.pass
		tryHTTP = httpURL != "" && time.Now().After(tgt.unsupportedUntil)
	}
	m.mu.Unlock()

	if tryHTTP {
		data, unsupported, err := m.fetchNativeCameraJPEG(ctx, httpURL, user, pass)
		if err == nil && len(data) >= 64 {
			m.snapNativeOK.Add(1)
			return data, nil
		}
		if unsupported {
			log.Printf("[go2rtc] native snapshot unsupported for %s (%v) - backing off %s", src, err, cgiCooldownTTL)
			m.mu.Lock()
			if cur := m.snapTargets[src]; cur != nil {
				cur.unsupportedUntil = time.Now().Add(cgiCooldownTTL)
			}
			m.mu.Unlock()
		} else if err != nil {
			log.Printf("[go2rtc] native snapshot transient error for %s (%v) - falling back to rtsp keyframe", src, err)
		}
	}

	if m.ffmpegSnapFn == nil && (!localRunning || m.cfg.Go2RTCRTSPAddr == "") {
		return nil, fmt.Errorf("snapshot source unavailable for %s", src)
	}
	select {
	case m.snapSem <- struct{}{}:
		defer func() { <-m.snapSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	rtspURL := fmt.Sprintf("rtsp://%s/%s", m.cfg.Go2RTCRTSPAddr, src)
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	var data []byte
	var err error
	if m.ffmpegSnapFn != nil {
		data, err = m.ffmpegSnapFn(reqCtx, rtspURL)
	} else {
		data, err = m.grabRTSPKeyframeFFmpeg(reqCtx, rtspURL)
	}
	cancel()
	if err == nil && len(data) >= 64 {
		if IsFlatGrayJPEG(data) {
			return nil, fmt.Errorf("ffmpeg returned flat-gray non-keyframe for %s", src)
		}
		m.snapFFmpegOK.Add(1)
		return data, nil
	}
	return nil, fmt.Errorf("ffmpeg rtsp snapshot failed: %w", err)
}

func (m *Manager) fetchNativeCameraJPEG(ctx context.Context, rawURL, user, pass string) ([]byte, bool, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 4500*time.Millisecond)
	defer cancel()
	resp, err := camnet.DoAuthedHTTPGet(reqCtx, m.camHTTPClient, rawURL, user, pass)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, true, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil {
		// Transient timeout/EOF during 4K JPEG transfer MUST NOT poison the 10m negative cache!
		return nil, false, err
	}
	if len(body) < 64 || body[0] != 0xff || body[1] != 0xd8 {
		return nil, true, fmt.Errorf("non-jpeg snapshot response")
	}
	return body, false, nil
}

func (m *Manager) grabRTSPKeyframeFFmpeg(ctx context.Context, rtspURL string) ([]byte, error) {
	bin := m.cfg.FFmpegBin
	if bin == "" {
		bin = "ffmpeg"
	}
	ffmpegPath, err := exec.LookPath(bin)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-hide_banner", "-loglevel", "error", "-nostdin", "-threads", "1",
		"-fflags", "+discardcorrupt", "-skip_frame", "nokey",
		"-probesize", "500000", "-analyzeduration", "1000000",
		"-rtsp_transport", "tcp", "-timeout", "5000000", "-i", rtspURL,
		"-an", "-sn", "-dn", "-frames:v", "1", "-q:v", "5", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1",
	)
	cmd.WaitDelay = time.Second
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	return cmd.Output()
}

// HandleSnapshot serves GET /api/stream/snapshot?src=<camId>[&w=384] with SWR, ETag/304, and Server-Timing.
func (m *Manager) HandleSnapshot(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	src := r.URL.Query().Get("src")
	if !m.isValidStreamSrc(src) {
		writeJSONErr(w, http.StatusBadRequest, "invalid or unknown src")
		return
	}
	maxW, _ := strconv.Atoi(r.URL.Query().Get("w"))
	data, etag, cacheState, err := m.fetchSnapshotSWR(r.Context(), src, maxW, false)
	w.Header().Set("Server-Timing", fmt.Sprintf("snap;dur=%.1f", float64(time.Since(start).Microseconds())/1000.0))

	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Sauron-Stream-Status", "offline")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":"stream snapshot unavailable","status":"offline"}`)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Sauron-Cache", cacheState)
	if cacheState == "miss" {
		w.Header().Set("X-Sauron-Snapshot-Cache", "miss")
	} else {
		w.Header().Set("X-Sauron-Snapshot-Cache", "hit")
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
		if camnet.MatchETag(r.Header.Get("If-None-Match"), etag) {
			m.snap304s.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
