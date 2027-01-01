package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"testing"
	"time"
)

func TestFrameBurstFlush(t *testing.T) {
	pipe, out := io.Pipe()
	defer pipe.Close()
	defer out.Close()
	frame := make([]byte, 64)
	frame[0], frame[1], frame[62], frame[63] = 0xff, 0xd8, 0xff, 0xd9
	got := make(chan []byte, 2)
	go func() {
		r := multipart.NewReader(pipe, "ffmpeg")
		got <- readPreviewJPEG(r)
		got <- readPreviewJPEG(r)
	}()
	for i := range 2 {
		// No trailing boundary, EOF or following image until the first
		// frame has been delivered to the waiting caller.
		fmt.Fprintf(out, "\r\n--ffmpeg\r\nContent-Length: 64\r\n\r\n%s", frame)
		if !bytes.Equal(waitFrame(t, got), frame) {
			t.Fatalf("failed to deliver frame %d", i)
		}
	}
}

func TestFrameBurstReservation(t *testing.T) {
	c := newFrameLRU(8, 128, time.Minute)
	s := &Server{frameCache: c}
	if step, _ := c.predict("seg|128|5", 5); step != 0 {
		t.Fatal("single request predicted an extra frame")
	}
	c.store("seg|128|3", make([]byte, 64))
	step, next := c.predict("seg|128|5", 5)
	if step != 2 || next != "seg|128|7" || !c.reserve(next) || c.reserve(next) {
		t.Fatal("expected a single reservation at 7s")
	}
	if step, _ = c.predict("seg|384|5", 5); step != 0 {
		t.Fatal("prediction crossed preview widths")
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan *frameCacheEntry, 1)
	go func() {
		frame, _ := s.recordedFrame(ctx, next, "", 7, 128)
		result <- frame
	}()
	cancel()
	if waitFrame(t, result) != nil {
		t.Fatal("cancelled caller got a frame")
	}
	c.release(ctx, next, make([]byte, 64))
	if !c.reserve(next) {
		t.Fatal("cancelled prediction left stale work or cached data")
	}
	c.release(context.Background(), next, make([]byte, 64))
	if frame, state := s.recordedFrame(context.Background(), next, "", 7, 128); state != "hit" || frame == nil {
		t.Fatal("missing predicted result")
	}
}
