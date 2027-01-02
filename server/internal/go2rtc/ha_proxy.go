package go2rtc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"sauron-nvr/internal/camnet"
)

var (
	reSafeHAStreamName = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)
	reSafeFFmpegOpt    = regexp.MustCompile(`^(audio|video)=[a-zA-Z0-9._+/:-]{1,64}$|^width=\d{2,4}$|^height=\d{2,4}$|^rotate=(90|180|270)$|^input=(rtsp|nut|mjpeg|http|https)$`)
	reSafeCodecToken   = regexp.MustCompile(`^[a-zA-Z0-9._+-]{1,32}$`)
	reNonSlugChars     = regexp.MustCompile(`[^a-z0-9]+`)
)

const (
	maxHANormStreams = 256
	maxHASrcsPerName = 16
)

// deriveHACameraSlugs converts a Sauron camera display name (e.g. "Front Porch", "Driveway")
// into standard Home Assistant / go2rtc camera slugs ("front_porch_camera", "front_porch_camera_hd").
func deriveHACameraSlugs(name string) (sdSlug, hdSlug string) {
	s := strings.Trim(reNonSlugChars.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "_"), "_")
	if s == "" {
		return "", ""
	}
	if !strings.HasSuffix(s, "_camera") && s != "camera" {
		s += "_camera"
	}
	if !reSafeHAStreamName.MatchString(s) || !reSafeHAStreamName.MatchString(s+"_hd") {
		return "", ""
	}
	return s, s + "_hd"
}

func (m *Manager) isValidHAStreamName(name string) bool {
	return reSafeHAStreamName.MatchString(name)
}

// resolveHAStream maps a Sauron stream ID or auto-derived HA camera slug alias
// (e.g. "front_left_camera" -> "<camID>_sub", "front_left_camera_hd" -> "<camID>")
// to its underlying go2rtc stream ID. Dynamic HA streams (e.g. "generic_*") pass through unchanged.
func (m *Manager) resolveHAStream(name string) (target string, isManaged bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.registeredStreams[name] {
		return name, true
	}
	if t, ok := m.haAliases[name]; ok && t != "" {
		return t, true
	}
	return name, false
}

// normalizeHAStreamSrc validates and adapts a Home Assistant go2rtc stream source URL for go2rtc v1.11.0.
func (m *Manager) normalizeHAStreamSrc(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 1024 || strings.ContainsAny(s, "\r\n\x00") {
		return "", false
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "rtsp://") || strings.HasPrefix(low, "rtsps://") ||
		strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		if lb, ok := m.rewriteLocalRTSP(s); ok {
			return lb, true
		}
		if camnet.ValidateStreamURL(s, false) != nil {
			return "", false
		}
		return s, true
	}
	if !strings.HasPrefix(low, "ffmpeg:") {
		return "", false
	}

	parts := strings.Split(s[len("ffmpeg:"):], "#")
	base, opts := strings.TrimSpace(parts[0]), parts[1:]
	if base == "" {
		return "", false
	}
	baseLow := strings.ToLower(base)
	isBaseURL := strings.HasPrefix(baseLow, "rtsp://") || strings.HasPrefix(baseLow, "rtsps://") ||
		strings.HasPrefix(baseLow, "http://") || strings.HasPrefix(baseLow, "https://")
	if !isBaseURL && !reSafeHAStreamName.MatchString(base) {
		return "", false
	}

	var kept []string
	for _, opt := range opts {
		o := strings.TrimSpace(opt)
		if o == "" {
			continue
		}
		oLow := strings.ToLower(o)
		if strings.HasPrefix(oLow, "query=") {
			continue
		}
		if strings.HasPrefix(oLow, "raw=") || !reSafeFFmpegOpt.MatchString(o) {
			return "", false
		}
		kept = append(kept, o)
	}

	if isBaseURL {
		if lb, ok := m.rewriteLocalRTSP(base); ok {
			if len(kept) == 0 {
				return lb, true
			}
			base = lb
		} else if camnet.ValidateStreamURL(base, false) != nil {
			return "", false
		}
	}
	if len(kept) == 0 {
		return "ffmpeg:" + base, true
	}
	return "ffmpeg:" + base + "#" + strings.Join(kept, "#"), true
}

func (m *Manager) rewriteLocalRTSP(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "rtsp") {
		return "", false
	}
	rtspPort := "8554"
	if _, p, err := net.SplitHostPort(m.cfg.Go2RTCRTSPAddr); err == nil && p != "" {
		rtspPort = p
	}
	if u.Port() != rtspPort {
		return "", false
	}
	resolved, managed := m.resolveHAStream(strings.TrimPrefix(u.Path, "/"))
	if !managed {
		return "", false
	}
	target := fmt.Sprintf("rtsp://%s/%s", m.cfg.Go2RTCRTSPAddr, resolved)
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	return target, true
}

// HandleHAInfo proxies GET /api -> go2rtc /api for Home Assistant's go2rtc integration discovery/version check.
func (m *Manager) HandleHAInfo(w http.ResponseWriter, r *http.Request) {
	m.proxySimpleJSON(w, r, http.MethodGet, "/api", "")
}

// HandleHASchemes proxies GET /api/schemes -> go2rtc /api/schemes (filtering out raw exec/echo/expr).
func (m *Manager) HandleHASchemes(w http.ResponseWriter, r *http.Request) {
	status, body, ct, err := m.forwardUpstream(r.Context(), http.MethodGet, "/api/schemes", "", nil, "")
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, "go2rtc unreachable")
		return
	}
	var schemes []string
	if status == http.StatusOK && json.Unmarshal(body, &schemes) == nil {
		filtered := make([]string, 0, len(schemes))
		for _, sc := range schemes {
			if low := strings.ToLower(sc); low != "exec" && low != "echo" && low != "expr" {
				filtered = append(filtered, sc)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(filtered)
		return
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// HandleHAStreams handles GET/PUT/PATCH/DELETE /api/streams for Home Assistant and standard go2rtc clients.
func (m *Manager) HandleHAStreams(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		streams, err := m.GetStreams(r.Context())
		if err != nil {
			writeJSONErr(w, http.StatusBadGateway, "go2rtc unreachable")
			return
		}
		if streams == nil {
			streams = map[string]any{}
		}
		m.mu.Lock()
		aliases := make(map[string]string, len(m.haAliases))
		for k, v := range m.haAliases {
			aliases[k] = v
		}
		m.mu.Unlock()
		for alias, target := range aliases {
			if _, exists := streams[alias]; !exists {
				if entry, ok := streams[target]; ok {
					streams[alias] = entry
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(streams)

	case http.MethodPut, http.MethodPatch:
		q := r.URL.Query()
		name := strings.TrimSpace(q.Get("name"))
		if name == "" {
			name = strings.TrimSpace(q.Get("src"))
		}
		if !m.isValidHAStreamName(name) {
			writeJSONErr(w, http.StatusBadRequest, "invalid stream name")
			return
		}
		if _, managed := m.resolveHAStream(name); managed {
			writeJSONErr(w, http.StatusForbidden, "cannot modify sauron-managed stream")
			return
		}
		rawSrcs := q["src"]
		if len(rawSrcs) == 0 {
			writeJSONErr(w, http.StatusBadRequest, "missing src")
			return
		}
		normSrcs := make([]string, 0, len(rawSrcs))
		for _, raw := range rawSrcs {
			ns, ok := m.normalizeHAStreamSrc(raw)
			if !ok {
				writeJSONErr(w, http.StatusBadRequest, "unsupported or disallowed stream src")
				return
			}
			normSrcs = append(normSrcs, ns)
		}
		if r.Method == http.MethodPut {
			m.mu.Lock()
			prev, exists := m.haNormSrcs[name]
			same := exists && slices.Equal(prev, normSrcs)
			m.mu.Unlock()
			if same {
				if cur, err := m.GetStreams(r.Context()); err == nil {
					if _, stillThere := cur[name]; stillThere {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusOK)
						_, _ = io.WriteString(w, "{}")
						return
					}
				}
			}
		}
		upQ := url.Values{"name": {name}, "src": normSrcs}
		status, body, ct, err := m.forwardUpstream(r.Context(), r.Method, "/api/streams", upQ.Encode(), nil, "")
		if err != nil {
			writeJSONErr(w, http.StatusBadGateway, "go2rtc unreachable")
			return
		}
		if status >= 200 && status < 300 {
			m.mu.Lock()
			if m.haNormSrcs == nil {
				m.haNormSrcs = map[string][]string{}
			}
			if _, exists := m.haNormSrcs[name]; exists || len(m.haNormSrcs) < maxHANormStreams {
				if r.Method == http.MethodPut {
					m.haNormSrcs[name] = normSrcs
				} else {
					combined := append(m.haNormSrcs[name], normSrcs...)
					if len(combined) > maxHASrcsPerName {
						combined = combined[len(combined)-maxHASrcsPerName:]
					}
					m.haNormSrcs[name] = combined
				}
			}
			m.mu.Unlock()
		}
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)

	case http.MethodDelete:
		src := strings.TrimSpace(r.URL.Query().Get("src"))
		if !m.isValidHAStreamName(src) {
			writeJSONErr(w, http.StatusBadRequest, "invalid src")
			return
		}
		if _, managed := m.resolveHAStream(src); managed {
			writeJSONErr(w, http.StatusForbidden, "cannot delete sauron-managed stream")
			return
		}
		status, body, ct, err := m.forwardUpstream(r.Context(), http.MethodDelete, "/api/streams", url.Values{"src": {src}}.Encode(), nil, "")
		if err != nil {
			writeJSONErr(w, http.StatusBadGateway, "go2rtc unreachable")
			return
		}
		m.mu.Lock()
		delete(m.haNormSrcs, src)
		m.mu.Unlock()
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)

	default:
		writeJSONErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// HandleHAPreload proxies GET/PUT/DELETE /api/preload for Home Assistant's go2rtc client.
func (m *Manager) HandleHAPreload(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		m.proxySimpleJSON(w, r, http.MethodGet, "/api/preload", "")
	case http.MethodPut, http.MethodDelete:
		q := r.URL.Query()
		src := strings.TrimSpace(q.Get("src"))
		if !m.isValidHAStreamName(src) {
			writeJSONErr(w, http.StatusBadRequest, "invalid src")
			return
		}
		resolved, _ := m.resolveHAStream(src)
		upQ := url.Values{"src": {resolved}}
		for _, k := range []string{"video", "audio"} {
			if q.Has(k) {
				upQ.Set(k, q.Get(k))
			}
		}
		m.proxySimpleJSON(w, r, r.Method, "/api/preload", upQ.Encode())
	default:
		writeJSONErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// HandleHAWebRTC proxies POST /api/webrtc?src=<stream> for Home Assistant's WebRTC signaling.
func (m *Manager) HandleHAWebRTC(w http.ResponseWriter, r *http.Request) {
	src := strings.TrimSpace(r.URL.Query().Get("src"))
	if !m.isValidHAStreamName(src) {
		writeJSONErr(w, http.StatusBadRequest, "invalid src")
		return
	}
	resolved, _ := m.resolveHAStream(src)
	m.proxyWebRTC(w, r, resolved)
}

// HandleHAWS proxies GET /api/ws?src=<stream> to go2rtc /api/ws for Home Assistant's WebRTC/MSE client.
func (m *Manager) HandleHAWS(w http.ResponseWriter, r *http.Request) {
	src := strings.TrimSpace(r.URL.Query().Get("src"))
	if !m.isValidHAStreamName(src) {
		writeJSONErr(w, http.StatusBadRequest, "invalid src")
		return
	}
	resolved, _ := m.resolveHAStream(src)
	upQ := url.Values{"src": {resolved}}
	for _, k := range []string{"media", "codecs"} {
		if v := r.URL.Query().Get(k); v != "" {
			upQ.Set(k, v)
		}
	}
	m.proxyWS(w, r, upQ)
}

// HandleHAFrameJPEG serves GET /api/frame.jpeg?src=<stream>[&width=...] using Sauron's zero-leak SWR cache
// for Sauron-managed streams and auto-derived HA camera slugs, or proxies safely for HA dynamic streams.
func (m *Manager) HandleHAFrameJPEG(w http.ResponseWriter, r *http.Request) {
	src := strings.TrimSpace(r.URL.Query().Get("src"))
	if !m.isValidHAStreamName(src) {
		writeJSONErr(w, http.StatusBadRequest, "invalid src")
		return
	}
	maxW, _ := strconv.Atoi(r.URL.Query().Get("width"))
	if maxW <= 0 {
		maxW, _ = strconv.Atoi(r.URL.Query().Get("w"))
	}
	if resolved, managed := m.resolveHAStream(src); managed {
		data, _, err := m.FetchSnapshotResized(r.Context(), resolved, maxW)
		if err != nil {
			writeJSONErr(w, http.StatusServiceUnavailable, "snapshot unavailable")
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}
	upQ := url.Values{"src": {src}}
	for _, k := range []string{"width", "height"} {
		if v := r.URL.Query().Get(k); v != "" {
			upQ.Set(k, v)
		}
	}
	status, body, ct, err := m.forwardUpstream(r.Context(), http.MethodGet, "/api/frame.jpeg", upQ.Encode(), nil, "")
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, "go2rtc unreachable")
		return
	}
	if ct == "" && status == http.StatusOK {
		ct = "image/jpeg"
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// HandleHAMP4 proxies GET /api/stream.mp4?src=<stream>[&mp4=...&video=...&audio=...] for standard go2rtc clients.
func (m *Manager) HandleHAMP4(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	src := strings.TrimSpace(q.Get("src"))
	if !m.isValidHAStreamName(src) {
		writeJSONErr(w, http.StatusBadRequest, "invalid src")
		return
	}
	resolved, _ := m.resolveHAStream(src)
	upQ := url.Values{"src": {resolved}}
	for _, k := range []string{"mp4", "video", "audio"} {
		for _, v := range q[k] {
			if v = strings.TrimSpace(v); v == "" {
				continue
			}
			if !reSafeCodecToken.MatchString(v) {
				writeJSONErr(w, http.StatusBadRequest, "invalid stream parameter")
				return
			}
			upQ.Add(k, v)
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, fmt.Sprintf("%s/api/stream.mp4?%s", m.cfg.Go2RTCAPIURL, upQ.Encode()), nil)
	if err != nil {
		writeJSONErr(w, http.StatusBadRequest, "invalid stream request")
		return
	}
	resp, err := m.streamClient.Do(req)
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, "go2rtc stream unreachable")
		return
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(resp.StatusCode)

	rc := http.NewResponseController(w)
	flusher, canFlush := w.(http.Flusher)
	bp := streamBufPool.Get().(*[]byte)
	defer streamBufPool.Put(bp)
	buf := *bp
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(20 * time.Second))
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}

func (m *Manager) proxySimpleJSON(w http.ResponseWriter, r *http.Request, method, path, rawQuery string) {
	status, body, ct, err := m.forwardUpstream(r.Context(), method, path, rawQuery, nil, "")
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, "go2rtc unreachable")
		return
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (m *Manager) forwardUpstream(ctx context.Context, method, path, rawQuery string, body []byte, contentType string) (int, []byte, string, error) {
	target := m.cfg.Go2RTCAPIURL + path
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rdr)
	if err != nil {
		return 0, nil, "", err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return 0, nil, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return 0, nil, "", err
	}
	return resp.StatusCode, data, resp.Header.Get("Content-Type"), nil
}
