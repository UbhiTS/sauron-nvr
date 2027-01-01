package api

import (
	"context"
	"io"
	"mime/multipart"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"sauron-nvr/internal/recorder"
)

type frameBurst struct {
	key     string
	publish func([]byte)
}

// Only speculate after another recent preview of this segment at this width.
// The existing LRU is the history, so isolated seeks and large jumps do no
// extra decoding and no process needs to wait for the next request.
func (c *frameLRU) predict(key string, sec int) (int, string) {
	group, ok := strings.CutSuffix(key, strconv.Itoa(sec))
	if !ok || !strings.HasSuffix(group, "|") {
		return 0, ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for step := 1; step <= min(2, sec); step++ {
		prev, ok := c.lru.Get(group + strconv.Itoa(sec-step))
		if ok && time.Since(prev.createdAt) < min(c.ttl, 4*time.Second) {
			return step, group + strconv.Itoa(sec+step)
		}
	}
	return 0, ""
}

// Reserve only after index validation and slot acquisition. A request for
// the second image joins the work or retries normally if speculation fails.
func (c *frameLRU) reserve(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flights[key] != nil || c.pending[key] != nil {
		return false
	}
	if ent, ok := c.lru.Get(key); ok && time.Since(ent.createdAt) < c.ttl {
		return false
	}
	if c.pending == nil {
		c.pending = make(map[string]chan struct{})
	}
	c.pending[key] = make(chan struct{})
	return true
}

func (c *frameLRU) release(ctx context.Context, key string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() == nil && c.store(key, data) != nil {
		c.prefetched++
	}
	close(c.pending[key])
	delete(c.pending, key)
}

// FFmpeg's mpjpeg muxer flushes a Content-Length ahead of each JPEG. Read
// exactly that many bytes, without waiting for another frame or process exit.
func readPreviewJPEG(r *multipart.Reader) []byte {
	part, err := r.NextPart()
	if err != nil {
		return nil
	}
	n, err := strconv.Atoi(part.Header.Get("Content-Length"))
	if err != nil || n < 64 || n > 512<<10 {
		return nil
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(part, data); err != nil || data[0] != 0xff || data[1] != 0xd8 || data[n-2] != 0xff || data[n-1] != 0xd9 {
		return nil
	}
	return data
}

func (s *Server) decodePair(ctx context.Context, input *recorder.FrameInput, maxW int, burst *frameBurst) ([]byte, []byte) {
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(work, s.ffmpegBinary(), previewArgs("", input, 0, maxW, true)...)
	cmd.Stdin, cmd.WaitDelay = input, time.Second
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, nil
	}
	r := multipart.NewReader(io.LimitReader(out, (1<<20)+4096), "ffmpeg")
	first := readPreviewJPEG(r)
	if first == nil {
		cancel()
		_ = cmd.Wait()
		return nil, nil
	}
	burst.publish(first)
	burst.publish = nil
	// The second image is optional. Do not occupy a worker on a stalled read.
	timer := time.AfterFunc(500*time.Millisecond, cancel)
	defer timer.Stop()
	second := readPreviewJPEG(r)
	if second == nil {
		cancel()
	}
	if cmd.Wait() != nil {
		second = nil
	}
	return first, second
}
