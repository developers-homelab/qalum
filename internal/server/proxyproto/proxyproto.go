// Package proxyproto reads the HAProxy PROXY protocol header from an accepted
// connection (TP-011..TP-013).
//
// It exists for deployments behind an L4 load balancer or a TCP-mode proxy,
// where there is no HTTP request to put `X-Forwarded-For` into: the real client
// address arrives as a header on the byte stream, before the first request.
//
// The setting parsed and validated and then reached nothing -- `proxyProtocol:
// true` was accepted and did nothing at all, so every connection through such a
// balancer was attributed to the balancer. That is worse than not offering the
// option, because an operator who set it believes the addresses in their audit
// trail are real.
package proxyproto

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// ErrNoHeader is returned when a connection carries no PROXY header.
//
// TP-012 makes this fatal for a listener that has the protocol enabled: a
// listener that fell back to the transport peer would let anyone who can reach
// it bypass the balancer and be attributed to whatever they liked.
var ErrNoHeader = errors.New("proxyproto: connection carries no PROXY protocol header")

// ErrMalformed is returned when a header is present but unreadable.
var ErrMalformed = errors.New("proxyproto: malformed PROXY protocol header")

// HeaderTimeout bounds how long a connection may take to send its header. It
// is the balancer's first write, so it arrives with the connection or not at
// all; the bound stops an idle connection from holding an accept slot.
const HeaderTimeout = 5 * time.Second

// v2 signature, from the specification.
var v2Signature = []byte{0x0D, 0x0A, 0x0D, 0x0A, 0x00, 0x0D, 0x0A, 0x51, 0x55, 0x49, 0x54, 0x0A}

// Conn is an accepted connection whose RemoteAddr is the address the PROXY
// header named, not the balancer that dialled in.
type Conn struct {
	net.Conn
	reader *bufio.Reader
	remote net.Addr
	local  net.Addr
}

// Read serves the buffered bytes first: the header parse necessarily read
// ahead, and those bytes are the start of the first request.
func (c *Conn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// RemoteAddr is the client the balancer saw.
func (c *Conn) RemoteAddr() net.Addr {
	if c.remote != nil {
		return c.remote
	}
	return c.Conn.RemoteAddr()
}

// FromHeader reports that RemoteAddr is the address a PROXY header named
// rather than the socket's own peer.
//
// It is what tells the trust decision apart: on this listener a connection
// without a valid header is refused, so an address that came from the header
// was established by the infrastructure and not self-reported by the caller.
// Asking the ordinary "is the peer a trusted proxy?" question instead recorded
// every such address as untrusted -- while the one case that falls back to the
// socket peer, a `PROXY UNKNOWN` header, was recorded as trusted, which is the
// answer exactly inverted.
func (c *Conn) FromHeader() bool { return c.remote != nil }

// LocalAddr is the address the client connected to, as the balancer saw it.
func (c *Conn) LocalAddr() net.Addr {
	if c.local != nil {
		return c.local
	}
	return c.Conn.LocalAddr()
}

// Listener wraps a net.Listener so every accepted connection carries the
// address its PROXY header named.
//
// TP-012: enabled per listener and never inferred. A listener with it on
// refuses a connection without a valid header; a listener with it off never
// looks for one. Auto-detection is a spoofing vector -- a client that can
// reach the port would get to choose its own address.
type Listener struct {
	net.Listener
}

// NewListener wraps l.
func NewListener(l net.Listener) *Listener { return &Listener{Listener: l} }

// Accept reads the header before handing the connection on.
func (l *Listener) Accept() (net.Conn, error) {
	raw, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	c, err := Wrap(raw)
	if err != nil {
		// The connection is refused rather than served: TP-012 says a listener
		// with the protocol enabled rejects what has no valid header.
		_ = raw.Close()
		// Returning the error would take the whole listener down on one bad
		// connection. Accept again instead, which is what every server does
		// with a connection that fails to set itself up.
		return l.Accept()
	}
	return c, nil
}

// Wrap reads a PROXY header from conn and returns a connection reporting the
// address it named.
func Wrap(conn net.Conn) (*Conn, error) {
	_ = conn.SetReadDeadline(time.Now().Add(HeaderTimeout))
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()

	r := bufio.NewReader(conn)
	remote, local, err := parse(r)
	if err != nil {
		return nil, err
	}
	return &Conn{Conn: conn, reader: r, remote: remote, local: local}, nil
}

// parse reads either version. The first bytes tell them apart: v1 is the ASCII
// text "PROXY ", v2 a fixed 12-byte signature.
func parse(r *bufio.Reader) (remote, local net.Addr, err error) {
	head, err := r.Peek(12)
	if err != nil {
		return nil, nil, ErrNoHeader
	}
	if string(head[:6]) == "PROXY " {
		return parseV1(r)
	}
	if string(head) == string(v2Signature) {
		return parseV2(r)
	}
	return nil, nil, ErrNoHeader
}

// maxV1Line is the specification's ceiling for a v1 header, including CRLF.
const maxV1Line = 107

func parseV1(r *bufio.Reader) (net.Addr, net.Addr, error) {
	line, err := r.ReadString('\n')
	if err != nil || len(line) > maxV1Line {
		return nil, nil, ErrMalformed
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")

	fields := strings.Split(line, " ")
	if len(fields) < 2 || fields[0] != "PROXY" {
		return nil, nil, ErrMalformed
	}
	switch fields[1] {
	case "UNKNOWN":
		// The balancer could not determine the peer. The connection is
		// served, and the transport peer stands -- there is nothing better to
		// use, and refusing would drop a legitimate connection.
		return nil, nil, nil
	case "TCP4", "TCP6":
	default:
		return nil, nil, ErrMalformed
	}
	if len(fields) != 6 {
		return nil, nil, ErrMalformed
	}
	srcIP, dstIP := net.ParseIP(fields[2]), net.ParseIP(fields[3])
	srcPort, perr1 := strconv.Atoi(fields[4])
	dstPort, perr2 := strconv.Atoi(fields[5])
	if srcIP == nil || dstIP == nil || perr1 != nil || perr2 != nil ||
		!validPort(srcPort) || !validPort(dstPort) {
		return nil, nil, ErrMalformed
	}
	return &net.TCPAddr{IP: srcIP, Port: srcPort}, &net.TCPAddr{IP: dstIP, Port: dstPort}, nil
}

func validPort(p int) bool { return p > 0 && p <= 65535 }

func parseV2(r *bufio.Reader) (net.Addr, net.Addr, error) {
	header := make([]byte, 16)
	if _, err := readFull(r, header); err != nil {
		return nil, nil, ErrMalformed
	}
	version := header[12] >> 4
	command := header[12] & 0x0F
	if version != 2 {
		return nil, nil, ErrMalformed
	}
	length := int(binary.BigEndian.Uint16(header[14:16]))
	body := make([]byte, length)
	if _, err := readFull(r, body); err != nil {
		return nil, nil, ErrMalformed
	}
	// LOCAL: the balancer's own health check, not a proxied connection. The
	// transport peer stands, and the connection is served.
	if command == 0x00 {
		return nil, nil, nil
	}
	if command != 0x01 {
		return nil, nil, ErrMalformed
	}

	switch family := header[13] >> 4; family {
	case 0x1: // AF_INET
		if length < 12 {
			return nil, nil, ErrMalformed
		}
		return &net.TCPAddr{IP: net.IP(body[0:4]), Port: int(binary.BigEndian.Uint16(body[8:10]))},
			&net.TCPAddr{IP: net.IP(body[4:8]), Port: int(binary.BigEndian.Uint16(body[10:12]))}, nil
	case 0x2: // AF_INET6
		if length < 36 {
			return nil, nil, ErrMalformed
		}
		return &net.TCPAddr{IP: net.IP(body[0:16]), Port: int(binary.BigEndian.Uint16(body[32:34]))},
			&net.TCPAddr{IP: net.IP(body[16:32]), Port: int(binary.BigEndian.Uint16(body[34:36]))}, nil
	case 0x0: // AF_UNSPEC
		return nil, nil, nil
	default:
		return nil, nil, fmt.Errorf("%w: address family %d", ErrMalformed, family)
	}
}

func readFull(r *bufio.Reader, p []byte) (int, error) {
	n := 0
	for n < len(p) {
		m, err := r.Read(p[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// headerAddressKey marks a request whose address came from a PROXY header.
type headerAddressKey struct{}

// WithHeaderAddress marks ctx as carrying an address established by a PROXY
// header on a listener that refuses connections without one.
func WithHeaderAddress(ctx context.Context) context.Context {
	return context.WithValue(ctx, headerAddressKey{}, true)
}

// AddressFromHeader reports whether this request's peer address was named by a
// PROXY header rather than read off the socket.
func AddressFromHeader(ctx context.Context) bool {
	v, _ := ctx.Value(headerAddressKey{}).(bool)
	return v
}
