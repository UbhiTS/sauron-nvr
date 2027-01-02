package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"math"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sauron-nvr/internal/ai"
	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/config"
	"sauron-nvr/internal/db"
	"sauron-nvr/internal/discovery"
	"sauron-nvr/internal/exporter"
	"sauron-nvr/internal/go2rtc"
	"sauron-nvr/internal/models"
	"sauron-nvr/internal/recorder"
)

// ServerVersion is the canonical Sauron NVR server release version.
const ServerVersion = "v1.19.0"

var trustedLANStatus = map[string]any{"mode": "trusted-lan", "authEnabled": false, "authenticated": true, "role": "admin"}

type activeMotionListener struct {
	cancel    context.CancelFunc
	signature string
}

type cachedDirProbe struct {
	status    map[string]any
	checkedAt time.Time
	probedAt  time.Time
}

// Server wires all Sauron NVR subsystems into a single hardened HTTP handler.
type Server struct {
	cfg           *config.Config
	store         *db.Store
	hw            *models.HardwareProfile
	g2            *go2rtc.Manager
	rec           *recorder.Manager
	exp           *exporter.Service
	aiBridge      *ai.Bridge
	motionTracker *ai.MotionEventTracker
	startedAt     time.Time
	hostname      string
	rootCtx       context.Context
	layoutRev     atomic.Uint64
	settingsRev   atomic.Uint64
	metrics       *routeMetrics
	hub           *eventHub
	indoor        *indoorControls
	sysMon        *sysMetricsTracker
	memMu         sync.Mutex
	memCached     runtime.MemStats
	memCachedAt   time.Time

	mu            sync.RWMutex
	storageCfg    models.StorageSettings
	computeCfg    models.ComputeSettings
	motionWorkers map[string]activeMotionListener
	encoderCaps   map[string]*models.CameraEncoderCaps
	dirCache      map[string]cachedDirProbe
	ffmpegOnce    sync.Once
	ffmpegPath    string

	playback             recorder.PlaybackIndex
	frameSem             chan struct{}
	testStreamSem        chan struct{}
	discoverSem          chan struct{}
	backfillSem          chan struct{}
	frameCache           *frameLRU
	tlCache              *timelineCache
	allowLoopbackCameras bool
	frameCmd             func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func NewServer(ctx context.Context, cfg *config.Config, store *db.Store, hw *models.HardwareProfile, g2 *go2rtc.Manager, rec *recorder.Manager, exp *exporter.Service, aiBridge *ai.Bridge) *Server {
	var snapFn ai.ResizedSnapshotFunc
	if g2 != nil {
		snapFn = g2.FetchSnapshotResized
	}
	host, _ := os.Hostname()
	s := &Server{
		cfg: cfg, store: store, hw: hw, g2: g2, rec: rec, exp: exp, aiBridge: aiBridge,
		motionTracker: ai.NewMotionEventTracker(store, cfg.ThumbsDir, snapFn),
		startedAt:     time.Now(), hostname: host, rootCtx: ctx, metrics: newRouteMetrics(), hub: newEventHub(),
		indoor:        newIndoorControls(ctx),
		motionWorkers: map[string]activeMotionListener{}, encoderCaps: map[string]*models.CameraEncoderCaps{},
		dirCache: map[string]cachedDirProbe{}, frameSem: make(chan struct{}, 3),
		testStreamSem: make(chan struct{}, 4), discoverSem: make(chan struct{}, 2), backfillSem: make(chan struct{}, 4),
		frameCache: newFrameLRU(192, 6<<20, 2*time.Minute), tlCache: newTimelineCache(16, 4<<20, 10*time.Second),
	}
	s.layoutRev.Store(1)
	s.settingsRev.Store(1)
	s.sysMon = newSysMetricsTracker(func() string {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.storageCfg.RecordingDirectory
	})
	var proxy controlProxy
	if ok, err := store.GetSetting(proxySetting, &proxy); err != nil || !proxy.valid() {
		log.Printf("[config] invalid camera proxy setting, remote controls disabled")
	} else if ok {
		s.indoor.proxy.Store(&proxy)
	}

	if ctx != nil && !(cfg.DisableGo2RTC && cfg.DisableRec) {
		go func() {
			t := time.NewTicker(10 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.motionTracker.Tick()
				}
			}
		}()
		go s.startCameraMetadataBackfill(ctx)
	}

	var st models.StorageSettings
	if ok, _ := store.GetSetting("storage", &st); !ok || st.RecordingDirectory == "" {
		st = models.StorageSettings{
			RecordingDirectory: cfg.RecordingDir, ExportDirectory: cfg.ExportDir, SegmentMinutes: cfg.SegmentMinutes,
			RetentionDaysContinuous: 30, RetentionDaysSmartEvent: 90, RetentionDaysBookmarked: 365, FreeSpaceReservePct: 10,
		}
		_ = store.SetSetting("storage", st)
	}
	if st.SegmentMinutes <= 0 {
		st.SegmentMinutes = cfg.SegmentMinutes
	}
	if st.FreeSpaceReservePct <= 0 {
		st.FreeSpaceReservePct = 10
	}
	s.storageCfg = st
	if rec != nil {
		rec.UpdateStorageConfig(st)
		if ctx != nil && !cfg.DisableRec {
			s.playback.Start(ctx, cfg.DataDir, rec)
		}
	}

	var cc models.ComputeSettings
	if ok, _ := store.GetSetting("compute", &cc); !ok || !s.isModeValid(cc.ActiveModeID) {
		if hw != nil {
			cc = models.ComputeSettings{ActiveModeID: hw.DefaultModeID}
		}
		_ = store.SetSetting("compute", cc)
	}
	s.computeCfg = cc
	if hw != nil {
		s.hw.ActiveModeID, s.hw.CustomRouting = cc.ActiveModeID, cc.CustomRouting
	}
	return s
}

func (s *Server) ffmpegBinary() string {
	s.ffmpegOnce.Do(func() {
		bin := firstNonEmpty(s.cfg.FFmpegBin, "ffmpeg")
		if p, err := exec.LookPath(bin); err == nil {
			s.ffmpegPath = p
		} else {
			s.ffmpegPath = bin
		}
	})
	return s.ffmpegPath
}

// Close releases background playback indexers, motion listeners, and active camera warnings.
func (s *Server) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	for id, w := range s.motionWorkers {
		w.cancel()
		delete(s.motionWorkers, id)
	}
	s.mu.Unlock()
	s.playback.Stop()
	s.indoor.Close()
}

func (s *Server) SyncAllCameras() {
	cams, err := s.store.ListCameras()
	if err != nil {
		log.Printf("[api] failed listing cameras for sync: %v", err)
		return
	}
	if s.g2 != nil {
		if err := s.g2.SyncConfig(cams); err != nil {
			log.Printf("[api] go2rtc sync error: %v", err)
		}
	}
	if s.rec != nil {
		s.rec.SyncCameras(cams)
	}
	s.syncMotionListeners(cams)
	s.hub.publish("camera_health", map[string]any{"count": len(cams), "ts": time.Now().UnixMilli()})
}

func (s *Server) syncMotionListeners(cams []models.Camera) {
	if s.rootCtx == nil || (s.cfg.DisableGo2RTC && s.cfg.DisableRec) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	type desired struct {
		cam models.Camera
		sig string
	}
	want := map[string]desired{}
	for _, c := range cams {
		if c.Recording.MotionSource == "off" || c.Recording.MotionSource == "continuous-only" {
			continue
		}
		if host, user, pass := camnet.CameraCredentials(c); host != "" {
			want[c.ID] = desired{c, fmt.Sprintf("%s:%d|%s|%s|%s", host, camnet.EffectiveHTTPPort(c.OnvifPort), user, pass, c.Recording.MotionSource)}
		}
	}
	for cid, cur := range s.motionWorkers {
		if d, ok := want[cid]; !ok || cur.signature != d.sig {
			cur.cancel()
			delete(s.motionWorkers, cid)
		}
	}
	for cid, d := range want {
		if _, exists := s.motionWorkers[cid]; exists {
			continue
		}
		lCtx, cancel := context.WithCancel(s.rootCtx)
		s.motionWorkers[cid] = activeMotionListener{cancel: cancel, signature: d.sig}
		go discovery.RunCameraMotionListener(lCtx, d.cam, func(sig discovery.MotionSignal) {
			if s.motionTracker != nil {
				if evID, err := s.motionTracker.HandleSignal(lCtx, sig.Camera, sig.Active, sig.Code, sig.Source); err != nil {
					log.Printf("[motion-event:%s] record error: %v", sig.Camera.ID, err)
				} else if evID != "" {
					s.hub.publish("event", map[string]any{"eventId": evID, "cameraId": sig.Camera.ID, "active": sig.Active})
				}
			}
		})
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	routes := []struct {
		p string
		h http.HandlerFunc
	}{
		{"GET /api/v1/healthz", s.handleHealthz}, {"GET /api/v1/readyz", s.handleReadyz},
		{"GET /api/v1/ping", s.handlePing}, {"GET /api/v1/auth/status", s.handleAuthStatus},
		{"GET /api/v1/system/hardware", s.handleGetHardware}, {"GET /api/v1/system/diagnostics", s.handleGetDiagnostics},
		{"GET /api/v1/system/bandwidth", s.handleGetBandwidth}, {"GET /api/v1/system/recording-stats", s.handleGetRecordingStats},
		{"GET /api/v1/system/metrics", s.handleGetSystemMetrics},
		{"GET " + proxyPath, s.handleControlProxy}, {"PUT " + proxyPath, s.handleControlProxy},
		{"GET " + proxyTestPath, s.handleControlTest},
		{"PUT /api/v1/system/compute", s.handlePutCompute}, {"GET /api/v1/bootstrap", s.handleBootstrap},
		{"GET /api/v1/rev", s.handleRevisions}, {"GET /api/v1/stream/events", s.handleSSE},
		{"GET /api/v1/layout-prefs", s.handleGetLayoutPrefs}, {"PUT /api/v1/layout-prefs", s.handlePutLayoutPrefs},
		{"GET /api/v1/storage", s.handleGetStorage}, {"POST /api/v1/storage/validate", s.handleValidateStorage},
		{"PUT /api/v1/storage", s.handlePutStorage}, {"POST /api/v1/storage/rebuild-index", s.handleRebuildIndex},
		{"GET /api/v1/cameras", s.handleListCameras}, {"POST /api/v1/cameras", s.handleCreateCamera},
		{"POST /api/v1/cameras/bulk", s.handleBulkCreateCameras}, {"PUT /api/v1/cameras/bulk", s.handleBulkUpdateCameras},
		{"PUT /api/v1/cameras/{id}", s.handleUpdateCamera}, {"DELETE /api/v1/cameras/{id}", s.handleDeleteCamera},
		{"GET /api/v1/cameras/{id}/encoder-caps", s.handleGetCameraEncoderCaps},
		{"GET /api/v1/cameras/{id}/controls", s.handleIndoorControls},
		{"POST /api/v1/cameras/{id}/deterrence", s.handleDeterrence},
		{"GET /api/v1/cameras/{id}/talk", s.handleTalk},
		{"PUT /api/v1/cameras/{id}/recording", s.handlePutCameraRecording},
		{"POST /api/v1/cameras/discover", s.handleDiscoverCameras}, {"POST /api/v1/cameras/probe-ip", s.handleProbeIP},
		{"POST /api/v1/cameras/test-stream", s.handleTestStream},
		{"GET /api/v1/recordings/days", s.handleRecordedDays}, {"GET /api/v1/timeline", s.handleTimeline},
		{"GET /api/v1/recordings/play", s.handlePlayRecording}, {"GET /api/v1/recordings/frame", s.handleRecordingFrame},
		{"GET /api/v1/recordings/prepare", s.handlePrepareRecording},
		{"GET /api/v1/events", s.handleListEvents}, {"GET /api/v1/events/{id}/thumb", s.handleEventThumb},
		{"GET /api/v1/people", s.handleListPeople}, {"PUT /api/v1/people/{id}", s.handleUpdatePerson},
		{"GET /api/v1/people/{id}/avatar", s.handlePersonAvatar},
		{"POST /api/v1/export", s.handleExportClip}, {"GET /api/v1/exports/{id}/download", s.handleDownloadExport},
	}
	for _, rt := range routes {
		mux.HandleFunc(rt.p, rt.h)
	}
	if s.g2 != nil {
		mux.HandleFunc("POST /api/stream/webrtc", s.g2.HandleWebRTC)
		mux.HandleFunc("GET /api/stream/mse", s.g2.HandleMSE)
		mux.HandleFunc("GET /api/stream/hls/", s.g2.HandleHLS)
		mux.HandleFunc("GET /api/stream/snapshot", s.g2.HandleSnapshot)
		if s.cfg.HAEnabled {
			// Native Home Assistant & standard go2rtc client endpoints (http://<sauron>:8090)
			mux.HandleFunc("GET /api", s.g2.HandleHAInfo)
			mux.HandleFunc("GET /api/schemes", s.g2.HandleHASchemes)
			mux.HandleFunc("/api/streams", s.g2.HandleHAStreams)
			mux.HandleFunc("/api/preload", s.g2.HandleHAPreload)
			mux.HandleFunc("POST /api/webrtc", s.g2.HandleHAWebRTC)
			mux.HandleFunc("GET /api/ws", s.g2.HandleHAWS)
			mux.HandleFunc("GET /api/frame.jpeg", s.g2.HandleHAFrameJPEG)
			mux.HandleFunc("GET /api/stream.mp4", s.g2.HandleHAMP4)
		}
	}
	mux.HandleFunc("/tv/", func(w http.ResponseWriter, r *http.Request) {
		s.serveStaticFile(w, r, s.cfg.TVDir, strings.TrimPrefix(r.URL.Path, "/tv"))
	})
	mux.HandleFunc("/tv", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/tv/", http.StatusFound) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, http.StatusNotFound, "API endpoint not found")
			return
		}
		s.serveStaticFile(w, r, s.cfg.WebDir, r.URL.Path)
	})
	return s.wrapMiddleware(mux)
}

// --- Health, Bootstrap, Revisions, SSE & Diagnostics ---

func addServerTimeFields(m map[string]any, now time.Time) {
	tzName, tzOff := now.Zone()
	m["serverTimeMs"] = now.UnixMilli()
	m["todayIso"] = now.Format("2006-01-02")
	m["serverNowSec"] = now.Hour()*3600 + now.Minute()*60 + now.Second()
	m["serverTimezone"] = tzName
	m["serverUtcOffsetSec"] = tzOff
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": ServerVersion})
}

func (s *Server) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	_, err := s.store.JournalMode()
	s.mu.RLock()
	recDir := s.storageCfg.RecordingDirectory
	s.mu.RUnlock()
	writable, _ := s.cachedDirStatus(recDir)["writable"].(bool)
	code := http.StatusOK
	if err != nil || !writable {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]any{"ok": err == nil && writable, "dbOk": err == nil, "storageWritable": writable, "version": ServerVersion})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, trustedLANStatus)
}

func (s *Server) handlePing(w http.ResponseWriter, _ *http.Request) {
	now := time.Now()
	out := map[string]any{
		"ok": true, "name": "Sauron NVR", "version": ServerVersion, "hostname": s.hostname,
		"uptimeSec": int(time.Since(s.startedAt).Seconds()), "accessMode": "trusted-lan", "requiresPairing": false,
		"cameraCount": s.store.CountCameras(), "canRunLocalAi": s.hw != nil && s.hw.CanRunLocalAI,
		"serverTime": now.UTC().Format(time.RFC3339),
	}
	addServerTimeFields(out, now)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRevisions(w http.ResponseWriter, r *http.Request) {
	cRev, eRev, dRev := s.store.Revisions()
	lRev, segRev := s.layoutRev.Load(), s.store.SegmentsRev()
	etag := fmt.Sprintf(`W/"rev-%d-%d-%d-%d-%d-%d"`, s.startedAt.UnixNano(), cRev, lRev, eRev, dRev, segRev)
	if checkNotModified(w, r, etag, "no-cache") {
		return
	}
	out := map[string]any{
		"camerasRev": cRev, "layoutRev": lRev, "eventsRev": eRev, "daysRev": dRev,
		"segmentsRev": segRev, "startedAtMs": s.startedAt.UnixMilli(),
	}
	addServerTimeFields(out, time.Now())
	writeJSONWithETag(w, r, http.StatusOK, out, "no-cache", etag)
}

func (s *Server) storageSummary(st models.StorageSettings) map[string]any {
	return map[string]any{
		"recordingDirectory": st.RecordingDirectory, "exportDirectory": st.ExportDirectory, "segmentMinutes": st.SegmentMinutes,
		"directoryStatus": s.cachedDirStatus(st.RecordingDirectory), "exportDirectoryStatus": s.cachedDirStatus(st.ExportDirectory),
		"retention": map[string]any{
			"continuousDays": st.RetentionDaysContinuous, "smartEventDays": st.RetentionDaysSmartEvent,
			"bookmarkedDays": st.RetentionDaysBookmarked, "freeSpaceReservePct": st.FreeSpaceReservePct,
		},
	}
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	todayISO := now.Format("2006-01-02")
	cRev, eRev, dRev := s.store.Revisions()
	etag := fmt.Sprintf(`W/"boot-%s-%d-%d-%d-%d-%d-%d"`, todayISO, cRev, s.layoutRev.Load(), s.settingsRev.Load(), eRev, dRev, s.startedAt.UnixNano())
	if checkNotModified(w, r, etag, "private, no-cache") {
		return
	}
	cams, err := s.store.ListCameras()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.enrichCameraHealth(r.Context(), cams)
	for i := range cams {
		s.sanitizeCameraForAPI(r, &cams[i])
	}
	days, _ := s.buildRecordedDays()
	peopleCount, _ := s.store.CountPeople()
	s.mu.RLock()
	st := s.storageCfg
	s.mu.RUnlock()
	out := map[string]any{
		"serverVersion": ServerVersion, "hostname": s.hostname, "canRunLocalAi": s.hw != nil && s.hw.CanRunLocalAI,
		"auth": trustedLANStatus, "cameras": cams, "layoutPrefs": s.loadLayoutPrefs(), "days": days,
		"storage": s.storageSummary(st), "peopleCount": peopleCount,
	}
	addServerTimeFields(out, now)
	writeJSONWithETag(w, r, http.StatusOK, out, "private, no-cache", etag)
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	ch, ok := s.hub.subscribe()
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "too many active event subscribers")
		return
	}
	defer s.hub.unsubscribe(ch)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	writeEvent := func(event, data string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	writeHB := func() bool {
		cRev, eRev, dRev := s.store.Revisions()
		data := fmt.Sprintf("{\"camerasRev\":%d,\"layoutRev\":%d,\"eventsRev\":%d,\"daysRev\":%d,\"segmentsRev\":%d,\"startedAtMs\":%d,\"serverTimeMs\":%d}", cRev, s.layoutRev.Load(), eRev, dRev, s.store.SegmentsRev(), s.startedAt.UnixMilli(), time.Now().UnixMilli())
		return writeEvent("heartbeat", data)
	}
	if !writeHB() {
		return
	}
	var rootDone <-chan struct{}
	if s.rootCtx != nil {
		rootDone = s.rootCtx.Done()
	}
	t := time.NewTicker(25 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-rootDone:
			return
		case msg := <-ch:
			if !writeEvent(msg.event, msg.data) {
				return
			}
		case <-t.C:
			if !writeHB() {
				return
			}
		}
	}
}

func (s *Server) handleGetDiagnostics(w http.ResponseWriter, _ *http.Request) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	s.mu.RLock()
	motionCount := len(s.motionWorkers)
	s.mu.RUnlock()
	out := map[string]any{
		"version": ServerVersion, "hostname": s.hostname, "uptimeSec": int(time.Since(s.startedAt).Seconds()),
		"runtime": map[string]any{
			"goVersion": runtime.Version(), "cpus": runtime.NumCPU(), "goroutines": runtime.NumGoroutine(),
			"heapAllocMb": round1(float64(mem.HeapAlloc) / (1024 * 1024)), "sysMb": round1(float64(mem.Sys) / (1024 * 1024)),
			"numGc": mem.NumGC, "gcPauseTotalMs": round1(float64(mem.PauseTotalNs) / 1e6),
		},
		"db": s.store.Diagnostics(), "frameCache": s.frameCache.stats(), "timelineCache": s.tlCache.stats(),
		"playbackIndex":   s.playback.Stats(),
		"semaphores":      map[string]any{"frameInUse": len(s.frameSem), "frameCap": cap(s.frameSem)},
		"motionListeners": motionCount, "sseClients": s.hub.count(), "routes": s.metrics.snapshot(),
	}
	if s.g2 != nil {
		out["go2rtc"] = s.g2.Diagnostics()
		cams, _ := s.store.ListCameras()
		out["bandwidth"] = s.g2.BandwidthSnapshot(cams).Totals
	}
	if s.rec != nil {
		out["recorder"] = s.rec.Diagnostics()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetBandwidth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cams, _ := s.store.ListCameras()
	var snap go2rtc.BandwidthSnapshot
	if s.g2 != nil {
		s.g2.SampleBandwidthIfStale(r.Context(), 1500*time.Millisecond)
		snap = s.g2.BandwidthSnapshot(cams)
	}
	if s.sysMon != nil {
		s.sysMon.SampleIfStale(1500 * time.Millisecond)
	}
	health := map[string]any{
		"sseClients": s.hub.count(),
		"goroutines": runtime.NumGoroutine(),
		"uptimeSec":  int(time.Since(s.startedAt).Seconds()),
	}
	if s.rec != nil {
		rd := s.rec.Diagnostics()
		health["recordersActive"] = rd["activeWorkers"]
		health["recordersHealthy"] = rd["healthyWorkers"]
		health["recordersFailing"] = rd["failingWorkers"]
	}
	if s.g2 != nil {
		gd := s.g2.Diagnostics()
		hits, _ := gd["snapHits"].(int64)
		stale, _ := gd["snapStaleHits"].(int64)
		misses, _ := gd["snapMisses"].(int64)
		if tot := hits + stale + misses; tot > 0 {
			health["snapHitPct"] = round1(float64(hits+stale) * 100.0 / float64(tot))
		}
	}
	s.mu.RLock()
	recDir := s.storageCfg.RecordingDirectory
	s.mu.RUnlock()
	if recDir != "" {
		ds := s.cachedDirStatus(recDir)
		if fb, ok := ds["freeBytes"].(uint64); ok {
			health["diskFreeBytes"] = fb
		}
		if tb, ok := ds["totalBytes"].(uint64); ok {
			health["diskTotalBytes"] = tb
		}
		if pct, ok := ds["usedPct"].(float64); ok {
			health["diskUsedPct"] = pct
		}
	}
	if s.sysMon != nil {
		sm := s.sysMon.Snapshot()
		if sm.Available {
			health["cpuPct"] = sm.CPUPct
			health["iowaitPct"] = sm.IOWaitPct
			health["diskWriteBps"] = sm.DiskWriteBps
			health["diskReadBps"] = sm.DiskReadBps
			health["diskBusyPct"] = sm.DiskBusyPct
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"available":         snap.Available,
		"warming":           snap.Warming,
		"windowSec":         snap.WindowSec,
		"sampleIntervalSec": snap.SampleIntervalSec,
		"sampledAtMs":       snap.SampledAtMs,
		"totals":            snap.Totals,
		"series":            snap.Series,
		"cameras":           snap.Cameras,
		"health":            health,
	})
}

func (s *Server) handleGetRecordingStats(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.mu.RLock()
	st := s.storageCfg
	s.mu.RUnlock()

	recStats, err := s.store.RecordingDiskStats()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	cams, _ := s.store.ListCameras()
	ds := s.cachedDirStatus(st.RecordingDirectory)
	freeBytes, _ := ds["freeBytes"].(uint64)
	totalBytes, _ := ds["totalBytes"].(uint64)
	var usedBytes uint64
	if totalBytes >= freeBytes {
		usedBytes = totalBytes - freeBytes
	}
	sauronBytes := uint64(max(0, recStats.TotalBytes))
	var otherBytes uint64
	if usedBytes > sauronBytes {
		otherBytes = usedBytes - sauronBytes
	}
	reservePct := st.FreeSpaceReservePct
	if reservePct <= 0 {
		reservePct = 10
	}
	reserveBytes := uint64(math.Round(float64(totalBytes) * float64(reservePct) / 100.0))
	var headroomBytes uint64
	if freeBytes > reserveBytes {
		headroomBytes = freeBytes - reserveBytes
	}

	// Estimate daily write rate from observed 24h bytes, falling back to daily average or live fleet ingest.
	dailyRateBytes := float64(recStats.Last24hBytes)
	var avgDailyBytes int64
	if len(recStats.Daily) > 0 {
		var sum int64
		for _, d := range recStats.Daily {
			sum += d.TotalBytes
		}
		avgDailyBytes = sum / int64(len(recStats.Daily))
	}
	if dailyRateBytes <= 0 && avgDailyBytes > 0 {
		dailyRateBytes = float64(avgDailyBytes)
	}
	if dailyRateBytes <= 0 && s.g2 != nil {
		bw := s.g2.BandwidthSnapshot(cams)
		if bw.Totals.Avg1mIngestBps > 0 {
			dailyRateBytes = float64(bw.Totals.Avg1mIngestBps) / 8.0 * 86400.0
		}
	}
	estDaysLeft := 0.0
	if dailyRateBytes > 0 && headroomBytes > 0 {
		estDaysLeft = math.Round((float64(headroomBytes)/dailyRateBytes)*10) / 10
	}

	// Map per-camera recorder workers from recorder.Diagnostics().
	type workerView struct {
		Running          bool   `json:"running"`
		Stalled          bool   `json:"stalled"`
		Restarts         int64  `json:"restarts"`
		ConsecutiveFails int    `json:"consecutiveFails"`
		LastError        string `json:"lastError,omitempty"`
	}
	workerByKey := map[string]workerView{}
	recSummary := map[string]any{
		"activeWorkers": 0, "healthyWorkers": 0, "failingWorkers": 0,
		"totalRestarts": int64(0), "stallRestarts": int64(0),
		"indexedCacheSize": 0, "remuxOK": int64(0), "remuxFail": int64(0),
		"lastPruneRemoved": int64(0),
	}
	if s.rec != nil {
		rd := s.rec.Diagnostics()
		for _, k := range []string{"activeWorkers", "healthyWorkers", "failingWorkers", "totalRestarts", "stallRestarts", "indexedCacheSize", "remuxOK", "remuxFail", "lastPruneRemoved"} {
			if v, ok := rd[k]; ok {
				recSummary[k] = v
			}
		}
		if ws, ok := rd["workers"].([]map[string]any); ok {
			for _, w := range ws {
				key, _ := w["key"].(string)
				wv := workerView{}
				wv.Running, _ = w["running"].(bool)
				wv.Stalled, _ = w["stalled"].(bool)
				wv.Restarts, _ = w["restarts"].(int64)
				wv.ConsecutiveFails, _ = w["consecutiveFails"].(int)
				wv.LastError, _ = w["lastError"].(string)
				workerByKey[key] = wv
			}
		}
	}

	statsByCam := make(map[string]db.CameraRecordingStats, len(recStats.Cameras))
	for _, cs := range recStats.Cameras {
		statsByCam[cs.CameraID] = cs
	}

	camRows := make([]map[string]any, 0, len(cams))
	seen := map[string]bool{}
	for _, c := range cams {
		seen[c.ID] = true
		cs := statsByCam[c.ID]
		share := 0.0
		if recStats.TotalBytes > 0 {
			share = math.Round(float64(cs.TotalBytes)/float64(recStats.TotalBytes)*1000) / 10
		}
		mw, hasM := workerByKey[c.ID+":main"]
		sw, hasS := workerByKey[c.ID+":sub"]
		wTotal, wHealthy := 0, 0
		var wRestarts int64
		wStalled := false
		wErr := ""
		if hasM {
			wTotal++
			wRestarts += mw.Restarts
			if mw.Running && mw.ConsecutiveFails == 0 && !mw.Stalled {
				wHealthy++
			}
			if mw.Stalled {
				wStalled = true
			}
			if mw.LastError != "" {
				wErr = mw.LastError
			}
		}
		if hasS {
			wTotal++
			wRestarts += sw.Restarts
			if sw.Running && sw.ConsecutiveFails == 0 && !sw.Stalled {
				wHealthy++
			}
			if sw.Stalled {
				wStalled = true
			}
			if wErr == "" && sw.LastError != "" {
				wErr = sw.LastError
			}
		}
		camRows = append(camRows, map[string]any{
			"camId": c.ID, "name": c.Name,
			"mainBytes": cs.MainBytes, "mainSegments": cs.MainSegments,
			"subBytes": cs.SubBytes, "subSegments": cs.SubSegments,
			"totalBytes": cs.TotalBytes, "totalSegments": cs.TotalSegments,
			"last24hBytes": cs.Last24hBytes, "continuity24hPct": cs.Continuity24h,
			"events24h": cs.Events24h, "recordedHours": round1(cs.RecordedHours),
			"oldestDate": cs.OldestDate, "newestDate": cs.NewestDate, "sharePct": share,
			"workersTotal": wTotal, "workersHealthy": wHealthy, "workerRestarts": wRestarts,
			"workerStalled": wStalled, "workerError": wErr,
		})
	}
	// Include any historical camera IDs that still have recordings on disk after deletion.
	for _, cs := range recStats.Cameras {
		if seen[cs.CameraID] {
			continue
		}
		share := 0.0
		if recStats.TotalBytes > 0 {
			share = math.Round(float64(cs.TotalBytes)/float64(recStats.TotalBytes)*1000) / 10
		}
		camRows = append(camRows, map[string]any{
			"camId": cs.CameraID, "name": cs.CameraID,
			"mainBytes": cs.MainBytes, "mainSegments": cs.MainSegments,
			"subBytes": cs.SubBytes, "subSegments": cs.SubSegments,
			"totalBytes": cs.TotalBytes, "totalSegments": cs.TotalSegments,
			"last24hBytes": cs.Last24hBytes, "continuity24hPct": cs.Continuity24h,
			"events24h": cs.Events24h, "recordedHours": round1(cs.RecordedHours),
			"oldestDate": cs.OldestDate, "newestDate": cs.NewestDate, "sharePct": share,
			"workersTotal": 0, "workersHealthy": 0, "workerRestarts": int64(0),
			"workerStalled": false, "workerError": "",
		})
	}

	var diskIO map[string]any
	if s.sysMon != nil {
		s.sysMon.SampleIfStale(1500 * time.Millisecond)
		sm := s.sysMon.Snapshot()
		if sm.DiskDevice != "" || sm.Available {
			diskIO = map[string]any{
				"device": sm.DiskDevice, "readBps": sm.DiskReadBps, "writeBps": sm.DiskWriteBps,
				"readIops": sm.DiskReadIOPS, "writeIops": sm.DiskWriteIOPS,
				"busyPct": sm.DiskBusyPct, "queueDepth": sm.DiskQueueDepth,
			}
		}
	}
	s.mu.RLock()
	motionListeners := len(s.motionWorkers)
	s.mu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"disk": map[string]any{
			"path": st.RecordingDirectory, "valid": ds["valid"], "writable": ds["writable"], "fs": ds["fs"],
			"freeBytes": freeBytes, "totalBytes": totalBytes, "usedBytes": usedBytes, "usedPct": ds["usedPct"],
			"sauronBytes": sauronBytes, "mainBytes": recStats.MainBytes, "subBytes": recStats.SubBytes,
			"otherBytes": otherBytes, "reservePct": reservePct, "reserveBytes": reserveBytes,
			"headroomBytes": headroomBytes, "retentionDaysTarget": st.RetentionDaysContinuous,
			"segmentMinutes": st.SegmentMinutes, "estDaysLeft": estDaysLeft,
		},
		"diskIo": diskIO,
		"totals": map[string]any{
			"totalBytes": recStats.TotalBytes, "mainBytes": recStats.MainBytes, "subBytes": recStats.SubBytes,
			"totalSegments": recStats.TotalSegments, "mainSegments": recStats.MainSegments, "subSegments": recStats.SubSegments,
			"last24hBytes": recStats.Last24hBytes, "last24hMainBytes": recStats.Last24hMainBytes, "last24hSubBytes": recStats.Last24hSubBytes,
			"events24h": recStats.Events24h, "avgContinuity24hPct": recStats.AvgContinuity24h,
			"motionListeners": motionListeners,
			"avgDailyBytes": avgDailyBytes, "recordedDays": recStats.RecordedDays,
			"oldestDate": recStats.OldestDate, "newestDate": recStats.NewestDate,
		},
		"recorder":      recSummary,
		"playbackCache": s.playback.Stats(),
		"daily":         recStats.Daily,
		"cameras":       camRows,
	})
}

func (s *Server) cachedMemStats() runtime.MemStats {
	s.memMu.Lock()
	defer s.memMu.Unlock()
	if s.memCachedAt.IsZero() || time.Since(s.memCachedAt) >= 10*time.Second {
		runtime.ReadMemStats(&s.memCached)
		s.memCachedAt = time.Now()
	}
	return s.memCached
}

func (s *Server) handleGetSystemMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	mem := s.cachedMemStats()
	s.mu.RLock()
	motionCount := len(s.motionWorkers)
	s.mu.RUnlock()
	cams, _ := s.store.ListCameras()

	var sysSnap SysMetricsSnapshot
	if s.sysMon != nil {
		s.sysMon.SampleIfStale(1500 * time.Millisecond)
		sysSnap = s.sysMon.Snapshot()
	}
	var viewers []go2rtc.ActiveViewerClient
	var g2Diag map[string]any
	if s.g2 != nil {
		s.g2.SampleBandwidthIfStale(r.Context(), 1500*time.Millisecond)
		viewers = s.g2.ActiveViewers(cams)
		g2Diag = s.g2.Diagnostics()
	}
	if viewers == nil {
		viewers = []go2rtc.ActiveViewerClient{}
	}

	type routeRow struct {
		Route  string  `json:"route"`
		Count  uint64  `json:"count"`
		P50Ms  float64 `json:"p50Ms"`
		P95Ms  float64 `json:"p95Ms"`
		MaxMs  float64 `json:"maxMs"`
		Errors uint64  `json:"errors"`
	}
	rawRoutes := s.metrics.snapshot()
	routes := make([]routeRow, 0, len(rawRoutes))
	for name, val := range rawRoutes {
		m, ok := val.(map[string]any)
		if !ok {
			continue
		}
		cnt, _ := m["count"].(uint64)
		p50, _ := m["p50Ms"].(float64)
		p95, _ := m["p95Ms"].(float64)
		mx, _ := m["maxMs"].(float64)
		errs, _ := m["errors"].(uint64)
		routes = append(routes, routeRow{Route: name, Count: cnt, P50Ms: p50, P95Ms: p95, MaxMs: mx, Errors: errs})
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].P95Ms != routes[j].P95Ms {
			return routes[i].P95Ms > routes[j].P95Ms
		}
		return routes[i].Count > routes[j].Count
	})
	if len(routes) > 8 {
		routes = routes[:8]
	}

	rtInfo := map[string]any{
		"version": ServerVersion, "hostname": s.hostname,
		"uptimeSec": int(time.Since(s.startedAt).Seconds()),
		"motionListeners": motionCount, "sseClients": s.hub.count(),
		"goroutines": runtime.NumGoroutine(),
		"heapAllocMb": round1(float64(mem.HeapAlloc) / (1024 * 1024)),
		"sysMb": round1(float64(mem.Sys) / (1024 * 1024)),
		"numGc": mem.NumGC, "gcPauseTotalMs": round1(float64(mem.PauseTotalNs) / 1e6),
	}
	if g2Diag != nil {
		rtInfo["go2rtcUptimeSec"] = g2Diag["uptimeSec"]
		rtInfo["go2rtcRestarts"] = g2Diag["restartCount"]
		rtInfo["go2rtcState"] = g2Diag["state"]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"system":  sysSnap,
		"runtime": rtInfo,
		"viewers": viewers,
		"caches": map[string]any{
			"db":            s.store.Diagnostics(),
			"go2rtc":        g2Diag,
			"playbackIndex": s.playback.Stats(),
			"timelineCache": s.tlCache.stats(),
			"frameCache":    s.frameCache.stats(),
			"semaphores":    map[string]any{"frameInUse": len(s.frameSem), "frameCap": cap(s.frameSem)},
		},
		"routes": routes,
	})
}

func (s *Server) handleGetHardware(w http.ResponseWriter, r *http.Request) {
	if s.hw == nil {
		writeErr(w, http.StatusServiceUnavailable, "hardware profile unavailable")
		return
	}
	s.mu.RLock()
	cp := *s.hw
	cp.ActiveModeID, cp.CustomRouting = s.computeCfg.ActiveModeID, s.computeCfg.CustomRouting
	s.mu.RUnlock()
	if s.aiBridge != nil {
		h := s.aiBridge.Health(r.Context())
		cp.AIWorkerReady, cp.AIWorkerProvider = h.Ready, h.Provider
	}
	writeJSONWithETag(w, r, http.StatusOK, cp, "private, max-age=30")
}

func (s *Server) handlePutCompute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ActiveModeID, ModeID string
		CustomRouting        map[string]string
	}
	if !decodeBody(w, r, &req) {
		return
	}
	modeID := firstNonEmpty(req.ActiveModeID, req.ModeID)
	if !s.isModeValid(modeID) {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("compute mode %q is not supported by detected hardware on this host", modeID))
		return
	}
	if len(req.CustomRouting) > 0 && s.hw != nil {
		valid := map[string]bool{"none": true}
		for _, d := range s.hw.DetectedDevices {
			valid[d.ID] = true
		}
		for stage, devID := range req.CustomRouting {
			if !valid[devID] {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("device %q for stage %q was not detected on this host", devID, stage))
				return
			}
		}
	}
	next := models.ComputeSettings{ActiveModeID: modeID, CustomRouting: req.CustomRouting}
	if err := s.store.SetSetting("compute", next); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.mu.Lock()
	s.computeCfg = next
	if s.hw != nil {
		s.hw.ActiveModeID, s.hw.CustomRouting = modeID, req.CustomRouting
	}
	s.mu.Unlock()
	if s.aiBridge != nil && s.hw != nil {
		s.aiBridge.SetCanRunLocalAI(s.hw.CanRunLocalAI && modeID != "recorder-only")
	}
	s.settingsRev.Add(1)
	s.handleGetHardware(w, r)
}

func (s *Server) isModeValid(modeID string) bool {
	if modeID == "" || s.hw == nil {
		return false
	}
	for _, m := range s.hw.AvailableModes {
		if m.ID == modeID {
			return true
		}
	}
	return false
}

// --- Storage ---

func (s *Server) handleGetStorage(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	st := s.storageCfg
	s.mu.RUnlock()
	usage, totalSegs, totalBytes, _ := s.store.StorageUsageByCamera()
	cams, _ := s.store.ListCameras()
	camNames := make(map[string]string, len(cams))
	for _, c := range cams {
		camNames[c.ID] = c.Name
	}
	perCam := make([]map[string]any, 0, len(usage))
	for _, u := range usage {
		share := 0.0
		if totalBytes > 0 {
			share = math.Round(float64(u.TotalBytes)/float64(totalBytes)*1000) / 10
		}
		perCam = append(perCam, map[string]any{
			"cameraId": u.CameraID, "cameraName": firstNonEmpty(camNames[u.CameraID], u.CameraID),
			"segmentCount": u.SegmentCount, "totalBytes": u.TotalBytes,
			"usedGb": math.Round(float64(u.TotalBytes)/(1024*1024*1024)*100) / 100, "sharePct": share,
		})
	}
	out := s.storageSummary(st)
	out["perCamera"], out["totalSegments"], out["totalBytes"] = perCam, totalSegs, totalBytes
	if s.g2 != nil {
		out["go2rtc"] = s.g2.Status()
	}
	writeJSONWithETag(w, r, http.StatusOK, out, "private, no-cache")
}

func (s *Server) handleValidateStorage(w http.ResponseWriter, r *http.Request) {
	var req struct{ Path string }
	if !decodeBody(w, r, &req) {
		return
	}
	writeJSON(w, http.StatusOK, inspectDirStatus(strings.TrimSpace(req.Path), true, false))
}

func (s *Server) handlePutStorage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RecordingDirectory, ExportDirectory                                                                            string
		SegmentMinutes, RetentionDaysContinuous, RetentionDaysSmartEvent, RetentionDaysBookmarked, FreeSpaceReservePct int
		Retention                                                                                                      *struct{ ContinuousDays, SmartEventDays, BookmarkedDays, FreeSpaceReservePct int }
	}
	if !decodeBody(w, r, &req) {
		return
	}
	s.mu.RLock()
	next := s.storageCfg
	s.mu.RUnlock()
	for _, d := range []struct {
		raw   string
		dst   *string
		label string
		saved bool
	}{{req.RecordingDirectory, &next.RecordingDirectory, "recording", true}, {req.ExportDirectory, &next.ExportDirectory, "export", false}} {
		if p := strings.TrimSpace(d.raw); p != "" {
			st := inspectDirStatus(p, true, true)
			valid, _ := st["valid"].(bool)
			writable, _ := st["writable"].(bool)
			if !valid || !writable {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s directory %q is not writable: %v", d.label, p, st["error"]))
				return
			}
			*d.dst = p
			if d.saved {
				_ = os.MkdirAll(filepath.Join(p, "saved"), 0o755)
			}
		}
	}
	if req.Retention != nil {
		setPos(&req.RetentionDaysContinuous, req.Retention.ContinuousDays)
		setPos(&req.RetentionDaysSmartEvent, req.Retention.SmartEventDays)
		setPos(&req.RetentionDaysBookmarked, req.Retention.BookmarkedDays)
		if req.Retention.FreeSpaceReservePct >= 2 && req.Retention.FreeSpaceReservePct <= 80 {
			req.FreeSpaceReservePct = req.Retention.FreeSpaceReservePct
		}
	}
	if req.SegmentMinutes >= 1 && req.SegmentMinutes <= 60 {
		next.SegmentMinutes = req.SegmentMinutes
	}
	setPos(&next.RetentionDaysContinuous, req.RetentionDaysContinuous)
	setPos(&next.RetentionDaysSmartEvent, req.RetentionDaysSmartEvent)
	setPos(&next.RetentionDaysBookmarked, req.RetentionDaysBookmarked)
	if req.FreeSpaceReservePct >= 2 && req.FreeSpaceReservePct <= 80 {
		next.FreeSpaceReservePct = req.FreeSpaceReservePct
	}
	if err := s.store.SetSetting("storage", next); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.mu.Lock()
	s.storageCfg, s.dirCache = next, map[string]cachedDirProbe{}
	s.mu.Unlock()
	if s.rec != nil {
		s.rec.UpdateStorageConfig(next)
	}
	s.settingsRev.Add(1)
	s.handleGetStorage(w, r)
}

func (s *Server) handleRebuildIndex(w http.ResponseWriter, _ *http.Request) {
	if s.rec == nil {
		writeErr(w, http.StatusServiceUnavailable, "recorder manager unavailable")
		return
	}
	res, err := s.rec.RebuildIndexFromDisk()
	writeOrErr(w, http.StatusOK, res, err)
}

func (s *Server) cachedDirStatus(path string) map[string]any {
	s.mu.RLock()
	cached, ok := s.dirCache[path]
	s.mu.RUnlock()
	if ok && time.Since(cached.checkedAt) < 15*time.Second {
		return cached.status
	}
	// Refresh disk capacity every 15s without postponing the minute write check.
	probedAt := cached.probedAt
	writeProbe := !ok || time.Since(probedAt) >= time.Minute
	status := inspectDirStatus(path, writeProbe, true)
	if writeProbe {
		probedAt = time.Now()
	} else if cached.status["writable"] != true && status["valid"] == true {
		// Stat alone cannot establish recovery from a failed probe.
		status["writable"], status["error"], status["lastChecked"] = false, cached.status["error"], cached.status["lastChecked"]
	}
	s.mu.Lock()
	s.dirCache[path] = cachedDirProbe{status: status, checkedAt: time.Now(), probedAt: probedAt}
	s.mu.Unlock()
	return status
}

func inspectDirStatus(path string, writeProbe, createMissing bool) map[string]any {
	res := map[string]any{"path": path, "valid": false, "writable": false, "freeGb": 0.0, "totalGb": 0.0, "usedGb": 0.0, "usedPct": 0.0, "fs": "unknown", "lastChecked": "Invalid path"}
	if path == "" || !filepath.IsAbs(path) {
		res["error"] = "path must be an absolute directory path"
		return res
	}
	probeDir := filepath.Clean(path)
	if writeProbe {
		if createMissing {
			if err := os.MkdirAll(probeDir, 0o755); err != nil {
				res["error"], res["lastChecked"] = err.Error(), "Cannot create directory: "+err.Error()
				return res
			}
		} else {
			cur := probeDir
			for {
				st, err := os.Stat(cur)
				if err == nil {
					if !st.IsDir() {
						res["error"], res["lastChecked"] = "path is not a directory", "Path is not a directory"
						return res
					}
					probeDir = cur
					break
				}
				if !os.IsNotExist(err) {
					res["error"], res["lastChecked"] = err.Error(), "Cannot access directory: "+err.Error()
					return res
				}
				parent := filepath.Dir(cur)
				if parent == cur {
					res["error"], res["lastChecked"] = "parent directory does not exist", "Parent directory does not exist"
					return res
				}
				cur = parent
			}
		}
		probe := filepath.Join(probeDir, ".sauron-write-test-"+camnet.RandHex(4))
		err := os.WriteFile(probe, []byte("ok"), 0o644)
		_ = os.Remove(probe)
		if err != nil {
			res["valid"], res["error"], res["lastChecked"] = true, err.Error(), "Read-only directory: "+err.Error()
			return res
		}
	} else if st, err := os.Stat(probeDir); err != nil || !st.IsDir() {
		res["error"] = "directory does not exist"
		return res
	}
	if freeB, totalB, fsName, err := DiskUsage(probeDir); err == nil && totalB > 0 {
		gib := float64(1024 * 1024 * 1024)
		res["freeBytes"], res["totalBytes"] = freeB, totalB
		res["freeGb"], res["totalGb"], res["usedGb"] = math.Round(float64(freeB)/gib*10)/10, math.Round(float64(totalB)/gib*10)/10, math.Round(float64(totalB-freeB)/gib*10)/10
		res["usedPct"], res["fs"] = math.Round(float64(totalB-freeB)/float64(totalB)*1000)/10, fsName
	}
	res["valid"], res["writable"], res["lastChecked"] = true, true, "Verified • Read/Write OK"
	return res
}

// --- Cameras & Discovery ---

func (s *Server) mustCamera(w http.ResponseWriter, id string) (*models.Camera, bool) {
	cam, err := s.store.GetCamera(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	if cam == nil {
		writeErr(w, http.StatusNotFound, "camera not found")
		return nil, false
	}
	return cam, true
}

func (s *Server) handleListCameras(w http.ResponseWriter, r *http.Request) {
	cams, err := s.store.ListCameras()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.enrichCameraHealth(r.Context(), cams)
	for i := range cams {
		s.sanitizeCameraForAPI(r, &cams[i])
	}
	writeJSONWithETag(w, r, http.StatusOK, map[string]any{"cameras": cams, "count": len(cams)}, "private, no-cache")
}

func (s *Server) enrichCameraHealth(ctx context.Context, cams []models.Camera) {
	if len(cams) == 0 {
		return
	}
	var activeProducers map[string]bool
	var g2Reachable bool
	if s.g2 != nil && !s.cfg.DisableGo2RTC {
		hCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		activeProducers, g2Reachable = s.g2.ActiveStreamProducers(hCtx)
		cancel()
	}
	recEnabled, uptime := s.rec != nil && !s.cfg.DisableRec, time.Since(s.startedAt)
	for i := range cams {
		c := &cams[i]
		if caps := s.getCachedEncoderCaps(c.ID); caps != nil {
			cp := *caps
			c.EncoderCaps = &cp
		}
		if s.g2 != nil {
			if hasAudio, known := s.g2.KnownHasAudio(c.MainURL); known && !hasAudio {
				c.AudioEnabled, c.Recording.Audio = false, false
			}
		}
		g2Live := g2Reachable && (activeProducers[c.ID] || activeProducers[c.ID+"_sub"])
		if !recEnabled && !g2Reachable {
			c.Status, c.RecordingActive = firstNonEmpty(c.Status, "online"), c.Recording.Mode != "off"
			continue
		}
		if c.Recording.Mode == "off" {
			c.Status, c.RecordingActive = "online", false
			continue
		}
		var recH recorder.CameraRecHealth
		if s.rec != nil {
			recH = s.rec.CameraHealth(c.ID)
		}
		recent := !recH.LastSegmentWrite.IsZero() && time.Since(recH.LastSegmentWrite) < 95*time.Second
		switch {
		case recH.HealthyWorkers > 0 && recH.FailingWorkers == 0 && (g2Live || recent || !g2Reachable || uptime < 25*time.Second):
			c.Status, c.RecordingActive = "online", true
		case recH.HealthyWorkers > 0 && recH.FailingWorkers > 0:
			c.Status, c.RecordingActive = "degraded", true
		case g2Live && recH.HealthyWorkers == 0, recH.FailingWorkers > 0 && recH.MaxConsecutiveFails < 2:
			c.Status, c.RecordingActive = "degraded", false
		case recH.MaxConsecutiveFails >= 2 && !g2Live && !recent:
			c.Status, c.RecordingActive = "offline", false
		case g2Live || recent || uptime < 25*time.Second:
			c.Status, c.RecordingActive = "online", recH.HealthyWorkers > 0
		case !g2Reachable && recH.ActiveWorkers > 0:
			c.Status, c.RecordingActive = "online", true
		default:
			c.Status, c.RecordingActive = "degraded", false
		}
	}
}

var slugRe = regexp.MustCompile(`[^a-z0-9-]+`)

func slugifyID(name string) string {
	s := strings.Trim(slugRe.ReplaceAllString(strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), " ", "-"), "_", "-"), ""), "-")
	if s == "" {
		return "cam-" + camnet.RandHex(3)
	}
	return s
}

type cameraCreatePayload struct {
	models.Camera
	MainStream, SubStream string
}

func applyProbeToCamera(cam *models.Camera, pr *discovery.ProbeIPResult, host string, overwrite bool) {
	if pr.MainStream != "" && (overwrite || cam.MainURL == "") {
		cam.MainURL = html.UnescapeString(strings.TrimSpace(pr.MainStream))
		if overwrite && cam.Username != "" {
			cam.MainURL = discovery.ReplaceRTSPCreds(cam.MainURL, cam.Username, cam.Password)
		}
	}
	if pr.SubStream != "" && (overwrite || cam.SubURL == "") {
		cam.SubURL = html.UnescapeString(strings.TrimSpace(pr.SubStream))
		if overwrite && cam.Username != "" {
			cam.SubURL = discovery.ReplaceRTSPCreds(cam.SubURL, cam.Username, cam.Password)
		}
	}
	if pr.Brand != "" && (cam.Brand == "" || (overwrite && pr.Brand != "IP Camera")) {
		cam.Brand = pr.Brand
	}
	if pr.Model != "" && (cam.Model == "" || (overwrite && !strings.HasSuffix(pr.Model, "Device"))) {
		cam.Model = pr.Model
	}
	if pr.MACAddress != "" && (cam.MACAddress == "" || overwrite) {
		cam.MACAddress = discovery.NormalizeMAC(pr.MACAddress)
	}
	if pr.OnvifPort > 0 {
		cam.OnvifPort = camnet.EffectiveHTTPPort(pr.OnvifPort)
	}
	if pr.Capabilities != (models.CameraCapabilities{}) && (cam.Capabilities == (models.CameraCapabilities{}) || overwrite) {
		cam.Capabilities = pr.Capabilities
	}
	if trimmed := strings.TrimSpace(pr.Name); trimmed != "" {
		low := strings.ToLower(strings.TrimSpace(cam.Name))
		if cam.Name == "" || (overwrite && (strings.HasPrefix(low, "camera") || (host != "" && strings.Contains(cam.Name, host)))) {
			cam.Name = trimmed
		}
	} else if cam.Name == "" && pr.Brand != "" {
		cam.Name = strings.TrimSpace(pr.Brand + " " + pr.Model)
	}
}

func (s *Server) prepareNewCamera(ctx context.Context, payload cameraCreatePayload) (models.Camera, int, map[string]any) {
	cam := payload.Camera
	cam.MainURL = html.UnescapeString(strings.TrimSpace(firstNonEmpty(cam.MainURL, payload.MainStream)))
	cam.SubURL = html.UnescapeString(strings.TrimSpace(firstNonEmpty(cam.SubURL, payload.SubStream)))
	cam.Name, cam.IP, cam.MACAddress = strings.TrimSpace(cam.Name), strings.TrimSpace(cam.IP), discovery.NormalizeMAC(cam.MACAddress)
	cam.SnapshotURL = strings.TrimSpace(cam.SnapshotURL)
	cam.GridFit, cam.OnvifPort = models.NormalizeGridFit(cam.GridFit), camnet.EffectiveHTTPPort(cam.OnvifPort)

	if cam.IP != "" {
		if err := camnet.ValidateCameraHost(cam.IP, s.allowLoopbackCameras); err != nil {
			return cam, http.StatusBadRequest, map[string]any{"error": "invalid camera ip: " + err.Error()}
		}
	}
	if cam.SnapshotURL != "" {
		if err := camnet.ValidateStreamURL(cam.SnapshotURL, false); err != nil {
			return cam, http.StatusBadRequest, map[string]any{"error": "invalid snapshotUrl: " + err.Error()}
		}
	}

	if cam.IP != "" && (cam.MainURL == "" || strings.HasSuffix(cam.MainURL, ":554/") || strings.HasSuffix(cam.MainURL, ":554")) {
		pCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		pr := discovery.ProbeIP(pCtx, cam.IP, cam.Username, cam.Password)
		cancel()
		if pr != nil {
			if (pr.NeedsAuth || pr.AuthRequired) && pr.MainStream == "" {
				return cam, http.StatusUnauthorized, map[string]any{"error": "Camera authentication required - enter valid username and password to identify ONVIF & RTSP streams", "authRequired": true, "needsAuth": true, "ip": cam.IP}
			}
			applyProbeToCamera(&cam, pr, cam.IP, false)
		}
	}
	if cam.Username != "" {
		if cam.MainURL != "" {
			cam.MainURL = discovery.InjectRTSPCreds(cam.MainURL, cam.Username, cam.Password)
		}
		if cam.SubURL != "" {
			cam.SubURL = discovery.InjectRTSPCreds(cam.SubURL, cam.Username, cam.Password)
		}
	}
	if cam.Name == "" {
		return cam, http.StatusBadRequest, map[string]any{"error": "camera name is required"}
	}
	if cam.MainURL == "" {
		return cam, http.StatusBadRequest, map[string]any{"error": "mainUrl is required (or provide reachable IP + credentials for auto-discovery)"}
	}
	if err := camnet.ValidateStreamURL(cam.MainURL, false); err != nil {
		return cam, http.StatusBadRequest, map[string]any{"error": "invalid mainUrl: " + err.Error()}
	}
	if err := camnet.ValidateStreamURL(cam.SubURL, false); err != nil {
		return cam, http.StatusBadRequest, map[string]any{"error": "invalid subUrl: " + err.Error()}
	}
	if cam.ID == "" {
		base := slugifyID(cam.Name)
		if existing, _ := s.store.GetCamera(base); existing != nil {
			cam.ID = base + "-" + camnet.RandHex(2)
		} else {
			cam.ID = base
		}
	} else {
		cam.ID = slugifyID(cam.ID)
	}
	if cam.Recording.Mode == "" {
		cam.Recording = models.DefaultCameraRecording(s.hw != nil && s.hw.CanRunLocalAI, cam.Capabilities)
	}
	tier := firstNonEmpty(cam.Recording.StreamTier, "dual")
	cam.Recording.StreamTier = models.EffectiveStreamTier(models.CameraRecording{StreamTier: tier, Mode: cam.Recording.Mode}, cam.SubURL != "")
	return cam, 0, nil
}

func (s *Server) handleCreateCamera(w http.ResponseWriter, r *http.Request) {
	var payload cameraCreatePayload
	if !decodeBody(w, r, &payload) {
		return
	}
	cam, code, errBody := s.prepareNewCamera(r.Context(), payload)
	if code != 0 {
		writeJSON(w, code, errBody)
		return
	}
	if err := s.store.UpsertCamera(&cam); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.SyncAllCameras()
	if s.rootCtx != nil && !(s.cfg.DisableGo2RTC && s.cfg.DisableRec) {
		go s.backfillSingleCameraMetadata(s.rootCtx, cam)
	}
	outCam := cam
	if saved, _ := s.store.GetCamera(cam.ID); saved != nil {
		tmp := []models.Camera{*saved}
		s.enrichCameraHealth(r.Context(), tmp)
		outCam = tmp[0]
	}
	s.sanitizeCameraForAPI(r, &outCam)
	writeJSON(w, http.StatusCreated, outCam)
}

func (s *Server) handleBulkCreateCameras(w http.ResponseWriter, r *http.Request) {
	var req struct{ Cameras []cameraCreatePayload }
	if !decodeBody(w, r, &req) {
		return
	}
	if len(req.Cameras) == 0 || len(req.Cameras) > 64 {
		writeErr(w, http.StatusBadRequest, "cameras array must contain 1..64 entries")
		return
	}
	created, errs := make([]models.Camera, 0, len(req.Cameras)), []string{}
	for _, p := range req.Cameras {
		cam, code, errBody := s.prepareNewCamera(r.Context(), p)
		if code != 0 {
			errs = append(errs, fmt.Sprintf("%s: %v", p.Name, errBody["error"]))
			continue
		}
		if err := s.store.UpsertCamera(&cam); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", cam.Name, err))
			continue
		}
		if s.rootCtx != nil && !(s.cfg.DisableGo2RTC && s.cfg.DisableRec) {
			camCopy := cam
			go func() {
				if s.backfillSem != nil {
					select {
					case s.backfillSem <- struct{}{}:
						defer func() { <-s.backfillSem }()
					case <-s.rootCtx.Done():
						return
					}
				}
				s.backfillSingleCameraMetadata(s.rootCtx, camCopy)
			}()
		}
		s.sanitizeCameraForAPI(r, &cam)
		created = append(created, cam)
	}
	if len(created) > 0 {
		s.SyncAllCameras()
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "created": created, "count": len(created), "errors": errs})
}

func (s *Server) handleBulkUpdateCameras(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GridFit string
		Updates []struct{ ID, GridFit string }
	}
	if !decodeBody(w, r, &req) {
		return
	}
	updated := 0
	if gf := strings.ToLower(strings.TrimSpace(req.GridFit)); gf != "" {
		if gf != "stretch" && gf != "fit" && gf != "crop" {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid gridFit %q (expected stretch | fit | crop)", req.GridFit))
			return
		}
		if err := s.store.UpdateAllCamerasGridFit(gf); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		updated = s.store.CountCameras()
	}
	for _, u := range req.Updates {
		if gf := strings.ToLower(strings.TrimSpace(u.GridFit)); u.ID != "" && gf != "" {
			if gf != "stretch" && gf != "fit" && gf != "crop" {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid gridFit %q", u.GridFit))
				return
			}
			if s.store.UpdateCameraGridFit(u.ID, gf) == nil {
				updated++
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updatedCount": updated})
}

func (s *Server) handleUpdateCamera(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, ok := s.mustCamera(w, id)
	if !ok {
		return
	}
	var payload struct {
		models.Camera
		MainStream, SubStream                                                             string
		PushNameToCamera, PushToCamera, Reprobe, ClearPassword, ApplyAllGridFit, ApplyAll bool
	}
	if !decodeBody(w, r, &payload) {
		return
	}
	patch := payload.Camera
	origMain, origSub, origPort, origCaps := existing.MainURL, existing.SubURL, existing.OnvifPort, existing.Capabilities

	if t := strings.TrimSpace(patch.Name); t != "" {
		existing.Name = t
	}
	existing.Location = firstNonEmpty(patch.Location, existing.Location)
	existing.Brand = firstNonEmpty(patch.Brand, existing.Brand)
	existing.Model = firstNonEmpty(patch.Model, existing.Model)
	if ip := strings.TrimSpace(patch.IP); ip != "" {
		if err := camnet.ValidateCameraHost(ip, s.allowLoopbackCameras); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid camera ip: "+err.Error())
			return
		}
		existing.IP = ip
	}
	if snap := strings.TrimSpace(patch.SnapshotURL); snap != "" {
		if err := camnet.ValidateStreamURL(snap, false); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid snapshotUrl: "+err.Error())
			return
		}
		existing.SnapshotURL = snap
	}
	if mac := discovery.NormalizeMAC(patch.MACAddress); mac != "" {
		existing.MACAddress = mac
	}
	for _, u := range []struct {
		raw string
		dst *string
		lbl string
	}{
		{firstNonEmpty(patch.MainURL, payload.MainStream), &existing.MainURL, "mainUrl"},
		{firstNonEmpty(patch.SubURL, payload.SubStream), &existing.SubURL, "subUrl"},
	} {
		if u.raw != "" && !hasRedactedPassword(u.raw) {
			clean := html.UnescapeString(strings.TrimSpace(u.raw))
			if err := camnet.ValidateStreamURL(clean, false); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid "+u.lbl+": "+err.Error())
				return
			}
			*u.dst = clean
		}
	}
	gridFitUpdated := false
	if rawGF := strings.ToLower(strings.TrimSpace(patch.GridFit)); rawGF != "" {
		if rawGF != "stretch" && rawGF != "fit" && rawGF != "crop" {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid gridFit %q (expected stretch | fit | crop)", patch.GridFit))
			return
		}
		existing.GridFit, gridFitUpdated = rawGF, true
	}
	credsChanged := false
	if patch.Username != "" && patch.Username != existing.Username {
		existing.Username, credsChanged = patch.Username, true
	}
	if patch.Password != "" && patch.Password != "***" {
		existing.Password, credsChanged = patch.Password, true
	} else if payload.ClearPassword {
		existing.Password, credsChanged = "", true
	}
	if patch.OnvifPort > 0 {
		existing.OnvifPort = camnet.EffectiveHTTPPort(patch.OnvifPort)
	}
	if patch.Capabilities != (models.CameraCapabilities{}) {
		existing.Capabilities = patch.Capabilities
	}
	if credsChanged {
		if existing.MainURL != "" {
			existing.MainURL = discovery.ReplaceRTSPCreds(existing.MainURL, existing.Username, existing.Password)
		}
		if existing.SubURL != "" {
			existing.SubURL = discovery.ReplaceRTSPCreds(existing.SubURL, existing.Username, existing.Password)
		}
	}

	isGeneric := existing.MainURL == "" || strings.Contains(existing.MainURL, "h264Preview_01_main") || strings.HasSuffix(existing.MainURL, ":554/") || strings.HasSuffix(existing.MainURL, ":554")
	if payload.Reprobe || (credsChanged && isGeneric) {
		if host, _, _ := camnet.CameraCredentials(*existing); host != "" {
			pCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			pr := discovery.ProbeIP(pCtx, host, existing.Username, existing.Password)
			cancel()
			if pr != nil {
				if payload.Reprobe && (pr.NeedsAuth || pr.AuthRequired) && pr.MainStream == "" && len(pr.OpenPorts) > 0 {
					writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Camera rejected credentials - verify username and password", "authRequired": true, "needsAuth": true, "ip": host})
					return
				}
				applyProbeToCamera(existing, pr, host, true)
				if existing.Recording.StreamTier == "" || (existing.Recording.StreamTier == "main" && strings.TrimSpace(existing.SubURL) != "") {
					existing.Recording.StreamTier = models.EffectiveStreamTier(models.CameraRecording{StreamTier: "dual"}, strings.TrimSpace(existing.SubURL) != "")
				}
			}
		}
	}
	if err := s.store.UpsertCamera(existing); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if gridFitUpdated && (payload.ApplyAllGridFit || payload.ApplyAll) {
		_ = s.store.UpdateAllCamerasGridFit(existing.GridFit)
	}
	if credsChanged || payload.Reprobe || existing.MainURL != origMain || existing.SubURL != origSub || existing.OnvifPort != origPort || existing.Capabilities != origCaps {
		s.SyncAllCameras()
	}
	if (credsChanged || payload.Reprobe) && s.rootCtx != nil && !(s.cfg.DisableGo2RTC && s.cfg.DisableRec) {
		go s.backfillSingleCameraMetadata(s.rootCtx, *existing)
	}

	var pushRes *discovery.NamePushResult
	if payload.PushNameToCamera || payload.PushToCamera {
		pCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		res := discovery.PushCameraName(pCtx, existing, existing.Name)
		cancel()
		pushRes = &res
	}
	outCam := *existing
	if updated, _ := s.store.GetCamera(id); updated != nil {
		outCam = *updated
	}
	tmp := []models.Camera{outCam}
	s.enrichCameraHealth(r.Context(), tmp)
	outCam = tmp[0]
	s.sanitizeCameraForAPI(r, &outCam)
	if pushRes != nil {
		writeJSON(w, http.StatusOK, struct {
			models.Camera
			Pushed     bool                      `json:"pushed"`
			Methods    []string                  `json:"methods"`
			Warning    string                    `json:"warning,omitempty"`
			PushResult *discovery.NamePushResult `json:"pushResult"`
		}{outCam, pushRes.Pushed, pushRes.Methods, pushRes.Warning, pushRes})
		return
	}
	writeJSON(w, http.StatusOK, outCam)
}

func (s *Server) startCameraMetadataBackfill(ctx context.Context) {
	for _, delay := range []time.Duration{4 * time.Second, 25 * time.Second} {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		cams, err := s.store.ListCameras()
		if err != nil || len(cams) == 0 {
			continue
		}
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, c := range cams {
			if c.MACAddress != "" && c.Recording.Resolution != "" && c.Recording.Resolution != "1920x1080" && c.Recording.Codec != "" && c.Recording.Codec != "H.264" && s.getCachedEncoderCaps(c.ID) != nil {
				continue
			}
			wg.Add(1)
			go func(cam models.Camera) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				s.backfillSingleCameraMetadata(ctx, cam)
			}(c)
		}
		wg.Wait()
	}
}

func (s *Server) getCachedEncoderCaps(camID string) *models.CameraEncoderCaps {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.encoderCaps[camID]
}

func (s *Server) setCachedEncoderCaps(camID string, caps *models.CameraEncoderCaps) {
	if camID == "" || caps == nil {
		return
	}
	cp := *caps
	s.mu.Lock()
	s.encoderCaps[camID] = &cp
	s.mu.Unlock()
}

func (s *Server) backfillSingleCameraMetadata(ctx context.Context, cam models.Camera) {
	pCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if cam.MACAddress == "" {
		if mac, src := discovery.FetchCameraMAC(pCtx, &cam); mac != "" && s.store.UpdateCameraMAC(cam.ID, mac) == nil {
			log.Printf("[metadata:%s] resolved hardware MAC %s (%s)", cam.ID, mac, src)
		}
	}
	var caps *models.CameraEncoderCaps
	if s.getCachedEncoderCaps(cam.ID) == nil {
		if c, err := discovery.FetchCameraEncoderCaps(pCtx, &cam); err == nil && c != nil {
			s.setCachedEncoderCaps(cam.ID, c)
			caps = c
		}
	}
	var probe *discovery.StreamTestResult
	if !s.cfg.DisableGo2RTC && s.cfg.Go2RTCRTSPAddr != "" && s.cfg.FFprobeBin != "" {
		if _, err := exec.LookPath(s.cfg.FFprobeBin); err == nil {
			probe = discovery.TestStream(pCtx, s.cfg.FFprobeBin, fmt.Sprintf("rtsp://%s/%s", s.cfg.Go2RTCRTSPAddr, cam.ID))
		}
	}
	if caps == nil && (probe == nil || !probe.OK) {
		return
	}
	fresh, err := s.store.GetCamera(cam.ID)
	if err != nil || fresh == nil {
		return
	}
	rec, changed := fresh.Recording, false
	if caps != nil {
		setStrChanged(&rec.Resolution, caps.CurrentResolution, &changed)
		setStrChanged(&rec.Codec, caps.CurrentCodec, &changed)
		setStrChanged(&rec.BitrateControl, caps.CurrentBitrateControl, &changed)
		setIntChanged(&rec.FPS, caps.CurrentFPS, &changed)
		if caps.CurrentBitrateKbps > 0 {
			if mbps := math.Round(float64(caps.CurrentBitrateKbps)/10) / 100; math.Abs(rec.BitrateMbps-mbps) > 0.05 {
				rec.BitrateMbps, changed = mbps, true
			}
		}
		if caps.CurrentGOP > 0 && caps.CurrentFPS > 0 {
			setIntChanged(&rec.KeyframeSec, max(1, int(math.Round(float64(caps.CurrentGOP)/float64(caps.CurrentFPS)))), &changed)
		}
		if caps.CurrentQuality >= 1 && caps.CurrentQuality <= 6 {
			setIntChanged(&rec.Quality, caps.CurrentQuality, &changed)
		}
	}
	if probe != nil && probe.OK && probe.Width > 0 && probe.Height > 0 {
		setStrChanged(&rec.Resolution, fmt.Sprintf("%dx%d", probe.Width, probe.Height), &changed)
		setStrChanged(&rec.Codec, normalizeDisplayCodec(probe.Codec), &changed)
		if fps := int(math.Round(probe.FPS)); fps >= 1 && fps <= 60 {
			setIntChanged(&rec.FPS, fps, &changed)
		}
	}
	if changed && s.store.UpdateCameraRecording(cam.ID, rec) == nil {
		log.Printf("[metadata:%s] synced stream profile %s %s %dfps", cam.ID, rec.Resolution, rec.Codec, rec.FPS)
	}
}

func normalizeDisplayCodec(raw string) string {
	switch u := strings.ToUpper(strings.TrimSpace(raw)); {
	case strings.Contains(u, "HEVC") || strings.Contains(u, "265"):
		return "H.265"
	case strings.Contains(u, "264") || strings.Contains(u, "AVC"):
		return "H.264"
	case strings.Contains(u, "AV1"):
		return "AV1"
	case strings.Contains(u, "VP9"):
		return "VP9"
	default:
		return u
	}
}

func (s *Server) handleDeleteCamera(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteCamera(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.mu.Lock()
	delete(s.encoderCaps, id)
	s.mu.Unlock()
	if s.motionTracker != nil {
		s.motionTracker.ForgetCamera(id)
	}
	if s.rec != nil {
		s.rec.ForgetCamera(id)
	}
	s.SyncAllCameras()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id})
}

func (s *Server) handleGetCameraEncoderCaps(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cam, ok := s.mustCamera(w, id)
	if !ok {
		return
	}
	if r.URL.Query().Get("refresh") != "1" && r.URL.Query().Get("refresh") != "true" {
		if cached := s.getCachedEncoderCaps(id); cached != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cameraId": id, "encoderCaps": cached})
			return
		}
	}
	pCtx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	caps, pErr := discovery.FetchCameraEncoderCaps(pCtx, cam)
	if pErr != nil || caps == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "cameraId": id, "encoderCaps": s.getCachedEncoderCaps(id), "warning": fmt.Sprintf("%v", pErr)})
		return
	}
	s.setCachedEncoderCaps(id, caps)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cameraId": id, "encoderCaps": caps})
}

// --- Layout Preferences ---

func sanitizeLayoutCameraSets(in map[string][]string, validIDs map[string]bool) map[string][]string {
	out := map[string][]string{"4": {}, "9": {}, "16": {}}
	for _, kv := range []struct {
		k string
		n int
	}{{"4", 4}, {"9", 9}, {"16", 16}} {
		seen, clean := map[string]bool{}, make([]string, 0, kv.n)
		for _, id := range in[kv.k] {
			if id = strings.TrimSpace(id); id == "" || seen[id] || (len(validIDs) > 0 && !validIDs[id]) {
				continue
			}
			seen[id] = true
			if clean = append(clean, id); len(clean) >= kv.n {
				break
			}
		}
		out[kv.k] = clean
	}
	return out
}

func (s *Server) validCameraIDSet() map[string]bool {
	valid := map[string]bool{}
	if ids, err := s.store.ListCameraIDs(); err == nil {
		for _, id := range ids {
			valid[id] = true
		}
	}
	return valid
}

func (s *Server) loadLayoutPrefs() models.LayoutPrefs {
	var prefs models.LayoutPrefs
	if ok, _ := s.store.GetSetting("layout_prefs", &prefs); !ok || prefs.LayoutCameraSets == nil {
		prefs.LayoutCameraSets = map[string][]string{"4": {}, "9": {}, "16": {}}
	}
	prefs.LayoutCameraSets = sanitizeLayoutCameraSets(prefs.LayoutCameraSets, s.validCameraIDSet())
	return prefs
}

func (s *Server) handleGetLayoutPrefs(w http.ResponseWriter, r *http.Request) {
	writeJSONWithETag(w, r, http.StatusOK, s.loadLayoutPrefs(), "private, no-cache")
}

func (s *Server) handlePutLayoutPrefs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LayoutCameraSets map[string][]string
		UpdatedAtMs      int64
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if req.LayoutCameraSets == nil {
		writeErr(w, http.StatusBadRequest, "layoutCameraSets is required")
		return
	}
	cur := s.loadLayoutPrefs()
	for _, k := range []string{"4", "9", "16"} {
		if arr, provided := req.LayoutCameraSets[k]; provided {
			cur.LayoutCameraSets[k] = arr
		}
	}
	cur.LayoutCameraSets = sanitizeLayoutCameraSets(cur.LayoutCameraSets, s.validCameraIDSet())
	cur.UpdatedAtMs = max(time.Now().UnixMilli(), cur.UpdatedAtMs+1)
	if err := s.store.SetSetting("layout_prefs", cur); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.layoutRev.Add(1)
	s.hub.publish("layout_prefs", cur)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "layoutCameraSets": cur.LayoutCameraSets, "updatedAtMs": cur.UpdatedAtMs})
}

// --- Recording Config ---

func isPortraitResString(res string) bool {
	a, b, ok := strings.Cut(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(res)), "×", "x"), "x")
	if !ok {
		return false
	}
	w, e1 := strconv.Atoi(strings.TrimSpace(a))
	h, e2 := strconv.Atoi(strings.TrimSpace(b))
	return e1 == nil && e2 == nil && w > 0 && h > 0 && w < h
}

func (s *Server) clampMotionSource(rec *models.CameraRecording, cam models.Camera) {
	if s.hw != nil && !s.hw.CanRunLocalAI && (rec.MotionSource == "camera-native-ai" || rec.MotionSource == "sauron-motion" || rec.MotionSource == "always-ai") {
		rec.MotionSource = "continuous-only"
		if cam.Capabilities.OnvifMotion {
			rec.MotionSource = "camera-native"
		}
	}
}

func (s *Server) pushCameraRecording(ctx context.Context, cam *models.Camera, rec models.CameraRecording, preserveAudio bool) (models.CameraRecording, *models.CameraEncoderCaps, bool, string, string) {
	pCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	pr := discovery.PushCameraEncoderConfig(pCtx, cam, rec)
	cancel()
	if pr.Caps != nil {
		s.setCachedEncoderCaps(cam.ID, pr.Caps)
	}
	if pr.Pushed {
		rec = pr.Applied
		rec.StreamTier = models.EffectiveStreamTier(rec, strings.TrimSpace(cam.SubURL) != "")
		if preserveAudio {
			rec.Audio = cam.Recording.Audio
		}
		rec.OnvifSynced, rec.PushMethod = true, pr.Method
	} else {
		rec.OnvifSynced, rec.PushMethod = false, ""
	}
	return rec, pr.Caps, pr.Pushed, pr.Method, pr.Warning
}

func (s *Server) handlePutCameraRecording(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cam, ok := s.mustCamera(w, id)
	if !ok {
		return
	}
	var req struct {
		models.CameraRecording
		ApplyAll, PushOnvif, PushToCamera, MaxQuality bool
	}
	if !decodeBody(w, r, &req) {
		return
	}
	rec := req.CameraRecording
	rec.Mode, rec.MotionSource = firstNonEmpty(rec.Mode, cam.Recording.Mode), firstNonEmpty(rec.MotionSource, cam.Recording.MotionSource)
	rec.Resolution, rec.Codec = firstNonEmpty(rec.Resolution, cam.Recording.Resolution), firstNonEmpty(rec.Codec, cam.Recording.Codec)
	rec.StreamTier = firstNonEmpty(rec.StreamTier, cam.Recording.StreamTier)
	if rec.FPS == 0 {
		rec.FPS = cam.Recording.FPS
	}
	if rec.KeyframeSec <= 0 {
		rec.KeyframeSec = max(2, cam.Recording.KeyframeSec)
	}
	if rec.Quality < 1 || rec.Quality > 6 {
		rec.Quality = 6
		if cam.Recording.Quality >= 1 && cam.Recording.Quality <= 6 {
			rec.Quality = cam.Recording.Quality
		}
	}
	if rec.BitrateControl != "VBR" && rec.BitrateControl != "CBR" {
		rec.BitrateControl = firstNonEmpty(cam.Recording.BitrateControl, "VBR")
	}
	if rec.StreamTier != "" && rec.StreamTier != "dual" && rec.StreamTier != "main" && rec.StreamTier != "sub" {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid streamTier %q (expected dual | main | sub)", rec.StreamTier))
		return
	}
	reqTier := rec.StreamTier
	rec.StreamTier = models.EffectiveStreamTier(rec, strings.TrimSpace(cam.SubURL) != "")
	s.clampMotionSource(&rec, *cam)

	wantPush := req.PushOnvif || req.PushToCamera
	var pushErr, pushMethod string
	var pushed bool
	var primaryCaps *models.CameraEncoderCaps
	if wantPush && (cam.IP != "" || cam.MainURL != "") {
		rec, primaryCaps, pushed, pushMethod, pushErr = s.pushCameraRecording(r.Context(), cam, rec, false)
	}
	if err := s.store.UpdateCameraRecording(id, rec); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	appliedCount, pushedCount, failedCount := 1, 0, 0
	var warnings []string
	if wantPush {
		if pushed {
			pushedCount++
		} else if pushErr != "" {
			failedCount++
			warnings = append(warnings, fmt.Sprintf("%s: %s", cam.Name, pushErr))
		}
	}

	if req.ApplyAll {
		all, _ := s.store.ListCameras()
		var wg sync.WaitGroup
		var resMu sync.Mutex
		sem := make(chan struct{}, 4)
		primaryPortrait := (primaryCaps != nil && primaryCaps.IsPortrait) || isPortraitResString(rec.Resolution)
		for _, other := range all {
			if other.ID == id {
				continue
			}
			wg.Add(1)
			go func(o models.Camera) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-r.Context().Done():
					return
				}
				oRec := rec
				oRec.StreamTier = models.EffectiveStreamTier(models.CameraRecording{StreamTier: reqTier, Mode: rec.Mode}, strings.TrimSpace(o.SubURL) != "")
				oRec.Audio, oRec.OnvifSynced, oRec.PushMethod = o.Recording.Audio, false, ""
				s.clampMotionSource(&oRec, o)
				oCaps := s.getCachedEncoderCaps(o.ID)
				if ((oCaps != nil && oCaps.IsPortrait) || isPortraitResString(o.Recording.Resolution)) != primaryPortrait {
					if oCaps != nil {
						oRec.Resolution = firstNonEmpty(oCaps.CurrentResolution, o.Recording.Resolution, oRec.Resolution)
						setPos(&oRec.FPS, oCaps.MaxFPS)
					} else {
						oRec.Resolution = firstNonEmpty(o.Recording.Resolution, oRec.Resolution)
						setPos(&oRec.FPS, o.Recording.FPS)
					}
				}
				if req.MaxQuality && oCaps != nil {
					setPos(&oRec.FPS, oCaps.MaxFPS)
					if oCaps.MaxBitrateKbps > 0 {
						oRec.BitrateMbps = math.Round(float64(oCaps.MaxBitrateKbps)/10) / 100
					}
					oRec.Quality = 6
				}
				var oPushed bool
				var oWarn string
				if wantPush && (o.IP != "" || o.MainURL != "") {
					oRec, _, oPushed, _, oWarn = s.pushCameraRecording(r.Context(), &o, oRec, true)
				}
				if s.store.UpdateCameraRecording(o.ID, oRec) == nil {
					resMu.Lock()
					appliedCount++
					if wantPush && oPushed {
						pushedCount++
					} else if wantPush && oWarn != "" {
						failedCount++
						warnings = append(warnings, fmt.Sprintf("%s: %s", o.Name, oWarn))
					}
					resMu.Unlock()
				}
			}(other)
		}
		wg.Wait()
	}

	s.SyncAllCameras()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "cameraId": id, "recording": rec, "encoderCaps": s.getCachedEncoderCaps(id),
		"appliedCount": appliedCount, "pushed": pushed, "pushMethod": pushMethod, "pushError": pushErr,
		"pushedCount": pushedCount, "failedCount": failedCount, "warnings": warnings, "onvifSynced": rec.OnvifSynced, "onvifError": pushErr,
	})
}

func (s *Server) handleDiscoverCameras(w http.ResponseWriter, r *http.Request) {
	var req discovery.DiscoverRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if s.discoverSem != nil {
		select {
		case s.discoverSem <- struct{}{}:
			defer func() { <-s.discoverSem }()
		case <-r.Context().Done():
			return
		}
	}
	res, err := discovery.DiscoverWithOptions(r.Context(), s.cfg.Go2RTCAPIURL, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleProbeIP(w http.ResponseWriter, r *http.Request) {
	var req struct{ IP, Username, Password string }
	if !decodeBody(w, r, &req) {
		return
	}
	if s.discoverSem != nil {
		select {
		case s.discoverSem <- struct{}{}:
			defer func() { <-s.discoverSem }()
		case <-r.Context().Done():
			return
		}
	}
	writeJSON(w, http.StatusOK, discovery.ProbeIP(r.Context(), req.IP, req.Username, req.Password))
}

func (s *Server) handleTestStream(w http.ResponseWriter, r *http.Request) {
	var req struct{ URL string }
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.URL) == "" {
		writeErr(w, http.StatusBadRequest, "url is required")
		return
	}
	if err := camnet.ValidateStreamURL(req.URL, false); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.testStreamSem != nil {
		select {
		case s.testStreamSem <- struct{}{}:
			defer func() { <-s.testStreamSem }()
		case <-r.Context().Done():
			return
		}
	}
	writeJSON(w, http.StatusOK, discovery.TestStream(r.Context(), s.cfg.FFprobeBin, req.URL))
}

// --- Recordings, Timeline & Byte-Range Streaming ---

func (s *Server) buildRecordedDays() ([]map[string]any, error) {
	days, err := s.store.ListRecordedDays()
	if err != nil {
		return nil, err
	}
	today, yesterday := time.Now().Format("2006-01-02"), time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	out := make([]map[string]any, 0, len(days))
	for _, d := range days {
		t, _ := time.Parse("2006-01-02", d.DateISO)
		label, short := t.Format("Mon, Jan 2"), t.Format("Jan 2")
		if d.DateISO == today {
			label, short = "Today", "Today"
		} else if d.DateISO == yesterday {
			label, short = "Yesterday", "Yesterday"
		}
		out = append(out, map[string]any{
			"isoDate": d.DateISO, "dayNum": t.Day(), "weekday": t.Format("Mon"), "monthShort": t.Format("Jan"),
			"label": label, "shortLabel": short, "isToday": d.DateISO == today, "hasRecording": d.SegmentCount > 0,
			"segmentCount": d.SegmentCount, "totalBytes": d.TotalBytes, "eventCount": d.EventCount, "cameraIds": d.CameraIDs, "storageTier": "Local",
		})
	}
	return out, nil
}

func (s *Server) handleRecordedDays(w http.ResponseWriter, r *http.Request) {
	todayISO := time.Now().Format("2006-01-02")
	_, _, dRev := s.store.Revisions()
	etag := fmt.Sprintf(`W/"days-%s-%d-%d-%d"`, todayISO, dRev, time.Now().Unix()/60, s.startedAt.UnixNano())
	if checkNotModified(w, r, etag, "private, no-cache") {
		return
	}
	out, err := s.buildRecordedDays()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONWithETag(w, r, http.StatusOK, map[string]any{"days": out, "today": todayISO}, "private, no-cache", etag)
}

func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	q, todayISO := r.URL.Query(), time.Now().Format("2006-01-02")
	dateISO := firstNonEmpty(strings.TrimSpace(q.Get("date")), todayISO)
	dayStart, err := time.ParseInLocation("2006-01-02", dateISO, time.Local)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid date format (expected YYYY-MM-DD)")
		return
	}
	compact := q.Get("compact") == "1" || q.Get("compact") == "true" || q.Get("merge") == "1"
	rawCams := strings.TrimSpace(q.Get("cameras"))
	cRev, eRev, _ := s.store.Revisions()
	cc := "private, no-cache"
	if dateISO < todayISO {
		cc = "private, max-age=300"
	}
	// Camera lists contain commas, which would split the If-None-Match header.
	rev := fmt.Sprintf("%d|%s|%t|%d|%d|%d|", s.startedAt.UnixNano(), dateISO, compact, s.store.SegmentsRev(), eRev, cRev)
	tlETag := camnet.WeakETag("tl-", len(rawCams), []byte(rev), []byte(rawCams))
	if checkNotModified(w, r, tlETag, cc) {
		return
	}
	writePayload := func(payload []byte, state string) {
		w.Header().Set("ETag", tlETag)
		w.Header().Set("Cache-Control", cc)
		w.Header().Set("X-Sauron-Timeline-Cache", state)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}
	if cached, hit := s.tlCache.get(tlETag); hit {
		writePayload(cached, "hit")
		return
	}

	var camIDs []string
	for _, c := range strings.Split(rawCams, ",") {
		if c = strings.TrimSpace(c); c != "" {
			camIDs = append(camIDs, c)
		}
	}
	if len(camIDs) > 128 {
		writeErr(w, http.StatusBadRequest, "too many camera IDs (max 128)")
		return
	}
	type segBar struct {
		id, codec, tier       string
		startSec, endSec, cnt int
		sizeBytes             int64
		hasMain, hasSub       bool
	}
	dayStartMS, byCam := dayStart.UnixMilli(), map[string][]segBar{}
	dbStart, total := time.Now(), 0
	err = s.store.WalkTimelineSegments(r.Context(), dateISO, camIDs, compact, func(seg models.Segment) {
		total++
		sSec, eSec := clampInt(int((seg.StartMS-dayStartMS)/1000), 0, 86400), clampInt(int((seg.EndMS-dayStartMS)/1000), 0, 86400)
		if eSec <= sSec {
			return
		}
		isSub, isMain := seg.Tier == "sub", seg.Tier != "sub"
		list := byCam[seg.CameraID]
		if n := len(list); n > 0 {
			p := &list[n-1]
			if (compact && sSec <= p.endSec+15) || (!compact && min(eSec, p.endSec)-max(sSec, p.startSec) > 15 && ((isMain && !p.hasMain) || (isSub && !p.hasSub))) {
				p.startSec, p.endSec, p.sizeBytes, p.cnt = min(p.startSec, sSec), max(p.endSec, eSec), p.sizeBytes+seg.SizeBytes, p.cnt+1
				if isMain {
					p.id, p.codec = seg.ID, firstNonEmpty(seg.Codec, p.codec)
				} else {
					p.codec = firstNonEmpty(p.codec, seg.Codec)
				}
				p.hasMain, p.hasSub = p.hasMain || isMain, p.hasSub || isSub
				p.tier = "sub"
				if p.hasMain && p.hasSub {
					p.tier = "dual"
				} else if p.hasMain {
					p.tier = "main"
				}
				return
			}
		}
		byCam[seg.CameraID] = append(list, segBar{seg.ID, seg.Codec, firstNonEmpty(seg.Tier, "main"), sSec, eSec, 1, seg.SizeBytes, isMain, isSub})
	})
	var evts []models.Event
	if err == nil {
		evts, err = s.store.ListTimelineEventsByDate(r.Context(), dateISO, camIDs)
	}
	addServerTiming(w, "db", time.Since(dbStart))
	if err != nil {
		if r.Context().Err() == nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	camSegments := make(map[string][]map[string]any, len(byCam))
	for cid, list := range byCam {
		bars := make([]map[string]any, 0, len(list))
		for _, b := range list {
			m := map[string]any{"startSec": b.startSec, "endSec": b.endSec, "startPct": math.Round(float64(b.startSec)/86400*10000) / 100, "endPct": math.Round(float64(b.endSec)/86400*10000) / 100, "tier": b.tier, "codec": b.codec}
			if compact {
				m["segmentCount"] = b.cnt
			} else {
				m["id"], m["sizeBytes"] = b.id, b.sizeBytes
			}
			bars = append(bars, m)
		}
		camSegments[cid] = bars
	}

	resp := map[string]any{
		"date": dateISO, "segments": camSegments, "events": evts,
		"totalSegments": total, "totalEvents": len(evts),
	}
	addServerTimeFields(resp, time.Now())
	payload, err := json.Marshal(resp)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "encode timeline failed")
		return
	}
	s.tlCache.put(tlETag, payload)
	writePayload(payload, "miss")
}

type playbackQuery struct {
	camID, dateISO, prefTier string
	secVal                   int
	dayStartMS, targetMS     int64
}

func parsePlaybackQuery(w http.ResponseWriter, r *http.Request, defaultTier string) (playbackQuery, bool) {
	q := r.URL.Query()
	camID := firstNonEmpty(q.Get("camera"), q.Get("cameraId"))
	if camID == "" {
		writeErr(w, http.StatusBadRequest, "camera query parameter is required")
		return playbackQuery{}, false
	}
	dateISO := firstNonEmpty(strings.TrimSpace(q.Get("date")), time.Now().Format("2006-01-02"))
	dayStart, err := time.ParseInLocation("2006-01-02", dateISO, time.Local)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid date")
		return playbackQuery{}, false
	}
	secVal := clampInt(queryInt(r, "sec", 0), 0, 86399)
	prefTier := strings.ToLower(strings.TrimSpace(q.Get("tier")))
	if prefTier != "main" && prefTier != "sub" {
		prefTier = defaultTier
	}
	return playbackQuery{camID, dateISO, prefTier, secVal, dayStart.UnixMilli(), dayStart.Add(time.Duration(secVal) * time.Second).UnixMilli()}, true
}

// Only a hint from an advancing player. A miss, cancellation or busy disk
// should never trigger a remux or change the player's normal seek behavior.
func (s *Server) handlePrepareRecording(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pq, ok := parsePlaybackQuery(w, r, "main")
	if !ok {
		return
	}
	if r.Method == http.MethodGet && pq.prefTier == "main" {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if path, err := s.store.NextMainPath(ctx, pq.camID, pq.targetMS); err == nil && path != "" {
			if resolved, allowed := s.containedMediaPath(path); allowed {
				s.playback.Prewarm(ctx, resolved)
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePlayRecording(w http.ResponseWriter, r *http.Request) {
	pq, ok := parsePlaybackQuery(w, r, "")
	if !ok {
		return
	}
	seg, err := s.store.FindSegmentAtTier(pq.camID, pq.dateISO, pq.targetMS, pq.prefTier)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if seg == nil {
		writeErr(w, http.StatusNotFound, "no recording found for requested camera and date")
		return
	}
	segTier := firstNonEmpty(seg.Tier, "main")
	segStartSec, segEndSec := int((seg.StartMS-pq.dayStartMS)/1000), int((seg.EndMS-pq.dayStartMS)/1000)
	seekOffset := clampInt(pq.secVal-segStartSec, 0, max(0, segEndSec-segStartSec-1))
	resolved, allowed := s.containedMediaPath(seg.FilePath)
	if !allowed {
		writeErr(w, http.StatusForbidden, "invalid segment path")
		return
	}
	f, err := os.Open(resolved)
	if err != nil {
		writeErr(w, http.StatusNotFound, "segment file missing on disk")
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	info, err := recorder.InspectOpenMP4(f, stat.Size())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to read recording metadata")
		return
	}
	mp4Codec := firstNonEmpty(info.Codec, seg.Codec, "h264")
	if (strings.EqualFold(r.URL.Query().Get("format"), "h264") || strings.EqualFold(r.URL.Query().Get("transcode"), "h264")) && mp4Codec != "h264" {
		w.Header().Set("X-Sauron-Codec", mp4Codec)
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]any{
			"error":            "This browser or device does not support H.265 (HEVC) playback. Use Safari, Edge, Chrome with HEVC support, or the LG TV / iPhone app.",
			"codec":            mp4Codec,
			"unsupportedCodec": true,
		})
		return
	}
	var content io.ReadSeeker = f
	modTime := stat.ModTime()
	isActiveSnap := time.Since(modTime) < 20*time.Second
	if info.IsFragmented {
		rng := r.Header.Get("Range")
		resume := rng != "" && !strings.HasPrefix(rng, "bytes=0-")
		content, err = s.playback.Open(r.Context(), f, stat, pq.secVal, resume)
		if err != nil {
			if r.Context().Err() == nil {
				writeErr(w, http.StatusInternalServerError, "failed to read recording index")
			}
			return
		}
		if content != nil {
			w.Header().Set("X-Sauron-Playback", "indexed")
		}
	}
	if s.rec != nil && info.NeedsFaststartRemux() && (!info.IsFragmented || content == nil) {
		release := s.playback.Foreground()
		path, _, err := s.rec.EnsurePlayableMP4(r.Context(), resolved)
		release()
		if err != nil {
			if r.Context().Err() == nil {
				writeErr(w, http.StatusInternalServerError, "recording unavailable")
			}
			return
		}
		path, allowed := s.containedMediaPath(path)
		if !allowed {
			writeErr(w, http.StatusForbidden, "invalid segment path")
			return
		}
		prepared, err := os.Open(path)
		if err != nil {
			writeErr(w, http.StatusNotFound, "prepared recording unavailable")
			return
		}
		defer prepared.Close()
		if pst, sErr := prepared.Stat(); sErr == nil {
			modTime = pst.ModTime()
		}
		if path != resolved {
			isActiveSnap = true
		}
		_ = f.Close()
		content = prepared
	}
	if content == nil {
		content = f
	}
	setPlaybackHeaders(w, segStartSec, segEndSec, seekOffset, segStartSec, mp4Codec, segTier)
	if isActiveSnap {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, filepath.Base(seg.FilePath), modTime, content)
}

func setPlaybackHeaders(w http.ResponseWriter, startSec, endSec, seekOff, playStart int, codec, tier string) {
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("X-Sauron-Segment-Start-Sec", strconv.Itoa(startSec))
	w.Header().Set("X-Sauron-Segment-End-Sec", strconv.Itoa(endSec))
	w.Header().Set("X-Sauron-Seek-Offset-Sec", strconv.Itoa(seekOff))
	w.Header().Set("X-Sauron-Play-Start-Sec", strconv.Itoa(playStart))
	w.Header().Set("X-Sauron-Codec", codec)
	w.Header().Set("X-Sauron-Segment-Tier", tier)
}

// --- Events, People & Exports ---

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := db.EventFilter{
		Query: q.Get("q"), CameraID: firstNonEmpty(q.Get("camera"), q.Get("cameraId")),
		Category: q.Get("category"), PersonID: q.Get("personId"), DateISO: q.Get("date"),
		Limit: queryInt(r, "limit", 0), Offset: max(0, queryInt(r, "offset", 0)),
	}
	if v := q.Get("unreviewed"); v == "true" || v == "1" || v == "false" || v == "0" {
		b := v == "true" || v == "1"
		f.Unreviewed = &b
	}
	if v := q.Get("bookmarked"); v == "true" || v == "1" {
		b := true
		f.Bookmarked = &b
	}
	evts, err := s.store.ListEvents(r.Context(), f)
	if err != nil {
		if r.Context().Err() == nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSONWithETag(w, r, http.StatusOK, map[string]any{"events": evts, "count": len(evts)}, "private, no-cache")
}

func (s *Server) handleEventThumb(w http.ResponseWriter, r *http.Request) {
	ev, err := s.store.GetEvent(r.PathValue("id"))
	if err != nil || ev == nil {
		writeErr(w, http.StatusNotFound, "event not found")
		return
	}
	if ev.ThumbnailPath != "" {
		if resolved, ok := s.containedMediaPath(ev.ThumbnailPath); ok {
			if fi, err := os.Stat(resolved); err == nil && fi.Mode().IsRegular() {
				w.Header().Set("Content-Type", "image/jpeg")
				w.Header().Set("Cache-Control", "public, max-age=3600")
				http.ServeFile(w, r, resolved)
				return
			}
		}
	}
	// A current camera frame would misrepresent a past event. The recording
	// worker may still publish the real thumbnail after this request.
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 384 216">
<rect width="384" height="216" fill="#101722"/>
<text x="192" y="114" text-anchor="middle" font-family="sans-serif" font-size="18" fill="#cbd5e1">Preview unavailable</text></svg>`)
}

func (s *Server) handleListPeople(w http.ResponseWriter, r *http.Request) {
	people, err := s.store.ListPeople()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONWithETag(w, r, http.StatusOK, map[string]any{"people": people, "count": len(people)}, "private, no-cache")
}

func (s *Server) handleUpdatePerson(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, err := s.store.GetPerson(id)
	if err != nil || existing == nil {
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
		} else {
			writeErr(w, http.StatusNotFound, "person not found")
		}
		return
	}
	var req struct {
		Name, Role                                                *string
		Muted, MuteAlertsWhenHome, BlurExports, AutoBlurInExports *bool
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		existing.Name = strings.TrimSpace(*req.Name)
	}
	if req.Role != nil {
		existing.Role = strings.TrimSpace(*req.Role)
	}
	if v := firstBoolPtr(req.Muted, req.MuteAlertsWhenHome); v != nil {
		existing.Muted, existing.MuteAlertsWhenHome = *v, *v
	}
	if v := firstBoolPtr(req.BlurExports, req.AutoBlurInExports); v != nil {
		existing.BlurExports, existing.AutoBlurInExports = *v, *v
	}
	if err := s.store.UpsertPerson(existing); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.settingsRev.Add(1)
	if updated, _ := s.store.GetPerson(id); updated != nil {
		writeJSON(w, http.StatusOK, updated)
		return
	}
	writeJSON(w, http.StatusOK, existing)
}

func (s *Server) handlePersonAvatar(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetPerson(r.PathValue("id"))
	if err != nil || p == nil {
		writeErr(w, http.StatusNotFound, "person not found")
		return
	}
	if p.AvatarPath != "" {
		if resolved, ok := s.containedMediaPath(p.AvatarPath); ok {
			if _, err := os.Stat(resolved); err == nil {
				w.Header().Set("Cache-Control", "public, max-age=3600")
				http.ServeFile(w, r, resolved)
				return
			}
		}
	}
	initials := "U"
	if runes := []rune(strings.TrimSpace(p.Name)); len(runes) > 0 {
		initials = strings.ToUpper(string(runes[0]))
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = fmt.Fprintf(w, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 96 96" width="96" height="96"><rect width="96" height="96" rx="48" fill="#1e2430"/><text x="48" y="58" text-anchor="middle" fill="#e5e7eb" font-family="system-ui,sans-serif" font-size="38" font-weight="600">%s</text></svg>`, html.EscapeString(initials))
}

func (s *Server) handleExportClip(w http.ResponseWriter, r *http.Request) {
	if s.exp == nil {
		writeErr(w, http.StatusServiceUnavailable, "exporter unavailable")
		return
	}
	var req exporter.ExportRequest
	if !decodeBody(w, r, &req) {
		return
	}
	s.mu.RLock()
	st := s.storageCfg
	s.mu.RUnlock()
	rec, err := s.exp.ExportClip(r.Context(), req, st)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleDownloadExport(w http.ResponseWriter, r *http.Request) {
	ex, err := s.store.GetExport(r.PathValue("id"))
	if err != nil || ex == nil {
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
		} else {
			writeErr(w, http.StatusNotFound, "export not found")
		}
		return
	}
	resolved, ok := s.containedMediaPath(ex.FilePath)
	if !ok {
		writeErr(w, http.StatusForbidden, "invalid export path")
		return
	}
	f, err := os.Open(resolved)
	if err != nil {
		writeErr(w, http.StatusNotFound, "exported clip file not found on disk")
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	safeName := filepath.Base(strings.NewReplacer("\r", "", "\n", "", `"`, "").Replace(ex.Filename))
	if safeName == "" || safeName == "." || safeName == "/" {
		safeName = "clip.mp4"
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": safeName}))
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, safeName, stat.ModTime(), f)
}

// --- Static Serving & Small Helpers ---

func (s *Server) serveStaticFile(w http.ResponseWriter, r *http.Request, baseDir, reqPath string) {
	if baseDir == "" {
		http.NotFound(w, r)
		return
	}
	rel := firstNonEmpty(strings.TrimPrefix(filepath.Clean("/"+reqPath), "/"), "index.html")
	resolved, ok := containedInDir(filepath.Join(baseDir, filepath.FromSlash(rel)), baseDir)
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	serve := func(p string) {
		if strings.HasSuffix(strings.ToLower(p), ".html") {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src 'self' ws: wss:; object-src 'none'; base-uri 'self'; frame-ancestors 'self'")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		http.ServeFile(w, r, p)
	}
	if info, err := os.Stat(resolved); err == nil && !info.IsDir() {
		serve(resolved)
		return
	}
	if idx, ok := containedInDir(filepath.Join(baseDir, "index.html"), baseDir); ok {
		if _, err := os.Stat(idx); err == nil {
			serve(idx)
			return
		}
	}
	http.NotFound(w, r)
}

func writeOrErr(w http.ResponseWriter, status int, v any, err error) {
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, status, v)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstBoolPtr(vals ...*bool) *bool {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func setPos(dst *int, v int) {
	if v > 0 {
		*dst = v
	}
}

func setStrChanged(dst *string, v string, changed *bool) {
	if v != "" && *dst != v {
		*dst, *changed = v, true
	}
}

func setIntChanged(dst *int, v int, changed *bool) {
	if v > 0 && *dst != v {
		*dst, *changed = v, true
	}
}
