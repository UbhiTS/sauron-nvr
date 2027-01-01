package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"sauron-nvr/internal/models"
)

func TestPrepareRecording(t *testing.T) {
	s, h, _ := setupTestServer(t, &models.HardwareProfile{})
	s.playback.Start(context.Background(), s.cfg.DataDir, s.rec)
	defer s.playback.Stop()
	start := time.Date(2026, 1, 15, 0, 0, 0, 0, time.Local)
	for i, id := range []string{"current", "next"} {
		path := filepath.Join(s.cfg.RecordingDir, id+".mp4")
		if err := os.WriteFile(path, []byte("unsupported media"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := s.store.UpsertSegment(models.Segment{ID: id, CameraID: "cam", DateISO: start.Format(time.DateOnly),
			StartMS: start.UnixMilli() + int64(i)*300000, EndMS: start.UnixMilli() + int64(i+1)*300000, FilePath: path, Tier: "main"}); err != nil {
			t.Fatal(err)
		}
	}
	for query, status := range map[string]int{"": 400, "camera=cam&date=bad": 400,
		"camera=cam&date=2026-01-15&sec=298": 204, "camera=cam&tier=sub": 204, "camera=missing": 204} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/recordings/prepare?"+query, nil))
		if w.Code != status || status == 204 && (w.Body.Len() > 0 || w.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("prepare %q status %d, headers %v", query, w.Code, w.Header())
		}
	}
}

func TestIndexedRecordingPlayback(t *testing.T) {
	ffmpeg, err := exec.LookPath(firstNonEmpty(os.Getenv("SAURON_FFMPEG_BIN"), "ffmpeg"))
	if err != nil {
		t.Skip("FFmpeg required to generate recorder fixtures")
	}
	for _, encoder := range []string{"libx264", "libx265"} {
		t.Run(encoder, func(t *testing.T) {
			s, h, dir := setupTestServer(t, &models.HardwareProfile{})
			s.cfg.FFmpegBin = ffmpeg
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			source := filepath.Join(s.cfg.RecordingDir, "test.mp4")
			codec, tag := "h264", "avc1"
			args := []string{"-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=10:duration=8"}
			if encoder == "libx265" {
				codec, tag = "hevc", "hvc1"
				args = append(args, "-f", "lavfi", "-i", "sine=frequency=997:sample_rate=48000:duration=8", "-c:a", "aac", "-x265-params", "pools=none:log-level=error:bframes=0")
			}
			args = append(args, "-c:v", encoder, "-threads", "1", "-g", "20", "-preset", "ultrafast", "-movflags", "+frag_keyframe+empty_moov+default_base_moof", source)
			if out, err := exec.CommandContext(ctx, ffmpeg, args...).CombinedOutput(); err != nil {
				if bytes.Contains(out, []byte("Unknown encoder")) {
					t.Skipf("missing %s encoder", encoder)
				}
				t.Fatalf("generating fixture: %v %s", err, out)
			}
			raw, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(source)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Date(2026, 1, 15, 0, 0, 0, 0, time.Local)
			if err := s.store.UpsertSegment(models.Segment{ID: "clip", CameraID: "cam", DateISO: start.Format(time.DateOnly),
				StartMS: start.UnixMilli(), EndMS: start.Add(8 * time.Second).UnixMilli(), FilePath: source, SizeBytes: before.Size(), Codec: codec, Tier: "main"}); err != nil {
				t.Fatal(err)
			}
			request := func(method, rng string) *httptest.ResponseRecorder {
				t.Helper()
				r := httptest.NewRequest(method, "/api/v1/recordings/play?camera=cam&date=2026-01-15&sec=5", nil)
				status := 200
				if rng != "" {
					r.Header.Set("Range", "bytes="+rng)
					status = 206
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != status || w.Header().Get("X-Sauron-Playback") != "indexed" ||
					w.Header().Get("X-Sauron-Seek-Offset-Sec") != "5" || w.Header().Get("X-Sauron-Codec") != codec {
					t.Fatalf("%s %s: status %d, headers %v", method, rng, w.Code, w.Header())
				}
				return w
			}
			// Start with a cold Range request, as a native video element can.
			first := request("GET", "0-127")
			head := request("HEAD", "")
			body := request("GET", "").Body.Bytes()
			size := strconv.Itoa(len(body))
			if head.Body.Len() != 0 || head.Header().Get("Content-Length") != size || !bytes.HasSuffix(body, raw) ||
				first.Header().Get("Content-Range") != "bytes 0-127/"+size || len(body) < 128 || !bytes.Equal(first.Body.Bytes(), body[:128]) {
				t.Fatal("initial range, HEAD and complete recording disagree")
			}
			header := body[:len(body)-len(raw)]
			mvhd, stsd := bytes.Index(header, []byte("mvhd")), bytes.Index(header, []byte("stsd"))
			if mvhd < 0 || len(header)-mvhd < 24 || stsd < 0 || len(header)-stsd < 20 || string(header[stsd+16:stsd+20]) != tag {
				t.Fatalf("missing movie header or %s tag", tag)
			}
			scale, dur := binary.BigEndian.Uint32(header[mvhd+16:]), binary.BigEndian.Uint32(header[mvhd+20:])
			if scale == 0 || dur < 8*scale || dur > 8*scale+scale/4 {
				t.Fatalf("invalid movie duration %d/%d", dur, scale)
			}
			for _, off := range []int{len(header) - 16, len(body) - 128} {
				rng := fmt.Sprintf("%d-%d", off, off+127)
				w := request("GET", rng)
				if w.Header().Get("Content-Range") != fmt.Sprintf("bytes %s/%d", rng, len(body)) || !bytes.Equal(w.Body.Bytes(), body[off:off+128]) {
					t.Fatalf("unstable byte range %s", rng)
				}
			}
			after, err := os.Stat(source)
			if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
				t.Fatal("playback replaced or rewrote the source")
			}
			if b, err := os.ReadFile(source); err != nil || !bytes.Equal(b, raw) {
				t.Fatal("playback changed the source bytes")
			}
			indexed := filepath.Join(dir, "indexed.mp4")
			if err := os.WriteFile(indexed, body, 0600); err != nil {
				t.Fatal(err)
			}
			decode := func(path, seek string) [32]byte {
				t.Helper()
				args := []string{"-loglevel", "error", "-threads", "1"}
				// Compare input seeking on the indexed file against sequential source decoding.
				if seek != "" && path == indexed {
					args = append(args, "-ss", seek)
				}
				args = append(args, "-i", path)
				size := 160 * 96 * 3 / 2
				if seek != "" {
					if path == source {
						args = append(args, "-ss", seek)
					}
					args = append(args, "-an", "-frames:v", "1", "-threads:v", "1", "-f", "rawvideo")
				} else {
					size = 8 * 48000 * 2
					args = append(args, "-vn", "-f", "s16le")
				}
				b, err := exec.CommandContext(ctx, ffmpeg, append(args, "pipe:1")...).Output()
				if err != nil || len(b) < size {
					t.Fatalf("decode at %q: %d bytes, %v", seek, len(b), err)
				}
				return sha256.Sum256(b)
			}
			for _, seek := range []string{"1.3", "5.1"} {
				if decode(indexed, seek) != decode(source, seek) {
					t.Fatalf("different decoded video frame at %ss", seek)
				}
			}
			if codec == "hevc" && decode(indexed, "") != decode(source, "") {
				t.Fatal("different decoded audio")
			}
		})
	}
}
