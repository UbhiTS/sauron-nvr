package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"sauron-nvr/internal/models"
)

func waitFrame[T any](t *testing.T, result <-chan T) T {
	t.Helper()
	select {
	case value := <-result:
		return value
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for frame work")
		var zero T
		return zero
	}
}

func requestFrame(s *Server, ctx context.Context) <-chan *frameCacheEntry {
	result := make(chan *frameCacheEntry, 1)
	go func() {
		frame, _ := s.recordedFrame(ctx, "key", "test.mp4", 5, 384)
		result <- frame
	}()
	return result
}

func waitForViewers(t *testing.T, c *frameLRU, n int) *frameFlight {
	t.Helper()
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); {
		c.mu.Lock()
		fl := c.flights["key"]
		ready := fl != nil && fl.waiters == n
		c.mu.Unlock()
		if ready {
			return fl
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("did not reach %d viewers", n)
	return nil
}

func TestFrameFirstViewerLeaves(t *testing.T) {
	s, _, _ := setupTestServer(t, &models.HardwareProfile{})
	var calls atomic.Int32
	release := make(chan struct{})
	s.frameCmd = func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		calls.Add(1)
		select {
		case <-release:
			return make([]byte, 64), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := requestFrame(s, ctx)
	waitForViewers(t, s.frameCache, 1)
	second := requestFrame(s, context.Background())
	waitForViewers(t, s.frameCache, 2)
	cancel()
	if waitFrame(t, first) != nil {
		t.Fatal("cancelled viewer received a frame")
	}
	close(release)
	frame := waitFrame(t, second)
	if frame == nil || waitFrame(t, requestFrame(s, context.Background())) != frame || calls.Load() != 1 {
		t.Fatal("remaining viewer and cache should share one extraction")
	}
}

func TestFrameLastViewerLeavesAndRejoins(t *testing.T) {
	s, _, _ := setupTestServer(t, &models.HardwareProfile{})
	var calls atomic.Int32
	started, stopped := make(chan struct{}, 2), make(chan struct{})
	oldRelease, newRelease := make(chan struct{}), make(chan struct{})
	s.frameCmd = func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		n := calls.Add(1)
		started <- struct{}{}
		if n == 1 {
			<-ctx.Done()
			close(stopped)
			<-oldRelease // Simulate a delayed process exit after cancellation.
		} else {
			<-newRelease
		}
		data := make([]byte, 64)
		data[0] = byte(n)
		return data, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := requestFrame(s, ctx)
	waitFrame(t, started)
	old := waitForViewers(t, s.frameCache, 1)
	cancel()
	waitFrame(t, first)
	waitFrame(t, stopped)
	next := requestFrame(s, context.Background())
	waitFrame(t, started)
	close(oldRelease)
	waitFrame(t, old.done)
	close(newRelease)
	frame := waitFrame(t, next)
	if frame == nil || frame.data[0] != 2 || waitFrame(t, requestFrame(s, context.Background())) != frame {
		t.Fatal("late result displaced its replacement")
	}
}

func TestFrameCancelWhileQueued(t *testing.T) {
	s, _, _ := setupTestServer(t, &models.HardwareProfile{})
	s.frameSem = make(chan struct{}) // No available extraction slots.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := requestFrame(s, ctx)
	fl := waitForViewers(t, s.frameCache, 1)
	cancel()
	waitFrame(t, request)
	waitFrame(t, fl.done)
	if stats := s.frameCache.stats(); stats["inFlight"] != 0 || stats["entries"] != 0 {
		t.Fatalf("orphaned queued extraction: %v", stats)
	}
}

func TestFrameSegmentReplacementAndByteLimit(t *testing.T) {
	s, h, _ := setupTestServer(t, &models.HardwareProfile{})
	s.frameCache = newFrameLRU(4, 80, time.Minute)
	var calls atomic.Int32
	s.frameCmd = func(context.Context, string, ...string) ([]byte, error) {
		size := 64
		if calls.Add(1) > 1 {
			size = 128
		}
		return make([]byte, size), nil
	}
	day := time.Date(2026, 12, 22, 0, 0, 0, 0, time.Local)
	for i, id := range []string{"original", "replacement"} {
		seg := models.Segment{ID: id, CameraID: "cam", DateISO: day.Format(time.DateOnly), Tier: "sub",
			FilePath: filepath.Join(s.cfg.RecordingDir, id+".mp4"), StartMS: day.UnixMilli(), EndMS: day.Add(time.Minute).UnixMilli()}
		if err := s.store.UpsertSegment(seg); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/recordings/frame?camera=cam&date=2026-12-22&sec=5", nil))
		if w.Code != http.StatusOK || w.Body.Len() != 64*(i+1) || w.Header().Get("X-Sauron-Frame-Cache") != "miss" {
			t.Fatalf("wrong frame for %s: %d, %d bytes", id, w.Code, w.Body.Len())
		}
		if _, err := s.store.DeleteSegmentsBeforeDate("2026-12-23"); err != nil {
			t.Fatal(err)
		}
	}
	if stats := s.frameCache.stats(); stats["bytes"] != int64(64) || stats["entries"] != 1 {
		t.Fatalf("oversized frame broke the cache limit: %v", stats)
	}
}
