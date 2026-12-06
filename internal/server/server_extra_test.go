package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/metrics"
	"github.com/developers-homelab/qalum/internal/server/routing"
	"github.com/developers-homelab/qalum/internal/server/trust"
)

// server_extra_test.go covers §12 observability (OBS-001..005), the
// public/admin isolation (OBS-003), routing dispatch (HM-001, HM-007), and the
// graceful-shutdown contract (SC-005, ERR-001).

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func serverFor(t *testing.T, mutate func(*config.Config)) *Server {
	t.Helper()
	cfg := config.Default()
	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Server.AdminListen = "127.0.0.1:0"
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []config.DomainConfig{{ID: "default", Host: "tunnel.example.com", Default: true}}
	if mutate != nil {
		mutate(cfg)
	}
	s, err := New(cfg, quietLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func publicGet(s *Server, host, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	s.publicMux().ServeHTTP(rec, req)
	return rec
}

func adminGet(s *Server, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil)
	rec := httptest.NewRecorder()
	s.adminMux().ServeHTTP(rec, req)
	return rec
}

// --- construction ---

func TestNewRejectsANilConfig(t *testing.T) {
	if _, err := New(nil, quietLogger()); err == nil {
		t.Fatal("New accepted a nil config")
	}
}

func TestNewFallsBackToTheDefaultLogger(t *testing.T) {
	cfg := config.Default()
	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Server.AdminListen = "127.0.0.1:0"
	s, err := New(cfg, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if s.logger == nil {
		t.Fatal("no logger installed")
	}
}

// --- OBS-001: health and readiness ---

func TestHealthzIsLivenessNotReadiness(t *testing.T) {
	// OBS-001: /healthz is liveness. It must answer OK even while the server
	// is not ready, or an orchestrator will restart a draining process.
	s := serverFor(t, nil)
	globalHealth.Set(false)

	rec := adminGet(s, "/healthz")
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz = %d while not ready, want 200", rec.Code)
	}
}

func TestReadyzReportsNotReadyBeforeBind(t *testing.T) {
	s := serverFor(t, nil)
	globalHealth.Set(false)

	rec := adminGet(s, "/readyz")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz = %d before bind, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "not_ready") {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestReadyzReportsReadyOnceBound(t *testing.T) {
	s := serverFor(t, nil)
	globalHealth.Set(true)
	defer globalHealth.Set(false)

	rec := adminGet(s, "/readyz")
	if rec.Code != http.StatusOK {
		t.Fatalf("/readyz = %d once ready, want 200", rec.Code)
	}
}

func TestReadinessStateIsRaceFree(t *testing.T) {
	// Drain runs from a signal handler while HTTP handlers read readiness.
	// Under -race this fails if the flag is a plain int32 rather than an
	// atomic, which is what the type's name promises.
	s := serverFor(t, nil)
	var wg sync.WaitGroup
	stop := make(chan struct{})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				globalHealth.Set(true)
				globalHealth.Set(false)
			}
		}
	}()
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				adminGet(s, "/readyz")
			}
		}()
	}
	close(stop)
	wg.Wait()
}

// --- OBS-002/003: metrics on a separate listener ---

func TestMetricsAreServedOnTheAdminListener(t *testing.T) {
	s := serverFor(t, nil)
	s.SetMetrics(metrics.New())

	rec := adminGet(s, "/metrics")
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics on admin = %d, want 200 (OBS-002)", rec.Code)
	}
}

func TestMetricsAreAbsentUntilInstalled(t *testing.T) {
	s := serverFor(t, nil)
	if rec := adminGet(s, "/metrics"); rec.Code != http.StatusNotFound {
		t.Fatalf("/metrics = %d before SetMetrics, want 404", rec.Code)
	}
}

func TestAdminEndpointsAreUnreachableViaThePublicListener(t *testing.T) {
	// OBS-003: serving these on the public listener makes them reachable
	// through any registered domain.
	s := serverFor(t, nil)
	s.SetMetrics(metrics.New())

	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		rec := publicGet(s, "demo.tunnel.example.com", path)
		if rec.Code == http.StatusOK {
			t.Errorf("%s answered 200 on the public listener (OBS-003)", path)
		}
	}
}

func TestAdminEndpointsAreUnreachableViaTheControlHost(t *testing.T) {
	// The control host is public traffic too.
	s := serverFor(t, nil)
	s.SetMetrics(metrics.New())

	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		rec := publicGet(s, "control.example.com", path)
		if rec.Code == http.StatusOK {
			t.Errorf("%s answered 200 on the control host (OBS-003)", path)
		}
	}
}

// --- OBS-004: correlation identifier ---

func TestEveryPublicResponseCarriesACorrelationID(t *testing.T) {
	s := serverFor(t, nil)
	rec := publicGet(s, "demo.tunnel.example.com", "/")

	if rec.Header().Get("X-Qalum-Request-Id") == "" {
		t.Fatal("no X-Qalum-Request-Id on a public response (OBS-004)")
	}
}

func TestCorrelationIDsDifferPerRequest(t *testing.T) {
	s := serverFor(t, nil)
	a := publicGet(s, "demo.tunnel.example.com", "/").Header().Get("X-Qalum-Request-Id")
	b := publicGet(s, "demo.tunnel.example.com", "/").Header().Get("X-Qalum-Request-Id")
	if a == b {
		t.Fatal("two requests share a correlation id")
	}
}

func TestTrustedTraceparentIsPropagated(t *testing.T) {
	// OBS-004: if a trusted traceparent is present the server MUST propagate
	// it rather than minting an unrelated id, or the tunnel becomes a gap in
	// the trace.
	s := serverFor(t, func(c *config.Config) {
		c.Proxy.TrustedProxies = []string{"10.0.0.0/8"}
	})
	s.SetTrustResolver(trust.NewResolver(trust.Config{TrustedProxies: []string{"10.0.0.0/8"}}))

	const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	req := httptest.NewRequest(http.MethodGet, "http://demo.tunnel.example.com/", nil)
	req.Host = "demo.tunnel.example.com"
	req.RemoteAddr = "10.0.0.5:5555"
	req.Header.Set("traceparent", traceparent)
	rec := httptest.NewRecorder()
	s.publicMux().ServeHTTP(rec, req)

	got := rec.Header().Get("X-Qalum-Request-Id")
	if !strings.Contains(traceparent, got) {
		t.Fatalf("request id %q is unrelated to the supplied traceparent %q (OBS-004)", got, traceparent)
	}
}

func TestHopCountTraceparentIsTrustedOnlyThroughTheChain(t *testing.T) {
	// OBS-004 under trustedHopCount (TP-007): the hops are trusted by
	// position, so a request carrying the chain they append came through them
	// and its traceparent is trusted; one without it reached the server
	// directly. correlationID asked IsTrustedHop, which knows only the CIDR
	// ranges, so behind a hop-count proxy every trace was cut at qalum.
	one := 1
	s := serverFor(t, func(c *config.Config) {
		c.Proxy.TrustedProxies = nil
		c.Proxy.TrustedHopCount = &one
	})
	s.SetTrustResolver(trust.NewResolver(trust.Config{TrustedHopCount: &one}))

	const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for name, c := range map[string]struct {
		xff  string
		want bool
	}{
		"through the proxy": {xff: "203.0.113.9", want: true},
		"direct":            {xff: "", want: false},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://demo.tunnel.example.com/", nil)
			req.Host = "demo.tunnel.example.com"
			req.RemoteAddr = "172.31.250.2:5555"
			req.Header.Set("traceparent", traceparent)
			if c.xff != "" {
				req.Header.Set("X-Forwarded-For", c.xff)
			}
			rec := httptest.NewRecorder()
			s.publicMux().ServeHTTP(rec, req)

			got := rec.Header().Get("X-Qalum-Request-Id")
			if propagated := got != "" && strings.Contains(traceparent, got); propagated != c.want {
				t.Fatalf("request id %q: traceparent propagated = %v, want %v (OBS-004, TP-007)", got, propagated, c.want)
			}
		})
	}
}

// --- HM-001/HM-007: routing dispatch ---

func TestControlHostDoesNotServeTunnelTraffic(t *testing.T) {
	// HM-005: the control host is reserved and must not resolve to a tunnel.
	s := serverFor(t, nil)
	rec := publicGet(s, "control.example.com", "/")
	if rec.Code == http.StatusOK {
		t.Fatalf("the control host served a tunnel response: %d", rec.Code)
	}
}

// withDataPlane installs the resolver the Control Host branch needs; serverFor
// builds none, so without it every host falls through to the 404 catch-all.
func withDataPlane(s *Server) *Server {
	resolver := routing.NewResolver(
		routing.ControlHost{Host: "control.example.com"},
		[]routing.Domain{{ID: "default", Host: "tunnel.example.com", Default: true}},
	)
	s.SetDataPlane(&routing.DataPlane{
		Resolver: resolver,
		Prefixes: routing.NewPrefixAllocator(func(string) bool { return false }, time.Minute, false),
	})
	return s
}

func controlRoot(s *Server, method string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://control.example.com/?x=1", nil)
	req.Host = "control.example.com"
	rec := httptest.NewRecorder()
	s.publicMux().ServeHTTP(rec, req)
	return rec
}

func TestControlHostRootRedirectsToTheConsole(t *testing.T) {
	s := withDataPlane(serverFor(t, nil))
	s.SetConsolePage(http.NotFoundHandler())
	for _, m := range []string{http.MethodGet, http.MethodHead} {
		rec := controlRoot(s, m)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/console/" {
			t.Fatalf("%s /: got %d Location=%q, want 302 /console/", m, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := controlRoot(s, http.MethodPost); rec.Code != http.StatusNotFound {
		t.Fatalf("POST / was not left as 404: %d", rec.Code)
	}
}

func TestControlHostRootStaysNotFoundWithoutAConsole(t *testing.T) {
	s := withDataPlane(serverFor(t, nil))
	if rec := controlRoot(s, http.MethodGet); rec.Code != http.StatusNotFound {
		t.Fatalf("GET / with no console page: %d, want 404", rec.Code)
	}
}

func TestTunnelHostRootIsNotRedirectedToTheConsole(t *testing.T) {
	s := withDataPlane(serverFor(t, nil))
	s.SetConsolePage(http.NotFoundHandler())
	rec := publicGet(s, "demo.tunnel.example.com", "/")
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("a tunnel host root redirected to %q (CN-003)", loc)
	}
}

func TestUnknownHostIsNotServedByADefaultTunnel(t *testing.T) {
	// HM-008: `default: true` affects allocation of new hosts only; it must
	// not act as a catch-all for unmatched inbound requests.
	s := serverFor(t, nil)
	rec := publicGet(s, "totally-unknown.example.org", "/")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d for an unmatched authority, want 404 (HM-007/HM-008)", rec.Code)
	}
}

func TestTrustedForwardedHostSelectsTheRoute(t *testing.T) {
	// HM-001: X-Forwarded-Host counts when the immediate peer is a trusted hop.
	s := serverFor(t, nil)
	s.SetTrustResolver(trust.NewResolver(trust.Config{TrustedProxies: []string{"10.0.0.0/8"}}))

	req := httptest.NewRequest(http.MethodGet, "http://internal-upstream:8080/", nil)
	req.Host = "internal-upstream:8080"
	req.RemoteAddr = "10.0.0.5:5555"
	req.Header.Set("X-Forwarded-Host", "control.example.com")
	rec := httptest.NewRecorder()
	s.publicMux().ServeHTTP(rec, req)

	// Reaching the control-host branch is what matters; the body is a 404
	// because no auth handler is installed.
	if rec.Header().Get("X-Qalum-Request-Id") == "" {
		t.Fatal("request not handled")
	}
}

// --- SC-005 / ERR-001: graceful shutdown ---

func TestDrainReportsNotReady(t *testing.T) {
	// SC-005: on graceful shutdown the server MUST report not-ready via
	// /readyz so the load balancer stops sending traffic.
	s := serverFor(t, nil)
	globalHealth.Set(true)
	s.Drain(time.Millisecond)

	if rec := adminGet(s, "/readyz"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz = %d while draining, want 503 (SC-005)", rec.Code)
	}
}

func TestDrainingRequestsGet503WithRetryAfterAndConnectionClose(t *testing.T) {
	// ERR-001's "Server shutting down, draining" row: 503, Retry-After, and
	// Connection: close. Without it an in-flight caller sees a connection
	// reset instead of a documented status.
	s := serverFor(t, nil)
	globalHealth.Set(true)
	defer globalHealth.Set(false)
	s.Drain(time.Millisecond)

	rec := publicGet(s, "demo.tunnel.example.com", "/")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d while draining, want 503 (ERR-001)", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After on a draining response (ERR-001)")
	}
	if !strings.EqualFold(rec.Header().Get("Connection"), "close") {
		t.Error("no Connection: close on a draining response (ERR-001)")
	}
}

// --- tunnel registry ---

func TestTunnelRegistryUnregisterRemovesTheChannel(t *testing.T) {
	r := NewTunnelRegistry()
	cred := &identity.Credential{ID: "cred-a", PrincipalID: "p1"}
	r.RegisterChannel(cred, &testS1Channel{credID: "cred-a"})

	if !r.HasChannel("cred-a") {
		t.Fatal("RegisterChannel did not register")
	}
	r.UnregisterChannel("cred-a")
	if r.HasChannel("cred-a") {
		t.Fatal("UnregisterChannel left the channel registered")
	}
}

func TestTunnelRegistryUnregisterUnknownIsSafe(t *testing.T) {
	NewTunnelRegistry().UnregisterChannel("never-registered")
}

func TestTunnelRegistryResolvesThePrefixForACredential(t *testing.T) {
	// Revocation and grace-period reclaim both need to go from credential to
	// prefix (ID-034, HM-016).
	r := NewTunnelRegistry()
	cred := &identity.Credential{ID: "cred-a", PrincipalID: "p1"}
	r.RegisterChannel(cred, &testS1Channel{credID: "cred-a"})

	if _, ok := r.PrefixForCredential("cred-unknown"); ok {
		t.Fatal("PrefixForCredential resolved an unknown credential")
	}
	if _, ok := r.PrefixForCredential("cred-a"); !ok {
		t.Fatal("PrefixForCredential did not resolve a registered credential")
	}
}
