package recorder

import (
	"context"
	"io"
	"os"
	"sync"
	"time"
)

// PlaybackIndex shares only the small, immutable sample tables between HEAD
// and range requests. Never hold an open recording or cache any video bytes.
type PlaybackIndex struct {
	passiveDone        chan struct{}
	mu                 sync.Mutex
	slots              chan struct{}
	cached             []playbackEntry
	used               int
	pending            map[string]chan struct{}
	warmer             *playbackWarmer
	foreground         int
	idleAfter          time.Time
	cancelWarm         context.CancelFunc
	memoryHits, builds uint64
}

type playbackEntry struct {
	path     string
	file     os.FileInfo
	header   []byte
	created  time.Time
	active   bool
	sec      int
	identity [32]byte
}

type prefixedFile struct {
	header []byte
	source io.ReaderAt
}

func (f prefixedFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, io.EOF
	}
	var n int
	if off < int64(len(f.header)) {
		n = copy(p, f.header[off:])
		if n == len(p) {
			return n, nil
		}
	}
	m, err := f.source.ReadAt(p[n:], off+int64(n)-int64(len(f.header)))
	return n + m, err
}

func (e playbackEntry) reader(f *os.File) io.ReadSeeker {
	return io.NewSectionReader(prefixedFile{e.header, f}, 0, int64(len(e.header))+e.file.Size())
}

// Open builds a range-addressable movie for the recorder's fragmented files.
// A nil result with no error requests the compatibility remux path.
func (p *PlaybackIndex) Open(ctx context.Context, f *os.File, st os.FileInfo, sec int, resume bool) (io.ReadSeeker, error) {
	defer p.Foreground()()
	return p.open(ctx, f, st, sec, resume, false)
}

func (p *PlaybackIndex) open(ctx context.Context, f *os.File, st os.FileInfo, sec int, resume, passive bool) (io.ReadSeeker, error) {
	key := f.Name()
	e := playbackEntry{path: key, file: st, sec: sec, active: time.Since(st.ModTime()) < playbackSettle}
	p.mu.Lock()
	w := p.warmer
	p.mu.Unlock()
	if w != nil && w.ctx.Err() == nil && !e.active && mainMovie(key) {
		e.identity = headerIdentity(f, st)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p.mu.Lock()
		if p.slots == nil {
			p.slots = make(chan struct{}, 2)
			p.pending = make(map[string]chan struct{})
		}
		for i := len(p.cached) - 1; i >= 0; i-- {
			cached := p.cached[i]
			if cached.path != key || !os.SameFile(cached.file, st) {
				continue
			}
			unchanged := st.Size() == cached.file.Size() && st.ModTime().Equal(cached.file.ModTime()) && cached.identity == e.identity
			// A growing recording is append-only. Keep subsequent ranges on
			// the snapshot chosen for this seek even after more GOPs arrive.
			sameSeek := cached.active && cached.sec == sec && st.Size() > cached.file.Size() &&
				(resume || time.Since(cached.created) < activeSnapTTL)
			if unchanged && (!cached.active || cached.sec == sec) || sameSeek {
				p.memoryHits++
				p.mu.Unlock()
				return cached.reader(f), nil
			}
		}
		if wait := p.pending[key]; wait != nil {
			p.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-wait:
				continue
			}
		}
		p.pending[key] = make(chan struct{})
		p.mu.Unlock()
		break
	}
	defer func() {
		p.mu.Lock()
		close(p.pending[key])
		delete(p.pending, key)
		p.mu.Unlock()
	}()
	persist := e.identity != [32]byte{}
	if persist {
		if e.header = w.load(e); e.header != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !passive {
				p.remember(e)
			}
			return e.reader(f), nil
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	}
	init, tracks, err := readFragments(ctx, f, st.Size(), e.active)
	if err == errFragment {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.header = progressiveHeader(init, tracks, st.Size())
	if len(e.header) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.builds++
	p.mu.Unlock()
	if persist && len(e.header) <= maxDiskHeader {
		if cap(e.header) > maxDiskHeader {
			e.header = append([]byte(nil), e.header...)
		}
		select {
		case w.writes <- e:
		default:
			w.dropped.Add(1)
		}
	}
	if !passive {
		p.remember(e)
	}
	return e.reader(f), nil
}

func (p *PlaybackIndex) remember(e playbackEntry) {
	e.created = time.Now()
	const limit = 8 << 20
	if cap(e.header) <= limit {
		p.mu.Lock()
		for len(p.cached) >= 64 || p.used+cap(e.header) > limit {
			p.used -= cap(p.cached[0].header)
			p.cached[0] = playbackEntry{}
			p.cached = p.cached[1:]
		}
		p.used += cap(e.header)
		p.cached = append(p.cached, e)
		p.mu.Unlock()
	}
}
