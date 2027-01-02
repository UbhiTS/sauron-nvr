package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"sauron-nvr/internal/models"
)

func TestNextMainPath(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "segments.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	midnight := time.Date(2026, 12, 27, 0, 0, 0, 0, time.Local)
	for _, r := range []struct {
		id, cam, tier string
		start, end    int
	}{
		{"before", "cam", "main", -300, 0},
		{"other", "cam2", "main", 0, 300},
		{"low", "cam", "sub", 0, 300},
		{"after", "cam", "main", 1, 300},
		{"late", "cam", "main", 320, 620},
	} {
		start := midnight.Add(time.Duration(r.start) * time.Second)
		if err := s.UpsertSegment(models.Segment{ID: r.id, CameraID: r.cam, DateISO: start.Format(time.DateOnly),
			Tier: r.tier, FilePath: r.id + ".mp4", StartMS: start.UnixMilli(), EndMS: midnight.UnixMilli() + int64(r.end)*1000}); err != nil {
			t.Fatal(err)
		}
	}
	for offset, want := range map[int]string{-5: "after.mp4", -501: "", 0: "", 299: "", 315: "", 619: ""} {
		got, err := s.NextMainPath(context.Background(), "cam", midnight.UnixMilli()+int64(offset)*1000)
		if err != nil || got != want {
			t.Fatalf("offset %d got %q, %v, want %q", offset, got, err, want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.NextMainPath(ctx, "cam", midnight.UnixMilli()-5000); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request returned %v", err)
	}
}

func TestReconcileLegacySegments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`CREATE TABLE segments (
		id TEXT PRIMARY KEY, camera_id TEXT, date_iso TEXT, start_ms INTEGER, end_ms INTEGER,
		file_path TEXT UNIQUE, size_bytes INTEGER, codec TEXT, tier TEXT);
		INSERT INTO segments VALUES ('existing','cam','2026-12-22',0,300,'existing.mp4',100,'h264','main')`)
	_ = legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	original, err := s.FindSegmentAtTier("cam", "2026-12-22", 100, "main")
	if err != nil || original == nil || original.ID != "existing" {
		t.Fatalf("legacy row lost in migration: %+v, %v", original, err)
	}
	// Commit a batch before a simulated walk failure. The prior index must survive.
	stale := make([]models.Segment, 600)
	for i := range stale {
		id := strconv.Itoa(i)
		stale[i] = models.Segment{ID: id, CameraID: "cam", DateISO: original.DateISO, FilePath: id + ".mp4"}
	}
	failure := errors.New("walk interrupted")
	err = s.ReconcileSegments(func() error {
		if err := s.UpsertSegmentsBatch(stale); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("unexpected scan failure: %v", err)
	}
	if days, err := s.ListRecordedDays(); err != nil || len(days) != 1 || days[0].SegmentCount != 601 {
		t.Fatalf("failed scan cleared rows: %+v %v", days, err)
	}
	// Concurrent writes survive multiple prune pages, while overlapping scans are rejected.
	err = s.ReconcileSegments(func() error {
		if err := s.ReconcileSegments(func() error { return nil }); err == nil {
			return errors.New("overlapping scan accepted")
		}
		writer := make(chan error, 1)
		go func() { writer <- s.UpsertSegment(*original) }()
		if err := s.UpsertSegmentsBatch(stale[350:351]); err != nil {
			return err
		}
		return <-writer
	})
	if err != nil {
		t.Fatal(err)
	}
	if days, err := s.ListRecordedDays(); err != nil || len(days) != 1 || days[0].SegmentCount != 2 {
		t.Fatalf("unexpected rows after reconciliation: %+v %v", days, err)
	}
	if kept, err := s.FindExactSegmentAtTier("cam", original.DateISO, 100, 0, "main"); err != nil || kept == nil || kept.ID != original.ID {
		t.Fatalf("concurrent write was lost: %+v %v", kept, err)
	}
}

func TestDeleteSegmentDirectoryScopedToRemovedPaths(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const date = "2026-12-22"
	root := filepath.Join("rec_1", "2026", "12", "22")
	segments := make([]models.Segment, 300)
	for i := range segments {
		id := strconv.Itoa(i)
		segments[i] = models.Segment{ID: id, CameraID: "cam", DateISO: date, FilePath: filepath.Join(root, "cam", id+".mp4")}
	}
	other := filepath.Join(root+"-other", "cam", "0.mp4")
	segments[0].FilePath = other
	if err := s.UpsertSegmentsBatch(segments); err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeleteSegmentDirectory(date, root); err != nil || n != 299 {
		t.Fatalf("removed %d rows: %v", n, err)
	}
	if rows, err := s.SegmentsByPath([]string{other}); err != nil || rows[other].ID != "0" {
		t.Fatalf("unrelated path lost: %+v %v", rows, err)
	}
}

func TestStoreWALAndCRUD(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sauron.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	jm, err := st.JournalMode()
	if err != nil {
		t.Fatalf("JournalMode failed: %v", err)
	}
	if strings.ToLower(jm) != "wal" {
		t.Fatalf("expected WAL journal_mode, got %q", jm)
	}

	// Settings round-trip
	wantCfg := models.StorageSettings{
		RecordingDirectory:      "/data/recordings",
		ExportDirectory:         "/data/saved",
		SegmentMinutes:          5,
		RetentionDaysContinuous: 14,
		FreeSpaceReservePct:     12,
	}
	if err := st.SetSetting("storage", wantCfg); err != nil {
		t.Fatalf("SetSetting failed: %v", err)
	}
	var gotCfg models.StorageSettings
	ok, err := st.GetSetting("storage", &gotCfg)
	if err != nil || !ok {
		t.Fatalf("GetSetting failed: ok=%v err=%v", ok, err)
	}
	if gotCfg.RecordingDirectory != wantCfg.RecordingDirectory || gotCfg.RetentionDaysContinuous != 14 {
		t.Fatalf("settings mismatch: %+v", gotCfg)
	}

	// Camera CRUD + recording
	cam := &models.Camera{
		ID:       "driveway",
		Name:     "Driveway",
		Location: "Front Exterior",
		MainURL:  "rtsp://192.168.1.50:554/main",
		SubURL:   "rtsp://192.168.1.50:554/sub",
		Brand:    "Reolink",
		Model:    "RLC-810A",
		IP:       "192.168.1.50",
		Capabilities: models.CameraCapabilities{
			OnvifMotion:         true,
			OnvifEncoderControl: true,
		},
		Recording: models.DefaultCameraRecording(true, models.CameraCapabilities{OnvifMotion: true}),
	}
	if err := st.UpsertCamera(cam); err != nil {
		t.Fatalf("UpsertCamera failed: %v", err)
	}
	gotCam, err := st.GetCamera("driveway")
	if err != nil || gotCam == nil {
		t.Fatalf("GetCamera failed: %v", err)
	}

	// Segments + timeline lookup
	day := time.Date(2026, 12, 22, 10, 0, 0, 0, time.Local)
	seg := models.Segment{
		ID:        "seg-1",
		CameraID:  "driveway",
		DateISO:   "2026-12-22",
		StartMS:   day.UnixMilli(),
		EndMS:     day.Add(5 * time.Minute).UnixMilli(),
		FilePath:  "/data/recordings/2026/12/22/driveway/10-00-00.mp4",
		SizeBytes: 123456,
		Codec:     "h264",
		Tier:      "main",
	}
	if err := st.UpsertSegment(seg); err != nil {
		t.Fatalf("UpsertSegment failed: %v", err)
	}
	foundSeg, err := st.FindSegmentAtTier("driveway", "2026-12-22", day.Add(2*time.Minute).UnixMilli(), "")
	if err != nil || foundSeg == nil || foundSeg.ID != "seg-1" {
		t.Fatalf("FindSegmentAt failed: seg=%+v err=%v", foundSeg, err)
	}

	// People + Events + search
	if err := st.UpsertPerson(&models.Person{ID: "p-alex", Name: "Alex Mercer", Role: "Homeowner", Muted: true}); err != nil {
		t.Fatalf("UpsertPerson failed: %v", err)
	}
	if err := st.InsertEvent(&models.Event{
		ID:          "evt-1",
		CameraID:    "driveway",
		DateISO:     "2026-12-22",
		StartMS:     day.Add(1 * time.Minute).UnixMilli(),
		EndMS:       day.Add(2 * time.Minute).UnixMilli(),
		DurationSec: 60,
		Category:    "vehicle",
		Title:       "SUV Arrived",
		Summary:     "Electric SUV pulled into driveway",
		Confidence:  0.97,
		PersonID:    "p-alex",
		Tags:        []string{"vehicle", "suv"},
		Unreviewed:  true,
	}); err != nil {
		t.Fatalf("InsertEvent failed: %v", err)
	}

	evts, err := st.ListEvents(context.Background(), EventFilter{Query: "electric suv"})
	if err != nil || len(evts) != 1 || evts[0].PersonName != "Alex Mercer" {
		t.Fatalf("ListEvents search failed: %+v err=%v", evts, err)
	}

	days, err := st.ListRecordedDays()
	if err != nil || len(days) != 1 || days[0].SegmentCount != 1 || days[0].EventCount != 1 {
		t.Fatalf("ListRecordedDays failed: %+v err=%v", days, err)
	}

	if qc, err := st.QuickCheck(); err != nil || qc != "ok" {
		t.Fatalf("QuickCheck failed: qc=%q err=%v", qc, err)
	}

	// Verify startup migration auto-repairs legacy XML-escaped &amp; URLs in SQLite
	_, err = st.db.Exec(`UPDATE cameras SET main_url = 'rtsp://192.168.50.10:554/cam/realmonitor?channel=1&amp;subtype=0', sub_url = 'rtsp://192.168.50.10:554/cam/realmonitor?channel=1&amp;subtype=1' WHERE id = 'driveway'`)
	if err != nil {
		t.Fatalf("inject &amp; failed: %v", err)
	}
	_ = st.Close()
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("re-open failed: %v", err)
	}
	defer st2.Close()
	repaired, err := st2.GetCamera("driveway")
	if err != nil || repaired == nil {
		t.Fatalf("GetCamera after reopen failed: %v", err)
	}
	if strings.Contains(repaired.MainURL, "&amp;") || strings.Contains(repaired.SubURL, "&amp;") {
		t.Fatalf("expected startup migration to repair &amp;, got main=%q sub=%q", repaired.MainURL, repaired.SubURL)
	}
	if !strings.Contains(repaired.MainURL, "channel=1&subtype=0") {
		t.Fatalf("unexpected repaired URL: %q", repaired.MainURL)
	}
}

func TestRecentSubSegmentsCrossMidnight(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 23, 0, 10, 0, 0, time.Local)
	for _, sample := range []struct {
		tier string
		age  time.Duration
	}{
		{"main", time.Minute}, {"sub", 2 * time.Minute}, {"sub", 15 * time.Minute}, {"sub", time.Hour},
	} {
		ts := now.Add(-sample.age)
		id := ts.Format(time.TimeOnly)
		if err := st.UpsertSegment(models.Segment{ID: id, CameraID: "cam", DateISO: ts.Format(time.DateOnly),
			StartMS: ts.UnixMilli(), EndMS: ts.Add(time.Minute).UnixMilli(), Tier: sample.tier, FilePath: id}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.RecentSubSegments(context.Background(), now.Add(-30*time.Minute), now)
	if err != nil || len(got) != 2 || got[0].ID != "00:08:00" || got[1].ID != "23:55:00" {
		t.Fatalf("unexpected finalization candidates: %+v %v", got, err)
	}
}

func TestSplitPoolBatchUpsertPruneAndPeopleAgg(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "batch.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	diag := st.Diagnostics()
	if split, _ := diag["splitPool"].(bool); !split {
		t.Fatalf("expected file-backed DB to enable split reader/writer pools, got %+v", diag)
	}

	_ = st.UpsertCamera(&models.Camera{ID: "cam1", Name: "Front Door", MainURL: "rtsp://192.168.1.50/main"})
	if st.CountCameras() != 1 {
		t.Fatalf("expected cached CountCameras=1, got %d", st.CountCameras())
	}

	base := time.Date(2026, 12, 23, 8, 0, 0, 0, time.Local)
	batch := make([]models.Segment, 0, 10)
	for i := 0; i < 10; i++ {
		s := base.Add(time.Duration(i*5) * time.Minute)
		batch = append(batch, models.Segment{
			ID:        "bseg-" + string(rune('a'+i)),
			CameraID:  "cam1",
			DateISO:   "2026-12-23",
			StartMS:   s.UnixMilli(),
			EndMS:     s.Add(5 * time.Minute).UnixMilli(),
			FilePath:  filepath.Join(dir, "seg-"+string(rune('a'+i))+".mp4"),
			SizeBytes: 1000,
			Codec:     "hevc",
			Tier:      "main",
		})
	}
	if err := st.UpsertSegmentsBatch(batch); err != nil {
		t.Fatalf("UpsertSegmentsBatch failed: %v", err)
	}
	gotSegs, err := st.ListOverlappingSegments("cam1", base.UnixMilli(), base.Add(time.Hour).UnixMilli())
	if err != nil || len(gotSegs) != 10 {
		t.Fatalf("expected 10 batched segments, got %d err=%v", len(gotSegs), err)
	}
	var tlSegs []models.Segment
	err = st.WalkTimelineSegments(context.Background(), "2026-12-23", []string{"cam1"}, false, func(seg models.Segment) {
		tlSegs = append(tlSegs, seg)
	})
	if err != nil || len(tlSegs) != 10 || tlSegs[0].Codec != "hevc" || tlSegs[0].ID != batch[0].ID || tlSegs[0].SizeBytes != 1000 {
		t.Fatalf("unexpected timeline segments: %+v err=%v", tlSegs, err)
	}

	// Verify daysRev stability: repeat upserts for existing date bump SegmentsRev ONLY (zero daysRev storm!),
	// while inserting a brand-new date DOES bump daysRev!
	_, _, dRev1 := st.Revisions()
	sRev1 := st.SegmentsRev()
	if err := st.UpsertSegment(models.Segment{ID: "bseg-extra", CameraID: "cam1", DateISO: "2026-12-23", StartMS: base.Add(time.Hour).UnixMilli(), EndMS: base.Add(65 * time.Minute).UnixMilli(), FilePath: filepath.Join(dir, "seg-extra.mp4"), SizeBytes: 2000, Codec: "hevc", Tier: "main"}); err != nil {
		t.Fatalf("same-day upsert failed: %v", err)
	}
	_, _, dRev2 := st.Revisions()
	if dRev2 != dRev1 || st.SegmentsRev() <= sRev1 {
		t.Fatalf("expected same-day upsert to keep daysRev=%d (got %d) and bump segmentsRev (%d -> %d)", dRev1, dRev2, sRev1, st.SegmentsRev())
	}
	if err := st.UpsertSegment(models.Segment{ID: "bseg-newday", CameraID: "cam1", DateISO: "2026-12-24", StartMS: base.Add(24 * time.Hour).UnixMilli(), EndMS: base.Add(24*time.Hour + 5*time.Minute).UnixMilli(), FilePath: filepath.Join(dir, "seg-newday.mp4"), SizeBytes: 2000, Codec: "hevc", Tier: "main"}); err != nil {
		t.Fatalf("new-day upsert failed: %v", err)
	}
	_, _, dRev3 := st.Revisions()
	if dRev3 <= dRev2 {
		t.Fatalf("expected brand-new date to bump daysRev (%d -> %d)", dRev2, dRev3)
	}

	// Bulk people aggregation & PruneOldEvents preserving bookmarked events
	_ = st.UpsertPerson(&models.Person{ID: "p1", Name: "Maya Chen", Role: "Household"})
	_ = st.InsertEvent(&models.Event{ID: "e-old", CameraID: "cam1", DateISO: "2026-10-01", StartMS: base.Add(-60 * 24 * time.Hour).UnixMilli(), EndMS: base.Add(-60*24*time.Hour + time.Minute).UnixMilli(), Title: "Old Motion", PersonID: "p1"})
	_ = st.InsertEvent(&models.Event{ID: "e-book", CameraID: "cam1", DateISO: "2026-10-01", StartMS: base.Add(-60 * 24 * time.Hour).UnixMilli(), EndMS: base.Add(-60*24*time.Hour + time.Minute).UnixMilli(), Title: "Saved Clip", PersonID: "p1", Bookmarked: true})
	_ = st.InsertEvent(&models.Event{ID: "e-new", CameraID: "cam1", DateISO: "2026-12-23", StartMS: base.UnixMilli(), EndMS: base.Add(time.Minute).UnixMilli(), Title: "Recent", PersonID: "p1"})

	people, err := st.ListPeople()
	if err != nil || len(people) != 1 || people[0].SightingsCount != 3 || people[0].LastCameraName != "Front Door" || len(people[0].RecentEventIDs) != 3 {
		t.Fatalf("bulk ListPeople mismatch: %+v err=%v", people, err)
	}

	pruned, err := st.PruneOldEvents(base.Add(-30 * 24 * time.Hour).UnixMilli())
	if err != nil || pruned != 1 {
		t.Fatalf("expected 1 non-bookmarked old event pruned, got %d err=%v", pruned, err)
	}
	if ev, _ := st.GetEvent("e-book"); ev == nil {
		t.Fatalf("expected bookmarked old event preserved by PruneOldEvents")
	}
}

func TestRecordingDiskStatsBreakdownAndInvalidation(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().Truncate(time.Second)
	old := now.Add(-48 * time.Hour)
	segs := []models.Segment{
		{ID: "s1", CameraID: "cam1", DateISO: old.Format("2006-01-02"), StartMS: old.UnixMilli(), EndMS: old.Add(5 * time.Minute).UnixMilli(), FilePath: "/rec/c1-old-m.mp4", SizeBytes: 100_000_000, Tier: "main"},
		{ID: "s2", CameraID: "cam1", DateISO: now.Format("2006-01-02"), StartMS: now.Add(-10 * time.Minute).UnixMilli(), EndMS: now.Add(-5 * time.Minute).UnixMilli(), FilePath: "/rec/c1-new-m.mp4", SizeBytes: 250_000_000, Tier: "main"},
		{ID: "s3", CameraID: "cam1", DateISO: now.Format("2006-01-02"), StartMS: now.Add(-10 * time.Minute).UnixMilli(), EndMS: now.Add(-5 * time.Minute).UnixMilli(), FilePath: "/rec/c1-new-s.mp4", SizeBytes: 40_000_000, Tier: "sub"},
		{ID: "s4", CameraID: "cam2", DateISO: now.Format("2006-01-02"), StartMS: now.Add(-10 * time.Minute).UnixMilli(), EndMS: now.Add(-5 * time.Minute).UnixMilli(), FilePath: "/rec/c2-new-m.mp4", SizeBytes: 150_000_000, Tier: "main"},
	}
	if err := st.UpsertSegmentsBatch(segs); err != nil {
		t.Fatal(err)
	}
	_ = st.InsertEvent(&models.Event{ID: "ev1", CameraID: "cam1", DateISO: now.Format("2006-01-02"), StartMS: now.Add(-5 * time.Minute).UnixMilli(), EndMS: now.Add(-4 * time.Minute).UnixMilli(), Title: "Motion"})
	_ = st.InsertEvent(&models.Event{ID: "ev-old", CameraID: "cam1", DateISO: old.Format("2006-01-02"), StartMS: old.UnixMilli(), EndMS: old.Add(time.Minute).UnixMilli(), Title: "Old Motion"})
	got, err := st.RecordingDiskStats()
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalBytes != 540_000_000 || got.MainBytes != 500_000_000 || got.SubBytes != 40_000_000 || got.TotalSegments != 4 {
		t.Fatalf("unexpected totals: %+v", got)
	}
	if got.Last24hBytes != 440_000_000 || got.Last24hMainBytes != 400_000_000 || got.Last24hSubBytes != 40_000_000 {
		t.Fatalf("unexpected 24h totals: %+v", got)
	}
	if got.Events24h != 1 || got.Cameras[0].Events24h != 1 || got.Cameras[0].Continuity24h <= 0 {
		t.Fatalf("unexpected 24h events/continuity: totalEv=%d cam0=%+v", got.Events24h, got.Cameras[0])
	}
	if got.RecordedDays != 2 || len(got.Daily) != 2 || got.Daily[0].Date > got.Daily[1].Date {
		t.Fatalf("unexpected daily trend: days=%d daily=%+v", got.RecordedDays, got.Daily)
	}
	if len(got.Cameras) != 2 || got.Cameras[0].CameraID != "cam1" || got.Cameras[0].TotalBytes != 390_000_000 {
		t.Fatalf("unexpected per-camera breakdown: %+v", got.Cameras)
	}

	// Verify cache invalidates when segments are pruned/deleted.
	if _, err := st.DeleteSegmentPaths([]string{"/rec/c1-new-s.mp4"}); err != nil {
		t.Fatal(err)
	}
	got2, err := st.RecordingDiskStats()
	if err != nil || got2.TotalSegments != 3 || got2.SubBytes != 0 {
		t.Fatalf("expected cache invalidation after segment delete, got %+v err=%v", got2, err)
	}
}
