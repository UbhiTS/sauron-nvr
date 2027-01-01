package recorder

import (
	"bytes"
	"encoding/binary"
	"io"
)

// FrameInput contains the movie initialization followed by one or two video
// fragments. Next is zero unless a second, later sample was indexed.
type FrameInput struct {
	io.Reader
	Sample, Next int
}

// FrameFragment selects the last video sample at or before the request.
// Only accept the recorder's closed, video-first, default-base-is-moof layout.
// All other files go through normal FFmpeg seeking. Three bounded reads avoid
// walking every fragment of a multi-minute recording on a cold disk.
func FrameFragment(src io.ReaderAt, size int64, sec int) *FrameInput {
	return FramePair(src, size, sec, 0)
}

// FramePair optionally includes a nearby second sample for a forward scrub.
// A missing or unsupported next fragment never invalidates the first sample.
func FramePair(src io.ReaderAt, size int64, sec, step int) *FrameInput {
	u32, u64 := binary.BigEndian.Uint32, binary.BigEndian.Uint64
	if size < 64 || sec < 0 || sec > 86400 {
		return nil
	}
	buf := make([]byte, min(size, 8192))
	if _, err := src.ReadAt(buf, size-int64(len(buf))); err != nil {
		return nil
	}
	footer := buf[len(buf)-16:]
	n := int(u32(footer[12:]))
	if string(footer[4:8]) != "mfro" || u32(footer) != 16 || n < 48 || n > len(buf) {
		return nil
	}
	mfra := buf[len(buf)-n:]
	if int(u32(mfra)) != n || string(mfra[4:8]) != "mfra" {
		return nil
	}
	// Version 1, 64-bit timestamps and offsets, one-byte traf/trun/sample numbers.
	tfra := childPayload(mfra[8:], "tfra")
	if len(tfra) < 35 || u32(tfra) != 1<<24 || u32(tfra[8:]) != 0 ||
		uint64(u32(tfra[12:]))*19 != uint64(len(tfra)-16) || u64(tfra[16:]) != 0 {
		return nil
	}
	initSize := u64(tfra[24:])
	if initSize < 16 || initSize > uint64(len(buf)) {
		return nil
	}
	init := make([]byte, initSize)
	if _, err := src.ReadAt(init, 0); err != nil {
		return nil
	}
	moov := childPayload(init, "moov")
	if len(childPayload(init, "ftyp"))+len(moov)+16 != len(init) || childPayload(moov, "mvex") == nil {
		return nil
	}
	trak := childPayload(moov, "trak")
	tkhd, mdia := childPayload(trak, "tkhd"), childPayload(trak, "mdia")
	mdhd, hdlr := childPayload(mdia, "mdhd"), childPayload(mdia, "hdlr")
	if len(tkhd) < 16 || tkhd[0] != 0 || u32(tkhd[12:]) != u32(tfra[4:]) ||
		len(hdlr) < 12 || string(hdlr[8:12]) != "vide" || len(mdhd) < 16 || mdhd[0] != 0 {
		return nil
	}
	scale := uint64(u32(mdhd[12:]))
	target := uint64(sec) * scale
	entry := tfra[16:]
	for len(entry) > 19 && u64(entry[19:]) <= target {
		entry = entry[19:]
	}
	end := uint64(size) - uint64(n)
	if scale == 0 || scale > 1e9 || target-u64(entry) > 10*scale {
		return nil
	}
	trackID := u32(tfra[4:])
	// readFrameGroup reuses the footer buffer that backs entry.
	var adjacent [19]byte
	if step > 0 && len(entry) >= 38 {
		copy(adjacent[:], entry[19:38])
		if len(entry) >= 57 && u64(entry[38:]) <= target+uint64(step)*scale {
			step = 0 // Would need to traverse multiple GOPs.
		}
	}
	g := readFrameGroup(src, buf, entry, initSize, end, trackID)
	i := g.sampleAt(target)
	if i < 0 {
		return nil
	}
	input := &FrameInput{Reader: io.MultiReader(bytes.NewReader(init), g.reader), Sample: i}
	if step < 1 || step > 2 || g.size > 4<<20 {
		return input
	}
	target += uint64(step) * scale
	if target < g.endTime {
		if j := g.sampleAt(target); j > i && j-i <= 64 && (len(entry) < 38 || u64(adjacent[:]) > target) {
			input.Next = j
		}
	} else if u64(adjacent[:]) == g.endTime && u64(adjacent[8:]) == g.end {
		// Cross at most one GOP boundary, with no timestamp or byte gaps.
		next := readFrameGroup(src, make([]byte, 8192), adjacent[:], g.end, end, trackID)
		if j := next.sampleAt(target); j >= 0 && next.size <= 4<<20 && len(g.run.samples)+j-i <= 64 {
			input.Reader = io.MultiReader(input.Reader, next.reader)
			input.Next = len(g.run.samples) + j
		}
	}
	return input
}

type frameGroup struct {
	reader             io.Reader
	run                fragmentRun
	size, end, endTime uint64
}

func (g *frameGroup) sampleAt(target uint64) int {
	if g == nil || target < g.run.decodeTime || target >= g.endTime {
		return -1
	}
	ts := g.run.decodeTime
	for i, s := range g.run.samples {
		ts += uint64(s.duration)
		if ts > target {
			return i
		}
	}
	return -1
}

func readFrameGroup(src io.ReaderAt, buf, entry []byte, minStart, end uint64, trackID uint32) *frameGroup {
	u32, u64 := binary.BigEndian.Uint32, binary.BigEndian.Uint64
	start, timestamp := u64(entry[8:]), u64(entry)
	if start < minStart || start >= end || string(entry[16:19]) != "\x01\x01\x01" {
		return nil
	}
	buf = buf[:min(uint64(len(buf)), end-start)]
	if len(buf) < 16 {
		return nil
	}
	if _, err := src.ReadAt(buf, int64(start)); err != nil {
		return nil
	}
	m := int(u32(buf))
	if m < 8 || m > len(buf)-8 || string(buf[4:8]) != "moof" || string(buf[m+4:m+8]) != "mdat" {
		return nil
	}
	traf := childPayload(buf[8:m], "traf")
	id, run, mediaBytes, ok := parseFragmentRun(traf, int64(m+8), 2048)
	dataSize := uint64(u32(buf[m:]))
	total := uint64(m) + dataSize
	if !ok || id != trackID || run.decodeTime != timestamp || run.samples[0].flags&0x10000 != 0 ||
		dataSize < uint64(mediaBytes)+8 || total > end-start || total > 32<<20 {
		return nil
	}
	// A reordered stream needs normal FFmpeg seeking. Only use sequential
	// frame numbers when presentation time equals decode time.
	for _, s := range run.samples {
		if s.cts != 0 {
			return nil
		}
		timestamp += uint64(s.duration)
	}
	prefix := buf[:min(uint64(len(buf)), total)]
	reader := io.MultiReader(bytes.NewReader(prefix),
		io.NewSectionReader(src, int64(start)+int64(len(prefix)), int64(total)-int64(len(prefix))))
	return &frameGroup{reader, run, total, start + total, timestamp}
}
