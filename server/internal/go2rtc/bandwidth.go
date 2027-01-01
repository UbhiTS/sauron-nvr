package go2rtc

import (
	"context"
	"math"
	"net"
	"sort"
	"strings"
	"time"

	"sauron-nvr/internal/models"
)

const (
	bwSampleInterval = 2 * time.Second
	bwWindowSamples  = 30 // 30 x 2s = 60s rolling history
	bwMaxNewIDBytes  = 32 << 20
)

type bwCodecInfo struct {
	CodecName string `json:"codec_name"`
	CodecType string `json:"codec_type"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

type bwTrackStats struct {
	Bytes int64       `json:"bytes"`
	Codec bwCodecInfo `json:"codec"`
}

type bwProducerPayload struct {
	ID        int64          `json:"id"`
	BytesRecv int64          `json:"bytes_recv"`
	Recv      int64          `json:"recv"`
	Medias    []string       `json:"medias"`
	Receivers []bwTrackStats `json:"receivers"`
}

type bwConsumerPayload struct {
	ID         int64          `json:"id"`
	BytesSend  int64          `json:"bytes_send"`
	Send       int64          `json:"send"`
	RemoteAddr string         `json:"remote_addr"`
	UserAgent  string         `json:"user_agent"`
	FormatName string         `json:"format_name"`
	Senders    []bwTrackStats `json:"senders"`
}

type bwStreamPayload struct {
	Producers []bwProducerPayload `json:"producers"`
	Consumers []bwConsumerPayload `json:"consumers"`
}

type bwPrevStream struct {
	prodRecv map[int64]int64
	consSend map[int64]int64
}

type bwStreamTick struct {
	Codec        string
	Width        int
	Height       int
	RecvBytes    int64
	EgressBytes  int64
	ViewerEgress int64
	Recorders    int
	Viewers      int
	Active       bool
}

type bwTick struct {
	At      time.Time
	DtMs    int64
	Streams map[string]bwStreamTick
}

type bwViewerSample struct {
	Stream     string
	RemoteIP   string
	Protocol   string
	UserAgent  string
	DeltaBytes int64
}

type bwTracker struct {
	hasPrev     bool
	prevAt      time.Time
	prev        map[string]bwPrevStream
	ticks       []bwTick
	lastViewers []bwViewerSample
	lastDtMs    int64
	nowFn       func() time.Time
}

// ActiveViewerClient summarizes one connected non-recorder viewer client (HA, LG TV, Desktop browser).
type ActiveViewerClient struct {
	Client      string   `json:"client"`
	RemoteIP    string   `json:"remoteIp"`
	Protocol    string   `json:"protocol"`
	UserAgent   string   `json:"userAgent,omitempty"`
	StreamCount int      `json:"streamCount"`
	Streams     []string `json:"streams"`
	EgressBps   int64    `json:"egressBps"`
}

// BandwidthSeriesPoint is one timestamped point in the 1-minute fleet bandwidth series.
type BandwidthSeriesPoint struct {
	T         int64 `json:"t"`
	DtMs      int64 `json:"dtMs"`
	TotalBps  int64 `json:"totalBps"`
	H265Bps   int64 `json:"h265Bps"`
	H264Bps   int64 `json:"h264Bps"`
	OtherBps  int64 `json:"otherBps"`
	EgressBps int64 `json:"egressBps"`
}

// BandwidthTierStats summarizes one stream tier (Main or Sub) for a camera.
type BandwidthTierStats struct {
	Stream      string `json:"stream"`
	Codec       string `json:"codec"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Bps         int64  `json:"bps"`
	Avg1mBps    int64  `json:"avg1mBps"`
	WindowBytes int64  `json:"windowBytes"`
	EgressBps   int64  `json:"egressBps"`
	Recorders   int    `json:"recorders"`
	Viewers     int    `json:"viewers"`
	Active      bool   `json:"active"`
}

// BandwidthCameraStats pairs a camera's Main and Sub bandwidth stats and 1-minute series.
type BandwidthCameraStats struct {
	CamID         string             `json:"camId"`
	Name          string             `json:"name"`
	Main          BandwidthTierStats `json:"main"`
	Sub           BandwidthTierStats `json:"sub"`
	TotalBps      int64              `json:"totalBps"`
	Avg1mBps      int64              `json:"avg1mBps"`
	WindowBytes   int64              `json:"windowBytes"`
	EstGbPerDay   float64            `json:"estGbPerDay"`
	Recorders     int                `json:"recorders"`
	Viewers       int                `json:"viewers"`
	SeriesBps     []int64            `json:"seriesBps"`
	MainSeriesBps []int64            `json:"mainSeriesBps"`
	SubSeriesBps  []int64            `json:"subSeriesBps"`
}

// BandwidthTotals aggregates fleet-wide ingest, egress, and H.265 vs H.264 breakdown.
type BandwidthTotals struct {
	IngestBps         int64   `json:"ingestBps"`
	Avg1mIngestBps    int64   `json:"avg1mIngestBps"`
	H265Bps           int64   `json:"h265Bps"`
	H264Bps           int64   `json:"h264Bps"`
	OtherBps          int64   `json:"otherBps"`
	EgressBps         int64   `json:"egressBps"`
	ViewerEgressBps   int64   `json:"viewerEgressBps"`
	WindowBytes       int64   `json:"windowBytes"`
	WindowH265Bytes   int64   `json:"windowH265Bytes"`
	WindowH264Bytes   int64   `json:"windowH264Bytes"`
	WindowOtherBytes  int64   `json:"windowOtherBytes"`
	WindowSpanSec     float64 `json:"windowSpanSec"`
	EstGbPerDay       float64 `json:"estGbPerDay"`
	H265Streams       int     `json:"h265Streams"`
	H264Streams       int     `json:"h264Streams"`
	H265AvgBps        int64   `json:"h265AvgBps"`
	H264AvgBps        int64   `json:"h264AvgBps"`
	H265Pixels        int64   `json:"h265Pixels"`
	H264Pixels        int64   `json:"h264Pixels"`
	RecorderConsumers int     `json:"recorderConsumers"`
	ViewerConsumers   int     `json:"viewerConsumers"`
}

// BandwidthSnapshot is the full 60-second fleet telemetry response for the diagnostics UI.
type BandwidthSnapshot struct {
	Available         bool                   `json:"available"`
	Warming           bool                   `json:"warming"`
	WindowSec         int                    `json:"windowSec"`
	SampleIntervalSec int                    `json:"sampleIntervalSec"`
	SampledAtMs       int64                  `json:"sampledAtMs"`
	Totals            BandwidthTotals        `json:"totals"`
	Series            []BandwidthSeriesPoint `json:"series"`
	Cameras           []BandwidthCameraStats `json:"cameras"`
}

func newBWTracker() *bwTracker {
	return &bwTracker{
		prev:  map[string]bwPrevStream{},
		ticks: make([]bwTick, 0, bwWindowSamples),
		nowFn: time.Now,
	}
}

func normalizeBWCodec(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	switch s {
	case "hevc", "h265", "h.265", "hvc1", "hev1":
		return "H.265"
	case "h264", "avc", "avc1", "h.264":
		return "H.264"
	case "mjpeg", "jpeg":
		return "MJPEG"
	case "vp8", "vp9", "av1":
		return strings.ToUpper(s)
	default:
		return ""
	}
}

func detectStreamVideoMeta(st bwStreamPayload) (codec string, width, height int) {
	for _, p := range st.Producers {
		for _, r := range p.Receivers {
			if strings.EqualFold(r.Codec.CodecType, "video") || normalizeBWCodec(r.Codec.CodecName) != "" {
				c := normalizeBWCodec(r.Codec.CodecName)
				if c != "" {
					codec = c
				}
				if r.Codec.Width > 0 && r.Codec.Height > 0 {
					width, height = r.Codec.Width, r.Codec.Height
				}
				if codec != "" && width > 0 {
					return codec, width, height
				}
			}
		}
		for _, m := range p.Medias {
			parts := strings.Split(m, ",")
			if len(parts) >= 3 && strings.EqualFold(strings.TrimSpace(parts[0]), "video") {
				if c := normalizeBWCodec(parts[2]); c != "" && codec == "" {
					codec = c
				}
			}
		}
	}
	if codec == "" || width == 0 {
		for _, c := range st.Consumers {
			for _, s := range c.Senders {
				if strings.EqualFold(s.Codec.CodecType, "video") {
					if codec == "" {
						codec = normalizeBWCodec(s.Codec.CodecName)
					}
					if width == 0 && s.Codec.Width > 0 && s.Codec.Height > 0 {
						width, height = s.Codec.Width, s.Codec.Height
					}
				}
			}
		}
	}
	return codec, width, height
}

func isRecorderConsumer(c bwConsumerPayload) bool {
	ua := strings.ToLower(strings.TrimSpace(c.UserAgent))
	if !strings.HasPrefix(ua, "lavf") && !strings.Contains(ua, "ffmpeg") {
		return false
	}
	host := strings.TrimSpace(c.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func producerBytes(p bwProducerPayload) int64 {
	if p.BytesRecv > 0 {
		return p.BytesRecv
	}
	if p.Recv > 0 {
		return p.Recv
	}
	var sum int64
	for _, r := range p.Receivers {
		if r.Bytes > 0 {
			sum += r.Bytes
		}
	}
	return sum
}

func consumerBytes(c bwConsumerPayload) int64 {
	if c.BytesSend > 0 {
		return c.BytesSend
	}
	if c.Send > 0 {
		return c.Send
	}
	var sum int64
	for _, s := range c.Senders {
		if s.Bytes > 0 {
			sum += s.Bytes
		}
	}
	return sum
}

// SampleBandwidthIfStale fetches loopback go2rtc /api/streams at most once per minAge (zero background load when idle).
func (m *Manager) SampleBandwidthIfStale(ctx context.Context, minAge time.Duration) {
	if m == nil || m.cfg == nil || m.cfg.DisableGo2RTC || m.cfg.Go2RTCAPIURL == "" {
		return
	}
	m.bwMu.Lock()
	if m.bw == nil {
		m.bw = newBWTracker()
	}
	if m.bw.hasPrev && minAge > 0 && time.Since(m.bw.prevAt) < minAge {
		m.bwMu.Unlock()
		return
	}
	m.bwMu.Unlock()
	_ = m.SampleBandwidth(ctx)
}

// SampleBandwidth fetches raw loopback go2rtc /api/streams and records one delta tick.
func (m *Manager) SampleBandwidth(ctx context.Context) error {
	if m == nil || m.cfg == nil || m.cfg.DisableGo2RTC || m.cfg.Go2RTCAPIURL == "" {
		return nil
	}
	qCtx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer cancel()
	var parsed map[string]bwStreamPayload
	if err := m.getJSON(qCtx, "/api/streams", &parsed); err != nil {
		return err
	}
	m.ingestBandwidthSample(parsed)
	return nil
}

func (m *Manager) ingestBandwidthSample(parsed map[string]bwStreamPayload) {
	m.bwMu.Lock()
	defer m.bwMu.Unlock()
	if m.bw == nil {
		m.bw = newBWTracker()
	}
	now := m.bw.nowFn()
	nextPrev := make(map[string]bwPrevStream, len(parsed))
	tickStreams := make(map[string]bwStreamTick, len(parsed))
	var viewersList []bwViewerSample

	for name, st := range parsed {
		prevSt, hadStream := m.bw.prev[name]
		curProd := make(map[int64]int64, len(st.Producers))
		curCons := make(map[int64]int64, len(st.Consumers))

		var dRecv, dEgress, dViewer int64
		active := false
		for i, p := range st.Producers {
			b := producerBytes(p)
			if len(p.Medias) > 0 || b > 0 {
				active = true
			}
			pid := p.ID
			if pid == 0 {
				pid = -int64(i + 1)
			}
			curProd[pid] = b
			if m.bw.hasPrev && hadStream {
				if prevB, ok := prevSt.prodRecv[pid]; ok {
					if b >= prevB {
						dRecv += b - prevB
					}
				} else if b > 0 && b <= bwMaxNewIDBytes {
					dRecv += b
				}
			}
		}

		recorders, viewers := 0, 0
		for i, c := range st.Consumers {
			b := consumerBytes(c)
			cid := c.ID
			if cid == 0 {
				cid = -int64(i + 1)
			}
			curCons[cid] = b
			isRec := isRecorderConsumer(c)
			if isRec {
				recorders++
			} else {
				viewers++
			}
			if m.bw.hasPrev && hadStream {
				var dc int64
				if prevB, ok := prevSt.consSend[cid]; ok {
					if b >= prevB {
						dc = b - prevB
					}
				} else if b > 0 && b <= bwMaxNewIDBytes {
					dc = b
				}
				dEgress += dc
				if !isRec {
					dViewer += dc
				}
				if !isRec {
					rip := strings.TrimSpace(c.RemoteAddr)
					if h, _, err := net.SplitHostPort(rip); err == nil {
						rip = strings.Trim(h, "[]")
					}
					proto := strings.ToUpper(strings.TrimSpace(c.FormatName))
					if proto == "" {
						proto = "STREAM"
					}
					viewersList = append(viewersList, bwViewerSample{
						Stream: name, RemoteIP: rip, Protocol: proto,
						UserAgent: strings.TrimSpace(c.UserAgent), DeltaBytes: dc,
					})
				}
			} else if !isRec {
				rip := strings.TrimSpace(c.RemoteAddr)
				if h, _, err := net.SplitHostPort(rip); err == nil {
					rip = strings.Trim(h, "[]")
				}
				proto := strings.ToUpper(strings.TrimSpace(c.FormatName))
				if proto == "" {
					proto = "STREAM"
				}
				viewersList = append(viewersList, bwViewerSample{
					Stream: name, RemoteIP: rip, Protocol: proto,
					UserAgent: strings.TrimSpace(c.UserAgent), DeltaBytes: 0,
				})
			}
		}

		codec, w, h := detectStreamVideoMeta(st)
		nextPrev[name] = bwPrevStream{prodRecv: curProd, consSend: curCons}
		tickStreams[name] = bwStreamTick{
			Codec: codec, Width: w, Height: h,
			RecvBytes: dRecv, EgressBytes: dEgress, ViewerEgress: dViewer,
			Recorders: recorders, Viewers: viewers, Active: active,
		}
	}

	if !m.bw.hasPrev {
		m.bw.hasPrev = true
		m.bw.prevAt = now
		m.bw.prev = nextPrev
		m.bw.lastViewers = viewersList
		m.bw.lastDtMs = bwSampleInterval.Milliseconds()
		return
	}

	dtMs := now.Sub(m.bw.prevAt).Milliseconds()
	if dtMs <= 0 {
		dtMs = bwSampleInterval.Milliseconds()
	}
	m.bw.prevAt = now
	m.bw.prev = nextPrev
	m.bw.lastViewers = viewersList
	m.bw.lastDtMs = dtMs

	// After an idle gap (>30s with drawer closed), reset stale history and treat this sample as a fresh baseline.
	if dtMs > 30000 {
		m.bw.ticks = m.bw.ticks[:0]
		return
	}

	tk := bwTick{At: now, DtMs: dtMs, Streams: tickStreams}
	if len(m.bw.ticks) >= bwWindowSamples {
		copy(m.bw.ticks, m.bw.ticks[1:])
		m.bw.ticks[bwWindowSamples-1] = tk
	} else {
		m.bw.ticks = append(m.bw.ticks, tk)
	}
}

func bytesToBps(bytes int64, dtMs int64) int64 {
	if bytes <= 0 || dtMs <= 0 {
		return 0
	}
	return int64(math.Round(float64(bytes) * 8000.0 / float64(dtMs)))
}

func bpsToGbPerDay(bps int64) float64 {
	if bps <= 0 {
		return 0
	}
	// bps / 8 bytes/sec * 86400 sec/day / 1e9 GB
	return math.Round((float64(bps)*10800.0/1e9)*10) / 10
}

// BandwidthSnapshot returns the 60-second fleet bandwidth summary, series, and per-camera breakdown.
func (m *Manager) BandwidthSnapshot(cameras []models.Camera) BandwidthSnapshot {
	out := BandwidthSnapshot{
		WindowSec:         int((bwWindowSamples * bwSampleInterval).Seconds()),
		SampleIntervalSec: int(bwSampleInterval.Seconds()),
		Series:            []BandwidthSeriesPoint{},
		Cameras:           []BandwidthCameraStats{},
	}
	if m == nil || m.cfg == nil || m.cfg.DisableGo2RTC {
		return out
	}

	m.bwMu.Lock()
	var ticks []bwTick
	warming := m.bw == nil || len(m.bw.ticks) == 0
	if m.bw != nil && len(m.bw.ticks) > 0 {
		ticks = make([]bwTick, len(m.bw.ticks))
		copy(ticks, m.bw.ticks)
	}
	m.bwMu.Unlock()

	if warming {
		out.Warming = true
		return out
	}

	out.Available = true
	lastTick := ticks[len(ticks)-1]
	out.SampledAtMs = lastTick.At.UnixMilli()

	// Build allowed stream set when camera list is supplied to avoid counting ad-hoc aliases.
	allowed := map[string]bool(nil)
	if len(cameras) > 0 {
		allowed = make(map[string]bool, len(cameras)*2)
		for _, c := range cameras {
			allowed[c.ID] = true
			allowed[c.ID+"_sub"] = true
		}
	}

	var spanMs int64
	out.Series = make([]BandwidthSeriesPoint, len(ticks))
	for i, tk := range ticks {
		spanMs += tk.DtMs
		var sumRecv, sumH265, sumH264, sumOther, sumEgress int64
		for name, st := range tk.Streams {
			if allowed != nil && !allowed[name] {
				continue
			}
			sumRecv += st.RecvBytes
			sumEgress += st.EgressBytes
			switch st.Codec {
			case "H.265":
				sumH265 += st.RecvBytes
			case "H.264":
				sumH264 += st.RecvBytes
			default:
				sumOther += st.RecvBytes
			}
		}
		out.Totals.WindowBytes += sumRecv
		out.Totals.WindowH265Bytes += sumH265
		out.Totals.WindowH264Bytes += sumH264
		out.Totals.WindowOtherBytes += sumOther
		out.Series[i] = BandwidthSeriesPoint{
			T:         tk.At.UnixMilli(),
			DtMs:      tk.DtMs,
			TotalBps:  bytesToBps(sumRecv, tk.DtMs),
			H265Bps:   bytesToBps(sumH265, tk.DtMs),
			H264Bps:   bytesToBps(sumH264, tk.DtMs),
			OtherBps:  bytesToBps(sumOther, tk.DtMs),
			EgressBps: bytesToBps(sumEgress, tk.DtMs),
		}
	}

	if spanMs > 0 {
		out.Totals.WindowSpanSec = math.Round(float64(spanMs)/100.0) / 10.0
		out.Totals.Avg1mIngestBps = bytesToBps(out.Totals.WindowBytes, spanMs)
		out.Totals.EstGbPerDay = bpsToGbPerDay(out.Totals.Avg1mIngestBps)
	}

	// Latest tick totals & codec breakdown
	var lastViewerEgress int64
	for name, st := range lastTick.Streams {
		if allowed != nil && !allowed[name] {
			continue
		}
		bps := bytesToBps(st.RecvBytes, lastTick.DtMs)
		out.Totals.IngestBps += bps
		out.Totals.EgressBps += bytesToBps(st.EgressBytes, lastTick.DtMs)
		lastViewerEgress += st.ViewerEgress
		out.Totals.RecorderConsumers += st.Recorders
		out.Totals.ViewerConsumers += st.Viewers
		px := int64(st.Width) * int64(st.Height)
		switch st.Codec {
		case "H.265":
			out.Totals.H265Bps += bps
			if st.Active {
				out.Totals.H265Streams++
				out.Totals.H265Pixels += px
			}
		case "H.264":
			out.Totals.H264Bps += bps
			if st.Active {
				out.Totals.H264Streams++
				out.Totals.H264Pixels += px
			}
		default:
			out.Totals.OtherBps += bps
		}
	}
	out.Totals.ViewerEgressBps = bytesToBps(lastViewerEgress, lastTick.DtMs)
	if out.Totals.H265Streams > 0 {
		out.Totals.H265AvgBps = out.Totals.H265Bps / int64(out.Totals.H265Streams)
	}
	if out.Totals.H264Streams > 0 {
		out.Totals.H264AvgBps = out.Totals.H264Bps / int64(out.Totals.H264Streams)
	}

	buildTier := func(streamName string) (BandwidthTierStats, []int64) {
		tier := BandwidthTierStats{Stream: streamName}
		series := make([]int64, len(ticks))
		var winBytes int64
		for i, tk := range ticks {
			if st, ok := tk.Streams[streamName]; ok {
				winBytes += st.RecvBytes
				series[i] = bytesToBps(st.RecvBytes, tk.DtMs)
				if st.Codec != "" {
					tier.Codec = st.Codec
				}
				if st.Width > 0 && st.Height > 0 {
					tier.Width, tier.Height = st.Width, st.Height
				}
			}
		}
		if st, ok := lastTick.Streams[streamName]; ok {
			tier.Bps = bytesToBps(st.RecvBytes, lastTick.DtMs)
			tier.EgressBps = bytesToBps(st.EgressBytes, lastTick.DtMs)
			tier.Recorders = st.Recorders
			tier.Viewers = st.Viewers
			tier.Active = st.Active
		}
		tier.WindowBytes = winBytes
		if spanMs > 0 {
			tier.Avg1mBps = bytesToBps(winBytes, spanMs)
		}
		return tier, series
	}

	out.Cameras = make([]BandwidthCameraStats, 0, len(cameras))
	for _, cam := range cameras {
		mainTier, mainSeries := buildTier(cam.ID)
		subTier, subSeries := buildTier(cam.ID + "_sub")
		comb := make([]int64, len(ticks))
		for i := range ticks {
			comb[i] = mainSeries[i] + subSeries[i]
		}
		avgTotal := mainTier.Avg1mBps + subTier.Avg1mBps
		out.Cameras = append(out.Cameras, BandwidthCameraStats{
			CamID:         cam.ID,
			Name:          cam.Name,
			Main:          mainTier,
			Sub:           subTier,
			TotalBps:      mainTier.Bps + subTier.Bps,
			Avg1mBps:      avgTotal,
			WindowBytes:   mainTier.WindowBytes + subTier.WindowBytes,
			EstGbPerDay:   bpsToGbPerDay(avgTotal),
			Recorders:     mainTier.Recorders + subTier.Recorders,
			Viewers:       mainTier.Viewers + subTier.Viewers,
			SeriesBps:     comb,
			MainSeriesBps: mainSeries,
			SubSeriesBps:  subSeries,
		})
	}
	return out
}

// ActiveViewers returns currently connected non-recorder consumers grouped by client IP and protocol.
func (m *Manager) ActiveViewers(cameras []models.Camera) []ActiveViewerClient {
	if m == nil || m.cfg == nil || m.cfg.DisableGo2RTC {
		return []ActiveViewerClient{}
	}
	m.bwMu.Lock()
	var list []bwViewerSample
	dtMs := int64(0)
	if m.bw != nil {
		list = append([]bwViewerSample(nil), m.bw.lastViewers...)
		dtMs = m.bw.lastDtMs
	}
	m.bwMu.Unlock()
	if len(list) == 0 {
		return []ActiveViewerClient{}
	}

	camName := map[string]string{}
	for _, c := range cameras {
		camName[c.ID] = c.Name
		camName[c.ID+"_sub"] = c.Name + " (Sub)"
	}

	type acc struct {
		item   ActiveViewerClient
		seen   map[string]bool
		dBytes int64
	}
	byKey := map[string]*acc{}
	for _, v := range list {
		if len(camName) > 0 {
			if _, ok := camName[v.Stream]; !ok {
				continue
			}
		}
		ip := v.RemoteIP
		if ip == "" {
			ip = "local"
		}
		proto := v.Protocol
		if proto == "" {
			proto = "STREAM"
		}
		parsedIP := net.ParseIP(ip)
		isLoop := parsedIP != nil && parsedIP.IsLoopback()
		clientLbl := ip
		if isLoop || ip == "local" {
			clientLbl = "Web / TV Proxy"
		}
		key := clientLbl + "|" + proto
		a, ok := byKey[key]
		if !ok {
			a = &acc{
				item: ActiveViewerClient{
					Client: clientLbl, RemoteIP: ip, Protocol: proto, UserAgent: v.UserAgent,
				},
				seen: map[string]bool{},
			}
			byKey[key] = a
		}
		if a.item.UserAgent == "" && v.UserAgent != "" {
			a.item.UserAgent = v.UserAgent
		}
		a.item.StreamCount++
		a.dBytes += v.DeltaBytes
		lbl := camName[v.Stream]
		if lbl == "" {
			lbl = v.Stream
		}
		if !a.seen[lbl] {
			a.seen[lbl] = true
			a.item.Streams = append(a.item.Streams, lbl)
		}
	}

	out := make([]ActiveViewerClient, 0, len(byKey))
	for _, a := range byKey {
		sort.Strings(a.item.Streams)
		a.item.EgressBps = bytesToBps(a.dBytes, dtMs)
		out = append(out, a.item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].EgressBps != out[j].EgressBps {
			return out[i].EgressBps > out[j].EgressBps
		}
		if out[i].StreamCount != out[j].StreamCount {
			return out[i].StreamCount > out[j].StreamCount
		}
		return out[i].Client < out[j].Client
	})
	return out
}
