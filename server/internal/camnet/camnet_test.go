package camnet

import (
	"net/http"
	"strings"
	"testing"
)

func TestValidateStreamURLBlocksNonCanonicalLoopbackAndSSRF(t *testing.T) {
	bad := []string{
		"exec:sh -c id",
		"file:///etc/passwd",
		"-f lavfi -i testsrc",
		"http://127.0.0.1:1984/api/config",
		"http://localhost:1984/api/config",
		"http://foo.localhost:1984/api/config",
		"http://169.254.169.254/latest/meta-data/",
		"http://0.0.0.0:8090/",
		"http://2130706433:1984/api/config",
		"http://0x7f000001:1984/api/config",
		"http://0177.0.0.1:1984/api/config",
		"http://017700000001:1984/api/config",
		"rtsp://224.0.0.1:554/stream",
	}
	for _, u := range bad {
		if err := ValidateStreamURL(u, false); err == nil {
			t.Fatalf("expected ValidateStreamURL(%q, false) to fail", u)
		}
	}

	good := []string{
		"",
		"rtsp://192.168.50.10:554/cam/realmonitor?channel=1&subtype=0",
		"rtsps://camera.local:322/stream",
		"http://10.0.0.25:80/snapshot.jpg",
	}
	for _, u := range good {
		if err := ValidateStreamURL(u, false); err != nil {
			t.Fatalf("expected ValidateStreamURL(%q, false) allowed, got %v", u, err)
		}
	}

	if err := ValidateStreamURL("rtsp://127.0.0.1:8554/cam1", true); err != nil {
		t.Fatalf("expected internal go2rtc RTSP allowed, got %v", err)
	}
	if err := ValidateStreamURL("rtsp://127.0.0.1:8554/cam1", false); err == nil {
		t.Fatalf("expected loopback RTSP rejected when allowInternalRTSP=false")
	}
}

func TestValidateCameraHost(t *testing.T) {
	for _, bad := range []string{"", "127.0.0.1", "localhost", "169.254.169.254", "0.0.0.0", "224.0.0.1", "2130706433", "0x7f000001", "0177.0.0.1", "192.168.50.10/evil", "192.168.50.10?x=1"} {
		if err := ValidateCameraHost(bad, false); err == nil {
			t.Fatalf("expected ValidateCameraHost(%q, false) rejected", bad)
		}
	}
	for _, good := range []string{"192.168.50.10", "10.1.2.3", "cam-north.local"} {
		if err := ValidateCameraHost(good, false); err != nil {
			t.Fatalf("expected ValidateCameraHost(%q, false) allowed, got %v", good, err)
		}
	}
	if err := ValidateCameraHost("127.0.0.1", true); err != nil {
		t.Fatalf("expected loopback allowed when allowLoopback=true, got %v", err)
	}
}

func TestBuildDigestHeaderAndByteLRU(t *testing.T) {
	hdr := BuildDigestHeader(http.MethodGet, "/cgi-bin/snapshot.cgi", "admin", "secret", `Digest realm="NVR", qop="auth", nonce="abc123", opaque="op1"`)
	if !strings.HasPrefix(hdr, "Digest ") || !strings.Contains(hdr, `username="admin"`) || !strings.Contains(hdr, `opaque="op1"`) {
		t.Fatalf("unexpected digest header: hdr=%q", hdr)
	}
	lru := NewByteLRU[string](2, 10)
	lru.Put("a", "12345", 5)
	lru.Put("b", "67890", 5)
	lru.Put("c", "abcde", 5)
	if lru.Len() != 2 || lru.CurBytes != 10 {
		t.Fatalf("unexpected LRU bounds: len=%d bytes=%d", lru.Len(), lru.CurBytes)
	}
	if _, ok := lru.Get("a"); ok {
		t.Fatalf("expected oldest key 'a' evicted")
	}
}
