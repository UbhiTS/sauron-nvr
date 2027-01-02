package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/recorder"
)

type frameCacheEntry struct {
	etag      string
	data      []byte
	createdAt time.Time
}

type frameFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	result  *frameCacheEntry
}

// frameLRU is an entry- and byte-bounded LRU cache with single-flight dedup for /api/v1/recordings/frame.
type frameLRU struct {
	mu           sync.Mutex
	lru          *camnet.ByteLRU[*frameCacheEntry]
	ttl          time.Duration
	flights      map[string]*frameFlight
	pending      map[string]chan struct{}
	prefetched   uint64
	hits, misses uint64
}

func newFrameLRU(maxSize, maxBytes int, ttl time.Duration) *frameLRU {
	return &frameLRU{lru: camnet.NewByteLRU[*frameCacheEntry](maxSize, int64(maxBytes)), ttl: ttl, flights: map[string]*frameFlight{}}
}

func (c *frameLRU) stats() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]any{
		"entries": c.lru.Len(), "maxSize": c.lru.MaxItems, "bytes": c.lru.CurBytes, "maxBytes": c.lru.MaxBytes,
		"inFlight": len(c.flights), "hits": c.hits, "misses": c.misses,
		"pendingPreviews": len(c.pending), "prefetched": c.prefetched,
	}
}

func writeJPEGFrame(w http.ResponseWriter, r *http.Request, data []byte, tier, cacheState, etag string, immutable bool) {
	w.Header().Set("X-Sauron-Segment-Tier", tier)
	w.Header().Set("X-Sauron-Frame-Cache", cacheState)
	if etag != "" {
		w.Header().Set("ETag", etag)
		if camnet.MatchETag(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	if immutable {
		w.Header().Set("Cache-Control", "private, max-age=300")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleRecordingFrame(w http.ResponseWriter, r *http.Request) {
	pq, ok := parsePlaybackQuery(w, r, "sub")
	if !ok {
		return
	}
	maxW := clampInt(queryInt(r, "w", 384), 120, 1920)

	dbStart := time.Now()
	seg, err := s.store.FindExactSegmentAtTier(pq.camID, pq.dateISO, pq.targetMS, 5000, pq.prefTier)
	addServerTiming(w, "db", time.Since(dbStart))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if seg == nil {
		writeErr(w, http.StatusNotFound, "no recording at requested timestamp")
		return
	}
	path, ok := s.containedMediaPath(seg.FilePath)
	if !ok {
		writeErr(w, http.StatusForbidden, "invalid segment path")
		return
	}
	start, end := int((seg.StartMS-pq.dayStartMS)/1000), int((seg.EndMS-pq.dayStartMS)/1000)
	offset := clampInt(pq.secVal-start, 0, max(0, end-start-1))
	key := fmt.Sprintf("%s|%d|%d|%d|%d", seg.ID, seg.StartMS, seg.SizeBytes, maxW, offset)
	waitStart := time.Now()
	frame, state := s.recordedFrame(r.Context(), key, path, offset, maxW)
	if r.Context().Err() != nil {
		return
	}
	addServerTiming(w, "ffmpeg", time.Since(waitStart))
	if frame == nil {
		writeErr(w, http.StatusNotFound, "frame unavailable at requested timestamp")
		return
	}
	writeJPEGFrame(w, r, frame.data, firstNonEmpty(seg.Tier, "main"), state, frame.etag, seg.EndMS < time.Now().Add(-15*time.Second).UnixMilli())
}

func (s *Server) recordedFrame(ctx context.Context, key, path string, offset, maxW int) (*frameCacheEntry, string) {
	c := s.frameCache
	c.mu.Lock()
	for c.pending[key] != nil {
		done := c.pending[key]
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ""
		case <-done:
			c.mu.Lock()
		}
	}
	if ctx.Err() != nil {
		c.mu.Unlock()
		return nil, ""
	}
	if ent, ok := c.lru.Get(key); ok {
		if time.Since(ent.createdAt) < c.ttl {
			c.hits++
			c.mu.Unlock()
			return ent, "hit"
		}
		c.lru.Delete(key)
	}
	fl, state := c.flights[key], "hit"
	if fl == nil {
		state = "miss"
		c.misses++
		base := s.rootCtx
		if base == nil {
			base = context.Background()
		}
		work, cancel := context.WithTimeout(base, 8*time.Second)
		fl = &frameFlight{done: make(chan struct{}), cancel: cancel}
		c.flights[key] = fl
		finish := func(data []byte) {
			c.mu.Lock()
			defer c.mu.Unlock()
			defer close(fl.done)
			if c.flights[key] != fl {
				return // A later request can replace a cancelled extraction.
			}
			delete(c.flights, key)
			if work.Err() == nil {
				fl.result = c.store(key, data)
			}
		}
		go func() {
			defer cancel()
			burst := &frameBurst{key: key, publish: finish}
			data, err := s.extractRecordedFrame(work, path, offset, maxW, burst)
			if burst.publish != nil {
				if err != nil {
					data = nil
				}
				finish(data)
			}
		}()
	} else {
		c.hits++
	}
	fl.waiters++
	c.mu.Unlock()
	select {
	case <-fl.done:
		return fl.result, state
	case <-ctx.Done():
		c.mu.Lock()
		fl.waiters--
		if fl.waiters == 0 && c.flights[key] == fl {
			delete(c.flights, key)
			fl.cancel()
		}
		c.mu.Unlock()
		return nil, ""
	}
}

// Caller holds c.mu. Speculative frames share the normal byte and entry limits.
func (c *frameLRU) store(key string, data []byte) *frameCacheEntry {
	if len(data) < 64 {
		return nil
	}
	etag := camnet.WeakETag("f-", len(data), []byte(key), data[:min(len(data), 1024)])
	ent := &frameCacheEntry{etag: etag, data: data, createdAt: time.Now()}
	if size := int64(cap(data)); c.lru.MaxBytes <= 0 || size <= c.lru.MaxBytes {
		c.lru.Put(key, ent, size)
	}
	return ent
}

func (s *Server) extractRecordedFrame(ctx context.Context, segPath string, offsetSec, maxW int, burst *frameBurst) ([]byte, error) {
	select {
	case s.frameSem <- struct{}{}:
		defer func() { <-s.frameSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer s.playback.Foreground()()
	if offsetSec > 0 && s.frameCmd == nil && ctx.Err() == nil {
		if frame := s.indexedFrame(ctx, segPath, offsetSec, maxW, burst); len(frame) >= 64 {
			return frame, nil
		}
	}
	data, err := s.decodeFrame(ctx, segPath, nil, offsetSec, maxW)
	if err == nil && len(data) >= 64 {
		return data, nil
	}
	if s.rec != nil && ctx.Err() == nil {
		if p, _, rErr := s.rec.EnsurePlayableMP4(ctx, segPath); rErr == nil && p != "" && p != segPath {
			return s.decodeFrame(ctx, p, nil, offsetSec, maxW)
		}
	}
	return data, err
}

func (s *Server) indexedFrame(ctx context.Context, path string, offsetSec, maxW int, burst *frameBurst) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	var step int
	var next string
	if burst != nil && maxW <= 480 && len(s.frameSem) < cap(s.frameSem) {
		step, next = s.frameCache.predict(burst.key, offsetSec)
	}
	input := recorder.FramePair(f, st.Size(), offsetSec, step)
	if input == nil {
		return nil
	}
	if input.Next > 0 && s.frameCache.reserve(next) {
		first, second := s.decodePair(ctx, input, maxW, burst)
		s.frameCache.release(ctx, next, second)
		if first != nil || ctx.Err() != nil {
			return first
		}
		// Retry with the regular indexed decoder if multipart output failed.
		input = recorder.FrameFragment(f, st.Size(), offsetSec)
		if input == nil {
			return nil
		}
	}
	data, err := s.decodeFrame(ctx, "", input, offsetSec, maxW)
	if err != nil {
		return nil
	}
	return data
}

func previewArgs(path string, input *recorder.FrameInput, offsetSec, maxW int, pair bool) []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-threads", "1"}
	if pair {
		args = append(args, "-xerror")
	}
	filter := fmt.Sprintf("scale='min(%d,iw)':-2", maxW)
	if input != nil {
		args = append(args, "-f", "mp4", "-probesize", "32768", "-analyzeduration", "1", "-i", "pipe:0")
		if pair {
			filter = fmt.Sprintf("select='eq(n,%d)+eq(n,%d)',", input.Sample, input.Next) + filter
			return append(args, "-an", "-sn", "-dn", "-frames:v", "2", "-vf", filter, "-fps_mode", "passthrough",
				"-threads:v", "1", "-q:v", "6", "-f", "mpjpeg", "-vcodec", "mjpeg", "-flush_packets", "1", "pipe:1")
		}
		filter = fmt.Sprintf("select='eq(n,%d)',", input.Sample) + filter
	} else {
		args = append(args, "-noaccurate_seek", "-ss", strconv.Itoa(offsetSec), "-i", path)
	}
	return append(args,
		"-an", "-sn", "-dn", "-frames:v", "1", "-vf", filter,
		"-q:v", "6", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1")
}

func (s *Server) decodeFrame(ctx context.Context, path string, input *recorder.FrameInput, offsetSec, maxW int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := previewArgs(path, input, offsetSec, maxW, false)
	if s.frameCmd != nil {
		return s.frameCmd(ctx, s.cfg.FFmpegBin, args...)
	}
	cmd := exec.CommandContext(ctx, s.ffmpegBinary(), args...)
	if input != nil {
		cmd.Stdin = input
	}
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	data, rErr := io.ReadAll(io.LimitReader(stdout, 4<<20))
	wErr := cmd.Wait()
	if rErr != nil {
		return nil, rErr
	}
	if wErr != nil {
		return nil, wErr
	}
	return data, nil
}

func queryInt(r *http.Request, key string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get(key))); err == nil {
		return n
	}
	return def
}

func clampInt(v, lo, hi int) int {
	return max(lo, min(hi, v))
}
