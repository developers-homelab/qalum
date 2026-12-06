//go:build integration

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server"
)

// auth_routing_test.go drives the authentication endpoints through the real
// server: a real listener, the real public mux, and routing by Host.
//
// A handler test cannot show what is reachable. A handler was once correct and
// registered while the server forwarded nothing to it, and the handler that
// exchanged a password for a `pth_` token stayed reachable for two months
// after AUTH-001 said no password opens a channel.

// freePort returns an address nothing is listening on. The window between
// close and re-bind is a race in principle; in a test binary it is not one in
// practice, and the alternative is exporting the bound address purely for
// tests.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

type liveServer struct {
	base string
	// host is the Control Host the server answers to, which a console
	// request has to be addressed to (CN-003).
	host  string
	deps  *Deps
	close func()
}

func startServer(t *testing.T, tweak func(*config.Config)) *liveServer {
	t.Helper()
	t.Chdir(t.TempDir())

	addr := freePort(t)
	cfg := config.Default()
	cfg.Server.Listen = addr
	cfg.Server.AdminListen = freePort(t)
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []config.DomainConfig{{ID: "default", Host: "tunnel.example.com", Default: true}}
	cfg.Proxy.ForwardedHeaders = false
	cfg.Proxy.TrustedProxies = nil
	if tweak != nil {
		tweak(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config invalid: %v", err)
	}

	srv, err := server.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	deps, err := Wire(ctx, cfg, srv, "test")
	if err != nil {
		cancel()
		t.Fatalf("Wire: %v", err)
	}
	done := make(chan struct{})
	go func() { _ = srv.Run(ctx); close(done) }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		c, derr := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if derr == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("server did not bind %s", addr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	ls := &liveServer{base: "http://" + addr, host: cfg.Control.Host, deps: deps}
	ls.close = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		_ = deps.Close()
	}
	t.Cleanup(ls.close)
	return ls
}

// addr is the listener address, for tests that need to speak HTTP by hand
// rather than through net/http's client.
func (l *liveServer) addr() string { return strings.TrimPrefix(l.base, "http://") }

// dialTimeout opens a connection to the live server for a raw exchange.
func dialTimeout(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	return c
}

func (l *liveServer) do(t *testing.T, method, path, host string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		var buf bytes.Buffer
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode: %v", err)
		}
		rdr = &buf
	}
	req, err := http.NewRequest(method, l.base+path, rdr)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func TestAPasswordIsNotExchangedForATunnelCredential(t *testing.T) {
	// AUTH-001: a password opens no channel. /v1/auth/login took a local
	// account's password and answered with a `pth_` token that did; with the
	// account and password right, it must find nothing there now.
	ls := startServer(t, nil)
	if ls.deps.LocalAccounts == nil {
		t.Fatal("local accounts not wired")
	}
	if _, err := ls.deps.LocalAccounts.CreateOrUpdateAccount(
		context.Background(), "alice", "correct-horse-battery-staple", "Alice"); err != nil {
		t.Fatalf("seed account: %v", err)
	}

	resp, body := ls.do(t, http.MethodPost, "/v1/auth/login", "control.example.com",
		map[string]string{"username": "alice", "password": "correct-horse-battery-staple"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%s)", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "pth_") {
		t.Fatalf("a password was answered with a token: %s", body)
	}
}

func TestDiscoveryAnswersWithoutAnyProvider(t *testing.T) {
	// CD-004 makes discovery the client's mandatory first step. Registering it
	// inside the "providers configured" branch meant both reference
	// deployments -- which ship `providers: []` -- 404'd it, so `login` failed
	// before it could offer the one method the server did support.
	ls := startServer(t, nil)

	resp, body := ls.do(t, http.MethodGet, "/v1/auth/device/methods", "control.example.com", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var out struct {
		DeviceFlow   bool `json:"device_flow"`
		DeviceKey    bool `json:"device_key"`
		LocalAccount bool `json:"local_account"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, body)
	}
	if out.DeviceFlow {
		t.Errorf("device_flow is still advertised; AUTH-010 removed that grant")
	}
	if !out.DeviceKey {
		t.Errorf("device_key = false; the method `qalum login` uses was not advertised")
	}
	if !out.LocalAccount {
		t.Errorf("local_account = false; password sign-in, the only way to approve a login here, was not advertised")
	}
}

func TestDiscoveryReportsLocalAccountsOff(t *testing.T) {
	off := false
	ls := startServer(t, func(c *config.Config) { c.Identity.LocalAccounts = &off })

	resp, body := ls.do(t, http.MethodGet, "/v1/auth/device/methods", "control.example.com", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"local_account":false`) {
		t.Fatalf("body = %s, want local_account false", body)
	}
}

func TestAuthEndpointsAreNotReachableViaATunnelHost(t *testing.T) {
	// ID-070: authentication lives on the Control Host only. Widening the
	// routed prefix must not widen the hosts it answers on.
	ls := startServer(t, nil)

	for _, path := range []string{"/v1/auth/device/methods", "/v1/auth/devicekey/challenge"} {
		resp, _ := ls.do(t, http.MethodGet, path, "demo.tunnel.example.com", nil)
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%s answered 200 on a tunnel host (ID-070)", path)
		}
	}
}

func TestUnknownAuthPathStillFourOhFours(t *testing.T) {
	// Owning the prefix is not the same as answering everything under it.
	ls := startServer(t, nil)
	resp, _ := ls.do(t, http.MethodGet, "/v1/auth/nope", "control.example.com", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestTheRemovedDeviceCodeFlowIsNotServed(t *testing.T) {
	// AUTH-010: `login` MUST NOT use the RFC 8628 device authorization grant --
	// no user code, and no code-entry page. The redesign changed the client and
	// left the whole grant mounted on the server, advertised by discovery and
	// walkable end to end in a browser. The earlier check looked at whether the
	// CLI printed a user code, which is the client side; nobody looked here.
	ls := startServer(t, func(c *config.Config) {
		c.Identity.Providers = []config.OIDCProviderConfig{{
			ID: "kc", Issuer: "https://kc.example.com", ClientID: "qalum",
			RedirectURL: "https://control.example.com/v1/console/auth/oidc/callback",
		}}
	})

	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodPost, "/v1/auth/device"},          // start
		{http.MethodGet, "/v1/auth/device"},           // code-entry page
		{http.MethodPost, "/v1/auth/device/token"},    // polling
		{http.MethodPost, "/v1/auth/device/verify"},   // code submission
		{http.MethodGet, "/v1/auth/device/authorize"}, // provider redirect
		{http.MethodGet, "/v1/auth/device/callback"},  // provider return
		{http.MethodGet, "/v1/auth/device/done"},      // result page
	} {
		resp, body := ls.do(t, tc.method, tc.path, "control.example.com", nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404; the removed grant is still reachable (%s)",
				tc.method, tc.path, resp.StatusCode, firstLine(body))
		}
	}
}

func TestDiscoveryDoesNotAdvertiseAGrantThatIsGone(t *testing.T) {
	// A server that keeps saying `device_flow: true` is offering a way in the
	// design says does not exist, and a client is entitled to believe it.
	ls := startServer(t, func(c *config.Config) {
		c.Identity.Providers = []config.OIDCProviderConfig{{
			ID: "kc", Issuer: "https://kc.example.com", ClientID: "qalum",
			RedirectURL: "https://control.example.com/v1/console/auth/oidc/callback",
		}}
	})

	resp, body := ls.do(t, http.MethodGet, "/v1/auth/device/methods", "control.example.com", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("discovery = %d, want 200", resp.StatusCode)
	}
	for _, gone := range []string{"device_flow", "verification_uri", "user_code", "device_code"} {
		if bytes.Contains(body, []byte(gone)) {
			t.Errorf("discovery still mentions %q: %s", gone, body)
		}
	}
	var out struct {
		DeviceKey bool     `json:"device_key"`
		Providers []string `json:"providers"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if !out.DeviceKey {
		t.Error("device_key = false; the method login actually uses was not advertised")
	}
	if len(out.Providers) != 1 || out.Providers[0] != "kc" {
		t.Errorf("providers = %v, want [kc]", out.Providers)
	}
}

func firstLine(b []byte) string {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[:i]
	}
	if len(b) > 120 {
		b = b[:120]
	}
	return string(b)
}
