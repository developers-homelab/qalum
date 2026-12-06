//go:build integration

package client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server"
	"github.com/developers-homelab/qalum/internal/server/routing"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// stubAuthenticator accepts a fixed credential for the test's bearer token.
type stubAuthenticator struct{ cred *identity.Credential }

func (s *stubAuthenticator) AuthenticateControlChannel(ctx context.Context, r *http.Request) (*identity.Credential, error) {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer good") {
		return s.cred, nil
	}
	return nil, identity.ErrInvalidToken
}

// TestConnectEndToEnd opens a server, dials the Control Channel, registers a
// prefix, and serves a public GET through the tunnel to a local upstream. This
// is the milestone-defining C3 verification: the first working tunnel.
func TestConnectEndToEnd(t *testing.T) {
	cred := &identity.Credential{ID: "cred-e2e", PrincipalID: "principal-e2e"}

	// Local upstream the client forwards to.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("hello from upstream @ " + r.URL.Path))
	}))
	defer upstream.Close()
	upPort := strings.TrimPrefix(strings.Split(upstream.URL, ":")[2], "//")
	upstreamPort, _ := atoi(upPort)

	// Server with Control Channel (authenticator + wire loop) + data plane.
	resolver := routing.NewResolver(routing.ControlHost{Host: "control.example.com"}, []routing.Domain{
		{ID: "default", Host: "tunnel.example.com"},
	})
	prefixes := routing.NewPrefixAllocator(func(p string) bool { return routing.IsReserved(p, routing.DefaultReservedLabels()) }, time.Minute, false)
	channels := routing.NewChannelMux()
	dp := &routing.DataPlane{Resolver: resolver, Prefixes: prefixes, MuxFor: channels.MuxFor, RespHeaderTO: 30 * time.Second}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Build a server on the fly and delegate — this test server uses
		// the same mux shape as the real server for one handler.
		if r.URL.Path == "/connect" && r.Header.Get("Upgrade") != "" {
			// Minimal Control Channel accept with our auth + wire loop.
			serveControlChannelForTest(t, w, r, cred, prefixes, channels)
			return
		}
		// Everything else: routing via the data plane.
		m := resolver.Resolve(r.Host)
		if m.Kind == routing.MatchTunnel {
			dp.ServeTunnel(m.Prefix).ServeHTTP(w, r)
			return
		}
		http.Error(w, `{"error":"not_found","code":404}`, http.StatusNotFound)
	}))
	// Disable HTTP/2 so WebSocket upgrade on HTTP/1.1 is the path used; some
	// hosts abort the upgraded conn under h2 negotiation.
	srv.EnableHTTP2 = false
	srv.Start()
	defer srv.Close()

	// Run the client tunnel in the background targeting this server.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		err := DialAndRun(ctx, ConnectOptions{
			ServerURL:       srv.URL, // http(s)→ws handled inside
			Token:           "good",
			Upstream:        Upstream{Port: upstreamPort, Protocol: "http"},
			RequestedPrefix: "demo",
			AcceptRandom:    false,
		})
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "closed") && err != errPrefixRefused {
			t.Logf("client ended: %v", err)
		}
	}()

	// Give the client a moment to register + allocate.
	time.Sleep(300 * time.Millisecond)

	// Now hit the public host through the same server (the data plane forwards
	// via the tunnel's wire mux down to the client which proxies to upstream).
	host := "demo.tunnel.example.com"
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/hello", nil)
	req.Host = host
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("public GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "hello from upstream") {
		t.Fatalf("expected proxied body, got %d: %s", resp.StatusCode, body)
	}
}

func serveControlChannelForTest(t testing.TB, w http.ResponseWriter, r *http.Request, cred *identity.Credential, prefixes *routing.PrefixAllocator, channels *routing.ChannelMux) {
	t.Helper()
	if h := r.Header.Get("Authorization"); !strings.HasPrefix(h, "Bearer good") {
		http.Error(w, `{"error":"unauthorized","code":401}`, 401)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	// Mirrors the production accept path. Both ends must raise the limit above
	// the library default or a full body frame closes the channel; the real
	// handler is covered by TestControlChannelAcceptsAFullBodyFrame.
	c.SetReadLimit(protocol.MaxFrameBytes)
	// Run the server-side wire loop inline (alloc + attach + deliver). Use a
	// fresh context, NOT r.Context(): httptest cancels the request context
	// once the HTTP handler returns (or the upgrade completes), but the WS
	// stays open as long as we block here. Using r.Context() would abort
	// reads/writes immediately after the upgrade on some hosts (Windows).
	loop := server.NewChannelWireLoop(prefixes, channels, slog.Default())
	sctx, scancel := context.WithCancel(context.Background())
	defer scancel()
	_ = loop.Serve(sctx, c, cred, slog.Default())
}

func atoi(s string) (int, error) {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not int: %s", s)
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

// tunnelTestbed wires an upstream, a server with the data plane and Control
// Channel, and a real client -- then returns the public URL to drive.
func tunnelTestbed(t testing.TB, upstreamHandler http.Handler) string {
	t.Helper()
	cred := &identity.Credential{ID: "cred-size", PrincipalID: "principal-size"}

	upstream := httptest.NewServer(upstreamHandler)
	t.Cleanup(upstream.Close)
	upPort := strings.TrimPrefix(strings.Split(upstream.URL, ":")[2], "//")
	upstreamPort, _ := atoi(upPort)

	resolver := routing.NewResolver(routing.ControlHost{Host: "control.example.com"}, []routing.Domain{
		{ID: "default", Host: "tunnel.example.com"},
	})
	prefixes := routing.NewPrefixAllocator(
		func(p string) bool { return routing.IsReserved(p, routing.DefaultReservedLabels()) },
		time.Minute, false)
	channels := routing.NewChannelMux()
	dp := &routing.DataPlane{
		Resolver: resolver, Prefixes: prefixes, MuxFor: channels.MuxFor,
		RespHeaderTO: 30 * time.Second,
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect" && r.Header.Get("Upgrade") != "" {
			serveControlChannelForTest(t, w, r, cred, prefixes, channels)
			return
		}
		if m := resolver.Resolve(r.Host); m.Kind == routing.MatchTunnel {
			dp.ServeTunnel(m.Prefix).ServeHTTP(w, r)
			return
		}
		http.Error(w, `{"error":"not_found","code":404}`, http.StatusNotFound)
	}))
	srv.EnableHTTP2 = false
	srv.Start()
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		err := DialAndRun(ctx, ConnectOptions{
			ServerURL:       srv.URL,
			Token:           "good",
			Upstream:        Upstream{Port: upstreamPort, Protocol: "http"},
			RequestedPrefix: "demo",
			AcceptRandom:    false,
		})
		fmt.Printf("CLIENT TUNNEL ENDED: err=%v ctxErr=%v\n", err, ctx.Err())
	}()
	time.Sleep(300 * time.Millisecond)
	return srv.URL
}

func TestLargeResponseSurvivesTheTunnel(t *testing.T) {
	// LIM-002. The server chunks at MaxBodyChunk and base64 inflates that by
	// 4/3, so with the library's default read limit any response over roughly
	// 24 KiB produced an oversized frame -- and an oversized frame is not a
	// failed request, it is a StatusMessageTooBig close that drops every
	// tunnel on the channel. 1 MiB is comfortably past the old ceiling.
	const size = 1 << 20
	base := tunnelTestbed(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bytes.Repeat([]byte("y"), size))
	}))

	req, _ := http.NewRequest(http.MethodGet, base+"/big", nil)
	req.Host = "demo.tunnel.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if len(body) != size {
		t.Fatalf("got %d bytes, want %d", len(body), size)
	}

}

func TestLargeUploadSurvivesTheTunnel(t *testing.T) {
	// The same ceiling in the other direction: the request body is chunked and
	// base64-expanded on its way to the client.
	const size = 1 << 20
	base := tunnelTestbed(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		_, _ = fmt.Fprintf(w, "received %d", n)
	}))

	req, _ := http.NewRequest(http.MethodPost, base+"/upload", bytes.NewReader(bytes.Repeat([]byte("z"), size)))
	req.Host = "demo.tunnel.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", resp.StatusCode, body)
	}
	if want := fmt.Sprintf("received %d", size); string(body) != want {
		t.Fatalf("upstream saw %q, want %q", body, want)
	}
}
