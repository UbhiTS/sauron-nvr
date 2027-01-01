package recorder

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"sauron-nvr/internal/models"
)

// Only the live poller owns these cursors. A growing file doesn't change its
// directory's mtime, so steady-state polling stats just the directory and file.
type liveTip struct {
	path            string
	dirMod, checked time.Time
}

func (tip liveTip) refresh(dir string, now, day time.Time, warm *PlaybackIndex) (liveTip, error) {
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return liveTip{}, err
	}
	// Check again after the first second for filesystems with coarse mtime.
	if tip.dirMod.Equal(st.ModTime()) && tip.checked.Sub(tip.dirMod) >= time.Second && !now.Before(tip.checked) && now.Sub(tip.checked) < 30*time.Second {
		return tip, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return liveTip{}, err
	}
	backfill := warm != nil && tip.path == "" && filepath.Base(dir) != "sub"
	tip = liveTip{dirMod: st.ModTime(), checked: now}
	latest := "23-59-59"
	if day == now {
		latest = now.Format("15-04-05")
	}
	cutoff := now.Add(-15 * time.Minute)
	oldest := "00-00-00"
	if cutoff.Day() == day.Day() {
		oldest = cutoff.Format("15-04-05")
	}
	// ReadDir sorts by filename. Ignore future timestamps after a clock correction.
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Type().IsRegular() && strings.EqualFold(filepath.Ext(e.Name()), ".mp4") && reTime.MatchString(e.Name()) && e.Name()[:8] <= latest {
			if tip.path == "" {
				tip.path = filepath.Join(dir, e.Name())
				if !backfill {
					break
				}
				if info, err := e.Info(); err != nil || now.Sub(info.ModTime()) < playbackSettle {
					continue
				}
			}
			warm.schedule(filepath.Join(dir, e.Name()))
			if e.Name()[:8] <= oldest {
				break
			}
		}
	}
	return tip, nil
}

func (m *Manager) indexLive(now time.Time, previous map[string]liveTip) map[string]liveTip {
	m.mu.Lock()
	root, segMin := m.recordingDir, m.segmentMin
	m.mu.Unlock()
	b := m.newIndexBatch(root, segMin, true, now)
	next := make(map[string]liveTip, len(previous))
	days := []time.Time{now}
	if now.Hour() == 0 && now.Minute() < 15 {
		days = append(days, now.AddDate(0, 0, -1))
	}
	for _, day := range days {
		dayDir := filepath.Join(root, day.Format("2006/01/02"))
		cameras, err := os.ReadDir(dayDir)
		if err != nil {
			b.readError(err)
			continue
		}
		for _, camera := range cameras {
			if !camera.IsDir() {
				continue
			}
			camDir := filepath.Join(dayDir, camera.Name())
			for _, dir := range []string{camDir, filepath.Join(camDir, "sub")} {
				if b.ctx.Err() != nil {
					return next
				}
				warmer := m.playback.Load()
				tip, err := previous[dir].refresh(dir, now, day, warmer)
				if err != nil {
					b.readError(err)
					continue
				}
				// Pick up the final write on the outgoing file as well.
				if old := previous[dir].path; old != "" && old != tip.path {
					b.readError(b.add(old, nil))
					warmer.schedule(old)
				}
				if day != now && previous[dir].checked.Day() == day.Day() && tip.checked.Day() == now.Day() {
					warmer.schedule(tip.path) // final file of the previous day
				}
				next[dir] = tip
				if tip.path != "" {
					b.readError(b.add(tip.path, nil))
				}
			}
		}
	}
	if err := b.finish(); err != nil && b.ctx.Err() == nil {
		log.Printf("[recorder] indexing live files: %v", err)
	}
	return next
}

type indexCandidate struct {
	seg           models.Segment
	before, state indexedFileState
	reuse         bool
}

type indexBatch struct {
	m                      *Manager
	ctx                    context.Context
	root, today, yesterday string
	duration               time.Duration
	epoch                  uint64
	incremental            bool
	backfill               bool
	now                    time.Time
	pending                []indexCandidate
	firstErr               error
	result                 RebuildResult
	cameras                map[string]bool
}

func (m *Manager) newIndexBatch(root string, segMin int, incremental bool, now time.Time) *indexBatch {
	m.mu.Lock()
	ctx, epoch := m.ctx, m.indexEpoch
	m.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if segMin < 1 {
		segMin = 5
	}
	return &indexBatch{m: m, ctx: ctx, root: root, epoch: epoch, duration: time.Duration(segMin) * time.Minute, incremental: incremental,
		now: now, today: now.Format(time.DateOnly), yesterday: now.AddDate(0, 0, -1).Format(time.DateOnly),
		cameras: map[string]bool{}, result: RebuildResult{OK: true, CamerasFound: []string{}}}
}

func (m *Manager) scanDirectoryTree(root, walkRoot string, segMin int, incremental bool) (*RebuildResult, error) {
	b := m.newIndexBatch(root, segMin, incremental, time.Now())
	b.backfill = incremental
	savedDir := filepath.Join(root, "saved")
	err := filepath.WalkDir(walkRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return b.readError(err)
		}
		if err := b.ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if path == savedDir {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".sauron-faststart.tmp") {
			if info, err := d.Info(); err == nil && b.now.Sub(info.ModTime()) > 5*time.Minute {
				_ = os.Remove(path)
			}
		} else if strings.EqualFold(filepath.Ext(d.Name()), ".mp4") {
			return b.add(path, d)
		}
		return nil
	})
	if err == nil {
		err = b.finish()
	}
	if err != nil {
		return nil, err
	}
	for cid := range b.cameras {
		b.result.CamerasFound = append(b.result.CamerasFound, cid)
	}
	sort.Strings(b.result.CamerasFound)
	return &b.result, nil
}

// A manual rebuild must never prune after an incomplete walk. Background
// scans leave a failed file eligible for retry and continue with other cameras.
func (b *indexBatch) readError(err error) error {
	if !b.incremental {
		return err
	}
	if b.firstErr == nil && err != nil && !os.IsNotExist(err) {
		b.firstErr = err
	}
	return nil
}

func (b *indexBatch) add(path string, entry os.DirEntry) error {
	b.result.ScannedFiles++
	m := b.m
	m.mu.Lock()
	before, seen := m.indexedFiles[path]
	m.mu.Unlock()
	var info os.FileInfo
	var err error
	if entry == nil {
		info, err = os.Lstat(path)
	} else {
		info, err = entry.Info()
		// Some platforms return the metadata captured at directory listing
		// time. A live poll may have observed growth since that listing.
		if err == nil && seen && (info.Size() != before.size || info.ModTime().UnixNano() < before.modNano) {
			info, err = os.Lstat(path)
		}
	}
	if err != nil {
		return b.readError(err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}
	state := indexedFileState{size: info.Size(), modNano: info.ModTime().UnixNano()}
	if b.incremental && seen && before.size == state.size && before.modNano == state.modNano {
		return nil
	}
	rel, err := filepath.Rel(b.root, path)
	if err != nil {
		return b.readError(err)
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	tier := "main"
	if len(parts) == 6 && parts[4] == "sub" {
		tier = "sub"
	} else if len(parts) != 5 {
		return nil
	}
	name := parts[len(parts)-1]
	if !reTime.MatchString(name) {
		return nil
	}
	dateISO, camID := strings.Join(parts[:3], "-"), parts[3]
	start, err := time.ParseInLocation("2006-01-02 15-04-05", dateISO+" "+name[:8], b.now.Location())
	if err != nil {
		return nil
	}
	// A new file can have the same (coarse) mtime as its start. Do not
	// advertise an entire future recording before the first fragment lands.
	// ffmpeg -segment_atclocktime uses local wall time, including half-hour offsets.
	wall := time.Duration(start.Hour()*3600+start.Minute()*60+start.Second()) * time.Second
	boundary := start.Add(b.duration - wall%b.duration)
	endMS := max(start.UnixMilli(), min(info.ModTime().UnixMilli(), boundary.UnixMilli()))

	b.cameras[camID] = true
	key := camID + ":" + tier
	m.mu.Lock()
	if info.ModTime().After(m.lastSegmentWrite[key]) {
		m.lastSegmentWrite[key] = info.ModTime()
	}
	m.mu.Unlock()
	seg := models.Segment{CameraID: camID, DateISO: dateISO, StartMS: start.UnixMilli(), EndMS: endMS,
		FilePath: path, SizeBytes: state.size, Tier: tier}
	// Appended fragments retain the same initialization box.
	if b.incremental && state.size > before.size && state.modNano >= before.modNano {
		seg.Codec, state.fragmentCodec = before.fragmentCodec, before.fragmentCodec
	}
	b.pending = append(b.pending, indexCandidate{seg: seg, before: before, state: state})
	if len(b.pending) >= 256 {
		return b.flush()
	}
	return nil
}

func (b *indexBatch) finish() error {
	if err := b.flush(); err != nil {
		return err
	}
	return b.firstErr
}

func (b *indexBatch) flush() error {
	if len(b.pending) == 0 {
		return nil
	}
	batch := b.pending
	b.pending = b.pending[:0]
	m := b.m
	var paths []string
	for _, p := range batch {
		if b.incremental && p.before.size == 0 {
			paths = append(paths, p.seg.FilePath)
		}
	}
	existing, err := m.store.SegmentsByPath(paths)
	if err != nil {
		return err
	}
	ready := batch[:0]
	for i, p := range batch {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		if b.backfill && len(existing) < len(batch) && i%16 == 0 && m.playback.Load().busy() {
			select {
			case <-b.ctx.Done():
				return b.ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
		if err := p.inspect(existing[p.seg.FilePath]); err != nil {
			if err := b.readError(err); err != nil {
				return err
			}
			continue
		}
		ready = append(ready, p)
	}
	return b.commit(ready)
}

func (p *indexCandidate) inspect(old models.Segment) error {
	s := &p.seg
	if old.SizeBytes == s.SizeBytes && old.StartMS == s.StartMS && old.EndMS == s.EndMS &&
		old.Tier == s.Tier && old.CameraID == s.CameraID && old.DateISO == s.DateISO && old.Codec != "" {
		p.reuse = true
		return nil
	}
	if s.Codec == "" {
		info, err := InspectMP4(s.FilePath)
		if err != nil {
			return err
		}
		s.Codec = info.Codec
		if info.IsFragmented {
			p.state.fragmentCodec = info.Codec
		}
		if s.Codec == "" {
			s.Codec = "h264"
		}
		p.state.finalized = info.Valid && !info.NeedsFaststartRemux()
	}
	h := sha1.Sum([]byte(s.FilePath))
	s.ID = "seg-" + hex.EncodeToString(h[:8])
	return nil
}

func (b *indexBatch) commit(ready []indexCandidate) error {
	if len(ready) == 0 {
		return nil
	}
	m := b.m
	// Never hold this lock during disk reads. A live poll may have committed
	// a newer version while the backfill was inspecting the rest of the batch.
	m.indexWriteMu.Lock()
	defer m.indexWriteMu.Unlock()
	var updates []models.Segment
	var raced []string
	publish := ready[:0]
	m.mu.Lock()
	if b.epoch != m.indexEpoch || (b.root != "" && b.root != m.recordingDir) {
		m.mu.Unlock()
		return fmt.Errorf("recording storage changed during indexing")
	}
	for _, p := range ready {
		current := m.indexedFiles[p.seg.FilePath]
		if current != p.before && current.modNano >= p.state.modNano &&
			(b.incremental || current.modNano != p.state.modNano || current.size != p.state.size) {
			if !b.incremental {
				raced = append(raced, p.seg.FilePath)
			}
			continue
		}
		if !p.reuse {
			updates = append(updates, p.seg)
		}
		if p.seg.DateISO == b.today || p.seg.DateISO == b.yesterday {
			publish = append(publish, p)
		}
	}
	m.mu.Unlock()
	// Reconciliation must mark even concurrently refreshed paths as seen.
	if len(raced) > 0 {
		fresh, err := m.store.SegmentsByPath(raced)
		if err != nil {
			return err
		}
		if len(fresh) != len(raced) {
			return fmt.Errorf("recordings changed during rebuild")
		}
		for _, seg := range fresh {
			updates = append(updates, seg)
		}
	}
	if err := m.store.UpsertSegmentsBatch(updates); err != nil {
		return fmt.Errorf("index segments: %w", err)
	}
	m.mu.Lock()
	for _, p := range publish {
		m.indexedFiles[p.seg.FilePath] = p.state
	}
	m.mu.Unlock()
	b.result.IndexedSegments += len(updates)
	return nil
}
