package go2rtc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"sauron-nvr/internal/config"
	"sauron-nvr/internal/models"
)

func TestBandwidthTrackerDeltasCodecAndRingCap(t *testing.T) {
	now := time.Date(2026, 12, 29, 20, 0, 0, 0, time.UTC)
	var payload map[string]bwStreamPayload

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/streams" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer srv.Close()

	mgr := NewManager(&config.Config{Go2RTCAPIURL: srv.URL})
	mgr.bw.nowFn = func() time.Time { return now }

	cams := []models.Camera{
		{ID: "cam1", Name: "Front Left"},
		{ID: "cam2", Name: "Backyard"},
	}

	makePayload := func(c1Main, c1Sub, c2Main, c2Sub, c1ViewerSend int64) map[string]bwStreamPayload {
		return map[string]bwStreamPayload{
			"cam1": {
				Producers: []bwProducerPayload{{
					ID: 10, BytesRecv: c1Main,
					Medias:    []string{"video, recvonly, H265"},
					Receivers: []bwTrackStats{{Bytes: c1Main, Codec: bwCodecInfo{CodecName: "hevc", CodecType: "video", Width: 3840, Height: 2160}}},
				}},
				Consumers: []bwConsumerPayload{
					{ID: 100, BytesSend: c1Main, RemoteAddr: "127.0.0.1:50001", UserAgent: "Lavf59.27.100"},
					{ID: 101, BytesSend: c1ViewerSend, RemoteAddr: "192.168.1.50:54321", UserAgent: "Mozilla/5.0"},
				},
			},
			"cam1_sub": {
				Producers: []bwProducerPayload{{
					ID: 11, BytesRecv: c1Sub,
					Medias:    []string{"video, recvonly, H264"},
					Receivers: []bwTrackStats{{Bytes: c1Sub, Codec: bwCodecInfo{CodecName: "h264", CodecType: "video", Width: 704, Height: 480}}},
				}},
				Consumers: []bwConsumerPayload{
					{ID: 102, BytesSend: c1Sub, RemoteAddr: "127.0.0.1:50002", UserAgent: "Lavf59.27.100"},
				},
			},
			"cam2": {
				Producers: []bwProducerPayload{{
					ID: 20, BytesRecv: c2Main,
					Medias:    []string{"video, recvonly, H265"},
					Receivers: []bwTrackStats{{Bytes: c2Main, Codec: bwCodecInfo{CodecName: "hevc", CodecType: "video", Width: 3840, Height: 2160}}},
				}},
			},
			"cam2_sub": {
				Producers: []bwProducerPayload{{
					ID: 21, BytesRecv: c2Sub,
					Medias:    []string{"video, recvonly, H264"},
					Receivers: []bwTrackStats{{Bytes: c2Sub, Codec: bwCodecInfo{CodecName: "h264", CodecType: "video", Width: 704, Height: 480}}},
				}},
			},
			// Unregistered/HA alias must not be double-counted when cameras list is provided.
			"front_left_camera": {
				Producers: []bwProducerPayload{{ID: 99, BytesRecv: 999999999, Medias: []string{"video, recvonly, H264"}}},
			},
		}
	}

	// Sample 1: baseline only (no fake spike)
	payload = makePayload(10_000_000, 2_000_000, 5_000_000, 1_000_000, 500_000)
	if err := mgr.SampleBandwidth(context.Background()); err != nil {
		t.Fatalf("sample 1: %v", err)
	}
	snap := mgr.BandwidthSnapshot(cams)
	if snap.Available || !snap.Warming {
		t.Fatalf("expected warming after baseline sample, got available=%v warming=%v", snap.Available, snap.Warming)
	}

	// Sample 2 (+2s):
	// cam1 main +1,500,000 B (6,000,000 bps), sub +250,000 B (1,000,000 bps)
	// cam2 main +1,000,000 B (4,000,000 bps), sub +125,000 B (500,000 bps)
	// cam1 viewer egress +1,500,000 B (6,000,000 bps)
	now = now.Add(2 * time.Second)
	payload = makePayload(11_500_000, 2_250_000, 6_000_000, 1_125_000, 2_000_000)
	if err := mgr.SampleBandwidth(context.Background()); err != nil {
		t.Fatalf("sample 2: %v", err)
	}
	snap = mgr.BandwidthSnapshot(cams)
	if !snap.Available || snap.Warming {
		t.Fatalf("expected available after 2nd sample")
	}
	if snap.Totals.H265Bps != 10_000_000 || snap.Totals.H264Bps != 1_500_000 || snap.Totals.IngestBps != 11_500_000 {
		t.Fatalf("unexpected codec bps totals: %+v", snap.Totals)
	}
	if snap.Totals.ViewerEgressBps != 6_000_000 {
		t.Fatalf("expected viewer egress 6,000,000 bps, got %d", snap.Totals.ViewerEgressBps)
	}
	if snap.Totals.RecorderConsumers != 2 || snap.Totals.ViewerConsumers != 1 {
		t.Fatalf("unexpected consumer split: rec=%d view=%d", snap.Totals.RecorderConsumers, snap.Totals.ViewerConsumers)
	}
	if snap.Totals.H265Pixels != 2*3840*2160 || snap.Totals.H264Pixels != 2*704*480 {
		t.Fatalf("unexpected pixel totals: h265=%d h264=%d", snap.Totals.H265Pixels, snap.Totals.H264Pixels)
	}
	if len(snap.Cameras) != 2 || snap.Cameras[0].Main.Bps != 6_000_000 || snap.Cameras[0].Sub.Bps != 1_000_000 {
		t.Fatalf("unexpected camera 0 stats: %+v", snap.Cameras)
	}
	viewers := mgr.ActiveViewers(cams)
	if len(viewers) != 1 || viewers[0].RemoteIP != "192.168.1.50" || viewers[0].StreamCount != 1 || viewers[0].EgressBps != 6_000_000 {
		t.Fatalf("unexpected active viewers: %+v", viewers)
	}

	// Sample 3 (+2s): simulate counter reset on cam2 main (bytes_recv drops to 100) -> delta must be 0, never negative
	now = now.Add(2 * time.Second)
	payload = makePayload(13_000_000, 2_500_000, 100, 1_250_000, 3_500_000)
	if err := mgr.SampleBandwidth(context.Background()); err != nil {
		t.Fatalf("sample 3: %v", err)
	}
	snap = mgr.BandwidthSnapshot(cams)
	if snap.Cameras[1].Main.Bps != 0 {
		t.Fatalf("expected 0 bps on counter reset, got %d", snap.Cameras[1].Main.Bps)
	}

	// Push 35 more ticks and verify ring caps cleanly at bwWindowSamples (30)
	c1m, c1s := int64(13_000_000), int64(2_500_000)
	for i := 0; i < 35; i++ {
		now = now.Add(2 * time.Second)
		c1m += 500_000
		c1s += 100_000
		payload = makePayload(c1m, c1s, 100, 1_250_000, c1m)
		if err := mgr.SampleBandwidth(context.Background()); err != nil {
			t.Fatalf("ring sample %d: %v", i, err)
		}
	}
	snap = mgr.BandwidthSnapshot(cams)
	if len(snap.Series) != bwWindowSamples {
		t.Fatalf("expected %d series points, got %d", bwWindowSamples, len(snap.Series))
	}
	if len(snap.Cameras[0].MainSeriesBps) != bwWindowSamples || len(snap.Cameras[0].SubSeriesBps) != bwWindowSamples {
		t.Fatalf("expected camera series len %d, got main=%d sub=%d", bwWindowSamples, len(snap.Cameras[0].MainSeriesBps), len(snap.Cameras[0].SubSeriesBps))
	}
	if snap.Totals.WindowSpanSec != 60 {
		t.Fatalf("expected 60s window span, got %.1f", snap.Totals.WindowSpanSec)
	}
}
