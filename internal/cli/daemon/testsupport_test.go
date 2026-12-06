//go:build integration

package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
)

// testSocketPath returns an IPC endpoint of the right kind for this platform:
// a named pipe on Windows, a Unix socket elsewhere.
//
// The socket directory comes from os.MkdirTemp rather than t.TempDir because
// t.TempDir embeds the test's name in the path, and macOS caps a Unix socket
// path at 104 bytes — a long test name under /var/folders/<2>/<28>/T/ is
// enough to push a path over it, and bind then fails with "invalid argument",
// which reads as a bug in the daemon rather than a long path.
func testSocketPath(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return `\\.\pipe\qalum-test-` + randSuffix(t)
	}
	dir, err := os.MkdirTemp("", "pth")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "d.sock")
}

func randSuffix(t *testing.T) string {
	t.Helper()
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return hex.EncodeToString(b[:])
}

// startDaemon runs a daemon on a private socket and returns it with the socket
// path. It blocks until the socket answers, so a test never races the bind.
func startDaemon(t *testing.T, cfg Config) (*Daemon, string) {
	t.Helper()
	if cfg.SocketPath == "" {
		cfg.SocketPath = testSocketPath(t)
	}
	if cfg.IdleAfter == 0 {
		cfg.IdleAfter = time.Hour
	}
	d, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var runErr error
	go func() { defer close(done); runErr = d.Run(ctx) }()
	// No deadlines: how fast a daemon starts and stops depends on the machine,
	// not on qalum. A daemon that never answers or never exits is a hang,
	// which go test -timeout reports with every goroutine's stack.
	t.Cleanup(func() {
		cancel()
		<-done
	})
	for {
		select {
		case <-done:
			t.Fatalf("daemon on %s exited before answering: %v", cfg.SocketPath, runErr)
		default:
		}
		conn, err := dialIPC(context.Background(), cfg.SocketPath)
		if err == nil {
			_ = conn.Close()
			return d, cfg.SocketPath
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// dialTest connects a client to a running daemon.
func dialTest(t *testing.T, sock string) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := Connect(ctx, sock)
	if err != nil {
		t.Fatalf("Connect(%s): %v", sock, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// testCtx bounds one request of a test, so a daemon that never answers fails
// the test instead of hanging it.
func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// openTunnel hands a detached spec to the daemon and returns the outcome the
// way `connect` sees it: the tunnel, or the refusal that carries it. Any other
// error -- the daemon not answering -- fails the test.
func openTunnel(t *testing.T, c *Client, spec *TunnelSpec) (TunnelInfo, *APIError) {
	t.Helper()
	info, att, err := c.OpenTunnel(testCtx(t), *spec)
	if att != nil {
		t.Fatalf("openTunnel is for detached specs; %q is attached", spec.Name)
	}
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) {
			return TunnelInfo{}, ae
		}
		t.Fatalf("open %q: %v", spec.Name, err)
	}
	return info, nil
}

// mustOpen opens a detached tunnel that is expected to connect.
func mustOpen(t *testing.T, c *Client, spec *TunnelSpec) TunnelInfo {
	t.Helper()
	info, refused := openTunnel(t, c, spec)
	if refused != nil {
		t.Fatalf("open %q refused: %s (code %q, exit %d)", spec.Name, refused.Message, refused.Code, refused.ExitCode)
	}
	return info
}

// connectReply is the tunnel a detached connect's answer carries, the way the
// line protocol's Response.Tunnel did: the tunnel when it connected, the one
// the refusal carries when it did not. refused is nil for the first.
func connectReply(t *testing.T, c *Client, spec *TunnelSpec) (*TunnelInfo, *APIError) {
	t.Helper()
	info, refused := openTunnel(t, c, spec)
	if refused != nil {
		return refused.Tunnel, refused
	}
	return &info, nil
}

// openAttached hands an attached spec to the daemon and returns the tunnel
// with the stream that holds it open. The test owns the stream; it is closed
// when the test ends if the test has not closed it first.
//
// The request's context is not testCtx: it lives as long as the attachment,
// and a deadline on it would close the tunnel in the middle of the test.
func openAttached(t *testing.T, c *Client, spec *TunnelSpec) (TunnelInfo, *Attachment) {
	t.Helper()
	if spec.Detach {
		t.Fatalf("openAttached is for attached specs; %q is detached", spec.Name)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	info, att, err := c.OpenTunnel(ctx, *spec)
	if err != nil {
		t.Fatalf("open attached %q: %v", spec.Name, err)
	}
	if att == nil {
		t.Fatalf("an attached open of %q came back without its stream; the client has to stay on the line", spec.Name)
	}
	t.Cleanup(func() { _ = att.Close() })
	return info, att
}

// rawRequest sends req to the daemon as written, past the Client: for what
// the Client never sends -- an unknown route, a wrong method, a foreign Host
// -- and for answers the Client reads for itself, like /_ping's headers. It
// returns the response with its body read.
func rawRequest(t *testing.T, sock string, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	hc := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialIPC(ctx, sock)
		},
		DisableKeepAlives: true,
	}}
	resp, err := hc.Do(req.WithContext(testCtx(t)))
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", req.Method, req.URL.Path, err)
	}
	return resp, body
}

// newRawRequest is a request for path on the daemon, Host and all as the
// Client would address it.
func newRawRequest(t *testing.T, method, path string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+APIHost+path, body)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, path, err)
	}
	return req
}

// rawRefusal checks that an answer is a JSON APIError with the given status,
// and decodes it.
func rawRefusal(t *testing.T, resp *http.Response, body []byte, status int) APIError {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d (body %s)", resp.StatusCode, status, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON (body %s)", ct, body)
	}
	var e APIError
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("the error body is not an APIError: %v (%s)", err, body)
	}
	if e.Message == "" {
		t.Fatalf("the error body carries no message: %s", body)
	}
	return e
}

// tunnels is `ps`.
func tunnels(t *testing.T, c *Client) []TunnelInfo {
	t.Helper()
	ts, err := c.Tunnels(testCtx(t))
	if err != nil {
		t.Fatalf("list tunnels: %v", err)
	}
	return ts
}

// refusal unwraps an *APIError, failing the test if err is anything else.
func refusal(t *testing.T, err error) *APIError {
	t.Helper()
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want a refusal from the daemon", err)
	}
	return ae
}

// testSpec is a minimal tunnel spec, detached.
//
// Detached is the default here because it is the mode whose request ends: the
// daemon answers and the client is free again. An attached connect
// deliberately keeps its stream open for the life of the tunnel, so a test
// that wants one sets Detach false and holds the Attachment OpenTunnel
// returns.
func testSpec(name string) *TunnelSpec {
	return &TunnelSpec{
		Name:   name,
		Server: "work",
		Credential: &CredentialSpec{Kind: CredentialToken,
			Token: "pthk_test", ServerHost: "http://127.0.0.1:1"},
		App:         name,
		ServicePort: 3000,
		Detach:      true,
	}
}

// --- dial stubs -------------------------------------------------------------
//
// The daemon's own behaviour — states, backoff, idle shutdown, IPC — is
// separable from whether a WebSocket can be established, so these stand in for
// client.DialAndRun. The real dialler is covered by the client package's
// integration tests.

// dialConnects reports an established tunnel and then blocks until cancelled,
// which is what a healthy tunnel does.
func dialConnects(allocated, publicHost string) dialFunc {
	return func(ctx context.Context, opts client.ConnectOptions) error {
		if opts.OnEstablished != nil {
			opts.OnEstablished(client.Established{
				Requested:  opts.RequestedPrefix,
				Allocated:  allocated,
				PublicHost: publicHost,
			})
		}
		<-ctx.Done()
		return ctx.Err()
	}
}

// dialFails always fails with the given error and never establishes.
func dialFails(err error) dialFunc {
	return func(ctx context.Context, _ client.ConnectOptions) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		return err
	}
}

// errAuth is terminal under CLI-003; errTransport is retryable under CLI-002.
var (
	errAuth      = errors.New("invalid credential")
	errTransport = errors.New("dial tcp 127.0.0.1:1: connection refused")
)
