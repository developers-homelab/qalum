//go:build integration

package routing

// upgrade_test.go exercises the server half of a tunnelled upgrade: the
// headers that must survive, the hijack, and the two byte streams.

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// echoMux stands in for a connected client: it answers an upgrade with 101 and
// echoes every body frame back with a prefix, so a test can tell which
// direction moved.
type echoMux struct {
	mu     sync.Mutex
	m      *wire.Mux
	frames []wire.Frame
	// switching is the header block of the 101; nil answers with just
	// Upgrade and Connection.
	switching map[string][]string
}

func newEchoMux() *echoMux {
	e := &echoMux{m: wire.NewMux(func(wire.Frame) error { return nil })}
	return e
}

func (e *echoMux) OpenStream(ctx context.Context, sid string) (*wire.Stream, error) {
	st := e.m.Open(sid)
	e.m.Register(st)
	return st, nil
}

func (e *echoMux) Send(f wire.Frame) error {
	e.mu.Lock()
	e.frames = append(e.frames, keepFrame(f))
	e.mu.Unlock()

	switch f.T {
	case wire.TypeReq:
		// Answer the upgrade the way an application would.
		h := e.switching
		if h == nil {
			h = map[string][]string{"Upgrade": {"websocket"}, "Connection": {"Upgrade"}}
		}
		e.m.Deliver(wire.Frame{
			T: wire.TypeResp, SID: f.SID, Status: http.StatusSwitchingProtocols, H: h,
		})
	case wire.TypeBody:
		if f.End {
			e.m.Deliver(wire.Frame{T: wire.TypeBody, SID: f.SID, End: true})
			return nil
		}
		e.m.Deliver(wire.Frame{
			T: wire.TypeBody, SID: f.SID, Data: append([]byte("ECHO:"), f.Data...),
		})
	}
	return nil
}

func (e *echoMux) sentReq() (wire.Frame, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, f := range e.frames {
		if f.T == wire.TypeReq {
			return f, true
		}
	}
	return wire.Frame{}, false
}

func TestAnUpgradeCarriesBytesBothWays(t *testing.T) {
	// EP-001.b, and §19.7's "a tunnelled WebSocket carries bidirectional
	// traffic". It carried nothing: `Upgrade` was stripped as a hop-by-hop
	// header and the exchange was treated as a request whose response ends it,
	// so the application saw a plain GET and the caller's handshake never
	// completed.
	mux := newEchoMux()
	d := &DataPlane{
		MuxFor: func(string) wireMux { return mux },
		Prefixes: func() *PrefixAllocator {
			a := NewPrefixAllocator(func(string) bool { return false }, time.Minute, false)
			if _, err := a.Allocate("cred", "p1", "demo", PrefixEphemeral, false); err != nil {
				t.Fatalf("allocate: %v", err)
			}
			a.AttachChannel("demo", "cred", stubChannel{})
			return a
		}(),
	}
	srv := httptest.NewServer(d.ServeTunnel("demo"))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	_, err = conn.Write([]byte("GET /ws HTTP/1.1\r\nHost: demo.tunnel.example.com\r\n" +
		"Upgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n"))
	if err != nil {
		t.Fatalf("write handshake: %v", err)
	}

	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read status: %v", err)
	}
	if !strings.Contains(status, "101") {
		t.Fatalf("status = %q, want 101", strings.TrimSpace(status))
	}
	// Drain the response headers.
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read headers: %v", err)
		}
		if strings.TrimSpace(line) == "" {
			break
		}
	}

	// The application must have been told what was being asked of it.
	req, ok := mux.sentReq()
	if !ok {
		t.Fatal("no request frame reached the client")
	}
	if req.Header().Get("Upgrade") != "websocket" {
		t.Errorf("Upgrade header did not survive: %v", req.H)
	}
	// Header names are case-insensitive and Go canonicalises the WebSocket
	// ones to `Sec-Websocket-Key`; what matters is that the value arrives,
	// because the application computes the accept token from it.
	var key string
	for k, v := range req.H {
		if strings.EqualFold(k, "Sec-WebSocket-Key") {
			key = strings.Join(v, ",")
		}
	}
	if key == "" {
		t.Errorf("Sec-WebSocket-Key did not survive: %v", req.H)
	}

	// Caller → application → caller.
	if _, err := conn.Write([]byte("hello-from-caller")); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	buf := make([]byte, 64)
	n, err := br.Read(buf)
	if err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if got := string(buf[:n]); got != "ECHO:hello-from-caller" {
		t.Fatalf("echo = %q", got)
	}
}

// handshakeThrough runs one upgrade through a DataPlane whose application
// answers with switching, and returns the 101's header lines as the caller
// received them, plus the request frame the application was sent.
func handshakeThrough(t *testing.T, request string, switching map[string][]string) ([]string, wire.Frame) {
	t.Helper()
	mux := newEchoMux()
	mux.switching = switching
	a := NewPrefixAllocator(func(string) bool { return false }, time.Minute, false)
	if _, err := a.Allocate("cred", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("allocate: %v", err)
	}
	a.AttachChannel("demo", "cred", stubChannel{})
	d := &DataPlane{MuxFor: func(string) wireMux { return mux }, Prefixes: a}
	srv := httptest.NewServer(d.ServeTunnel("demo"))
	defer srv.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(request)); err != nil {
		t.Fatalf("write handshake: %v", err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read status: %v", err)
	}
	if !strings.Contains(status, "101") {
		t.Fatalf("status = %q, want 101", strings.TrimSpace(status))
	}
	var lines []string
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read headers: %v", err)
		}
		if line = strings.TrimRight(line, "\r\n"); line == "" {
			break
		}
		lines = append(lines, line)
	}
	req, ok := mux.sentReq()
	if !ok {
		t.Fatal("no request frame reached the client")
	}
	return lines, req
}

func TestAHandshakeCarriesEveryValueBothWays(t *testing.T) {
	// A client may offer its subprotocols on two lines and put `upgrade` on a
	// Connection line of its own; an application may set two cookies on the
	// 101. Protocol 1 kept the first line of each in both directions.
	lines, req := handshakeThrough(t,
		"GET /ws HTTP/1.1\r\nHost: demo.tunnel.example.com\r\n"+
			"Upgrade: websocket\r\nConnection: keep-alive\r\nConnection: Upgrade\r\n"+
			"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n"+
			"Sec-WebSocket-Protocol: chat\r\nSec-WebSocket-Protocol: superchat\r\n\r\n",
		map[string][]string{
			"Upgrade":    {"websocket"},
			"Connection": {"Upgrade"},
			"Set-Cookie": {"a=1; Path=/", "b=2; Path=/"},
		})

	h := req.Header()
	if got, want := h.Values("Sec-Websocket-Protocol"), []string{"chat", "superchat"}; !slices.Equal(got, want) {
		t.Errorf("application was offered %q, want %q", got, want)
	}
	if got, want := h.Values("Connection"), []string{"keep-alive", "Upgrade"}; !slices.Equal(got, want) {
		t.Errorf("Connection = %q, want %q: the client looks for `upgrade` on every line", got, want)
	}
	var cookies []string
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, "Set-Cookie: "); ok {
			cookies = append(cookies, v)
		}
	}
	if want := []string{"a=1; Path=/", "b=2; Path=/"}; !slices.Equal(cookies, want) {
		t.Errorf("101 Set-Cookie lines = %q, want %q", cookies, want)
	}
}

func TestAHandshakeIsFilteredLikeAnyOtherResponse(t *testing.T) {
	// HH-002 and SEC-003 ran only on the ordinary path. A 101 was written
	// before them, so an application could set a QALUM header, or a cookie
	// every sibling tunnel can read, by answering a WebSocket handshake. The
	// hand-written 101 must also not let a value carry its own header lines
	// past those filters.
	lines, _ := handshakeThrough(t,
		"GET /ws HTTP/1.1\r\nHost: demo.tunnel.example.com\r\n"+
			"Upgrade: websocket\r\nConnection: Upgrade\r\n"+
			"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n",
		map[string][]string{
			"Upgrade":          {"websocket"},
			"Connection":       {"Upgrade"},
			"X-Qalum-Injected": {"from-app"},
			"Set-Cookie":       {"own=1; Path=/", "wide=1; Domain=tunnel.example.com; Path=/"},
			"X-Smuggle":        {"a\r\nX-Qalum-Smuggled: yes"},
			"Bad Name":         {"x"},
		})

	joined := strings.Join(lines, "\n")
	for _, l := range lines {
		if strings.HasPrefix(l, "X-Qalum-Request-Id: ") {
			continue // the server's own id; TestAHandshakeCarriesTheRequestID
		}
		if strings.HasPrefix(strings.ToLower(l), "x-qalum-") {
			t.Errorf("101 carries %q (HH-002)", l)
		}
		if strings.HasPrefix(l, "Bad Name") {
			t.Errorf("101 carries an invalid field name: %q", l)
		}
	}
	var cookies []string
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, "Set-Cookie: "); ok {
			cookies = append(cookies, v)
		}
	}
	if want := []string{"own=1; Path=/", "wide=1; Path=/"}; !slices.Equal(cookies, want) {
		t.Errorf("101 Set-Cookie = %q, want %q (SEC-003)", cookies, want)
	}
	if !strings.Contains(joined, "X-Smuggle: a  X-Qalum-Smuggled: yes") {
		t.Errorf("a value with a line break was not flattened the way net/http flattens it:\n%s", joined)
	}
}

func TestAHandshakeCarriesTheRequestID(t *testing.T) {
	// OBS-004/ERR-003: every response names its correlation id. The id was set
	// on the ResponseWriter before the hijack, which the hand-written 101
	// never read, so an upgraded exchange left the caller nothing to quote.
	// An id the application offers is still not the one the caller gets.
	lines, _ := handshakeThrough(t,
		"GET /ws HTTP/1.1\r\nHost: demo.tunnel.example.com\r\n"+
			"Upgrade: websocket\r\nConnection: Upgrade\r\n"+
			"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n",
		map[string][]string{
			"Upgrade":            {"websocket"},
			"Connection":         {"Upgrade"},
			"X-Qalum-Request-Id": {"forged"},
		})

	var ids []string
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, "X-Qalum-Request-Id: "); ok {
			ids = append(ids, v)
		}
	}
	if len(ids) != 1 || ids[0] == "" || ids[0] == "forged" {
		t.Fatalf("101 X-Qalum-Request-Id = %q, want exactly one server-issued id", ids)
	}
}
