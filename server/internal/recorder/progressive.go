package recorder

import (
	"encoding/binary"
	"math"
)

// The recorder writes fragmented MP4 for crash safety. For native playback expose
// a flat MP4 without moving the samples. A single mdat wraps the original file.
// Its old box headers are just padding between chunks addressed by stco.
// Only handle our known FFmpeg layout. Other inputs use the regular remuxer.
type mp4Header []byte

func (h *mp4Header) words(values ...uint32) {
	for _, v := range values {
		*h = binary.BigEndian.AppendUint32(*h, v)
	}
}

func (h *mp4Header) begin(name string) int {
	pos := len(*h)
	h.words(0)
	*h = append(*h, name...)
	return pos
}
func (h *mp4Header) finish(pos int) {
	binary.BigEndian.PutUint32((*h)[pos:], uint32(len(*h)-pos))
}

func (h *mp4Header) box(name string, payload []byte) int {
	pos := h.begin(name)
	*h = append(*h, payload...)
	h.finish(pos)
	return pos + 8
}

func childPayload(data []byte, want string) []byte {
	for len(data) > 0 {
		name, body, rest, ok := splitBox(data)
		if !ok {
			return nil
		}
		if name == want {
			return body
		}
		data = rest
	}
	return nil
}

func progressiveHeader(init []byte, tracks map[uint32][]fragmentRun, size int64) []byte {
	name, ftyp, tail, ok := splitBox(init)
	if !ok || name != "ftyp" || size <= 0 || size > math.MaxUint32-8 {
		return nil
	}
	name, movie, rest, ok := splitBox(tail)
	if !ok || name != "moov" || len(rest) != 0 || len(tracks) < 1 || len(tracks) > 2 {
		return nil
	}
	mvhd := childPayload(movie, "mvhd")
	if len(mvhd) < 100 || mvhd[0] != 0 {
		return nil
	}
	scale := binary.BigEndian.Uint32(mvhd[12:])
	if scale == 0 {
		return nil
	}

	// Reserve once for the common case (stsz plus variable stts).
	estimate := len(init) + 4096
	for _, runs := range tracks {
		for _, r := range runs {
			estimate += 12*len(r.samples) + 16
		}
	}
	h := make(mp4Header, 0, estimate)
	h.box("ftyp", ftyp)
	start := h.begin("moov")
	durationPos := h.box("mvhd", mvhd) + 16
	var duration uint32
	var offsets []int
	var video, audio bool
	for len(movie) > 0 {
		typ, trak, rest, ok := splitBox(movie)
		if !ok {
			return nil
		}
		movie = rest
		if typ != "trak" {
			continue
		}
		tkhd := childPayload(trak, "tkhd")
		mdia := childPayload(trak, "mdia")
		mdhd := childPayload(mdia, "mdhd")
		minf := childPayload(mdia, "minf")
		hdlr := childPayload(mdia, "hdlr")
		dinf := childPayload(minf, "dinf")
		stsd := childPayload(childPayload(minf, "stbl"), "stsd")
		if len(tkhd) < 84 || tkhd[0] != 0 || len(mdhd) < 24 || mdhd[0] != 0 || len(hdlr) < 24 ||
			len(dinf) == 0 || len(stsd) < 16 || binary.BigEndian.Uint32(stsd[4:]) != 1 || childPayload(trak, "edts") != nil {
			return nil
		}
		codec, _, left, ok := splitBox(stsd[8:])
		if !ok || len(left) != 0 {
			return nil
		}
		mediaHeader := "vmhd"
		switch {
		case string(hdlr[8:12]) == "vide" && !video && (codec == "avc1" || codec == "hev1" || codec == "hvc1"):
			video = true
		case string(hdlr[8:12]) == "soun" && !audio && codec == "mp4a":
			audio = true
			mediaHeader = "smhd"
		default:
			return nil
		}
		mh := childPayload(minf, mediaHeader)
		runs := tracks[binary.BigEndian.Uint32(tkhd[12:])]
		rate := uint64(binary.BigEndian.Uint32(mdhd[12:]))
		if len(mh) == 0 || len(runs) == 0 || rate == 0 {
			return nil
		}
		var ticks uint64
		for _, r := range runs {
			if len(r.samples) == 0 || ticks != r.decodeTime {
				return nil
			}
			for _, s := range r.samples {
				if s.duration == 0 || s.size == 0 {
					return nil
				}
				ticks += uint64(s.duration)
			}
		}
		if ticks > math.MaxUint32 {
			return nil
		}
		movieTicks := (ticks*uint64(scale) + rate - 1) / rate
		if movieTicks > math.MaxUint32 {
			return nil
		}
		duration = max(duration, uint32(movieTicks))

		tr := h.begin("trak")
		td := h.box("tkhd", tkhd) + 20
		binary.BigEndian.PutUint32(h[td:], uint32(movieTicks))
		md := h.begin("mdia")
		mt := h.box("mdhd", mdhd) + 16
		binary.BigEndian.PutUint32(h[mt:], uint32(ticks))
		h.box("hdlr", hdlr)
		mi := h.begin("minf")
		h.box(mediaHeader, mh)
		h.box("dinf", dinf)
		st := h.begin("stbl")
		sd := h.box("stsd", stsd)
		if codec == "hev1" {
			copy(h[sd+12:], "hvc1")
		}
		offsets = append(offsets, h.sampleTables(runs)...)
		h.finish(st)
		h.finish(mi)
		h.finish(md)
		h.finish(tr)
	}
	if !video || audio != (len(tracks) == 2) {
		return nil
	}
	binary.BigEndian.PutUint32(h[durationPos:], duration)
	h.finish(start)
	h.words(uint32(size + 8))
	h = append(h, "mdat"...)
	if size+int64(len(h)) > math.MaxUint32 {
		return nil
	}
	for _, pos := range offsets {
		off := binary.BigEndian.Uint32(h[pos:])
		binary.BigEndian.PutUint32(h[pos:], off+uint32(len(h)))
	}
	return h
}

// Each trun is one contiguous chunk. Compress repeated timing values and
// samples-per-chunk entries, and omit the sync table for all-keyframe audio.
func (h *mp4Header) sampleTables(runs []fragmentRun) []int {
	var count, sync uint32
	var hasCTS bool
	for _, r := range runs {
		for _, s := range r.samples {
			count++
			if s.flags&0x10000 == 0 {
				sync++
			}
			hasCTS = hasCTS || s.cts != 0
		}
	}
	for _, name := range []string{"stts", "ctts"} {
		if name == "ctts" && !hasCTS {
			continue
		}
		p := h.begin(name)
		h.words(0, 0)
		var prev, reps uint32
		for _, r := range runs {
			for _, s := range r.samples {
				value := s.duration
				if name == "ctts" {
					value = s.cts
				}
				if reps != 0 && value != prev {
					h.words(reps, prev)
					reps = 0
				}
				prev = value
				reps++
			}
		}
		h.words(reps, prev)
		binary.BigEndian.PutUint32((*h)[p+12:], uint32((len(*h)-p-16)/8))
		h.finish(p)
	}
	if sync < count {
		p := h.begin("stss")
		h.words(0, sync)
		var i uint32
		for _, r := range runs {
			for _, s := range r.samples {
				i++
				if s.flags&0x10000 == 0 {
					h.words(i)
				}
			}
		}
		h.finish(p)
	}
	p := h.begin("stsc")
	h.words(0, 0)
	last := 0
	for i, r := range runs {
		if n := len(r.samples); n != last {
			h.words(uint32(i+1), uint32(n), 1)
			last = n
		}
	}
	binary.BigEndian.PutUint32((*h)[p+12:], uint32((len(*h)-p-16)/12))
	h.finish(p)
	p = h.begin("stsz")
	h.words(0, 0, count)
	for _, r := range runs {
		for _, s := range r.samples {
			h.words(s.size)
		}
	}
	h.finish(p)
	p = h.begin("stco")
	h.words(0, uint32(len(runs)))
	offsets := make([]int, 0, len(runs))
	for _, r := range runs {
		offsets = append(offsets, len(*h))
		h.words(uint32(r.offset))
	}
	h.finish(p)
	return offsets
}
