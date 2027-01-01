package discovery

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/models"
)

// EncoderPushResult reports the outcome of pushing video encoder settings to a physical camera.
type EncoderPushResult struct {
	Pushed  bool                      `json:"pushed"`
	Method  string                    `json:"method,omitempty"`
	Warning string                    `json:"warning,omitempty"`
	Applied models.CameraRecording    `json:"applied"`
	Caps    *models.CameraEncoderCaps `json:"caps,omitempty"`
}

func normalizeResolutionToken(tok string) (int, int, bool) {
	switch t := strings.ToUpper(strings.TrimSpace(tok)); t {
	case "4K", "8M", "UHD":
		return 3840, 2160, true
	case "1080P", "FHD":
		return 1920, 1080, true
	case "720P", "HD":
		return 1280, 720, true
	case "SXGA":
		return 1280, 1024, true
	case "960P":
		return 1280, 960, true
	case "D1":
		return 704, 480, true
	case "CIF":
		return 352, 240, true
	default:
		if p := strings.Split(strings.ReplaceAll(t, "×", "X"), "X"); len(p) == 2 {
			w, e1 := strconv.Atoi(strings.TrimSpace(p[0]))
			h, e2 := strconv.Atoi(strings.TrimSpace(p[1]))
			return w, h, e1 == nil && e2 == nil && w > 0 && h > 0
		}
		return 0, 0, false
	}
}

func parseKVBody(body string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(body, "\n") {
		if kv := strings.SplitN(strings.TrimSpace(line), "=", 2); len(kv) == 2 {
			out[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
		}
	}
	return out
}

func lookupKVIgnorePrefix(kv map[string]string, suffixes ...string) string {
	for _, suf := range suffixes {
		ls := strings.ToLower(suf)
		for k, v := range kv {
			if lk := strings.ToLower(k); v != "" && (lk == ls || strings.HasSuffix(lk, "."+ls)) {
				return v
			}
		}
	}
	return ""
}

// ParseDahuaRotate90 parses Rotate90 mode (0=landscape, 1=90deg, 2=270deg) from VideoInOptions CGI output.
func ParseDahuaRotate90(body string) int {
	kv := parseKVBody(body)
	for _, k := range []string{"table.VideoInOptions[0].Rotate90", "VideoInOptions[0].Rotate90", "table.VideoInOptions[0].NormalOptions.Rotate90", "VideoInOptions[0].NormalOptions.Rotate90"} {
		if n, err := strconv.Atoi(strings.TrimSpace(kv[k])); err == nil && n >= 0 && n <= 3 {
			return n
		}
	}
	return 0
}

func normalizeCodecLabel(raw string) string {
	switch u := strings.ToUpper(strings.TrimSpace(raw)); {
	case strings.Contains(u, "265") || strings.Contains(u, "HEVC"):
		return "H.265"
	case strings.Contains(u, "264") || strings.Contains(u, "AVC"):
		return "H.264"
	default:
		return strings.TrimSpace(raw)
	}
}

// ParseDahuaEncoderCaps parses live encoder limits and MainFormat[0] settings from Dahua/Lorex CGI.
func ParseDahuaEncoderCaps(capsBody, encodeBody, videoInBody string) *models.CameraEncoderCaps {
	capsKV, encKV, rot := parseKVBody(capsBody), parseKVBody(encodeBody), ParseDahuaRotate90(videoInBody)
	isPortrait := rot == 1 || rot == 2
	out := &models.CameraEncoderCaps{Probed: true, Source: "dahua-cgi", MaxQuality: 6, BitrateControls: []string{"VBR", "CBR"}, Rotate90: rot, IsPortrait: isPortrait}

	curW, _ := strconv.Atoi(lookupKVIgnorePrefix(encKV, "Encode[0].MainFormat[0].Video.Width"))
	curH, _ := strconv.Atoi(lookupKVIgnorePrefix(encKV, "Encode[0].MainFormat[0].Video.Height"))
	out.CurrentFPS, _ = strconv.Atoi(lookupKVIgnorePrefix(encKV, "Encode[0].MainFormat[0].Video.FPS"))
	out.CurrentGOP, _ = strconv.Atoi(lookupKVIgnorePrefix(encKV, "Encode[0].MainFormat[0].Video.GOP"))
	out.CurrentBitrateKbps, _ = strconv.Atoi(lookupKVIgnorePrefix(encKV, "Encode[0].MainFormat[0].Video.BitRate"))
	out.CurrentQuality, _ = strconv.Atoi(lookupKVIgnorePrefix(encKV, "Encode[0].MainFormat[0].Video.Quality"))
	out.CurrentCodec = normalizeCodecLabel(lookupKVIgnorePrefix(encKV, "Encode[0].MainFormat[0].Video.Compression"))
	if brc := strings.ToUpper(strings.TrimSpace(lookupKVIgnorePrefix(encKV, "Encode[0].MainFormat[0].Video.BitRateControl"))); brc == "VBR" || brc == "CBR" {
		out.CurrentBitrateControl = brc
	}
	if curW > 0 && curH > 0 {
		if isPortrait && curW > curH {
			out.CurrentResolution = fmt.Sprintf("%dx%d", curH, curW)
		} else {
			out.CurrentResolution = fmt.Sprintf("%dx%d", curW, curH)
		}
	}
	if f, err := strconv.Atoi(strings.TrimSpace(lookupKVIgnorePrefix(capsKV, "caps[0].MainFormat[0].Video.FPSMax", "MainFormat[0].Video.FPSMax"))); err == nil && f > 0 {
		out.MaxFPS = f
	} else {
		out.MaxFPS = out.CurrentFPS
	}
	if p := strings.Split(lookupKVIgnorePrefix(capsKV, "caps[0].MainFormat[0].Video.BitRateOptions", "MainFormat[0].Video.BitRateOptions"), ","); len(p) >= 2 {
		if minK, err := strconv.Atoi(strings.TrimSpace(p[0])); err == nil && minK > 0 {
			out.MinBitrateKbps = minK
		}
		if maxK, err := strconv.Atoi(strings.TrimSpace(p[len(p)-1])); err == nil && maxK > 0 {
			out.MaxBitrateKbps = maxK
		}
	}
	if out.MaxBitrateKbps <= 0 {
		out.MaxBitrateKbps = out.CurrentBitrateKbps
	}
	if out.MinBitrateKbps <= 0 {
		out.MinBitrateKbps = 512
	}
	seenCodec := map[string]bool{}
	for _, tok := range strings.Split(lookupKVIgnorePrefix(capsKV, "caps[0].MainFormat[0].Video.CompressionTypes", "MainFormat[0].Video.CompressionTypes"), ",") {
		if c := normalizeCodecLabel(tok); (c == "H.265" || c == "H.264") && !seenCodec[c] {
			seenCodec[c] = true
			out.Codecs = append(out.Codecs, c)
		}
	}
	if len(out.Codecs) == 0 {
		out.Codecs = []string{"H.265", "H.264"}
	}
	seenRes := map[string]bool{}
	for _, tok := range strings.Split(lookupKVIgnorePrefix(capsKV, "caps[0].MainFormat[0].Video.ResolutionTypes", "MainFormat[0].Video.ResolutionTypes"), ",") {
		w, h, ok := normalizeResolutionToken(tok)
		if !ok {
			continue
		}
		if isPortrait && w > h {
			w, h = h, w
		}
		// Portrait cameras (Rotate90=1|2) MUST cap rotated height <= 2160px so UHD TV hardware scalers (LG M16P) never mute video.
		if isPortrait && h > 2160 {
			continue
		}
		if key := fmt.Sprintf("%dx%d", w, h); !seenRes[key] {
			seenRes[key] = true
			out.Resolutions = append(out.Resolutions, key)
		}
	}
	if out.CurrentResolution != "" && !seenRes[out.CurrentResolution] {
		if cw, ch, ok := normalizeResolutionToken(out.CurrentResolution); ok && (!isPortrait || ch <= 2160) && cw > 0 {
			out.Resolutions = append([]string{out.CurrentResolution}, out.Resolutions...)
		}
	}
	if out.CurrentResolution == "" && out.MaxBitrateKbps <= 0 && out.MaxFPS <= 0 && len(out.Resolutions) == 0 {
		return nil
	}
	return out
}

// FetchCameraEncoderCaps probes live hardware encoder limits via Dahua/Lorex HTTP Digest CGI.
func FetchCameraEncoderCaps(ctx context.Context, cam *models.Camera) (*models.CameraEncoderCaps, error) {
	if cam == nil {
		return nil, fmt.Errorf("camera is nil")
	}
	host, user, pass := CameraCredentials(*cam)
	if host == "" {
		return nil, fmt.Errorf("camera host is empty")
	}
	base := camnet.BaseHTTPURL(host, cam.OnvifPort)
	st, encBody, err := doDigestHTTPGet(ctx, base+"/cgi-bin/configManager.cgi?action=getConfig&name=Encode", user, pass, 3500*time.Millisecond)
	if err != nil {
		return nil, fmt.Errorf("CGI getConfig Encode: %w", err)
	}
	if st != http.StatusOK || !strings.Contains(encBody, "MainFormat[0]") {
		return nil, fmt.Errorf("CGI Encode unavailable (HTTP %d)", st)
	}
	_, capsBody, _ := doDigestHTTPGet(ctx, base+"/cgi-bin/encode.cgi?action=getConfigCaps&channel=0", user, pass, 3500*time.Millisecond)
	_, rotBody, _ := doDigestHTTPGet(ctx, base+"/cgi-bin/configManager.cgi?action=getConfig&name=VideoInOptions", user, pass, 2500*time.Millisecond)
	if caps := ParseDahuaEncoderCaps(capsBody, encBody, rotBody); caps != nil {
		return caps, nil
	}
	return nil, fmt.Errorf("CGI returned no parseable encoder caps")
}

// PushCameraEncoderConfig pushes video encoder settings via Dahua/Lorex CGI (primary) or ONVIF Media2/Media1.
func PushCameraEncoderConfig(ctx context.Context, cam *models.Camera, rec models.CameraRecording) EncoderPushResult {
	res := EncoderPushResult{Applied: rec}
	if cam == nil {
		res.Warning = "camera is nil"
		return res
	}
	host, user, pass := CameraCredentials(*cam)
	if host == "" {
		res.Warning = "camera IP/host not configured"
		return res
	}
	codec, brc := normalizeCodecLabel(rec.Codec), strings.ToUpper(strings.TrimSpace(rec.BitrateControl))
	if codec != "H.265" && codec != "H.264" {
		codec = "H.265"
	}
	if brc != "CBR" && brc != "VBR" {
		brc = "VBR"
	}
	quality, kfSec := rec.Quality, rec.KeyframeSec
	if quality < 1 || quality > 6 {
		quality = 6
	}
	if kfSec < 1 || kfSec > 10 {
		kfSec = 2
	}

	if caps, err := FetchCameraEncoderCaps(ctx, cam); err == nil && caps != nil {
		res.Caps = caps
		reqW, reqH, okRes := normalizeResolutionToken(rec.Resolution)
		if !okRes && caps.CurrentResolution != "" {
			reqW, reqH, okRes = normalizeResolutionToken(caps.CurrentResolution)
		}
		if !okRes {
			reqW, reqH = 3840, 2160
		}
		sensorW, sensorH := reqW, reqH
		if caps.IsPortrait {
			if sensorW < sensorH {
				sensorW, sensorH = sensorH, sensorW
			}
			// Cap pre-rotation sensor width <= 2160px so rotated height fits UHD 2160p hardware scalers (selects 1920x1080 -> 1080x1920).
			if sensorW > 2160 {
				bestW, bestH := 1920, 1080
				for _, rStr := range caps.Resolutions {
					if rw, rh, ok := normalizeResolutionToken(rStr); ok {
						sw, sh := max(rw, rh), min(rw, rh)
						if sw <= 2160 {
							bestW, bestH = sw, sh
							break
						}
					}
				}
				sensorW, sensorH = bestW, bestH
			}
		}
		curW, curH, _ := normalizeResolutionToken(caps.CurrentResolution)
		if caps.IsPortrait && curW < curH {
			curW, curH = curH, curW
		}
		sameRes := curW == sensorW && curH == sensorH
		fps := rec.FPS
		if fps <= 0 {
			fps = max(caps.MaxFPS, 15)
		}
		if sameRes && caps.MaxFPS > 0 && fps > caps.MaxFPS {
			fps = caps.MaxFPS
		}
		br := int(math.Round(rec.BitrateMbps * 1000.0))
		if br <= 0 {
			br = max(caps.MaxBitrateKbps, 6144)
			if caps.MaxBitrateKbps > 0 {
				br = caps.MaxBitrateKbps
			}
		}
		if sameRes && caps.MaxBitrateKbps > 0 && br >= caps.MaxBitrateKbps-90 {
			br = caps.MaxBitrateKbps
		}
		if sameRes && caps.MinBitrateKbps > 0 && br < caps.MinBitrateKbps {
			br = caps.MinBitrateKbps
		}

		base := camnet.BaseHTTPURL(host, cam.OnvifPort)
		setURL := fmt.Sprintf("%s/cgi-bin/configManager.cgi?action=setConfig&Encode[0].MainFormat[0].Video.Compression=%s&Encode[0].MainFormat[0].Video.Width=%d&Encode[0].MainFormat[0].Video.Height=%d&Encode[0].MainFormat[0].Video.FPS=%d&Encode[0].MainFormat[0].Video.GOP=%d&Encode[0].MainFormat[0].Video.BitRate=%d&Encode[0].MainFormat[0].Video.BitRateControl=%s&Encode[0].MainFormat[0].Video.Quality=%d",
			base, codec, sensorW, sensorH, fps, fps*kfSec, br, brc, quality)
		st, body, err := doDigestHTTPGet(ctx, setURL, user, pass, 5*time.Second)
		if err == nil && st == http.StatusOK && !strings.Contains(strings.ToLower(body), "error") {
			// Always disable Dahua/Lorex SmartEncode (Smart H.265+) on main & sub so cameras honor fixed 2s GOP instead of 50s IDR gaps!
			_, _, _ = doDigestHTTPGet(ctx, base+"/cgi-bin/configManager.cgi?action=setConfig&SmartEncode[0].Enable=false", user, pass, 3*time.Second)
			_, _, _ = doDigestHTTPGet(ctx, base+"/cgi-bin/configManager.cgi?action=setConfig&SmartEncode[1].Enable=false", user, pass, 3*time.Second)
			applied := rec
			if fresh, fErr := FetchCameraEncoderCaps(ctx, cam); fErr == nil && fresh != nil {
				res.Caps = fresh
				applied.Resolution, applied.Codec, applied.BitrateControl = fallbackStr(fresh.CurrentResolution, applied.Resolution), fallbackStr(fresh.CurrentCodec, applied.Codec), fallbackStr(fresh.CurrentBitrateControl, applied.BitrateControl)
				if fresh.CurrentFPS > 0 {
					applied.FPS = fresh.CurrentFPS
				}
				if fresh.CurrentBitrateKbps > 0 {
					applied.BitrateMbps = math.Round(float64(fresh.CurrentBitrateKbps)/10.0) / 100.0
				}
				if fresh.CurrentGOP > 0 && fresh.CurrentFPS > 0 {
					applied.KeyframeSec = max(1, int(math.Round(float64(fresh.CurrentGOP)/float64(fresh.CurrentFPS))))
				}
				if fresh.CurrentQuality >= 1 && fresh.CurrentQuality <= 6 {
					applied.Quality = fresh.CurrentQuality
				}
			} else {
				if caps.IsPortrait {
					applied.Resolution = fmt.Sprintf("%dx%d", sensorH, sensorW)
				} else {
					applied.Resolution = fmt.Sprintf("%dx%d", sensorW, sensorH)
				}
				applied.Codec, applied.FPS, applied.KeyframeSec, applied.Quality, applied.BitrateControl = codec, fps, kfSec, quality, brc
				applied.BitrateMbps = math.Round(float64(br)/10.0) / 100.0
			}
			applied.OnvifSynced, applied.PushMethod = true, "dahua-cgi"
			res.Applied, res.Pushed, res.Method = applied, true, "dahua-cgi"
			return res
		}
		res.Applied.OnvifSynced = false
		if err != nil {
			res.Warning = fmt.Sprintf("Dahua/Lorex CGI rejected encoder update: %v", err)
		} else {
			res.Warning = fmt.Sprintf("Camera rejected encoder settings (HTTP %d: %s)", st, strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(body)))
		}
		return res
	}

	if method, onvifErr := pushONVIFEncoderMedia2Or1(ctx, cam, rec); onvifErr == nil {
		rec.Codec, rec.Quality, rec.BitrateControl, rec.KeyframeSec, rec.OnvifSynced, rec.PushMethod = codec, quality, brc, kfSec, true, method
		res.Applied, res.Pushed, res.Method = rec, true, method
		return res
	} else {
		res.Applied.OnvifSynced = false
		res.Warning = fmt.Sprintf("Saved in Sauron, but camera rejected encoder push (%v)", onvifErr)
		return res
	}
}

func pushONVIFEncoderMedia2Or1(ctx context.Context, cam *models.Camera, rec models.CameraRecording) (string, error) {
	host, user, pass := CameraCredentials(*cam)
	if host == "" {
		return "", fmt.Errorf("camera IP missing")
	}
	base, devURL := camnet.BaseHTTPURL(host, cam.OnvifPort), camnet.BaseHTTPURL(host, cam.OnvifPort)+"/onvif/device_service"
	w, h := parseResolution(rec.Resolution)
	fps := rec.FPS
	if fps <= 0 {
		fps = 15
	}
	br := int(math.Round(rec.BitrateMbps * 1000.0))
	if br <= 0 {
		br = 4096
	}
	kfSec, quality := rec.KeyframeSec, rec.Quality
	if kfSec <= 0 {
		kfSec = 2
	}
	if quality < 1 || quality > 6 {
		quality = 6
	}
	govLen, enc, cbrAttr := fps*kfSec, "H264", "false"
	if strings.Contains(strings.ToUpper(rec.Codec), "265") || strings.Contains(strings.ToUpper(rec.Codec), "HEVC") {
		enc = "H265"
	}
	if strings.EqualFold(strings.TrimSpace(rec.BitrateControl), "CBR") {
		cbrAttr = "true"
	}

	media2URL := base + "/onvif/media2_service"
	if svcResp, st, err := soapCallWithTimeout(ctx, devURL, "http://www.onvif.org/ver10/device/wsdl/GetServices",
		`<tds:GetServices xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:IncludeCapability>false</tds:IncludeCapability></tds:GetServices>`, user, pass, 2500*time.Millisecond); err == nil && st == http.StatusOK {
		for _, ch := range strings.Split(svcResp, "Service>") {
			if strings.Contains(ch, "ver20/media/wsdl") {
				if x := validateSameHostURL(host, extractSimpleTag(ch, "XAddr")); x != "" {
					media2URL = x
					break
				}
			}
		}
	}
	if cfg2, st2, err2 := soapCallWithTimeout(ctx, media2URL, "http://www.onvif.org/ver20/media/wsdl/GetVideoEncoderConfigurations",
		`<tr2:GetVideoEncoderConfigurations xmlns:tr2="http://www.onvif.org/ver20/media/wsdl"/>`, user, pass, 3*time.Second); err2 == nil && st2 == http.StatusOK && !strings.Contains(cfg2, "Fault") {
		tok2, name2 := fallbackStr(extractAttr(cfg2, "Configurations", "token"), "VideoEncoderToken_1"), fallbackStr(extractSimpleTag(cfg2, "Name"), "MainEncoder")
		set2 := fmt.Sprintf(`<tr2:SetVideoEncoderConfiguration xmlns:tr2="http://www.onvif.org/ver20/media/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema"><tr2:Configuration token="%s" GovLength="%d" Profile="Main"><tt:Name>%s</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution><tt:RateControl ConstantBitRate="%s"><tt:FrameRateLimit>%d</tt:FrameRateLimit><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl><tt:Quality>%d</tt:Quality></tr2:Configuration></tr2:SetVideoEncoderConfiguration>`,
			xmlEscape(tok2), govLen, xmlEscape(name2), enc, w, h, cbrAttr, fps, br, quality)
		if r2, s2, e2 := soapCallWithTimeout(ctx, media2URL, "http://www.onvif.org/ver20/media/wsdl/SetVideoEncoderConfiguration", set2, user, pass, 4*time.Second); e2 == nil && s2 < 400 && !strings.Contains(r2, "Fault") {
			return "onvif-media2", nil
		}
	}

	mediaURL := base + "/onvif/media_service"
	if capResp, st, err := soapCallWithTimeout(ctx, devURL, "http://www.onvif.org/ver10/device/wsdl/GetCapabilities",
		`<tds:GetCapabilities xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Category>Media</tds:Category></tds:GetCapabilities>`, user, pass, 2500*time.Millisecond); err == nil && st == http.StatusOK {
		mediaURL = fallbackStr(validateSameHostURL(host, extractTagText(capResp, "Media", "XAddr")), mediaURL)
	}
	cfgResp, st, err := soapCallWithTimeout(ctx, mediaURL, "http://www.onvif.org/ver10/media/wsdl/GetVideoEncoderConfigurations",
		`<trt:GetVideoEncoderConfigurations xmlns:trt="http://www.onvif.org/ver10/media/wsdl"/>`, user, pass, 3*time.Second)
	if err != nil || st >= 400 {
		return "", fmt.Errorf("ONVIF GetVideoEncoderConfigurations failed (HTTP %d): %v", st, err)
	}
	tok, name, h264Block := fallbackStr(extractAttr(cfgResp, "Configurations", "token"), "VideoEncoderToken_1"), fallbackStr(extractSimpleTag(cfgResp, "Name"), "MainEncoder"), ""
	if enc == "H264" {
		h264Block = fmt.Sprintf(`<tt:H264><tt:GovLength>%d</tt:GovLength><tt:H264Profile>Main</tt:H264Profile></tt:H264>`, govLen)
	}
	setBody := fmt.Sprintf(`<trt:SetVideoEncoderConfiguration xmlns:trt="http://www.onvif.org/ver10/media/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema"><trt:Configuration token="%s"><tt:Name>%s</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution><tt:Quality>%d</tt:Quality><tt:RateControl><tt:FrameRateLimit>%d</tt:FrameRateLimit><tt:EncodingInterval>1</tt:EncodingInterval><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl>%s</trt:Configuration><trt:ForcePersistence>true</trt:ForcePersistence></trt:SetVideoEncoderConfiguration>`,
		xmlEscape(tok), xmlEscape(name), enc, w, h, quality, fps, br, h264Block)
	respBody, st, err := soapCallWithTimeout(ctx, mediaURL, "http://www.onvif.org/ver10/media/wsdl/SetVideoEncoderConfiguration", setBody, user, pass, 4*time.Second)
	if err != nil {
		return "", err
	}
	if st >= 400 || strings.Contains(respBody, "Fault") {
		return "", fmt.Errorf("ONVIF SetVideoEncoderConfiguration rejected (HTTP %d)", st)
	}
	return "onvif-media1", nil
}
