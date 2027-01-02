package ai

import (
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/db"
	"sauron-nvr/internal/models"
)

// ResizedSnapshotFunc fetches a lightweight downscaled JPEG snapshot (e.g. w=384) for an event thumbnail.
type ResizedSnapshotFunc func(ctx context.Context, src string, maxW int) ([]byte, bool, error)

type camMotionState struct {
	eventID   string
	startTime time.Time
	active    bool
}

// MotionEventTracker records exact camera-native Start->Stop motion blocks in SQLite with bounded async thumbs.
type MotionEventTracker struct {
	store       *db.Store
	thumbsDir   string
	snapshotFn  ResizedSnapshotFunc
	maxDuration time.Duration
	nowFn       func() time.Time
	thumbSem    chan struct{}
	mu          sync.Mutex
	states      map[string]*camMotionState
}

// NewMotionEventTracker creates a camera-native motion tracker with exact Start->Stop timing and 5m safety cap.
func NewMotionEventTracker(store *db.Store, thumbsDir string, snapFn ResizedSnapshotFunc) *MotionEventTracker {
	return &MotionEventTracker{
		store: store, thumbsDir: thumbsDir, snapshotFn: snapFn, maxDuration: 5 * time.Minute,
		nowFn: time.Now, thumbSem: make(chan struct{}, 2), states: map[string]*camMotionState{},
	}
}

func calcDuration(startTime, endTime time.Time) (int64, int) {
	endMS := max(startTime.UnixMilli()+1000, endTime.UnixMilli())
	return endMS, max(1, int(math.Round(float64(endMS-startTime.UnixMilli())/1000.0)))
}

// HandleSignal processes a Start (active=true) or Stop (active=false) motion signal for cam.
func (t *MotionEventTracker) HandleSignal(_ context.Context, cam models.Camera, active bool, code, source string) (string, error) {
	now := t.nowFn()
	t.mu.Lock()
	st := t.states[cam.ID]

	if !active {
		if st == nil || !st.active {
			t.mu.Unlock()
			return "", nil
		}
		endT := now
		if maxEnd := st.startTime.Add(t.maxDuration); endT.After(maxEnd) {
			endT = maxEnd
		}
		endMS, dur := calcDuration(st.startTime, endT)
		evID := st.eventID
		st.active = false
		t.mu.Unlock()
		return evID, t.store.UpdateEventDuration(evID, endMS, dur)
	}

	if st != nil && st.active {
		if now.Sub(st.startTime) < t.maxDuration {
			endMS, dur := calcDuration(st.startTime, now)
			evID := st.eventID
			t.mu.Unlock()
			_ = t.store.UpdateEventDuration(evID, endMS, dur)
			return evID, nil
		}
		capEnd, oldID := st.startTime.Add(t.maxDuration), st.eventID
		st.active = false
		t.mu.Unlock()
		_ = t.store.UpdateEventDuration(oldID, capEnd.UnixMilli(), int(t.maxDuration.Seconds()))
		t.mu.Lock()
	}

	evID := "evt-" + camnet.RandHex(6)
	cat, label := classifySignalCode(code)
	camName := cam.Name
	if camName == "" {
		camName = cam.ID
	}
	if source == "" {
		source = "camera-native"
	}
	ev := &models.Event{
		ID: evID, CameraID: cam.ID, DateISO: now.Format("2006-01-02"),
		StartMS: now.UnixMilli(), EndMS: now.Add(time.Second).UnixMilli(), DurationSec: 1,
		Category: cat, Title: fmt.Sprintf("%s on %s", label, camName),
		Summary: fmt.Sprintf("Camera-native %s detected on %s.", label, camName), Confidence: 1.0,
		Tags: []string{cat, strings.ToLower(label), strings.ToLower(camName), "camera-native"}, Unreviewed: true, Provider: source,
	}
	newSt := &camMotionState{eventID: evID, startTime: now, active: true}
	t.states[cam.ID] = newSt
	t.mu.Unlock()

	if err := t.store.InsertEvent(ev); err != nil {
		t.mu.Lock()
		if t.states[cam.ID] == newSt {
			delete(t.states, cam.ID)
		}
		t.mu.Unlock()
		return "", err
	}
	log.Printf("[motion-event] %s (%s) started on %s [%s]", evID, cat, cam.ID, source)
	if t.snapshotFn != nil && t.thumbsDir != "" {
		select {
		case t.thumbSem <- struct{}{}:
			go func() { defer func() { <-t.thumbSem }(); t.captureEventThumbnail(cam, evID) }()
		default:
		}
	}
	return evID, nil
}

// ForgetCamera drops cached motion state when a camera is deleted.
func (t *MotionEventTracker) ForgetCamera(camID string) {
	if t == nil || camID == "" {
		return
	}
	t.mu.Lock()
	delete(t.states, camID)
	t.mu.Unlock()
}

// Tick updates active motion events periodically and auto-closes any stuck event exceeding maxDuration.
func (t *MotionEventTracker) Tick() {
	now := t.nowFn()
	type upd struct {
		id    string
		endMS int64
		dur   int
	}
	var updates []upd
	t.mu.Lock()
	for _, st := range t.states {
		if !st.active {
			continue
		}
		if now.Sub(st.startTime) >= t.maxDuration {
			dur := int(t.maxDuration.Seconds())
			st.active = false
			updates = append(updates, upd{st.eventID, st.startTime.UnixMilli() + int64(dur)*1000, dur})
		} else {
			endMS, dur := calcDuration(st.startTime, now)
			updates = append(updates, upd{st.eventID, endMS, dur})
		}
	}
	t.mu.Unlock()
	for _, u := range updates {
		_ = t.store.UpdateEventDuration(u.id, u.endMS, u.dur)
	}
}

func (t *MotionEventTracker) captureEventThumbnail(cam models.Camera, eventID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	src := cam.ID
	if strings.TrimSpace(cam.SubURL) != "" {
		src = cam.ID + "_sub"
	}
	data, _, err := t.snapshotFn(ctx, src, 384)
	if (err != nil || len(data) < 64) && src != cam.ID {
		data, _, err = t.snapshotFn(ctx, cam.ID, 384)
	}
	if err == nil && len(data) >= 64 {
		if thumbPath := writeEventThumb(t.thumbsDir, eventID, data); thumbPath != "" {
			_ = t.store.UpdateEventThumbnail(eventID, thumbPath)
		}
	}
}

func classifySignalCode(code string) (string, string) {
	switch low := strings.ToLower(code); {
	case strings.Contains(low, "human") || strings.Contains(low, "person"):
		return "person", "Person"
	case strings.Contains(low, "vehicle") || strings.Contains(low, "car"):
		return "vehicle", "Vehicle"
	default:
		return "motion", "Motion"
	}
}
