package recorder

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	remuxFailCooldown = 10 * time.Minute
	activeSnapTTL     = 4 * time.Second
)

// MP4Info holds fast box-level inspection results (reads only MP4 headers, zero ffprobe spawn).
type MP4Info struct {
	IsFragmented, IsHEVC, HasHVC1Tag, MoovAfterMdat, Valid bool
	Codec                                                  string
}

// Each reader borrows only the metadata scratch space it needs, capped at 512 KiB.
var moovBuffers = sync.Pool{New: func() any { return new([]byte) }}

// InspectMP4 inspects top-level MP4 atoms and the moov box without spawning ffprobe.
func InspectMP4(path string) (MP4Info, error) {
	var info MP4Info
	f, err := os.Open(path)
	if err != nil {
		return info, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return info, err
	}
	return InspectOpenMP4(f, st.Size())
}

// InspectOpenMP4 probes the same file descriptor that will serve the ranges.
func InspectOpenMP4(f *os.File, fileSize int64) (MP4Info, error) {
	var info MP4Info
	seenMdat := false
	var hdr [16]byte
	for boxes, off := 0, int64(0); off+8 <= fileSize && boxes < 512; boxes++ {
		if _, err := f.ReadAt(hdr[:8], off); err != nil {
			return info, err
		}
		sz, typ, hdrLen := int64(binary.BigEndian.Uint32(hdr[0:4])), string(hdr[4:8]), int64(8)
		if sz == 1 {
			if off+16 > fileSize {
				break
			}
			if _, err := f.ReadAt(hdr[8:], off+8); err != nil {
				return info, err
			}
			sz, hdrLen = int64(binary.BigEndian.Uint64(hdr[8:16])), 16
		} else if sz == 0 {
			sz = fileSize - off
		}
		if sz < hdrLen || sz > fileSize-off {
			break
		}
		switch typ {
		case "ftyp":
			info.Valid = true
		case "mdat":
			seenMdat = true
		case "moof":
			info.IsFragmented = true
			if info.Codec != "" {
				return info, nil
			}
		case "moov":
			info.Valid = true
			info.MoovAfterMdat = info.MoovAfterMdat || seenMdat
			if rLen := min(sz-hdrLen, 512*1024); rLen > 0 {
				p := moovBuffers.Get().(*[]byte)
				if int64(cap(*p)) < rLen {
					*p = make([]byte, rLen)
				}
				buf := (*p)[:rLen]
				_, err := f.ReadAt(buf, off+hdrLen)
				switch {
				case err != nil:
					moovBuffers.Put(p)
					return info, err
				case bytes.Contains(buf, []byte("hvc1")):
					info.IsHEVC, info.HasHVC1Tag, info.Codec = true, true, "hevc"
				case bytes.Contains(buf, []byte("hev1")):
					info.IsHEVC, info.Codec = true, "hevc"
				case bytes.Contains(buf, []byte("avc1")), bytes.Contains(buf, []byte("avc3")):
					info.Codec = "h264"
				}
				moovBuffers.Put(p)
			}
		}
		off += sz
	}
	return info, nil
}

// NeedsFaststartRemux returns true if an MP4 is fragmented, HEVC 'hev1', or non-faststart (moov after mdat).
func (i MP4Info) NeedsFaststartRemux() bool {
	return i.IsFragmented || (i.IsHEVC && !i.HasHVC1Tag) || i.MoovAfterMdat
}

// BuildFaststartRemuxArgs builds zero-CPU (-c copy) faststart MP4 remux args, tagging HEVC as hvc1.
func BuildFaststartRemuxArgs(inPath, outPath string, isHEVC bool) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-i", inPath, "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy"}
	if isHEVC {
		args = append(args, "-tag:v", "hvc1")
	}
	return append(args, "-movflags", "+faststart", "-f", "mp4", outPath)
}

type remuxFlight struct {
	done    chan struct{}
	outPath string
	err     error
}

type activeSnapEntry struct {
	path      string
	createdAt time.Time
}

// ActiveSnapDir returns the private scratch directory used for active-segment faststart remux snapshots.
func (m *Manager) ActiveSnapDir() string {
	if m != nil && m.cfg != nil && m.cfg.DataDir != "" {
		return filepath.Join(m.cfg.DataDir, "active-play")
	}
	return filepath.Join(os.TempDir(), "sauron-active-play")
}

// CleanupActiveSnaps sweeps stale temporary remux files and expired remuxFailed entries (maxAge=0 cleans all on boot).
func (m *Manager) CleanupActiveSnaps(maxAge time.Duration) {
	dir := m.ActiveSnapDir()
	m.remuxMu.Lock()
	activePaths := map[string]bool{}
	for k, v := range m.activeSnaps {
		if maxAge == 0 || time.Since(v.createdAt) > maxAge {
			_ = os.Remove(v.path)
			delete(m.activeSnaps, k)
		} else {
			activePaths[v.path] = true
		}
	}
	for k, ts := range m.remuxFailed {
		if maxAge == 0 || time.Since(ts) >= remuxFailCooldown {
			delete(m.remuxFailed, k)
		}
	}
	m.remuxMu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	now := time.Now()
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if activePaths[p] {
			continue
		}
		if maxAge == 0 {
			_ = os.Remove(p)
		} else if st, sErr := e.Info(); sErr == nil && now.Sub(st.ModTime()) > maxAge {
			_ = os.Remove(p)
		}
	}
}

// EnsurePlayableMP4 guarantees a seekable non-fragmented faststart (+hvc1 for HEVC) MP4 for segPath.
func (m *Manager) EnsurePlayableMP4(ctx context.Context, segPath string) (string, MP4Info, error) {
	stat, err := os.Stat(segPath)
	if err != nil {
		return "", MP4Info{}, err
	}
	info, _ := InspectMP4(segPath)
	if !info.NeedsFaststartRemux() {
		return segPath, info, nil
	}
	ffmpegBin := m.cfg.FFmpegBin
	if ffmpegBin == "" {
		ffmpegBin = "ffmpeg"
	}
	if m.remuxCmd == nil {
		if _, err := exec.LookPath(ffmpegBin); err != nil {
			return segPath, info, nil
		}
	}
	isActive := time.Since(stat.ModTime()) < 18*time.Second
	flightKey := segPath
	if isActive {
		flightKey = "active:" + segPath
	}

	m.remuxMu.Lock()
	if m.remuxFlights == nil {
		m.remuxFlights = map[string]*remuxFlight{}
	}
	if m.activeSnaps == nil {
		m.activeSnaps = map[string]activeSnapEntry{}
	}
	if m.remuxFailed == nil {
		m.remuxFailed = map[string]time.Time{}
	}
	if !isActive {
		if failedAt, bad := m.remuxFailed[segPath]; bad && time.Since(failedAt) < remuxFailCooldown {
			m.remuxMu.Unlock()
			return segPath, info, nil
		}
	} else if ent, ok := m.activeSnaps[segPath]; ok && time.Since(ent.createdAt) < activeSnapTTL {
		if st, sErr := os.Stat(ent.path); sErr == nil && st.Size() > 0 {
			m.remuxMu.Unlock()
			return ent.path, info, nil
		}
	}
	if fl, inFlight := m.remuxFlights[flightKey]; inFlight {
		m.remuxMu.Unlock()
		select {
		case <-fl.done:
			if fl.err != nil {
				return segPath, info, nil
			}
			return fl.outPath, info, nil
		case <-ctx.Done():
			return "", info, ctx.Err()
		}
	}
	fl := &remuxFlight{done: make(chan struct{})}
	m.remuxFlights[flightKey] = fl
	m.remuxMu.Unlock()

	var outPath string
	var rErr error
	acquired := false
	if m.remuxSem != nil {
		select {
		case m.remuxSem <- struct{}{}:
			acquired = true
		case <-ctx.Done():
			rErr = ctx.Err()
		}
	}
	if rErr == nil {
		remuxCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		if isActive {
			outPath, rErr = m.remuxActiveSnapshot(remuxCtx, ffmpegBin, segPath, info.IsHEVC)
		} else {
			outPath, rErr = m.remuxClosedInPlace(remuxCtx, ffmpegBin, segPath, stat.ModTime(), info.IsHEVC)
		}
		cancel()
		if acquired {
			<-m.remuxSem
		}
	}

	m.remuxMu.Lock()
	if rErr == nil {
		m.remuxOK.Add(1)
		delete(m.remuxFailed, segPath)
		if isActive && outPath != "" {
			if prev, exists := m.activeSnaps[segPath]; exists && prev.path != outPath {
				_ = os.Remove(prev.path) // Immediately unlink superseded temp file (open FDs remain valid on POSIX)
			}
			m.activeSnaps[segPath] = activeSnapEntry{path: outPath, createdAt: time.Now()}
			for k, v := range m.activeSnaps {
				if time.Since(v.createdAt) > 90*time.Second {
					_ = os.Remove(v.path)
					delete(m.activeSnaps, k)
				}
			}
		}
	} else {
		m.remuxFail.Add(1)
		if !isActive && rErr != context.Canceled && rErr != context.DeadlineExceeded {
			m.remuxFailed[segPath] = time.Now()
		}
	}
	fl.outPath, fl.err = outPath, rErr
	close(fl.done)
	delete(m.remuxFlights, flightKey)
	m.remuxMu.Unlock()

	if rErr != nil {
		if ctx.Err() != nil {
			return "", info, ctx.Err()
		}
		log.Printf("[recorder] faststart remux fallback for %s: %v", filepath.Base(segPath), rErr)
		return segPath, info, nil
	}
	info.IsFragmented, info.MoovAfterMdat = false, false
	if info.IsHEVC {
		info.HasHVC1Tag = true
	}
	return outPath, info, nil
}

func (m *Manager) runRemux(ctx context.Context, ffmpegBin string, args []string) ([]byte, error) {
	if m.remuxCmd != nil {
		return m.remuxCmd(ctx, ffmpegBin, args...)
	}
	cmd := exec.CommandContext(ctx, ffmpegBin, args...)
	out := &tailBuffer{max: 16 * 1024}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = out, out, 4*time.Second
	err := cmd.Run()
	return []byte(out.String()), err
}

func (m *Manager) remuxClosedInPlace(ctx context.Context, ffmpegBin, segPath string, origModTime time.Time, isHEVC bool) (string, error) {
	tmp := segPath + ".sauron-faststart.tmp"
	_ = os.Remove(tmp)
	out, err := m.runRemux(ctx, ffmpegBin, BuildFaststartRemuxArgs(segPath, tmp, isHEVC))
	if err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("ffmpeg remux failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if st, err := os.Stat(tmp); err != nil || st.Size() < 256 {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("remux output invalid")
	}
	_ = os.Chtimes(tmp, origModTime, origModTime)
	if err := os.Rename(tmp, segPath); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("atomic replace failed: %w", err)
	}
	return segPath, nil
}

func (m *Manager) remuxActiveSnapshot(ctx context.Context, ffmpegBin, segPath string, isHEVC bool) (string, error) {
	dir := m.ActiveSnapDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	h := sha1.Sum([]byte(segPath))
	outPath := filepath.Join(dir, fmt.Sprintf("%s-%d.mp4", hex.EncodeToString(h[:6]), time.Now().UnixMilli()))
	out, err := m.runRemux(ctx, ffmpegBin, BuildFaststartRemuxArgs(segPath, outPath, isHEVC))
	if err != nil {
		_ = os.Remove(outPath)
		return "", fmt.Errorf("active snapshot remux failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if st, err := os.Stat(outPath); err != nil || st.Size() < 256 {
		_ = os.Remove(outPath)
		return "", fmt.Errorf("active snapshot invalid")
	}
	return outPath, nil
}
