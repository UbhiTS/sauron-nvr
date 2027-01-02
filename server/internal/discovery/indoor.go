package discovery

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/models"
)

var errIndoor = errors.New("camera control unavailable")

// Physical controls are scoped to known hardware and a registered, literal LAN address.
// Never infer a siren from the presence of an audio track or a camera's name.
func IndoorControls(cam models.Camera) (talk, light, siren bool) {
	host, user, password := camnet.CameraCredentials(cam)
	if !camnet.IsLorexDeterrence(cam) || !net.ParseIP(host).IsPrivate() || user == "" || password == "" {
		return false, false, false
	}
	sub, err := url.Parse(cam.SubURL)
	canTalk := err == nil && sub.Scheme == "rtsp" && sub.Hostname() == host
	return canTalk, true, true
}

type indoorRPC struct {
	base, session string
	id            int
}

type rpcResponse struct {
	Session string `json:"session"`
	Result  bool   `json:"result"`
	Params  struct {
		Realm, Random, Encryption string
		Caps                      struct{ SupportControlLight, SupportControlSpeaker int }
		Status                    struct{ WhiteLight, Speaker string }
	} `json:"params"`
}

// LNB8105X firmware uses the same JSON RPC interface as the camera's own
// white-light and speaker buttons. No user-supplied method names or URLs.
func (d *indoorRPC) call(ctx context.Context, method string, params any) (rpcResponse, error) {
	var reply rpcResponse
	path := "/RPC2"
	if method == "global.login" {
		path = "/RPC2_Login"
	}
	d.id++
	message := map[string]any{"method": method, "params": params, "id": d.id}
	if d.session != "" {
		message["session"] = d.session
	}
	body, err := json.Marshal(message)
	if err != nil {
		return reply, errIndoor
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, d.base+path, bytes.NewReader(body))
	if err != nil {
		return reply, errIndoor
	}
	r.Header.Set("Content-Type", "application/json")
	res, err := noRedirectHTTPClient(2 * time.Second).Do(r)
	if err != nil {
		return reply, errIndoor
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		_ = res.Body.Close()
	}()
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 32768)).Decode(&reply) != nil {
		return reply, errIndoor
	}
	if !reply.Result && !(method == "global.login" && d.session == "") {
		return reply, errIndoor
	}
	return reply, nil
}

func (d *indoorRPC) login(ctx context.Context, user, pass string) error {
	auth := map[string]string{"userName": user, "password": "", "clientType": "Web3.0"}
	challenge, err := d.call(ctx, "global.login", auth)
	p := challenge.Params
	if err != nil || challenge.Session == "" || p.Realm == "" || p.Random == "" || p.Encryption != "Default" {
		return errIndoor
	}
	d.session = challenge.Session
	// The camera's Default login requires uppercase hexadecimal MD5 challenge responses.
	digest := func(s string) string { return fmt.Sprintf("%X", md5.Sum([]byte(s))) }
	auth["passwordType"] = "Default"
	auth["password"] = digest(user + ":" + p.Random + ":" + digest(user+":"+p.Realm+":"+pass))
	_, err = d.call(ctx, "global.login", auth)
	return err
}

func (d *indoorRPC) logout() {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	_, _ = d.call(ctx, "global.logout", nil)
}

// SetDeterrence controls the manual warning outputs only. It never writes
// persistent event rules, power settings, lighting schedules or IR settings.
func SetDeterrence(ctx context.Context, cam models.Camera, kind string, active bool) error {
	_, light, siren := IndoorControls(cam)
	typ := 0
	switch {
	case kind == "light" && light:
		typ = 1
	case kind == "siren" && siren:
		typ = 2
	default:
		return errIndoor
	}
	host, user, password := camnet.CameraCredentials(cam)
	client := indoorRPC{base: camnet.BaseHTTPURL(host, cam.OnvifPort)}
	if err := client.login(ctx, user, password); err != nil {
		return err
	}
	defer client.logout()
	return client.setOutput(ctx, typ, active)
}

func (d *indoorRPC) setOutput(ctx context.Context, typ int, active bool) error {
	if typ != 1 && typ != 2 {
		return errIndoor
	}
	channel := map[string]int{"channel": 0}
	state := func() (string, error) {
		reply, err := d.call(ctx, "CoaxialControlIO.getStatus", channel)
		if typ == 1 {
			return reply.Params.Status.WhiteLight, err
		}
		return reply.Params.Status.Speaker, err
	}
	action, expect := 2, "Off"
	if active {
		cap, err := d.call(ctx, "CoaxialControlIO.getCaps", channel)
		if err != nil || (typ == 1 && cap.Params.Caps.SupportControlLight != 1) ||
			(typ == 2 && cap.Params.Caps.SupportControlSpeaker != 1) {
			return errIndoor
		}
		action, expect = 1, "On"
	}
	// Avoid re-triggering a pulse that another controller already started.
	current, err := state()
	if err == nil && current == expect {
		return nil
	}
	if active && (err != nil || current != "Off") {
		return errIndoor
	}
	info := []map[string]int{{"Type": typ, "IO": action, "TriggerMode": 2}}
	if _, err = d.call(ctx, "CoaxialControlIO.control", map[string]any{"channel": 0, "info": info}); err != nil {
		return err
	}
	for n := 0; n < 5; n++ {
		if v, err := state(); err == nil && strings.EqualFold(v, expect) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return errIndoor
}
