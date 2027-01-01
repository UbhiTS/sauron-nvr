package discovery

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/models"
)

// MotionSignal represents a real-time camera-native motion Start/Stop notification.
type MotionSignal struct {
	Camera models.Camera
	Active bool
	Code   string
	Source string
}

var (
	errMotionCGIUnsupported = errors.New("camera does not support Dahua/Lorex eventManager.cgi")
	reSimpleItem            = regexp.MustCompile(`(?is)<(?:[a-zA-Z0-9_-]+:)?SimpleItem\b([^>]+)>`)
	reAttrName              = regexp.MustCompile(`(?i)\bName\s*=\s*"([^"]+)"`)
	reAttrValue             = regexp.MustCompile(`(?i)\bValue\s*=\s*"([^"]+)"`)
)

// EffectiveHTTPPort normalizes HTTP/ONVIF port so RTSP ports never get dialed over HTTP.
func EffectiveHTTPPort(onvifPort int) int { return camnet.EffectiveHTTPPort(onvifPort) }

// CameraCredentials resolves host, user, and pass from explicit fields with fallback to MainURL/SubURL.
func CameraCredentials(cam models.Camera) (host, user, pass string) {
	return camnet.CameraCredentials(cam)
}

// ParseDahuaEventLine parses one line from Dahua/Lorex /cgi-bin/eventManager.cgi?action=attach.
func ParseDahuaEventLine(line string) (code, action string, ok bool) {
	s := strings.TrimSpace(line)
	if !strings.Contains(s, "Code=") || !strings.Contains(s, "action=") {
		return "", "", false
	}
	for _, p := range strings.Split(s, ";") {
		if kv := strings.SplitN(strings.TrimSpace(p), "=", 2); len(kv) == 2 {
			switch strings.ToLower(strings.TrimSpace(kv[0])) {
			case "code":
				code = strings.TrimSpace(kv[1])
			case "action":
				action = strings.TrimSpace(kv[1])
			}
		}
	}
	lc, la := strings.ToLower(code), strings.ToLower(action)
	if code == "" || action == "" ||
		(!strings.Contains(lc, "motion") && !strings.Contains(lc, "human") && !strings.Contains(lc, "vehicle")) ||
		(la != "start" && la != "stop" && la != "pulse") {
		return "", "", false
	}
	return code, action, true
}

// RunCameraMotionListener subscribes to native camera motion events at ~0% NAS CPU (Dahua CGI -> ONVIF PullPoint).
func RunCameraMotionListener(ctx context.Context, cam models.Camera, onSignal func(MotionSignal)) {
	host, user, pass := camnet.CameraCredentials(cam)
	if host == "" {
		return
	}
	port := camnet.EffectiveHTTPPort(cam.OnvifPort)
	cgiURL, backoff := camnet.BaseHTTPURL(host, port)+"/cgi-bin/eventManager.cgi?action=attach&codes=[VideoMotion]", 2*time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := streamDahuaEventCGI(ctx, cgiURL, user, pass, cam, onSignal)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errMotionCGIUnsupported) {
			log.Printf("[motion:%s] CGI eventManager unsupported on %s - switching to ONVIF PullPoint", cam.ID, host)
			runONVIFPullPointLoop(ctx, cam, host, port, user, pass, onSignal)
			return
		}
		if time.Since(started) >= 30*time.Second {
			backoff = 2 * time.Second
		}
		wait := camnet.JitteredBackoff(backoff)
		log.Printf("[motion:%s] CGI event stream disconnected (%v), reconnecting in %s", cam.ID, err, wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(30*time.Second, backoff*2)
	}
}

func streamDahuaEventCGI(ctx context.Context, rawURL, user, pass string, cam models.Camera, onSignal func(MotionSignal)) error {
	tr := &http.Transport{
		Proxy: nil, DisableKeepAlives: true, ResponseHeaderTimeout: 10 * time.Second,
		DialContext: (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := camnet.DoAuthedHTTPGet(ctx, client, rawURL, user, pass)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusBadRequest, http.StatusNotImplemented, http.StatusMethodNotAllowed:
		return errMotionCGIUnsupported
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("HTTP %d unauthorized", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from eventManager.cgi", resp.StatusCode)
	}
	if u, _ := url.Parse(rawURL); u != nil {
		log.Printf("[motion:%s] connected to camera-native CGI VideoMotion stream (%s)", cam.ID, u.Host)
	}
	// Bounded 64KB line scanner prevents OOM on malformed newline-free streams.
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 4096), 64*1024)
	for sc.Scan() {
		if code, action, ok := ParseDahuaEventLine(sc.Text()); ok && onSignal != nil {
			la := strings.ToLower(action)
			onSignal(MotionSignal{Camera: cam, Active: la == "start" || la == "pulse", Code: code, Source: "camera-native-cgi"})
			if la == "pulse" {
				onSignal(MotionSignal{Camera: cam, Active: false, Code: code, Source: "camera-native-cgi"})
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return io.EOF
}

// ParseONVIFPullMotionState parses ONVIF PullMessagesResponse XML in attribute-order-independent fashion.
func ParseONVIFPullMotionState(xmlBody string) (active, found bool, topic string) {
	if !strings.Contains(strings.ToLower(xmlBody), "motion") {
		return false, false, ""
	}
	for _, m := range reSimpleItem.FindAllStringSubmatch(xmlBody, -1) {
		nm, vm := reAttrName.FindStringSubmatch(m[1]), reAttrValue.FindStringSubmatch(m[1])
		if len(nm) < 2 || len(vm) < 2 {
			continue
		}
		name, val := strings.ToLower(strings.TrimSpace(nm[1])), strings.ToLower(strings.TrimSpace(vm[1]))
		if name == "ismotion" || name == "state" || name == "logicalstate" {
			found = true
			if val == "true" || val == "1" {
				return true, true, "RuleEngine/CellMotionDetector/Motion"
			}
			active = false
		}
	}
	if found {
		return active, true, "RuleEngine/CellMotionDetector/Motion"
	}
	return false, false, ""
}

func runONVIFPullPointLoop(ctx context.Context, cam models.Camera, host string, port int, user, pass string, onSignal func(MotionSignal)) {
	base := camnet.BaseHTTPURL(host, port)
	devURL, eventsURL, backoff := base+"/onvif/device_service", base+"/onvif/event_service", 5*time.Second
	for ctx.Err() == nil {
		if capResp, st, err := soapCallWithTimeout(ctx, devURL, "http://www.onvif.org/ver10/device/wsdl/GetCapabilities",
			`<tds:GetCapabilities xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Category>Events</tds:Category></tds:GetCapabilities>`, user, pass, 6*time.Second); err == nil && st == http.StatusOK {
			eventsURL = fallbackStr(validateSameHostURL(host, extractTagText(capResp, "Events", "XAddr")), eventsURL)
		}
		subResp, st, err := soapCallWithTimeout(ctx, eventsURL, "http://www.onvif.org/ver10/events/wsdl/EventPortType/CreatePullPointSubscriptionRequest",
			`<tev:CreatePullPointSubscription xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><tev:InitialTerminationTime>PT60S</tev:InitialTerminationTime></tev:CreatePullPointSubscription>`, user, pass, 8*time.Second)
		if err != nil || st >= 400 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(camnet.JitteredBackoff(backoff)):
			}
			backoff = min(60*time.Second, backoff*2)
			continue
		}
		pullAddr := fallbackStr(validateSameHostURL(host, extractSimpleTag(subResp, "Address")), eventsURL)
		backoff = 5 * time.Second
		log.Printf("[motion:%s] subscribed to ONVIF PullPoint %s", cam.ID, pullAddr)
		for ctx.Err() == nil {
			t0 := time.Now()
			pullResp, pSt, pErr := soapCallWithTimeout(ctx, pullAddr, "http://www.onvif.org/ver10/events/wsdl/PullPointSubscription/PullMessagesRequest",
				`<tev:PullMessages xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><tev:Timeout>PT10S</tev:Timeout><tev:MessageLimit>8</tev:MessageLimit></tev:PullMessages>`, user, pass, 20*time.Second)
			if pErr != nil || pSt >= 400 {
				break
			}
			if active, found, _ := ParseONVIFPullMotionState(pullResp); found && onSignal != nil {
				onSignal(MotionSignal{Camera: cam, Active: active, Code: "ONVIFMotion", Source: "camera-native-onvif"})
			}
			if time.Since(t0) < 250*time.Millisecond {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
	}
}
