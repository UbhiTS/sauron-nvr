package discovery

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/models"
)

// MaxScanHosts bounds custom CIDR/range discovery sweeps to /22 (1024 hosts max).
const MaxScanHosts = 1024

var (
	reXAddrs         = regexp.MustCompile(`(?is)<[^:>]*:?XAddrs[^>]*>([^<]+)</`)
	reScopes         = regexp.MustCompile(`(?is)<[^:>]*:?Scopes[^>]*>([^<]+)</`)
	reProfileTokens  = regexp.MustCompile(`(?is)<(?:[a-zA-Z0-9_-]+:)?Profiles[^>]*token="([^"]+)"`)
	xmlRegexCache    sync.Map
	camHTTPTransport = &http.Transport{
		Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		MaxIdleConns: 32, MaxIdleConnsPerHost: 4, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 10 * time.Second,
	}
)

func cachedRegexp(pattern string) *regexp.Regexp {
	if v, ok := xmlRegexCache.Load(pattern); ok {
		return v.(*regexp.Regexp)
	}
	re := regexp.MustCompile(pattern)
	xmlRegexCache.Store(pattern, re)
	return re
}

func noRedirectHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: camHTTPTransport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// validateSameHostURL guards against ONVIF <XAddr>/<Address> SSRF redirects to foreign hosts or non-HTTP schemes.
func validateSameHostURL(expectedHost, candidate string) string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || strings.ContainsAny(candidate, "\r\n\x00") {
		return ""
	}
	u, err := url.Parse(candidate)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || !strings.EqualFold(u.Hostname(), strings.Trim(expectedHost, "[]")) {
		return ""
	}
	return u.String()
}

// DiscoveredCamera describes a LAN camera candidate found via ONVIF, mDNS, port probe, or go2rtc.
type DiscoveredCamera struct {
	IP           string                    `json:"ip"`
	MACAddress   string                    `json:"macAddress,omitempty"`
	Name         string                    `json:"name"`
	Brand        string                    `json:"brand"`
	Model        string                    `json:"model"`
	Protocol     string                    `json:"protocol"`
	Port         int                       `json:"port"`
	OnvifPort    int                       `json:"onvifPort,omitempty"`
	MainStream   string                    `json:"mainStream"`
	SubStream    string                    `json:"subStream,omitempty"`
	MainSpec     string                    `json:"mainSpec,omitempty"`
	SubSpec      string                    `json:"subSpec,omitempty"`
	XAddr        string                    `json:"xaddr,omitempty"`
	OpenPorts    []int                     `json:"openPorts,omitempty"`
	Capabilities models.CameraCapabilities `json:"capabilities"`
	NeedsAuth    bool                      `json:"needsAuth"`
}

// DiscoverRequest configures LAN or custom routed CIDR/range camera discovery.
type DiscoverRequest struct {
	Subnet   string   `json:"subnet"`
	Subnets  []string `json:"subnets"`
	Username string   `json:"username"`
	Password string   `json:"password"`
}

// DiscoverResult is returned by POST /api/v1/cameras/discover.
type DiscoverResult struct {
	OK             bool               `json:"ok"`
	Cameras        []DiscoveredCamera `json:"cameras"`
	Count          int                `json:"count"`
	ScannedSubnets []string           `json:"scannedSubnets"`
	ScannedHosts   int                `json:"scannedHosts"`
	ElapsedMs      int64              `json:"elapsedMs"`
}

// ProbeIPResult is returned by POST /api/v1/cameras/probe-ip.
type ProbeIPResult struct {
	OK           bool                      `json:"ok"`
	IP           string                    `json:"ip"`
	MACAddress   string                    `json:"macAddress,omitempty"`
	Name         string                    `json:"name,omitempty"`
	Brand        string                    `json:"brand"`
	Model        string                    `json:"model"`
	Firmware     string                    `json:"firmware,omitempty"`
	Protocol     string                    `json:"protocol"`
	OnvifPort    int                       `json:"onvifPort"`
	MainStream   string                    `json:"mainStream"`
	SubStream    string                    `json:"subStream,omitempty"`
	MainSpec     string                    `json:"mainSpec,omitempty"`
	SubSpec      string                    `json:"subSpec,omitempty"`
	OpenPorts    []int                     `json:"openPorts"`
	Capabilities models.CameraCapabilities `json:"capabilities"`
	NeedsAuth    bool                      `json:"needsAuth"`
	AuthRequired bool                      `json:"authRequired"`
	Message      string                    `json:"message,omitempty"`
}

// StreamTestResult is returned by POST /api/v1/cameras/test-stream.
type StreamTestResult struct {
	OK         bool    `json:"ok"`
	URL        string  `json:"url"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	Codec      string  `json:"codec"`
	FPS        float64 `json:"fps"`
	Audio      bool    `json:"audio"`
	AudioCodec string  `json:"audioCodec,omitempty"`
	LatencyMs  int64   `json:"latencyMs"`
	Error      string  `json:"error,omitempty"`
}

// ParseScanTargets parses CIDRs, ranges, or single IPv4s into a sorted deduplicated list capped at MaxScanHosts.
func ParseScanTargets(subnet string, subnets []string) (ips, labels []string, err error) {
	var rawTokens []string
	for _, s := range append([]string{subnet}, subnets...) {
		for _, tok := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(",;\n\r\t", r) }) {
			if t := strings.TrimSpace(tok); t != "" {
				rawTokens = append(rawTokens, t)
			}
		}
	}
	if len(rawTokens) == 0 {
		return nil, nil, nil
	}
	seen, nums := map[uint32]bool{}, []uint32{}
	addRange := func(sVal, eVal uint32) error {
		if eVal < sVal {
			return fmt.Errorf("end IP precedes start IP")
		}
		if uint64(eVal-sVal)+1 > MaxScanHosts {
			return fmt.Errorf("target exceeds maximum of %d hosts (/22)", MaxScanHosts)
		}
		for cur := sVal; cur <= eVal; cur++ {
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], cur)
			ip := net.IP(b[:])
			if !ip.IsPrivate() && !ip.IsLoopback() {
				return fmt.Errorf("only private LAN IPv4 ranges are permitted (blocked %s)", ip.String())
			}
			if !seen[cur] {
				if len(nums)+1 > MaxScanHosts {
					return fmt.Errorf("scan target exceeds maximum of %d hosts (/22)", MaxScanHosts)
				}
				seen[cur] = true
				nums = append(nums, cur)
			}
			if cur == 0xffffffff {
				break
			}
		}
		return nil
	}

	for _, tok := range rawTokens {
		switch {
		case strings.Contains(tok, "/"):
			ip, ipNet, pErr := net.ParseCIDR(tok)
			if pErr != nil || ip.To4() == nil {
				return nil, nil, fmt.Errorf("invalid IPv4 CIDR %q", tok)
			}
			ones, bits := ipNet.Mask.Size()
			if bits != 32 {
				return nil, nil, fmt.Errorf("only IPv4 CIDRs are supported (got %q)", tok)
			}
			hostCount, base := uint64(1)<<uint(32-ones), ipv4ToUint32(ipNet.IP.To4())
			start, end := base, base+uint32(hostCount-1)
			if ones <= 30 && hostCount >= 2 {
				start, end = base+1, base+uint32(hostCount-2)
			}
			labels = append(labels, ipNet.String())
			if err := addRange(start, end); err != nil {
				return nil, nil, fmt.Errorf("CIDR %q: %w", tok, err)
			}
		case strings.Contains(tok, "-"):
			parts := strings.SplitN(tok, "-", 2)
			startIP := net.ParseIP(strings.TrimSpace(parts[0])).To4()
			if startIP == nil {
				return nil, nil, fmt.Errorf("invalid range start IP in %q", tok)
			}
			eRaw := strings.TrimSpace(parts[1])
			endIP := net.ParseIP(eRaw).To4()
			if last, cErr := strconv.Atoi(eRaw); endIP == nil && cErr == nil && last >= 0 && last <= 255 {
				endIP = net.IPv4(startIP[0], startIP[1], startIP[2], byte(last)).To4()
			}
			if endIP == nil {
				return nil, nil, fmt.Errorf("invalid range end IP in %q", tok)
			}
			labels = append(labels, startIP.String()+"-"+endIP.String())
			if err := addRange(ipv4ToUint32(startIP), ipv4ToUint32(endIP)); err != nil {
				return nil, nil, fmt.Errorf("IP range %q: %w", tok, err)
			}
		default:
			ip4 := net.ParseIP(tok).To4()
			if ip4 == nil {
				return nil, nil, fmt.Errorf("invalid IPv4 address, CIDR, or range %q", tok)
			}
			labels = append(labels, ip4.String()+"/32")
			if err := addRange(ipv4ToUint32(ip4), ipv4ToUint32(ip4)); err != nil {
				return nil, nil, err
			}
		}
	}
	sort.Slice(nums, func(i, j int) bool { return nums[i] < nums[j] })
	ips = make([]string, len(nums))
	for i, v := range nums {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], v)
		ips[i] = net.IP(b[:]).String()
	}
	return ips, labels, nil
}

func ipv4ToUint32(ip net.IP) uint32 { return binary.BigEndian.Uint32(ip.To4()) }

func compareIPStr(a, b string) bool {
	if ia, ib := net.ParseIP(a).To4(), net.ParseIP(b).To4(); ia != nil && ib != nil {
		return ipv4ToUint32(ia) < ipv4ToUint32(ib)
	}
	return a < b
}

func localHostIPSet() map[string]bool {
	set := map[string]bool{"127.0.0.1": true}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil {
				if ip4 := ipNet.IP.To4(); ip4 != nil {
					set[ip4.String()] = true
				}
			}
		}
	}
	return set
}

// FilterSelfHostIPs removes local host IPs so Sauron never self-discovers its own go2rtc port.
func FilterSelfHostIPs(ips []string, selfSet map[string]bool) []string {
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		if !selfSet[ip] {
			out = append(out, ip)
		}
	}
	return out
}

// DiscoverWithOptions runs camera discovery across custom CIDR/range targets OR local LAN interfaces.
func DiscoverWithOptions(ctx context.Context, go2rtcAPIURL string, req DiscoverRequest) (*DiscoverResult, error) {
	start := time.Now()
	targetIPs, scannedSubnets, err := ParseScanTargets(req.Subnet, req.Subnets)
	if err != nil {
		return nil, err
	}
	isCustom, selfIPs := len(targetIPs) > 0, localHostIPSet()
	if !isCustom {
		prefixes := localPrivate24Prefixes()
		for _, pfx := range prefixes[:min(2, len(prefixes))] {
			scannedSubnets = append(scannedSubnets, pfx+".0/24")
			for i := 1; i <= 254; i++ {
				targetIPs = append(targetIPs, fmt.Sprintf("%s.%d", pfx, i))
			}
		}
	}
	scannedHosts, sweepIPs := len(targetIPs), FilterSelfHostIPs(targetIPs, selfIPs)
	timeout := 12 * time.Second
	if len(sweepIPs) > 260 {
		timeout = 25 * time.Second
	}
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var mu sync.Mutex
	byKey := map[string]*DiscoveredCamera{}
	merge := func(d DiscoveredCamera) {
		if d.IP != "" && selfIPs[d.IP] {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		key := fallbackStr(d.IP, d.Protocol+":"+d.Name)
		ex, ok := byKey[key]
		if !ok {
			cp := d
			byKey[key] = &cp
			return
		}
		if (ex.Brand == "" || ex.Brand == "Unknown" || ex.Brand == "IP Camera") && d.Brand != "" {
			ex.Brand = d.Brand
		}
		if (ex.Model == "" || strings.HasSuffix(ex.Model, "Device")) && d.Model != "" {
			ex.Model = d.Model
		}
		if (ex.Name == "" || strings.HasPrefix(ex.Name, "Camera (")) && d.Name != "" {
			ex.Name = d.Name
		}
		if d.MainStream != "" && (ex.MainStream == "" || strings.HasSuffix(ex.MainStream, ":554/")) {
			ex.MainStream = d.MainStream
		}
		ex.SubStream, ex.MainSpec, ex.SubSpec, ex.XAddr = fallbackStr(ex.SubStream, d.SubStream), fallbackStr(ex.MainSpec, d.MainSpec), fallbackStr(ex.SubSpec, d.SubSpec), fallbackStr(ex.XAddr, d.XAddr)
		if d.OnvifPort > 0 && ex.OnvifPort == 0 {
			ex.OnvifPort = d.OnvifPort
		}
		ex.Capabilities.OnvifMotion = ex.Capabilities.OnvifMotion || d.Capabilities.OnvifMotion
		ex.Capabilities.OnvifEncoderControl = ex.Capabilities.OnvifEncoderControl || d.Capabilities.OnvifEncoderControl
		ex.Capabilities.PTZ = ex.Capabilities.PTZ || d.Capabilities.PTZ
		if d.Protocol == "ONVIF" {
			ex.Protocol = "ONVIF"
		}
		ex.OpenPorts = mergeInts(ex.OpenPorts, d.OpenPorts)
		ex.NeedsAuth = ex.NeedsAuth && d.NeedsAuth
	}

	var wg sync.WaitGroup
	run := func(fn func() []DiscoveredCamera) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, c := range fn() {
				merge(c)
			}
		}()
	}
	if !isCustom {
		run(func() []DiscoveredCamera { return discoverONVIF(scanCtx) })
		run(func() []DiscoveredCamera { return discoverMDNS(scanCtx) })
		run(func() []DiscoveredCamera { return discoverGo2RTCStreams(scanCtx, go2rtcAPIURL) })
	}
	run(func() []DiscoveredCamera { return scanAndFingerprintHosts(scanCtx, sweepIPs, req.Username, req.Password) })
	wg.Wait()

	out := make([]DiscoveredCamera, 0, len(byKey))
	for _, c := range byKey {
		if c.Name == "" {
			knownBrand := c.Brand != "" && c.Brand != "Unknown" && c.Brand != "IP Camera"
			if knownBrand && c.Model != "" && !strings.HasSuffix(c.Model, "Device") {
				c.Name = fmt.Sprintf("%s %s (%s)", c.Brand, c.Model, c.IP)
			} else if knownBrand {
				c.Name = fmt.Sprintf("%s (%s)", c.Brand, c.IP)
			} else {
				c.Name = fmt.Sprintf("Camera (%s)", c.IP)
			}
		}
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return compareIPStr(out[i].IP, out[j].IP) })
	if scannedSubnets == nil {
		scannedSubnets = []string{}
	}
	return &DiscoverResult{OK: true, Cameras: out, Count: len(out), ScannedSubnets: scannedSubnets, ScannedHosts: scannedHosts, ElapsedMs: time.Since(start).Milliseconds()}, nil
}

func udpMulticastListen(ctx context.Context, addr string, maxWait time.Duration) (net.PacketConn, *net.UDPAddr, error) {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil, nil, err
	}
	dst, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	dl := time.Now().Add(maxWait)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		dl = cdl
	}
	_ = conn.SetReadDeadline(dl)
	return conn, dst, nil
}

func discoverONVIF(ctx context.Context) []DiscoveredCamera {
	conn, dst, err := udpMulticastListen(ctx, "239.255.255.250:3702", 2200*time.Millisecond)
	if err != nil {
		return nil
	}
	defer conn.Close()
	msgID := fmt.Sprintf("urn:uuid:%s-%s-%s-%s-%s", camnet.RandHex(4), camnet.RandHex(2), camnet.RandHex(2), camnet.RandHex(2), camnet.RandHex(6))
	probeXML := []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery" xmlns:dn="http://www.onvif.org/ver10/network/wsdl"><e:Header><w:MessageID>%s</w:MessageID><w:To e:mustUnderstand="true">urn:schemas-xmlsoap-org:ws:2005:04/discovery</w:To><w:Action a:mustUnderstand="true" xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing">http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action></e:Header><e:Body><d:Probe><d:Types>dn:NetworkVideoTransmitter</d:Types></d:Probe></e:Body></e:Envelope>`, msgID))
	_, _ = conn.WriteTo(probeXML, dst)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
		case <-done:
		case <-time.After(300 * time.Millisecond):
			_, _ = conn.WriteTo(probeXML, dst)
		}
	}()
	var found []DiscoveredCamera
	seen, buf := map[string]bool{}, make([]byte, 16384)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			break
		}
		if cam, ok := ParseWSDiscoveryResponse(string(buf[:n]), addr.String()); ok && !seen[cam.IP] {
			seen[cam.IP] = true
			found = append(found, cam)
		}
	}
	return found
}

// ParseWSDiscoveryResponse extracts IP, XAddr, brand, and model from an ONVIF ProbeMatch XML response.
func ParseWSDiscoveryResponse(xmlBody, remoteAddr string) (DiscoveredCamera, bool) {
	xm := reXAddrs.FindStringSubmatch(xmlBody)
	if xm == nil {
		return DiscoveredCamera{}, false
	}
	xaddrs := strings.Fields(strings.TrimSpace(xm[1]))
	if len(xaddrs) == 0 {
		return DiscoveredCamera{}, false
	}
	xaddr, ip, port := xaddrs[0], "", 80
	if u, err := url.Parse(xaddr); err == nil {
		ip = u.Hostname()
		if p, err := strconv.Atoi(u.Port()); err == nil {
			port = p
		}
	}
	if ip == "" {
		ip, _, _ = net.SplitHostPort(remoteAddr)
	}
	if ip == "" {
		return DiscoveredCamera{}, false
	}
	var brand, model string
	if sm := reScopes.FindStringSubmatch(xmlBody); sm != nil {
		for _, tok := range strings.Fields(sm[1]) {
			low := strings.ToLower(tok)
			switch {
			case strings.Contains(low, "onvif://www.onvif.org/hardware/"):
				model = urlDecodeLast(tok)
			case strings.Contains(low, "manufacturer/"):
				brand = urlDecodeLast(tok)
			case strings.Contains(low, "onvif://www.onvif.org/name/") && brand == "":
				brand = urlDecodeLast(tok)
			}
		}
	}
	brand = fallbackStr(brand, inferBrandFromString(xmlBody))
	return DiscoveredCamera{
		IP: ip, Name: strings.TrimSpace(brand + " " + model), Brand: brand, Model: model,
		Protocol: "ONVIF", Port: port, MainStream: fmt.Sprintf("rtsp://%s:554/", ip), XAddr: xaddr,
		OpenPorts:    []int{port, 554},
		Capabilities: models.CameraCapabilities{OnvifMotion: true, OnvifEncoderControl: true},
		NeedsAuth:    true,
	}, true
}

func discoverMDNS(ctx context.Context) []DiscoveredCamera {
	conn, dst, err := udpMulticastListen(ctx, "224.0.0.251:5353", 1500*time.Millisecond)
	if err != nil {
		return nil
	}
	defer conn.Close()
	for _, svc := range []string{"_rtsp._tcp.local", "_onvif._tcp.local", "_reolink._tcp.local", "_axis-video._tcp.local"} {
		_, _ = conn.WriteTo(buildMDNSQuery(svc), dst)
	}
	var found []DiscoveredCamera
	seen, buf := map[string]bool{}, make([]byte, 4096)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			break
		}
		if n < 12 {
			continue
		}
		host, _, _ := net.SplitHostPort(addr.String())
		low := strings.ToLower(string(buf[:n]))
		if host != "" && !seen[host] && (strings.Contains(low, "rtsp") || strings.Contains(low, "onvif") || strings.Contains(low, "reolink") || strings.Contains(low, "axis") || strings.Contains(low, "camera")) {
			seen[host] = true
			brand := inferBrandFromString(low)
			found = append(found, DiscoveredCamera{
				IP: host, Name: fallbackStr(brand, "mDNS Camera"), Brand: brand, Protocol: "mDNS",
				Port: 554, MainStream: fmt.Sprintf("rtsp://%s:554/", host), OpenPorts: []int{554}, NeedsAuth: true,
			})
		}
	}
	return found
}

func buildMDNSQuery(qname string) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, [6]uint16{0, 0, 1, 0, 0, 0})
	for _, label := range strings.Split(strings.TrimSuffix(qname, "."), ".") {
		buf.WriteByte(byte(len(label)))
		buf.WriteString(label)
	}
	buf.WriteByte(0)
	_ = binary.Write(&buf, binary.BigEndian, [2]uint16{12, 1})
	return buf.Bytes()
}

func scanAndFingerprintHosts(ctx context.Context, targetIPs []string, username, password string) []DiscoveredCamera {
	if len(targetIPs) == 0 {
		return nil
	}
	ports := []int{554, 8000, 80, 8080, 9000, 8554, 7447}
	type dialTask struct {
		ip   string
		port int
	}
	tasks, hostPorts := make(chan dialTask, 128), map[string][]int{}
	var mu sync.Mutex
	var sweepWG sync.WaitGroup
	for i := 0; i < min(64, len(targetIPs)*len(ports)); i++ {
		sweepWG.Add(1)
		go func() {
			defer sweepWG.Done()
			d := net.Dialer{Timeout: 400 * time.Millisecond}
			for t := range tasks {
				if ctx.Err() != nil {
					return
				}
				if conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(t.ip, strconv.Itoa(t.port))); err == nil {
					_ = conn.Close()
					mu.Lock()
					hostPorts[t.ip] = append(hostPorts[t.ip], t.port)
					mu.Unlock()
				}
			}
		}()
	}
feed:
	for _, ip := range targetIPs {
		for _, p := range ports {
			select {
			case <-ctx.Done():
				break feed
			case tasks <- dialTask{ip, p}:
			}
		}
	}
	close(tasks)
	sweepWG.Wait()
	if len(hostPorts) == 0 {
		return nil
	}
	var outMu sync.Mutex
	var out []DiscoveredCamera
	probeSem := make(chan struct{}, 12)
	var probeWG sync.WaitGroup
	for ip, open := range hostPorts {
		sort.Ints(open)
		select {
		case <-ctx.Done():
			break
		case probeSem <- struct{}{}:
		}
		probeWG.Add(1)
		go func(targetIP string, openPorts []int) {
			defer probeWG.Done()
			defer func() { <-probeSem }()
			pr := probeIPWithOpenPorts(ctx, targetIP, username, password, openPorts)
			if !hasAnyPort(openPorts, 554, 8554, 7447, 9000, 8000) && pr.Protocol != "ONVIF" && pr.MainStream == "" && (pr.Brand == "" || pr.Brand == "IP Camera") {
				return
			}
			mainPort := firstMatchingPort(openPorts, 554, 8554, 7447, 9000)
			if mainPort == 0 {
				mainPort = 554
			}
			camName := strings.TrimSpace(pr.Name)
			if camName == "" && pr.Brand != "" && pr.Brand != "IP Camera" {
				if pr.Model != "" && !strings.HasSuffix(pr.Model, "Device") {
					camName = pr.Brand + " " + pr.Model
				} else {
					camName = pr.Brand
				}
			}
			mainStream := pr.MainStream
			if mainStream == "" && hasAnyPort(openPorts, 554, 8554, 7447) {
				mainStream = buildRTSPURL(targetIP, mainPort, "/", username, password)
			}
			outMu.Lock()
			out = append(out, DiscoveredCamera{
				IP: targetIP, MACAddress: pr.MACAddress, Name: camName, Brand: pr.Brand, Model: pr.Model,
				Protocol: fallbackStr(pr.Protocol, "RTSP"), Port: mainPort, OnvifPort: pr.OnvifPort,
				MainStream: mainStream, SubStream: pr.SubStream, MainSpec: pr.MainSpec, SubSpec: pr.SubSpec,
				OpenPorts: openPorts, Capabilities: pr.Capabilities, NeedsAuth: pr.NeedsAuth,
			})
			outMu.Unlock()
		}(ip, open)
	}
	probeWG.Wait()
	return out
}

func firstMatchingPort(ports []int, targets ...int) int {
	for _, t := range targets {
		for _, p := range ports {
			if p == t {
				return p
			}
		}
	}
	return 0
}

func hasAnyPort(ports []int, targets ...int) bool { return firstMatchingPort(ports, targets...) != 0 }

func discoverGo2RTCStreams(ctx context.Context, apiURL string) []DiscoveredCamera {
	if apiURL == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiURL, "/")+"/api/streams", nil)
	if err != nil {
		return nil
	}
	resp, err := noRedirectHTTPClient(1200 * time.Millisecond).Do(req)
	if err != nil {
		return nil
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	var streams map[string]any
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&streams) != nil {
		return nil
	}
	var out []DiscoveredCamera
	for name := range streams {
		if !strings.HasSuffix(name, "_sub") {
			out = append(out, DiscoveredCamera{Name: name, Brand: "go2rtc Stream", Model: name, Protocol: "go2rtc", Port: 8554, MainStream: "rtsp://127.0.0.1:8554/" + name})
		}
	}
	return out
}

// ProbeIP performs unicast fingerprinting across ONVIF, RTSP, Reolink :9000, and HTTP headers.
func ProbeIP(ctx context.Context, ip, username, password string) *ProbeIPResult {
	ip = strings.TrimSpace(ip)
	res := &ProbeIPResult{IP: ip, OnvifPort: 80, OpenPorts: []int{}}
	if err := camnet.ValidateCameraHost(ip, false); err != nil {
		res.Message = err.Error()
		return res
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range []int{80, 554, 8000, 8080, 8554, 8899, 9000, 7447} {
		wg.Add(1)
		go func(port int) {
			defer wg.Done()
			if conn, err := (&net.Dialer{Timeout: 1200 * time.Millisecond}).DialContext(probeCtx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port))); err == nil {
				_ = conn.Close()
				mu.Lock()
				res.OpenPorts = append(res.OpenPorts, port)
				mu.Unlock()
			}
		}(p)
	}
	wg.Wait()
	sort.Ints(res.OpenPorts)
	if len(res.OpenPorts) == 0 {
		res.Message = fmt.Sprintf("No camera ports reachable on %s", ip)
		return res
	}
	return probeIPWithOpenPorts(probeCtx, ip, username, password, res.OpenPorts)
}

func probeIPWithOpenPorts(ctx context.Context, ip, username, password string, openPorts []int) *ProbeIPResult {
	res := &ProbeIPResult{IP: ip, OnvifPort: 80, OpenPorts: append([]int(nil), openPorts...)}
	openSet := map[int]bool{}
	for _, p := range openPorts {
		openSet[p] = true
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if openSet[9000] {
		res.Brand, res.Protocol = "Reolink", "Reolink"
	} else if openSet[7447] {
		res.Brand, res.Protocol = "Ubiquiti UniFi", "RTSP"
	}
	for _, hp := range []int{80, 8000, 8080} {
		if openSet[hp] && res.Brand == "" {
			res.Brand = probeHTTPBanner(probeCtx, ip, hp)
		}
	}
	for _, op := range []int{80, 8000, 8080, 8899} {
		if !openSet[op] {
			continue
		}
		if ov := probeONVIFEndpoint(probeCtx, camnet.BaseHTTPURL(ip, op)+"/onvif/device_service", username, password); ov.Found {
			res.OK, res.Protocol, res.OnvifPort = true, "ONVIF", op
			res.Brand, res.Model, res.Firmware = fallbackStr(ov.Manufacturer, res.Brand), fallbackStr(ov.Model, res.Model), ov.Firmware
			res.Capabilities, res.NeedsAuth = ov.Capabilities, ov.NeedsAuth
			if ov.MainStream != "" {
				res.MainStream = injectRTSPCreds(ov.MainStream, username, password)
			}
			if ov.SubStream != "" {
				res.SubStream = injectRTSPCreds(ov.SubStream, username, password)
			}
			break
		}
	}
	if rtspPort := firstMatchingPort(openPorts, 554, 8554, 7447); rtspPort > 0 && res.MainStream == "" {
		sawAuth := false
		for _, pair := range vendorRTSPPaths(res.Brand) {
			cand := buildRTSPURL(ip, rtspPort, pair[0], username, password)
			ok, needsAuth, spec := rtspDescribeCheck(probeCtx, cand)
			if ok {
				res.OK, res.MainStream, res.MainSpec, res.NeedsAuth, res.Protocol = true, cand, spec, false, fallbackStr(res.Protocol, "RTSP")
				if pair[1] != "" {
					subCand := buildRTSPURL(ip, rtspPort, pair[1], username, password)
					if subOK, _, subSpec := rtspDescribeCheck(probeCtx, subCand); subOK {
						res.SubStream, res.SubSpec = subCand, subSpec
					}
				}
				break
			}
			if needsAuth {
				sawAuth = true
				break
			}
		}
		if res.MainStream == "" {
			res.OK, res.NeedsAuth, res.Protocol = true, true, fallbackStr(res.Protocol, "RTSP")
			if sawAuth {
				res.Message = "Authentication required - enter valid camera username and password"
			} else {
				res.Message = "Camera RTSP port is reachable, but no standard stream path responded"
			}
		}
	}
	res.Brand = fallbackStr(res.Brand, "IP Camera")
	res.Model = fallbackStr(res.Model, res.Protocol+" Device")
	if username != "" {
		titlePort := res.OnvifPort
		if titlePort <= 0 || !openSet[titlePort] {
			titlePort = firstMatchingPort(openPorts, 80, 8000, 8080)
		}
		if titlePort > 0 {
			if title, err := FetchDahuaChannelTitle(probeCtx, ip, titlePort, username, password); err == nil && !isGenericCameraTitle(title) {
				res.Name = title
			}
		}
		if mac, _ := FetchCameraMAC(probeCtx, &models.Camera{IP: ip, OnvifPort: titlePort, Username: username, Password: password}); mac != "" {
			res.MACAddress = mac
		}
	} else if mac := LookupLocalARPMAC(ip); mac != "" {
		res.MACAddress = mac
	}
	res.AuthRequired = res.NeedsAuth
	if !res.OK && len(res.OpenPorts) > 0 {
		res.OK, res.Message = true, fmt.Sprintf("Host reachable on ports %v - verify credentials or stream path", res.OpenPorts)
	}
	return res
}

type onvifProbeData struct {
	Found, NeedsAuth              bool
	Manufacturer, Model, Firmware string
	MainStream, SubStream         string
	Capabilities                  models.CameraCapabilities
}

// ProbeONVIFEndpoint queries an ONVIF SOAP endpoint (exported for direct unit testing).
func ProbeONVIFEndpoint(ctx context.Context, deviceURL, username, password string) onvifProbeData {
	return probeONVIFEndpoint(ctx, deviceURL, username, password)
}

func probeONVIFEndpoint(ctx context.Context, deviceURL, username, password string) onvifProbeData {
	var out onvifProbeData
	devHost := ""
	if u, err := url.Parse(deviceURL); err == nil {
		devHost = u.Hostname()
	}
	capResp, status, err := soapCall(ctx, deviceURL, "http://www.onvif.org/ver10/device/wsdl/GetCapabilities",
		`<tds:GetCapabilities xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Category>All</tds:Category></tds:GetCapabilities>`, username, password)
	if err != nil {
		return out
	}
	if status == http.StatusUnauthorized || strings.Contains(capResp, "NotAuthorized") {
		out.Found, out.NeedsAuth = true, true
	}
	mediaURL := deviceURL
	if strings.Contains(capResp, "Capabilities") {
		out.Found = true
		mediaURL = fallbackStr(validateSameHostURL(devHost, extractTagText(capResp, "Media", "XAddr")), deviceURL)
		out.Capabilities = models.CameraCapabilities{
			OnvifMotion:         strings.Contains(capResp, "Events"),
			OnvifEncoderControl: strings.Contains(capResp, "Media"),
			PTZ:                 strings.Contains(capResp, "PTZ"),
		}
	}
	if infoResp, infoSt, err := soapCall(ctx, deviceURL, "http://www.onvif.org/ver10/device/wsdl/GetDeviceInformation",
		`<tds:GetDeviceInformation xmlns:tds="http://www.onvif.org/ver10/device/wsdl"/>`, username, password); err == nil {
		if infoSt == http.StatusUnauthorized || strings.Contains(infoResp, "NotAuthorized") {
			out.Found, out.NeedsAuth = true, true
		}
		if mfr := extractSimpleTag(infoResp, "Manufacturer"); mfr != "" {
			out.Found, out.Manufacturer = true, mfr
		}
		out.Model, out.Firmware = extractSimpleTag(infoResp, "Model"), extractSimpleTag(infoResp, "FirmwareVersion")
	}
	if !out.Found {
		return out
	}
	profResp, profSt, err := soapCall(ctx, mediaURL, "http://www.onvif.org/ver10/media/wsdl/GetProfiles",
		`<trt:GetProfiles xmlns:trt="http://www.onvif.org/ver10/media/wsdl"/>`, username, password)
	if err == nil && (profSt == http.StatusUnauthorized || strings.Contains(profResp, "NotAuthorized")) {
		out.NeedsAuth = true
	}
	if err == nil && profSt == http.StatusOK {
		for idx, tok := range extractProfileTokens(profResp) {
			if idx >= 2 {
				break
			}
			uriBody := fmt.Sprintf(`<trt:GetStreamUri xmlns:trt="http://www.onvif.org/ver10/media/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema"><trt:StreamSetup><tt:Stream>RTP-Unicast</tt:Stream><tt:Transport><tt:Protocol>RTSP</tt:Protocol></tt:Transport></trt:StreamSetup><trt:ProfileToken>%s</trt:ProfileToken></trt:GetStreamUri>`, xmlEscape(tok))
			if uriResp, uSt, err := soapCall(ctx, mediaURL, "http://www.onvif.org/ver10/media/wsdl/GetStreamUri", uriBody, username, password); err == nil && uSt == http.StatusOK {
				if uri := extractSimpleTag(uriResp, "Uri"); uri != "" {
					if idx == 0 {
						out.MainStream = uri
					} else {
						out.SubStream = uri
					}
				}
			}
		}
	}
	return out
}

// ParseONVIFPullMotion parses an ONVIF PullMessagesResponse XML for active motion state.
func ParseONVIFPullMotion(xmlBody string) (bool, string) {
	if act, found, top := ParseONVIFPullMotionState(xmlBody); found && act {
		return true, top
	}
	return false, ""
}

func validateTestStreamURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("invalid stream URL")
	}
	return camnet.ValidateStreamURL(raw, true)
}

// TestStream runs hardened ffprobe against streamURL (with pure-Go RTSP DESCRIBE fallback).
func TestStream(ctx context.Context, ffprobeBin, streamURL string) *StreamTestResult {
	start, cleanURL := time.Now(), strings.TrimSpace(streamURL)
	res := &StreamTestResult{URL: camnet.RedactURLCreds(cleanURL)}
	if err := validateTestStreamURL(cleanURL); err != nil {
		res.Error = err.Error()
		return res
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	if ffprobePath, err := exec.LookPath(ffprobeBin); err == nil {
		args := []string{"-v", "quiet", "-nostdin", "-protocol_whitelist", "rtsp,rtsps,rtp,tcp,udp,http,https,tls,rtmp,crypto", "-print_format", "json", "-show_streams"}
		lowURL := strings.ToLower(cleanURL)
		if strings.HasPrefix(lowURL, "rtsp://") || strings.HasPrefix(lowURL, "rtsps://") {
			args = append(args, "-rtsp_transport", "tcp", "-timeout", "6000000")
		}
		args = append(args, "-i", cleanURL)
		cmd := exec.CommandContext(probeCtx, ffprobePath, args...)
		cmd.WaitDelay = 2 * time.Second
		stdout, pErr := cmd.StdoutPipe()
		var out []byte
		if pErr == nil {
			pErr = cmd.Start()
			if pErr == nil {
				out, pErr = io.ReadAll(io.LimitReader(stdout, 2<<20))
				if wErr := cmd.Wait(); wErr != nil && pErr == nil {
					pErr = wErr
				}
			}
		}
		res.LatencyMs = time.Since(start).Milliseconds()
		if pErr != nil {
			res.Error = "ffprobe failed: " + camnet.RedactURLCreds(pErr.Error())
			return res
		}
		var parsed struct {
			Streams []struct {
				CodecType  string `json:"codec_type"`
				CodecName  string `json:"codec_name"`
				Width      int    `json:"width"`
				Height     int    `json:"height"`
				AvgFPS     string `json:"avg_frame_rate"`
				RFrameRate string `json:"r_frame_rate"`
			} `json:"streams"`
		}
		if json.Unmarshal(out, &parsed) != nil {
			res.Error = "invalid ffprobe json"
			return res
		}
		for _, s := range parsed.Streams {
			switch s.CodecType {
			case "video":
				res.OK, res.Width, res.Height, res.Codec = true, s.Width, s.Height, strings.ToUpper(s.CodecName)
				if res.FPS = parseFraction(s.AvgFPS); res.FPS == 0 {
					res.FPS = parseFraction(s.RFrameRate)
				}
			case "audio":
				res.Audio, res.AudioCodec = true, strings.ToUpper(s.CodecName)
			}
		}
		if !res.OK {
			res.Error = "no video stream detected"
		}
		return res
	}
	if strings.HasPrefix(strings.ToLower(cleanURL), "rtsp://") {
		ok, needsAuth, spec := rtspDescribeCheck(probeCtx, cleanURL)
		res.LatencyMs = time.Since(start).Milliseconds()
		if ok {
			res.OK, res.Codec = true, fallbackStr(spec, "H264")
		} else if needsAuth {
			res.Error = "RTSP stream reachable but authentication required (401)"
		} else {
			res.Error = "RTSP DESCRIBE failed (stream unreachable)"
		}
		return res
	}
	res.LatencyMs, res.Error = time.Since(start).Milliseconds(), "ffprobe binary not installed"
	return res
}

func soapCall(ctx context.Context, endpoint, action, bodyXML, user, pass string) (string, int, error) {
	return soapCallWithTimeout(ctx, endpoint, action, bodyXML, user, pass, 4*time.Second)
}

func soapCallWithTimeout(ctx context.Context, endpoint, action, bodyXML, user, pass string, timeout time.Duration) (string, int, error) {
	headerXML := ""
	if user != "" {
		nonce := make([]byte, 16)
		_, _ = rand.Read(nonce)
		created := time.Now().UTC().Format("2006-01-02T15:04:05Z")
		h := sha1.New()
		h.Write(nonce)
		h.Write([]byte(created + pass))
		headerXML = fmt.Sprintf(`<s:Header><Security s:mustUnderstand="1" xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"><UsernameToken><Username>%s</Username><Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">%s</Password><Nonce EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary">%s</Nonce><Created xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">%s</Created></UsernameToken></Security></s:Header>`,
			xmlEscape(user), base64.StdEncoding.EncodeToString(h.Sum(nil)), base64.StdEncoding.EncodeToString(nonce), created)
	}
	env := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">%s<s:Body>%s</s:Body></s:Envelope>`, headerXML, bodyXML)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(env))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", fmt.Sprintf(`application/soap+xml; charset=utf-8; action="%s"`, action))
	resp, err := noRedirectHTTPClient(timeout).Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	return string(data), resp.StatusCode, err
}

func rtspDescribeCheck(ctx context.Context, rawURL string) (ok, needsAuth bool, codec string) {
	code, sdp, err := camnet.RTSPDescribe(ctx, rawURL, 1500*time.Millisecond, 2*time.Second)
	if err != nil {
		return false, false, ""
	}
	if code == 200 {
		up := strings.ToUpper(sdp)
		if strings.Contains(up, "H265") || strings.Contains(up, "HEVC") {
			return true, false, "H.265"
		}
		if strings.Contains(up, "H264") {
			return true, false, "H.264"
		}
		return true, false, "RTSP"
	}
	return false, code == 401, ""
}

func probeHTTPBanner(ctx context.Context, ip string, port int) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, camnet.BaseHTTPURL(ip, port)+"/", nil)
	if err != nil {
		return ""
	}
	resp, err := noRedirectHTTPClient(1200 * time.Millisecond).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return inferBrandFromString(resp.Header.Get("Server") + " " + resp.Header.Get("WWW-Authenticate") + " " + string(body))
}

func inferBrandFromString(s string) string {
	low := strings.ToLower(s)
	for _, b := range []struct {
		match []string
		label string
	}{
		{[]string{"reolink"}, "Reolink"}, {[]string{"hikvision", "app-webs", "dnvrs-webs"}, "Hikvision"},
		{[]string{"amcrest"}, "Amcrest"}, {[]string{"lorex"}, "Lorex"}, {[]string{"dahua"}, "Dahua"},
		{[]string{"tapo", "tp-link"}, "TP-Link Tapo"}, {[]string{"axis"}, "Axis"},
		{[]string{"ubiquiti", "unifi"}, "Ubiquiti UniFi"}, {[]string{"annke"}, "Annke"}, {[]string{"wyze"}, "Wyze"},
	} {
		for _, kw := range b.match {
			if strings.Contains(low, kw) {
				return b.label
			}
		}
	}
	return ""
}

func vendorRTSPPaths(brand string) [][2]string {
	b := strings.ToLower(brand)
	switch {
	case strings.Contains(b, "reolink"):
		return [][2]string{{"/h264Preview_01_main", "/h264Preview_01_sub"}, {"/h265Preview_01_main", "/h264Preview_01_sub"}}
	case strings.Contains(b, "hikvision") || strings.Contains(b, "annke"):
		return [][2]string{{"/Streaming/Channels/101", "/Streaming/Channels/102"}}
	case strings.Contains(b, "amcrest") || strings.Contains(b, "dahua") || strings.Contains(b, "lorex"):
		return [][2]string{{"/cam/realmonitor?channel=1&subtype=0", "/cam/realmonitor?channel=1&subtype=1"}}
	case strings.Contains(b, "tapo"):
		return [][2]string{{"/stream1", "/stream2"}}
	default:
		return [][2]string{{"/h264Preview_01_main", "/h264Preview_01_sub"}, {"/Streaming/Channels/101", "/Streaming/Channels/102"}, {"/cam/realmonitor?channel=1&subtype=0", "/cam/realmonitor?channel=1&subtype=1"}, {"/stream1", "/stream2"}, {"/live", ""}}
	}
}

func buildRTSPURL(ip string, port int, path, user, pass string) string {
	creds := ""
	if user != "" {
		creds = url.UserPassword(user, pass).String() + "@"
	}
	return fmt.Sprintf("rtsp://%s%s%s", creds, net.JoinHostPort(ip, strconv.Itoa(port)), path)
}

// InjectRTSPCreds embeds user:pass into an RTSP URL when not already present.
func InjectRTSPCreds(rawURL, user, pass string) string { return injectRTSPCreds(rawURL, user, pass) }

func injectRTSPCreds(rawURL, user, pass string) string {
	if user == "" {
		return rawURL
	}
	if u, err := url.Parse(rawURL); err == nil && u.User == nil {
		u.User = url.UserPassword(user, pass)
		return u.String()
	}
	return rawURL
}

// ReplaceRTSPCreds updates (or clears) embedded user:pass inside an RTSP URL cleanly.
func ReplaceRTSPCreds(rawURL, user, pass string) string {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if rawURL == "" || err != nil {
		return rawURL
	}
	if user != "" {
		u.User = url.UserPassword(user, pass)
	} else {
		u.User = nil
	}
	return u.String()
}

func localPrivate24Prefixes() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	skipPrefixes := []string{"docker", "br-", "veth", "lxc", "virbr", "cni", "flannel", "tailscale"}
	seen, out := map[string]bool{}, []string{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		low, skip := strings.ToLower(iface.Name), false
		for _, sp := range skipPrefixes {
			if strings.HasPrefix(low, sp) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil && !ipNet.IP.IsLoopback() {
				ip4 := ipNet.IP.To4()
				if ip4 == nil || (ip4[0] == 10 && ip4[1] == 0 && (ip4[2] == 3 || ip4[2] == 5)) {
					continue
				}
				if ip4[0] == 10 || (ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31) || (ip4[0] == 192 && ip4[1] == 168) {
					if pfx := fmt.Sprintf("%d.%d.%d", ip4[0], ip4[1], ip4[2]); !seen[pfx] {
						seen[pfx] = true
						out = append(out, pfx)
					}
				}
			}
		}
	}
	return out
}

func extractSimpleTag(xmlStr, tag string) string {
	re := cachedRegexp(`(?is)<(?:[a-zA-Z0-9_-]+:)?` + regexp.QuoteMeta(tag) + `[^>]*>([^<]+)</`)
	if m := re.FindStringSubmatch(xmlStr); len(m) >= 2 {
		return html.UnescapeString(strings.TrimSpace(m[1]))
	}
	return ""
}

func extractTagText(xmlStr, parentTag, childTag string) string {
	re := cachedRegexp(`(?is)<(?:[a-zA-Z0-9_-]+:)?` + regexp.QuoteMeta(parentTag) + `[^>]*>(.*?)</(?:[a-zA-Z0-9_-]+:)?` + regexp.QuoteMeta(parentTag) + `>`)
	if m := re.FindStringSubmatch(xmlStr); len(m) >= 2 {
		return extractSimpleTag(m[1], childTag)
	}
	return ""
}

func extractAttr(xmlStr, tag, attr string) string {
	re := cachedRegexp(`(?is)<(?:[a-zA-Z0-9_-]+:)?` + regexp.QuoteMeta(tag) + `[^>]*` + regexp.QuoteMeta(attr) + `="([^"]+)"`)
	if m := re.FindStringSubmatch(xmlStr); len(m) >= 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func extractProfileTokens(xmlStr string) []string {
	var out []string
	for _, m := range reProfileTokens.FindAllStringSubmatch(xmlStr, -1) {
		if len(m) >= 2 {
			out = append(out, m[1])
		}
	}
	return out
}

func parseResolution(res string) (int, int) {
	if p := strings.Split(strings.ReplaceAll(strings.ToLower(res), "×", "x"), "x"); len(p) == 2 {
		if w, e1 := strconv.Atoi(strings.TrimSpace(p[0])); e1 == nil && w > 0 {
			if h, e2 := strconv.Atoi(strings.TrimSpace(p[1])); e2 == nil && h > 0 {
				return w, h
			}
		}
	}
	return 1920, 1080
}

func parseFraction(s string) float64 {
	if p := strings.Split(strings.TrimSpace(s), "/"); len(p) == 2 {
		num, e1 := strconv.ParseFloat(p[0], 64)
		den, e2 := strconv.ParseFloat(p[1], 64)
		if e1 == nil && e2 == nil && den > 0 {
			return float64(int((num/den)*10+0.5)) / 10.0
		}
	}
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return float64(int(v*10+0.5)) / 10.0
}

func urlDecodeLast(s string) string {
	parts := strings.Split(s, "/")
	if dec, err := url.QueryUnescape(parts[len(parts)-1]); err == nil {
		return dec
	}
	return parts[len(parts)-1]
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

func mergeInts(a, b []int) []int {
	set := map[int]bool{}
	for _, v := range append(append([]int(nil), a...), b...) {
		set[v] = true
	}
	out := make([]int, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}

func fallbackStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
