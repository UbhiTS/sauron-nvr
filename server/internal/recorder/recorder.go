package recorder

import (
	"context"
	"fmt"
	"log"
	"net"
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
	"syscall"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/config"
	"sauron-nvr/internal/db"
	"sauron-nvr/internal/models"
)

// DiskStatFunc returns (freeBytes, totalBytes, error) for a given path.
type DiskStatFunc func(path string) (uint64, uint64, error)

// RemuxCommandRunner runs ffmpeg for faststart remuxing (injectable for unit tests).
type RemuxCommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

var (
	reYear      = regexp.MustCompile(`^\d{4}$`)
	reTwo       = regexp.MustCompile(`^\d{2}$`)
	reTime      = regexp.MustCompile(`^(?:[01]\d|2[0-3])-[0-5]\d-[0-5]\d`)
	reDateISO   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reSafeCamID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

type indexedFileState struct {
	size, modNano int64
	finalized     bool
	fragmentCodec string
}

type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = b.buf[len(b.buf)-b.max:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return camnet.RedactURLCreds(strings.TrimSpace(string(b.buf)))
}

type activeWorker struct {
	cancel, attemptCancel                                  context.CancelFunc
	camID, tier, streamName, mode, recDir, mainURL, subURL string
	segMin, consecutiveFails                               int
	audioCopy, running, stalled                            bool
	startedAt, runningSince                                time.Time
	restarts                                               int64
	lastErr, lastStderr                                    string
}

// CameraRecHealth summarizes real-time recording worker health for one camera.
type CameraRecHealth struct {
	ActiveWorkers, HealthyWorkers, FailingWorkers, MaxConsecutiveFails int
	LastSegmentWrite                                                   time.Time
}

// Manager supervises per-camera ffmpeg 5-min fMP4 recorders, incremental indexing, and retention.
type Manager struct {
	cfg      *config.Config
	store    *db.Store
	diskStat DiskStatFunc
	playback atomic.Pointer[PlaybackIndex]

	mu, indexMu, indexWriteMu            sync.Mutex
	wg                                   sync.WaitGroup
	workers                              map[string]*activeWorker
	cameras                              map[string]models.Camera
	lastSegmentWrite                     map[string]time.Time
	indexedFiles                         map[string]indexedFileState
	indexDay                             string
	indexEpoch                           uint64
	recordingDir                         string
	segmentMin, retentionDay, reservePct int
	ctx                                  context.Context
	audioAACCheck                        func(mainURL string) bool

	remuxMu      sync.Mutex
	remuxFlights map[string]*remuxFlight
	activeSnaps  map[string]activeSnapEntry
	remuxFailed  map[string]time.Time
	remuxSem     chan struct{}
	remuxCmd     RemuxCommandRunner

	remuxOK, remuxFail, stallRestarts, thumbsPruned, lastPruneRemoved atomic.Int64
}

// WithAudioAACCheck supplies a predicate returning true when main RTSP carries native AAC audio.
func (m *Manager) WithAudioAACCheck(fn func(mainURL string) bool) *Manager {
	m.mu.Lock()
	m.audioAACCheck = fn
	m.mu.Unlock()
	return m
}

// WithRemuxRunner overrides the ffmpeg command runner for faststart remuxing (used in unit tests).
func (m *Manager) WithRemuxRunner(fn RemuxCommandRunner) *Manager {
	m.remuxCmd = fn
	return m
}

// NewManager creates a new Recorder manager.
func NewManager(cfg *config.Config, store *db.Store, diskStat DiskStatFunc) *Manager {
	remuxSlots := 1
	if runtime.NumCPU() > 4 {
		remuxSlots = 2
	}
	return &Manager{
		cfg: cfg, store: store, diskStat: diskStat,
		workers: map[string]*activeWorker{}, cameras: map[string]models.Camera{},
		lastSegmentWrite: map[string]time.Time{}, indexedFiles: map[string]indexedFileState{},
		recordingDir: cfg.RecordingDir, segmentMin: cfg.SegmentMinutes, retentionDay: 30, reservePct: 10,
		remuxSem: make(chan struct{}, remuxSlots),
	}
}

// UpdateStorageConfig updates active storage paths and retention policies dynamically.
func (m *Manager) UpdateStorageConfig(st models.StorageSettings) {
	m.mu.Lock()
	changed := (st.RecordingDirectory != "" && m.recordingDir != st.RecordingDirectory) ||
		(st.SegmentMinutes >= 1 && st.SegmentMinutes <= 60 && m.segmentMin != st.SegmentMinutes)
	if st.RecordingDirectory != "" {
		m.recordingDir = st.RecordingDirectory
	}
	if st.SegmentMinutes >= 1 && st.SegmentMinutes <= 60 {
		m.segmentMin = st.SegmentMinutes
	}
	if changed {
		m.indexEpoch++
		m.indexDay = ""
		m.indexedFiles = map[string]indexedFileState{}
	}
	if st.RetentionDaysContinuous > 0 {
		m.retentionDay = st.RetentionDaysContinuous
	}
	if st.FreeSpaceReservePct > 0 && st.FreeSpaceReservePct < 90 {
		m.reservePct = st.FreeSpaceReservePct
	}
	hasCtx := m.ctx != nil
	cams := make([]models.Camera, 0, len(m.cameras))
	for _, c := range m.cameras {
		cams = append(cams, c)
	}
	m.mu.Unlock()
	if changed && hasCtx {
		m.SyncCameras(cams)
	}
}

// Start begins background rollover, incremental indexing, finalization, stall watchdog, and retention.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()

	m.CleanupActiveSnaps(0) // Wipe stale active-play snapshot files from prior runs
	m.goBG(func() { m.runPeriodic(ctx, 15*time.Minute, m.ensureAllDateDirs) })
	m.goBG(func() {
		var tips map[string]liveTip
		update := func() { tips = m.indexLive(time.Now(), tips) }
		update() // Publish each stream's newest file before starting the disk walk.
		m.goBG(func() {
			m.indexRecentDays()
			m.runPeriodic(ctx, 2*time.Minute, m.indexRecentDays)
		})
		m.runPeriodic(ctx, 3*time.Second, update)
	})
	m.goBG(func() {
		m.runPeriodic(ctx, 20*time.Second, func() {
			m.CleanupActiveSnaps(90 * time.Second)
			m.checkStalledWorkers()
		})
	})
	// Only recent sub streams are finalized. Main recordings use read-only virtual playback.
	m.goBG(func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(45 * time.Second):
		}
		m.runPeriodic(ctx, 60*time.Second, func() { m.finalizeClosedSegments(ctx, 2) })
	})
	m.goBG(func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
			if n, err := m.PruneRetention(); err == nil && n > 0 {
				log.Printf("[recorder] startup retention pruned %d old segment(s)", n)
			}
		}
		m.runPeriodic(ctx, 15*time.Minute, func() {
			if n, err := m.PruneRetention(); err != nil {
				log.Printf("[recorder] retention prune error: %v", err)
			} else if n > 0 {
				log.Printf("[recorder] retention pruned %d old segment(s)", n)
			}
		})
	})
}

func (m *Manager) goBG(fn func()) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		fn()
	}()
}

// Wait blocks until all recorder workers and background loops have exited cleanly.
func (m *Manager) Wait() {
	if m != nil {
		m.wg.Wait()
	}
}

// ForgetCamera cleans up per-camera timestamp state when a camera is removed.
func (m *Manager) ForgetCamera(camID string) {
	if m == nil || camID == "" {
		return
	}
	m.mu.Lock()
	delete(m.lastSegmentWrite, camID+":main")
	delete(m.lastSegmentWrite, camID+":sub")
	m.mu.Unlock()
}

func (m *Manager) runPeriodic(ctx context.Context, interval time.Duration, fn func()) {
	tk := time.NewTicker(interval)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			fn()
		}
	}
}

// WorkerSpec describes one active recording worker (main or sub tier) for a camera.
type WorkerSpec struct{ Key, CameraID, StreamName, Tier string }

// DesiredWorkerSpecs returns required ffmpeg recording workers for cam based on streamTier ("dual"|"main"|"sub").
func DesiredWorkerSpecs(cam models.Camera) []WorkerSpec {
	if cam.Recording.Mode == "off" || strings.TrimSpace(cam.MainURL) == "" || !reSafeCamID.MatchString(cam.ID) {
		return nil
	}
	switch models.EffectiveStreamTier(cam.Recording, strings.TrimSpace(cam.SubURL) != "") {
	case "dual":
		return []WorkerSpec{
			{cam.ID + ":main", cam.ID, cam.ID, "main"},
			{cam.ID + ":sub", cam.ID, cam.ID + "_sub", "sub"},
		}
	case "sub":
		return []WorkerSpec{{cam.ID + ":sub", cam.ID, cam.ID + "_sub", "sub"}}
	default:
		return []WorkerSpec{{cam.ID + ":main", cam.ID, cam.ID, "main"}}
	}
}

// CameraHealth returns real-time recording worker and recent segment write status for camID.
func (m *Manager) CameraHealth(camID string) CameraRecHealth {
	m.mu.Lock()
	defer m.mu.Unlock()
	var h CameraRecHealth
	for _, k := range []string{camID + ":main", camID + ":sub"} {
		if t := m.lastSegmentWrite[k]; t.After(h.LastSegmentWrite) {
			h.LastSegmentWrite = t
		}
		w, ok := m.workers[k]
		if !ok {
			continue
		}
		h.ActiveWorkers++
		if w.running && !w.runningSince.IsZero() && time.Since(w.runningSince) >= 8*time.Second {
			w.consecutiveFails = 0
		}
		h.MaxConsecutiveFails = max(h.MaxConsecutiveFails, w.consecutiveFails)
		if w.consecutiveFails == 0 {
			h.HealthyWorkers++
		} else {
			h.FailingWorkers++
		}
	}
	return h
}

// Diagnostics exposes recorder worker health, restart counts, cache sizes, and remux/prune stats.
func (m *Manager) Diagnostics() map[string]any {
	m.mu.Lock()
	active, healthy, failing := 0, 0, 0
	var totalRestarts int64
	workers := make([]map[string]any, 0, len(m.workers))
	for key, w := range m.workers {
		active++
		totalRestarts += w.restarts
		if w.consecutiveFails == 0 && w.running {
			healthy++
		} else {
			failing++
		}
		workers = append(workers, map[string]any{
			"key": key, "running": w.running, "stalled": w.stalled, "restarts": w.restarts,
			"consecutiveFails": w.consecutiveFails, "lastError": w.lastErr, "lastStderr": w.lastStderr,
		})
	}
	indexedCount := len(m.indexedFiles)
	m.mu.Unlock()

	m.remuxMu.Lock()
	failedRemuxes, activeSnapCount := len(m.remuxFailed), len(m.activeSnaps)
	m.remuxMu.Unlock()
	return map[string]any{
		"activeWorkers": active, "healthyWorkers": healthy, "failingWorkers": failing,
		"totalRestarts": totalRestarts, "stallRestarts": m.stallRestarts.Load(), "indexedCacheSize": indexedCount,
		"remuxOK": m.remuxOK.Load(), "remuxFail": m.remuxFail.Load(), "remuxFailedCache": failedRemuxes,
		"activeSnapFiles": activeSnapCount, "thumbsPruned": m.thumbsPruned.Load(),
		"lastPruneRemoved": m.lastPruneRemoved.Load(), "workers": workers,
	}
}

// SetWorkerStateForTest injects a deterministic worker state for cross-package health unit tests.
func (m *Manager) SetWorkerStateForTest(camID, tier string, consecutiveFails int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sn := camID
	if tier == "sub" {
		sn = camID + "_sub"
	}
	m.workers[camID+":"+tier] = &activeWorker{
		cancel: func() {}, camID: camID, tier: tier, streamName: sn,
		startedAt: time.Now().Add(-2 * time.Minute), running: consecutiveFails == 0, consecutiveFails: consecutiveFails,
	}
}

// SyncCameras reconciles running ffmpeg workers against cameras with selective hot-switching and staggered starts.
func (m *Manager) SyncCameras(cameras []models.Camera) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type desired struct {
		cam  models.Camera
		spec WorkerSpec
	}
	desiredCams, desiredSpecs := map[string]models.Camera{}, map[string]desired{}
	for _, c := range cameras {
		desiredCams[c.ID] = c
		for _, sp := range DesiredWorkerSpecs(c) {
			desiredSpecs[sp.Key] = desired{c, sp}
		}
	}
	for key, w := range m.workers {
		d, ok := desiredSpecs[key]
		wantAudio := ok && d.spec.Tier != "sub" && m.audioAACCheck != nil && m.audioAACCheck(d.cam.MainURL)
		if !ok || w.streamName != d.spec.StreamName || w.mode != d.cam.Recording.Mode || w.segMin != m.segmentMin ||
			w.recDir != m.recordingDir || w.mainURL != d.cam.MainURL || w.subURL != d.cam.SubURL || w.audioCopy != wantAudio {
			log.Printf("[recorder:%s] stopping/switching worker %s", key, w.streamName)
			w.cancel()
			delete(m.workers, key)
		}
	}
	m.cameras = desiredCams
	if m.cfg.DisableRec || m.ctx == nil {
		return
	}
	ffmpegPath, err := exec.LookPath(m.cfg.FFmpegBin)
	if err != nil {
		log.Printf("[recorder] ffmpeg binary %q not found in PATH - recording standby", m.cfg.FFmpegBin)
		return
	}
	stagger := 0
	for key, d := range desiredSpecs {
		if _, exists := m.workers[key]; exists {
			continue
		}
		now := time.Now()
		m.ensureCameraDateDirsLocked(d.cam.ID, now)
		audioCopy := d.spec.Tier != "sub" && m.audioAACCheck != nil && m.audioAACCheck(d.cam.MainURL)
		wCtx, cancel := context.WithCancel(m.ctx)
		w := &activeWorker{
			cancel: cancel, camID: d.cam.ID, tier: d.spec.Tier, streamName: d.spec.StreamName,
			mode: d.cam.Recording.Mode, segMin: m.segmentMin, recDir: m.recordingDir,
			mainURL: d.cam.MainURL, subURL: d.cam.SubURL, audioCopy: audioCopy,
			startedAt: now, runningSince: now, running: true,
		}
		m.workers[key] = w
		camCopy, specCopy, delay := d.cam, d.spec, time.Duration(stagger)*50*time.Millisecond
		m.goBG(func() { m.runCameraLoop(wCtx, ffmpegPath, camCopy, specCopy, w, delay) })
		stagger++
	}
}

// BuildFFmpegArgsForTierAndAudio constructs crash-safe 5-min fMP4 ffmpeg arguments with RTSP socket timeout.
func BuildFFmpegArgsForTierAndAudio(rtspInput, outputPattern string, segmentMinutes int, tier string, audioCopy bool) []string {
	if segmentMinutes < 1 {
		segmentMinutes = 5
	}
	args := []string{
		"-hide_banner", "-loglevel", "warning", "-nostdin", "-threads", "1",
		"-probesize", "1000000", "-analyzeduration", "1000000",
		"-rtsp_transport", "tcp", "-timeout", "15000000", // 15s RTSP TCP socket I/O timeout (FFmpeg 5.0+)
		"-i", rtspInput, "-map", "0:v:0",
	}
	switch {
	case tier == "sub":
		args = append(args, "-an", "-c:v", "copy")
	case audioCopy:
		args = append(args, "-map", "0:a:0?", "-c:v", "copy", "-c:a", "copy")
	default:
		args = append(args, "-map", "0:a:0?", "-c:v", "copy", "-c:a", "aac", "-ar", "16000", "-ac", "1", "-b:a", "32k")
	}
	return append(args,
		"-f", "segment", "-segment_time", strconv.Itoa(segmentMinutes*60), "-segment_atclocktime", "1",
		"-reset_timestamps", "1", "-strftime", "1", "-segment_format", "mp4",
		"-segment_format_options", "movflags=+frag_keyframe+empty_moov+default_base_moof", outputPattern,
	)
}

func waitForRTSPReady(ctx context.Context, addr string, maxWait time.Duration) {
	if addr == "" {
		return
	}
	deadline := time.Now().Add(maxWait)
	for ctx.Err() == nil && time.Now().Before(deadline) {
		conn, err := (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext(ctx, "tcp", addr)
		if err == nil {
			_ = conn.Close()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (m *Manager) runCameraLoop(ctx context.Context, ffmpegPath string, cam models.Camera, spec WorkerSpec, w *activeWorker, initialDelay time.Duration) {
	waitForRTSPReady(ctx, m.cfg.Go2RTCRTSPAddr, 8*time.Second)
	if initialDelay > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(initialDelay):
		}
	}
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		m.mu.Lock()
		recDir, segMin, aacCheck := m.recordingDir, m.segmentMin, m.audioAACCheck
		m.ensureCameraDateDirsLocked(cam.ID, time.Now())
		m.mu.Unlock()

		rtspURL := fmt.Sprintf("rtsp://%s/%s", m.cfg.Go2RTCRTSPAddr, spec.StreamName)
		outPattern := filepath.Join(recDir, "%Y", "%m", "%d", cam.ID, "%H-%M-%S.mp4")
		if spec.Tier == "sub" {
			outPattern = filepath.Join(recDir, "%Y", "%m", "%d", cam.ID, "sub", "%H-%M-%S.mp4")
		}
		audioCopy := spec.Tier != "sub" && aacCheck != nil && aacCheck(cam.MainURL)
		attemptCtx, attemptCancel := context.WithCancel(ctx)
		cmd := exec.CommandContext(attemptCtx, ffmpegPath, BuildFFmpegArgsForTierAndAudio(rtspURL, outPattern, segMin, spec.Tier, audioCopy)...)
		stderrTail := &tailBuffer{max: 1024}
		cmd.Stderr, cmd.WaitDelay = stderrTail, 4*time.Second
		cmd.Cancel = func() error {
			if cmd.Process != nil {
				return cmd.Process.Signal(syscall.SIGTERM)
			}
			return nil
		}

		attemptStart := time.Now()
		m.mu.Lock()
		if m.workers[spec.Key] == w {
			w.running, w.runningSince, w.audioCopy, w.attemptCancel, w.stalled = true, attemptStart, audioCopy, attemptCancel, false
		}
		m.mu.Unlock()

		log.Printf("[recorder:%s] starting fMP4 %dm [%s] on %s (audioCopy=%v)", cam.ID, segMin, spec.Tier, spec.StreamName, audioCopy)
		err := cmd.Run()
		attemptCancel()
		if ctx.Err() != nil {
			return
		}
		runDur, tailMsg := time.Since(attemptStart), stderrTail.String()
		m.mu.Lock()
		if m.workers[spec.Key] == w {
			w.running, w.attemptCancel, w.lastStderr = false, nil, tailMsg
			w.restarts++
			if err != nil {
				w.lastErr = err.Error()
			}
			if runDur >= 15*time.Second {
				w.consecutiveFails, backoff = 0, 2*time.Second
			} else {
				w.consecutiveFails++
			}
		}
		m.mu.Unlock()

		wait := camnet.JitteredBackoff(backoff)
		log.Printf("[recorder:%s:%s] ffmpeg exited (%v %s), retrying in %s", cam.ID, spec.Tier, err, tailMsg, wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(30*time.Second, backoff*2)
	}
}

func newestTierMP4Mod(recDir, camID, tier string, now time.Time) time.Time {
	var newest time.Time
	days := []time.Time{now}
	if now.Hour() == 0 && now.Minute() < 15 {
		days = append(days, now.AddDate(0, 0, -1))
	}
	for _, day := range days {
		dir := filepath.Join(recDir, day.Format("2006"), day.Format("01"), day.Format("02"), camID)
		if tier == "sub" {
			dir = filepath.Join(dir, "sub")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".mp4") {
				continue
			}
			if st, err := e.Info(); err == nil && st.Size() > 0 && st.ModTime().After(newest) {
				newest = st.ModTime()
			}
		}
	}
	return newest
}

func (m *Manager) checkStalledWorkers() {
	now := time.Now()
	const stallLimit = 240 * time.Second
	type cand struct {
		key, recDir, camID, tier string
		runningSince             time.Time
	}
	var suspects []cand
	m.mu.Lock()
	for key, w := range m.workers {
		if !w.running || w.attemptCancel == nil || now.Sub(w.runningSince) < stallLimit {
			continue
		}
		// A healthy sibling tier must not hide a worker that has never written a frame.
		if now.Sub(m.lastSegmentWrite[key]) > stallLimit {
			suspects = append(suspects, cand{key, w.recDir, w.camID, w.tier, w.runningSince})
		}
	}
	m.mu.Unlock()

	bounced := 0
	for _, c := range suspects {
		if bounced >= 2 {
			break // Stagger watchdog restarts (max 2/pass) to prevent reconnect storms
		}
		// Verify directly against disk before ever killing a live recorder!
		if liveMod := newestTierMP4Mod(c.recDir, c.camID, c.tier, now); !liveMod.IsZero() && now.Sub(liveMod) <= stallLimit {
			m.mu.Lock()
			if liveMod.After(m.lastSegmentWrite[c.key]) {
				m.lastSegmentWrite[c.key] = liveMod
			}
			m.mu.Unlock()
			continue
		}
		m.mu.Lock()
		w := m.workers[c.key]
		if w == nil || w.attemptCancel == nil || w.runningSince != c.runningSince || now.Sub(m.lastSegmentWrite[c.key]) <= stallLimit {
			m.mu.Unlock()
			continue
		}
		w.stalled = true
		cancel := w.attemptCancel
		m.mu.Unlock()
		m.stallRestarts.Add(1)
		bounced++
		log.Printf("[recorder:%s] stall watchdog bouncing frozen ffmpeg (>%ds without disk write)", c.key, int(stallLimit.Seconds()))
		cancel()
	}
}

func (m *Manager) ensureAllDateDirs() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for camID := range m.cameras {
		m.ensureCameraDateDirsLocked(camID, now)
	}
}

func (m *Manager) ensureCameraDateDirsLocked(camID string, now time.Time) {
	if !reSafeCamID.MatchString(camID) {
		return
	}
	for _, day := range []time.Time{now, now.AddDate(0, 0, 1)} {
		dir := filepath.Join(m.recordingDir, day.Format("2006"), day.Format("01"), day.Format("02"), camID)
		_ = os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	}
}

func (m *Manager) indexRecentDays() {
	if !m.indexMu.TryLock() {
		return // Keep the stall watchdog running during a manual rebuild.
	}
	defer m.indexMu.Unlock()
	now := time.Now()
	yesterday := now.AddDate(0, 0, -1)
	m.mu.Lock()
	recDir, segMin := m.recordingDir, m.segmentMin
	todayDir := filepath.Join(recDir, now.Format("2006/01/02"))
	prevDir := filepath.Join(recDir, yesterday.Format("2006/01/02"))
	rollover := m.indexDay != todayDir
	if rollover {
		for path := range m.indexedFiles {
			if !strings.HasPrefix(path, prevDir+string(os.PathSeparator)) && !strings.HasPrefix(path, todayDir+string(os.PathSeparator)) {
				delete(m.indexedFiles, path)
			}
		}
	}
	m.mu.Unlock()
	days := []string{todayDir}
	if rollover || (now.Hour() == 0 && now.Minute() < 15) {
		days = append(days, prevDir)
	}
	complete := true
	for _, dayDir := range days {
		if _, err := m.scanDirectoryTree(recDir, dayDir, segMin, true); err != nil && !os.IsNotExist(err) {
			log.Printf("[recorder] indexing %s: %v", dayDir, err)
			complete = false
		}
	}
	if rollover && complete {
		m.mu.Lock()
		m.indexDay = todayDir
		m.mu.Unlock()
	}
}

func (m *Manager) finalizeClosedSegments(ctx context.Context, maxPerPass int) {
	if m.playback.Load().busy() {
		return
	}
	if maxPerPass <= 0 {
		maxPerPass = 2
	}
	now := time.Now()
	segs, err := m.store.RecentSubSegments(ctx, now.Add(-30*time.Minute), now)
	if err != nil {
		log.Printf("[recorder] loading segments for finalization: %v", err)
		return
	}
	done := 0
	b := m.newIndexBatch("", 0, true, now)
	var finalized []indexCandidate
	for i := 0; i < len(segs) && done < maxPerPass && ctx.Err() == nil; i++ {
		if m.playback.Load().busy() {
			break
		}
		seg := segs[i]
		m.mu.Lock()
		cached, hasCached := m.indexedFiles[seg.FilePath]
		m.mu.Unlock()
		if hasCached && cached.finalized {
			continue
		}
		st, err := os.Stat(seg.FilePath)
		if err != nil || st.Size() < 256 {
			continue
		}
		age := time.Since(st.ModTime())
		if age < 25*time.Second || age > 30*time.Minute {
			continue
		}
		info, err := InspectMP4(seg.FilePath)
		if err != nil {
			continue
		}
		if !info.NeedsFaststartRemux() {
			if st.Size() == seg.SizeBytes {
				finalized = append(finalized, indexCandidate{seg: seg, before: cached, reuse: true,
					state: indexedFileState{size: st.Size(), modNano: st.ModTime().UnixNano(), finalized: true}})
			}
			continue
		}
		if outPath, newInfo, err := m.EnsurePlayableMP4(ctx, seg.FilePath); err == nil && outPath == seg.FilePath && !newInfo.NeedsFaststartRemux() {
			done++
			if newSt, sErr := os.Stat(seg.FilePath); sErr == nil {
				seg.SizeBytes = newSt.Size()
				if newInfo.Codec != "" {
					seg.Codec = newInfo.Codec
				}
				finalized = append(finalized, indexCandidate{seg: seg, before: cached,
					state: indexedFileState{size: newSt.Size(), modNano: newSt.ModTime().UnixNano(), finalized: true}})
			}
			select {
			case <-ctx.Done():
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	if err := b.commit(finalized); err != nil {
		log.Printf("[recorder] indexing finalized segments: %v", err)
	}
}

// RebuildResult reports statistics from POST /api/v1/storage/rebuild-index.
type RebuildResult struct {
	OK              bool     `json:"ok"`
	ScannedFiles    int      `json:"scannedFiles"`
	IndexedSegments int      `json:"indexedSegments"`
	CamerasFound    []string `json:"camerasFound"`
	DurationMs      int64    `json:"durationMs"`
}

// RebuildIndexFromDisk scans <RecordingDir>/YYYY/MM/DD/<CameraId>/*.mp4 and rebuilds the SQLite index in batches.
func (m *Manager) RebuildIndexFromDisk() (*RebuildResult, error) {
	m.indexMu.Lock()
	defer m.indexMu.Unlock()
	start := time.Now()
	m.mu.Lock()
	recDir, segMin := m.recordingDir, m.segmentMin
	m.indexedFiles = map[string]indexedFileState{}
	m.mu.Unlock()
	var res *RebuildResult
	err := m.store.ReconcileSegments(func() error {
		var err error
		res, err = m.scanDirectoryTree(recDir, recDir, segMin, false)
		if err != nil {
			return err
		}
		if res.IndexedSegments == 0 {
			return fmt.Errorf("no recordings found under %s; keeping the existing index", recDir)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if recDir != m.recordingDir || segMin != m.segmentMin {
			return fmt.Errorf("storage settings changed during rebuild")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	res.DurationMs = time.Since(start).Milliseconds()
	return res, nil
}

func (m *Manager) freeSpacePct(dir string) (float64, bool) {
	if m.diskStat == nil {
		return 100, false
	}
	freeB, totalB, err := m.diskStat(dir)
	if err != nil || totalB == 0 {
		return 100, false
	}
	return float64(freeB) / float64(totalB) * 100.0, true
}

// PruneRetention enforces age retention, disk freeSpaceReservePct FIFO, thumbnail/event pruning,
// and emergency same-day closed-segment cleanup - strictly NEVER touching <RecordingDir>/saved/.
func (m *Manager) PruneRetention() (int, error) {
	m.mu.Lock()
	recDir, retDays, reservePct := m.recordingDir, m.retentionDay, m.reservePct
	m.mu.Unlock()
	if recDir == "" || filepath.Clean(recDir) == "/" {
		return 0, fmt.Errorf("unsafe recording directory %q", recDir)
	}
	if retDays <= 0 {
		retDays = 30
	}
	now := time.Now()
	cutoffTime := now.AddDate(0, 0, -retDays)
	cutoffDate, todayISO := cutoffTime.Format("2006-01-02"), now.Format("2006-01-02")

	years, err := os.ReadDir(recDir)
	if err != nil {
		return 0, err
	}
	type dateFolder struct{ dateISO, path string }
	var folders []dateFolder
	for _, y := range years {
		if !y.IsDir() || y.Name() == "saved" || !reYear.MatchString(y.Name()) {
			continue
		}
		yPath := filepath.Join(recDir, y.Name())
		months, _ := os.ReadDir(yPath)
		for _, mo := range months {
			if !mo.IsDir() || !reTwo.MatchString(mo.Name()) {
				continue
			}
			mPath := filepath.Join(yPath, mo.Name())
			days, _ := os.ReadDir(mPath)
			for _, dy := range days {
				if dy.IsDir() && reTwo.MatchString(dy.Name()) {
					folders = append(folders, dateFolder{fmt.Sprintf("%s-%s-%s", y.Name(), mo.Name(), dy.Name()), filepath.Join(mPath, dy.Name())})
				}
			}
		}
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].dateISO < folders[j].dateISO })

	removed := 0
	for _, f := range folders {
		if f.dateISO >= todayISO {
			break
		}
		if f.dateISO >= cutoffDate {
			if pct, ok := m.freeSpacePct(recDir); reservePct <= 0 || !ok || pct >= float64(reservePct) {
				break
			}
		}
		if n := countMP4s(f.path); os.RemoveAll(f.path) == nil {
			removed += n
			m.evictIndexed(f.path, nil)
			if m.store != nil {
				if _, err := m.store.DeleteSegmentDirectory(f.dateISO, f.path); err != nil {
					return removed, err
				}
			}
		}
	}
	if reservePct > 0 {
		critPct := min(3.0, float64(reservePct)/2.0)
		if pct, ok := m.freeSpacePct(recDir); ok && pct < critPct {
			removed += m.pruneEmergencyToday(recDir, todayISO, critPct)
		}
	}

	// Clean empty YYYY/MM parent dirs (never saved/).
	for _, y := range years {
		if !y.IsDir() || y.Name() == "saved" || !reYear.MatchString(y.Name()) {
			continue
		}
		yPath := filepath.Join(recDir, y.Name())
		months, _ := os.ReadDir(yPath)
		for _, mo := range months {
			if mo.IsDir() && reTwo.MatchString(mo.Name()) {
				mPath := filepath.Join(yPath, mo.Name())
				if ent, _ := os.ReadDir(mPath); len(ent) == 0 {
					_ = os.Remove(mPath)
				}
			}
		}
		if ent, _ := os.ReadDir(yPath); len(ent) == 0 {
			_ = os.Remove(yPath)
		}
	}
	m.pruneThumbnailsAndEvents(cutoffDate, cutoffTime)
	m.lastPruneRemoved.Store(int64(removed))
	return removed, nil
}

func (m *Manager) pruneEmergencyToday(recDir, todayISO string, targetFreePct float64) int {
	p := strings.Split(todayISO, "-")
	if len(p) != 3 {
		return 0
	}
	type segFile struct {
		path string
		mod  time.Time
	}
	var closed []segFile
	_ = filepath.WalkDir(filepath.Join(recDir, p[0], p[1], p[2]), func(fp string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".mp4") {
			if st, sErr := d.Info(); sErr == nil && time.Since(st.ModTime()) > 15*time.Minute {
				closed = append(closed, segFile{fp, st.ModTime()})
			}
		}
		return nil
	})
	sort.Slice(closed, func(i, j int) bool { return closed[i].mod.Before(closed[j].mod) })
	var removed []string
	for _, sf := range closed {
		if pct, ok := m.freeSpacePct(recDir); !ok || pct >= targetFreePct {
			break
		}
		if os.Remove(sf.path) == nil {
			removed = append(removed, sf.path)
		}
	}
	if len(removed) > 0 {
		m.evictIndexed("", removed)
		if m.store != nil {
			for i := 0; i < len(removed); i += 256 {
				if _, err := m.store.DeleteSegmentPaths(removed[i:min(i+256, len(removed))]); err != nil {
					log.Printf("[recorder] removing pruned segments from index: %v", err)
					break
				}
			}
		}
	}
	return len(removed)
}

func (m *Manager) pruneThumbnailsAndEvents(cutoffDate string, cutoffTime time.Time) {
	var tPruned int64
	if m.cfg.ThumbsDir != "" {
		// Also sweeps any legacy YYYY-MM-DD hover thumbnail directories from <=v1.13.
		if entries, err := os.ReadDir(m.cfg.ThumbsDir); err == nil {
			for _, e := range entries {
				if e.IsDir() && reDateISO.MatchString(e.Name()) && e.Name() < cutoffDate && os.RemoveAll(filepath.Join(m.cfg.ThumbsDir, e.Name())) == nil {
					tPruned++
				}
			}
		}
		evDir := filepath.Join(m.cfg.ThumbsDir, "events")
		if entries, err := os.ReadDir(evDir); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".jpg") {
					if st, err := e.Info(); err == nil && st.ModTime().Before(cutoffTime) && os.Remove(filepath.Join(evDir, e.Name())) == nil {
						tPruned++
					}
				}
			}
		}
	}
	if tPruned > 0 {
		m.thumbsPruned.Add(tPruned)
	}
	if m.store != nil {
		_, _ = m.store.PruneOldEvents(cutoffTime.UnixMilli())
	}
}

func (m *Manager) evictIndexed(dir string, paths []string) {
	// Run cache cleanup only after releasing both recorder locks.
	defer m.playback.Load().forget(dir, paths)
	// Drain prior commits and invalidate batches that still refer to removed files.
	m.indexWriteMu.Lock()
	defer m.indexWriteMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.indexEpoch++
	if dir != "" {
		prefix := filepath.Clean(dir) + string(os.PathSeparator)
		for k := range m.indexedFiles {
			if strings.HasPrefix(k, prefix) {
				delete(m.indexedFiles, k)
			}
		}
	}
	for _, path := range paths {
		delete(m.indexedFiles, path)
	}
	m.remuxMu.Lock()
	if dir != "" {
		prefix := filepath.Clean(dir) + string(os.PathSeparator)
		for k := range m.remuxFailed {
			if strings.HasPrefix(k, prefix) {
				delete(m.remuxFailed, k)
			}
		}
	}
	for _, path := range paths {
		delete(m.remuxFailed, path)
	}
	m.remuxMu.Unlock()
}

func countMP4s(root string) int {
	n := 0
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".mp4") {
			n++
		}
		return nil
	})
	return n
}
