package discovery

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/models"
)

// NamePushResult reports the outcome of pushing a camera's clean name via CGI and ONVIF scopes.
type NamePushResult struct {
	Pushed  bool     `json:"pushed"`
	Methods []string `json:"methods"`
	Warning string   `json:"warning,omitempty"`
}

// ParseDahuaChannelTitle parses table.ChannelTitle[0].Name from Dahua/Lorex configManager.cgi output.
func ParseDahuaChannelTitle(body string) string {
	return lookupKVIgnorePrefix(parseKVBody(body), "table.ChannelTitle[0].Name", "ChannelTitle[0].Name")
}

func isGenericCameraTitle(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "ipc", "ipcamera", "ip camera", "channel1", "channel 1", "ch1", "ch01", "camera", "camera1", "camera 1", "camera 01":
		return true
	}
	return false
}

// FetchDahuaChannelTitle reads the camera's live OSD/ChannelTitle name via Dahua/Lorex HTTP Digest CGI.
func FetchDahuaChannelTitle(ctx context.Context, host string, port int, user, pass string) (string, error) {
	if strings.TrimSpace(host) == "" {
		return "", fmt.Errorf("camera host is empty")
	}
	st, body, err := doDigestHTTPGet(ctx, camnet.BaseHTTPURL(host, port)+"/cgi-bin/configManager.cgi?action=getConfig&name=ChannelTitle", user, pass, 2500*time.Millisecond)
	if err != nil {
		return "", err
	}
	if st != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", st)
	}
	if title := ParseDahuaChannelTitle(body); title != "" {
		return title, nil
	}
	return "", fmt.Errorf("ChannelTitle[0].Name not present")
}

// PushCameraName pushes newName to the physical camera via Dahua/Lorex CGI and ONVIF AddScopes/SetScopes.
func PushCameraName(ctx context.Context, cam *models.Camera, newName string) NamePushResult {
	res := NamePushResult{Methods: []string{}}
	trimmed := strings.TrimSpace(newName)
	if trimmed == "" || cam == nil {
		res.Warning = "camera or name is empty"
		return res
	}
	host, user, pass := CameraCredentials(*cam)
	if host == "" {
		res.Warning = "camera IP/host not configured"
		return res
	}
	base, encoded := camnet.BaseHTTPURL(host, cam.OnvifPort), strings.ReplaceAll(url.QueryEscape(trimmed), "+", "%20")
	var errs []string

	if st, body, err := doDigestHTTPGet(ctx, base+"/cgi-bin/configManager.cgi?action=setConfig&ChannelTitle[0].Name="+encoded, user, pass, 4*time.Second); err == nil && st == http.StatusOK && !strings.Contains(strings.ToLower(body), "error") {
		res.Pushed, res.Methods = true, append(res.Methods, "dahua-cgi")
	} else if err != nil {
		errs = append(errs, "CGI: "+err.Error())
	} else {
		errs = append(errs, fmt.Sprintf("CGI HTTP %d", st))
	}

	devURL, scopeURI := base+"/onvif/device_service", "onvif://www.onvif.org/name/"+encoded
	addBody := fmt.Sprintf(`<tds:AddScopes xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:ScopeItem>%s</tds:ScopeItem></tds:AddScopes>`, xmlEscape(scopeURI))
	if respBody, st, err := soapCallWithTimeout(ctx, devURL, "http://www.onvif.org/ver10/device/wsdl/AddScopes", addBody, user, pass, 3500*time.Millisecond); err == nil && st == http.StatusOK && !strings.Contains(respBody, "Fault") {
		res.Pushed, res.Methods = true, append(res.Methods, "onvif-scopes")
	} else {
		scopes := []string{scopeURI}
		if gsResp, gsSt, gsErr := soapCallWithTimeout(ctx, devURL, "http://www.onvif.org/ver10/device/wsdl/GetScopes", `<tds:GetScopes xmlns:tds="http://www.onvif.org/ver10/device/wsdl"/>`, user, pass, 2500*time.Millisecond); gsErr == nil && gsSt == http.StatusOK {
			for _, ch := range strings.Split(gsResp, "Scopes>") {
				if strings.Contains(strings.ToLower(ch), "configurable") {
					if item := extractSimpleTag(ch, "ScopeItem"); item != "" && !strings.HasPrefix(strings.ToLower(item), "onvif://www.onvif.org/name/") {
						scopes = append(scopes, item)
					}
				}
			}
		}
		var sb strings.Builder
		sb.WriteString(`<tds:SetScopes xmlns:tds="http://www.onvif.org/ver10/device/wsdl">`)
		for _, sc := range scopes {
			sb.WriteString(`<tds:Scopes>` + xmlEscape(sc) + `</tds:Scopes>`)
		}
		sb.WriteString(`</tds:SetScopes>`)
		if resp2, st2, err2 := soapCallWithTimeout(ctx, devURL, "http://www.onvif.org/ver10/device/wsdl/SetScopes", sb.String(), user, pass, 3500*time.Millisecond); err2 == nil && st2 == http.StatusOK && !strings.Contains(resp2, "Fault") {
			res.Pushed, res.Methods = true, append(res.Methods, "onvif-scopes")
		} else if err2 != nil {
			errs = append(errs, "ONVIF: "+err2.Error())
		} else {
			errs = append(errs, fmt.Sprintf("ONVIF: HTTP %d", st2))
		}
	}
	if !res.Pushed && len(errs) > 0 {
		res.Warning = "Saved in Sauron, but camera rejected remote rename (" + strings.Join(errs, "; ") + ")"
	}
	return res
}

func doDigestHTTPGet(ctx context.Context, rawURL, user, pass string, timeout time.Duration) (int, string, error) {
	resp, err := camnet.DoAuthedHTTPGet(ctx, noRedirectHTTPClient(timeout), rawURL, user, pass)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	return resp.StatusCode, string(data), err
}
