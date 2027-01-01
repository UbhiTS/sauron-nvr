package recorder

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// One background reader, one bounded queue, and no retained recording handles.
type playbackWarmer struct {
	headerStore
	manager           *Manager
	ctx               context.Context
	stop              context.CancelFunc
	done              chan struct{}
	writes            chan playbackEntry
	requests          []warmRequest
	after             time.Time
	prepared, dropped atomic.Uint64
}

type warmRequest struct {
	path  string
	ready time.Time
}

// Start attaches optional persistent headers to the recorder. A missing or
// unsafe cache directory leaves ordinary in-memory playback available.
func (p *PlaybackIndex) Start(ctx context.Context, dataDir string, m *Manager) {
	if dataDir == "" || ctx.Err() != nil || (runtime.GOOS != "windows" && runtime.GOOS != "linux") {
		return
	}
	dir := filepath.Join(dataDir, "playback-headers-v1")
	if !privateDirectory(dir, true) {
		return
	}
	p.mu.Lock()
	if p.warmer != nil {
		p.mu.Unlock()
		return
	}
	child, stop := context.WithCancel(ctx)
	w := &playbackWarmer{manager: m, ctx: child, stop: stop, done: make(chan struct{}), writes: make(chan playbackEntry, 8), after: time.Now().Add(25 * time.Second)}
	w.dir = dir
	p.warmer = w
	p.mu.Unlock()
	if m != nil {
		m.playback.Store(p)
	}
	go p.warmLoop(w)
}

// Stop cancels background work and waits for the cache worker to exit.
// Cancelling the context passed to Start also stops the worker.
func (p *PlaybackIndex) Stop() {
	p.mu.Lock()
	w := p.warmer
	p.mu.Unlock()
	if w != nil {
		w.stop()
		<-w.done
	}
}

// Foreground pauses speculative file reads for the lifetime of a viewer's
// request. Call its return value when the foreground operation completes.
func (p *PlaybackIndex) Foreground() func() {
	p.mu.Lock()
	p.foreground++
	if p.cancelWarm != nil {
		p.cancelWarm()
	}
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		p.foreground--
		p.idleAfter = time.Now().Add(2 * time.Second)
		p.mu.Unlock()
	}
}

func (p *PlaybackIndex) busy() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.foreground > 0 || time.Now().Before(p.idleAfter)
}

func mainMovie(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".mp4") && !strings.EqualFold(filepath.Base(filepath.Dir(path)), "sub")
}

// Prewarm prepares the selected completed main recording inline. True means
// a supported header was ready or built. Missing, active, unsupported,
// cancelled and busy cases return false; no compatibility remux is started.
func (p *PlaybackIndex) Prewarm(ctx context.Context, resolvedPath string) bool {
	return p.prepare(ctx, resolvedPath, false)
}

func (p *PlaybackIndex) prepare(ctx context.Context, path string, passive bool) bool {
	if ctx.Err() != nil || !mainMovie(path) {
		return false
	}
	p.mu.Lock()
	if !passive && p.passiveDone != nil {
		// A selected recording takes precedence over automatic warming.
		done := p.passiveDone
		p.cancelWarm()
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-done:
		}
		p.mu.Lock()
	}
	w := p.warmer
	if w == nil || w.ctx.Err() != nil || p.foreground > 0 || p.cancelWarm != nil || (passive && time.Now().Before(p.idleAfter)) {
		p.mu.Unlock()
		return false
	}
	work, cancel := context.WithCancel(ctx)
	p.cancelWarm = cancel
	if passive {
		p.passiveDone = make(chan struct{})
	}
	p.mu.Unlock()
	unlink := context.AfterFunc(w.ctx, cancel)
	defer func() {
		unlink()
		cancel()
		p.mu.Lock()
		p.cancelWarm = nil
		if passive {
			close(p.passiveDone)
			p.passiveDone = nil
		}
		p.mu.Unlock()
	}()

	// Only local regular files below the configured recording root are eligible.
	if w.manager != nil {
		m := w.manager
		m.mu.Lock()
		dir := m.recordingDir
		m.mu.Unlock()
		dir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return false
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil || !mainMovie(path) {
			return false
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil || !filepath.IsLocal(rel) {
			return false
		}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || time.Since(info.ModTime()) < playbackSettle || work.Err() != nil {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(info, st) || time.Since(st.ModTime()) < playbackSettle {
		return false
	}
	view, err := p.open(work, f, st, 0, false, passive)
	if err != nil || view == nil || work.Err() != nil {
		return false
	}
	w.prepared.Add(1)
	if !passive {
		p.mu.Lock()
		w.requests = slices.DeleteFunc(w.requests, func(r warmRequest) bool { return r.path == path })
		p.mu.Unlock()
	}
	return true
}

// schedule never blocks recorder indexing on a cache read or a full queue.
func (p *PlaybackIndex) schedule(path string) {
	if p == nil || !mainMovie(path) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.warmer
	if w == nil || w.ctx.Err() != nil {
		return
	}
	for _, r := range w.requests {
		if r.path == path {
			return
		}
	}
	if len(w.requests) >= 256 {
		w.dropped.Add(1)
		return
	}
	w.requests = append(w.requests, warmRequest{path, time.Now().Add(playbackSettle + 3*time.Second)})
}

func (p *PlaybackIndex) forget(day string, paths []string) {
	if p == nil {
		return
	}
	removed := make(map[string]bool, len(paths))
	for _, path := range paths {
		removed[path] = true
	}
	p.mu.Lock()
	w := p.warmer
	invalid := func(path string) bool {
		return removed[path] || (day != "" && strings.HasPrefix(path, day+string(os.PathSeparator)))
	}
	if w != nil {
		w.requests = slices.DeleteFunc(w.requests, func(r warmRequest) bool { return invalid(r.path) })
	}
	for i := len(p.cached) - 1; i >= 0; i-- {
		e := p.cached[i]
		if invalid(e.path) {
			p.used -= cap(e.header)
			p.cached = slices.Delete(p.cached, i, i+1)
		}
	}
	p.mu.Unlock()
	if w == nil || w.ctx.Err() != nil || !privateDirectory(w.dir, false) {
		return
	}
	if day != "" {
		w.removeDay(day)
	}
	for _, path := range paths {
		file := w.file(path)
		if privateDirectory(filepath.Dir(file), false) {
			_ = os.Remove(file)
		}
	}
}

func (p *PlaybackIndex) warmLoop(w *playbackWarmer) {
	defer close(w.done)
	if w.manager != nil {
		defer w.manager.playback.CompareAndSwap(p, nil)
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-w.ctx.Done():
			return
		case e := <-w.writes:
			w.save(e)
		case now := <-tick.C:
			p.warmNext(w, now)
		}
	}
}

func (p *PlaybackIndex) warmNext(w *playbackWarmer, now time.Time) {
	p.mu.Lock()
	if now.Before(w.after) || len(w.requests) == 0 || now.Before(w.requests[0].ready) || p.foreground > 0 || p.cancelWarm != nil || now.Before(p.idleAfter) {
		p.mu.Unlock()
		return
	}
	req := w.requests[0]
	w.requests = w.requests[1:]
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(w.ctx, 10*time.Second)
	ok := p.prepare(ctx, req.path, true)
	cancel()
	if !ok && p.busy() {
		p.schedule(req.path)
	}
}

func headerIdentity(f *os.File, st os.FileInfo) [32]byte {
	dev, ino, change := playbackFileID(f, st)
	if ino == 0 {
		return [32]byte{}
	}
	return sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%d/%d/%s", dev, ino, change, st.Size(), st.ModTime().UnixNano(), f.Name())))
}

func (p *PlaybackIndex) Stats() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.warmer
	result := map[string]any{"memoryEntries": len(p.cached), "memoryBytes": p.used, "memoryHits": p.memoryHits, "builds": p.builds, "pending": len(p.pending), "foreground": p.foreground, "persistent": w != nil && w.ctx.Err() == nil}
	if w != nil {
		result["diskHits"], result["diskWrites"], result["diskErrors"], result["evictions"] = w.hits.Load(), w.writesCount.Load(), w.errors.Load(), w.evictions.Load()
		result["prewarmed"], result["dropped"], result["queued"], result["warming"] = w.prepared.Load(), w.dropped.Load(), len(w.requests), p.cancelWarm != nil
	}
	return result
}
