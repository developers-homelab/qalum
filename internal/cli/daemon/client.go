package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"syscall"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
)

// client.go is the Go client of the daemon API, which the CLI uses. Every
// request goes over the owner-only IPC; the URL's host is APIHost and is never
// resolved.

// Client talks to one daemon. It is safe for concurrent use; requests share
// connections where they can, and a stream holds one of its own.
type Client struct {
	socket  string
	version string
	hc      *http.Client
	tr      *http.Transport
}

// ErrLegacyDaemon means the daemon answering is from a release that spoke the
// line protocol (0.6.0 and earlier). Nothing is sent to it in that protocol:
// 0.8.0 removed the stop 0.7.0 kept for the upgrade, so `daemon stop` and
// `daemon restart` cannot end it either, and every command asks the user to
// end the process by hand.
var ErrLegacyDaemon = errors.New("daemon: the running daemon is from an older qalum and speaks a protocol this CLI no longer uses")

// ErrIncompatibleDaemon means the daemon answers the API but no version is
// spoken by both sides. VersionError says which way round.
var ErrIncompatibleDaemon = errors.New("daemon: no API version in common")

// VersionError is ErrIncompatibleDaemon with the two ranges.
type VersionError struct {
	DaemonMin, DaemonMax string
	ClientMin, ClientMax string
}

func (e *VersionError) Error() string {
	return fmt.Sprintf("the running daemon speaks API v%s to v%s and this CLI v%s to v%s; "+
		"run 'qalum daemon restart' to replace it with this qalum's daemon",
		e.DaemonMin, e.DaemonMax, e.ClientMin, e.ClientMax)
}

func (e *VersionError) Unwrap() error { return ErrIncompatibleDaemon }

// Connect reaches an existing daemon and never starts one: CD-015 forbids a
// read-only query from starting a daemon. It agrees on an API version before
// returning, so a daemon from another release is found here rather than in
// the middle of a command.
func Connect(ctx context.Context, socketPath string) (*Client, error) {
	conn, err := dialExisting(ctx, socketPath)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	v, err := ping(ctx, conn)
	if err != nil {
		return nil, err
	}
	return newClient(socketPath, v), nil
}

// ConnectOrSpawn reaches the daemon, starting one if none is running. Only
// commands that are an explicit instruction to run a daemon may call it
// (CD-015).
func ConnectOrSpawn(ctx context.Context, socketPath string) (*Client, error) {
	c, err := Connect(ctx, socketPath)
	if errors.Is(err, ErrDaemonBusy) {
		// One is there and has not answered yet. Starting another cannot
		// help -- it would find the socket taken and exit -- so this one gets
		// the time a new daemon would have had to come up.
		c, err = connectWhenAnswering(ctx, socketPath, busyWait)
	}
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, ErrNoDaemon) {
		return nil, err
	}
	if err := Spawn(ctx, socketPath); err != nil {
		return nil, err
	}
	return Connect(ctx, socketPath)
}

// Start makes sure a daemon is running for socketPath, starting one if none
// is, and reports whether it started one. It is what `qalum daemon start`
// does: an explicit instruction to run a daemon, so CD-015 allows it, and
// asking twice is not an error. A daemon from another release is reported,
// not replaced -- replacing it closes its tunnels, which is `daemon restart`.
func Start(ctx context.Context, socketPath string) (bool, error) {
	c, err := Connect(ctx, socketPath)
	if errors.Is(err, ErrDaemonBusy) {
		c, err = connectWhenAnswering(ctx, socketPath, busyWait)
	}
	if err == nil {
		_ = c.Close()
		return false, nil
	}
	if !errors.Is(err, ErrNoDaemon) {
		return false, err
	}
	if err := Spawn(ctx, socketPath); err != nil {
		return false, err
	}
	return true, nil
}

// busyWait is how long connect keeps dialling a daemon that holds the socket
// but has not answered. A variable so tests need not wait it out.
var busyWait = spawnReadyTimeout

// connectWhenAnswering dials until the daemon answers, it turns out to be
// gone, or wait runs out. Each busy dial already waits dialTimeout, so there
// is no sleep between them.
func connectWhenAnswering(ctx context.Context, socketPath string, wait time.Duration) (*Client, error) {
	deadline := time.Now().Add(wait)
	for {
		c, err := Connect(ctx, socketPath)
		if err == nil || !errors.Is(err, ErrDaemonBusy) || !time.Now().Before(deadline) {
			return c, err
		}
	}
}

// dialExisting dials the socket the way CD-011 requires.
func dialExisting(ctx context.Context, socketPath string) (net.Conn, error) {
	c, err := dialIPC(ctx, socketPath)
	if err == nil {
		return c, nil
	}
	// CD-011: a socket file with nothing behind it is what a crash or a reboot
	// leaves. Remove it and try once more -- neither should need manual
	// cleanup. Only ECONNREFUSED says nothing is behind it: a dial that runs
	// out of time, or EAGAIN from a full backlog on Linux, comes from a daemon
	// that is alive but busy, and unlinking its socket would orphan it with
	// every tunnel it holds. A pipe cannot go stale, so on Windows isStale is
	// always false and there is no second dial: go-winio already retries a
	// busy pipe until the dial's deadline.
	if isStale(socketPath, err) {
		removeStale(socketPath)
		if c2, err2 := dialIPC(ctx, socketPath); err2 == nil {
			return c2, nil
		}
	}
	if isNotRunning(err) {
		return nil, ErrNoDaemon
	}
	// The same busy daemon, on either platform, is ErrDaemonBusy.
	if isBusy(err) {
		return nil, busyError(socketPath, err)
	}
	return nil, fmt.Errorf("dial daemon at %s: %w", socketPath, err)
}

// pingTimeout bounds the first exchange with a daemon that accepted the
// connection. One that accepts and then says nothing is busy, not absent.
const pingTimeout = 5 * time.Second

// ping asks `GET /_ping` on a connection already open and chooses the API
// version. It reads the reply by hand rather than through an http.Client
// because the daemon on the other end may not speak HTTP at all: a daemon from
// 0.6.0 or earlier answers anything it cannot parse with one JSON line, and
// that first byte -- `{` where HTTP has `H` -- is how it is recognised.
//
// The request is written while the reply is read, not before it. A Windows
// pipe holds 64 bytes, and the old daemon answers as soon as the first 64 it
// reads fail to parse: its answer waits for this end to read, and a ping still
// writing its last bytes never would. Written first, the ping and the old
// daemon each waited for the other until the ping timed out, and the old
// daemon was reported busy instead of old.
func ping(ctx context.Context, conn net.Conn) (string, error) {
	deadline := time.Now().Add(pingTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	defer conn.SetDeadline(time.Time{})

	req, _ := http.NewRequest(http.MethodGet, "http://"+APIHost+"/_ping", nil)
	written := make(chan error, 1)
	go func() { written <- req.Write(conn) }()
	br := bufio.NewReader(conn)
	first, err := br.Peek(1)
	if err != nil {
		select {
		case werr := <-written:
			if werr != nil {
				return "", pingError(werr)
			}
		default:
		}
		return "", pingError(err)
	}
	if first[0] == '{' {
		return "", ErrLegacyDaemon
	}
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return "", pingError(err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("daemon: ping answered %s", resp.Status)
	}
	dmax, ok1 := parseAPIVersion(resp.Header.Get(HeaderAPIVersion))
	dmin, ok2 := parseAPIVersion(resp.Header.Get(HeaderMinAPIVersion))
	if !ok1 || !ok2 {
		return "", fmt.Errorf("daemon: ping did not say which API versions it speaks")
	}
	cmin, cmax := mustAPIVersion(MinAPIVersion), mustAPIVersion(APIVersion)
	v, ok := negotiate(cmin, cmax, dmin, dmax)
	if !ok {
		return "", &VersionError{DaemonMin: dmin.String(), DaemonMax: dmax.String(),
			ClientMin: cmin.String(), ClientMax: cmax.String()}
	}
	return v.String(), nil
}

// pingError classifies a ping that went wrong. A daemon that accepted and then
// ran out the clock is busy: it is there, holding whatever it holds.
func pingError(err error) error {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return fmt.Errorf("%w: %v", ErrDaemonBusy, err)
	}
	if isConnGone(err) {
		return ErrDaemonGone
	}
	return fmt.Errorf("daemon: ping: %w", err)
}

func newClient(socketPath, version string) *Client {
	tr := &http.Transport{
		// Proxy is deliberately unset: HTTP_PROXY must never redirect a
		// request meant for a local pipe.
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := dialIPC(ctx, socketPath)
			if err != nil && isNotRunning(err) {
				return nil, ErrNoDaemon
			}
			return c, err
		},
		DisableCompression: true,
		MaxIdleConns:       2,
		IdleConnTimeout:    30 * time.Second,
	}
	return &Client{socket: socketPath, version: version, hc: &http.Client{Transport: tr}, tr: tr}
}

// Close releases the client's idle connections.
func (c *Client) Close() error {
	c.tr.CloseIdleConnections()
	return nil
}

// APIVersion is the version this client and its daemon agreed on.
func (c *Client) APIVersion() string { return c.version }

// --- plumbing ------------------------------------------------------------------

func (c *Client) url(path string, q url.Values) string {
	u := "http://" + APIHost + "/v" + c.version + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

func (c *Client) send(ctx context.Context, method, path string, q url.Values, body any) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path, q), rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, transportError(err)
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		return nil, decodeAPIError(resp)
	}
	return resp, nil
}

// do sends a request and decodes a JSON answer into out (nil for none).
func (c *Client) do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	resp, err := c.send(ctx, method, path, q, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return transportError(err)
	}
	return nil
}

func decodeAPIError(resp *http.Response) error {
	e := &APIError{}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err := json.Unmarshal(b, e); err != nil || e.Message == "" {
		e.Message = fmt.Sprintf("daemon answered %s", resp.Status)
	}
	e.StatusCode = resp.StatusCode
	if e.ExitCode == 0 {
		e.ExitCode = exitcode.Unspecified
	}
	return e
}

// transportError turns a connection that ended under a request into
// ErrDaemonGone: the daemon went away mid-exchange, which is what a CLI has to
// tell its user, whatever the socket layer called it.
func transportError(err error) error {
	if errors.Is(err, ErrNoDaemon) {
		return ErrNoDaemon
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if isConnGone(err) {
		return fmt.Errorf("%w: %v", ErrDaemonGone, err)
	}
	return err
}

func isConnGone(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || isPipeGone(err)
}

// Stream reads one NDJSON stream. Next returns io.EOF when the daemon ends
// it, and ErrDaemonGone when the connection breaks first.
type Stream[T any] struct {
	body io.ReadCloser
	dec  *json.Decoder
}

func newStream[T any](resp *http.Response) *Stream[T] {
	return &Stream[T]{body: resp.Body, dec: json.NewDecoder(resp.Body)}
}

// Next reads the next line.
func (s *Stream[T]) Next() (T, error) {
	var v T
	if err := s.dec.Decode(&v); err != nil {
		if errors.Is(err, io.EOF) {
			return v, io.EOF
		}
		return v, transportError(err)
	}
	return v, nil
}

// Close ends the stream. For an attached tunnel, this is what closes it.
func (s *Stream[T]) Close() error { return s.body.Close() }

func escape(name string) string { return url.PathEscape(name) }

// --- the daemon ----------------------------------------------------------------

// Version answers `GET /version`.
func (c *Client) Version(ctx context.Context) (VersionInfo, error) {
	var v VersionInfo
	return v, c.do(ctx, http.MethodGet, "/version", nil, nil, &v)
}

// Info answers `GET /info`: what `daemon status` shows.
func (c *Client) Info(ctx context.Context) (Status, error) {
	var st Status
	return st, c.do(ctx, http.MethodGet, "/info", nil, nil, &st)
}

// Events follows what changes until the caller closes the stream. While it is
// open the daemon does not count down to its idle shutdown (CD-013).
func (c *Client) Events(ctx context.Context) (*Stream[Event], error) {
	resp, err := c.send(ctx, http.MethodGet, "/events", nil, nil)
	if err != nil {
		return nil, err
	}
	return newStream[Event](resp), nil
}

// Shutdown closes every tunnel and stops the daemon.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/shutdown", nil, nil, nil)
}

// ShutdownForRestart stops the daemon for a `daemon restart` (CD-130): it
// writes down the tunnels for the next daemon to open again, and says which
// it wrote down, which their attached clients reopen, and which nobody does.
// handed is false when the daemon is from before CD-130: it answers 204,
// ignores the request's body, and closes everything as a plain stop does.
func (c *Client) ShutdownForRestart(ctx context.Context) (res ShutdownResult, handed bool, err error) {
	resp, err := c.send(ctx, http.MethodPost, "/shutdown", nil, ShutdownRequest{Restart: true})
	if err != nil {
		return res, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return res, false, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return res, false, transportError(err)
	}
	return res, true, nil
}

// --- tunnels ---------------------------------------------------------------------

// Tunnels lists every tunnel, ordered by name.
func (c *Client) Tunnels(ctx context.Context) ([]TunnelInfo, error) {
	out := []TunnelInfo{}
	if err := c.do(ctx, http.MethodGet, "/tunnels", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Tunnel is one tunnel by name.
func (c *Client) Tunnel(ctx context.Context, name string) (TunnelInfo, error) {
	var t TunnelInfo
	return t, c.do(ctx, http.MethodGet, "/tunnels/"+escape(name), nil, nil, &t)
}

// Attachment is an attached tunnel's stream: its log lines, then how it ended.
// Closing it is what closes the tunnel.
type Attachment = Stream[ConnectMessage]

// OpenTunnel hands a tunnel to the daemon and waits for its first outcome.
//
// A detached tunnel comes back alone. An attached one comes back with the
// stream that holds it open; the caller owns it and closing it closes the
// tunnel. A tunnel that is not connected -- failed, or retrying -- is an
// *APIError carrying the tunnel, attached or not; an attached one is closed
// by the stream going with it.
func (c *Client) OpenTunnel(ctx context.Context, spec TunnelSpec) (TunnelInfo, *Attachment, error) {
	resp, err := c.send(ctx, http.MethodPost, "/tunnels", nil, spec)
	if err != nil {
		return TunnelInfo{}, nil, err
	}
	return opened(resp, spec.Detach)
}

// ConnectConnection opens the saved connection name as `qalum connect
// <name>` run in dir opens it (`POST /connections/{name}/connect?dir=`, API
// 1.2): the daemon resolves it with the CLI's code. Its answer is OpenTunnel's.
// Detached unless req.Detach says otherwise, as the endpoint defaults.
func (c *Client) ConnectConnection(ctx context.Context, name, dir string, req ConnectRequest) (TunnelInfo, *Attachment, error) {
	q := url.Values{}
	if dir != "" {
		q.Set("dir", dir)
	}
	resp, err := c.send(ctx, http.MethodPost, "/connections/"+escape(name)+"/connect", q, req)
	if err != nil {
		return TunnelInfo{}, nil, err
	}
	return opened(resp, req.Detach == nil || *req.Detach)
}

// Speaks reports whether the API version this client and its daemon agreed
// on is v ("major.minor") or newer: a daemon of an older release answers an
// older version, and does not have what was added since.
func (c *Client) Speaks(v string) bool {
	have, ok1 := parseAPIVersion(c.version)
	want, ok2 := parseAPIVersion(v)
	return ok1 && ok2 && !have.less(want)
}

// opened reads the answer to a request that opens a tunnel: the tunnel when
// detached, else the stream that holds it, whose first line is the tunnel.
func opened(resp *http.Response, detach bool) (TunnelInfo, *Attachment, error) {
	if detach {
		defer resp.Body.Close()
		var t TunnelInfo
		if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
			return TunnelInfo{}, nil, transportError(err)
		}
		return t, nil, nil
	}
	att := newStream[ConnectMessage](resp)
	first, err := att.Next()
	if err != nil {
		_ = att.Close()
		if errors.Is(err, io.EOF) {
			err = ErrDaemonGone
		}
		return TunnelInfo{}, nil, err
	}
	if first.Tunnel == nil {
		_ = att.Close()
		return TunnelInfo{}, nil, fmt.Errorf("daemon: an attached tunnel's stream did not start with the tunnel")
	}
	if first.Tunnel.State != StateConnected {
		_ = att.Close()
		return TunnelInfo{}, nil, notConnected(*first.Tunnel)
	}
	return *first.Tunnel, att, nil
}

// CloseTunnel closes one tunnel and says what it looked like closed.
func (c *Client) CloseTunnel(ctx context.Context, name string) (TunnelInfo, error) {
	var t TunnelInfo
	return t, c.do(ctx, http.MethodDelete, "/tunnels/"+escape(name), nil, nil, &t)
}

// CloseAllTunnels closes every tunnel, ordered by name.
func (c *Client) CloseAllTunnels(ctx context.Context) ([]TunnelInfo, error) {
	out := []TunnelInfo{}
	if err := c.do(ctx, http.MethodDelete, "/tunnels", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Logs streams a tunnel's retained log and, with follow, new lines until the
// caller closes the stream.
func (c *Client) Logs(ctx context.Context, name string, follow bool) (*Stream[LogLine], error) {
	q := url.Values{}
	if follow {
		q.Set("follow", "true")
	}
	resp, err := c.send(ctx, http.MethodGet, "/tunnels/"+escape(name)+"/logs", q, nil)
	if err != nil {
		return nil, err
	}
	return newStream[LogLine](resp), nil
}

// --- inspection -----------------------------------------------------------------

// Exchanges lists a tunnel's record: summaries, or with full every exchange
// with its payloads.
func (c *Client) Exchanges(ctx context.Context, name string, full bool) (ExchangeList, error) {
	q := url.Values{}
	if full {
		q.Set("full", "true")
	}
	var l ExchangeList
	return l, c.do(ctx, http.MethodGet, "/tunnels/"+escape(name)+"/exchanges", q, nil, &l)
}

// FollowExchanges streams the listing, a stats line, then every change.
func (c *Client) FollowExchanges(ctx context.Context, name string) (*Stream[ExchangeMessage], error) {
	resp, err := c.send(ctx, http.MethodGet, "/tunnels/"+escape(name)+"/exchanges",
		url.Values{"follow": {"true"}}, nil)
	if err != nil {
		return nil, err
	}
	return newStream[ExchangeMessage](resp), nil
}

// Exchange is one recorded exchange.
func (c *Client) Exchange(ctx context.Context, name string, id int64) (ExchangeDetail, error) {
	var x ExchangeDetail
	return x, c.do(ctx, http.MethodGet,
		"/tunnels/"+escape(name)+"/exchanges/"+strconv.FormatInt(id, 10), nil, nil, &x)
}

// SetRecording turns recording on or off.
func (c *Client) SetRecording(ctx context.Context, name string, enabled bool) (inspect.Stats, error) {
	var st inspect.Stats
	return st, c.do(ctx, http.MethodPut, "/tunnels/"+escape(name)+"/recording", nil,
		RecordingRequest{Enabled: enabled}, &st)
}

// ClearExchanges empties a tunnel's record.
func (c *Client) ClearExchanges(ctx context.Context, name string) (inspect.Stats, error) {
	var st inspect.Stats
	return st, c.do(ctx, http.MethodDelete, "/tunnels/"+escape(name)+"/exchanges", nil, nil, &st)
}

// Replay sends a recorded request to the application again; mod changes it
// (nil sends it as recorded).
func (c *Client) Replay(ctx context.Context, name string, id int64, mod *ReplaySpec) (inspect.Exchange, error) {
	if mod == nil {
		mod = &ReplaySpec{}
	}
	var ex inspect.Exchange
	return ex, c.do(ctx, http.MethodPost,
		"/tunnels/"+escape(name)+"/exchanges/"+strconv.FormatInt(id, 10)+"/replay", nil, mod, &ex)
}

// OpenInspector starts the inspector page if it is not running and issues a
// one-time sign-in link to it.
func (c *Client) OpenInspector(ctx context.Context, port int, lang string) (WebInfo, error) {
	var w WebInfo
	return w, c.do(ctx, http.MethodPost, "/inspector/sessions", nil,
		InspectorSessionRequest{Port: port, Lang: lang}, &w)
}

// --- Remote ------------------------------------------------------------------

// Remote reports Remote for every server it means anything for (RM-054).
func (c *Client) Remote(ctx context.Context) ([]RemoteStatus, error) {
	out := []RemoteStatus{}
	if err := c.do(ctx, http.MethodGet, "/remote", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetRemote turns Remote on or off for a server and says where it stands.
func (c *Client) SetRemote(ctx context.Context, server string, enabled bool) (RemoteStatus, error) {
	var st RemoteStatus
	return st, c.do(ctx, http.MethodPut, "/remote/"+escape(server), nil, RemoteRequest{Enabled: &enabled}, &st)
}

// RevokeInspectorSessions ends every signed-in session of the inspector page.
func (c *Client) RevokeInspectorSessions(ctx context.Context) (WebInfo, error) {
	var w WebInfo
	return w, c.do(ctx, http.MethodDelete, "/inspector/sessions", nil, nil, &w)
}
