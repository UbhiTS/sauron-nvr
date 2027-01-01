package discovery

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"net"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"sauron-nvr/internal/camnet"
	"sauron-nvr/internal/models"
)

// Only the send-only PCMA track is set up. The recording sessions remain
// independent, including when the microphone is unplugged or Wi-Fi drops.
type talkSession struct {
	net.Conn
	uri, user, pass, challenge, session string
	cseq                                int
	cancel                              func() bool
	packet                              [4 + 12 + 320]byte
}

var interleave = regexp.MustCompile(`(?:^|;)\s*interleaved=(\d+)-(\d+)(?:;|$)`)
var talkTrack = regexp.MustCompile(`^trackID=\d+$`)

func backchannel(sdp string) (string, byte, error) {
	for _, section := range strings.Split(strings.ReplaceAll(sdp, "\r", ""), "m=audio ")[1:] {
		section, _, _ = strings.Cut(section, "\nm=")
		lines := strings.Split(section, "\n")
		fields := strings.Fields(lines[0])
		if len(fields) != 3 || fields[1] != "RTP/AVP" {
			continue
		}
		payload, err := strconv.ParseUint(fields[2], 10, 7)
		if err != nil {
			continue
		}
		send, pcma, control := false, false, ""
		for _, line := range lines[1:] {
			switch {
			case line == "a=sendonly":
				send = true
			case strings.TrimSuffix(line, "/1") == "a=rtpmap:"+fields[2]+" PCMA/16000":
				pcma = true
			case strings.HasPrefix(line, "a=control:"):
				control = strings.TrimPrefix(line, "a=control:")
			}
		}
		if send && pcma && talkTrack.MatchString(control) {
			return control, byte(payload), nil
		}
	}
	return "", 0, errIndoor
}

func (s *talkSession) command(method, uri, extra string) (textproto.MIMEHeader, string, error) {
	for attempt := 0; attempt < 2; attempt++ {
		s.cseq++
		var request strings.Builder
		fmt.Fprintf(&request, "%s %s RTSP/1.0\r\nCSeq: %d\r\nUser-Agent: SauronNVR\r\nRequire: www.onvif.org/ver20/backchannel\r\n", method, uri, s.cseq)
		if s.session != "" {
			fmt.Fprintf(&request, "Session: %s\r\n", s.session)
		}
		if s.challenge != "" {
			auth := camnet.BuildDigestHeader(method, uri, s.user, s.pass, s.challenge)
			if auth == "" {
				return nil, "", errIndoor
			}
			fmt.Fprintf(&request, "Authorization: %s\r\n", auth)
		}
		if _, err := io.WriteString(s.Conn, request.String()+extra+"\r\n"); err != nil {
			return nil, "", errIndoor
		}
		if method == "TEARDOWN" {
			return nil, "", nil
		}
		in := bufio.NewReader(io.LimitReader(s.Conn, 96<<10))
		r := textproto.NewReader(in)
		line, err := r.ReadLine()
		if err != nil {
			return nil, "", errIndoor
		}
		status := strings.Fields(line)
		if len(status) < 2 || status[0] != "RTSP/1.0" {
			return nil, "", errIndoor
		}
		h, err := r.ReadMIMEHeader()
		if err != nil {
			return nil, "", errIndoor
		}
		var body []byte
		if cl := h.Get("Content-Length"); cl != "" {
			size, err := strconv.ParseUint(cl, 10, 16)
			if err != nil {
				return nil, "", errIndoor
			}
			body = make([]byte, size)
			if _, err = io.ReadFull(in, body); err != nil {
				return nil, "", errIndoor
			}
		}
		if status[1] == "200" {
			return h, string(body), nil
		}
		if status[1] != "401" || s.challenge != "" {
			break
		}
		s.challenge = h.Get("WWW-Authenticate")
		if s.challenge == "" {
			break
		}
	}
	return nil, "", errIndoor
}

func OpenTalk(ctx context.Context, cam models.Camera) (io.WriteCloser, error) {
	if ok, _, _ := IndoorControls(cam); !ok {
		return nil, errIndoor
	}
	host, user, pass := camnet.CameraCredentials(cam)
	u, _ := url.Parse(cam.SubURL)
	port := u.Port()
	if port == "" {
		port = "554"
	}
	return dialTalk(ctx, net.JoinHostPort(host, port), user, pass)
}

func dialTalk(ctx context.Context, addr, user, pass string) (*talkSession, error) {
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, errIndoor
	}
	s := &talkSession{Conn: conn, uri: "rtsp://" + addr + "/cam/realmonitor?channel=1&subtype=1", user: user, pass: pass}
	s.cancel = context.AfterFunc(ctx, func() { _ = conn.Close() })
	ok := false
	defer func() {
		if !ok {
			_ = s.Close()
		}
	}()
	_ = conn.SetDeadline(time.Now().Add(3500 * time.Millisecond))
	_, sdp, err := s.command("DESCRIBE", s.uri, "Accept: application/sdp\r\n")
	if err != nil {
		return nil, err
	}
	track, pt, err := backchannel(sdp)
	if err != nil {
		return nil, err
	}
	h, _, err := s.command("SETUP", s.uri+"/"+track, "Transport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n")
	if err != nil {
		return nil, err
	}
	s.session, _, _ = strings.Cut(h.Get("Session"), ";")
	m := interleave.FindStringSubmatch(h.Get("Transport"))
	if s.session == "" || len(m) != 3 {
		return nil, errIndoor
	}
	channel, err := strconv.ParseUint(m[1], 10, 8)
	if err != nil {
		return nil, errIndoor
	}
	if _, _, err = s.command("PLAY", s.uri, ""); err != nil {
		return nil, err
	}
	// The Lorex may return 10-11 even when we requested 0-1.
	s.packet[0], s.packet[1] = '$', byte(channel)
	binary.BigEndian.PutUint16(s.packet[2:], uint16(len(s.packet)-4))
	s.packet[4], s.packet[5] = 0x80, pt|0x80
	if _, err = rand.Read(s.packet[6:16]); err != nil {
		return nil, errIndoor
	}
	ok = true
	return s, nil
}

// G.711 A-law companding of signed linear PCM.
func aLaw(sample int16) byte {
	v := int(sample)
	mask := 0xd5
	if v < 0 {
		v = -v - 1
		mask = 0x55
	}
	segment := max(0, bits.Len(uint(v))-8)
	mantissa := (v >> max(4, segment+3)) & 15
	return byte((segment<<4 | mantissa) ^ mask)
}

func (s *talkSession) Write(samples []byte) (int, error) {
	if len(samples) != 640 {
		return 0, errIndoor
	}
	p := s.packet[:]
	for i := range p[16:] {
		p[16+i] = aLaw(int16(binary.LittleEndian.Uint16(samples[2*i:])))
	}
	_ = s.SetWriteDeadline(time.Now().Add(400 * time.Millisecond))
	n, err := s.Conn.Write(p)
	if err != nil || n != len(p) {
		return 0, errIndoor
	}
	p[5] &= 0x7f
	binary.BigEndian.PutUint16(p[6:], binary.BigEndian.Uint16(p[6:])+1)
	binary.BigEndian.PutUint32(p[8:], binary.BigEndian.Uint32(p[8:])+320)
	return len(samples), nil
}

func (s *talkSession) Close() error {
	s.cancel()
	if s.session != "" {
		_ = s.SetWriteDeadline(time.Now().Add(150 * time.Millisecond))
		_, _, _ = s.command("TEARDOWN", s.uri, "")
	}
	return s.Conn.Close()
}
