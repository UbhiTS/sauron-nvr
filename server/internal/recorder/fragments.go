package recorder

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/bits"
)

type fragmentRun struct {
	offset     int64
	decodeTime uint64
	samples    []fragmentSample
}

type fragmentSample struct {
	duration, size, flags, cts uint32
}

var errFragment = errors.New("unsupported or incomplete recording fragment")

// splitBox accepts the explicit 32-bit sizes written by the recording muxer.
func splitBox(data []byte) (name string, payload, rest []byte, ok bool) {
	if len(data) < 8 {
		return
	}
	n := binary.BigEndian.Uint32(data)
	if n < 8 || uint64(n) > uint64(len(data)) {
		return
	}
	return string(data[4:8]), data[8:n], data[n:], true
}

// readFragments handles the recorder's default-base-is-moof layout only. Walk
// by box size, including a possible audio-only tail missing from video tfra.
// One short read normally covers the complete moof and following mdat header.
func readFragments(ctx context.Context, src io.ReaderAt, size int64, growing bool) (init []byte, tracks map[uint32][]fragmentRun, err error) {
	const (
		maxBox      = 256 << 10
		maxMetadata = 8 << 20
		maxPairs    = 4096
		maxSamples  = 512 << 10
	)
	tracks = make(map[uint32][]fragmentRun, 2)
	buf := make([]byte, 1536)
	ahead, budget, remaining := 1536, maxMetadata, maxSamples
	var pairs int
	want := "ftyp"
scan:
	for off := int64(0); off < size; {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		left := size - off
		if left < 8 {
			if growing {
				break
			}
			return nil, nil, errFragment
		}
		b := buf[:min(left, int64(ahead))]
		if _, err := src.ReadAt(b, off); err != nil {
			return nil, nil, err
		}
		name, n := string(b[4:8]), int64(binary.BigEndian.Uint32(b))
		if (name != want && !(name == "mfra" && pairs > 0)) || n < 8 || n > maxBox {
			return nil, nil, errFragment
		}
		need := n
		if name == "moof" {
			need += 8
		}
		if need > left {
			if growing {
				break
			}
			return nil, nil, errFragment
		}
		budget -= int(need)
		if budget < 0 {
			return nil, nil, errFragment
		}
		if need > int64(len(b)) {
			if need > int64(cap(buf)) {
				buf = make([]byte, need)
				copy(buf, b)
			}
			if _, err := src.ReadAt(buf[len(b):need], off+int64(len(b))); err != nil {
				return nil, nil, err
			}
			b = buf[:need]
		}
		switch name {
		case "ftyp", "moov":
			init = append(init, b[:n]...)
			want = "moov"
			if name == "moov" {
				want = "moof"
			}
		case "mfra":
			if n != left || n < 24 || binary.BigEndian.Uint32(b[n-16:]) != 16 ||
				string(b[n-12:n-8]) != "mfro" || int64(binary.BigEndian.Uint32(b[n-4:])) != n {
				return nil, nil, errFragment
			}
		case "moof":
			mdat := int64(binary.BigEndian.Uint32(b[n:]))
			if pairs >= maxPairs || string(b[n+4:n+8]) != "mdat" || mdat < 8 {
				return nil, nil, errFragment
			}
			if mdat > left-n {
				if growing {
					break scan
				}
				return nil, nil, errFragment
			}
			// A file without an mfra trailer has no subsequent metadata read
			// to catch a stale size if the last payload was truncated.
			if n+mdat == left && int64(len(b)) < left {
				if _, err := src.ReadAt(buf[:1], size-1); err != nil {
					return nil, nil, err
				}
			}
			kind, mfhd, trafs, ok := splitBox(b[8:n])
			if !ok || kind != "mfhd" || len(mfhd) != 8 || binary.BigEndian.Uint32(mfhd) != 0 || len(trafs) == 0 {
				return nil, nil, errFragment
			}
			cursor, end := off+need, off+n+mdat
			var firstID uint32
			for len(trafs) > 0 {
				kind, traf, rest, ok := splitBox(trafs)
				if !ok || kind != "traf" {
					return nil, nil, errFragment
				}
				id, run, bytes, ok := parseFragmentRun(traf, cursor-off, remaining)
				if !ok || id == firstID || (firstID != 0 && len(rest) != 0) || bytes > end-cursor {
					return nil, nil, errFragment
				}
				firstID = id
				run.offset = cursor
				tracks[id] = append(tracks[id], run)
				if len(tracks) > 2 {
					return nil, nil, errFragment
				}
				remaining -= len(run.samples)
				cursor += bytes
				trafs = rest
			}
			if cursor != end {
				return nil, nil, errFragment
			}
			pairs++
			ahead = 1536
			if need <= 512 {
				ahead = 512
			}
			n += mdat
		}
		off += n
	}
	if len(tracks) == 0 {
		return nil, nil, errFragment
	}
	return init, tracks, nil
}

// The caller checks the lengths of all optional fields before reading any.
func fragmentWord(data *[]byte, present bool, fallback uint32) uint32 {
	if !present {
		return fallback
	}
	v := binary.BigEndian.Uint32(*data)
	*data = (*data)[4:]
	return v
}

// One contiguous chunk per track. The muxer stores defaults in tfhd, then
// overrides duration, size, flags and composition offsets with trun fields.
func parseFragmentRun(traf []byte, offset int64, remaining int) (id uint32, run fragmentRun, bytes int64, ok bool) {
	u32 := binary.BigEndian.Uint32
	kind, tfhd, rest, valid := splitBox(traf)
	if !valid || kind != "tfhd" || len(tfhd) < 8 {
		return
	}
	flags := u32(tfhd)
	id = u32(tfhd[4:])
	if id == 0 || flags&^0x38 != 0x020000 || len(tfhd) != 8+4*bits.OnesCount32(flags&0x38) {
		return
	}
	tfhd = tfhd[8:]
	duration := fragmentWord(&tfhd, flags&8 != 0, 0)
	size := fragmentWord(&tfhd, flags&16 != 0, 0)
	defaultFlags := fragmentWord(&tfhd, flags&32 != 0, 0)
	kind, tfdt, rest, valid := splitBox(rest)
	if !valid || kind != "tfdt" {
		return
	}
	switch {
	case len(tfdt) == 12 && u32(tfdt) == 1<<24:
		run.decodeTime = binary.BigEndian.Uint64(tfdt[4:])
	case len(tfdt) == 8 && u32(tfdt) == 0:
		run.decodeTime = uint64(u32(tfdt[4:]))
	default:
		return
	}
	kind, trun, rest, valid := splitBox(rest)
	if !valid || kind != "trun" || len(rest) != 0 || len(trun) < 12 {
		return
	}
	f, count := u32(trun), u32(trun[4:])
	if f&^0x01000f04 != 1 || offset > math.MaxInt32 || int64(u32(trun[8:])) != offset ||
		count == 0 || count > 16384 || int(count) > remaining {
		return
	}
	trun = trun[12:]
	first := defaultFlags
	if f&4 != 0 {
		if f&0x400 != 0 || len(trun) < 4 {
			return
		}
		first = u32(trun)
		trun = trun[4:]
	}
	if len(trun) != int(count)*4*bits.OnesCount32(f&0xf00) ||
		(flags&32 == 0 && f&0x400 == 0 && !(count == 1 && f&4 != 0)) {
		return
	}
	run.samples = make([]fragmentSample, count)
	for i := range run.samples {
		s := fragmentSample{
			duration: fragmentWord(&trun, f&0x100 != 0, duration),
			size:     fragmentWord(&trun, f&0x200 != 0, size),
			flags:    fragmentWord(&trun, f&0x400 != 0, first),
			cts:      fragmentWord(&trun, f&0x800 != 0, 0),
		}
		first = defaultFlags
		if s.duration == 0 || s.size == 0 || s.flags&0xf0000000 != 0 || s.cts > math.MaxInt32 {
			return
		}
		bytes += int64(s.size)
		run.samples[i] = s
	}
	return id, run, bytes, true
}
