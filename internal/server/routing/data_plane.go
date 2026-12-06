package routing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/logging"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/ratelimit"
	"github.com/developers-homelab/qalum/internal/server/routing/wire"
	"github.com/developers-homelab/qalum/internal/server/trust"
)

// DataPlane serves public HTTP requests by multiplexing them over the
// matching tunnel's wire.Mux down to the client, which forwards to the local
// upstream. It implements the S2 data plane: request forwarding with stream
// multiplexing, bidirectional body streaming without full buffering, and the
// 502 vs 503 distinction (ERR-002). WebSocket-in-tunnel and detailed edge
// cases land via the same stream abstraction.
//
// NOTE: this minimal wire is a v0.1 internal decision (see wire.go) because
// the edge-proxy spec defers the tunnel wire protocol. Revisit when a
// wire-protocol document lands.
type DataPlane struct {
	Resolver     *Resolver
	Prefixes     *PrefixAllocator
	MuxFor       func(prefix string) wireMux // live mux for the tunnel owning prefix
	Logger       *slog.Logger
	RespHeaderTO time.Duration // LIM-004, 30s default
	// RequestBodyIdleTO is how long the caller may go without sending any of
	// its request body before the request is given up on; 60s default.
	// LIM-004's timer starts once the body is in, so it cannot bound a caller
	// that stops halfway, and behind a proxy with its read timeout switched
	// off nothing else did.
	RequestBodyIdleTO time.Duration
	// MaxResponseBody bounds a tunnelled application's response body
	// (LIM-001). Zero means unbounded.
	MaxResponseBody uint64
	// MaxRequestBody bounds the request body a public caller may push through
	// a tunnel (LIM-001). Zero means unbounded.
	//
	// The far end of this one is not the tunnelled application's problem to
	// solve: it is somebody's laptop. The configured value was declared and
	// read by nothing, so a 40MiB body against a 32MiB limit arrived at the
	// local service whole.
	MaxRequestBody uint64
	// Limits, when set, is read on every request in place of the four
	// fields above: an administrator changes them while the server runs
	// (DESIGN.qalum-settings.md).
	Limits func() Limits
	// UnknownPrefixLimit throttles requests for hostnames that resolve to no
	// tunnel (SEC-004). Prefixes are the only guessable part of a Tunnel Host,
	// and an unthrottled 404 is a free oracle for enumerating them -- forty
	// consecutive probes against the deployed server were all answered at full
	// speed, because the limiter package had no caller anywhere.
	// Nil disables throttling.
	UnknownPrefixLimit *ratelimit.Limiter
	// ClientKey derives the rate-limit key from the request. TP-014: only
	// metadata from a trusted hop may influence it, so this comes from the
	// trust resolver rather than a raw header. Nil falls back to the peer.
	ClientKey func(*http.Request) string
}

// rateKey returns the key this request is throttled under.
func (d *DataPlane) rateKey(r *http.Request) string {
	if d.ClientKey != nil {
		return d.ClientKey(r)
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// wireMux is the minimal interface DataPlane needs from a live channel's mux.
type wireMux interface {
	OpenStream(ctx context.Context, sid string) (*wire.Stream, error)
	Send(f wire.Frame) error
}

// ServeTunnel is the http.Handler for routes that matched a tunnel (MatchTunnel).
// It decides 404 (no such prefix at all — HM-007, handled upstream), 503
// (prefix in grace/no client — HM-017), or forwards via the channel.
func (d *DataPlane) ServeTunnel(prefix string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The public listener has already established the correlation id for
		// this request, propagating a trusted traceparent where there was one
		// (OBS-004). Minting a second here would report a different id to the
		// caller than the one in the access log.
		ctx := r.Context()
		if logging.CorrelationFrom(ctx) == "" {
			ctx = logging.WithCorrelation(ctx, logging.NewCorrelationID())
			r = r.WithContext(ctx)
		}
		w.Header().Set("X-Qalum-Request-Id", logging.CorrelationFrom(ctx))

		live, exists := d.Prefixes.Serveable(prefix)
		if !exists {
			// SEC-004: throttle before answering, so the 404 cannot be used to
			// walk the prefix space at line rate. The refusal stays uniform
			// (HM-013): a caller cannot tell a throttled unknown prefix from a
			// throttled anything else.
			if !d.UnknownPrefixLimit.Allow(d.rateKey(r)) {
				srverrors.WriteWithRetry(w, r, http.StatusTooManyRequests,
					srverrors.CodeRateLimited, "too many requests", "1")
				return
			}
			// HM-007: no such prefix. 404, never fall through.
			srverrors.Write(w, r, http.StatusNotFound, srverrors.CodeNotFound,
				"no tunnel for this host")
			return
		}
		if !live {
			// HM-017: prefix exists but client disconnected; in grace period.
			// Return 503 with Retry-After, NOT 404. The hint is the grace
			// window itself (HM-015): a longer value tells the caller to wait
			// past the point the tunnel would have returned, a shorter one
			// invites a retry storm against a prefix that is still down.
			srverrors.WriteWithRetry(w, r, http.StatusServiceUnavailable,
				srverrors.CodeTunnelDown, "client disconnected, retry shortly",
				d.retryAfter())
			return
		}
		mux := d.MuxFor(prefix)
		if mux == nil {
			// Live per registry but no mux attached: treat as 502 (client
			// present but forwarding path broken), per ERR-002.
			srverrors.Write(w, r, http.StatusBadGateway, srverrors.CodeBadGateway,
				"tunnel has no forwarding channel")
			return
		}
		d.forward(ctx, mux, w, r)
	})
}

// drainBeforeRefusing reads and discards enough of an oversized request that
// the caller can finish writing and read the refusal.
//
// The bound is what keeps this from undoing the limit: past it the connection
// is closed with bytes still in flight, and the caller gets a reset rather
// than a document. That is the right trade for a body far over the ceiling --
// reading a 40MiB upload to be polite about a 32MiB limit would spend exactly
// what the limit exists to save.
func drainBeforeRefusing(r *http.Request) {
	// A fixed budget, deliberately not derived from the limit: the drain is
	// about letting the caller read the answer, not about the ceiling. Scaling
	// it to the limit gets this backwards -- a 4KB limit would drain 4KB of a
	// 64KB upload and reset anyway, so the smaller the limit, the less likely
	// the caller ever sees why it was refused.
	const budget = 1 << 20
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, budget))
}

// forward opens a stream, writes the request, and copies the response back.
func (d *DataPlane) forward(ctx context.Context, mux wireMux, w http.ResponseWriter, r *http.Request) {
	// LIM-001: refuse an oversized body before opening a stream for it. A
	// declared length is checked up front so the caller gets the 413 the ERR
	// table names instead of a truncated forward; an undeclared (chunked) body
	// is capped as it streams, below.
	if d.limits().MaxRequestBody > 0 && r.ContentLength > 0 && uint64(r.ContentLength) > d.limits().MaxRequestBody {
		// Answering while the caller is still uploading leaves unread bytes in
		// the receive buffer, and closing then sends a reset -- the caller sees
		// a dropped connection instead of the 413 the ERR table specifies.
		// Draining lets the response be delivered; the drain is bounded so a
		// large upload is still cut off rather than read to the end, which is
		// the whole point of the limit.
		d.refuseTooLarge(w, r)
		return
	}

	sid := newSID()
	stream, err := mux.OpenStream(ctx, sid)
	if err != nil {
		if errors.Is(err, ErrTooManyStreams) {
			// LIM-003. 429 and not 503: the tunnel is up and the caller
			// should come back, which is a different instruction from "this
			// tunnel is down". Retry-After makes the wait explicit rather
			// than leaving every client to invent its own.
			srverrors.WriteWithRetry(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited,
				"this tunnel has too many requests in flight", "1")
			return
		}
		// ERR-004: err carries the internal listener address; it belongs in
		// the log, never in the document handed to the caller.
		d.logf(ctx, "open stream", err)
		srverrors.Write(w, r, http.StatusBadGateway, srverrors.CodeBadGateway, "")
		return
	}
	// The slot is held for the whole exchange, not only the request half: a
	// response still streaming is a stream still in flight.
	defer releaseStream(mux, sid)
	// An exchange this handler stops serving before its response is complete
	// -- given up on, refused, cut off at the limit, its caller gone -- is
	// cancelled on the client too. Without it the client pulled the
	// application's whole answer through the tunnel to be dropped here:
	// measured, all of a 4 MiB answer against a 1 MiB limit.
	completed := false
	defer func() {
		if !completed {
			_ = mux.Send(wire.Frame{T: wire.TypeErr, SID: sid, Reason: wire.ReasonCancel})
		}
	}()
	// Send the req frame. Hop-by-hop, Connection-named and X-Qalum-* headers
	// are stripped, and the forwarded metadata (HH-003) is added, before the
	// request reaches the tunnelled application.
	hdr := filterForwardHeaders(r)
	// HH-004's own exception: the hop-by-hop headers stay on an upgrade,
	// because for an upgrade they are the message rather than transport
	// bookkeeping. Stripping them left the application reading a plain GET.
	upgrading := isUpgrade(r)
	if upgrading {
		upgradeHeaders(r, hdr)
	}
	if err := mux.Send(wire.Frame{
		T:      wire.TypeReq,
		SID:    sid,
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  r.URL.RawQuery,
		H:      wire.HeaderFields(hdr),
	}); err != nil {
		d.logf(ctx, "send request frame", err)
		srverrors.Write(w, r, http.StatusBadGateway, srverrors.CodeBadGateway, "")
		return
	}
	// Stream request body (no buffering — LIM-002). Each chunk becomes a body
	// frame; EOF closes the stream on the client side.
	//
	// Not for an upgrade: after the handshake the caller's bytes arrive on the
	// hijacked connection, and reading r.Body as well would take them from the
	// pump that is supposed to relay them.
	//
	// bodySent receives once, when the pump stops: that is when the
	// application has all of the request it is going to get. The value is
	// errBodyTooLarge when the pump stopped at the limit, errBodyIdle when the
	// caller stopped sending, nil otherwise.
	bodySent := make(chan error, 1)
	if !upgrading {
		readUntil := bodyDeadline(w, d.bodyIdle())
		defer readUntil.handlerDone()
		go func() {
			var stopped error
			defer func() { bodySent <- stopped }()
			buf := make([]byte, wire.MaxBodyChunk)
			var sent uint64
			for {
				readUntil.extend()
				n, err := r.Body.Read(buf)
				if err != nil {
					// net/http reads the connection again once the body is
					// done, to notice the caller leaving; with this deadline
					// still set that read would time out and cancel the
					// request as if the caller had gone.
					readUntil.clear()
				}
				if n > 0 {
					// LIM-001, the chunked case: no Content-Length to check up
					// front, so the ceiling is enforced as it streams. The
					// response may already be on its way by now, so this ends the
					// stream abnormally (ERR-006) rather than appending an error
					// document to a body the caller is already reading. If it
					// is not, forward answers the 413 itself.
					if max := d.limits().MaxRequestBody; max > 0 && sent+uint64(n) > max {
						d.logf(ctx, "request body exceeded the configured limit", nil)
						_ = mux.Send(wire.Frame{T: wire.TypeErr, SID: sid})
						stopped = errBodyTooLarge
						return
					}
					sent += uint64(n)
					// CD-125: within the client's window. Waiting here holds up
					// this request only; an error means the exchange is over --
					// answered, or its caller gone -- and the rest of the body
					// has nowhere to go.
					if stream.Acquire(ctx, n) != nil {
						return
					}
					_ = mux.Send(wire.Frame{T: wire.TypeBody, SID: sid, Data: buf[:n]})
				}
				if err == io.EOF {
					_ = mux.Send(wire.Frame{T: wire.TypeBody, SID: sid, End: true})
					return
				}
				if err != nil {
					// The body broke off: the caller went away mid-upload
					// (io.ErrUnexpectedEOF), stopped sending, or it could not be
					// read. An End says the body is whole, and would hand the
					// application a shorter body that looks complete; err fails it.
					if errors.Is(err, os.ErrDeadlineExceeded) {
						stopped = errBodyIdle
					}
					_ = mux.Send(wire.Frame{T: wire.TypeErr, SID: sid})
					return
				}
			}
		}()
	} else {
		bodySent <- nil
	}

	// Wait for the response headers with a bounded timeout (LIM-004). Must be
	// shorter than the edge proxy's own upstream timeout so QALUM's error
	// document reaches the caller, not a generic proxy page.
	to := d.limits().RespHeaderTO
	if to == 0 {
		to = 30 * time.Second
	}
	resp, err := awaitResponse(stream, bodySent, to)
	if errors.Is(err, errBodyTooLarge) {
		// The body ran past the limit before the application answered, so
		// nothing has gone to the caller yet: ERR-001's 413, as for a
		// declared length.
		d.refuseTooLarge(w, r)
		return
	}
	if errors.Is(err, errBodyIdle) {
		// The caller stopped sending before the application answered. The
		// read that failed holds nothing any more, so a caller connected
		// directly gets this answer. Behind Traefik it does not -- measured,
		// the proxy is itself stuck reading that caller's body -- but either
		// way the stream slot comes back and the application's request ends.
		w.Header().Set("Connection", "close")
		srverrors.Write(w, r, http.StatusRequestTimeout, srverrors.CodeRequestTimeout,
			"request body not received in time")
		return
	}
	if err != nil {
		// ERR-001: response headers not received before timeout → 504.
		srverrors.Write(w, r, http.StatusGatewayTimeout, srverrors.CodeGatewayTimeout,
			"upstream did not send headers in time")
		return
	}
	// An upgrade that the application accepted stops being a request and
	// becomes two byte streams; the ordinary path below would write a
	// response and hand the connection back to net/http.
	if upgrading && d.serveUpgrade(ctx, w, r, mux, stream, sid, resp) {
		// Either side closing ends an upgrade, and the relay has already
		// told the client so; it is complete as far as a cancel goes.
		completed = true
		return
	}
	// Copy resp headers and stream the body.
	for k, vs := range callerHeader(resp, r.Host) {
		w.Header()[k] = vs
	}
	w.WriteHeader(resp.Status)
	// Stream response body (LIM-002: no full buffering). LIM-001 bounds
	// it: the tunnelled application is not trusted to be well behaved, and
	// an unbounded response ties up the connection indefinitely.
	//
	// The status line is already sent by this point, so a response that runs
	// past the limit or breaks off cannot get an error document. ERR-006
	// ends it abnormally instead, which net/http does for a handler that
	// panics with http.ErrAbortHandler. Returning normally ended a chunked
	// response cleanly, and the caller took the part it got for the whole
	// answer. A caller that went away needs neither.
	_, err = copyFlushing(w, stream.Body(), d.limits().MaxResponseBody, d.bodyIdle())
	completed = err == nil
	if errors.Is(err, errResponseTooLarge) {
		d.logf(ctx, "response body exceeded the configured limit", nil)
		panic(http.ErrAbortHandler)
	}
	if errors.Is(err, errCallerStalled) {
		// LIM-003: sustained backpressure fails this stream, not the
		// channel. The status line is sent, so like a broken body it ends
		// abnormally rather than cleanly at the point it stopped.
		d.logf(ctx, "the caller stopped reading the response", nil)
		panic(http.ErrAbortHandler)
	}
	if errors.Is(err, errResponseBroken) {
		panic(http.ErrAbortHandler)
	}
}

// Why awaitResponse returned without a response.
var (
	errNoResponseHeaders = errors.New("response headers not received before the timeout")
	errBodyTooLarge      = errors.New("request body exceeds the configured limit")
	errBodyIdle          = errors.New("request body not received in time")
	errCallerStalled     = errors.New("the caller took nothing of the response for the body idle timeout")
)

// readDeadline keeps a read deadline on the caller's connection while the body
// is being read: each read has idle to deliver something.
//
// It lives on the connection, so it may only be touched while the handler is
// running -- net/http forbids a ResponseController after ServeHTTP returns,
// and by then the connection may be reading its next request. The pump can
// outlive the handler (an application that answered before the body was in),
// so every change happens under a lock that handlerDone takes too.
type readDeadline struct {
	rc   *http.ResponseController
	idle time.Duration
	mu   sync.Mutex
	done bool
}

// bodyIdle is RequestBodyIdleTO, or its 60s default.
func (d *DataPlane) bodyIdle() time.Duration {
	if idle := d.limits().RequestBodyIdleTO; idle > 0 {
		return idle
	}
	return 60 * time.Second
}

// Limits are the data plane's LIM-001/LIM-004 bounds.
type Limits struct {
	MaxRequestBody, MaxResponseBody uint64
	RespHeaderTO, RequestBodyIdleTO time.Duration
}

// limits is Limits(), or the fields when it is not set.
func (d *DataPlane) limits() Limits {
	if d.Limits != nil {
		return d.Limits()
	}
	return Limits{MaxRequestBody: d.MaxRequestBody, MaxResponseBody: d.MaxResponseBody,
		RespHeaderTO: d.RespHeaderTO, RequestBodyIdleTO: d.RequestBodyIdleTO}
}

func bodyDeadline(w http.ResponseWriter, idle time.Duration) *readDeadline {
	return &readDeadline{rc: http.NewResponseController(w), idle: idle}
}

func (d *readDeadline) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.done {
		// ErrNotSupported means a writer with no connection under it; the
		// body is then read without a limit, as it always was.
		_ = d.rc.SetReadDeadline(t)
	}
}

func (d *readDeadline) extend()      { d.set(time.Now().Add(d.idle)) }
func (d *readDeadline) clear()       { d.set(time.Time{}) }
func (d *readDeadline) handlerDone() { d.mu.Lock(); d.done = true; d.mu.Unlock() }

// awaitResponse waits for the tunnelled application's response headers. It
// fails with errNoResponseHeaders when the LIM-004 timeout runs out first, and
// with the pump's errBodyTooLarge when the body was cut off at the limit before
// the application answered.
//
// The clock starts when the body pump stops, not when the request arrived. LIM-004
// times the application, and an application that reads the whole body before
// answering cannot answer before the caller has finished uploading it: counting
// the upload made every upload longer than the timeout a 504, whatever the
// application did. This is also how Go's Transport.ResponseHeaderTimeout counts
// -- from after the request, body included, has been written -- which is what
// an edge proxy built on it (Traefik's responseHeaderTimeout) measures, so the
// two timeouts LIM-004 compares start together.
//
// A response arriving before the body is sent is taken as it comes: an
// application may answer without reading the body, and holding that answer
// for the rest of the upload would be a delay of QALUM's own making.
//
// A caller that stops sending mid-body is therefore not timed here, and its
// stream stays open until the read ends -- the edge proxy's read timeout or a
// closed connection. Timing it only gave the stream slot back sooner: the 504
// could not reach that caller anyway, because net/http writes response
// headers only after taking the request body's lock, which the stalled Read
// is holding.
func awaitResponse(stream *wire.Stream, bodySent <-chan error, to time.Duration) (wire.Frame, error) {
	select {
	case resp := <-stream.Resp():
		return resp, nil
	case err := <-bodySent:
		if err != nil {
			return wire.Frame{}, err
		}
	}
	timer := time.NewTimer(to)
	defer timer.Stop()
	select {
	case resp := <-stream.Resp():
		return resp, nil
	case <-timer.C:
		return wire.Frame{}, errNoResponseHeaders
	}
}

// refuseTooLarge answers ERR-001's 413 for a request body over the limit
// (LIM-001), after draining enough of it that the caller can read the answer.
//
// The drain gets the same allowance as the rest of the body (bodyIdle). It had
// none: a caller that stalled kept the handler waiting for as long as it
// stayed connected, which behind a proxy with no read timeout is forever.
func (d *DataPlane) refuseTooLarge(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(d.bodyIdle()))
	drainBeforeRefusing(r)
	w.Header().Set("Connection", "close")
	srverrors.Write(w, r, http.StatusRequestEntityTooLarge, srverrors.CodeTooLarge,
		"request body exceeds the configured limit")
}

// Why copyFlushing stopped before the end of the response.
var (
	errResponseTooLarge = errors.New("response body exceeds the configured limit")
	errResponseBroken   = errors.New("response body broke off")
)

// copyFlushing streams src to dst, flushing after every chunk, and writes at
// most limit bytes (0: no limit). It fails with errResponseTooLarge when src
// holds more than that, with errResponseBroken when src fails, and with the
// writer's own error when the caller goes away.
//
// A plain io.Copy is not enough for EP-004. net/http buffers small writes and
// releases them when the handler returns, so a tunnelled event stream whose
// events are under the buffer size arrives in one batch at the end -- measured
// at 1.5s for five events the upstream emitted 300ms apart. Anything large
// enough to overflow the buffer streamed correctly, which is why the behaviour
// looked fine under a test that only checked the events were present.
//
// idle bounds each write (LIM-003): with flow control a caller that stops
// reading holds its stream up rather than being cut off by a full queue, and
// one that never reads again would hold it for good. A write that makes no
// progress for idle fails the stream with errCallerStalled.
func copyFlushing(dst http.ResponseWriter, src io.Reader, limit uint64, idle time.Duration) (int64, error) {
	// ResponseController rather than a direct type assertion: the server wraps
	// the writer for access logging, and an assertion sees the wrapper, not the
	// Flusher underneath it.
	rc := http.NewResponseController(dst)
	if idle > 0 {
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	}
	buf := make([]byte, wire.MaxBodyChunk)
	var total int64
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if limit > 0 && uint64(total)+uint64(n) > limit {
				return total, errResponseTooLarge
			}
			if idle > 0 {
				_ = rc.SetWriteDeadline(time.Now().Add(idle))
			}
			written, werr := dst.Write(buf[:n])
			total += int64(written)
			if werr != nil {
				if errors.Is(werr, os.ErrDeadlineExceeded) {
					return total, errCallerStalled
				}
				return total, werr
			}
			// ErrNotSupported means this writer cannot stream; the copy is
			// still correct, just buffered, so it is not worth failing over.
			_ = rc.Flush()
		}
		if rerr != nil {
			if rerr == io.EOF {
				return total, nil
			}
			return total, fmt.Errorf("%w: %v", errResponseBroken, rerr)
		}
	}
}

// retryAfter renders the Retry-After hint for a prefix in grace (HM-015): the
// grace window itself, rounded up to a whole second and never below one.
func (d *DataPlane) retryAfter() string {
	grace := 60 * time.Second
	if d.Prefixes != nil {
		if g := d.Prefixes.GracePeriod(); g > 0 {
			grace = g
		}
	}
	secs := int((grace + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return strconv.Itoa(secs)
}

// logf records an internal failure that is deliberately not disclosed to the
// caller (ERR-004). The correlation ID ties the generic error document the
// caller sees back to this line.
func (d *DataPlane) logf(ctx context.Context, what string, err error) {
	if d.Logger == nil {
		return
	}
	d.Logger.Error("data plane failure",
		"what", what,
		"error", err,
		"request_id", logging.CorrelationFrom(ctx),
	)
}

// hopByHop is the RFC 9110 §7.6.1 set that a proxy must not forward (HH-004).
var hopByHop = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
}

// filterForwardHeaders builds the header set the tunnelled application sees.
// It removes hop-by-hop headers and everything named in Connection (HH-004),
// drops QALUM-reserved headers so the caller cannot forge our own
// signalling (HH-001), and adds the forwarded metadata the application needs
// to reconstruct the public request (HH-003).
//
// Every value of a repeated header goes through, in the order it arrived: a
// second Cookie or Accept line is as much the caller's request as the first.
func filterForwardHeaders(r *http.Request) http.Header {
	// HH-004: "plus any header named in Connection". Forwarding a
	// connection-scoped header would promote it to an end-to-end one.
	named := map[string]bool{}
	for _, v := range r.Header.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if tok = strings.TrimSpace(tok); tok != "" {
				named[http.CanonicalHeaderKey(tok)] = true
			}
		}
	}

	out := http.Header{}
	for k, vs := range r.Header {
		lk := http.CanonicalHeaderKey(k)
		if hopByHop[lk] || named[lk] {
			continue
		}
		if strings.HasPrefix(lk, "X-Qalum-") {
			continue // HH-001: reserved for QALUM's own signalling
		}
		for _, v := range vs {
			out.Add(lk, v)
		}
	}

	// HH-003: the effective authority, the scheme the caller actually used,
	// and the client hop. Without Host the application cannot build absolute
	// URLs and CD-003 has no public host to rewrite local ones to.
	if r.Host != "" {
		out.Set("Host", r.Host)
	}
	out.Set("X-Forwarded-Host", r.Host)
	out.Set("X-Forwarded-Proto", forwardedProto(r))
	if hop := clientHop(r); hop != "" {
		// Append rather than replace: the app must still be able to see the
		// originating address behind any upstream proxy hops. A chain that
		// arrived as several lines is one list (RFC 9110 §5.3 combines a
		// repeated list field that way), and the later lines are the hops nearest to us --
		// the ones an application trusts -- so they are joined, not dropped.
		chain := hop
		if prior := out.Values("X-Forwarded-For"); len(prior) > 0 {
			chain = strings.Join(prior, ", ") + ", " + hop
		}
		out.Set("X-Forwarded-For", chain)
	}
	return out
}

// forwardedProto reports the scheme of the public request. A TLS-terminating
// edge proxy tells us via X-Forwarded-Proto; a direct TLS listener does not.
func forwardedProto(r *http.Request) string {
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		// Only the first hop's value is meaningful; later ones are ours.
		if i := strings.IndexByte(p, ','); i >= 0 {
			p = p[:i]
		}
		return strings.TrimSpace(p)
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// clientHop returns the address of the peer this server accepted the request
// from — the hop this server appends to the forwarded chain.
func clientHop(r *http.Request) string {
	if r.RemoteAddr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// callerHeader is the header block a caller receives for a tunnelled
// application's response, with what the application may not decide taken out.
//
// Every value of a repeated header is the application's: two cookies are two
// Set-Cookie lines, two CSP lines are two policies the browser enforces, and
// keeping only the first logged people out and loosened their security
// policy.
//
// Both the ordinary path and an upgrade's 101 go through here. The 101 used
// not to: it was written before these filters ran, so an application could
// set X-Qalum-* headers and parent-domain cookies on a WebSocket handshake.
func callerHeader(resp wire.Frame, requestHost string) http.Header {
	rh := resp.Header()
	// HH-002 (S3): strip X-Qalum-* from the tunnelled app's response;
	// the tunnelled app is untrusted and cannot set QALUM signalling.
	trust.StripResponseReserved(rh)
	// SEC-003 (H1): strip Set-Cookie Domain= attributes that widen scope
	// beyond the individual Tunnel Host. Sibling tunnels share a registrable
	// domain; without PSL listing, Domain=tunnel.example.com leaks cookies
	// across tunnels. This interim stripping runs regardless of PSL status.
	stripWideningCookieDomain(rh, requestHost)
	return rh
}

// stripWideningCookieDomain removes Domain= attributes from Set-Cookie headers
// that widen scope beyond the individual Tunnel Host (SEC-003). Sibling tunnels
// under *.tunnel.example.com share a registrable domain; a cookie with
// Domain=tunnel.example.com is readable by every sibling. This stripping is
// interim defence-in-depth until the Tunnel Domain is listed in the PSL.
//
// Each Set-Cookie value is one cookie and is judged on its own; the header is
// never split on commas, which a cookie's Expires date contains.
func stripWideningCookieDomain(h http.Header, requestHost string) {
	cookies := h.Values("Set-Cookie")
	if len(cookies) == 0 {
		return
	}
	out := make([]string, len(cookies))
	for i, val := range cookies {
		out[i] = stripDomainAttr(val, requestHost)
	}
	h["Set-Cookie"] = out
}

// stripDomainAttr removes the Domain= attribute from a Set-Cookie value if it
// widens scope beyond the individual host. A cookie with no Domain attribute is
// already host-scoped (RFC 6265 §5.2.3) and is left intact.
func stripDomainAttr(cookieVal, requestHost string) string {
	// Find Domain= (case-insensitive) in the cookie attributes.
	idx := strings.Index(strings.ToLower(cookieVal), "domain=")
	if idx < 0 {
		return cookieVal // no Domain attribute — already host-scoped
	}
	// Extract the domain value: everything from "domain=" to the next ";" or end.
	start := idx + 7 // len("domain=")
	end := strings.IndexByte(cookieVal[start:], ';')
	if end < 0 {
		end = len(cookieVal) - start
	}
	domainVal := strings.TrimSpace(cookieVal[start : start+end])
	domainVal = strings.TrimPrefix(domainVal, ".")

	// If the cookie Domain equals the request host itself, it's fine (scoped
	// to this exact tunnel host). If it's a parent domain (wider scope), strip it.
	if domainVal == requestHost || strings.EqualFold(domainVal, requestHost) {
		return cookieVal
	}

	// The Domain widens scope beyond the individual host — strip it.
	// Rebuild the cookie string, removing the "Domain=...; " segment.
	before := cookieVal[:idx]
	after := ""
	if start+end < len(cookieVal) {
		after = cookieVal[start+end:]
	}
	// The before-part ends with the separator before "Domain", and the
	// after-part starts with the separator after the Domain value.
	// Collapse "; ; " → "; ".
	before = strings.TrimRight(before, " \t;")
	after = strings.TrimLeft(after, "; \t")
	if before == "" {
		return strings.TrimSpace(after)
	}
	if after == "" {
		return strings.TrimSpace(before)
	}
	return before + "; " + after
}

// newSID returns a short unique stream id.
func newSID() string {
	return logging.NewCorrelationID()[:12]
}
