package proxyproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
)

// proxyproto_test.go covers TP-011..TP-013: the header is read, the address it
// names becomes the peer, and a listener with the protocol enabled refuses a
// connection that carries no valid header.

// pipeConn is one side of a net.Pipe with an address of its own, so a test can
// tell the transport peer from the one the header named.
type pipeConn struct {
	net.Conn
	remote net.Addr
}

func (c pipeConn) RemoteAddr() net.Addr { return c.remote }

func wrapWritten(t *testing.T, payload []byte) (*Conn, error) {
	t.Helper()
	client, server := net.Pipe()
	go func() {
		_, _ = client.Write(payload)
	}()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	return Wrap(pipeConn{Conn: server, remote: &net.TCPAddr{IP: net.ParseIP("10.0.0.1"), Port: 5000}})
}

func TestV1HeaderNamesTheClient(t *testing.T) {
	// TP-013: the address the header names is the transport peer for
	// everything downstream -- trusted-hop evaluation, the session row, the
	// audit record.
	c, err := wrapWritten(t, []byte("PROXY TCP4 203.0.113.7 198.51.100.1 56324 443\r\nGET / HTTP/1.1\r\n"))
	if err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	addr, ok := c.RemoteAddr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("RemoteAddr = %T", c.RemoteAddr())
	}
	if addr.IP.String() != "203.0.113.7" || addr.Port != 56324 {
		t.Errorf("RemoteAddr = %v, want 203.0.113.7:56324", addr)
	}
	local, _ := c.LocalAddr().(*net.TCPAddr)
	if local == nil || local.IP.String() != "198.51.100.1" {
		t.Errorf("LocalAddr = %v, want the address the client connected to", c.LocalAddr())
	}
}

func TestTheBytesAfterTheHeaderAreStillReadable(t *testing.T) {
	// The parse necessarily reads ahead. Those bytes are the first request,
	// and losing them would make every proxied connection fail its first read.
	c, err := wrapWritten(t, []byte("PROXY TCP4 203.0.113.7 198.51.100.1 56324 443\r\nGET /hello HTTP/1.1\r\n\r\n"))
	if err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("Read: %v", err)
	}
	if !strings.HasPrefix(string(buf[:n]), "GET /hello") {
		t.Fatalf("first read = %q, want the request that followed the header", buf[:n])
	}
}

func TestV1IPv6(t *testing.T) {
	c, err := wrapWritten(t, []byte("PROXY TCP6 2001:db8::1 2001:db8::2 56324 443\r\n"))
	if err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	if addr, _ := c.RemoteAddr().(*net.TCPAddr); addr == nil || addr.IP.String() != "2001:db8::1" {
		t.Fatalf("RemoteAddr = %v, want 2001:db8::1", c.RemoteAddr())
	}
}

func TestV1UnknownKeepsTheTransportPeer(t *testing.T) {
	// The balancer could not determine the peer. There is nothing better to
	// use, and refusing would drop a legitimate connection.
	c, err := wrapWritten(t, []byte("PROXY UNKNOWN\r\n"))
	if err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	if got := c.RemoteAddr().String(); got != "10.0.0.1:5000" {
		t.Errorf("RemoteAddr = %q, want the transport peer", got)
	}
}

func v2Header(family byte, src, dst net.IP, srcPort, dstPort uint16) []byte {
	var b bytes.Buffer
	b.Write(v2Signature)
	b.WriteByte(0x21) // version 2, PROXY
	b.WriteByte(family << 4)

	var body bytes.Buffer
	if family == 0x1 {
		body.Write(src.To4())
		body.Write(dst.To4())
	} else {
		body.Write(src.To16())
		body.Write(dst.To16())
	}
	_ = binary.Write(&body, binary.BigEndian, srcPort)
	_ = binary.Write(&body, binary.BigEndian, dstPort)

	_ = binary.Write(&b, binary.BigEndian, uint16(body.Len()))
	b.Write(body.Bytes())
	return b.Bytes()
}

func TestV2HeaderNamesTheClient(t *testing.T) {
	payload := append(v2Header(0x1, net.ParseIP("203.0.113.7"), net.ParseIP("198.51.100.1"), 56324, 443),
		[]byte("GET / HTTP/1.1\r\n")...)
	c, err := wrapWritten(t, payload)
	if err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	if addr, _ := c.RemoteAddr().(*net.TCPAddr); addr == nil || addr.IP.String() != "203.0.113.7" || addr.Port != 56324 {
		t.Fatalf("RemoteAddr = %v, want 203.0.113.7:56324", c.RemoteAddr())
	}
}

func TestV2IPv6(t *testing.T) {
	payload := v2Header(0x2, net.ParseIP("2001:db8::1"), net.ParseIP("2001:db8::2"), 56324, 443)
	c, err := wrapWritten(t, payload)
	if err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	if addr, _ := c.RemoteAddr().(*net.TCPAddr); addr == nil || addr.IP.String() != "2001:db8::1" {
		t.Fatalf("RemoteAddr = %v, want 2001:db8::1", c.RemoteAddr())
	}
}

func TestV2LocalCommandKeepsTheTransportPeer(t *testing.T) {
	// A balancer's own health check, not a proxied connection.
	var b bytes.Buffer
	b.Write(v2Signature)
	b.WriteByte(0x20) // version 2, LOCAL
	b.WriteByte(0x00)
	_ = binary.Write(&b, binary.BigEndian, uint16(0))

	c, err := wrapWritten(t, b.Bytes())
	if err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	if got := c.RemoteAddr().String(); got != "10.0.0.1:5000" {
		t.Errorf("RemoteAddr = %q, want the transport peer", got)
	}
}

func TestAConnectionWithNoHeaderIsRefused(t *testing.T) {
	// TP-012. Falling back to the transport peer would let anyone who can
	// reach the port bypass the balancer and be attributed to whatever they
	// liked -- which is the whole reason auto-detection is forbidden.
	_, err := wrapWritten(t, []byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"))
	if !errors.Is(err, ErrNoHeader) {
		t.Fatalf("Wrap = %v, want ErrNoHeader", err)
	}
}

func TestAMalformedHeaderIsRefused(t *testing.T) {
	for name, payload := range map[string]string{
		"bad family":     "PROXY TCP9 203.0.113.7 198.51.100.1 56324 443\r\n",
		"missing fields": "PROXY TCP4 203.0.113.7 443\r\n",
		"bad address":    "PROXY TCP4 not-an-ip 198.51.100.1 56324 443\r\n",
		"port zero":      "PROXY TCP4 203.0.113.7 198.51.100.1 0 443\r\n",
		"port too large": "PROXY TCP4 203.0.113.7 198.51.100.1 70000 443\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := wrapWritten(t, []byte(payload)); !errors.Is(err, ErrMalformed) {
				t.Fatalf("Wrap = %v, want ErrMalformed", err)
			}
		})
	}
}

func TestAnOverlongV1LineIsRefused(t *testing.T) {
	// The specification caps a v1 header at 107 bytes. Without the bound, a
	// connection could stream indefinitely into the parser.
	payload := "PROXY TCP4 " + strings.Repeat("2", 200) + "\r\n"
	if _, err := wrapWritten(t, []byte(payload)); !errors.Is(err, ErrMalformed) {
		t.Fatalf("Wrap = %v, want ErrMalformed", err)
	}
}

func TestTheContextMarkerRoundTrips(t *testing.T) {
	if AddressFromHeader(context.Background()) {
		t.Error("a plain context claims a header address")
	}
	if !AddressFromHeader(WithHeaderAddress(context.Background())) {
		t.Error("the marker did not survive the context")
	}
}
