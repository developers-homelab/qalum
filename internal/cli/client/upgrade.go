package client

// upgrade.go forwards a protocol upgrade -- in practice a WebSocket -- to the
// local application.
//
// `net/http`'s client cannot do this: it owns the connection and hands back a
// parsed response, and a 101 has no body to read. What is needed after the
// handshake is the socket itself, so this dials the upstream, writes the
// request by hand, reads the status line and headers, and then relays bytes in
// both directions until either end stops.
//
// The two directions map onto the wire protocol exactly as they are: body
// frames arriving for this stream are what the caller sent, and bytes read off
// the upstream become body frames going back.

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/developers-homelab/qalum/internal/cli/inspect"
	"github.com/developers-homelab/qalum/internal/cli/sockerr"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// isUpgradeRequest reports whether a forwarded request is asking to leave HTTP
// behind. Both halves are required, as RFC 9110 §7.8 says. The `upgrade` token
// may sit on any Connection line, not only the first.
func isUpgradeRequest(h http.Header) bool {
	if h.Get("Upgrade") == "" {
		return false
	}
	for _, connection := range h.Values("Connection") {
		for _, tok := range strings.Split(connection, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
				return true
			}
		}
	}
	return false
}

// handleUpgrade runs an upgrade against the local application.
//
// `body` is the caller's byte stream: before the handshake it is the request
// body (an upgrade has none), and after it, it is what the caller is saying.
func (t *Tunnel) handleUpgrade(ctx context.Context, req wire.Frame, body io.Reader) {
	base, ok := t.upstream()
	capture := t.inspect.Begin(inspect.Request{
		Method: req.Method, Path: req.Path, Query: req.Query,
		Remote: callerAddress(req.Header()), Target: base, Header: req.Header(),
	})
	fail := func(status int, err error) {
		_ = t.sendFrame(wire.Frame{T: wire.TypeResp, SID: req.SID, Status: status})
		_ = t.sendFrame(wire.Frame{T: wire.TypeBody, SID: req.SID, End: true})
		capture.Response(status, nil, nil)
		capture.Finish(failedOutcome(ctx, inspect.OutcomeUpstreamError), err.Error())
	}

	if !ok {
		t.answerUnavailable(req.SID)
		capture.Response(http.StatusServiceUnavailable, nil, nil)
		capture.Finish(inspect.OutcomeUnavailable, "the local service is not running")
		return
	}
	u, err := url.Parse(base)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	addr := u.Host
	if _, _, sperr := net.SplitHostPort(addr); sperr != nil {
		if u.Scheme == "https" {
			addr = net.JoinHostPort(addr, "443")
		} else {
			addr = net.JoinHostPort(addr, "80")
		}
	}

	var conn net.Conn
	conn, err = PinnedDial(t.addresses)(ctx, "tcp", addr)
	if err != nil && sockerr.Refused(err) {
		t.answerNotListening(req.SID, addr)
		capture.Response(http.StatusServiceUnavailable, nil, nil)
		capture.Finish(inspect.OutcomeUnavailable, err.Error())
		return
	}
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	t.serviceAnswered()
	if u.Scheme == "https" {
		// CD-001: the upstream certificate is not verified unless the
		// connection asked for it.
		name := t.sni
		if name == "" {
			name, _, _ = net.SplitHostPort(addr)
		}
		tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: !t.tlsVerify, ServerName: name})
		if herr := tc.HandshakeContext(ctx); herr != nil {
			_ = conn.Close()
			fail(http.StatusBadGateway, herr)
			return
		}
		conn = tc
	}
	defer conn.Close()

	if werr := writeUpgradeRequest(conn, req); werr != nil {
		fail(http.StatusBadGateway, werr)
		return
	}

	br := bufio.NewReader(conn)
	resp, rerr := http.ReadResponse(br, nil)
	if rerr != nil {
		fail(http.StatusBadGateway, rerr)
		return
	}
	h := rewriteHeaders(resp.Header, t.publicHost)
	capture.Response(resp.StatusCode, resp.Header, h)
	_ = t.sendFrame(wire.Frame{T: wire.TypeResp, SID: req.SID, Status: resp.StatusCode, H: h})

	if resp.StatusCode != http.StatusSwitchingProtocols {
		// The application refused to upgrade. That is an ordinary response and
		// the body belongs to the caller.
		buf := make([]byte, wire.MaxBodyChunk)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 {
				capture.ResponseData(buf[:n])
				if aerr := t.acquire(ctx, req.SID, n); aerr != nil {
					_ = t.sendFrame(wire.Frame{T: wire.TypeErr, SID: req.SID})
					capture.Finish(failedOutcome(ctx, inspect.OutcomeAborted), "response body: "+aerr.Error())
					return
				}
				_ = t.sendFrame(wire.Frame{
					T: wire.TypeBody, SID: req.SID, Data: buf[:n],
				})
			}
			if err != nil {
				_ = t.sendFrame(wire.Frame{T: wire.TypeBody, SID: req.SID, End: true})
				capture.Finish(inspect.OutcomeOK, "")
				return
			}
		}
	}

	capture.Upgraded(resp.Header.Get("Upgrade"), strings.Join(resp.Header.Values("Sec-WebSocket-Extensions"), ","))
	defer capture.Finish(inspect.OutcomeUpgraded, "")

	var once sync.Once
	done := make(chan struct{})
	stop := func() { once.Do(func() { close(done) }) }

	go func() {
		defer stop()
		// Application → caller. Read from the buffered reader, not the socket:
		// reading the response headers necessarily read ahead, and the first
		// frames of the conversation may already be sitting in that buffer.
		buf := make([]byte, wire.MaxBodyChunk)
		for {
			n, err := br.Read(buf)
			if n > 0 {
				capture.ServerBytes(buf[:n])
				// CD-125: within the window the server has left this session.
				if t.acquire(ctx, req.SID, n) != nil {
					return
				}
				if serr := t.sendFrame(wire.Frame{
					T: wire.TypeBody, SID: req.SID, Data: buf[:n],
				}); serr != nil {
					return
				}
			}
			if err != nil {
				_ = t.sendFrame(wire.Frame{T: wire.TypeBody, SID: req.SID, End: true})
				return
			}
		}
	}()

	go func() {
		defer stop()
		// Caller → application.
		_, _ = io.Copy(conn, recordingReader{r: body, record: capture.ClientBytes})
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}
}

// recordingReader hands each piece it reads to record as well, for the
// inspector (CD-105). record must not block or keep p.
type recordingReader struct {
	r      io.Reader
	record func(p []byte)
}

func (r recordingReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.record(p[:n])
	}
	return n, err
}

// writeUpgradeRequest writes the request line and headers onto the raw socket.
func writeUpgradeRequest(w io.Writer, req wire.Frame) error {
	path := req.Path
	if path == "" {
		path = "/"
	}
	if req.Query != "" {
		path += "?" + req.Query
	}
	var b strings.Builder
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\n", method, path)
	h := req.Header()
	// Host first and separately: it is a request-line concern rather than an
	// ordinary header, and HH-003 puts the public authority in it.
	host := h.Get("Host")
	if host == "" {
		host = "localhost"
	}
	fmt.Fprintf(&b, "Host: %s\r\n", host)
	names := make([]string, 0, len(h))
	for k := range h {
		if k != "Host" {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		// One line per value, as the caller sent them: two
		// Sec-WebSocket-Protocol lines are two offers.
		for _, v := range h[k] {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	b.WriteString("\r\n")
	_, err := io.WriteString(w, b.String())
	return err
}
