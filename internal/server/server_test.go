package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/developers-homelab/qalum/internal/config"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.Default()
	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Server.AdminListen = "127.0.0.1:0"
	cfg.Proxy.ForwardedHeaders = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	s, err := New(cfg, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func TestHealthzOK(t *testing.T) {
	// OBS-001: /healthz reports ok on the admin listener.
	s := newTestServer(t)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	s.adminMux().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("healthz = %d, want 200", rr.Code)
	}
	if !contains(rr.Body.String(), `"ok"`) {
		t.Fatalf("body = %q", rr.Body.String())
	}
}

func TestReadyzFalseBeforeStartTrueAfterBind(t *testing.T) {
	// OBS-001: readyz reports not-ready during startup before listener accepts
	// traffic.
	s := newTestServer(t)
	globalHealth.Set(false)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	s.adminMux().ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz before = %d, want 503", rr.Code)
	}
	globalHealth.Set(true)
	rr2 := httptest.NewRecorder()
	s.adminMux().ServeHTTP(rr2, req)
	if rr2.Code != http.StatusOK {
		t.Fatalf("readyz after = %d, want 200", rr2.Code)
	}
}

func TestPublicAddsCorrelationHeader(t *testing.T) {
	// OBS-004: every public request gets a correlation id in the response header.
	s := newTestServer(t)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	s.publicMux().ServeHTTP(rr, req)
	if got := rr.Header().Get("X-Qalum-Request-Id"); got == "" {
		t.Fatal("missing X-Qalum-Request-Id on public response")
	}
	if rr.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (HM-007 groundwork)", rr.Code)
	}
}

func TestAdminEndpointsNotReachableViaPublicMux(t *testing.T) {
	// OBS-003: health and metrics endpoints MUST NOT be reachable through the
	// public listener. We assert by routing /healthz through the public mux
	// and confirming it falls through to 404 rather than returning 200.
	s := newTestServer(t)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	s.publicMux().ServeHTTP(rr, req)
	if rr.Code == http.StatusOK {
		t.Fatal("healthz reachable via public listener — violates OBS-003")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestLoggingResponseWriterKeepsTheWriterFlushable(t *testing.T) {
	// Every public response goes through this wrapper. It embeds the
	// ResponseWriter, so a type assertion for http.Flusher sees the wrapper
	// and fails -- which silently turned the data plane's per-chunk flush into
	// a no-op and made tunnelled event streams arrive in one batch, in the
	// running server only.
	rec := httptest.NewRecorder()
	lrw := &loggingResponseWriter{ResponseWriter: rec, status: 200}

	if err := http.NewResponseController(lrw).Flush(); err != nil {
		t.Fatalf("flush through the wrapper: %v", err)
	}
	if !rec.Flushed {
		t.Fatal("the flush did not reach the underlying writer")
	}
}

func TestLoggingResponseWriterStillRecords(t *testing.T) {
	// Unwrapping must not cost the wrapper its own job.
	rec := httptest.NewRecorder()
	lrw := &loggingResponseWriter{ResponseWriter: rec, status: 200}
	lrw.WriteHeader(503)
	if _, err := lrw.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if lrw.status != 503 {
		t.Errorf("status = %d, want 503", lrw.status)
	}
	if lrw.bytes != 5 {
		t.Errorf("bytes = %d, want 5", lrw.bytes)
	}
}
