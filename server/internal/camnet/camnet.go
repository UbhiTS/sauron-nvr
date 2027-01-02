package camnet

import (
	"bufio"
	"container/list"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"sauron-nvr/internal/models"
)

var (
	reCredURL        = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:)([^/\s@]+)(@)`)
	reDigestQuoted   = regexp.MustCompile(`(?i)\b(realm|nonce|qop|opaque|algorithm)\s*=\s*"([^"]*)"`)
	reDigestUnquoted = regexp.MustCompile(`(?i)\b(realm|nonce|qop|opaque|algorithm)\s*=\s*([^,\s]+)`)
)

// RandHex returns n random bytes encoded as 2*n lowercase hex characters.
func RandHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// JitteredBackoff scales d randomly in [0.75*d, 1.25*d] to prevent reconnect storms.
func JitteredBackoff(d time.Duration) time.Duration {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return time.Duration(float64(d) * (0.75 + (float64(uint16(b[0])<<8|uint16(b[1]))/65535.0)*0.5))
}

// EffectiveHTTPPort normalizes HTTP/ONVIF port so RTSP ports (554/8554/7447) never get dialed over HTTP.
func EffectiveHTTPPort(port int) int {
	if port <= 0 || port == 554 || port == 8554 || port == 7447 {
		return 80
	}
	return port
}

// BaseHTTPURL constructs a canonical http://host[:port] base URL for a camera.
func BaseHTTPURL(host string, port int) string {
	host, p := strings.TrimSpace(host), EffectiveHTTPPort(port)
	if p != 80 {
		return "http://" + net.JoinHostPort(host, strconv.Itoa(p))
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return "http://[" + host + "]"
	}
	return "http://" + host
}

// CameraCredentials resolves host, user, and pass from explicit fields with fallback to MainURL/SubURL.
func CameraCredentials(cam models.Camera) (host, user, pass string) {
	host, user, pass = strings.TrimSpace(cam.IP), cam.Username, cam.Password
	for _, raw := range []string{cam.MainURL, cam.SubURL} {
		if u, err := url.Parse(html.UnescapeString(strings.TrimSpace(raw))); err == nil {
			if host == "" && u.Hostname() != "" {
				host = u.Hostname()
			}
			if u.User != nil {
				if user == "" {
					user = u.User.Username()
				}
				if pass == "" {
					if pw, ok := u.User.Password(); ok {
						pass = pw
					}
				}
			}
		}
	}
	return host, user, pass
}

// IsLorexDeterrence identifies the model with a single reserved talk channel.
func IsLorexDeterrence(c models.Camera) bool {
	return strings.EqualFold(strings.TrimSpace(c.Brand), "Lorex") && strings.EqualFold(strings.TrimSpace(c.Model), "LNB8105X")
}

// RedactURLCreds masks embedded passwords in any URL inside s.
func RedactURLCreds(s string) string {
	if !strings.Contains(s, "://") || !strings.Contains(s, "@") {
		return s
	}
	return reCredURL.ReplaceAllString(s, "${1}***${3}")
}

// ScrubCredsRecursive recursively masks embedded URL passwords inside decoded JSON maps/slices.
func ScrubCredsRecursive(v any) any {
	switch x := v.(type) {
	case string:
		return RedactURLCreds(x)
	case map[string]any:
		for k, val := range x {
			x[k] = ScrubCredsRecursive(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = ScrubCredsRecursive(val)
		}
		return x
	default:
		return v
	}
}

// ValidateStreamURL enforces safe camera stream schemes and blocks SSRF targets (loopback/link-local/multicast).
func ValidateStreamURL(raw string, allowInternalRTSP bool) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "-") || strings.ContainsAny(s, "\r\n\x00") {
		return fmt.Errorf("invalid stream URL characters")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("malformed stream URL")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "rtsp", "rtsps", "http", "https", "rtmp":
	default:
		return fmt.Errorf("unsupported stream URL scheme %q", u.Scheme)
	}
	rawHost := strings.ToLower(strings.TrimSpace(u.Hostname()))
	host := strings.TrimRight(rawHost, ".")
	isInternalRTSP := allowInternalRTSP && scheme == "rtsp" && u.Port() == "8554" &&
		(rawHost == "127.0.0.1" || rawHost == "::1" || rawHost == "localhost")
	if host == "" || ((host == "localhost" || strings.HasSuffix(host, ".localhost")) && !isInternalRTSP) {
		return fmt.Errorf("stream URL host not permitted")
	}
	if ip := parseIPStrict(host); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			return fmt.Errorf("link-local or multicast stream URL not permitted")
		}
		if ip.IsLoopback() && !isInternalRTSP {
			return fmt.Errorf("loopback stream URL not permitted")
		}
	}
	return nil
}

// ValidateCameraHost validates a camera IP or hostname against URL injection and unsafe targets.
func ValidateCameraHost(raw string, allowLoopback bool) error {
	host := strings.TrimSpace(raw)
	if host == "" {
		return fmt.Errorf("camera host is required")
	}
	if strings.HasPrefix(host, "-") || strings.ContainsAny(host, "/?#@\\\r\n\x00 \t") {
		return fmt.Errorf("invalid camera host characters")
	}
	clean := strings.ToLower(strings.TrimRight(strings.Trim(host, "[]"), "."))
	if clean == "" {
		return fmt.Errorf("empty camera host")
	}
	if !allowLoopback && (clean == "localhost" || strings.HasSuffix(clean, ".localhost")) {
		return fmt.Errorf("loopback camera host not permitted")
	}
	if ip := parseIPStrict(clean); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			return fmt.Errorf("link-local or multicast camera host not permitted")
		}
		if ip.IsLoopback() && !allowLoopback {
			return fmt.Errorf("loopback camera host not permitted")
		}
	}
	return nil
}

// parseIPStrict parses standard IPs and non-canonical numeric IPv4 forms (decimal/hex/octal like 2130706433 or 0x7f000001).
func parseIPStrict(host string) net.IP {
	if ip := net.ParseIP(host); ip != nil {
		return ip
	}
	if v, err := strconv.ParseUint(host, 0, 32); err == nil {
		return net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
	}
	parts := strings.Split(host, ".")
	if len(parts) >= 2 && len(parts) <= 4 {
		var vals [4]uint64
		for i, p := range parts {
			if p == "" {
				return nil
			}
			v, err := strconv.ParseUint(p, 0, 32)
			if err != nil {
				return nil
			}
			vals[i] = v
		}
		var n uint32
		switch len(parts) {
		case 2:
			if vals[0] > 0xff || vals[1] > 0xffffff {
				return nil
			}
			n = uint32(vals[0]<<24 | vals[1])
		case 3:
			if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
				return nil
			}
			n = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
		case 4:
			if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
				return nil
			}
			n = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
		}
		return net.IPv4(byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
	return nil
}

// BuildDigestHeader generates an injection-safe RFC 2617 / RFC 7616 Digest Authorization header (MD5 & SHA-256).
func BuildDigestHeader(method, uri, user, pass, challenge string) string {
	if !strings.Contains(strings.ToLower(challenge), "digest") {
		return ""
	}
	params := map[string]string{}
	for _, re := range []*regexp.Regexp{reDigestUnquoted, reDigestQuoted} {
		for _, m := range re.FindAllStringSubmatch(challenge, -1) {
			params[strings.ToLower(m[1])] = m[2]
		}
	}
	clean := func(s string) string { return strings.NewReplacer("\r", "", "\n", "", `"`, "").Replace(s) }
	realm, nonce, opaque := clean(params["realm"]), clean(params["nonce"]), clean(params["opaque"])
	if realm == "" || nonce == "" {
		return ""
	}
	algo := strings.ToUpper(clean(params["algorithm"]))
	hashHex := func(s string) string {
		if strings.HasPrefix(algo, "SHA-256") || strings.HasPrefix(algo, "SHA256") {
			sum := sha256.Sum256([]byte(s))
			return hex.EncodeToString(sum[:])
		}
		sum := md5.Sum([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	ha1, ha2, uC, uriC := hashHex(user+":"+realm+":"+pass), hashHex(method+":"+uri), clean(user), clean(uri)
	var hdr string
	if strings.Contains(strings.ToLower(params["qop"]), "auth") {
		cnonce, nc := RandHex(8), "00000001"
		hdr = fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", qop=auth, nc=%s, cnonce="%s", response="%s"`,
			uC, realm, nonce, uriC, nc, cnonce, hashHex(ha1+":"+nonce+":"+nc+":"+cnonce+":auth:"+ha2))
	} else {
		hdr = fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s"`,
			uC, realm, nonce, uriC, hashHex(ha1+":"+nonce+":"+ha2))
	}
	if algo != "" && algo != "MD5" {
		hdr += ", algorithm=" + algo
	}
	if opaque != "" {
		hdr += fmt.Sprintf(`, opaque="%s"`, opaque)
	}
	return hdr
}

// DoAuthedHTTPGet executes a GET with multi-header RFC 2617/7616 Digest (and Basic fallback) on 401.
func DoAuthedHTTPGet(ctx context.Context, client *http.Client, rawURL, user, pass string) (*http.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	do := func(auth string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		return client.Do(req)
	}
	resp, err := do("")
	if err != nil || resp.StatusCode != http.StatusUnauthorized || user == "" {
		return resp, err
	}
	challenges := resp.Header.Values("WWW-Authenticate")
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	var authHdr string
	for _, ch := range challenges {
		if authHdr = BuildDigestHeader(http.MethodGet, u.RequestURI(), user, pass, ch); authHdr != "" {
			break
		}
	}
	if authHdr == "" {
		for _, ch := range challenges {
			if strings.Contains(strings.ToLower(ch), "basic") {
				authHdr = "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
				break
			}
		}
	}
	if authHdr == "" {
		return nil, fmt.Errorf("HTTP 401 unsupported auth challenge")
	}
	return do(authHdr)
}

// RTSPDescribe runs a lightweight raw TCP RTSP DESCRIBE with automatic 401 Digest/Basic retry.
func RTSPDescribe(ctx context.Context, rawURL string, dialTimeout, rwTimeout time.Duration) (int, string, error) {
	if !strings.HasPrefix(strings.ToLower(rawURL), "rtsp://") || strings.ContainsAny(rawURL, "\r\n\x00") {
		return 0, "", fmt.Errorf("invalid rtsp url")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return 0, "", fmt.Errorf("malformed rtsp url")
	}
	port := u.Port()
	if port == "" {
		port = "554"
	}
	host := net.JoinHostPort(u.Hostname(), port)
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", host)
	if err != nil {
		return 0, "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(rwTimeout))

	cleanURI := fmt.Sprintf("rtsp://%s%s", host, strings.NewReplacer("\r", "", "\n", "").Replace(u.RequestURI()))
	rd := bufio.NewReaderSize(conn, 8192)
	send := func(cseq int, authLine string) (int, map[string]string, string) {
		if _, err := fmt.Fprintf(conn, "DESCRIBE %s RTSP/1.0\r\nCSeq: %d\r\nUser-Agent: SauronNVR/1.0\r\nAccept: application/sdp\r\n%s\r\n", cleanURI, cseq, authLine); err != nil {
			return 0, nil, ""
		}
		line, err := rd.ReadString('\n')
		if err != nil {
			return 0, nil, ""
		}
		code, hdrs, cl := 0, map[string]string{}, 0
		if f := strings.Fields(line); len(f) >= 2 {
			code, _ = strconv.Atoi(f[1])
		}
		for i := 0; i < 64; i++ {
			l, err := rd.ReadString('\n')
			if err != nil || strings.TrimSpace(l) == "" {
				break
			}
			if kv := strings.SplitN(l, ":", 2); len(kv) == 2 {
				k, v := strings.ToLower(strings.TrimSpace(kv[0])), strings.TrimSpace(kv[1])
				hdrs[k] = v
				if k == "content-length" {
					cl, _ = strconv.Atoi(v)
				}
			}
		}
		if cl > 0 && cl < 65536 {
			buf := make([]byte, cl)
			if _, err := io.ReadFull(rd, buf); err == nil {
				return code, hdrs, string(buf)
			}
		}
		return code, hdrs, ""
	}
	code, hdrs, sdp := send(1, "")
	if code == 401 && u.User != nil {
		pw, _ := u.User.Password()
		www := hdrs["www-authenticate"]
		if dig := BuildDigestHeader("DESCRIBE", cleanURI, u.User.Username(), pw, www); dig != "" {
			code, _, sdp = send(2, "Authorization: "+dig+"\r\n")
		} else {
			code, _, sdp = send(2, "Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+pw))+"\r\n")
		}
	}
	return code, sdp, nil
}

// WeakETag computes a fast FNV-64a weak ETag across one or more byte slices plus totalLen.
func WeakETag(prefix string, totalLen int, chunks ...[]byte) string {
	h := fnv.New64a()
	for _, c := range chunks {
		_, _ = h.Write(c)
	}
	return fmt.Sprintf(`W/"%s%x-%d"`, prefix, h.Sum64(), totalLen)
}

// MatchETag checks an HTTP If-None-Match header against etag (weak-comparison compliant).
func MatchETag(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	want := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(ifNoneMatch, ",") {
		if p := strings.TrimSpace(part); p == "*" || p == etag || strings.TrimPrefix(p, "W/") == want {
			return true
		}
	}
	return false
}

// ByteLRU is a non-synchronized entry- and byte-bounded LRU map (caller holds its own mutex).
type ByteLRU[V any] struct {
	MaxItems int
	MaxBytes int64
	CurBytes int64
	ll       *list.List
	items    map[string]*list.Element
}

type lruNode[V any] struct {
	key  string
	val  V
	size int64
}

func NewByteLRU[V any](maxItems int, maxBytes int64) *ByteLRU[V] {
	return &ByteLRU[V]{MaxItems: maxItems, MaxBytes: maxBytes, ll: list.New(), items: map[string]*list.Element{}}
}

func (c *ByteLRU[V]) Get(key string) (V, bool) {
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		return el.Value.(*lruNode[V]).val, true
	}
	var zero V
	return zero, false
}

func (c *ByteLRU[V]) Put(key string, val V, size int64) {
	if el, ok := c.items[key]; ok {
		nd := el.Value.(*lruNode[V])
		c.CurBytes = max(0, c.CurBytes-nd.size) + size
		nd.val, nd.size = val, size
		c.ll.MoveToFront(el)
	} else {
		c.items[key] = c.ll.PushFront(&lruNode[V]{key: key, val: val, size: size})
		c.CurBytes += size
	}
	for (c.MaxItems > 0 && c.ll.Len() > c.MaxItems) || (c.MaxBytes > 0 && c.CurBytes > c.MaxBytes && c.ll.Len() > 1) {
		if back := c.ll.Back(); back != nil {
			c.removeElement(back)
		}
	}
}

func (c *ByteLRU[V]) Delete(key string) {
	if el, ok := c.items[key]; ok {
		c.removeElement(el)
	}
}

func (c *ByteLRU[V]) Clear() {
	c.ll.Init()
	c.items = map[string]*list.Element{}
	c.CurBytes = 0
}

func (c *ByteLRU[V]) Len() int { return c.ll.Len() }

func (c *ByteLRU[V]) removeElement(el *list.Element) {
	nd := el.Value.(*lruNode[V])
	c.CurBytes = max(0, c.CurBytes-nd.size)
	c.ll.Remove(el)
	delete(c.items, nd.key)
}
