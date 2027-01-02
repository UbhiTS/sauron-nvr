package api

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"sauron-nvr/internal/discovery"
	"sauron-nvr/internal/models"
)

func isIndoorRoute(path string) bool {
	if path == proxyPath || path == proxyTestPath {
		return true
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/cameras/")
	if !ok {
		return false
	}
	i := strings.LastIndexByte(rest, '/')
	if i <= 0 {
		return false
	}
	switch rest[i+1:] {
	case "controls", "deterrence", "talk":
		return true
	}
	return false
}

// Older LGs use the package ID as the file host. Newer LGs append "-webos".
// Match only those exact Sauron origins, never a general file:// prefix.
const tvLegacyOrigin = "file://com.sauron.nvr.tv"
const tvAppOrigin = tvLegacyOrigin + "-webos"

const proxyPath = "/api/v1/system/control-proxy"
const proxyTestPath = proxyPath + "/test"
const proxySetting = "control_proxy"

type controlProxy struct {
	Address  netip.Addr `json:"address"`
	Origin   string     `json:"origin"`
	Talk     bool       `json:"talk"`
	Warnings bool       `json:"warnings"`
}

func (p controlProxy) valid() bool {
	if p == (controlProxy{}) {
		return true
	}
	u, err := url.Parse(p.Origin)
	if err != nil || u.Hostname() == "" || p.Origin != "https://"+strings.ToLower(u.Host) {
		return false
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return false
		}
	}
	return p.Address.IsPrivate() && p.Address.Zone() == "" && !p.Address.Is4In6() &&
		!strings.ContainsAny(u.Host, "*%") && !strings.HasSuffix(u.Host, ":")
}

func localRecorderHost(host string) bool {
	u, err := url.Parse("http://" + host)
	if err != nil || u.Host != host || u.Hostname() == "" {
		return false
	}
	name := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if addr, err := netip.ParseAddr(name); err == nil {
		return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast()
	}
	return name != "" && (!strings.Contains(name, ".") || strings.HasSuffix(name, ".local") ||
		strings.HasSuffix(name, ".lan") || strings.HasSuffix(name, ".home.arpa"))
}

func forwarded(r *http.Request) bool {
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Real-IP", "X-Forwarded-Proto", "X-Forwarded-Host"} {
		if len(r.Header.Values(name)) != 0 {
			return true
		}
	}
	return false
}

// The trusted proxy authenticates users and replaces (never appends) all
// four headers. Only the socket peer identifies the proxy.
func (p *controlProxy) matches(r *http.Request, peer netip.Addr) bool {
	if p == nil || peer != p.Address || r.Host == "" || "https://"+r.Host != p.Origin ||
		len(r.Header.Values("Forwarded")) != 0 {
		return false
	}
	for _, name := range []string{"X-Forwarded-For", "X-Real-IP", "X-Forwarded-Proto", "X-Forwarded-Host"} {
		if len(r.Header.Values(name)) != 1 {
			return false
		}
	}
	client := r.Header.Get("X-Real-IP")
	ip, err := netip.ParseAddr(client)
	return err == nil && ip.Zone() == "" && client == r.Header.Get("X-Forwarded-For") &&
		r.Header.Get("X-Forwarded-Proto") == "https" && r.Header.Get("X-Forwarded-Host") == r.Host
}

func (p *controlProxy) allow(r *http.Request, peer netip.Addr) bool {
	if !p.matches(r, peer) {
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	if site != "" && site != "same-origin" {
		return false
	}
	origins := r.Header.Values("Origin")
	read := r.Method == http.MethodGet && (r.URL.Path == proxyPath || strings.HasSuffix(r.URL.Path, "/controls"))
	if read && len(origins) == 0 {
		return site == "same-origin"
	}
	if len(origins) != 1 || origins[0] != p.Origin {
		return false
	}
	switch {
	case read:
		return true
	case r.Method == http.MethodGet && (strings.HasSuffix(r.URL.Path, "/talk") || r.URL.Path == proxyTestPath):
		return p.Talk && websocket.IsWebSocketUpgrade(r)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/deterrence"):
		return p.Warnings
	}
	return false
}

// The broader viewing CORS rules do not apply to physical camera controls.
func (c *indoorControls) allowRequest(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	ip := peer.Addr().Unmap()
	if err != nil || !(ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
		return false
	}
	if len(r.Header.Values("Sec-Fetch-Site")) > 1 {
		return false
	}
	p := c.proxy.Load()
	if forwarded(r) || (p != nil && p.Address == ip) {
		return p.allow(r, ip)
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	origins := r.Header.Values("Origin")
	if r.URL.Path == proxyPath || r.URL.Path == proxyTestPath {
		// Only a direct LAN browser may change the trust boundary.
		if !localRecorderHost(r.Host) {
			return false
		}
		if r.Method == http.MethodGet && r.URL.Path == proxyPath && len(origins) == 0 {
			return true
		}
		scheme := "http://"
		if r.TLS != nil {
			scheme = "https://"
		}
		return len(origins) == 1 && r.Host != "" && origins[0] == scheme+r.Host
	}
	if len(origins) == 0 {
		return true // Native client.
	}
	if len(origins) != 1 || r.Host == "" {
		return false
	}
	if origins[0] == tvAppOrigin || origins[0] == tvLegacyOrigin {
		rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/cameras/")
		id, action, _ := strings.Cut(rest, "/")
		if !ok || id == "" || id == "." || id == ".." || r.Header.Get("Upgrade") != "" {
			return false
		}
		return (r.Method == http.MethodGet && action == "controls") ||
			(r.Method == http.MethodPost && action == "deterrence")
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	return strings.EqualFold(origins[0], scheme+r.Host)
}

type indoorControls struct {
	proxy                    atomic.Pointer[controlProxy]
	root                     context.Context
	supported                func(models.Camera) (bool, bool, bool)
	set                      func(context.Context, models.Camera, string, bool) error
	open                     func(context.Context, models.Camera) (io.WriteCloser, error)
	hold, talkLimit, deadman time.Duration

	mu      sync.Mutex
	alarms  map[alarmKey]*alarm
	talking map[string]bool
}

func newIndoorControls(ctx context.Context) *indoorControls {
	if ctx == nil {
		ctx = context.Background()
	}
	return &indoorControls{
		root: ctx, supported: discovery.IndoorControls, set: discovery.SetDeterrence, open: discovery.OpenTalk,
		hold: 10 * time.Second, talkLimit: 30 * time.Second, deadman: time.Second,
		alarms: make(map[alarmKey]*alarm), talking: make(map[string]bool),
	}
}

// Close cancels active deterrence holds and waits briefly for hardware Off confirmations.
func (c *indoorControls) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	active := make([]*alarm, 0, len(c.alarms))
	for _, a := range c.alarms {
		a.stop()
		active = append(active, a)
	}
	c.mu.Unlock()
	if len(active) == 0 {
		return
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for _, a := range active {
		select {
		case <-a.done:
		case <-deadline.C:
			return
		}
	}
}

func (s *Server) handleControlProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		var next *controlProxy
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		d.DisallowUnknownFields()
		if media != "application/json" || len(r.Header.Values("Content-Type")) != 1 ||
			d.Decode(&next) != nil || next == nil || d.Decode(new(any)) != io.EOF || !next.valid() {
			writeErr(w, http.StatusBadRequest, "Enter a private proxy IP and an HTTPS origin without a path.")
			return
		}
		s.mu.Lock()
		err := s.store.SetSetting(proxySetting, next)
		if err == nil {
			s.indoor.proxy.Store(next)
			s.settingsRev.Add(1)
		}
		s.mu.Unlock()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "Could not save remote controls.")
			return
		}
	}
	p := s.indoor.proxy.Load()
	if p == nil {
		p = &controlProxy{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"proxy": p, "editable": !forwarded(r)})
}

func (c *indoorControls) capabilities(r *http.Request, cam models.Camera) *models.LiveControls {
	talk, light, siren := c.supported(cam)
	p := c.proxy.Load()
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if forwarded(r) || (p != nil && p.Address == peer.Addr().Unmap()) {
		if err != nil || !p.matches(r, peer.Addr().Unmap()) {
			return &models.LiveControls{}
		}
		talk, light, siren = talk && p.Talk, light && p.Warnings, siren && p.Warnings
	}
	return &models.LiveControls{Talk: talk, Light: light, Siren: siren}
}

func (s *Server) handleIndoorControls(w http.ResponseWriter, r *http.Request) {
	cam, ok := s.mustCamera(w, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.indoor.capabilities(r, *cam))
}

type alarmKey struct{ id, kind string }
type alarm struct {
	stop    context.CancelFunc
	done    chan struct{}
	stopped bool // Read only after done closes.
}

func (s *Server) handleDeterrence(w http.ResponseWriter, r *http.Request) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		writeErr(w, http.StatusUnsupportedMediaType, "application/json required")
		return
	}
	var cmd struct {
		Kind   string `json:"kind"`
		Active *bool  `json:"active"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	d.DisallowUnknownFields()
	if d.Decode(&cmd) != nil || d.Decode(&struct{}{}) != io.EOF || cmd.Active == nil || (cmd.Kind != "light" && cmd.Kind != "siren") {
		writeErr(w, http.StatusBadRequest, "expected kind and active")
		return
	}
	cam, ok := s.mustCamera(w, r.PathValue("id"))
	if !ok {
		return
	}
	c := s.indoor
	_, light, siren := c.supported(*cam)
	if (cmd.Kind == "light" && !light) || (cmd.Kind == "siren" && !siren) {
		writeErr(w, http.StatusForbidden, "control unavailable")
		return
	}
	switch c.command(r.Context(), *cam, cmd.Kind, *cmd.Active) {
	case http.StatusOK:
		writeJSON(w, http.StatusOK, cmd)
	case http.StatusConflict:
		writeErr(w, http.StatusConflict, "control in use or stopping")
	default:
		writeErr(w, http.StatusBadGateway, "camera did not confirm command")
	}
}

// A repeated activation cannot extend the deadline. Off cancels any in-flight
// activation and joins its cleanup, even when the initiating client has left.
func (c *indoorControls) command(ctx context.Context, cam models.Camera, kind string, active bool) int {
	if active && (ctx.Err() != nil || c.root.Err() != nil) {
		return http.StatusBadGateway
	}
	key := alarmKey{cam.ID, kind}
	c.mu.Lock()
	a := c.alarms[key]
	if active && a != nil {
		c.mu.Unlock()
		return http.StatusConflict
	}
	if a != nil {
		select {
		case <-a.done:
			// The last stop failed. An explicit Off can always try again.
		default:
			a.stop()
			c.mu.Unlock()
			return a.wait(ctx)
		}
	}
	hold, stop := context.WithTimeout(c.root, c.hold)
	a = &alarm{stop: stop, done: make(chan struct{})}
	c.alarms[key] = a
	c.mu.Unlock()

	// Start the stop only after the activation has returned. A late On must
	// never overtake the matching Off. A missing On acknowledgement may still
	// mean the hardware activated, so failed attempts also get an explicit Off.
	if active {
		start, cancel := context.WithTimeout(hold, 3*time.Second)
		detach := context.AfterFunc(ctx, cancel)
		err := c.set(start, cam, kind, true)
		detach()
		if err != nil || start.Err() != nil || ctx.Err() != nil {
			stop()
		}
		cancel()
	} else {
		stop() // Also allow an explicit Off without a known activation.
	}
	context.AfterFunc(hold, func() {
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
			}
			off, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := c.set(off, cam, kind, false)
			cancel()
			if err == nil {
				a.stopped = true
				break
			}
		}
		c.mu.Lock()
		if a.stopped {
			delete(c.alarms, key)
		} else {
			// Keep the output reserved for the camera's own timeout if the
			// stop could not be confirmed. Never clear a newer reservation.
			time.AfterFunc(c.hold, func() {
				c.mu.Lock()
				if c.alarms[key] == a {
					delete(c.alarms, key)
				}
				c.mu.Unlock()
			})
		}
		close(a.done)
		c.mu.Unlock()
		if !a.stopped {
			log.Print("[controls] camera did not confirm stop after three attempts")
		}
	})
	if !active {
		return a.wait(ctx)
	}
	if hold.Err() != nil {
		return http.StatusBadGateway
	}
	return http.StatusOK
}

func (a *alarm) wait(ctx context.Context) int {
	select {
	case <-a.done:
		if a.stopped {
			return http.StatusOK
		}
	case <-ctx.Done():
	}
	return http.StatusBadGateway
}

const (
	talkFrame = 640 // 20 ms of mono, 16 kHz PCM16LE.
	talkBurst = 12
)

func (c *indoorControls) upgrade(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error) {
	upgrader := websocket.Upgrader{CheckOrigin: c.allowRequest, ReadBufferSize: 1024, WriteBufferSize: 256, HandshakeTimeout: 3 * time.Second}
	return upgrader.Upgrade(w, r, nil)
}

// Exercise the real microphone transport without opening a camera or capturing audio.
func (s *Server) handleControlTest(w http.ResponseWriter, r *http.Request) {
	conn, err := s.indoor.upgrade(w, r)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = conn.WriteJSON(map[string]bool{"ready": true})
}

func (s *Server) handleTalk(w http.ResponseWriter, r *http.Request) {
	cam, ok := s.mustCamera(w, r.PathValue("id"))
	if !ok {
		return
	}
	conn, err := s.indoor.upgrade(w, r)
	if err != nil {
		return
	}
	defer conn.Close()
	send := func(message any) error {
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
		return conn.WriteJSON(message)
	}
	c := s.indoor
	talk, _, _ := c.supported(*cam)
	c.mu.Lock()
	if !talk || c.talking[cam.ID] {
		c.mu.Unlock()
		_ = send(map[string]string{"error": "talk unavailable or busy"})
		return
	}
	c.talking[cam.ID] = true
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.talking, cam.ID); c.mu.Unlock() }()

	ctx, cancel := context.WithTimeout(c.root, c.talkLimit)
	defer cancel()
	detach := context.AfterFunc(r.Context(), cancel)
	defer detach()
	var ready atomic.Bool
	frames := make(chan [talkFrame]byte, talkBurst)
	// Read immediately so a disconnect during device negotiation cancels it.
	go readTalk(conn, &ready, frames, cancel)
	timer := time.AfterFunc(4*time.Second, cancel)
	defer timer.Stop()
	speaker, err := c.open(ctx, *cam)
	if err != nil {
		_ = send(map[string]string{"error": "could not open speaker"})
		return
	}
	defer speaker.Close()
	if !timer.Stop() || ctx.Err() != nil || r.Context().Err() != nil {
		return
	}
	ready.Store(true)
	if send(map[string]bool{"ready": true}) != nil {
		return
	}
	timer.Reset(c.deadman)
	var frame [talkFrame]byte
	for {
		select {
		case <-ctx.Done():
			return
		case frame = <-frames:
			if !timer.Reset(c.deadman) || ctx.Err() != nil || r.Context().Err() != nil {
				return
			}
			if n, err := speaker.Write(frame[:]); err != nil || n != talkFrame {
				return
			}
		}
	}
}

func readTalk(conn *websocket.Conn, ready *atomic.Bool, frames chan<- [talkFrame]byte, cancel context.CancelFunc) {
	defer cancel()
	conn.SetReadLimit(talkFrame)
	var buf [talkFrame + 1]byte
	// Permit short microphone callback bursts, not unbounded queued audio.
	next := time.Now()
	for {
		mt, r, err := conn.NextReader()
		if err != nil || mt != websocket.BinaryMessage || !ready.Load() {
			return
		}
		n, err := io.ReadFull(r, buf[:])
		if n != talkFrame || err != io.ErrUnexpectedEOF {
			return
		}
		now := time.Now()
		if next.Before(now) {
			next = now
		}
		next = next.Add(20 * time.Millisecond)
		if next.Sub(now) > talkBurst*20*time.Millisecond {
			return
		}
		select {
		case frames <- [talkFrame]byte(buf[:talkFrame]):
		default:
			return
		}
	}
}
