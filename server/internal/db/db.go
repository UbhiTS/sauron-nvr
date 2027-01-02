package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/models"
)

const (
	cameraCols   = `id, name, location, main_url, sub_url, brand, model, ip, mac_address, username, password, onvif_port, capabilities_json, recording_json, grid_fit, created_at`
	segmentCols  = `id, camera_id, date_iso, start_ms, end_ms, file_path, size_bytes, codec, tier`
	eventSelect  = `SELECT e.id, e.camera_id, COALESCE(c.name, e.camera_id), e.date_iso, e.start_ms, e.end_ms, e.duration_sec, e.category, e.title, e.summary, e.confidence, e.box_json, e.thumbnail_path, e.person_id, COALESCE(p.name, ''), e.tags_json, e.unreviewed, e.bookmarked, e.provider FROM events e LEFT JOIN cameras c ON c.id = e.camera_id LEFT JOIN people p ON p.id = e.person_id`
	exportCols   = `id, camera_id, filename, file_path, size_bytes, from_ms, to_ms, created_at`
	upsertSegSQL = `INSERT INTO segments (` + segmentCols + `, scan_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(file_path) DO UPDATE SET start_ms=excluded.start_ms, end_ms=excluded.end_ms,
		size_bytes=excluded.size_bytes, codec=excluded.codec, tier=excluded.tier, scan_id=excluded.scan_id`
)

type scanner interface{ Scan(dest ...any) error }

// Store wraps SQLite WAL access with separate reader/writer pools and invalidated hot-path caches.
type Store struct {
	path        string
	db, rdb     *sql.DB // writer (MaxOpen=1) and concurrent reader (MaxOpen=4, query_only=ON)
	camCount    atomic.Int64
	camerasRev  atomic.Uint64
	eventsRev   atomic.Uint64
	daysRev     atomic.Uint64
	segmentsRev atomic.Uint64
	scanID      atomic.Int64

	cacheMu     sync.RWMutex
	camIDs      []string
	camIDsValid bool
	knownDates  map[string]struct{}
	daysCache   []RecordedDaySummary
	daysAt      time.Time
	usageCache  []CameraStorageUsage
	usageSegs   int
	usageBytes  int64
	usageAt     time.Time

	recStatsCache *RecordingDiskStats
	recStatsAt    time.Time
}

func sqliteFileURI(absPath, rawQuery string) string {
	slash := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash, RawQuery: rawQuery}).String()
}

// Open initializes SQLite in WAL mode, migrates schema/indexes, and opens a concurrent reader pool.
func Open(path string) (*Store, error) {
	isMem := path == ":memory:" || strings.Contains(path, "mode=memory")
	writerDSN := path
	if !isMem && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
		if abs, err := filepath.Abs(path); err == nil {
			writerDSN = sqliteFileURI(abs, "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)&_pragma=wal_autocheckpoint(400)&_pragma=journal_size_limit(2097152)")
		}
	}
	wdb, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	wdb.SetMaxOpenConns(1)
	wdb.SetMaxIdleConns(1)
	for _, p := range []string{
		"PRAGMA journal_mode=WAL;", "PRAGMA synchronous=NORMAL;", "PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;", "PRAGMA temp_store=MEMORY;", "PRAGMA cache_size=-16000;",
		"PRAGMA wal_autocheckpoint=400;", "PRAGMA journal_size_limit=2097152;",
	} {
		if _, err := wdb.Exec(p); err != nil {
			_ = wdb.Close()
			return nil, fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}
	if !isMem && !strings.HasPrefix(path, "file:") {
		_ = os.Chmod(path, 0o600)
	}

	s := &Store{path: path, db: wdb, rdb: wdb, knownDates: map[string]struct{}{}}
	s.camerasRev.Store(1)
	s.eventsRev.Store(1)
	s.daysRev.Store(1)
	s.segmentsRev.Store(1)
	if err := s.migrate(); err != nil {
		_ = wdb.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if !isMem && !strings.HasPrefix(path, "file:") {
		if abs, err := filepath.Abs(path); err == nil {
			dsn := sqliteFileURI(abs, "_pragma=busy_timeout(5000)&_pragma=query_only(1)&_pragma=cache_size(-16000)&_pragma=temp_store(MEMORY)")
			if rdb, err := sql.Open("sqlite", dsn); err == nil {
				rdb.SetMaxOpenConns(4)
				rdb.SetMaxIdleConns(4)
				if rdb.Ping() == nil {
					s.rdb = rdb
				} else {
					_ = rdb.Close()
				}
			}
		}
	}
	s.refreshCameraMeta()
	s.refreshKnownDates()
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	if s.rdb != nil && s.rdb != s.db {
		_ = s.rdb.Close()
	}
	_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	return s.db.Close()
}

func (s *Store) CheckpointPassive() error {
	if s == nil || s.db == nil {
		return nil
	}
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(PASSIVE);"); err != nil {
		return err
	}
	if s.path != "" && s.path != ":memory:" && !strings.HasPrefix(s.path, "file:") {
		if st, err := os.Stat(s.path + "-wal"); err == nil && st.Size() > 2<<20 {
			_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
		}
	}
	return nil
}

func (s *Store) JournalMode() (string, error) {
	var mode string
	return mode, s.db.QueryRow("PRAGMA journal_mode;").Scan(&mode)
}

func (s *Store) QuickCheck() (string, error) {
	var res string
	return res, s.rdb.QueryRow("PRAGMA quick_check(1);").Scan(&res)
}

func (s *Store) Revisions() (uint64, uint64, uint64) {
	return s.camerasRev.Load(), s.eventsRev.Load(), s.daysRev.Load()
}

func (s *Store) SegmentsRev() uint64 { return s.segmentsRev.Load() }

func (s *Store) CountCameras() int { return int(s.camCount.Load()) }

func (s *Store) Diagnostics() map[string]any {
	var dbB, walB int64
	if s.path != "" && s.path != ":memory:" && !strings.HasPrefix(s.path, "file:") {
		if st, err := os.Stat(s.path); err == nil {
			dbB = st.Size()
		}
		if st, err := os.Stat(s.path + "-wal"); err == nil {
			walB = st.Size()
		}
	}
	ws, rs := s.db.Stats(), s.rdb.Stats()
	return map[string]any{
		"splitPool": s.rdb != s.db, "dbBytes": dbB, "walBytes": walB,
		"writerOpen": ws.OpenConnections, "writerInUse": ws.InUse, "writerWaits": ws.WaitCount, "writerWaitMs": ws.WaitDuration.Milliseconds(),
		"readerOpen": rs.OpenConnections, "readerInUse": rs.InUse, "readerWaits": rs.WaitCount, "readerWaitMs": rs.WaitDuration.Milliseconds(),
		"cachedCameras": s.camCount.Load(),
	}
}

func (s *Store) refreshCameraMeta() {
	ids, err := queryAll(s.rdb, func(sc scanner) (string, error) { var id string; return id, sc.Scan(&id) }, `SELECT id FROM cameras ORDER BY created_at ASC, name ASC`)
	if err != nil {
		return
	}
	s.camCount.Store(int64(len(ids)))
	s.cacheMu.Lock()
	s.camIDs, s.camIDsValid = ids, true
	s.cacheMu.Unlock()
}

func (s *Store) refreshKnownDates() {
	dates, err := queryAll(s.rdb, func(sc scanner) (string, error) { var d string; return d, sc.Scan(&d) },
		`SELECT DISTINCT date_iso FROM segments UNION SELECT DISTINCT date_iso FROM events`)
	if err != nil {
		return
	}
	m := make(map[string]struct{}, len(dates))
	for _, d := range dates {
		if d != "" {
			m[d] = struct{}{}
		}
	}
	s.cacheMu.Lock()
	s.knownDates = m
	s.cacheMu.Unlock()
}

func (s *Store) noteDates(dates ...string) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.knownDates == nil {
		s.knownDates = map[string]struct{}{}
	}
	previous := len(s.knownDates)
	for _, d := range dates {
		if d != "" {
			s.knownDates[d] = struct{}{}
		}
	}
	if len(s.knownDates) != previous {
		s.daysAt = time.Time{}
		s.daysRev.Add(1)
	}
}

func (s *Store) invalidateSegmentCaches() {
	s.cacheMu.Lock()
	s.knownDates = nil
	s.daysAt, s.usageAt, s.recStatsAt = time.Time{}, time.Time{}, time.Time{}
	s.recStatsCache = nil
	s.cacheMu.Unlock()
	s.segmentsRev.Add(1)
	s.daysRev.Add(1)
}

func (s *Store) invalidateEventCaches() {
	s.cacheMu.Lock()
	s.daysAt = time.Time{}
	s.cacheMu.Unlock()
	s.eventsRev.Add(1)
	s.daysRev.Add(1)
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value_json TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS cameras (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, location TEXT NOT NULL DEFAULT '',
	main_url TEXT NOT NULL, sub_url TEXT NOT NULL DEFAULT '', brand TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '', ip TEXT NOT NULL DEFAULT '', mac_address TEXT NOT NULL DEFAULT '',
	username TEXT NOT NULL DEFAULT '', password TEXT NOT NULL DEFAULT '', onvif_port INTEGER NOT NULL DEFAULT 80,
	capabilities_json TEXT NOT NULL DEFAULT '{}', recording_json TEXT NOT NULL DEFAULT '{}',
	zones_json TEXT NOT NULL DEFAULT '[]', grid_fit TEXT NOT NULL DEFAULT 'stretch', created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS segments (
	id TEXT PRIMARY KEY, camera_id TEXT NOT NULL, date_iso TEXT NOT NULL,
	start_ms INTEGER NOT NULL, end_ms INTEGER NOT NULL, file_path TEXT NOT NULL UNIQUE,
	size_bytes INTEGER NOT NULL DEFAULT 0, codec TEXT NOT NULL DEFAULT 'h264', tier TEXT NOT NULL DEFAULT 'main'
);
CREATE INDEX IF NOT EXISTS idx_segments_cam_date ON segments (camera_id, date_iso, start_ms);
CREATE INDEX IF NOT EXISTS idx_segments_cam_date_tier_end ON segments (camera_id, date_iso, tier, end_ms, start_ms);
CREATE INDEX IF NOT EXISTS idx_segments_cam_time ON segments (camera_id, start_ms, end_ms);
CREATE INDEX IF NOT EXISTS idx_segments_date_timeline ON segments (date_iso, camera_id, start_ms, end_ms, tier, codec, size_bytes, id);
CREATE INDEX IF NOT EXISTS idx_segments_cam_size ON segments (camera_id, size_bytes);
DROP INDEX IF EXISTS idx_segments_date;
DROP INDEX IF EXISTS idx_segments_date_cam_size;
CREATE TABLE IF NOT EXISTS events (
	id TEXT PRIMARY KEY, camera_id TEXT NOT NULL, date_iso TEXT NOT NULL,
	start_ms INTEGER NOT NULL, end_ms INTEGER NOT NULL, duration_sec INTEGER NOT NULL DEFAULT 0,
	category TEXT NOT NULL DEFAULT 'motion', title TEXT NOT NULL, summary TEXT NOT NULL DEFAULT '',
	confidence REAL NOT NULL DEFAULT 0, box_json TEXT NOT NULL DEFAULT '', thumbnail_path TEXT NOT NULL DEFAULT '',
	person_id TEXT NOT NULL DEFAULT '', tags_json TEXT NOT NULL DEFAULT '[]',
	unreviewed INTEGER NOT NULL DEFAULT 1, bookmarked INTEGER NOT NULL DEFAULT 0, provider TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_events_cam_date ON events (camera_id, date_iso, start_ms);
CREATE INDEX IF NOT EXISTS idx_events_date ON events (date_iso, start_ms);
CREATE INDEX IF NOT EXISTS idx_events_start_ms ON events (start_ms DESC);
CREATE INDEX IF NOT EXISTS idx_events_person_start ON events (person_id, start_ms DESC);
DROP INDEX IF EXISTS idx_events_person;
CREATE TABLE IF NOT EXISTS people (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, role TEXT NOT NULL DEFAULT 'Visitor',
	avatar_path TEXT NOT NULL DEFAULT '', embedding_json TEXT NOT NULL DEFAULT '[]',
	muted INTEGER NOT NULL DEFAULT 0, blur_exports INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS exports (
	id TEXT PRIMARY KEY, camera_id TEXT NOT NULL, filename TEXT NOT NULL, file_path TEXT NOT NULL,
	size_bytes INTEGER NOT NULL DEFAULT 0, from_ms INTEGER NOT NULL, to_ms INTEGER NOT NULL, created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_exports_created ON exports (created_at DESC);`
	for _, q := range []string{
		schema,
		`UPDATE cameras SET main_url = REPLACE(main_url, '&amp;', '&'), sub_url = REPLACE(sub_url, '&amp;', '&') WHERE main_url LIKE '%&amp;%' OR sub_url LIKE '%&amp;%'`,
		`UPDATE cameras SET onvif_port = 80 WHERE onvif_port IN (0, 554, 8554, 7447)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			return err
		}
	}
	for _, alter := range []string{
		// Constant default upgrades old catalogs without copying existing rows.
		`ALTER TABLE segments ADD COLUMN scan_id INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE cameras ADD COLUMN mac_address TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE cameras ADD COLUMN grid_fit TEXT NOT NULL DEFAULT 'stretch'`,
	} {
		if _, err := s.db.Exec(alter); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return err
		}
	}
	return nil
}

// --- Generic Query Helpers ---

func queryAll[T any](db *sql.DB, scan func(scanner) (T, error), query string, args ...any) ([]T, error) {
	return queryAllContext(context.Background(), db, scan, query, args...)
}

func queryAllContext[T any](ctx context.Context, db *sql.DB, scan func(scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func queryOne[T any](db *sql.DB, scan func(scanner) (T, error), query string, args ...any) (*T, error) {
	v, err := scan(db.QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Store) execAffected(query string, args ...any) error {
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// --- Settings ---

func (s *Store) GetSetting(key string, out any) (bool, error) {
	var raw string
	err := s.rdb.QueryRow(`SELECT value_json FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	err = json.Unmarshal([]byte(raw), out)
	return err == nil, err
}

func (s *Store) SetSetting(key string, val any) error {
	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		`INSERT INTO settings (key, value_json, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		key, string(b), time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

// --- Cameras ---

func (s *Store) ListCameraIDs() ([]string, error) {
	s.cacheMu.RLock()
	if s.camIDsValid {
		cp := append([]string(nil), s.camIDs...)
		s.cacheMu.RUnlock()
		return cp, nil
	}
	s.cacheMu.RUnlock()
	s.refreshCameraMeta()
	s.cacheMu.RLock()
	cp := append([]string(nil), s.camIDs...)
	s.cacheMu.RUnlock()
	return cp, nil
}

func (s *Store) ListCameras() ([]models.Camera, error) {
	return queryAll(s.rdb, scanCamera, `SELECT `+cameraCols+` FROM cameras ORDER BY created_at ASC, name ASC`)
}

func (s *Store) GetCamera(id string) (*models.Camera, error) {
	return queryOne(s.rdb, scanCamera, `SELECT `+cameraCols+` FROM cameras WHERE id = ?`, id)
}

func scanCamera(sc scanner) (models.Camera, error) {
	var c models.Camera
	var capJ, recJ string
	if err := sc.Scan(&c.ID, &c.Name, &c.Location, &c.MainURL, &c.SubURL, &c.Brand, &c.Model, &c.IP, &c.MACAddress, &c.Username, &c.Password, &c.OnvifPort, &capJ, &recJ, &c.GridFit, &c.CreatedAt); err != nil {
		return c, err
	}
	c.GridFit = models.NormalizeGridFit(c.GridFit)
	if strings.TrimSpace(c.IP) == "" && strings.TrimSpace(c.MainURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(c.MainURL)); err == nil && u.Hostname() != "" {
			c.IP = u.Hostname()
		}
	}
	_ = json.Unmarshal([]byte(capJ), &c.Capabilities)
	_ = json.Unmarshal([]byte(recJ), &c.Recording)
	c.OnvifPort = camnet.EffectiveHTTPPort(c.OnvifPort)
	if c.Recording.Mode == "" {
		c.Recording.Mode = "continuous"
	}
	c.Recording.StreamTier = models.EffectiveStreamTier(c.Recording, strings.TrimSpace(c.SubURL) != "")
	if c.Recording.Resolution == "" {
		c.Recording.Resolution = "1920x1080"
	}
	if c.Recording.Codec == "" {
		c.Recording.Codec = "H.264"
	}
	if c.Recording.FPS == 0 {
		c.Recording.FPS = 25
	}
	c.Resolution = strings.ReplaceAll(c.Recording.Resolution, "x", "×")
	c.Codec, c.FPS, c.AudioEnabled = c.Recording.Codec, c.Recording.FPS, c.Recording.Audio
	c.SnapshotURL = "/api/stream/snapshot?src=" + c.ID
	if c.Status == "" {
		c.Status = "online"
	}
	return c, nil
}

func (s *Store) UpsertCamera(c *models.Camera) error {
	c.MainURL = html.UnescapeString(strings.TrimSpace(c.MainURL))
	c.SubURL = html.UnescapeString(strings.TrimSpace(c.SubURL))
	if c.CreatedAt == "" {
		c.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	c.OnvifPort = camnet.EffectiveHTTPPort(c.OnvifPort)
	capB, err := json.Marshal(c.Capabilities)
	if err != nil {
		return err
	}
	recB, err := json.Marshal(c.Recording)
	if err != nil {
		return err
	}
	c.GridFit = models.NormalizeGridFit(c.GridFit)
	_, err = s.db.Exec(`
		INSERT INTO cameras (`+cameraCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, location=excluded.location, main_url=excluded.main_url, sub_url=excluded.sub_url,
			brand=excluded.brand, model=excluded.model, ip=excluded.ip,
			mac_address=CASE WHEN excluded.mac_address != '' THEN excluded.mac_address ELSE cameras.mac_address END,
			username=excluded.username, password=excluded.password, onvif_port=excluded.onvif_port,
			capabilities_json=excluded.capabilities_json, recording_json=excluded.recording_json, grid_fit=excluded.grid_fit`,
		c.ID, c.Name, c.Location, c.MainURL, c.SubURL, c.Brand, c.Model, c.IP, c.MACAddress,
		c.Username, c.Password, c.OnvifPort, string(capB), string(recB), c.GridFit, c.CreatedAt,
	)
	if err == nil {
		s.refreshCameraMeta()
		s.camerasRev.Add(1)
	}
	return err
}

func (s *Store) UpdateAllCamerasGridFit(gridFit string) error {
	_, err := s.db.Exec(`UPDATE cameras SET grid_fit = ?`, models.NormalizeGridFit(gridFit))
	if err == nil {
		s.camerasRev.Add(1)
	}
	return err
}

func (s *Store) UpdateCameraGridFit(id, gridFit string) error {
	err := s.execAffected(`UPDATE cameras SET grid_fit = ? WHERE id = ?`, models.NormalizeGridFit(gridFit), id)
	if err == nil {
		s.camerasRev.Add(1)
	}
	return err
}

func (s *Store) UpdateCameraMAC(id, mac string) error {
	_, err := s.db.Exec(`UPDATE cameras SET mac_address = ? WHERE id = ?`, mac, id)
	if err == nil {
		s.camerasRev.Add(1)
	}
	return err
}

func (s *Store) UpdateCameraRecording(id string, rec models.CameraRecording) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := s.execAffected(`UPDATE cameras SET recording_json = ? WHERE id = ?`, string(b), id); err != nil {
		return err
	}
	s.camerasRev.Add(1)
	return nil
}

func (s *Store) DeleteCamera(id string) error {
	_, err := s.db.Exec(`DELETE FROM cameras WHERE id = ?`, id)
	if err == nil {
		s.refreshCameraMeta()
		s.camerasRev.Add(1)
	}
	return err
}

// --- Segments ---

func scanSegment(sc scanner) (models.Segment, error) {
	var seg models.Segment
	return seg, sc.Scan(&seg.ID, &seg.CameraID, &seg.DateISO, &seg.StartMS, &seg.EndMS, &seg.FilePath, &seg.SizeBytes, &seg.Codec, &seg.Tier)
}

func (s *Store) UpsertSegment(seg models.Segment) error {
	return s.UpsertSegmentsBatch([]models.Segment{seg})
}

// SegmentsByPath looks up one scan batch via the unique path index. No SQLite
// reader or transaction stays open while the recorder inspects files on disk.
func (s *Store) SegmentsByPath(paths []string) (map[string]models.Segment, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	ph, args := inPlaceholders(paths)
	rows, err := s.rdb.Query(`SELECT `+segmentCols+` FROM segments WHERE file_path IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := make(map[string]models.Segment, len(paths))
	for rows.Next() {
		seg, err := scanSegment(rows)
		if err != nil {
			return nil, err
		}
		found[seg.FilePath] = seg
	}
	return found, rows.Err()
}

// UpsertSegmentsBatch writes many segments inside a single SQLite transaction.
func (s *Store) UpsertSegmentsBatch(segs []models.Segment) error {
	if len(segs) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(upsertSegSQL)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	scanID := s.scanID.Load()
	var dates []string
	for _, seg := range segs {
		if _, err := stmt.Exec(seg.ID, seg.CameraID, seg.DateISO, seg.StartMS, seg.EndMS, seg.FilePath, seg.SizeBytes, seg.Codec, seg.Tier, scanID); err != nil {
			_ = tx.Rollback()
			return err
		}
		if len(dates) == 0 || dates[len(dates)-1] != seg.DateISO {
			dates = append(dates, seg.DateISO)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.segmentsRev.Add(1)
	s.noteDates(dates...)
	return nil
}

// RecentSubSegments limits the background finalizer to its working set, including across midnight.
func (s *Store) RecentSubSegments(ctx context.Context, since, now time.Time) ([]models.Segment, error) {
	return queryAllContext(ctx, s.rdb, scanSegment, `SELECT `+segmentCols+` FROM segments
		WHERE date_iso BETWEEN ? AND ? AND tier = 'sub' AND end_ms >= ? AND start_ms <= ?
		ORDER BY start_ms DESC`, since.Format(time.DateOnly), now.Format(time.DateOnly), since.UnixMilli(), now.UnixMilli())
}

// WalkTimelineSegments streams the covering index in merge order. Compact bars need neither IDs nor sizes.
func (s *Store) WalkTimelineSegments(ctx context.Context, dateISO string, cameraIDs []string, compact bool, visit func(models.Segment)) error {
	seg := models.Segment{DateISO: dateISO}
	cols := "camera_id, start_ms, end_ms, codec, tier"
	dest := []any{&seg.CameraID, &seg.StartMS, &seg.EndMS, &seg.Codec, &seg.Tier}
	if !compact {
		cols += ", id, size_bytes"
		dest = append(dest, &seg.ID, &seg.SizeBytes)
	}
	q, args := `SELECT `+cols+` FROM segments WHERE date_iso = ?`, []any{dateISO}
	if len(cameraIDs) > 0 {
		ph, extra := inPlaceholders(cameraIDs)
		q += ` AND camera_id IN (` + ph + `)`
		args = append(args, extra...)
	}
	rows, err := s.rdb.QueryContext(ctx, q+` ORDER BY camera_id, start_ms`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		visit(seg)
	}
	return rows.Err()
}

func (s *Store) ListOverlappingSegments(cameraID string, fromMS, toMS int64) ([]models.Segment, error) {
	return queryAll(s.rdb, scanSegment, `SELECT `+segmentCols+` FROM segments WHERE camera_id = ? AND end_ms >= ? AND start_ms <= ? ORDER BY start_ms ASC`, cameraID, fromMS, toMS)
}

func (s *Store) FindSegmentAtTier(cameraID, dateISO string, targetMS int64, preferredTier string) (*models.Segment, error) {
	tieTier := "main"
	if preferredTier == "sub" {
		tieTier = "sub"
	}
	type qStep struct {
		sql  string
		args []any
	}
	steps := []qStep{}
	if preferredTier == "main" || preferredTier == "sub" {
		steps = append(steps, qStep{`SELECT ` + segmentCols + ` FROM segments WHERE camera_id = ? AND date_iso = ? AND tier = ? AND start_ms <= ? AND end_ms >= ? ORDER BY start_ms DESC LIMIT 1`, []any{cameraID, dateISO, preferredTier, targetMS, targetMS}})
	}
	steps = append(steps,
		qStep{`SELECT ` + segmentCols + ` FROM segments WHERE camera_id = ? AND date_iso = ? AND start_ms <= ? AND end_ms >= ? ORDER BY CASE WHEN tier = 'main' THEN 0 ELSE 1 END, start_ms DESC LIMIT 1`, []any{cameraID, dateISO, targetMS, targetMS}},
		qStep{`SELECT ` + segmentCols + ` FROM segments WHERE camera_id = ? AND date_iso = ? AND start_ms >= ? ORDER BY (start_ms / 15000) ASC, CASE WHEN tier = ? THEN 0 ELSE 1 END, start_ms ASC LIMIT 1`, []any{cameraID, dateISO, targetMS, tieTier}},
		qStep{`SELECT ` + segmentCols + ` FROM segments WHERE camera_id = ? AND date_iso = ? ORDER BY (start_ms / 15000) DESC, CASE WHEN tier = ? THEN 0 ELSE 1 END, start_ms DESC LIMIT 1`, []any{cameraID, dateISO, tieTier}},
	)
	for _, st := range steps {
		if seg, err := queryOne(s.rdb, scanSegment, st.sql, st.args...); err != nil || seg != nil {
			return seg, err
		}
	}
	return nil, nil
}

func (s *Store) FindExactSegmentAtTier(cameraID, dateISO string, targetMS, toleranceMS int64, preferredTier string) (*models.Segment, error) {
	lo, hi := targetMS-toleranceMS, targetMS+toleranceMS
	if preferredTier == "main" || preferredTier == "sub" {
		if seg, err := queryOne(s.rdb, scanSegment, `SELECT `+segmentCols+` FROM segments WHERE camera_id = ? AND date_iso = ? AND tier = ? AND start_ms <= ? AND end_ms >= ? ORDER BY start_ms DESC LIMIT 1`, cameraID, dateISO, preferredTier, hi, lo); err != nil || seg != nil {
			return seg, err
		}
	}
	return queryOne(s.rdb, scanSegment, `SELECT `+segmentCols+` FROM segments WHERE camera_id = ? AND date_iso = ? AND start_ms <= ? AND end_ms >= ? ORDER BY CASE WHEN tier = 'sub' THEN 0 ELSE 1 END, start_ms DESC LIMIT 1`, cameraID, dateISO, hi, lo)
}

// NextMainPath never skips across a recording gap or substitutes a substream.
// Use absolute time for the second lookup so midnight is an ordinary boundary.
func (s *Store) NextMainPath(ctx context.Context, cameraID string, targetMS int64) (string, error) {
	var path string
	err := s.rdb.QueryRowContext(ctx, `
		WITH current AS (
			SELECT start_ms, end_ms FROM segments
			WHERE camera_id = ? AND tier = 'main' AND start_ms <= ? AND end_ms > ?
			ORDER BY start_ms DESC LIMIT 1
		)
		SELECT n.file_path FROM current c JOIN segments n
		  ON n.camera_id = ? AND n.tier = 'main' AND n.start_ms > c.start_ms
		  AND n.start_ms BETWEEN c.end_ms - 2000 AND c.end_ms + 2000
		ORDER BY n.start_ms LIMIT 1`, cameraID, targetMS, targetMS, cameraID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return path, err
}

func (s *Store) DeleteSegmentsBeforeDate(cutoffISO string) (int64, error) {
	return s.deleteSegments("date_iso < ?", cutoffISO)
}

// DeleteSegmentDirectory only drops files under the day directory actually removed.
func (s *Store) DeleteSegmentDirectory(dateISO, dir string) (int64, error) {
	return s.deleteSegments("date_iso = ? AND instr(file_path, ?) = 1", dateISO, filepath.Clean(dir)+string(os.PathSeparator))
}

func (s *Store) DeleteSegmentPaths(paths []string) (int64, error) {
	if len(paths) == 0 {
		return 0, nil
	}
	ph, args := inPlaceholders(paths)
	return s.deleteSegments("file_path IN ("+ph+")", args...)
}

func (s *Store) deleteSegments(condition string, args ...any) (int64, error) {
	var total int64
	for {
		res, err := s.db.Exec(`DELETE FROM segments WHERE rowid IN (SELECT rowid FROM segments WHERE `+condition+` LIMIT 256)`, args...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		if n > 0 && total == 0 {
			defer s.invalidateSegmentCaches()
		}
		total += n
		if n < 256 {
			return total, nil
		}
	}
}

// ReconcileSegments marks all upserts (including background writes) during a full scan.
// A persisted integer avoids holding the NAS file list in memory or a transaction across disk I/O.
func (s *Store) ReconcileSegments(scan func() error) error {
	id := time.Now().UnixNano()
	if !s.scanID.CompareAndSwap(0, id) {
		return errors.New("segment scan already in progress")
	}
	defer s.scanID.Store(0)
	if err := scan(); err != nil {
		return err
	}
	defer s.invalidateSegmentCaches()
	var after int64
	for {
		ids, err := queryAll(s.rdb, func(sc scanner) (int64, error) {
			var row int64
			err := sc.Scan(&row)
			return row, err
		}, `SELECT rowid FROM segments WHERE rowid > ? AND scan_id <> ? ORDER BY rowid LIMIT 256`, after, id)
		if err != nil || len(ids) == 0 {
			return err
		}
		// Recheck the marker in case a recorder refreshed a candidate since the SELECT.
		ph, args := inPlaceholders(ids)
		if _, err := s.db.Exec(`DELETE FROM segments WHERE rowid IN (`+ph+`) AND scan_id <> ?`, append(args, id)...); err != nil {
			return err
		}
		after = ids[len(ids)-1]
	}
}

// RecordedDaySummary aggregates segment & event counts per date.
type RecordedDaySummary struct {
	DateISO      string   `json:"isoDate"`
	SegmentCount int      `json:"segmentCount"`
	TotalBytes   int64    `json:"totalBytes"`
	EventCount   int      `json:"eventCount"`
	CameraIDs    []string `json:"cameraIds"`
}

func (s *Store) ListRecordedDays() ([]RecordedDaySummary, error) {
	s.cacheMu.RLock()
	if !s.daysAt.IsZero() && time.Since(s.daysAt) < 60*time.Second {
		cp := append([]RecordedDaySummary(nil), s.daysCache...)
		s.cacheMu.RUnlock()
		return cp, nil
	}
	s.cacheMu.RUnlock()

	dayMap := map[string]*RecordedDaySummary{}
	segDays, err := queryAll(s.rdb, func(sc scanner) (RecordedDaySummary, error) {
		var r RecordedDaySummary
		var cams sql.NullString
		err := sc.Scan(&r.DateISO, &r.SegmentCount, &r.TotalBytes, &cams)
		r.CameraIDs = []string{}
		if cams.Valid && cams.String != "" {
			r.CameraIDs = strings.Split(cams.String, ",")
		}
		return r, err
	}, `SELECT date_iso, COUNT(*), COALESCE(SUM(size_bytes), 0), GROUP_CONCAT(DISTINCT camera_id) FROM segments GROUP BY date_iso`)
	if err != nil {
		return nil, err
	}
	for i := range segDays {
		d := segDays[i]
		dayMap[d.DateISO] = &d
	}

	evDays, err := queryAll(s.rdb, func(sc scanner) (struct {
		d   string
		cnt int
	}, error) {
		var r struct {
			d   string
			cnt int
		}
		return r, sc.Scan(&r.d, &r.cnt)
	}, `SELECT date_iso, COUNT(*) FROM events GROUP BY date_iso`)
	if err != nil {
		return nil, err
	}
	for _, ev := range evDays {
		cur := dayMap[ev.d]
		if cur == nil {
			cur = &RecordedDaySummary{DateISO: ev.d, CameraIDs: []string{}}
			dayMap[ev.d] = cur
		}
		cur.EventCount = ev.cnt
	}

	out := make([]RecordedDaySummary, 0, len(dayMap))
	for _, v := range dayMap {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DateISO > out[j].DateISO })
	known := make(map[string]struct{}, len(out))
	for _, d := range out {
		known[d.DateISO] = struct{}{}
	}
	s.cacheMu.Lock()
	s.knownDates = known
	s.daysCache, s.daysAt = append([]RecordedDaySummary(nil), out...), time.Now()
	s.cacheMu.Unlock()
	return out, nil
}

// CameraStorageUsage reports aggregate segment size per camera.
type CameraStorageUsage struct {
	CameraID     string `json:"cameraId"`
	SegmentCount int    `json:"segmentCount"`
	TotalBytes   int64  `json:"totalBytes"`
}

func (s *Store) StorageUsageByCamera() ([]CameraStorageUsage, int, int64, error) {
	s.cacheMu.RLock()
	if !s.usageAt.IsZero() && time.Since(s.usageAt) < 60*time.Second {
		cp, segs, bytes := append([]CameraStorageUsage(nil), s.usageCache...), s.usageSegs, s.usageBytes
		s.cacheMu.RUnlock()
		return cp, segs, bytes, nil
	}
	s.cacheMu.RUnlock()

	out, err := queryAll(s.rdb, func(sc scanner) (CameraStorageUsage, error) {
		var u CameraStorageUsage
		return u, sc.Scan(&u.CameraID, &u.SegmentCount, &u.TotalBytes)
	}, `SELECT camera_id, COUNT(*), COALESCE(SUM(size_bytes), 0) FROM segments GROUP BY camera_id ORDER BY SUM(size_bytes) DESC`)
	if err != nil {
		return nil, 0, 0, err
	}
	var totalSegs int
	var totalBytes int64
	for _, u := range out {
		totalSegs += u.SegmentCount
		totalBytes += u.TotalBytes
	}
	s.cacheMu.Lock()
	s.usageCache, s.usageSegs, s.usageBytes, s.usageAt = append([]CameraStorageUsage(nil), out...), totalSegs, totalBytes, time.Now()
	s.cacheMu.Unlock()
	return out, totalSegs, totalBytes, nil
}

// CameraRecordingStats reports per-camera main/sub disk footprint, 24h write volume, continuity, and motion events.
type CameraRecordingStats struct {
	CameraID        string  `json:"cameraId"`
	MainBytes       int64   `json:"mainBytes"`
	MainSegments    int     `json:"mainSegments"`
	SubBytes        int64   `json:"subBytes"`
	SubSegments     int     `json:"subSegments"`
	TotalBytes      int64   `json:"totalBytes"`
	TotalSegments   int     `json:"totalSegments"`
	Last24hBytes    int64   `json:"last24hBytes"`
	Continuity24h   float64 `json:"continuity24hPct"`
	Events24h       int     `json:"events24h"`
	RecordedHours   float64 `json:"recordedHours"`
	OldestDate      string  `json:"oldestDate"`
	NewestDate      string  `json:"newestDate"`
}

// DailyStorageStats reports disk footprint written per calendar day (main vs sub).
type DailyStorageStats struct {
	Date       string `json:"date"`
	Segments   int    `json:"segments"`
	MainBytes  int64  `json:"mainBytes"`
	SubBytes   int64  `json:"subBytes"`
	TotalBytes int64  `json:"totalBytes"`
}

// RecordingDiskStats aggregates fleet-wide recording storage, 24h write totals, continuity, events, and daily trend.
type RecordingDiskStats struct {
	TotalBytes       int64                  `json:"totalBytes"`
	MainBytes        int64                  `json:"mainBytes"`
	SubBytes         int64                  `json:"subBytes"`
	TotalSegments    int                    `json:"totalSegments"`
	MainSegments     int                    `json:"mainSegments"`
	SubSegments      int                    `json:"subSegments"`
	Last24hBytes     int64                  `json:"last24hBytes"`
	Last24hMainBytes int64                  `json:"last24hMainBytes"`
	Last24hSubBytes  int64                  `json:"last24hSubBytes"`
	Events24h        int                    `json:"events24h"`
	AvgContinuity24h float64                `json:"avgContinuity24hPct"`
	RecordedDays     int                    `json:"recordedDays"`
	OldestDate       string                 `json:"oldestDate"`
	NewestDate       string                 `json:"newestDate"`
	Cameras          []CameraRecordingStats `json:"cameras"`
	Daily            []DailyStorageStats    `json:"daily"`
}

// RecordingDiskStats returns a 30-second cached SQLite breakdown of recordings and disk usage.
func (s *Store) RecordingDiskStats() (*RecordingDiskStats, error) {
	s.cacheMu.RLock()
	if s.recStatsCache != nil && !s.recStatsAt.IsZero() && time.Since(s.recStatsAt) < 30*time.Second {
		cp := *s.recStatsCache
		cp.Cameras = append([]CameraRecordingStats(nil), s.recStatsCache.Cameras...)
		cp.Daily = append([]DailyStorageStats(nil), s.recStatsCache.Daily...)
		s.cacheMu.RUnlock()
		return &cp, nil
	}
	s.cacheMu.RUnlock()

	now := time.Now()
	nowMs := now.UnixMilli()
	cutoff24h := now.Add(-24 * time.Hour).UnixMilli()
	type row struct {
		camID, tier, minDate, maxDate  string
		segs                           int
		bytes, last24h, durMs, dur24Ms int64
	}
	rows, err := queryAll(s.rdb, func(sc scanner) (row, error) {
		var r row
		return r, sc.Scan(&r.camID, &r.tier, &r.segs, &r.bytes, &r.last24h, &r.durMs, &r.dur24Ms, &r.minDate, &r.maxDate)
	}, `SELECT camera_id, tier, COUNT(*), COALESCE(SUM(size_bytes), 0),
		COALESCE(SUM(CASE WHEN end_ms >= ? THEN size_bytes ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN end_ms > start_ms THEN (end_ms - start_ms) ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN end_ms >= ? AND start_ms < ? THEN MAX(0, MIN(end_ms, ?) - MAX(start_ms, ?)) ELSE 0 END), 0),
		COALESCE(MIN(date_iso), ''), COALESCE(MAX(date_iso), '')
		FROM segments GROUP BY camera_id, tier`, cutoff24h, cutoff24h, nowMs, nowMs, cutoff24h)
	if err != nil {
		return nil, err
	}

	ev24ByCam := map[string]int{}
	type evRow struct {
		camID string
		cnt   int
	}
	if evRows, evErr := queryAll(s.rdb, func(sc scanner) (evRow, error) {
		var r evRow
		return r, sc.Scan(&r.camID, &r.cnt)
	}, `SELECT camera_id, COUNT(*) FROM events WHERE start_ms >= ? GROUP BY camera_id`, cutoff24h); evErr == nil {
		for _, er := range evRows {
			ev24ByCam[er.camID] = er.cnt
		}
	}

	dailyDesc, err := queryAll(s.rdb, func(sc scanner) (DailyStorageStats, error) {
		var d DailyStorageStats
		if err := sc.Scan(&d.Date, &d.Segments, &d.MainBytes, &d.SubBytes); err != nil {
			return d, err
		}
		d.TotalBytes = d.MainBytes + d.SubBytes
		return d, nil
	}, `SELECT date_iso, COUNT(*),
		COALESCE(SUM(CASE WHEN tier = 'sub' THEN 0 ELSE size_bytes END), 0),
		COALESCE(SUM(CASE WHEN tier = 'sub' THEN size_bytes ELSE 0 END), 0)
		FROM segments GROUP BY date_iso ORDER BY date_iso DESC LIMIT 14`)
	if err != nil {
		return nil, err
	}
	var totalDays int
	_ = s.rdb.QueryRow(`SELECT COUNT(DISTINCT date_iso) FROM segments`).Scan(&totalDays)

	byCam := map[string]*CameraRecordingStats{}
	camDurMs := map[string]int64{}
	cam24hDurMs := map[string]int64{}
	out := &RecordingDiskStats{RecordedDays: totalDays}

	for _, r := range rows {
		st, ok := byCam[r.camID]
		if !ok {
			st = &CameraRecordingStats{CameraID: r.camID}
			byCam[r.camID] = st
		}
		if r.tier == "sub" {
			st.SubBytes += r.bytes
			st.SubSegments += r.segs
			out.SubBytes += r.bytes
			out.SubSegments += r.segs
			out.Last24hSubBytes += r.last24h
		} else {
			st.MainBytes += r.bytes
			st.MainSegments += r.segs
			out.MainBytes += r.bytes
			out.MainSegments += r.segs
			out.Last24hMainBytes += r.last24h
		}
		st.TotalBytes += r.bytes
		st.TotalSegments += r.segs
		st.Last24hBytes += r.last24h
		out.TotalBytes += r.bytes
		out.TotalSegments += r.segs
		out.Last24hBytes += r.last24h
		// Use max tier duration (main vs sub overlap in time) so recordedHours reflects wall-clock coverage.
		if r.durMs > camDurMs[r.camID] {
			camDurMs[r.camID] = r.durMs
		}
		if r.dur24Ms > cam24hDurMs[r.camID] {
			cam24hDurMs[r.camID] = r.dur24Ms
		}
		if r.minDate != "" && (st.OldestDate == "" || r.minDate < st.OldestDate) {
			st.OldestDate = r.minDate
		}
		if r.maxDate != "" && (st.NewestDate == "" || r.maxDate > st.NewestDate) {
			st.NewestDate = r.maxDate
		}
		if r.minDate != "" && (out.OldestDate == "" || r.minDate < out.OldestDate) {
			out.OldestDate = r.minDate
		}
		if r.maxDate != "" && (out.NewestDate == "" || r.maxDate > out.NewestDate) {
			out.NewestDate = r.maxDate
		}
	}

	for camID, cnt := range ev24ByCam {
		out.Events24h += cnt
		if st, ok := byCam[camID]; ok {
			st.Events24h = cnt
		} else {
			byCam[camID] = &CameraRecordingStats{CameraID: camID, Events24h: cnt}
		}
	}

	out.Cameras = make([]CameraRecordingStats, 0, len(byCam))
	var contSum float64
	var contCount int
	for id, st := range byCam {
		st.RecordedHours = float64(camDurMs[id]) / 3600000.0
		if d24 := cam24hDurMs[id]; d24 > 0 {
			pct := float64(d24) * 100.0 / 86400000.0
			if pct > 100 {
				pct = 100
			}
			st.Continuity24h = float64(int(pct*10+0.5)) / 10.0
		}
		if st.TotalSegments > 0 {
			contSum += st.Continuity24h
			contCount++
		}
		out.Cameras = append(out.Cameras, *st)
	}
	if contCount > 0 {
		out.AvgContinuity24h = float64(int((contSum/float64(contCount))*10+0.5)) / 10.0
	}
	sort.Slice(out.Cameras, func(i, j int) bool {
		if out.Cameras[i].TotalBytes != out.Cameras[j].TotalBytes {
			return out.Cameras[i].TotalBytes > out.Cameras[j].TotalBytes
		}
		return out.Cameras[i].CameraID < out.Cameras[j].CameraID
	})

	// Reverse dailyDesc into chronological order (oldest -> newest).
	out.Daily = make([]DailyStorageStats, len(dailyDesc))
	for i := range dailyDesc {
		out.Daily[i] = dailyDesc[len(dailyDesc)-1-i]
	}

	s.cacheMu.Lock()
	cp := *out
	cp.Cameras = append([]CameraRecordingStats(nil), out.Cameras...)
	cp.Daily = append([]DailyStorageStats(nil), out.Daily...)
	s.recStatsCache, s.recStatsAt = &cp, time.Now()
	s.cacheMu.Unlock()
	return out, nil
}

// --- Events ---

func (s *Store) InsertEvent(ev *models.Event) error {
	var boxJSON string
	if ev.Box != nil {
		b, _ := json.Marshal(ev.Box)
		boxJSON = string(b)
	}
	tags := ev.Tags
	if tags == nil {
		tags = []string{}
	}
	tagsB, _ := json.Marshal(tags)
	_, err := s.db.Exec(
		`INSERT INTO events (id, camera_id, date_iso, start_ms, end_ms, duration_sec, category, title, summary, confidence, box_json, thumbnail_path, person_id, tags_json, unreviewed, bookmarked, provider) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.CameraID, ev.DateISO, ev.StartMS, ev.EndMS, ev.DurationSec, ev.Category, ev.Title, ev.Summary,
		ev.Confidence, boxJSON, ev.ThumbnailPath, ev.PersonID, string(tagsB), btoi(ev.Unreviewed), btoi(ev.Bookmarked), ev.Provider,
	)
	if err == nil {
		s.eventsRev.Add(1)
		s.noteDates(ev.DateISO)
	}
	return err
}

func (s *Store) PruneOldEvents(cutoffMS int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM events WHERE start_ms < ? AND bookmarked = 0`, cutoffMS)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.invalidateEventCaches()
	}
	return n, nil
}

type EventFilter struct {
	Query, CameraID, Category, PersonID, DateISO string
	Unreviewed, Bookmarked                       *bool
	Limit, Offset                                int
}

func (s *Store) ListEvents(ctx context.Context, f EventFilter) ([]models.Event, error) {
	q, args := eventSelect+` WHERE 1=1`, []any{}
	if f.CameraID != "" {
		q, args = q+` AND e.camera_id = ?`, append(args, f.CameraID)
	}
	if f.Category != "" && f.Category != "all" {
		q, args = q+` AND e.category = ?`, append(args, f.Category)
	}
	if f.PersonID != "" {
		q, args = q+` AND e.person_id = ?`, append(args, f.PersonID)
	}
	if f.DateISO != "" {
		q, args = q+` AND e.date_iso = ?`, append(args, f.DateISO)
	}
	if f.Unreviewed != nil {
		q += fmt.Sprintf(` AND e.unreviewed = %d`, btoi(*f.Unreviewed))
	}
	if f.Bookmarked != nil {
		q += fmt.Sprintf(` AND e.bookmarked = %d`, btoi(*f.Bookmarked))
	}
	if txt := strings.TrimSpace(f.Query); txt != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(txt)) + "%"
		q += ` AND (LOWER(e.title) LIKE ? ESCAPE '\' OR LOWER(e.summary) LIKE ? ESCAPE '\' OR LOWER(e.tags_json) LIKE ? ESCAPE '\' OR LOWER(e.category) LIKE ? ESCAPE '\' OR LOWER(COALESCE(c.name,'')) LIKE ? ESCAPE '\' OR LOWER(COALESCE(p.name,'')) LIKE ? ESCAPE '\')`
		args = append(args, like, like, like, like, like, like)
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	return queryAllContext(ctx, s.rdb, scanEvent, q+` ORDER BY e.start_ms DESC LIMIT ? OFFSET ?`, append(args, limit, f.Offset)...)
}

func (s *Store) ListTimelineEventsByDate(ctx context.Context, dateISO string, cameraIDs []string) ([]models.Event, error) {
	q, args := eventSelect+` WHERE e.date_iso = ?`, []any{dateISO}
	if len(cameraIDs) > 0 {
		ph, extra := inPlaceholders(cameraIDs)
		q, args = q+` AND e.camera_id IN (`+ph+`)`, append(args, extra...)
	}
	return queryAllContext(ctx, s.rdb, scanEvent, q+` ORDER BY e.start_ms ASC LIMIT 10000`, args...)
}

func (s *Store) GetEvent(id string) (*models.Event, error) {
	return queryOne(s.rdb, scanEvent, eventSelect+` WHERE e.id = ?`, id)
}

func (s *Store) UpdateEventDuration(id string, endMS int64, durationSec int) error {
	_, err := s.db.Exec(`UPDATE events SET end_ms = ?, duration_sec = ? WHERE id = ?`, endMS, durationSec, id)
	if err == nil {
		s.eventsRev.Add(1)
	}
	return err
}

func (s *Store) UpdateEventThumbnail(id, thumbPath string) error {
	_, err := s.db.Exec(`UPDATE events SET thumbnail_path = ? WHERE id = ?`, thumbPath, id)
	return err
}

func scanEvent(sc scanner) (models.Event, error) {
	var ev models.Event
	var boxJ, tagsJ string
	var unrev, book int
	if err := sc.Scan(&ev.ID, &ev.CameraID, &ev.CameraName, &ev.DateISO, &ev.StartMS, &ev.EndMS, &ev.DurationSec, &ev.Category, &ev.Title, &ev.Summary, &ev.Confidence, &boxJ, &ev.ThumbnailPath, &ev.PersonID, &ev.PersonName, &tagsJ, &unrev, &book, &ev.Provider); err != nil {
		return ev, err
	}
	if boxJ != "" {
		var b models.BoundingBox
		if json.Unmarshal([]byte(boxJ), &b) == nil {
			ev.Box = &b
		}
	}
	_ = json.Unmarshal([]byte(tagsJ), &ev.Tags)
	if ev.Tags == nil {
		ev.Tags = []string{}
	}
	ev.Unreviewed, ev.Bookmarked, ev.Thumbnail = unrev != 0, book != 0, "/api/v1/events/"+ev.ID+"/thumb"
	if ev.PersonID != "" {
		ev.PersonAvatar = "/api/v1/people/" + ev.PersonID + "/avatar"
	}
	tS, tE := time.UnixMilli(ev.StartMS).Local(), time.UnixMilli(ev.EndMS).Local()
	ev.TimeStr, ev.EndTimeStr = tS.Format("3:04:05 PM"), tE.Format("3:04:05 PM")
	ev.StartSec = tS.Hour()*3600 + tS.Minute()*60 + tS.Second()
	return ev, nil
}

// --- People ---

func (s *Store) CountPeople() (int, error) {
	var n int
	return n, s.rdb.QueryRow(`SELECT COUNT(*) FROM people`).Scan(&n)
}

func (s *Store) ListPeople() ([]models.Person, error) {
	out, err := queryAll(s.rdb, scanPerson, `SELECT id, name, role, avatar_path, embedding_json, muted, blur_exports FROM people ORDER BY name ASC`)
	if err != nil || len(out) == 0 {
		return out, err
	}
	idxByID := make(map[string]int, len(out))
	for i := range out {
		out[i].LastSeen = "Never"
		idxByID[out[i].ID] = i
	}
	if agg, err := s.rdb.Query(`SELECT person_id, COUNT(*), MAX(start_ms) FROM events WHERE person_id != '' GROUP BY person_id`); err == nil {
		for agg.Next() {
			var pid string
			var cnt int
			var lastMS sql.NullInt64
			if agg.Scan(&pid, &cnt, &lastMS) == nil {
				if idx, ok := idxByID[pid]; ok {
					out[idx].SightingsCount = cnt
					if lastMS.Valid && lastMS.Int64 > 0 {
						out[idx].LastSeen = relativeTime(time.UnixMilli(lastMS.Int64))
					}
				}
			}
		}
		agg.Close()
	}
	if rec, err := s.rdb.Query(`SELECT person_id, id, camera_id, cam_name FROM (SELECT e.person_id, e.id, e.camera_id, COALESCE(c.name, e.camera_id) AS cam_name, ROW_NUMBER() OVER (PARTITION BY e.person_id ORDER BY e.start_ms DESC) AS rn FROM events e LEFT JOIN cameras c ON c.id = e.camera_id WHERE e.person_id != '') WHERE rn <= 5 ORDER BY person_id, rn`); err == nil {
		for rec.Next() {
			var pid, eid, cid, cname string
			if rec.Scan(&pid, &eid, &cid, &cname) == nil {
				if idx, ok := idxByID[pid]; ok {
					if out[idx].LastCameraID == "" {
						out[idx].LastCameraID, out[idx].LastCameraName = cid, cname
					}
					out[idx].RecentEventIDs = append(out[idx].RecentEventIDs, eid)
				}
			}
		}
		rec.Close()
	}
	return out, nil
}

func (s *Store) GetPerson(id string) (*models.Person, error) {
	return queryOne(s.rdb, scanPerson, `SELECT id, name, role, avatar_path, embedding_json, muted, blur_exports FROM people WHERE id = ?`, id)
}

func scanPerson(sc scanner) (models.Person, error) {
	var p models.Person
	var embJ string
	var muted, blur int
	if err := sc.Scan(&p.ID, &p.Name, &p.Role, &p.AvatarPath, &embJ, &muted, &blur); err != nil {
		return p, err
	}
	p.ShortName = p.Name
	if parts := strings.Fields(p.Name); len(parts) > 0 {
		p.ShortName = parts[0]
	}
	p.Avatar, p.RecentEventIDs = "/api/v1/people/"+p.ID+"/avatar", []string{}
	_ = json.Unmarshal([]byte(embJ), &p.Embedding)
	if len(p.Embedding) > 0 {
		p.EmbeddingCount = 1
	}
	p.Muted, p.MuteAlertsWhenHome = muted != 0, muted != 0
	p.BlurExports, p.AutoBlurInExports = blur != 0, blur != 0
	return p, nil
}

func (s *Store) UpsertPerson(p *models.Person) error {
	emb := p.Embedding
	if emb == nil {
		emb = []float64{}
	}
	embB, _ := json.Marshal(emb)
	_, err := s.db.Exec(
		`INSERT INTO people (id, name, role, avatar_path, embedding_json, muted, blur_exports) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET name=excluded.name, role=excluded.role, avatar_path=CASE WHEN excluded.avatar_path != '' THEN excluded.avatar_path ELSE people.avatar_path END, embedding_json=CASE WHEN excluded.embedding_json != '[]' THEN excluded.embedding_json ELSE people.embedding_json END, muted=excluded.muted, blur_exports=excluded.blur_exports`,
		p.ID, p.Name, p.Role, p.AvatarPath, string(embB), btoi(p.Muted || p.MuteAlertsWhenHome), btoi(p.BlurExports || p.AutoBlurInExports),
	)
	return err
}

// --- Exports ---

func (s *Store) InsertExport(ex *models.ExportRecord) error {
	if ex.CreatedAt == "" {
		ex.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.Exec(`INSERT INTO exports (`+exportCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, ex.ID, ex.CameraID, ex.Filename, ex.FilePath, ex.SizeBytes, ex.FromMS, ex.ToMS, ex.CreatedAt)
	return err
}

func scanExport(sc scanner) (models.ExportRecord, error) {
	var ex models.ExportRecord
	if err := sc.Scan(&ex.ID, &ex.CameraID, &ex.Filename, &ex.FilePath, &ex.SizeBytes, &ex.FromMS, &ex.ToMS, &ex.CreatedAt); err != nil {
		return ex, err
	}
	ex.DownloadURL = "/api/v1/exports/" + ex.ID + "/download"
	ex.DurationSec = int((ex.ToMS - ex.FromMS) / 1000)
	ex.FromTimeStr = time.UnixMilli(ex.FromMS).Local().Format("3:04:05 PM")
	ex.ToTimeStr = time.UnixMilli(ex.ToMS).Local().Format("3:04:05 PM")
	return ex, nil
}

func (s *Store) GetExport(id string) (*models.ExportRecord, error) {
	return queryOne(s.rdb, scanExport, `SELECT `+exportCols+` FROM exports WHERE id = ?`, id)
}

func inPlaceholders[T string | int64](vals []T) (string, []any) {
	ph, args := make([]string, len(vals)), make([]any, len(vals))
	for i, v := range vals {
		ph[i], args[i] = "?", v
	}
	return strings.Join(ph, ","), args
}

func btoi(v bool) int {
	if v {
		return 1
	}
	return 0
}

func relativeTime(t time.Time) string {
	switch d := time.Since(t); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}
