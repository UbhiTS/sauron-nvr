package recorder

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
)

func fragmentBox(name string, words ...uint32) []byte {
	var p []byte
	for _, w := range words {
		p = binary.BigEndian.AppendUint32(p, w)
	}
	return makeMP4Box(name, p)
}

type testChunk struct {
	tfhd, tfdt, trun []byte
	size             int
}

// Assign data offsets after assembling the moof, as the muxer does.
func testFragment(chunks ...testChunk) []byte {
	body := fragmentBox("mfhd", 0, 1)
	var offsets []int
	for _, c := range chunks {
		offsets = append(offsets, 8+len(body)+8+len(c.tfhd)+len(c.tfdt)+16)
		body = append(body, makeMP4Box("traf", bytes.Join([][]byte{c.tfhd, c.tfdt, c.trun}, nil))...)
	}
	moof := makeMP4Box("moof", body)
	size := 0
	for i, c := range chunks {
		binary.BigEndian.PutUint32(moof[offsets[i]:], uint32(len(moof)+8+size))
		size += c.size
	}
	return append(moof, makeMP4Box("mdat", make([]byte, size))...)
}

func fragmentInit() []byte {
	return append(fragmentBox("ftyp", 0, 0), fragmentBox("moov", 0)...)
}

func videoChunk() testChunk {
	return testChunk{fragmentBox("tfhd", 0x020038, 1, 922, 14, 0x01010000),
		fragmentBox("tfdt", 1<<24, 0, 0), fragmentBox("trun", 0x305, 2, 0, 0x02000000, 922, 14, 1075, 9), 23}
}

func TestReadFragments(t *testing.T) {
	audio := testChunk{fragmentBox("tfhd", 0x020038, 2, 1024, 4, 0x02000000),
		fragmentBox("tfdt", 0, 0), fragmentBox("trun", 0x301, 2, 0, 1, 7, 1919, 5), 12}
	header := fragmentInit()
	first := testFragment(videoChunk(), audio)
	audio.tfdt = fragmentBox("tfdt", 0, 1920)
	audio.trun = fragmentBox("trun", 1, 3, 0)
	last := testFragment(audio)
	mfra := makeMP4Box("mfra", fragmentBox("mfro", 0, 24))
	file := bytes.Join([][]byte{header, first, last, mfra}, nil)
	init, tracks, err := readFragments(context.Background(), bytes.NewReader(file), int64(len(file)), false)
	if err != nil || !bytes.Equal(init, header) || len(tracks) != 2 || len(tracks[1]) != 1 || len(tracks[2]) != 2 {
		t.Fatalf("init/track mismatch: %v, tracks %v", err, tracks)
	}
	video, a, b := tracks[1][0], tracks[2][0], tracks[2][1]
	if video.offset != int64(len(header)+len(first)-35) || a.offset != video.offset+23 || b.offset != int64(len(file)-len(mfra)-12) ||
		!slices.Equal(video.samples, []fragmentSample{{922, 14, 0x02000000, 0}, {1075, 9, 0x01010000, 0}}) ||
		!slices.Equal(a.samples, []fragmentSample{{1, 7, 0x02000000, 0}, {1919, 5, 0x02000000, 0}}) ||
		b.decodeTime != 1920 || len(b.samples) != 3 || b.samples[2] != (fragmentSample{1024, 4, 0x02000000, 0}) {
		t.Fatalf("incorrect data offsets or samples: %+v", tracks)
	}
}

func TestGrowingFragmentTail(t *testing.T) {
	first := testFragment(videoChunk())
	header := fragmentInit()
	file := bytes.Join([][]byte{header, first, first}, nil)
	for tail := 1; tail < len(first); tail++ {
		size := int64(len(header) + len(first) + tail)
		if _, _, err := readFragments(context.Background(), bytes.NewReader(file), size, false); err == nil {
			t.Fatalf("accepted %d-byte partial tail", tail)
		}
		_, tracks, err := readFragments(context.Background(), bytes.NewReader(file), size, true)
		if err != nil || len(tracks[1]) != 1 {
			t.Fatalf("lost previous pair at %d-byte tail: %v", tail, err)
		}
		if _, _, err := readFragments(context.Background(), bytes.NewReader(file), int64(len(header)+tail), true); err == nil {
			t.Fatalf("exposed unfinished first pair at %d bytes", tail)
		}
	}
}

func TestRejectUnsupportedFragments(t *testing.T) {
	file := append(fragmentInit(), testFragment(videoChunk())...)
	for _, bad := range []struct {
		box   string
		field int
		value uint32
	}{
		{"ftyp", -1, 1}, {"moov", -1, 0}, {"moof", -1, 1 << 30}, {"traf", -1, 4},
		{"tfhd", 1, 0}, {"tfhd", 0, 0x38}, {"tfdt", 0, 2 << 24},
		{"trun", 0, 0x307}, {"trun", 1, 1 << 30}, {"trun", 2, 0xffffffff}, {"trun", 3, 0x80000000},
		{"trun", 4, 0}, {"trun", 5, 8}, {"trun", 5, 0xffffffff}, {"mdat", -1, 0},
	} {
		b := bytes.Clone(file)
		binary.BigEndian.PutUint32(b[bytes.Index(b, []byte(bad.box))+4+bad.field*4:], bad.value)
		if _, _, err := readFragments(context.Background(), bytes.NewReader(b), int64(len(b)), false); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

type fragmentCounter struct {
	*bytes.Reader
	calls, read int
}

func (c *fragmentCounter) ReadAt(p []byte, off int64) (int, error) {
	c.calls++
	c.read += len(p)
	return c.Reader.ReadAt(p, off)
}

func TestFragmentReadBound(t *testing.T) {
	c := videoChunk()
	c.tfdt = fragmentBox("tfdt", 1<<24, 1, 2)
	c.size = 1 << 20
	c.trun = fragmentBox("trun", 0x01000f01, 1, 0, 900, uint32(c.size), 0x02000000, 45)
	file := append(fragmentInit(), testFragment(c)...)
	r := &fragmentCounter{Reader: bytes.NewReader(file)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := readFragments(ctx, r, int64(len(file)), false); !errors.Is(err, context.Canceled) || r.calls != 0 {
		t.Fatalf("cancel ignored: %v", err)
	}
	_, tracks, err := readFragments(context.Background(), r, int64(len(file)), false)
	if err != nil || tracks[1][0].samples[0].cts != 45 || tracks[1][0].decodeTime != 1<<32+2 || r.read > 8192 || r.calls > 4 {
		t.Fatalf("unexpected read: %d bytes in %d calls, %v", r.read, r.calls, err)
	}
	if _, _, err := readFragments(context.Background(), bytes.NewReader(file[:len(file)-1]), int64(len(file)), false); err == nil {
		t.Fatal("accepted a truncated file after stat")
	}
	binary.BigEndian.PutUint32(file[bytes.Index(file, []byte("trun"))+28:], 0xffffffff)
	if _, _, err := readFragments(context.Background(), r, int64(len(file)), false); err == nil {
		t.Fatal("accepted signed negative CTS")
	}
}

func TestLargeFragmentMetadata(t *testing.T) {
	c := videoChunk()
	words := []uint32{0x201, 500, 0}
	for i := 0; i < 500; i++ {
		words = append(words, 2)
	}
	c.trun = fragmentBox("trun", words...)
	c.size = 1000
	file := append(fragmentInit(), testFragment(c)...)
	_, tracks, err := readFragments(context.Background(), bytes.NewReader(file), int64(len(file)), false)
	if err != nil || len(tracks[1][0].samples) != 500 {
		t.Fatalf("large trun rejected: %v", err)
	}
}
