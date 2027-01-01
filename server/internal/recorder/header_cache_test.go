package recorder

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func openHeaderCache(t *testing.T, dir string, m *Manager) *PlaybackIndex {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("no stable file ID on this host")
	}
	p := new(PlaybackIndex)
	p.Start(context.Background(), dir, m)
	t.Cleanup(p.Stop)
	if p.warmer == nil {
		t.Fatal("cache did not start")
	}
	return p
}

func waitForHeader(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for cache")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func playTestMovie(t *testing.T, p *PlaybackIndex, path string) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	view, err := p.Open(context.Background(), f, info, 10, false)
	if err != nil || view == nil {
		t.Fatalf("no view: %v", err)
	}
	content, err := io.ReadAll(view)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestPersistentHeadersAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	m := newIndexTestManager(t)
	movie := append(testMovie(), testFragment(videoChunk())...)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	path := writeRecording(t, m, "cam", old, old, movie)
	first := openHeaderCache(t, dir, m)
	expected := playTestMovie(t, first, path)
	waitForHeader(t, func() bool { return first.warmer.writesCount.Load() == 1 })
	file := first.warmer.file(path)
	first.Stop()
	raw, err := os.ReadFile(file)
	if err != nil || len(raw) != 32+len(expected)-len(movie) || bytes.Contains(raw, movie) {
		t.Fatalf("expected just checksum and header, bytes=%d err=%v", len(raw), err)
	}
	second := openHeaderCache(t, dir, m)
	if !bytes.Equal(playTestMovie(t, second, path), expected) || second.warmer.hits.Load() != 1 || second.builds != 0 {
		t.Fatalf("cold restart did not use persisted header: %+v", second.Stats())
	}
	second.Stop()
	raw[len(raw)/2] ^= 0xff
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	repaired := openHeaderCache(t, dir, m)
	if !bytes.Equal(playTestMovie(t, repaired, path), expected) || repaired.builds != 1 {
		t.Fatal("corruption did not fall back to indexing")
	}
	waitForHeader(t, func() bool { return repaired.warmer.writesCount.Load() == 1 })
	// Replace the inode with one of identical size and timestamp but a new codec.
	replacement := bytes.Replace(movie, []byte("hev1"), []byte("avc1"), 1)
	newPath := writeRecording(t, m, "cam", old.Add(-time.Minute), old, replacement)
	if err := os.Rename(newPath, path); err != nil {
		t.Fatal(err)
	}
	got := playTestMovie(t, repaired, path)
	if !bytes.Contains(got[:len(got)-len(movie)], []byte("avc1")) || repaired.builds != 2 {
		t.Fatal("file replacement reused the stale RAM or disk header")
	}
	waitForHeader(t, func() bool { return repaired.warmer.writesCount.Load() == 2 })
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.evictIndexed("", []string{path})
	if _, err := os.Stat(file); !os.IsNotExist(err) || len(repaired.cached) != 0 {
		t.Fatalf("pruned entries survive in cache: %+v err=%v", repaired.Stats(), err)
	}
}

func TestPrewarmEligibilityAndPriority(t *testing.T) {
	m := newIndexTestManager(t)
	p := openHeaderCache(t, t.TempDir(), m)
	movie := append(testMovie(), testFragment(videoChunk())...)
	now := time.Now().Truncate(time.Second)
	old := now.Add(-5 * time.Minute)
	closed := writeRecording(t, m, "cam", old, old, movie)
	active := writeRecording(t, m, "cam", now, now, movie)
	sub := writeRecording(t, m, "cam/sub", old, old, movie)
	broken := writeRecording(t, m, "cam", old.Add(-time.Minute), old, []byte("invalid MP4"))
	other := writeRecording(t, newIndexTestManager(t), "cam", old, old, movie)
	for _, path := range []string{active, sub, broken, other, closed + "-missing.mp4"} {
		if p.Prewarm(context.Background(), path) {
			t.Fatalf("warmed ineligible path %q", path)
		}
	}
	playTestMovie(t, p, active)
	playTestMovie(t, p, sub)
	if p.warmer.writesCount.Load() != 0 || len(p.warmer.writes) > 0 {
		t.Fatal("stored a substream or growing recording")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if p.Prewarm(ctx, closed) {
		t.Fatal("warmed cancelled request")
	}

	// Occupy both foreground slots to test interruption without timing disk reads.
	p.slots <- struct{}{}
	p.slots <- struct{}{}
	done := make(chan bool, 1)
	go func() { done <- p.Prewarm(context.Background(), closed) }()
	waitForHeader(t, func() bool { return p.Stats()["warming"].(bool) })
	release := p.Foreground()
	select {
	case result := <-done:
		if result {
			t.Fatal("priority seek failed to cancel prewarm")
		}
	case <-time.After(time.Second):
		t.Fatal("prewarm did not yield to foreground")
	}
	if p.Prewarm(context.Background(), closed) {
		t.Fatal("background work started during foreground seek")
	}
	release()
	<-p.slots
	<-p.slots
	if !p.Prewarm(context.Background(), closed) {
		t.Fatal("inline prewarm unavailable at startup")
	}
	hits := p.memoryHits
	playTestMovie(t, p, closed)
	if p.memoryHits != hits+1 {
		t.Fatal("selected header was not kept in memory")
	}
	p.Stop()
	if p.Prewarm(context.Background(), closed) || m.playback.Load() != nil {
		t.Fatal("cache remained active after cancellation")
	}
}

func TestPrewarmBackfillAndRollover(t *testing.T) {
	m := newIndexTestManager(t)
	p := openHeaderCache(t, t.TempDir(), m)
	start := time.Date(2026, 10, 2, 12, 15, 0, 0, time.Local)
	movie := append(testMovie(), testFragment(videoChunk())...)
	for n := 0; n < 8; n++ {
		s := start.Add(-time.Duration(n) * 5 * time.Minute)
		for _, cam := range []string{"a", "a/sub", "b", "b/sub"} {
			writeRecording(t, m, cam, s, s.Add(5*time.Minute), movie)
		}
	}
	tips := m.indexLive(start.Add(2*time.Minute), nil)
	if n := p.Stats()["queued"].(int); n != 6 {
		t.Fatalf("expected only 15 minutes of closed main files, got %d", n)
	}
	for _, cam := range []string{"a", "a/sub", "b", "b/sub"} {
		s := start.Add(5 * time.Minute)
		writeRecording(t, m, cam, s, s.Add(time.Second), movie)
	}
	m.indexLive(start.Add(5*time.Minute+2*time.Second), tips)
	if n := p.Stats()["queued"].(int); n != 8 {
		t.Fatalf("missing outgoing main files, queued %d", n)
	}
	if p.Stats()["builds"].(uint64) != 0 {
		t.Fatal("warmed during startup grace period")
	}
	for i := 0; i < 400; i++ {
		p.schedule(fmt.Sprintf("cam/closed-%d.mp4", i))
	}
	if n := p.Stats()["queued"].(int); n > 256 {
		t.Fatalf("unbounded queue: %d", n)
	}
}

func TestAutomaticWarmAndDayPurge(t *testing.T) {
	m := newIndexTestManager(t)
	p := openHeaderCache(t, t.TempDir(), m)
	closed := time.Now().Add(-time.Minute)
	path := writeRecording(t, m, "cam", closed, closed, append(testMovie(), testFragment(videoChunk())...))
	p.schedule(path)
	p.schedule(path)
	p.warmNext(p.warmer, time.Now())
	if p.Stats()["queued"].(int) != 1 {
		t.Fatal("unexpected duplicate or early background work")
	}
	p.warmNext(p.warmer, time.Now().Add(time.Minute))
	waitForHeader(t, func() bool { return p.warmer.writesCount.Load() == 1 })
	if p.Stats()["memoryEntries"].(int) != 0 {
		t.Fatal("passive warming evicted foreground RAM entries")
	}
	playTestMovie(t, p, path)
	if p.warmer.hits.Load() != 1 {
		t.Fatal("automatic warm missed on first seek")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.evictIndexed(filepath.Dir(filepath.Dir(path)), nil)
	if _, err := os.Stat(p.warmer.file(path)); !os.IsNotExist(err) {
		t.Fatal("day purge left disk header")
	}
}

func TestSelectedPrewarmPreemptsAutomaticWork(t *testing.T) {
	m := newIndexTestManager(t)
	p := openHeaderCache(t, t.TempDir(), m)
	closed := time.Now().Add(-time.Minute)
	path := writeRecording(t, m, "cam", closed, closed, append(testMovie(), testFragment(videoChunk())...))
	p.mu.Lock()
	p.slots = make(chan struct{}, 1)
	p.pending = make(map[string]chan struct{})
	p.slots <- struct{}{}
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	bg, selected := make(chan bool, 1), make(chan bool, 1)
	go func() { bg <- p.prepare(ctx, path, true) }()
	waitForHeader(t, func() bool { return p.Stats()["pending"].(int) == 1 })
	go func() { selected <- p.Prewarm(ctx, path) }()
	select {
	case result := <-bg:
		if result {
			t.Fatal("passive warm unexpectedly finished")
		}
	case <-time.After(time.Second):
		t.Fatal("selected file did not preempt passive warm")
	}
	<-p.slots
	if !<-selected {
		t.Fatal("selected prewarm failed")
	}
}

func TestHeaderShardBoundAndUnsafeCacheDirectory(t *testing.T) {
	dir := t.TempDir()
	s := headerStore{dir: dir}
	for i := 0; i < shardEntries; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.idx", i)), make([]byte, shardBytes/shardEntries), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !s.makeRoom(dir, maxDiskHeader+32) || s.evictions.Load() != 17 {
		t.Fatalf("shard failed to make enough room, evictions=%d", s.evictions.Load())
	}
	ds := t.TempDir()
	dest := filepath.Join(ds, "playback-headers-v1")
	if err := os.Symlink(dir, dest); err != nil {
		if err := os.WriteFile(dest, []byte("unrelated"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var p PlaybackIndex
	p.Start(context.Background(), ds, nil)
	defer p.Stop()
	if p.Stats()["persistent"].(bool) {
		t.Fatal("unsafe cache path accepted")
	}
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(path, append(testMovie(), testFragment(videoChunk())...), 0600); err != nil {
		t.Fatal(err)
	}
	playTestMovie(t, &p, path)
}
