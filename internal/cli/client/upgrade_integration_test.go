//go:build integration

package client

// upgrade_test.go covers the client half: recognising an upgrade, and writing
// the handshake onto a raw socket rather than through net/http's client, which
// cannot hand back a connection.

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"slices"
	"testing"

	"github.com/coder/websocket"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

func TestAHandshakeCarriesEveryValueBothWays(t *testing.T) {
	// A client may offer its subprotocols on two lines and put `upgrade` on a
	// Connection line of its own; an application may set two cookies on the
	// 101. Protocol 1 kept the first line of each, so the application saw one
	// offer, the second Connection line never made this an upgrade, and the
	// caller got one cookie.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	seen := make(chan http.Header, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			seen <- nil
			return
		}
		seen <- req.Header
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\n"+
			"Upgrade: websocket\r\nConnection: Upgrade\r\n"+
			"Set-Cookie: a=1; Path=/\r\nSet-Cookie: b=2; Domain=localhost; Path=/\r\n\r\n")
	}()

	var resp wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{
			T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/ws",
			H: map[string][]string{
				"Upgrade":                {"websocket"},
				"Connection":             {"keep-alive", "Upgrade"},
				"Sec-Websocket-Key":      {"dGhlIHNhbXBsZSBub25jZQ=="},
				"Sec-Websocket-Protocol": {"chat", "superchat"},
			},
		})
		resp, _ = serverRead(t, c)
		// The application hangs up after the 101; the relay ends with it.
		for {
			f, err := serverRead(t, c)
			if err != nil || f.End {
				return
			}
		}
	})

	_ = runClient(t, s, ConnectOptions{
		Upstream:        Upstream{Port: ln.Addr().(*net.TCPAddr).Port},
		RequestedPrefix: "demo",
	})
	<-s.done

	var got http.Header
	select {
	case got = <-seen:
	default:
		t.Fatal("the application never received a handshake")
	}
	if want := []string{"chat", "superchat"}; !slices.Equal(got.Values("Sec-Websocket-Protocol"), want) {
		t.Errorf("application saw Sec-WebSocket-Protocol %q, want %q", got.Values("Sec-Websocket-Protocol"), want)
	}
	if resp.Status != http.StatusSwitchingProtocols {
		t.Fatalf("response status = %d, want 101 (was it treated as an upgrade?)", resp.Status)
	}
	// CD-003 per value: the loopback Domain goes from the second cookie only.
	if want := []string{"a=1; Path=/", "b=2; Path=/"}; !slices.Equal(resp.Header().Values("Set-Cookie"), want) {
		t.Errorf("101 Set-Cookie = %q, want %q", resp.Header().Values("Set-Cookie"), want)
	}
}
