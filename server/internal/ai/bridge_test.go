package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sauron-nvr/internal/db"
	"sauron-nvr/internal/models"
)

func TestBridgeRespectsCanRunLocalAIGate(t *testing.T) {
	var hits int32
	fakeAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		switch r.URL.Path {
		case "/health":
			// Match real sauron_ai.py schema where modelsLoaded is a string array.
			_, _ = w.Write([]byte(`{"ok":true,"provider":"cpu-onnx","modelsLoaded":["yolov8n.onnx"],"ready":true}`))
		case "/detect":
			_ = json.NewEncoder(w).Encode(DetectResponse{
				Detections: []Detection{
					{Category: "person", Label: "person", Confidence: 0.94, X: 20, Y: 30, W: 12, H: 40, InferMs: 14.2, Provider: "cpu-onnx"},
				},
			})
		}
	}))
	defer fakeAI.Close()

	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "sauron.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cam := models.Camera{
		ID:        "front-porch",
		Name:      "Front Porch",
		Recording: models.CameraRecording{MotionSource: "camera-native-ai"},
	}
	fakeJPEG := make([]byte, 128)

	// 1. Low-Power NAS mode (canRunLocalAi = false): MUST NOT contact AI worker!
	nasBridge := NewBridge(fakeAI.URL, false, filepath.Join(dir, "thumbs"), store)
	if h := nasBridge.Health(context.Background()); h.Ready {
		t.Fatalf("expected Health.Ready=false when canRunLocalAi=false")
	}
	if _, err := nasBridge.Detect(context.Background(), cam.ID, fakeJPEG); err == nil {
		t.Fatalf("expected Detect error when canRunLocalAi=false")
	}
	ev, err := nasBridge.HandleMotionTrigger(context.Background(), cam, "CellMotionDetector", fakeJPEG)
	if err != nil || ev == nil || ev.Category != "motion" || ev.Provider != "camera-native-onvif" {
		t.Fatalf("expected camera-native ONVIF motion event on NAS, got %+v err=%v", ev, err)
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatalf("expected ZERO HTTP calls to AI worker when canRunLocalAi=false, got %d", hits)
	}

	// 2. Local AI Host mode (canRunLocalAi = true): calls AI worker & stores detected class!
	aiBridge := NewBridge(fakeAI.URL, true, filepath.Join(dir, "thumbs"), store)
	h := aiBridge.Health(context.Background())
	if !h.Ready || h.Provider != "cpu-onnx" || !h.ModelsLoaded || len(h.Models) != 1 || h.Models[0] != "yolov8n.onnx" {
		t.Fatalf("expected healthy AI worker with decoded models list, got %+v", h)
	}
	evAI, err := aiBridge.HandleMotionTrigger(context.Background(), cam, "CellMotionDetector", fakeJPEG)
	if err != nil || evAI == nil || evAI.Category != "person" || evAI.Provider != "cpu-onnx" {
		t.Fatalf("expected AI-labeled person event, got %+v err=%v", evAI, err)
	}
}

func TestWorkerHealthUnmarshalBoolAndListAndErrorStatus(t *testing.T) {
	var hList WorkerHealth
	if err := json.Unmarshal([]byte(`{"ok":true,"provider":"cuda","modelsLoaded":["yolo","face"],"ready":true}`), &hList); err != nil {
		t.Fatal(err)
	}
	if !hList.ModelsLoaded || len(hList.Models) != 2 || !hList.Ready {
		t.Fatalf("unexpected list decode: %+v", hList)
	}
	var hEmpty WorkerHealth
	if err := json.Unmarshal([]byte(`{"ok":true,"provider":"standby","modelsLoaded":[],"ready":false}`), &hEmpty); err != nil {
		t.Fatal(err)
	}
	if hEmpty.ModelsLoaded || len(hEmpty.Models) != 0 {
		t.Fatalf("unexpected empty list decode: %+v", hEmpty)
	}
	var hBool WorkerHealth
	if err := json.Unmarshal([]byte(`{"ok":true,"provider":"cpu","modelsLoaded":true,"ready":true}`), &hBool); err != nil {
		t.Fatal(err)
	}
	if !hBool.ModelsLoaded {
		t.Fatalf("expected legacy bool decode: %+v", hBool)
	}

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ok":false,"ready":false}`))
	}))
	defer errSrv.Close()
	b := NewBridge(errSrv.URL, true, "", nil)
	if h := b.Health(context.Background()); h.Ready || h.OK {
		t.Fatalf("expected 503 health response to report Ready=false, got %+v", h)
	}
}

func TestMotionEventTrackerCoalescingAndDuration(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "sauron.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 12, 22, 20, 0, 0, 0, time.Local)
	fakeThumb := append([]byte{0xff, 0xd8, 0xff, 0xe0}, make([]byte, 128)...)
	thumbDone := make(chan struct{}, 4)

	tracker := NewMotionEventTracker(store, filepath.Join(dir, "thumbs"), func(_ context.Context, src string, maxW int) ([]byte, bool, error) {
		if maxW != 384 {
			t.Errorf("expected w=384 event thumb, got %d", maxW)
		}
		select {
		case thumbDone <- struct{}{}:
		default:
		}
		return fakeThumb, false, nil
	})
	tracker.nowFn = func() time.Time { return now }

	cam := models.Camera{ID: "cam-rear", Name: "Rear Yard", SubURL: "rtsp://192.168.50.10/sub"}

	// 1. Tight Start at T+0 -> Stop at T+2s -> MUST record exact 2s duration (no 4s/5s artificial floor!)
	start1 := now
	ev1, err := tracker.HandleSignal(context.Background(), cam, true, "VideoMotion", "camera-native-cgi")
	if err != nil || ev1 == "" {
		t.Fatalf("Start 1 failed: %v", err)
	}
	now = now.Add(2 * time.Second)
	stop1 := now
	_, err = tracker.HandleSignal(context.Background(), cam, false, "VideoMotion", "camera-native-cgi")
	if err != nil {
		t.Fatalf("Stop 1 failed: %v", err)
	}
	got1, _ := store.GetEvent(ev1)
	if got1 == nil || got1.DurationSec != 2 || got1.StartMS != start1.UnixMilli() || got1.EndMS != stop1.UnixMilli() || got1.Category != "motion" {
		t.Fatalf("expected exact tight 2s motion event (no padding), got %+v", got1)
	}

	// 2. Separate Start at T+7s (5s after stop) -> MUST NOT coalesce; creates brand-new tight event ev2!
	now = now.Add(5 * time.Second)
	start2 := now
	ev2, err := tracker.HandleSignal(context.Background(), cam, true, "VideoMotion", "camera-native-cgi")
	if err != nil || ev2 == "" || ev2 == ev1 {
		t.Fatalf("expected distinct tight event (coalesceWindow=0), got ev2=%q (ev1=%q) err=%v", ev2, ev1, err)
	}
	now = now.Add(6 * time.Second)
	stop2 := now
	_, _ = tracker.HandleSignal(context.Background(), cam, false, "VideoMotion", "camera-native-cgi")
	got2Tight, _ := store.GetEvent(ev2)
	if got2Tight == nil || got2Tight.DurationSec != 6 || got2Tight.StartMS != start2.UnixMilli() || got2Tight.EndMS != stop2.UnixMilli() {
		t.Fatalf("expected exact 6s second event, got %+v", got2Tight)
	}

	// 3. Safety maxDuration (5m) closes stuck active event on Tick() when Stop packet is lost
	now = now.Add(10 * time.Second)
	ev3, err := tracker.HandleSignal(context.Background(), cam, true, "VideoMotion", "camera-native-cgi")
	if err != nil || ev3 == "" {
		t.Fatalf("Start 3 failed: %v", err)
	}
	now = now.Add(6 * time.Minute)
	tracker.Tick()
	got3, _ := store.GetEvent(ev3)
	if got3 == nil || got3.DurationSec != 300 {
		t.Fatalf("expected 5m safety cap (300s), got %+v", got3)
	}

	// 5. Async thumbnail capture saved to disk
	select {
	case <-thumbDone:
		time.Sleep(30 * time.Millisecond)
		if refreshed, _ := store.GetEvent(ev1); refreshed == nil || refreshed.ThumbnailPath == "" {
			t.Fatalf("expected async thumbnail saved on ev1")
		} else if _, err := os.Stat(refreshed.ThumbnailPath); err != nil {
			t.Fatalf("event thumb missing on disk: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for async event thumbnail capture")
	}
}

func TestBridgeSetCanRunLocalAIConcurrentSafe(t *testing.T) {
	b := NewBridge("", false, "", nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				b.SetCanRunLocalAI((id+j)%2 == 0)
				_ = b.Health(context.Background())
			}
		}(i)
	}
	wg.Wait()
}
