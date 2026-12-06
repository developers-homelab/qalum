package routing

// upgrade.go carries a protocol upgrade -- in practice a WebSocket -- through
// the tunnel.
//
// EP-001.b names it, the scope table says QALUM tunnels "HTTP and WebSocket
// only", and §19.7's acceptance list has a line for it. None of it worked: the
// forwarder stripped `Upgrade` as a hop-by-hop header (HH-004, whose own text
// says "except where performing a WebSocket upgrade") and then treated the
// exchange as an ordinary request, so the application on the other end saw a
// plain GET and answered 426, and the caller's handshake never completed.
//
// An upgrade is not a request/response pair. Once the application answers 101
// the connection stops being HTTP in both directions: what remains is two byte
// streams that have to be relayed until either end closes. The wire protocol
// already carries exactly that -- body frames are chunks in either direction --
// so the work here is to stop treating the exchange as finished when the
// headers arrive, and to keep the caller's connection open instead of letting
// net/http write a response and reclaim it.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
	"golang.org/x/net/http/httpguts"
)

// isUpgrade reports whether a request is asking to leave HTTP behind.
//
// Both conditions, as RFC 9110 §7.8 requires: `Connection` must list the
// `upgrade` token and `Upgrade` must name a protocol. A request carrying only
// one of them is not an upgrade, and treating it as one would hijack a
// connection the caller still expects an ordinary response on.
func isUpgrade(r *http.Request) bool {
	if r.Header.Get("Upgrade") == "" {
		return false
	}
	for _, v := range r.Header.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
				return true
			}
		}
	}
	return false
}

// upgradeHeaders adds back the two headers HH-004 removes, plus the
// WebSocket handshake headers that live under `Sec-`.
//
// HH-004 exists so a connection-scoped header does not become end-to-end. An
// upgrade is the case where the connection scope IS the subject: strip
// `Upgrade` and the application cannot know what is being asked of it, and
// strip `Sec-WebSocket-Key` and it cannot compute the accept token the
// caller will check.
//
// Every line of each goes back: a client may offer its subprotocols on two
// Sec-WebSocket-Protocol lines, and Connection may list `upgrade` on a line
// of its own after `keep-alive`.
func upgradeHeaders(r *http.Request, out http.Header) {
	for name, vs := range r.Header {
		lk := http.CanonicalHeaderKey(name)
		if lk == "Upgrade" || lk == "Connection" || strings.HasPrefix(lk, "Sec-Websocket-") {
			out[lk] = append([]string(nil), vs...)
		}
	}
}

// serveUpgrade runs an upgrade exchange to completion.
//
// It returns false when the response was not 101, leaving the caller to write
// it as an ordinary response: an application may legitimately refuse to
// upgrade, and a 426 or a 403 is its answer, not a failure of this path.
func (d *DataPlane) serveUpgrade(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	mux wireMux,
	stream *wire.Stream,
	sid string,
	resp wire.Frame,
) bool {
	if resp.Status != http.StatusSwitchingProtocols {
		return false
	}

	// Take the connection before writing anything. net/http will not let the
	// handler keep it otherwise: it writes its own terminator and reuses the
	// socket for the next request, which for an upgraded connection means
	// cutting the stream the caller is about to speak on.
	rc := http.NewResponseController(w)
	conn, buf, err := rc.Hijack()
	if err != nil {
		d.logf(ctx, "hijack for upgrade", err)
		// The response has not been written, so an ordinary error still works.
		return false
	}
	defer conn.Close()

	// The same headers as any other response: what the server set on w before
	// the hijack (the request id, OBS-004), then the application's answer
	// over it after the same filters (HH-002, SEC-003), since the application
	// is untrusted. The ordinary path composes w.Header() the same way.
	h := w.Header().Clone()
	for k, vs := range callerHeader(resp, r.Host) {
		h[k] = vs
	}
	if err := writeUpgradeResponse(buf, resp.Status, h); err != nil {
		d.logf(ctx, "write upgrade response", err)
		return true
	}

	// From here the connection is two byte streams. Either direction closing
	// ends the exchange: a WebSocket close frame is data as far as this layer
	// is concerned, and waiting for both sides would leave the connection open
	// after the peer has gone.
	var once sync.Once
	done := make(chan struct{})
	stop := func() { once.Do(func() { close(done) }) }

	go func() {
		defer stop()
		// Caller → application. The bytes the caller has already sent are in
		// the reader's buffer, which is why the pump reads from `buf` rather
		// than from the connection: bufio read ahead during the handshake, and
		// reading past it would drop the first frame.
		chunk := make([]byte, wire.MaxBodyChunk)
		for {
			n, rerr := buf.Read(chunk)
			if n > 0 {
				// CD-125: within the application side's window.
				if stream.Acquire(ctx, n) != nil {
					return
				}
				if serr := mux.Send(wire.Frame{
					T: wire.TypeBody, SID: sid, Data: chunk[:n],
				}); serr != nil {
					return
				}
			}
			if rerr != nil {
				_ = mux.Send(wire.Frame{T: wire.TypeBody, SID: sid, End: true})
				return
			}
		}
	}()

	go func() {
		defer stop()
		// Application → caller. A caller that takes nothing for the body
		// idle timeout ends the exchange (LIM-003): the stream would otherwise
		// wait on it, within its window, for good.
		_ = copyWithWriteIdle(conn, stream.Body(), d.bodyIdle())
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}
	return true
}

// copyWithWriteIdle copies src to conn, failing a write that makes no
// progress for idle.
func copyWithWriteIdle(conn net.Conn, src io.Reader, idle time.Duration) error {
	buf := make([]byte, wire.MaxBodyChunk)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if idle > 0 {
				_ = conn.SetWriteDeadline(time.Now().Add(idle))
			}
			if _, werr := conn.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return nil
			}
			return rerr
		}
	}
}

// headerNewlineToSpace is net/http's own replacer for header values.
var headerNewlineToSpace = strings.NewReplacer("\n", " ", "\r", " ")

// writeUpgradeResponse writes the 101 and its headers onto the raw connection.
//
// By hand, because the ResponseWriter is gone: hijacking is what keeps the
// connection, and the cost is that the status line -- and the header
// hygiene net/http's own writer applies -- are now this function's job. A
// name that is not a valid field name is dropped, and a line break inside a
// value becomes a space, as net/http does: the values come from the
// application, and one carrying "\r\n" would otherwise add header lines of
// its choosing after the filters above have run.
func writeUpgradeResponse(buf *bufio.ReadWriter, status int, h http.Header) error {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP/1.1 %d %s\r\n", status, http.StatusText(status))
	names := make([]string, 0, len(h))
	for k := range h {
		if httpguts.ValidHeaderFieldName(k) {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		// One line per value: a second cookie set on the handshake is a
		// second Set-Cookie line, as it would be on any other response.
		for _, v := range h[k] {
			v = textproto.TrimString(headerNewlineToSpace.Replace(v))
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	b.WriteString("\r\n")
	if _, err := buf.WriteString(b.String()); err != nil {
		return err
	}
	return buf.Flush()
}
