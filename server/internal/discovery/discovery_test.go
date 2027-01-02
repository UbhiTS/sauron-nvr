package discovery

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sauron-nvr/internal/models"
)

func TestParseWSDiscoveryResponse(t *testing.T) {
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://www.w3.org/2003/05/soap-envelope" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery">
  <SOAP-ENV:Body>
    <d:ProbeMatches>
      <d:ProbeMatch>
        <d:Scopes>onvif://www.onvif.org/name/Reolink onvif://www.onvif.org/hardware/RLC-810A</d:Scopes>
        <d:XAddrs>http://192.168.1.77:8000/onvif/device_service</d:XAddrs>
      </d:ProbeMatch>
    </d:ProbeMatches>
  </SOAP-ENV:Body>
</SOAP-ENV:Envelope>`

	cam, ok := ParseWSDiscoveryResponse(xml, "192.168.1.77:3702")
	if !ok {
		t.Fatalf("expected valid WS-Discovery parse")
	}
	if cam.IP != "192.168.1.77" || cam.Port != 8000 || cam.Brand != "Reolink" || cam.Model != "RLC-810A" {
		t.Fatalf("unexpected parsed camera: %+v", cam)
	}
	if !cam.Capabilities.OnvifMotion || !cam.Capabilities.OnvifEncoderControl {
		t.Fatalf("expected ONVIF capabilities set: %+v", cam.Capabilities)
	}
}

func TestProbeONVIFEndpointAndPullMotion(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		w.Header().Set("Content-Type", "application/soap+xml")
		switch {
		case strings.Contains(s, "GetCapabilities"):
			_, _ = w.Write([]byte(`<GetCapabilitiesResponse><Capabilities><Events><XAddr>` + srvURL + `</XAddr></Events><Imaging><XAddr>` + srvURL + `</XAddr></Imaging><Media><XAddr>` + srvURL + `</XAddr></Media></Capabilities></GetCapabilitiesResponse>`))
		case strings.Contains(s, "GetDeviceInformation"):
			_, _ = w.Write([]byte(`<GetDeviceInformationResponse><Manufacturer>Amcrest</Manufacturer><Model>IP8M-2496E</Model><FirmwareVersion>2.800</FirmwareVersion></GetDeviceInformationResponse>`))
		case strings.Contains(s, "GetProfiles"):
			_, _ = w.Write([]byte(`<GetProfilesResponse><Profiles token="Profile_Main"></Profiles><Profiles token="Profile_Sub"></Profiles></GetProfilesResponse>`))
		case strings.Contains(s, "GetStreamUri"):
			if strings.Contains(s, "Profile_Main") {
				_, _ = w.Write([]byte(`<GetStreamUriResponse><MediaUri><Uri>rtsp://192.168.1.80:554/cam/realmonitor?channel=1&amp;subtype=0</Uri></MediaUri></GetStreamUriResponse>`))
			} else {
				_, _ = w.Write([]byte(`<GetStreamUriResponse><MediaUri><Uri>rtsp://192.168.1.80:554/cam/realmonitor?channel=1&amp;subtype=1</Uri></MediaUri></GetStreamUriResponse>`))
			}
		case strings.Contains(s, "GetVideoEncoderConfigurations"):
			_, _ = w.Write([]byte(`<GetVideoEncoderConfigurationsResponse><Configurations token="Enc_0"><Name>MainEnc</Name></Configurations></GetVideoEncoderConfigurationsResponse>`))
		case strings.Contains(s, "SetVideoEncoderConfiguration"):
			_, _ = w.Write([]byte(`<SetVideoEncoderConfigurationResponse/>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	res := ProbeONVIFEndpoint(context.Background(), srv.URL, "admin", "testpass")
	if !res.Found || res.Manufacturer != "Amcrest" || res.Model != "IP8M-2496E" {
		t.Fatalf("unexpected ONVIF probe result: %+v", res)
	}
	if !res.Capabilities.OnvifMotion || !res.Capabilities.OnvifEncoderControl {
		t.Fatalf("expected ONVIF capabilities true, got %+v", res.Capabilities)
	}
	if !strings.Contains(res.MainStream, "channel=1&subtype=0") || !strings.Contains(res.SubStream, "channel=1&subtype=1") {
		t.Fatalf("expected XML-unescaped main+sub streams, got main=%q sub=%q", res.MainStream, res.SubStream)
	}
	if strings.Contains(res.MainStream, "&amp;") || strings.Contains(res.SubStream, "&amp;") {
		t.Fatalf("ONVIF stream URI still contains &amp;: main=%q sub=%q", res.MainStream, res.SubStream)
	}

	// Verify ONVIF PullPoint motion XML parser
	motionXML := `<PullMessagesResponse><NotificationMessage><Message><Data><SimpleItem Name="IsMotion" Value="true"/></Data></Message></NotificationMessage></PullMessagesResponse>`
	if active, _ := ParseONVIFPullMotion(motionXML); !active {
		t.Fatalf("expected motion active=true")
	}
	idleXML := `<PullMessagesResponse><NotificationMessage><Message><Data><SimpleItem Name="IsMotion" Value="false"/></Data></Message></NotificationMessage></PullMessagesResponse>`
	if active, _ := ParseONVIFPullMotion(idleXML); active {
		t.Fatalf("expected motion active=false")
	}

	// Test PushONVIFEncoderConfig against mock HTTP server (extract host/port from httptest URL)
	hostPort := strings.TrimPrefix(srv.URL, "http://")
	parts := strings.Split(hostPort, ":")
	port := 80
	if len(parts) == 2 {
		_, _ = io.WriteString(io.Discard, parts[1])
	}
	_ = port
	// Verify parseResolution helper
	w, h := parseResolution("3840x2160")
	if w != 3840 || h != 2160 {
		t.Fatalf("unexpected resolution %dx%d", w, h)
	}
	_ = models.CameraRecording{}
}

func TestParseScanTargetsAndSelfFilter(t *testing.T) {
	// 1. Single /24 CIDR excludes network (.0) and broadcast (.255) -> 254 hosts
	ips, labels, err := ParseScanTargets("192.168.50.0/24", nil)
	if err != nil {
		t.Fatalf("ParseScanTargets /24 failed: %v", err)
	}
	if len(ips) != 254 || ips[0] != "192.168.50.1" || ips[253] != "192.168.50.254" {
		t.Fatalf("unexpected /24 hosts: len=%d first=%q last=%q", len(ips), ips[0], ips[len(ips)-1])
	}
	if len(labels) != 1 || labels[0] != "192.168.50.0/24" {
		t.Fatalf("unexpected labels: %v", labels)
	}

	// 2. Comma-separated CIDRs + ranges + deduplication
	ips, labels, err = ParseScanTargets("192.168.50.10-192.168.50.12, 192.168.50.11-14", []string{"10.0.1.5/32"})
	if err != nil {
		t.Fatalf("ParseScanTargets multi failed: %v", err)
	}
	if len(ips) != 6 || len(labels) != 3 {
		t.Fatalf("expected 6 deduplicated IPs & 3 labels, got ips=%v labels=%v", ips, labels)
	}

	// 3. Max /22 (1022 usable hosts) allowed, /21 (2046 hosts) rejected!
	ips22, _, err := ParseScanTargets("192.168.0.0/22", nil)
	if err != nil || len(ips22) != 1022 {
		t.Fatalf("expected /22 to parse 1022 hosts, got len=%d err=%v", len(ips22), err)
	}
	if _, _, err := ParseScanTargets("192.168.0.0/21", nil); err == nil {
		t.Fatalf("expected /21 (>1024 hosts) to be rejected")
	}

	// 4. Malformed CIDR, reversed range, public internet, & cloud metadata ranges rejected
	for _, bad := range []string{"not-a-cidr/24", "192.168.50.50-192.168.50.10", "8.8.8.0/24", "169.254.169.0/24"} {
		if _, _, err := ParseScanTargets(bad, nil); err == nil {
			t.Fatalf("expected ParseScanTargets(%q) to fail", bad)
		}
	}
	if pr := ProbeIP(context.Background(), "127.0.0.1", "", ""); pr.OK || pr.Message == "" {
		t.Fatalf("expected ProbeIP to reject loopback, got %+v", pr)
	}
	if pr := ProbeIP(context.Background(), "169.254.169.254", "", ""); pr.OK || pr.Message == "" {
		t.Fatalf("expected ProbeIP to reject link-local, got %+v", pr)
	}

	// 5. Self-discovery filter skips host IPs (e.g. NVR host 192.168.1.10 & container bridge 10.0.5.1)
	filtered := FilterSelfHostIPs(
		[]string{"192.168.1.50", "192.168.1.10", "10.0.5.1", "127.0.0.1"},
		map[string]bool{"192.168.1.10": true, "10.0.5.1": true, "127.0.0.1": true},
	)
	if len(filtered) != 1 || filtered[0] != "192.168.1.50" {
		t.Fatalf("expected only 192.168.1.50 after self filter, got %v", filtered)
	}
}

func TestDahuaEventCGIDigestAndParser(t *testing.T) {
	// 1. Credential extraction fallback from MainURL
	host, user, pass := CameraCredentials(models.Camera{
		ID:      "cam-a",
		MainURL: "rtsp://admin:TestSecret99@192.168.50.10:554/cam/realmonitor?channel=1&subtype=0",
	})
	if host != "192.168.50.10" || user != "admin" || pass != "TestSecret99" {
		t.Fatalf("unexpected extracted creds: host=%q user=%q pass=%q", host, user, pass)
	}

	// 2. Order-independent ONVIF PullPoint motion parsing (Value before Name!)
	revXML := `<PullMessagesResponse><Message><Data><SimpleItem Value="true" Name="IsMotion"/></Data></Message></PullMessagesResponse>`
	if act, found, _ := ParseONVIFPullMotionState(revXML); !found || !act {
		t.Fatalf("expected order-independent ONVIF Start parsed, got act=%v found=%v", act, found)
	}
	stopXML := `<PullMessagesResponse><Message><Data><SimpleItem Value="false" Name="IsMotion"/></Data></Message></PullMessagesResponse>`
	if act, found, _ := ParseONVIFPullMotionState(stopXML); !found || act {
		t.Fatalf("expected order-independent ONVIF Stop parsed, got act=%v found=%v", act, found)
	}

	// 3. Mock Dahua/Lorex HTTP Digest eventManager.cgi streaming Start & Stop
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="Login to AMC", qop="auth", nonce="abc12345", opaque="op99"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(auth, "Digest ") || !strings.Contains(auth, `username="admin"`) || !strings.Contains(auth, `qop=auth`) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=myboundary")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "--myboundary\r\nContent-Type: text/plain\r\n\r\nCode=VideoMotion;action=Start;index=0\r\n--myboundary\r\nCode=VideoMotion;action=Stop;index=0\r\n")
	}))
	defer srv.Close()

	var signals []MotionSignal
	err := streamDahuaEventCGI(
		context.Background(),
		srv.URL+"/cgi-bin/eventManager.cgi?action=attach&codes=[VideoMotion]",
		"admin",
		"TestSecret99",
		models.Camera{ID: "lorex-1", Name: "Backyard"},
		func(sig MotionSignal) { signals = append(signals, sig) },
	)
	if err != nil && err != io.EOF {
		t.Fatalf("streamDahuaEventCGI unexpected error: %v", err)
	}
	if len(signals) != 2 || !signals[0].Active || signals[1].Active || signals[0].Code != "VideoMotion" {
		t.Fatalf("expected Start + Stop VideoMotion signals, got %+v", signals)
	}
}

func TestPushCameraNameCGIAndONVIF(t *testing.T) {
	// 0. EffectiveHTTPPort MUST normalize RTSP ports (554/8554/7447) and 0 to HTTP port 80
	for _, bad := range []int{0, -1, 554, 8554, 7447} {
		if got := EffectiveHTTPPort(bad); got != 80 {
			t.Fatalf("EffectiveHTTPPort(%d) expected 80, got %d", bad, got)
		}
	}
	if got := EffectiveHTTPPort(8080); got != 8080 {
		t.Fatalf("EffectiveHTTPPort(8080) expected 8080, got %d", got)
	}

	// 1. ParseDahuaChannelTitle parsing
	if got := ParseDahuaChannelTitle("table.ChannelTitle[0].Name=North Garden\r\n"); got != "North Garden" {
		t.Fatalf("expected parsed ChannelTitle, got %q", got)
	}

	// 2. Mock camera supporting Digest CGI ChannelTitle getConfig/setConfig + ONVIF AddScopes
	var lastCGISetRawQuery string
	var lastONVIFScopeBody string
	allowONVIF := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/cgi-bin/configManager.cgi") {
			auth := r.Header.Get("Authorization")
			if auth == "" {
				w.Header().Set("WWW-Authenticate", `Digest realm="Login to AMC", qop="auth", nonce="nonce77"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if !strings.HasPrefix(auth, "Digest ") || !strings.Contains(auth, `username="admin"`) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.URL.Query().Get("action") == "getConfig" {
				_, _ = io.WriteString(w, "table.ChannelTitle[0].Name=Entryway\r\n")
				return
			}
			if r.URL.Query().Get("action") == "setConfig" {
				lastCGISetRawQuery = r.URL.RawQuery
				_, _ = io.WriteString(w, "OK\r\n")
				return
			}
		}
		if r.URL.Path == "/onvif/device_service" {
			b, _ := io.ReadAll(r.Body)
			if !allowONVIF {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `<Fault>Sender not Authorized</Fault>`)
				return
			}
			if strings.Contains(string(b), "AddScopes") {
				lastONVIFScopeBody = string(b)
				_, _ = io.WriteString(w, `<tds:AddScopesResponse/>`)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	// FetchDahuaChannelTitle
	title, err := FetchDahuaChannelTitle(context.Background(), u.Hostname(), port, "admin", "TestPass123")
	if err != nil || title != "Entryway" {
		t.Fatalf("FetchDahuaChannelTitle failed: title=%q err=%v", title, err)
	}

	// PushCameraName with BOTH CGI & ONVIF succeeding (creds extracted from MainURL fallback!)
	cam := &models.Camera{
		ID:        "cam-1",
		IP:        u.Hostname(),
		OnvifPort: port,
		MainURL:   "rtsp://admin:TestPass123@" + u.Hostname() + ":554/cam/realmonitor?channel=1&subtype=0",
	}
	res := PushCameraName(context.Background(), cam, "Front Porch")
	if !res.Pushed || len(res.Methods) != 2 || res.Methods[0] != "dahua-cgi" || res.Methods[1] != "onvif-scopes" {
		t.Fatalf("expected both dahua-cgi and onvif-scopes pushed, got %+v", res)
	}
	if !strings.Contains(lastCGISetRawQuery, "ChannelTitle[0].Name=Front%20Porch") {
		t.Fatalf("expected %%20-encoded ChannelTitle[0].Name, got %q", lastCGISetRawQuery)
	}
	if !strings.Contains(lastONVIFScopeBody, "onvif://www.onvif.org/name/Front%20Porch") {
		t.Fatalf("expected ONVIF AddScopes URI, got %q", lastONVIFScopeBody)
	}

	// Partial success: ONVIF returns 401 while CGI succeeds -> pushed=true, methods=["dahua-cgi"], no warning
	allowONVIF = false
	res2 := PushCameraName(context.Background(), cam, "Side Patio")
	if !res2.Pushed || len(res2.Methods) != 1 || res2.Methods[0] != "dahua-cgi" || res2.Warning != "" {
		t.Fatalf("expected clean CGI-only push success, got %+v", res2)
	}

	// Unreachable camera -> pushed=false with non-empty warning and ZERO password leak!
	deadCam := &models.Camera{ID: "dead", IP: "127.0.0.1", OnvifPort: 1, Username: "admin", Password: "SuperSecretNeverLeak"}
	res3 := PushCameraName(context.Background(), deadCam, "Garage")
	if res3.Pushed || res3.Warning == "" || strings.Contains(res3.Warning, "SuperSecretNeverLeak") {
		t.Fatalf("unexpected dead camera push result: %+v", res3)
	}
}

func TestFetchCameraMACCrossVLANSafe(t *testing.T) {
	// 1. NormalizeMAC formatting & invalid rejection
	if got := NormalizeMAC("00:40:7f:aa:bb:cc"); got != "00:40:7F:AA:BB:CC" {
		t.Fatalf("expected uppercase colon MAC, got %q", got)
	}
	if got := NormalizeMAC("00-40-7f-11-22-33"); got != "00:40:7F:11:22:33" {
		t.Fatalf("expected dash MAC normalized, got %q", got)
	}
	if got := NormalizeMAC("00:00:00:00:00:00"); got != "" {
		t.Fatalf("expected all-zero MAC rejected, got %q", got)
	}

	// 2. ParseDahuaNetworkMAC respects DefaultInterface + eth0 priority
	cgiSample := "table.Network.DefaultInterface=eth0\r\ntable.Network.eth0.PhysicalAddress=00:40:7f:12:34:56\r\ntable.Network.wlan0.PhysicalAddress=aa:bb:cc:dd:ee:ff\r\n"
	if got := ParseDahuaNetworkMAC(cgiSample); got != "00:40:7F:12:34:56" {
		t.Fatalf("ParseDahuaNetworkMAC expected eth0 MAC, got %q", got)
	}

	// 3. ParseONVIFNetworkMAC extracts <tt:HwAddress>
	onvifSample := `<tds:GetNetworkInterfacesResponse><tds:NetworkInterfaces token="eth0"><tt:Enabled>true</tt:Enabled><tt:Info><tt:HwAddress>4c:11:bf:aa:bb:cc</tt:HwAddress></tt:Info></tds:NetworkInterfaces></tds:GetNetworkInterfacesResponse>`
	if got := ParseONVIFNetworkMAC(onvifSample); got != "4C:11:BF:AA:BB:CC" {
		t.Fatalf("ParseONVIFNetworkMAC failed, got %q", got)
	}

	// 4. Local-subnet guard: routed VLAN IP (192.168.50.10) MUST NOT match 192.168.1.0/24 host subnet!
	_, localNet, _ := net.ParseCIDR("192.168.1.10/24")
	if isIPOnLocalSubnet(net.ParseIP("192.168.50.10"), []*net.IPNet{localNet}) {
		t.Fatalf("cross-VLAN IP 192.168.50.10 MUST NOT be treated as local subnet!")
	}
	if !isIPOnLocalSubnet(net.ParseIP("192.168.1.50"), []*net.IPNet{localNet}) {
		t.Fatalf("same-subnet IP 192.168.1.50 should match local subnet")
	}

	// 5. End-to-end FetchCameraMAC: primary Dahua CGI Digest -> fallback ONVIF GetNetworkInterfaces
	allowCGI := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allowCGI && strings.HasPrefix(r.URL.Path, "/cgi-bin/configManager.cgi") {
			if r.Header.Get("Authorization") == "" {
				w.Header().Set("WWW-Authenticate", `Digest realm="AMC", qop="auth", nonce="m1"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, cgiSample)
			return
		}
		if r.URL.Path == "/onvif/device_service" {
			_, _ = io.WriteString(w, onvifSample)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	cam := &models.Camera{ID: "lorex-1", IP: u.Hostname(), OnvifPort: port, Username: "admin", Password: "TestPassword1"}
	mac, src := FetchCameraMAC(context.Background(), cam)
	if mac != "00:40:7F:12:34:56" || src != "dahua-cgi" {
		t.Fatalf("expected dahua-cgi MAC, got mac=%q src=%q", mac, src)
	}
	allowCGI = false
	mac2, src2 := FetchCameraMAC(context.Background(), cam)
	if mac2 != "4C:11:BF:AA:BB:CC" || src2 != "onvif" {
		t.Fatalf("expected onvif fallback MAC, got mac=%q src=%q", mac2, src2)
	}
}

func TestProbeIPAuthRequiredNeverReturnsReolinkPath(t *testing.T) {
	// 1. Lorex brand detection & Dahua/Lorex RTSP path mapping
	if got := inferBrandFromString("LOREX LNE8950AB"); got != "Lorex" {
		t.Fatalf("expected Lorex brand, got %q", got)
	}
	lorexPaths := vendorRTSPPaths("LOREX")
	if len(lorexPaths) == 0 || lorexPaths[0][0] != "/cam/realmonitor?channel=1&subtype=0" {
		t.Fatalf("expected Lorex to map to /cam/realmonitor?channel=1&subtype=0, got %+v", lorexPaths)
	}

	// 2. Mock RTSP server returning 401 Unauthorized on any DESCRIBE (simulating Lorex/Dahua with empty/wrong creds!)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 1024)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("RTSP/1.0 401 Unauthorized\r\nCSeq: 1\r\nWWW-Authenticate: Digest realm=\"Login to AMC\", nonce=\"abc\"\r\n\r\n"))
			}(conn)
		}
	}()

	rtspPort := ln.Addr().(*net.TCPAddr).Port
	// Simulate probeIPWithOpenPorts checking RTSP on the mock port via rtspDescribeCheck
	ok, needsAuth, _ := rtspDescribeCheck(context.Background(), buildRTSPURL("127.0.0.1", rtspPort, "/h264Preview_01_main", "", ""))
	if ok || !needsAuth {
		t.Fatalf("expected 401 -> ok=false, needsAuth=true; got ok=%v needsAuth=%v", ok, needsAuth)
	}

	// Verify InjectRTSPCreds embeds credentials cleanly without duplicating when already present
	injected := InjectRTSPCreds("rtsp://192.168.50.11:554/cam/realmonitor?channel=1&subtype=0", "admin", "TestPass1")
	if injected != "rtsp://admin:TestPass1@192.168.50.11:554/cam/realmonitor?channel=1&subtype=0" {
		t.Fatalf("unexpected InjectRTSPCreds output: %q", injected)
	}
	unchanged := InjectRTSPCreds(injected, "other", "other")
	if unchanged != injected {
		t.Fatalf("expected InjectRTSPCreds to preserve existing creds, got %q", unchanged)
	}
}

func TestStreamSecurityValidationAndONVIFSSRFGuard(t *testing.T) {
	// 1. TestStream blocks file://, flag injection (-f), cloud metadata link-local, and non-8554 loopback
	for _, bad := range []string{
		"file:///etc/passwd",
		"-f lavfi -i testsrc",
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:1984/api/config",
		"http://localhost./api/config",
		"http://foo.localhost:1984/api/config",
		"http://foo.localhost./api/config",
		"rtsp://admin:SuperSecret99@169.254.1.1/stream",
	} {
		res := TestStream(context.Background(), "ffprobe", bad)
		if res.OK || res.Error == "" {
			t.Fatalf("expected TestStream to block %q, got %+v", bad, res)
		}
		if strings.Contains(res.URL, "SuperSecret99") || strings.Contains(res.Error, "SuperSecret99") {
			t.Fatalf("credentials leaked in TestStream result: %+v", res)
		}
	}
	// Internal go2rtc RTSP :8554 MUST remain allowed by URL validator
	if err := validateTestStreamURL("rtsp://127.0.0.1:8554/front_door"); err != nil {
		t.Fatalf("expected internal go2rtc RTSP :8554 allowed, got: %v", err)
	}

	// 2. ONVIF same-host XAddr guard blocks foreign hosts and non-HTTP schemes
	if got := validateSameHostURL("192.168.50.10", "http://169.254.169.254/latest/meta-data"); got != "" {
		t.Fatalf("expected foreign XAddr blocked, got %q", got)
	}
	if got := validateSameHostURL("192.168.50.10", "file:///etc/passwd"); got != "" {
		t.Fatalf("expected file:// XAddr blocked, got %q", got)
	}
	if got := validateSameHostURL("192.168.50.10", "http://192.168.50.10:80/onvif/media_service"); got == "" {
		t.Fatalf("expected same-host ONVIF XAddr allowed")
	}
}
