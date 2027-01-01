package recorder

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testMovie() []byte {
	h := mp4Header{}
	h.box("ftyp", []byte("iso6\x00\x00\x00\x01iso6"))
	moov := h.begin("moov")
	hd := h.box("mvhd", make([]byte, 100))
	binary.BigEndian.PutUint32(h[hd+12:], 1000)
	tr := h.begin("trak")
	tk := h.box("tkhd", make([]byte, 84))
	binary.BigEndian.PutUint32(h[tk+12:], 1)
	md := h.begin("mdia")
	mh := h.box("mdhd", make([]byte, 24))
	binary.BigEndian.PutUint32(h[mh+12:], 15360)
	hd = h.box("hdlr", make([]byte, 24))
	copy(h[hd+8:], "vide")
	mi := h.begin("minf")
	h.box("vmhd", make([]byte, 12))
	h.box("dinf", make([]byte, 16))
	st := h.begin("stbl")
	sd := h.begin("stsd")
	h.words(0, 1)
	h.box("hev1", make([]byte, 78))
	for _, pos := range []int{sd, st, mi, md, tr, moov} {
		h.finish(pos)
	}
	return h
}

func TestPlaybackSnapshots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "live.mp4")
	first := append(testMovie(), testFragment(videoChunk())...)
	if err := os.WriteFile(path, first, 0600); err != nil {
		t.Fatal(err)
	}
	var cache PlaybackIndex
	read := func(sec int, resume bool) []byte {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		r, err := cache.Open(context.Background(), f, st, sec, resume)
		if err != nil || r == nil {
			t.Fatalf("index unavailable: %v", err)
		}
		content, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return content
	}
	snapshot := read(10, false)
	if !bytes.HasSuffix(snapshot, first) || !bytes.Contains(snapshot[:len(snapshot)-len(first)], []byte("hvc1")) {
		t.Fatal("bad snapshot")
	}
	cache.cached[0].created = time.Now().Add(-time.Minute)
	next := videoChunk()
	next.tfdt = fragmentBox("tfdt", 0, 1997)
	more := testFragment(next)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(more); err != nil {
		t.Fatal(err)
	}
	f.Close()
	grown := read(11, false)
	if len(grown) <= len(snapshot) || !bytes.Equal(snapshot, read(10, true)) || !bytes.Equal(grown, read(11, true)) {
		t.Fatal("switched snapshots during playback")
	}
	for i := 0; i < 100; i++ {
		read(100+i, false)
	}
	if len(cache.cached) > 64 || cache.used > 8<<20 || len(cache.pending) != 0 {
		t.Fatal("unbounded cache")
	}
}

func TestProgressiveRejectsBadTimeline(t *testing.T) {
	movie := testMovie()
	tracks := map[uint32][]fragmentRun{1: {{offset: 1024, samples: []fragmentSample{{size: 42, duration: 1000}}}}}
	if progressiveHeader(movie, tracks, 2000) == nil {
		t.Fatal("rejected complete sample")
	}
	for i := 0; i < len(movie); i++ {
		if progressiveHeader(movie[:i], tracks, 2000) != nil {
			t.Fatal("accepted partial moov")
		}
	}
	tracks[1][0].decodeTime = 3
	if progressiveHeader(movie, tracks, 2000) != nil {
		t.Fatal("accepted displaced timeline")
	}
}
