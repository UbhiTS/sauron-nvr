package api

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/models"
)

const corsExposeHeaders = "Content-Range, Accept-Ranges, Content-Length, Content-Disposition, ETag, Server-Timing, X-Sauron-Cache, X-Sauron-Segment-Start-Sec, X-Sauron-Segment-End-Sec, X-Sauron-Seek-Offset-Sec, X-Sauron-Play-Start-Sec, X-Sauron-Codec, X-Sauron-Stream-Status, X-Sauron-Segment-Tier, X-Sauron-Frame-Cache, X-Sauron-Snapshot-Cache, X-Sauron-Timeline-Cache"

var (
	jsonBufPool = sync.Pool{New: func() any { return bytes.NewBuffer(make([]byte, 0, 4096)) }}
	copyBufPool = sync.Pool{New: func() any { b := make([]byte, 32*1024); return &b }}
	gzipPool    = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed); return w }}
)

// respWriter unifies Server-Timing, status capture, and pooled gzip into a single allocation per request.
type respWriter struct {
	http.ResponseWriter
	started          time.Time
	status           int
	allowGzip        bool
	useGzip, decided bool
	gz               *gzip.Writer
}

func (rw *respWriter) WriteHeader(code int) {
	if rw.decided {
		return
	}
	rw.decided, rw.status = true, code
	addServerTiming(rw.ResponseWriter, "app", time.Since(rw.started))
	ct := strings.ToLower(rw.Header().Get("Content-Type"))
	comp := strings.Contains(ct, "application/json") || strings.Contains(ct, "text/") || strings.Contains(ct, "javascript") || strings.Contains(ct, "image/svg")
	if rw.allowGzip && code >= 200 && code != http.StatusNoContent && code != http.StatusNotModified && rw.Header().Get("Content-Encoding") == "" && comp {
		rw.useGzip = true
		rw.Header().Del("Content-Length")
		rw.Header().Set("Content-Encoding", "gzip")
		rw.Header().Add("Vary", "Accept-Encoding")
		rw.gz = gzipPool.Get().(*gzip.Writer)
		rw.gz.Reset(rw.ResponseWriter)
	}
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *respWriter) Write(b []byte) (int, error) {
	if !rw.decided {
		if rw.Header().Get("Content-Type") == "" {
			rw.Header().Set("Content-Type", http.DetectContentType(b))
		}
		rw.WriteHeader(http.StatusOK)
	}
	if rw.useGzip && rw.gz != nil {
		return rw.gz.Write(b)
	}
	return rw.ResponseWriter.Write(b)
}

func (rw *respWriter) finish(aborted bool) {
	if rw.gz != nil {
		if !aborted {
			_ = rw.gz.Close()
		}
		rw.gz.Reset(io.Discard)
		gzipPool.Put(rw.gz)
		rw.gz, rw.useGzip = nil, false
	}
}

func (rw *respWriter) Flush() {
	if rw.gz != nil {
		_ = rw.gz.Flush()
	}
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (rw *respWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := rw.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("hijack unsupported")
}

func (rw *respWriter) Unwrap() http.ResponseWriter { return rw.ResponseWriter }

// wrapMiddleware applies Security Headers, Dynamic CORS, Panic Recovery, Server-Timing, Metrics, and Pooled Gzip.
func (s *Server) wrapMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")

		if isIndoorRoute(r.URL.Path) {
			w.Header().Set("Cache-Control", "no-store")
			if !s.indoor.allowRequest(r) {
				writeErr(w, http.StatusForbidden, "use the direct LAN address or configured HTTPS site")
				return
			}
		} else if allowOrigin, ok := allowedCORSOrigin(strings.TrimSpace(r.Header.Get("Origin")), r.Host); ok {
			w.Header().Set("Access-Control-Allow-Origin", allowOrigin)
			if allowOrigin != "*" {
				w.Header().Add("Vary", "Origin")
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Sauron-Token, Range, If-None-Match")
			w.Header().Set("Access-Control-Expose-Headers", corsExposeHeaders)
			w.Header().Set("Access-Control-Max-Age", "86400")
		} else if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeErr(w, http.StatusForbidden, "origin not permitted")
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[api] PANIC WS %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
				}
			}()
			next.ServeHTTP(w, r)
			return
		}

		rw := &respWriter{ResponseWriter: w, started: time.Now(), status: http.StatusOK, allowGzip: !skipGzip(r)}
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[api] PANIC %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
				rw.finish(true)
				if !rw.decided {
					writeErr(w, http.StatusInternalServerError, "internal server error")
				}
				return
			}
			rw.finish(false)
		}()

		next.ServeHTTP(rw, r)

		if dur := time.Since(rw.started); s.metrics != nil && !isLongLivedPath(r.URL.Path) {
			durMs := float64(dur.Microseconds()) / 1000.0
			s.metrics.record(firstNonEmpty(r.Pattern, r.Method+" "+r.URL.Path), durMs, rw.status)
			if dur >= 250*time.Millisecond {
				log.Printf("[slow-req] %s %s -> %d in %.1fms", r.Method, r.URL.Path, rw.status, durMs)
			}
		}
	})
}

func allowedCORSOrigin(origin, reqHost string) (string, bool) {
	if origin == "" {
		return "*", true
	}
	if low := strings.ToLower(origin); low == "file://" || low == tvAppOrigin || low == tvLegacyOrigin {
		return "*", true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	if reqHost != "" && strings.EqualFold(u.Host, reqHost) {
		return origin, true
	}
	h := strings.ToLower(u.Hostname())
	if h == "" {
		return "", false
	}
	if h == "localhost" || !strings.Contains(h, ".") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".lan") || strings.HasSuffix(h, ".home") || strings.HasSuffix(h, ".ts.net") {
		return origin, true
	}
	if ip := net.ParseIP(h); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return origin, true
	}
	return "", false
}

func addServerTiming(w http.ResponseWriter, name string, d time.Duration) {
	m := fmt.Sprintf("%s;dur=%.1f", name, float64(d.Microseconds())/1000.0)
	if prev := w.Header().Get("Server-Timing"); prev != "" {
		w.Header().Set("Server-Timing", prev+", "+m)
	} else {
		w.Header().Set("Server-Timing", m)
	}
}

func isLongLivedPath(p string) bool {
	return strings.HasPrefix(p, "/api/stream/") || p == "/api/stream.mp4" || p == "/api/ws" || p == "/api/v1/stream/events" || p == "/api/v1/recordings/play"
}

func skipGzip(r *http.Request) bool {
	if r.Method == http.MethodHead || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") || r.Header.Get("Upgrade") != "" || r.Header.Get("Range") != "" {
		return true
	}
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/stream/") || p == "/api/stream.mp4" || p == "/api/frame.jpeg" || p == "/api/ws" || p == "/api/v1/stream/events" ||
		p == "/api/v1/recordings/play" || p == "/api/v1/recordings/frame" ||
		strings.HasSuffix(p, "/download") || strings.HasSuffix(p, "/thumb") || strings.HasSuffix(p, "/avatar") {
		return true
	}
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".ico", ".mp4", ".woff2", ".gz", ".br":
		return true
	}
	return false
}

// --- Route Latency Ring Buffer ---

type routeRing struct {
	samples     [64]float64
	idx, filled int
	count, errs uint64
}

type routeMetrics struct {
	mu     sync.Mutex
	routes map[string]*routeRing
}

func newRouteMetrics() *routeMetrics { return &routeMetrics{routes: map[string]*routeRing{}} }

func (m *routeMetrics) record(route string, durMs float64, status int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.routes[route]
	if r == nil {
		if len(m.routes) >= 128 {
			return
		}
		r = &routeRing{}
		m.routes[route] = r
	}
	r.samples[r.idx] = durMs
	r.idx = (r.idx + 1) % len(r.samples)
	if r.filled < len(r.samples) {
		r.filled++
	}
	r.count++
	if status >= 500 {
		r.errs++
	}
}

func (m *routeMetrics) snapshot() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]any, len(m.routes))
	for k, r := range m.routes {
		if r.filled == 0 {
			continue
		}
		cp := append([]float64(nil), r.samples[:r.filled]...)
		sort.Float64s(cp)
		out[k] = map[string]any{"count": r.count, "errors": r.errs, "p50Ms": round1(cp[r.filled/2]), "p95Ms": round1(cp[min(r.filled-1, int(float64(r.filled)*0.95))]), "maxMs": round1(cp[r.filled-1])}
	}
	return out
}

// --- Bounded Timeline Response RAM Cache ---

type timelineCacheEntry struct {
	payload   []byte
	createdAt time.Time
}

type timelineCache struct {
	mu           sync.Mutex
	lru          *camnet.ByteLRU[timelineCacheEntry]
	ttl          time.Duration
	hits, misses atomic.Uint64
}

func newTimelineCache(maxSize, maxBytes int, ttl time.Duration) *timelineCache {
	return &timelineCache{lru: camnet.NewByteLRU[timelineCacheEntry](maxSize, int64(maxBytes)), ttl: ttl}
}

func (c *timelineCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ent, ok := c.lru.Get(key); ok {
		if time.Since(ent.createdAt) < c.ttl {
			c.hits.Add(1)
			return ent.payload, true
		}
		c.lru.Delete(key)
	}
	c.misses.Add(1)
	return nil, false
}

func (c *timelineCache) put(key string, payload []byte) {
	if len(payload) == 0 || (c.lru.MaxBytes > 0 && int64(len(payload)) > c.lru.MaxBytes/2) {
		return
	}
	// json.Marshal returns an owned slice. HTTP writers and readers share it read-only.
	c.mu.Lock()
	c.lru.Put(key, timelineCacheEntry{payload: payload, createdAt: time.Now()}, int64(len(payload)))
	c.mu.Unlock()
}

func (c *timelineCache) stats() map[string]any {
	c.mu.Lock()
	n, bytes := c.lru.Len(), c.lru.CurBytes
	c.mu.Unlock()
	return map[string]any{"entries": n, "maxSize": c.lru.MaxItems, "bytes": bytes, "maxBytes": c.lru.MaxBytes, "hits": c.hits.Load(), "misses": c.misses.Load()}
}

// --- SSE Hub ---

type sseMessage struct{ event, data string }

type eventHub struct {
	mu   sync.Mutex
	subs map[chan sseMessage]struct{}
}

func newEventHub() *eventHub { return &eventHub{subs: map[chan sseMessage]struct{}{}} }

func (h *eventHub) subscribe() (chan sseMessage, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) >= 32 {
		return nil, false
	}
	ch := make(chan sseMessage, 16)
	h.subs[ch] = struct{}{}
	return ch, true
}

func (h *eventHub) unsubscribe(ch chan sseMessage) { h.mu.Lock(); delete(h.subs, ch); h.mu.Unlock() }

func (h *eventHub) count() int { h.mu.Lock(); n := len(h.subs); h.mu.Unlock(); return n }

func (h *eventHub) publish(event string, payload any) {
	if h == nil {
		return
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	msg := sseMessage{event, string(b)}
	h.mu.Lock()
	for ch := range h.subs {
		select {
		case ch <- msg:
		default:
		}
	}
	h.mu.Unlock()
}

// --- Security, Containment & JSON/ETag Helpers ---

func hasRedactedPassword(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User == nil {
		return false
	}
	pw, ok := u.User.Password()
	return ok && pw == "***"
}

func (s *Server) sanitizeCameraForAPI(r *http.Request, c *models.Camera) {
	c.Controls = s.indoor.capabilities(r, *c)
	c.Password = ""
	c.MainURL = camnet.RedactURLCreds(strings.TrimSpace(c.MainURL))
	c.SubURL = camnet.RedactURLCreds(strings.TrimSpace(c.SubURL))
}

func containedInDir(target, baseDir string) (string, bool) {
	absBase, err1 := filepath.Abs(baseDir)
	absTarget, err2 := filepath.Abs(target)
	if target == "" || baseDir == "" || err1 != nil || err2 != nil {
		return "", false
	}
	if eb, err := filepath.EvalSymlinks(absBase); err == nil {
		absBase = eb
	}
	if et, err := filepath.EvalSymlinks(absTarget); err == nil {
		absTarget = et
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return absTarget, true
}

func (s *Server) containedMediaPath(p string) (string, bool) {
	s.mu.RLock()
	st := s.storageCfg
	s.mu.RUnlock()
	snapDir := filepath.Join(os.TempDir(), "sauron-active-play")
	if s.rec != nil {
		snapDir = s.rec.ActiveSnapDir()
	}
	for _, base := range []string{st.RecordingDirectory, st.ExportDirectory, s.cfg.RecordingDir, s.cfg.ExportDir, s.cfg.ThumbsDir, snapDir} {
		if resolved, ok := containedInDir(p, base); ok {
			return resolved, true
		}
	}
	return "", false
}

func checkNotModified(w http.ResponseWriter, r *http.Request, etag, cacheControl string) bool {
	if r == nil || etag == "" || !camnet.MatchETag(r.Header.Get("If-None-Match"), etag) {
		return false
	}
	w.Header().Set("ETag", etag)
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	w.WriteHeader(http.StatusNotModified)
	return true
}

func writeJSONWithETag(w http.ResponseWriter, r *http.Request, status int, v any, cacheControl string, explicitETag ...string) {
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	var etag string
	if len(explicitETag) > 0 && explicitETag[0] != "" {
		etag = explicitETag[0]
		if status == http.StatusOK && r != nil {
			w.Header().Set("ETag", etag)
			if camnet.MatchETag(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= 64<<10 {
			jsonBufPool.Put(buf)
		}
	}()
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		writeErr(w, http.StatusInternalServerError, "encode response failed")
		return
	}
	payload := buf.Bytes()
	if status == http.StatusOK && r != nil && etag == "" {
		etag = camnet.WeakETag("", len(payload), payload)
		w.Header().Set("ETag", etag)
		if camnet.MatchETag(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func decodeBody(w http.ResponseWriter, r *http.Request, out any) bool {
	if r.Body == nil {
		return true
	}
	if ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))); ct != "" && !strings.HasPrefix(ct, "application/json") {
		if r.Header.Get("Origin") != "" || strings.HasPrefix(ct, "text/plain") || strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data") {
			writeErr(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return false
		}
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(out); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) { writeJSONWithETag(w, nil, status, v, "") }

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
