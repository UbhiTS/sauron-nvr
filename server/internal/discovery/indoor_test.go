package discovery

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sauron-nvr/internal/models"
)

func TestIndoorModelGate(t *testing.T) {
	cam := models.Camera{Brand: "LOREX", Model: "LNB8105X", IP: "192.168.0.5", SubURL: "rtsp://192.168.0.5/cam/realmonitor?channel=1&subtype=1", Username: "test", Password: "example"}
	if a, b, c := IndoorControls(cam); !a || !b || !c {
		t.Fatal("expected indoor features")
	}
	cam.SubURL = "rtsp://192.168.0.6/ch1"
	if a, _, _ := IndoorControls(cam); a {
		t.Fatal("must not send audio to another device")
	}
	for _, invalid := range []models.Camera{{Model: "LNB8105X"}, {Brand: "LOREX", Model: "other"}, {Brand: "LOREX", Model: "LNB8105X", IP: "203.0.113.100", Username: "test", Password: "example"}} {
		if a, b, c := IndoorControls(invalid); a || b || c {
			t.Fatal("invalid camera should have no controls")
		}
	}
}

func TestIndoorManualControls(t *testing.T) {
	for _, typ := range []int{1, 2} {
		status := "Off"
		var actions []int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Method, Session string
				Params          struct {
					Password string
					Channel  int
					Info     []struct{ Type, IO, TriggerMode int }
				}
			}
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil {
				t.Error("bad request")
				return
			}
			if req.Method == "global.login" && req.Session == "" {
				fmt.Fprint(w, `{"result":false,"session":"test","params":{"realm":"cam","random":"123","encryption":"Default"}}`)
				return
			}
			if req.Session != "test" {
				t.Error("missing session")
			}
			switch req.Method {
			case "CoaxialControlIO.getCaps":
				fmt.Fprint(w, `{"result":true,"params":{"caps":{"SupportControlLight":1,"SupportControlSpeaker":1}}}`)
			case "CoaxialControlIO.getStatus":
				label := "WhiteLight"
				if typ == 2 {
					label = "Speaker"
				}
				fmt.Fprintf(w, `{"result":true,"params":{"status":{"%s":"%s"}}}`, label, status)
			case "CoaxialControlIO.control":
				if len(req.Params.Info) != 1 {
					t.Error("expected one pulse")
					return
				}
				op := req.Params.Info[0]
				if op.Type != typ || op.TriggerMode != 2 || req.Params.Channel != 0 {
					t.Error("wrong output or mode")
				}
				actions = append(actions, op.IO)
				if op.IO == 1 {
					status = "On"
				} else {
					status = "Off"
				}
				fmt.Fprint(w, `{"result":true}`)
			case "global.login":
				if len(req.Params.Password) != 32 || r.URL.Path != "/RPC2_Login" {
					t.Error("bad challenge response")
				}
				fmt.Fprint(w, `{"result":true}`)
			case "global.logout":
				fmt.Fprint(w, `{"result":true}`)
			default:
				t.Errorf("unexpected method %s", req.Method)
			}
		}))
		client := &indoorRPC{base: server.URL}
		ctx := context.Background()
		if err := client.login(ctx, "user", "example"); err != nil {
			t.Fatal(err)
		}
		for _, active := range []bool{true, true, false, false} {
			if err := client.setOutput(ctx, typ, active); err != nil {
				t.Fatal(err)
			}
		}
		client.logout()
		server.Close()
		if fmt.Sprint(actions) != "[1 2]" {
			t.Fatal(actions)
		}
	}
}

func TestTalkTransport(t *testing.T) {
	const sdp = "v=0\r\nm=audio 0 RTP/AVP 8\r\na=control:trackID=1\r\na=rtpmap:8 PCMA/16000\r\na=recvonly\r\nm=audio 0 RTP/AVP 8\r\na=control:trackID=5\r\na=rtpmap:8 PCMA/16000\r\na=sendonly\r\n"
	for _, bad := range []string{strings.ReplaceAll(sdp, "16000", "8000"), strings.ReplaceAll(sdp, "sendonly", "recvonly"), strings.ReplaceAll(sdp, "trackID=5", "rtsp://elsewhere/trackID=4")} {
		if _, _, err := backchannel(bad); err == nil {
			t.Fatal("accepted incompatible SDP")
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		rd := bufio.NewReader(conn)
		for _, method := range []string{"DESCRIBE", "DESCRIBE", "SETUP", "PLAY", "TEARDOWN"} {
			line, err := rd.ReadString('\n')
			if err != nil || !strings.HasPrefix(line, method+" ") {
				t.Error("bad RTSP method", method)
				return
			}
			header := ""
			for {
				b, err := rd.ReadString('\n')
				if err != nil {
					return
				}
				if b == "\r\n" {
					break
				}
				header += b
			}
			if !strings.Contains(header, "www.onvif.org/ver20/backchannel") {
				t.Error("no backchannel")
			}
			if !strings.Contains(header, "Authorization: Digest") {
				fmt.Fprint(conn, "RTSP/1.0 401 Unauthorized\r\nWWW-Authenticate: Digest realm=\"test\", nonce=\"test-nonce\"\r\n\r\n")
				continue
			}
			switch method {
			case "DESCRIBE":
				fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(sdp), sdp)
			case "SETUP":
				if !strings.Contains(line, "/trackID=5 ") {
					t.Error("wrong track")
				}
				fmt.Fprint(conn, "RTSP/1.0 200 OK\r\nTransport: RTP/AVP/TCP;unicast;interleaved=10-11\r\nSession: demo;timeout=60\r\n\r\n")
			case "PLAY":
				if !strings.Contains(header, "Session: demo\r\n") {
					t.Error("session missing")
				}
				fmt.Fprint(conn, "RTSP/1.0 200 OK\r\n\r\n")
				var last uint32
				for i := range 2 {
					var p [336]byte
					if _, err := io.ReadFull(rd, p[:]); err != nil {
						t.Error("short frame")
						return
					}
					if !bytes.Equal(p[:5], []byte{'$', 10, 1, 76, 0x80}) || p[5]&127 != 8 || !bytes.Equal(p[16:], bytes.Repeat([]byte{0xd5}, 320)) {
						t.Error("bad audio packet")
					}
					ts := binary.BigEndian.Uint32(p[8:])
					if i == 1 && ts-last != 320 {
						t.Error("wrong sample clock")
					}
					last = ts
				}
			}
		}
	}()
	s, err := dialTalk(context.Background(), ln.Addr().String(), "test", "example")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write([]byte{0, 0}); err == nil {
		t.Fatal("invalid length")
	}
	for range 2 {
		if _, err := s.Write(make([]byte, 640)); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	<-done
	if aLaw(-32768) != 0x2a || aLaw(32767) != 0xaa || aLaw(-1) != 0x55 {
		t.Error("A-law limits")
	}
}
