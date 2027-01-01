package recorder

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"sauron-nvr/internal/config"
	"sauron-nvr/internal/db"
)

func newIndexTestManager(t testing.TB) *Manager {
	t.Helper()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "sauron.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return NewManager(&config.Config{RecordingDir: filepath.Join(dir, "recordings"), SegmentMinutes: 5}, store, nil)
}

func writeRecording(t testing.TB, m *Manager, cam string, start, mod time.Time, data []byte) string {
	t.Helper()
	p := filepath.Join(m.recordingDir, start.Format("2006/01/02"), cam, start.Format("15-04-05")+".mp4")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mod, mod); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLiveIndexWhileBackfillBlocked(t *testing.T) {
	m := newIndexTestManager(t)
	start := time.Date(2026, 12, 13, 23, 55, 0, 0, time.Local)
	frame := makeSyntheticMP4("hev1", true, false)
	var paths []string
	for _, cam := range []string{"a", "a/sub", "b", "b/sub"} {
		writeRecording(t, m, cam, start.Add(-5*time.Minute), start, frame)
		writeRecording(t, m, cam, start.Add(4*time.Minute), start.Add(4*time.Minute), frame)
		paths = append(paths, writeRecording(t, m, cam, start, start, frame))
	}
	m.indexMu.Lock()
	defer m.indexMu.Unlock()
	tips := m.indexLive(start, nil)
	days, err := m.store.ListRecordedDays()
	if err != nil || len(days) != 1 || days[0].SegmentCount != len(paths) {
		t.Fatalf("cold live poll read historical entries or missed active tiers: %+v, %v", days, err)
	}
	rows, err := m.store.SegmentsByPath(paths)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if s := rows[p]; s.EndMS != start.UnixMilli() || s.Codec != "hevc" {
			t.Fatalf("new file advertised future coverage or lost codec: %+v", s)
		}
	}
	next := start.Add(5 * time.Minute)
	grown := append(frame, makeMP4Box("mdat", []byte{42})...)
	writeRecording(t, m, "a", start, next, grown)
	newPath := writeRecording(t, m, "a", next, next.Add(2*time.Second), frame)
	tips = m.indexLive(next.Add(3*time.Second), tips)
	rows, err = m.store.SegmentsByPath([]string{paths[0], newPath})
	if err != nil || rows[paths[0]].EndMS != next.UnixMilli() || rows[newPath].EndMS != next.Add(2*time.Second).UnixMilli() {
		t.Fatalf("midnight handoff lost coverage: %+v, %v", rows, err)
	}
	rev := m.store.SegmentsRev()
	m.indexLive(next.Add(6*time.Second), tips)
	if rev != m.store.SegmentsRev() {
		t.Fatal("unchanged live files caused a write")
	}
}

func TestColdIndexReusesCatalogAndReprobesChangedFiles(t *testing.T) {
	m := newIndexTestManager(t)
	start := time.Now().AddDate(0, 0, -1).Truncate(5 * time.Minute)
	end := start.Add(5 * time.Minute)
	var paths []string
	data := makeSyntheticMP4("hvc1", true, false)
	for i := 0; i < 270; i++ {
		s := start.Add(-time.Duration(i) * 5 * time.Minute)
		paths = append(paths, writeRecording(t, m, "cam", s, s.Add(5*time.Minute), data))
	}
	if _, err := m.RebuildIndexFromDisk(); err != nil {
		t.Fatal(err)
	}
	// A distinct codec in the DB proves the restart didn't re-probe the
	// payload or rewrite even one unchanged row across multiple batches.
	row, err := m.store.SegmentsByPath(paths[:1])
	if err != nil {
		t.Fatal(err)
	}
	seg := row[paths[0]]
	seg.Codec = "h264"
	if err := m.store.UpsertSegment(seg); err != nil {
		t.Fatal(err)
	}
	rev := m.store.SegmentsRev()
	cold := NewManager(m.cfg, m.store, nil)
	result, err := cold.scanDirectoryTree(m.recordingDir, m.recordingDir, 5, true)
	if err != nil || result.IndexedSegments != 0 || result.ScannedFiles != len(paths) || m.store.SegmentsRev() != rev {
		t.Fatalf("restart rewrote closed recordings: %+v %v", result, err)
	}
	writeRecording(t, m, "cam", start, end.Add(-time.Minute), data)
	cold = NewManager(m.cfg, m.store, nil)
	result, err = cold.scanDirectoryTree(m.recordingDir, m.recordingDir, 5, true)
	if err != nil || result.IndexedSegments != 1 {
		t.Fatalf("changed end not indexed: %+v, %v", result, err)
	}
	row, err = m.store.SegmentsByPath(paths[:1])
	if err != nil || row[paths[0]].Codec != "hevc" || row[paths[0]].EndMS != end.Add(-time.Minute).UnixMilli() {
		t.Fatalf("stale catalog: %+v, %v", row, err)
	}
}

func TestStaleScanCannotRollBackLiveGrowth(t *testing.T) {
	for _, incremental := range []bool{true, false} {
		t.Run(fmt.Sprint("incremental=", incremental), func(t *testing.T) {
			m := newIndexTestManager(t)
			start := time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
			frame := makeSyntheticMP4("hev1", true, false)
			p := writeRecording(t, m, "cam", start, start.Add(time.Second), frame)
			latest := start.Add(12 * time.Second)
			scan := func() error {
				b := m.newIndexBatch(m.recordingDir, 5, incremental, start.Add(5*time.Second))
				if err := b.add(p, nil); err != nil {
					return err
				}
				writeRecording(t, m, "cam", start, latest, append(frame, 42))
				m.indexLive(latest, nil)
				return b.finish()
			}
			var err error
			if incremental {
				err = scan()
			} else {
				err = m.store.ReconcileSegments(scan)
			}
			if err != nil {
				t.Fatal(err)
			}
			rows, err := m.store.SegmentsByPath([]string{p})
			if err != nil || rows[p].EndMS != latest.UnixMilli() || rows[p].SizeBytes != int64(len(frame)+1) {
				t.Fatalf("backfill lost live update: %+v, %v", rows, err)
			}
		})
	}
}

func TestConcurrentLiveIndexAndRebuild(t *testing.T) {
	m := newIndexTestManager(t)
	now := time.Now().Truncate(5 * time.Minute).Add(10 * time.Second)
	frame := makeSyntheticMP4("avc1", true, false)
	p := writeRecording(t, m, "cam", now.Add(-10*time.Second), now, frame)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		var tips map[string]liveTip
		for i := 0; i < 20; i++ {
			tips = m.indexLive(now, tips)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			if _, err := m.RebuildIndexFromDisk(); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	wg.Wait()
	if rows, err := m.store.SegmentsByPath([]string{p}); err != nil || len(rows) != 1 {
		t.Fatalf("recording lost: %v %v", rows, err)
	}
}

func TestLiveRollFinalWriteAndClockOffset(t *testing.T) {
	m := newIndexTestManager(t)
	m.segmentMin = 60
	start := time.Date(2026, 12, 13, 12, 59, 57, 0, time.FixedZone("UTC+05:30", 19800))
	frame := makeSyntheticMP4("avc1", true, false)
	old := writeRecording(t, m, "cam", start, start.Add(time.Second), frame)
	tips := m.indexLive(start.Add(time.Second), nil)
	next := start.Add(3 * time.Second)
	writeRecording(t, m, "cam", start, next.Add(2*time.Second), append(frame, 42))
	fresh := writeRecording(t, m, "cam", next, next.Add(2*time.Second), frame)
	if err := os.Chtimes(filepath.Dir(fresh), next, next); err != nil {
		t.Fatal(err)
	}
	m.indexLive(next.Add(3*time.Second), tips)
	rows, err := m.store.SegmentsByPath([]string{old, fresh})
	if err != nil || rows[old].EndMS != next.UnixMilli() || rows[fresh].EndMS != next.Add(2*time.Second).UnixMilli() {
		t.Fatalf("hourly roll missed outgoing or incoming data: %+v, %v", rows, err)
	}
}

func TestEmergencyPurgeRejectsPendingIndex(t *testing.T) {
	m := newIndexTestManager(t)
	m.diskStat = func(string) (uint64, uint64, error) { return 1, 100, nil }
	start := time.Now().Add(-time.Hour).Truncate(5 * time.Minute)
	path := writeRecording(t, m, "cam", start, start.Add(time.Second), makeSyntheticMP4("avc1", true, false))
	if _, err := m.RebuildIndexFromDisk(); err != nil {
		t.Fatal(err)
	}
	stale := m.newIndexBatch(m.recordingDir, 5, false, time.Now())
	if err := stale.add(path, nil); err != nil {
		t.Fatal(err)
	}
	if n := m.pruneEmergencyToday(m.recordingDir, start.Format(time.DateOnly), 3); n != 1 {
		t.Fatalf("removed %d files, want 1", n)
	}
	if err := stale.commit(stale.pending); err == nil {
		t.Fatal("batch started before purge was committed")
	}
	if rows, err := m.store.SegmentsByPath([]string{path}); err != nil || len(rows) > 0 {
		t.Fatalf("purged segment remained on timeline: %+v, %v", rows, err)
	}
	if _, ok := m.indexedFiles[path]; ok {
		t.Fatal("purged path remains cached")
	}
}

func BenchmarkLiveIndex(b *testing.B) {
	m := newIndexTestManager(b)
	tomorrow := time.Now().AddDate(0, 0, 1)
	now := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 23, 58, 0, 0, time.Local)
	frame := makeSyntheticMP4("avc1", true, false)
	for i := 0; i < 12; i++ {
		for _, tier := range []string{"", "/sub"} {
			for j := 0; j < 288; j++ {
				start := now.Truncate(5 * time.Minute).Add(-5 * time.Minute * time.Duration(j))
				writeRecording(b, m, fmt.Sprintf("cam%02d%s", i, tier), start, start.Add(time.Minute), frame)
			}
		}
	}
	m.indexLive(now, nil)
	b.Run("cold-tips", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			NewManager(m.cfg, m.store, nil).indexLive(now, nil)
		}
	})
	b.Run("steady", func(b *testing.B) {
		tips := m.indexLive(now, nil)
		for i := 0; i < b.N; i++ {
			tips = m.indexLive(now, tips)
		}
	})
}
