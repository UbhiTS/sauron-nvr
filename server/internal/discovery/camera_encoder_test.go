package discovery

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sauron-nvr/internal/models"
)

func TestParseDahuaEncoderCaps_Landscape4KAndPortrait4MP(t *testing.T) {
	caps4K := `
caps[0].MainFormat[0].Video.BitRateOptions=768,6912
caps[0].MainFormat[0].Video.CompressionTypes=H.264,H.265
caps[0].MainFormat[0].Video.FPSMax=15
caps[0].MainFormat[0].Video.ResolutionTypes=3840x2160,2688x1520,2560x1440,1080P,720P
`
	enc4K := `
table.Encode[0].MainFormat[0].Video.Compression=H.265
table.Encode[0].MainFormat[0].Video.Width=3840
table.Encode[0].MainFormat[0].Video.Height=2160
table.Encode[0].MainFormat[0].Video.FPS=15
table.Encode[0].MainFormat[0].Video.GOP=30
table.Encode[0].MainFormat[0].Video.BitRate=6912
table.Encode[0].MainFormat[0].Video.BitRateControl=VBR
table.Encode[0].MainFormat[0].Video.Quality=6
`
	got := ParseDahuaEncoderCaps(caps4K, enc4K, "table.VideoInOptions[0].Rotate90=0\n")
	if got == nil {
		t.Fatal("expected non-nil 4K caps")
	}
	if got.IsPortrait || got.MaxFPS != 15 || got.MinBitrateKbps != 768 || got.MaxBitrateKbps != 6912 || got.CurrentResolution != "3840x2160" || got.CurrentQuality != 6 {
		t.Fatalf("unexpected 4K caps: %+v", got)
	}

	// Portrait mode (Main Door Rotate90=2): must cap rotated height <= 2160px (LG M16P UHD scaler ceiling),
	// filtering out both 4K (3840) and 2688 (>2160) so 1080x1920 is offered first!
	capsPort := `
caps[0].MainFormat[0].Video.BitRateOptions=1024,8704
caps[0].MainFormat[0].Video.CompressionTypes=H.264,H.265
caps[0].MainFormat[0].Video.FPSMax=25
caps[0].MainFormat[0].Video.ResolutionTypes=3840x2160,3072x2048,2688x1520,2560x1440,1080P,720P
`
	encPort := `
table.Encode[0].MainFormat[0].Video.Compression=H.265
table.Encode[0].MainFormat[0].Video.Width=2688
table.Encode[0].MainFormat[0].Video.Height=1520
table.Encode[0].MainFormat[0].Video.FPS=25
table.Encode[0].MainFormat[0].Video.GOP=50
table.Encode[0].MainFormat[0].Video.BitRate=8704
table.Encode[0].MainFormat[0].Video.BitRateControl=VBR
table.Encode[0].MainFormat[0].Video.Quality=6
`
	gotPort := ParseDahuaEncoderCaps(capsPort, encPort, "table.VideoInOptions[0].Rotate90=2\n")
	if gotPort == nil {
		t.Fatal("expected non-nil portrait caps")
	}
	if !gotPort.IsPortrait || gotPort.Rotate90 != 2 || gotPort.CurrentResolution != "1520x2688" || gotPort.MaxFPS != 25 || gotPort.MaxBitrateKbps != 8704 {
		t.Fatalf("unexpected portrait caps: %+v", gotPort)
	}
	for _, r := range gotPort.Resolutions {
		if r == "3840x2160" || r == "2160x3840" || r == "1520x2688" || r == "1440x2560" {
			t.Fatalf("portrait caps should exclude >2160px vertical height resolution %q, got %v", r, gotPort.Resolutions)
		}
	}
	if len(gotPort.Resolutions) == 0 || gotPort.Resolutions[0] != "1080x1920" {
		t.Fatalf("expected 1080x1920 first in portrait resolutions, got %v", gotPort.Resolutions)
	}
}

func TestPushCameraEncoderConfig_DahuaCGIAndPortraitConversion(t *testing.T) {
	var setQuery url.Values
	var smartOffMain, smartOffSub bool
	curW, curH := 2688, 1520
	curBitrate := 6144
	curQuality := 4

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case strings.Contains(r.URL.Path, "configManager.cgi") && q.Get("action") == "getConfig" && q.Get("name") == "Encode":
			fmt.Fprintf(w, "table.Encode[0].MainFormat[0].Video.Compression=H.265\ntable.Encode[0].MainFormat[0].Video.Width=%d\ntable.Encode[0].MainFormat[0].Video.Height=%d\ntable.Encode[0].MainFormat[0].Video.FPS=25\ntable.Encode[0].MainFormat[0].Video.GOP=50\ntable.Encode[0].MainFormat[0].Video.BitRate=%d\ntable.Encode[0].MainFormat[0].Video.BitRateControl=VBR\ntable.Encode[0].MainFormat[0].Video.Quality=%d\n", curW, curH, curBitrate, curQuality)
		case strings.Contains(r.URL.Path, "encode.cgi"):
			fmt.Fprint(w, "caps[0].MainFormat[0].Video.BitRateOptions=1024,8704\ncaps[0].MainFormat[0].Video.CompressionTypes=H.264,H.265\ncaps[0].MainFormat[0].Video.FPSMax=25\ncaps[0].MainFormat[0].Video.ResolutionTypes=2688x1520,1080P,720P\n")
		case strings.Contains(r.URL.Path, "configManager.cgi") && q.Get("action") == "getConfig" && q.Get("name") == "VideoInOptions":
			fmt.Fprint(w, "table.VideoInOptions[0].Rotate90=2\n")
		case strings.Contains(r.URL.Path, "configManager.cgi") && q.Get("action") == "setConfig":
			if q.Get("SmartEncode[0].Enable") == "false" {
				smartOffMain = true
				fmt.Fprint(w, "OK\r\n")
				return
			}
			if q.Get("SmartEncode[1].Enable") == "false" {
				smartOffSub = true
				fmt.Fprint(w, "OK\r\n")
				return
			}
			setQuery = q
			if wVal, err := strconv.Atoi(q.Get("Encode[0].MainFormat[0].Video.Width")); err == nil && wVal > 0 {
				curW = wVal
			}
			if hVal, err := strconv.Atoi(q.Get("Encode[0].MainFormat[0].Video.Height")); err == nil && hVal > 0 {
				curH = hVal
			}
			if br, err := strconv.Atoi(q.Get("Encode[0].MainFormat[0].Video.BitRate")); err == nil {
				curBitrate = br
			}
			if ql, err := strconv.Atoi(q.Get("Encode[0].MainFormat[0].Video.Quality")); err == nil {
				curQuality = ql
			}
			fmt.Fprint(w, "OK\r\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	cam := &models.Camera{ID: "main-door", IP: u.Hostname(), OnvifPort: port}
	res := PushCameraEncoderConfig(context.Background(), cam, models.CameraRecording{
		Resolution:     "1520x2688",
		Codec:          "H.265",
		FPS:            25,
		KeyframeSec:    2,
		BitrateMbps:    8.7,
		Quality:        6,
		BitrateControl: "VBR",
	})
	if !res.Pushed || res.Method != "dahua-cgi" {
		t.Fatalf("expected dahua-cgi push success, got %+v", res)
	}
	if setQuery.Get("Encode[0].MainFormat[0].Video.Width") != "1920" || setQuery.Get("Encode[0].MainFormat[0].Video.Height") != "1080" {
		t.Fatalf("expected portrait sensor clamped to 1920x1080 (<=2160 vertical ceiling), got %sx%s", setQuery.Get("Encode[0].MainFormat[0].Video.Width"), setQuery.Get("Encode[0].MainFormat[0].Video.Height"))
	}
	if !smartOffMain || !smartOffSub {
		t.Fatalf("expected SmartEncode[0/1].Enable=false pushed, got main=%v sub=%v", smartOffMain, smartOffSub)
	}
	if res.Applied.Resolution != "1080x1920" || res.Applied.Quality != 6 {
		t.Fatalf("unexpected applied profile: %+v", res.Applied)
	}
}

func TestPushCameraEncoderConfig_ONVIFMedia2H265NoH264Tag(t *testing.T) {
	var sawMedia2Body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "cgi-bin") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		switch {
		case strings.Contains(body, "GetServices"):
			fmt.Fprintf(w, `<GetServicesResponse><Service><Namespace>http://www.onvif.org/ver20/media/wsdl</Namespace><XAddr>%s/onvif/media2_service</XAddr></Service></GetServicesResponse>`, "http://"+r.Host)
		case strings.Contains(body, "GetVideoEncoderConfigurations"):
			fmt.Fprint(w, `<GetVideoEncoderConfigurationsResponse><Configurations token="enc1"><Name>Main</Name></Configurations></GetVideoEncoderConfigurationsResponse>`)
		case strings.Contains(body, "SetVideoEncoderConfiguration"):
			sawMedia2Body = body
			fmt.Fprint(w, `<SetVideoEncoderConfigurationResponse/>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	cam := &models.Camera{ID: "non-dahua", IP: u.Hostname(), OnvifPort: port}
	res := PushCameraEncoderConfig(context.Background(), cam, models.CameraRecording{
		Resolution:  "3840x2160",
		Codec:       "H.265",
		FPS:         15,
		KeyframeSec: 2,
		BitrateMbps: 6.9,
		Quality:     6,
	})
	if !res.Pushed || res.Method != "onvif-media2" {
		t.Fatalf("expected onvif-media2 push success, got %+v", res)
	}
	if strings.Contains(sawMedia2Body, "<tt:H264>") {
		t.Fatalf("must NOT emit <tt:H264> for H.265 ONVIF push: %s", sawMedia2Body)
	}
	if !strings.Contains(sawMedia2Body, "<tt:Encoding>H265</tt:Encoding>") {
		t.Fatalf("expected H265 encoding in ONVIF Media2 body: %s", sawMedia2Body)
	}
}
