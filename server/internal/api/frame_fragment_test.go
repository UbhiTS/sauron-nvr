package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"sauron-nvr/internal/models"
	"sauron-nvr/internal/recorder"
)

func TestFrameFragment(t *testing.T) {
	ffmpeg, err := exec.LookPath(firstNonEmpty(os.Getenv("SAURON_FFMPEG_BIN"), "ffmpeg"))
	if err != nil {
		t.Skip("FFmpeg required to generate recorder fixtures")
	}
	for _, codec := range []string{"libx264", "libx265"} {
		t.Run(codec, func(t *testing.T) {
			s, _, dir := setupTestServer(t, &models.HardwareProfile{})
			s.cfg.FFmpegBin = ffmpeg
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			path := filepath.Join(dir, "test.mp4")
			args := []string{"-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=10:duration=8"}
			if codec == "libx265" {
				args = append(args, "-f", "lavfi", "-i", "anullsrc=r=48000:cl=mono:d=8", "-c:a", "aac", "-x265-params", "pools=none:log-level=error:bframes=0")
			}
			args = append(args, "-c:v", codec, "-threads", "1", "-g", "20", "-preset", "ultrafast",
				"-movflags", "+frag_keyframe+empty_moov+default_base_moof", path)
			if out, err := exec.CommandContext(ctx, ffmpeg, args...).CombinedOutput(); err != nil {
				if bytes.Contains(out, []byte("Unknown encoder")) {
					t.Skipf("missing %s encoder", codec)
				}
				t.Fatalf("generating fixture: %v %s", err, out)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			pick := func(b []byte) *recorder.FrameInput {
				return recorder.FrameFragment(bytes.NewReader(b), int64(len(b)), 5)
			}
			r := pick(b)
			if r == nil {
				t.Fatal("missing indexed frame")
			}
			part, err := io.ReadAll(r)
			if err != nil || len(part) > len(b)/2 || bytes.Count(part, []byte("moof")) != 1 {
				t.Fatalf("expected a single fragment, got %d/%d bytes: %v", len(part), len(b), err)
			}
			// Compare to the last frame at or before 5s in a full sequential decode.
			want, err := exec.CommandContext(ctx, ffmpeg, "-loglevel", "error", "-threads", "1", "-i", path,
				"-an", "-frames:v", "1", "-vf", "select='lte(t,5)',reverse,scale=128:-2", "-q:v", "6", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1").Output()
			if err != nil || len(want) < 64 {
				t.Fatalf("reference decode failed: %v", err)
			}
			if got := s.indexedFrame(ctx, path, 5, 128, nil); !bytes.Equal(got, want) {
				t.Fatalf("indexed preview differs from sequential decode: got %d bytes, expected %d", len(got), len(want))
			}
			// Withhold the entire second GOP until the first JPEG reaches
			// the caller. Encoder or muxer buffering would deadlock this pair.
			pair := recorder.FramePair(bytes.NewReader(b), int64(len(b)), 5, 2)
			if pair == nil || pair.Next == 0 {
				t.Fatal("expected consecutive GOPs")
			}
			both, err := io.ReadAll(pair)
			if err != nil || len(both) <= len(part) || !bytes.HasPrefix(both, part) {
				t.Fatal("invalid paired input")
			}
			r2, w2 := io.Pipe()
			defer r2.Close()
			stop := time.AfterFunc(2*time.Second, func() { _ = w2.Close() })
			defer stop.Stop()
			pair.Reader = io.MultiReader(bytes.NewReader(part), r2)
			burst := &frameBurst{publish: func([]byte) {
				go func() {
					_, _ = w2.Write(both[len(part):])
					_ = w2.Close()
				}()
			}}
			if first, second := s.decodePair(ctx, pair, 128, burst); !bytes.Equal(first, want) || len(second) < 64 {
				t.Fatal("first preview blocked waiting for second GOP")
			}
			// The first two requests miss. The third reuses the second's
			// decoder, including when it has to cross a GOP boundary.
			for _, start := range []int{3, 4} {
				group := "burst|" + strconv.Itoa(start) + "|128|"
				for sec := start; sec <= start+2; sec++ {
					frame, state := s.recordedFrame(ctx, group+strconv.Itoa(sec), path, sec, 128)
					if frame == nil || (state == "hit") != (sec == start+2) {
						t.Fatalf("request %d at %ds returned %q, missing frame %t", sec-start, sec, state, frame == nil)
					}
					if ref := s.indexedFrame(ctx, path, sec, 128, nil); !bytes.Equal(frame.data, ref) {
						t.Fatalf("paired preview differs from single decode at %ds, got %d bytes vs %d", sec, len(frame.data), len(ref))
					}
				}
			}
			for _, pos := range []int{len(b) - 4, bytes.Index(b, []byte("tfra")) + 8,
				bytes.Index(b, []byte("tfra")) + 28 + 19*2, bytes.Index(b, []byte("mdhd")) + 16} {
				bad := bytes.Clone(b)
				binary.BigEndian.PutUint32(bad[pos:], 0xffffffff)
				if pick(bad) != nil {
					t.Fatalf("accepted corrupted index at byte %d", pos)
				}
			}
			if pick(b[:len(b)-1]) != nil {
				t.Fatal("accepted missing trailer")
			}
			// Faststart substreams lack tfra. Keep the original keyframe seek
			// rather than guessing timestamps for a second image.
			flat := filepath.Join(dir, "flat.mp4")
			if out, err := exec.CommandContext(ctx, ffmpeg, recorder.BuildFaststartRemuxArgs(path, flat, codec == "libx265")...).CombinedOutput(); err != nil {
				t.Fatalf("remux: %v %s", err, out)
			}
			for _, sec := range []int{4, 5, 6} {
				got, state := s.recordedFrame(ctx, "flat|128|"+strconv.Itoa(sec), flat, sec, 128)
				ref, err := s.decodeFrame(ctx, flat, nil, sec, 128)
				if err != nil || state != "miss" || got == nil || !bytes.Equal(got.data, ref) {
					t.Fatalf("faststart seek at %ds changed: %q %v", sec, state, err)
				}
			}
			if err := os.Truncate(path, int64(bytes.LastIndex(b, []byte("mfra"))-4)); err != nil {
				t.Fatal(err)
			}
			if fallback, err := s.extractRecordedFrame(ctx, path, 5, 128, nil); err != nil || len(fallback) < 64 {
				t.Fatalf("fallback on unindexed segment failed: %v", err)
			}
		})
	}
}
