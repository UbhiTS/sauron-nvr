package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/db"
	"sauron-nvr/internal/models"
)

// WorkerHealth models GET http://127.0.0.1:8085/health from sauron_ai.py.
// ModelsLoaded accepts either a JSON string slice (canonical sauron_ai.py output)
// or a legacy boolean so Go↔Python health checks never fail on schema drift.
type WorkerHealth struct {
	OK           bool     `json:"ok"`
	Provider     string   `json:"provider"`
	Models       []string `json:"-"`
	ModelsLoaded bool     `json:"modelsLoaded"`
	Ready        bool     `json:"ready"`
}

func (h *WorkerHealth) UnmarshalJSON(data []byte) error {
	var raw struct {
		OK           bool            `json:"ok"`
		Provider     string          `json:"provider"`
		ModelsLoaded json.RawMessage `json:"modelsLoaded"`
		Ready        bool            `json:"ready"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	h.OK, h.Provider, h.Ready = raw.OK, raw.Provider, raw.Ready
	if len(raw.ModelsLoaded) == 0 || string(raw.ModelsLoaded) == "null" {
		return nil
	}
	var list []string
	if json.Unmarshal(raw.ModelsLoaded, &list) == nil {
		h.Models = list
		h.ModelsLoaded = len(list) > 0
		return nil
	}
	var flag bool
	if err := json.Unmarshal(raw.ModelsLoaded, &flag); err != nil {
		return err
	}
	h.ModelsLoaded = flag
	return nil
}

// Detection models one object returned by POST /detect.
type Detection struct {
	Category   string  `json:"category"`
	Label      string  `json:"label"`
	Confidence float64 `json:"confidence"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	W          float64 `json:"w"`
	H          float64 `json:"h"`
	InferMs    float64 `json:"inferMs"`
	Provider   string  `json:"provider"`
}

// DetectResponse models POST http://127.0.0.1:8085/detect response.
type DetectResponse struct {
	Detections     []Detection `json:"detections"`
	MaskedOutCount int         `json:"maskedOutCount"`
}

// Bridge coordinates camera-native motion triggers with the optional local AI worker.
type Bridge struct {
	workerURL     string
	canRunLocalAI atomic.Bool
	thumbsDir     string
	store         *db.Store
	httpClient    *http.Client
}

// NewBridge creates a thread-safe local AI sidecar bridge strictly gated by canRunLocalAI.
func NewBridge(workerURL string, canRunLocalAI bool, thumbsDir string, store *db.Store) *Bridge {
	b := &Bridge{workerURL: strings.TrimRight(workerURL, "/"), thumbsDir: thumbsDir, store: store, httpClient: &http.Client{Timeout: 6 * time.Second}}
	b.canRunLocalAI.Store(canRunLocalAI)
	return b
}

// SetCanRunLocalAI updates the hardware capability gate atomically.
func (b *Bridge) SetCanRunLocalAI(enabled bool) { b.canRunLocalAI.Store(enabled) }

// Health checks the optional local AI sidecar (returns Ready=false immediately when disabled).
func (b *Bridge) Health(ctx context.Context) WorkerHealth {
	if !b.canRunLocalAI.Load() || b.workerURL == "" {
		return WorkerHealth{Provider: "disabled"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.workerURL+"/health", nil)
	if err != nil {
		return WorkerHealth{Provider: "unreachable"}
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return WorkerHealth{Provider: "unreachable"}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode >= 400 {
		return WorkerHealth{Provider: "error"}
	}
	var h WorkerHealth
	if json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&h) != nil {
		return WorkerHealth{Provider: "invalid"}
	}
	return h
}

// Detect sends a JPEG frame to the local AI worker.
func (b *Bridge) Detect(ctx context.Context, cameraID string, jpegBytes []byte) (*DetectResponse, error) {
	if !b.canRunLocalAI.Load() {
		return nil, fmt.Errorf("local AI disabled on this host hardware")
	}
	if b.workerURL == "" {
		return nil, fmt.Errorf("AI worker URL not configured")
	}
	metaJSON, _ := json.Marshal(map[string]any{
		"camera_id": cameraID,
		"classes":   []string{"person", "face", "vehicle", "package", "pet"},
	})
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("image", "frame.jpg")
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(jpegBytes); err != nil {
		return nil, err
	}
	_ = mw.WriteField("config", string(metaJSON))
	_ = mw.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.workerURL+"/detect", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Sauron-Config", string(metaJSON))
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("ai worker status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out DetectResponse
	return &out, json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&out)
}

// HandleMotionTrigger processes a camera-native motion trigger with optional local AI labeling.
func (b *Bridge) HandleMotionTrigger(ctx context.Context, cam models.Camera, topic string, snapshotJPEG []byte) (*models.Event, error) {
	now, eventID := time.Now(), "evt-"+camnet.RandHex(6)
	ev := &models.Event{
		ID: eventID, CameraID: cam.ID, DateISO: now.Format("2006-01-02"),
		StartMS: now.UnixMilli(), EndMS: now.Add(15 * time.Second).UnixMilli(), DurationSec: 15,
		Category: "motion", Title: "Motion on " + cam.Name,
		Summary: fmt.Sprintf("Camera-native ONVIF motion trigger (%s).", topic), Confidence: 1.0,
		ThumbnailPath: writeEventThumb(b.thumbsDir, eventID, snapshotJPEG),
		Tags:          []string{"motion", "onvif", strings.ToLower(cam.Name)}, Unreviewed: true, Provider: "camera-native-onvif",
	}
	ms := cam.Recording.MotionSource
	if b.canRunLocalAI.Load() && len(snapshotJPEG) > 64 && (ms == "camera-native-ai" || ms == "sauron-motion" || ms == "always-ai") {
		if detResp, err := b.Detect(ctx, cam.ID, snapshotJPEG); err == nil && len(detResp.Detections) > 0 {
			best := detResp.Detections[0]
			for _, d := range detResp.Detections[1:] {
				if d.Confidence > best.Confidence {
					best = d
				}
			}
			cat := normalizeCategory(best.Category)
			ev.Category, ev.Confidence, ev.Provider = cat, best.Confidence, best.Provider
			ev.Title = fmt.Sprintf("%s Detected on %s", titleCase(best.Label), cam.Name)
			ev.Summary = fmt.Sprintf("Local %s detected %s (%.0f%%) on %s.", best.Provider, best.Label, best.Confidence*100, cam.Name)
			ev.Box = &models.BoundingBox{X: best.X, Y: best.Y, W: best.W, H: best.H}
			ev.Tags = []string{cat, strings.ToLower(best.Label), strings.ToLower(cam.Name)}
		}
	}
	return ev, b.store.InsertEvent(ev)
}

func writeEventThumb(thumbsDir, eventID string, jpegBytes []byte) string {
	if len(jpegBytes) <= 64 || thumbsDir == "" {
		return ""
	}
	dir := filepath.Join(thumbsDir, "events")
	if os.MkdirAll(dir, 0o755) != nil {
		return ""
	}
	p := filepath.Join(dir, eventID+".jpg")
	if os.WriteFile(p, jpegBytes, 0o644) != nil {
		return ""
	}
	return p
}

func normalizeCategory(c string) string {
	switch s := strings.ToLower(strings.TrimSpace(c)); s {
	case "person", "face", "vehicle", "package", "pet", "motion":
		return s
	case "car", "truck", "suv", "bus", "motorcycle", "bicycle":
		return "vehicle"
	case "dog", "cat", "animal", "bird":
		return "pet"
	default:
		return "motion"
	}
}

func titleCase(s string) string {
	if s == "" {
		return "Motion"
	}
	return strings.ToUpper(s[:1]) + strings.ToLower(s[1:])
}
