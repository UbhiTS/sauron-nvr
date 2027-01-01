package discovery

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/models"
)

// NormalizeMAC validates a 48-bit MAC address string and formats it as AA:BB:CC:DD:EE:FF.
func NormalizeMAC(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case (r >= '0' && r <= '9') || (r >= 'A' && r <= 'F'):
			b.WriteRune(r)
		case r >= 'a' && r <= 'f':
			b.WriteRune(r - 'a' + 'A')
		case r == ':' || r == '-' || r == '.' || r == ' ':
		default:
			return ""
		}
	}
	h := b.String()
	if len(h) != 12 || h == "000000000000" || h == "FFFFFFFFFFFF" {
		return ""
	}
	return fmt.Sprintf("%s:%s:%s:%s:%s:%s", h[0:2], h[2:4], h[4:6], h[6:8], h[8:10], h[10:12])
}

// ParseDahuaNetworkMAC parses Dahua/Lorex CGI Network config, preferring DefaultInterface/eth0.
func ParseDahuaNetworkMAC(body string) string {
	defIface, byIface, anyMAC := "eth0", map[string]string{}, ""
	for k, v := range parseKVBody(body) {
		lk := strings.ToLower(k)
		if (lk == "table.network.defaultinterface" || lk == "network.defaultinterface") && v != "" {
			defIface = strings.ToLower(v)
		} else if strings.HasSuffix(lk, ".physicaladdress") || lk == "physicaladdress" {
			if mac := NormalizeMAC(v); mac != "" {
				anyMAC = fallbackStr(anyMAC, mac)
				if p := strings.Split(lk, "."); len(p) >= 3 {
					byIface[p[len(p)-2]] = mac
				}
			}
		}
	}
	return fallbackStr(fallbackStr(byIface[defIface], byIface["eth0"]), anyMAC)
}

// ParseONVIFNetworkMAC extracts <tt:HwAddress> from an ONVIF GetNetworkInterfacesResponse.
func ParseONVIFNetworkMAC(xmlBody string) string {
	for _, ch := range strings.Split(xmlBody, "NetworkInterfaces>") {
		low := strings.ToLower(ch)
		if !strings.Contains(low, "<enabled>false</enabled>") && !strings.Contains(low, ":enabled>false<") {
			if mac := NormalizeMAC(extractSimpleTag(ch, "HwAddress")); mac != "" {
				return mac
			}
		}
	}
	return NormalizeMAC(extractSimpleTag(xmlBody, "HwAddress"))
}

// FetchCameraMAC queries the camera's hardware NIC MAC safely across routed VLANs (CGI -> ONVIF -> local ARP).
func FetchCameraMAC(ctx context.Context, cam *models.Camera) (mac, source string) {
	if cam == nil {
		return "", ""
	}
	host, user, pass := CameraCredentials(*cam)
	if host == "" {
		return "", ""
	}
	base := camnet.BaseHTTPURL(host, cam.OnvifPort)
	if st, body, err := doDigestHTTPGet(ctx, base+"/cgi-bin/configManager.cgi?action=getConfig&name=Network", user, pass, 3*time.Second); err == nil && st == http.StatusOK {
		if m := ParseDahuaNetworkMAC(body); m != "" {
			return m, "dahua-cgi"
		}
	}
	if respXML, st, err := soapCallWithTimeout(ctx, base+"/onvif/device_service", "http://www.onvif.org/ver10/device/wsdl/GetNetworkInterfaces",
		`<tds:GetNetworkInterfaces xmlns:tds="http://www.onvif.org/ver10/device/wsdl"/>`, user, pass, 3*time.Second); err == nil && st == http.StatusOK {
		if m := ParseONVIFNetworkMAC(respXML); m != "" {
			return m, "onvif"
		}
	}
	if m := LookupLocalARPMAC(host); m != "" {
		return m, "arp-local"
	}
	return "", ""
}

// LookupLocalARPMAC reads /proc/net/arp ONLY if targetIP belongs to a directly-connected local subnet.
func LookupLocalARPMAC(targetIP string) string {
	ip := net.ParseIP(strings.TrimSpace(targetIP))
	if ip == nil || ip.IsLoopback() || !isIPOnLocalSubnet(ip, localInterfaceNets()) {
		return ""
	}
	f, err := os.Open("/proc/net/arp")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for first := true; sc.Scan(); first = false {
		if !first {
			if f := strings.Fields(sc.Text()); len(f) >= 4 && f[0] == ip.String() && f[2] != "0x0" {
				if mac := NormalizeMAC(f[3]); mac != "" {
					return mac
				}
			}
		}
	}
	return ""
}

func localInterfaceNets() []*net.IPNet {
	addrs, _ := net.InterfaceAddrs()
	var out []*net.IPNet
	for _, a := range addrs {
		if ipNet, ok := a.(*net.IPNet); ok && ipNet != nil && ipNet.IP != nil && !ipNet.IP.IsLoopback() {
			out = append(out, ipNet)
		}
	}
	return out
}

func isIPOnLocalSubnet(ip net.IP, nets []*net.IPNet) bool {
	for _, n := range nets {
		if ip != nil && n != nil && n.Contains(ip) {
			return true
		}
	}
	return false
}
