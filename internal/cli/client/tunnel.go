// Package client is the client-side tunnel: it dials the Control Channel on
// the server, authenticates with a QALUM credential, requests a prefix,
// then loops: for each req frame the server sends it forwards to the local
// upstream (127.0.0.1:port) and returns resp/body frames. It implements the
// client end of the minimal v0.1 wire (see pkg/protocol, the only package
// CD-071 lets both binaries import) and
// the --service-* options of the CLI design (CD-001..CD-003).
package client

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
	"github.com/developers-homelab/qalum/internal/cli/sockerr"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// Client-side sentinel errors. Prefix-refusal maps to the terminal `failed`
// state (CLI-003/CD-021); a protocol error is generic.
var (
	errPrefixRefused = errors.New("client: prefix refused by server")
	// ErrNoSubstitute is the prefix refusal of a server that said it makes no
	// substitute (HM-011): the request accepted one, so --random has no
	// effect there. It wraps the plain refusal, which it still is. Exported
	// so the daemon can tell `ps` without matching an error string.
	ErrNoSubstitute = fmt.Errorf("%w; this server does not assign substitute names", errPrefixRefused)
	errProtocol     = errors.New("client: protocol error from server")
	// ErrClosedByOwner is returned when the server closed this tunnel because
	// a human closed it from the console (CN-054). It is terminal: the
	// credential is still valid, but reconnecting would undo the action
	// somebody deliberately took. Exported so the connect command can classify
	// it rather than pattern-matching on an error string.
	ErrClosedByOwner = errors.New("client: tunnel closed from the console")
	// ErrRevoked is the credential-level equivalent (ID-035). Also terminal,
	// and for the stronger reason: the credential will never work again.
	ErrRevoked = errors.New("client: credential revoked")
	// ErrServerUnavailable is a 503 on the upgrade: the server could not
	// reach something it needs -- the cache holding login state, most often
	// (ID-081). Nothing was said about the credential; trying again later is
	// the right response.
	ErrServerUnavailable = errors.New("client: the server is temporarily unavailable")
	// ErrChallengeStale is a 409 `challenge_expired` on the upgrade: the
	// nonce this attempt signed is not one the server still holds -- it
	// expired, or the server restarted and forgot it. The next attempt fetches
	// a fresh one.
	ErrChallengeStale = errors.New("client: the challenge expired before the upgrade")
	// ErrProtocolMismatch is a server speaking another wire protocol
	// (protocol.ProtocolVersion): this CLI and the server are different
	// qalum releases across a protocol change. Terminal, because no retry
	// makes them agree; one of the two has to be upgraded.
	ErrProtocolMismatch = errors.New("client: the server speaks another wire protocol")
)

// upgradeError names what a refused upgrade response means when the status
// says, so the caller decides by sentinel rather than by the text of the
// WebSocket library's error. Anything else is returned as it was.
func upgradeError(resp *http.Response, err error) error {
	if resp == nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusServiceUnavailable:
		return fmt.Errorf("%w: %v", ErrServerUnavailable, err)
	case http.StatusConflict:
		return fmt.Errorf("%w: %v", ErrChallengeStale, err)
	}
	return err
}

// classifyClose turns a WebSocket close into the sentinel it means. The reason
// text is the protocol vocabulary in pkg/protocol, so the two ends cannot
// disagree about what a close meant.
func classifyClose(err error) error {
	if err == nil {
		return nil
	}
	var ce websocket.CloseError
	if !errors.As(err, &ce) {
		return err
	}
	switch ce.Reason {
	case wire.CloseReasonClosedByOwner:
		return ErrClosedByOwner
	case wire.CloseReasonRevoked:
		return ErrRevoked
	}
	if wire.IsProtocolMismatch(ce.Reason) {
		// The reason is the server's sentence naming both versions; keep it.
		return fmt.Errorf("%w (%s)", ErrProtocolMismatch, ce.Reason)
	}
	return err
}

// readFrameClient reads one frame from the Control Channel: JSON text, or a
// binary body message on protocol 3 (CD-124). Helper mirroring the server's
// readFrame but defined here so the client has no dependency on
// internal/server.
func readFrameClient(ctx context.Context, conn *websocket.Conn) (wire.Frame, error) {
	typ, r, err := conn.Reader(ctx)
	if err != nil {
		return wire.Frame{}, err
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return wire.Frame{}, err
	}
	return wire.Unmarshal(typ == websocket.MessageBinary, b)
}

// Upstream describes the local target to forward to.
type Upstream struct {
	// Host is what the tunnel forwards to. Empty is 127.0.0.1 (CD-024).
	//
	// A non-loopback address is allowed: a jump host exposing another machine
	// on the internal network is a legitimate use, and a client that refused
	// it would be worked around rather than heeded. What the client owes the
	// user is to say what is being exposed (CD-025, CD-027).
	Host      string
	Port      int
	Protocol  string // http|https
	SNI       string // TLS server name (localhost by default)
	TLSVerify bool
	// Addresses, when set, are the only addresses the tunnel may connect to:
	// a remotely opened tunnel is held to what its owner approved (RM-055).
	Addresses []string
}

// ConnectOptions builds a tunnel.
type ConnectOptions struct {
	ServerURL string // wss://control.host/connect
	// Token is an API key (AUTH-004). Empty when the machine authenticates
	// with a device key instead.
	Token string
	// DeviceKey signs a challenge the server issued, so that the credential
	// itself never crosses the wire (AUTH-002, AUTH-030). It takes precedence
	// over Token: a machine that has been through `login` has one, and it is
	// the better of the two.
	DeviceKey *DeviceKeyAuth
	Upstream  Upstream
	// Moving, when set, is where requests go instead of Upstream's host and
	// port, read per request (CD-098). Upstream still gives the protocol,
	// SNI and certificate checking.
	Moving          *MovingUpstream
	RequestedPrefix string
	AcceptRandom    bool
	Logger          *slog.Logger
	// OnEstablished reports the allocation once the server has answered.
	// Without it the caller learns nothing: DialAndRun blocks until the tunnel
	// ends, so the allocated prefix and public URL reached the user only as a
	// log line on stderr and never appeared in --json output at all (CD-008,
	// CD-034).
	OnEstablished func(Established)
	// OnRequest fires once per forwarded request. The daemon counts them for
	// the `ps` REQS column (§6.1); the foreground path leaves it nil.
	OnRequest func()
	// Inspect, when set, is where exchanges are recorded (CD-100). It is
	// asked per request, so turning inspection on or off takes effect on a
	// running tunnel.
	Inspect *inspect.Store
}

// Established is what the server decided: the prefix it actually allocated and
// the public authority the tunnel is reachable at. HM-009/CD-008 require both
// the requested and the allocated prefix to be visible wherever either is, so
// a substitution can never pass unnoticed.
type Established struct {
	Requested  string
	Allocated  string
	PublicHost string
	ServerURL  string
}

// Tunnel is an open client tunnel. It publishes the allocated prefix via
// AllocPrefix once the connect handshake completes.
type Tunnel struct {
	conn      *websocket.Conn
	allocated string
	// version is the wire protocol the server chose (CD-123).
	version int
	logger  *slog.Logger
	// upstream is where each request goes, read per request: a moving
	// upstream (CD-098) changes under an open tunnel, and false means it is
	// paused and nothing is to be reached.
	upstream  func() (string, bool)
	tlsVerify bool
	sni       string
	// addresses pins the upstream connections (RM-055); empty pins nothing.
	addresses []string
	// notListening is set while the local service refuses connections, so
	// the log says so once per outage rather than once per request.
	notListening atomic.Bool

	// publicHost is the authority this tunnel is reachable at, used by the
	// CD-003 rewrite. It is per-tunnel and not a package global: the daemon
	// holds several tunnels in one process, and a shared global would make
	// each new tunnel silently retarget every older one's redirects.
	publicHost string

	// onRequest counts forwarded requests for the `ps` REQS column (§6.1).
	onRequest func()

	// inspect records exchanges when the tunnel has inspection on (CD-100);
	// nil, or a store that is off, records nothing.
	inspect *inspect.Store

	// writeMu serialises frame writes. handleReq runs concurrently with the
	// read loop (it has to: the request body arrives as later frames), so
	// several sessions can be writing back at once.
	writeMu sync.Mutex

	// bodies holds the request-body pipe for each in-flight session, keyed by
	// stream id, until the server sends its End frame.
	bodiesMu sync.Mutex
	bodies   map[string]*requestBody

	// cancels ends each in-flight session's request to the application, for
	// the server's cancel frame. Registered on the read loop when the req
	// frame arrives, so a cancel can never come before it.
	cancelsMu sync.Mutex
	cancels   map[string]context.CancelFunc

	// flow is per-session flow control, on when the server chose protocol 3
	// or later (CD-125); windows holds each session's send window.
	flow      bool
	windowsMu sync.Mutex
	windows   map[string]*sendWindow
}

// requestBody is the pipe one session's upstream request body is fed through.
type requestBody struct {
	pw *io.PipeWriter
	// answered is set once the application's response has started; aborted,
	// when the server then reports that the body broke off. The pipe is
	// failed when the exchange ends instead of at once (abortRequestBody).
	answered, aborted bool
	// q feeds the body to the application off the read loop, on protocol 3
	// (flow.go); nil on protocol 2, where each frame is written as it comes.
	q *bodyQueue
}

// DialAndRun dials the Control Channel, authenticates, and enters the forward
// loop. It blocks until ctx is done or the channel closes. It returns the
// allocated prefix via onAlloc once known.
func DialAndRun(ctx context.Context, opts ConnectOptions) error {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	// Normalise to a ws/wss URL ending in /connect. ServerURL may be:
	//   - a bare authority          -> wss://authority/connect (public TLS)
	//   - http(s)://authority[/path]-> ws(s)://authority/path/connect if path
	//                                    lacks a trailing slash; appended if
	//                                    not already present.
	wsURL := strings.TrimSpace(opts.ServerURL)
	if wsURL == "" {
		return fmt.Errorf("client: empty server URL")
	}
	if i := strings.Index(wsURL, "://"); i < 0 {
		// tls 默认用 wss;显式公开部署才以此形式传入,故 publicTLS 為默认。
		wsURL = "wss://" + wsURL
	}
	wsURL = strings.Replace(wsURL, "http://", "ws://", 1)
	wsURL = strings.Replace(wsURL, "https://", "wss://", 1)
	if !strings.Contains(wsURL, "/connect") {
		wsURL = strings.TrimSuffix(wsURL, "/") + "/connect"
	}

	header, err := opts.authHeader(ctx, wire.Audience(wsURL))
	if err != nil {
		opts.Logger.Info("control channel authentication failed", "error", err)
		return err
	}
	d := &websocket.DialOptions{HTTPHeader: header}
	c, resp, err := websocket.Dial(ctx, wsURL, d)
	if err != nil {
		opts.Logger.Info("control channel dial failed", "error", err)
		return upgradeError(resp, err)
	}
	defer c.CloseNow()
	// Both ends must agree, or the smaller one closes the channel on a frame
	// the larger one considered legitimate (wire.MaxFrameBytes).
	c.SetReadLimit(wire.MaxFrameBytes)
	fixed := upstreamBase(opts.Upstream)
	target := func() (string, bool) { return fixed, true }
	if opts.Moving != nil {
		target = opts.Moving.Current
	}
	t := &Tunnel{conn: c, logger: opts.Logger,
		upstream:  target,
		tlsVerify: opts.Upstream.TLSVerify,
		sni:       opts.Upstream.SNI,
		addresses: opts.Upstream.Addresses,
		onRequest: opts.OnRequest,
		inspect:   opts.Inspect,
	}
	// SEC-005: warn when the upstream SNI or host points to a cloud metadata
	// endpoint or link-local address. The client forwards to whatever the
	// user configured; SSRF protection is the client's responsibility (SEC-005).
	if isSensitiveUpstream(opts.Upstream.SNI) {
		t.logger.Warn("SEC-005: upstream SNI points to a cloud metadata endpoint or link-local address; forwarding may expose sensitive infrastructure")
	}
	// C3 prefix-request handshake: send a `register` frame carrying the
	// requested prefix + client's random-acceptance flag, then await the
	// server's `alloc` frame which reports the ALLOCATED prefix (HM-009).
	// The wire-loop on the server (channel_wire_loop.go) does the actual
	// allocation and attaches the channel to the data plane.
	mode := "ephemeral"
	if opts.RequestedPrefix == "" && opts.AcceptRandom {
		mode = "ephemeral"
	}
	reg := wire.Frame{
		T:            wire.TypeRegister,
		Prefix:       opts.RequestedPrefix,
		Mode:         mode,
		AcceptRandom: opts.AcceptRandom,
		// The range this build speaks (CD-123): a server from before
		// negotiation reads Proto alone, which is the oldest version here.
		Proto:    wire.MinProtocolVersion,
		ProtoMax: wire.MaxProtocolVersion,
	}
	if err := t.sendFrame(reg); err != nil {
		return err
	}
	// Wait for alloc (server-side Allocate result).
	alloc, err := readFrameClient(ctx, t.conn)
	if err != nil {
		// A server speaking another protocol closes here, before allocating.
		return classifyClose(err)
	}
	if alloc.T == wire.TypeErr {
		// Uniform refusal (HM-013). Don't elaborate — CD-017. The one thing
		// added is what the server itself stated: that it makes no substitute
		// (HM-011), a setting of the server rather than a fact about the prefix.
		opts.Logger.Info("prefix refused by server", "reason", alloc.Reason)
		if alloc.NoSubstitute {
			return ErrNoSubstitute
		}
		return errPrefixRefused
	}
	if alloc.T != wire.TypeAlloc {
		opts.Logger.Info("expected alloc frame", "got", alloc.T)
		return errProtocol
	}
	// The server says which version it chose (CD-123); a server from before
	// negotiation says the one version it speaks. One outside this build's
	// range -- protocol 1, from a server older than the field -- cannot be
	// spoken here: going on would bring the tunnel up and then break it on
	// the first request, every time.
	peer := wire.PeerProtocol(alloc.Proto)
	if peer < wire.MinProtocolVersion || peer > wire.MaxProtocolVersion {
		opts.Logger.Info("server speaks another wire protocol",
			"server_protocol", peer, "client_protocol_min", wire.MinProtocolVersion,
			"client_protocol_max", wire.MaxProtocolVersion)
		_ = c.Close(websocket.StatusPolicyViolation, wire.CloseReasonProtocolMismatch)
		upgrade := "the server"
		if peer > wire.MaxProtocolVersion {
			upgrade = "this CLI"
		}
		return fmt.Errorf("%w (server %d, this CLI %d-%d); upgrade %s",
			ErrProtocolMismatch, peer, wire.MinProtocolVersion, wire.MaxProtocolVersion, upgrade)
	}
	t.version = peer
	t.flow = peer >= wire.ProtocolFlowControl
	t.allocated = alloc.Allocated
	// CD-003: the rewrite target. Set once, before the serve loop starts, so
	// the concurrent session handlers only ever read it.
	t.publicHost = alloc.PublicHost
	opts.Logger.Info("tunnel established",
		"requested", opts.RequestedPrefix, "allocated", alloc.Allocated,
		"server", wsURL, "protocol", t.version)
	if opts.OnEstablished != nil {
		opts.OnEstablished(Established{
			Requested:  opts.RequestedPrefix,
			Allocated:  alloc.Allocated,
			PublicHost: alloc.PublicHost,
			ServerURL:  wsURL,
		})
	}

	for {
		if err := t.serveOne(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// A close carrying a reason the protocol defines is a decision,
			// not a fault: report it as itself so the caller can tell a
			// deliberate stop from a dropped connection (CN-054, ID-035).
			err = classifyClose(err)
			opts.Logger.Info("forward loop ended", "error", err)
			c.Close(websocket.StatusNormalClosure, "bye")
			return err
		}
	}
}

// upstreamBase builds the local target URL. CD-002: connect to 127.0.0.1, not
// localhost, to avoid IPv6 resolution ambiguity. SNI is sent for TLS.
func upstreamBase(u Upstream) string {
	return UpstreamBase(u)
}

// UpstreamBase is the application's base URL for u, as the forwarder builds
// it: what a replay goes to as well (CD-106).
func UpstreamBase(u Upstream) string {
	proto := u.Protocol
	if proto == "" {
		proto = "http"
	}
	host := strings.TrimSpace(u.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	// An IPv6 literal needs brackets in a URL, and a bare one produces an
	// address the URL parser reads as a host with a port.
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return proto + "://" + host + ":" + itoa(u.Port)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	b := [8]byte{}
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

var _ = net.Dial
var _ = tls.Config{}
var _ = time.Second
var _ io.Reader = (*io.PipeReader)(nil)

// isSensitiveUpstream reports whether the upstream SNI/host points to a cloud
// metadata endpoint (169.254.169.254) or a link-local address (169.254.0.0/16,
// fe80::/10). SEC-005: the client should warn when forwarding to these.
func isSensitiveUpstream(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	// Accept the forms a user can type: bare address, bracketed IPv6, or
	// either with a port.
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")

	ip := net.ParseIP(h)
	if ip == nil {
		return false // a name, not an address; resolution is the OS's business
	}
	// fe80::/10 spans fe80 through febf and 169.254.0.0/16 covers the cloud
	// metadata endpoint at 169.254.169.254. Enumerating prefixes by string
	// leaves most of the IPv6 range unwarned, so test the address itself.
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

// isLoopbackHost reports whether a Set-Cookie Domain names the client's own
// machine, which is the only Domain CD-003 makes the client's to strip.
func isLoopbackHost(h string) bool {
	h = strings.ToLower(strings.TrimSpace(h))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// serveOne reads one frame from the Control Channel, handles it, and replies.
// The server sends a req frame followed by zero or more body frames carrying
// the public request body (LIM-002), terminated by one with End set. The body
// frames arrive after the req frame, so handleReq runs in its own goroutine:
// blocking the read loop on the upstream round trip would mean the body
// frames are never read and the request deadlocks with an empty body.
func (t *Tunnel) serveOne(ctx context.Context) error {
	f, err := readFrameClient(ctx, t.conn)
	if err != nil {
		return err
	}
	switch f.T {
	case wire.TypeReq:
		t.openWindow(f.SID)
		body := t.openRequestBody(f)
		go t.handleReq(t.startSession(ctx, f.SID), f, body)
	case wire.TypeBody:
		t.feedRequestBody(f)
	case wire.TypeErr:
		if f.Reason == wire.ReasonCancel {
			t.cancelSession(f.SID)
		} else {
			t.abortRequestBody(f.SID)
		}
	case wire.TypeWindow:
		t.credit(f.SID, f.Window)
	default:
		// Ignore other frame kinds at this layer (resp frames are
		// client→server; the server does not send them).
	}
	return nil
}

// openRequestBody returns the reader to use as the upstream request body, and
// registers the matching writer so later body frames for this session can be
// streamed into it. A request that cannot carry a body gets a nil reader:
// attaching a pipe there would leave the upstream round trip blocked on a body
// the server is never going to send.
func (t *Tunnel) openRequestBody(req wire.Frame) io.Reader {
	if !requestCanHaveBody(req) {
		return nil
	}
	pr, pw := io.Pipe()
	rb := &requestBody{pw: pw}
	if t.flow {
		rb.q = newBodyQueue()
		go t.feedBody(req.SID, rb)
	}
	t.bodiesMu.Lock()
	if t.bodies == nil {
		t.bodies = map[string]*requestBody{}
	}
	t.bodies[req.SID] = rb
	t.bodiesMu.Unlock()
	return pr
}

// feedRequestBody streams one server→client body frame into the upstream
// request, closing the pipe when the server marks the end of the body.
func (t *Tunnel) feedRequestBody(f wire.Frame) {
	t.bodiesMu.Lock()
	rb := t.bodies[f.SID]
	if f.End {
		delete(t.bodies, f.SID)
	}
	t.bodiesMu.Unlock()
	if rb == nil {
		return // no body expected for this session, or it is already closed
	}
	if rb.q != nil {
		// Protocol 3: queued for the session's own feeder, so a slow
		// application holds up its own upload and nothing else (CD-125).
		if !rb.q.push(f.Data, f.End) {
			t.bodiesMu.Lock()
			delete(t.bodies, f.SID)
			t.bodiesMu.Unlock()
			rb.closeBody(io.ErrUnexpectedEOF)
		}
		return
	}
	if len(f.Data) > 0 {
		_, _ = rb.pw.Write(f.Data)
	}
	if f.End {
		_ = rb.pw.Close()
	}
}

// discardRequestBody releases a session's pipe when the round trip ends before
// the body was fully consumed, so a client that stops reading does not leave
// the feeding side blocked on a write forever. A body the server reported as
// broken off is failed rather than ended.
func (t *Tunnel) discardRequestBody(sid string) {
	t.bodiesMu.Lock()
	rb := t.bodies[sid]
	delete(t.bodies, sid)
	t.bodiesMu.Unlock()
	switch {
	case rb == nil:
	case rb.aborted:
		rb.closeBody(io.ErrUnexpectedEOF)
	default:
		rb.closeBody(nil)
	}
}

// markAnswered records that the application's response to a session has
// started.
func (t *Tunnel) markAnswered(sid string) {
	t.bodiesMu.Lock()
	if rb := t.bodies[sid]; rb != nil {
		rb.answered = true
	}
	t.bodiesMu.Unlock()
}

// abortRequestBody fails a session's upstream request body. The server sends
// an err frame when the public caller's body broke off or ran past the
// configured limit (LIM-001); the local application has to see the upload
// fail, not a shorter body that ended cleanly -- and not wait for the rest.
//
// Once the application has started answering, that waits for the exchange to
// end: net/http fails a request body by closing the connection, which would
// cut off the answer the caller is already receiving. Measured, a 4 MiB answer
// reached the caller as 1.1 MiB that ended cleanly.
func (t *Tunnel) abortRequestBody(sid string) {
	t.bodiesMu.Lock()
	defer t.bodiesMu.Unlock()
	rb := t.bodies[sid]
	switch {
	case rb == nil:
	case rb.answered:
		rb.aborted = true // failed by discardRequestBody
	default:
		delete(t.bodies, sid)
		rb.closeBody(io.ErrUnexpectedEOF)
	}
}

// startSession returns the context a session's request to the application
// runs under, cancelled by the server's cancel frame or when the session ends.
func (t *Tunnel) startSession(ctx context.Context, sid string) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	t.cancelsMu.Lock()
	if t.cancels == nil {
		t.cancels = map[string]context.CancelFunc{}
	}
	t.cancels[sid] = cancel
	t.cancelsMu.Unlock()
	return ctx
}

// cancelSession stops a session the server is no longer serving -- the
// response cut off at its limit, given up on, its caller gone -- instead of
// reading the application's whole answer to send it to be dropped.
func (t *Tunnel) cancelSession(sid string) {
	t.cancelsMu.Lock()
	cancel := t.cancels[sid]
	delete(t.cancels, sid)
	t.cancelsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// requestCanHaveBody reports whether the server will stream a body for this
// request. Anything with an explicit length or chunked encoding has one; so do
// the methods that conventionally carry one, since the server does not always
// send a length.
func requestCanHaveBody(req wire.Frame) bool {
	h := req.Header()
	// An upgrade always gets one. The handshake is a GET with no
	// Content-Length, so the usual rules say "no body" -- but after the 101
	// the caller's side of the conversation arrives as body frames, and
	// without a reader there is nothing to relay them into.
	if isUpgradeRequest(h) {
		return true
	}
	if v := h.Get("Content-Length"); v != "" && v != "0" {
		return true
	}
	for _, v := range h.Values("Transfer-Encoding") {
		if strings.Contains(strings.ToLower(v), "chunked") {
			return true
		}
	}
	switch strings.ToUpper(req.Method) {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return true
	}
	return false
}

// handleReq forwards a single req frame to the local upstream and streams the
// response back to the server. CD-003: rewrite upstream response headers that
// leak the local origin before forwarding.
func (t *Tunnel) handleReq(ctx context.Context, req wire.Frame, body io.Reader) {
	defer t.cancelSession(req.SID) // releases the session's context
	defer t.discardRequestBody(req.SID)
	defer t.closeWindow(req.SID)
	if t.onRequest != nil {
		// Counted on arrival rather than on success, because §6.1's REQS
		// column answers "is anything reaching this tunnel", which a run of
		// 502s answers just as well as a run of 200s.
		t.onRequest()
	}

	// An upgrade is not a request/response pair, and net/http's client cannot
	// carry one: it owns the connection and returns a parsed response, while
	// what is needed after a 101 is the socket. EP-001.b, and the scope table
	// that says QALUM tunnels HTTP and WebSocket.
	reqHeader := req.Header()
	if isUpgradeRequest(reqHeader) {
		t.handleUpgrade(ctx, req, body)
		return
	}

	base, ok := t.upstream()
	capture := t.inspect.Begin(inspect.Request{
		Method: req.Method, Path: req.Path, Query: req.Query,
		Remote: callerAddress(reqHeader), Target: base, Header: reqHeader,
	})
	if !ok {
		t.answerUnavailable(req.SID)
		capture.Response(http.StatusServiceUnavailable, nil, nil)
		capture.Finish(inspect.OutcomeUnavailable, "the local service is not running")
		return
	}
	hr, err := NewUpstreamRequest(ctx, base, req.Method, req.Path, req.Query, reqHeader, capture.TeeRequest(body))
	if err != nil {
		t.answerBadGateway(req.SID)
		capture.Finish(inspect.OutcomeUpstreamError, err.Error())
		return
	}
	resp, err := UpstreamClient(base, t.tlsVerify, t.sni, t.addresses).Do(hr)
	if err != nil && sockerr.Refused(err) {
		t.answerNotListening(req.SID, hr.URL.Host)
		capture.Response(http.StatusServiceUnavailable, nil, nil)
		capture.Finish(inspect.OutcomeUnavailable, err.Error())
		return
	}
	if err != nil {
		t.answerBadGateway(req.SID)
		capture.Response(http.StatusBadGateway, nil, nil)
		capture.Finish(failedOutcome(ctx, inspect.OutcomeUpstreamError), err.Error())
		return
	}
	defer resp.Body.Close()
	t.serviceAnswered()
	t.markAnswered(req.SID)
	h := rewriteHeaders(resp.Header, t.publicHost)
	capture.Response(resp.StatusCode, resp.Header, h)
	_ = t.sendFrame(wire.Frame{T: wire.TypeResp, SID: req.SID, Status: resp.StatusCode, H: h})
	buf := make([]byte, wire.MaxBodyChunk)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			capture.ResponseData(buf[:n])
			// CD-125: within the window the server has left this session.
			if aerr := t.acquire(ctx, req.SID, n); aerr != nil {
				_ = t.sendFrame(wire.Frame{T: wire.TypeErr, SID: req.SID})
				capture.Finish(failedOutcome(ctx, inspect.OutcomeAborted), "response body: "+aerr.Error())
				return
			}
			_ = t.sendFrame(wire.Frame{T: wire.TypeBody, SID: req.SID, Data: buf[:n]})
		}
		if err == io.EOF {
			_ = t.sendFrame(wire.Frame{T: wire.TypeBody, SID: req.SID, End: true})
			capture.Finish(inspect.OutcomeOK, "")
			return
		}
		if err != nil {
			// The response broke off -- the application declared more than it
			// sent, or its connection failed. An End would let the server
			// finish the caller's response normally, passing the part it got
			// off as the whole answer (ERR-006).
			_ = t.sendFrame(wire.Frame{T: wire.TypeErr, SID: req.SID})
			capture.Finish(failedOutcome(ctx, inspect.OutcomeAborted), "response body: "+err.Error())
			return
		}
	}
}

// answerBadGateway tells the caller the application could not be reached.
func (t *Tunnel) answerBadGateway(sid string) {
	_ = t.sendFrame(wire.Frame{T: wire.TypeResp, SID: sid, Status: http.StatusBadGateway})
	_ = t.sendFrame(wire.Frame{T: wire.TypeBody, SID: sid, End: true})
}

// failedOutcome is how a request that failed under ctx ended: cancelled when
// the server stopped serving it (its caller left, or a limit was reached),
// otherwise what the caller says.
func failedOutcome(ctx context.Context, otherwise inspect.Outcome) inspect.Outcome {
	if ctx.Err() != nil {
		return inspect.OutcomeCancelled
	}
	return otherwise
}

// callerAddress is the address the server saw the request come from: the
// last entry of X-Forwarded-For, the hop the server appends itself (HH-002).
// Everything before it was written by the caller, and the first entry in
// particular is whatever the caller chose to put there.
func callerAddress(h http.Header) string {
	vs := h.Values("X-Forwarded-For")
	if len(vs) == 0 {
		return ""
	}
	v := vs[len(vs)-1]
	if i := strings.LastIndexByte(v, ','); i >= 0 {
		v = v[i+1:]
	}
	return strings.TrimSpace(v)
}

// NewUpstreamRequest builds the request to the application at base: the
// caller's method, path, query and every header value, with the public
// authority as Host (HH-003). The forwarder and a replay (CD-106) build it
// the same way, so a replay reaches the application as the original did.
func NewUpstreamRequest(ctx context.Context, base, method, path, query string, header http.Header, body io.Reader) (*http.Request, error) {
	u := base + path
	if query != "" {
		u += "?" + query
	}
	hr, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	for k, vs := range header {
		// HH-003: the server forwards the public authority as Host. Setting it
		// as a header would send it as an ordinary one and leave the upstream
		// seeing the loopback authority instead.
		if k == "Host" {
			hr.Host = header.Get("Host")
			continue
		}
		// Every value, in order: the caller's second Cookie or Accept line
		// is as much its request as the first.
		hr.Header[k] = vs
	}
	// A body handed over as a stream has a length net/http cannot see, and
	// without one it is sent chunked -- which an application that does not
	// read chunked request bodies receives as no body at all. The caller's
	// declared length is the length; a body that falls short of it fails the
	// request, as it would have reaching the application directly.
	if body != nil && hr.ContentLength <= 0 {
		if n, err := strconv.ParseInt(header.Get("Content-Length"), 10, 64); err == nil && n >= 0 &&
			len(header.Values("Transfer-Encoding")) == 0 {
			hr.ContentLength = n
			if n == 0 {
				hr.Body = http.NoBody
			}
		}
	}
	return hr, nil
}

// UpstreamClient is the HTTP client requests to the application at base go
// through. addresses, when set, pins every connection to them (RM-055).
func UpstreamClient(base string, tlsVerify bool, sni string, addresses []string) *http.Client {
	// A proxy forwards the response it was given. Following a redirect here
	// would resolve the application's Location against the client's own
	// machine and hand the caller the redirect target's body instead of the
	// 3xx, so CD-003 would have nothing left to rewrite.
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	insecure := !tlsVerify && strings.HasPrefix(base, "https")
	if insecure || len(addresses) > 0 {
		tr := &http.Transport{DialContext: PinnedDial(addresses)}
		if insecure {
			// CD-001: don't verify the upstream cert unless --service-tls-verify.
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true, ServerName: sni}
		}
		client.Transport = tr
	}
	return client
}

func (t *Tunnel) sendFrame(f wire.Frame) error {
	// Sessions are served concurrently, so a frame has to be written whole
	// before the next one starts or two responses interleave on the wire.
	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	// The register frame goes out before the server has chosen a version,
	// as JSON like every frame of a version below 3 (CD-124).
	isBinary, b, err := wire.Marshal(f, t.version)
	if err != nil {
		return err
	}
	typ := websocket.MessageText
	if isBinary {
		typ = websocket.MessageBinary
	}
	w, err := t.conn.Writer(context.Background(), typ)
	if err != nil {
		return err
	}
	_, _ = w.Write(b)
	return w.Close()
}

// rewriteHeaders copies an upstream response's header block into the shape a
// resp frame carries, with CD-003 applied to each value on its own. Every
// value goes: an application that sets a session cookie and a CSRF cookie
// sends two Set-Cookie lines, and the second is not a detail to be dropped.
// Nothing is split on commas, which a cookie's Expires date contains.
func rewriteHeaders(src http.Header, publicHost string) map[string][]string {
	out := make(map[string][]string, len(src))
	for k, vs := range src {
		if len(vs) == 0 {
			continue
		}
		rewritten := make([]string, len(vs))
		for i, v := range vs {
			rewritten[i] = rewriteHeader(k, v, publicHost)
		}
		out[k] = rewritten
	}
	return out
}

// rewriteHeader implements CD-003 for Location/Refresh/Set-Cookie on one
// header value. The public host is passed in rather than read from a global so
// each tunnel rewrites to its own authority.
func rewriteHeader(key, val, publicHost string) string {
	k := strings.ToLower(key)
	switch {
	case k == "location":
		return rewriteLocalURL(val, publicHost)
	case k == "refresh":
		// Refresh: <seconds>;url=<url>
		parts := strings.SplitN(val, ";url=", 2)
		if len(parts) == 2 {
			return parts[0] + ";url=" + rewriteLocalURL(parts[1], publicHost)
		}
	case k == "set-cookie":
		return rewriteSetCookie(val)
	}
	return val
}

// rewriteLocalURL replaces http(s)://localhost[:port] and 127.0.0.1[:port]
// with the public scheme/host and a relative path. publicHost comes from the
// server's alloc frame (HH-003) and is empty only before the handshake, in
// which case the URL is reduced to a relative path rather than pointed at a
// host we cannot name.
func rewriteLocalURL(s, publicHost string) string {
	for _, prefix := range []string{"http://localhost", "https://localhost", "http://127.0.0.1", "https://127.0.0.1"} {
		if strings.HasPrefix(s, prefix) {
			rest := s[len(prefix):]
			// strip optional :port
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				rest = rest[i:]
			} else {
				rest = "/"
			}
			if publicHost != "" {
				return "https://" + publicHost + rest
			}
			return rest
		}
	}
	return s
}

func rewriteSetCookie(s string) string {
	// CD-003: drop Domain= attributes naming localhost/127.0.0.1.
	parts := strings.Split(s, ";")
	var keep []string
	for _, p := range parts {
		t := strings.TrimSpace(p)
		lk := strings.ToLower(t)
		if strings.HasPrefix(lk, "domain=") {
			// RFC 6265 attribute names are case-insensitive and real servers
			// emit every variant, so trim by length rather than by literal.
			// A leading dot is the pre-6265 form and names the same host.
			d := strings.TrimPrefix(strings.TrimSpace(t[len("domain="):]), ".")
			if isLoopbackHost(d) {
				continue
			}
		}
		keep = append(keep, p)
	}
	return strings.Join(keep, ";")
}

// DeviceKeyAuth is what a machine needs to answer the server's challenge
// (AUTH-030). The private key stays here; what goes on the wire is a
// signature over a nonce the server issued and will spend on use.
type DeviceKeyAuth struct {
	KeyID      string
	PrivateKey ed25519.PrivateKey
	// Challenge fetches a fresh nonce from the server. It is a function
	// rather than a value because the nonce is per connection: a reconnect
	// needs a new one, and reusing the old one is exactly what the server
	// refuses.
	Challenge func(ctx context.Context, keyID string) ([]byte, error)
}

// authHeader builds the upgrade request's credentials (AUTH-001). A device key
// and an API key are the two, and there is no third.
//
// A device key signs for audience, the server this client is dialling, so the
// response cannot be relayed to any other.
func (o ConnectOptions) authHeader(ctx context.Context, audience string) (http.Header, error) {
	if o.DeviceKey != nil {
		if o.DeviceKey.Challenge == nil {
			return nil, fmt.Errorf("client: device key authentication needs a challenge source")
		}
		nonce, err := o.DeviceKey.Challenge(ctx, o.DeviceKey.KeyID)
		if err != nil {
			return nil, fmt.Errorf("client: could not get a challenge: %w", err)
		}
		sig := ed25519.Sign(o.DeviceKey.PrivateKey, wire.ChallengeMessage(audience, o.DeviceKey.KeyID, nonce))
		return http.Header{
			wire.HeaderDeviceKeyID: {o.DeviceKey.KeyID},
			wire.HeaderChallenge:   {base64.RawURLEncoding.EncodeToString(nonce)},
			wire.HeaderSignature:   {base64.RawURLEncoding.EncodeToString(sig)},
		}, nil
	}
	if o.Token == "" {
		return nil, fmt.Errorf("client: no credential; run qalum login, or set QALUM_HOST and QALUM_TOKEN")
	}
	return http.Header{"Authorization": {"Bearer " + o.Token}}, nil
}
