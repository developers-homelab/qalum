package routing

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/ratelimit"
)

// ratelimit_itest_test.go covers SEC-004 at the data plane.
//
// The limiter package existed with its own passing tests and no caller
// anywhere outside them. Against the deployed server, forty consecutive
// requests for distinct non-existent prefixes were all answered 404 at full
// speed -- a free oracle for walking the prefix space, which is the only
// guessable part of a Tunnel Host.

func unknownPrefixPlane(t *testing.T, limit *ratelimit.Limiter) http.Handler {
	t.Helper()
	resolver := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "default", Host: "tunnel.example.com"},
	})
	dp := &DataPlane{
		Resolver:           resolver,
		Prefixes:           NewPrefixAllocator(IsReservedStub, time.Minute, false),
		MuxFor:             func(string) wireMux { return nil },
		RespHeaderTO:       time.Second,
		UnknownPrefixLimit: limit,
		ClientKey:          func(r *http.Request) string { return r.RemoteAddr },
	}
	return dp.ServeTunnel("nope")
}

func probe(t *testing.T, h http.Handler, from string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "nope.tunnel.example.com"
	req.RemoteAddr = from
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr.Code
}

func TestUnknownPrefixProbingIsThrottled(t *testing.T) {
	h := unknownPrefixPlane(t, ratelimit.New(5, time.Minute))

	for i := 0; i < 5; i++ {
		if code := probe(t, h, "198.51.100.7"); code != http.StatusNotFound {
			t.Fatalf("probe %d = %d, want 404 while inside the window", i, code)
		}
	}
	if code := probe(t, h, "198.51.100.7"); code != http.StatusTooManyRequests {
		t.Fatalf("probe past the limit = %d, want 429", code)
	}
}

func TestThrottledProbeCarriesRetryAfter(t *testing.T) {
	h := unknownPrefixPlane(t, ratelimit.New(1, time.Minute))
	_ = probe(t, h, "198.51.100.7")

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "nope.tunnel.example.com"
	req.RemoteAddr = "198.51.100.7"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rr.Code)
	}
	if rr.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After on a throttled response")
	}
	if rr.Header().Get("X-Qalum-Request-Id") == "" {
		t.Error("no X-Qalum-Request-Id on a throttled response (ERR-003)")
	}
}

func TestThrottlingIsPerSource(t *testing.T) {
	// One noisy source must not deny the tunnel domain to everyone else.
	h := unknownPrefixPlane(t, ratelimit.New(2, time.Minute))
	for i := 0; i < 3; i++ {
		_ = probe(t, h, "198.51.100.7")
	}
	if code := probe(t, h, "203.0.113.9"); code != http.StatusNotFound {
		t.Fatalf("a second source got %d, want 404; the limit is not per-source", code)
	}
}

func TestKnownPrefixIsNotThrottled(t *testing.T) {
	// The limit exists to make enumeration impractical, not to cap traffic to
	// a tunnel that exists.
	resolver := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "default", Host: "tunnel.example.com"},
	})
	prefixes := NewPrefixAllocator(IsReservedStub, time.Minute, false)
	if _, err := prefixes.Allocate("cred", "principal", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("allocate: %v", err)
	}
	dp := &DataPlane{
		Resolver:           resolver,
		Prefixes:           prefixes,
		MuxFor:             func(string) wireMux { return nil },
		RespHeaderTO:       time.Second,
		UnknownPrefixLimit: ratelimit.New(1, time.Minute),
		ClientKey:          func(r *http.Request) string { return r.RemoteAddr },
	}
	h := dp.ServeTunnel("demo")

	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = "demo.tunnel.example.com"
		req.RemoteAddr = "198.51.100.7"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d to an allocated prefix was throttled", i)
		}
	}
}

func TestNilLimiterAllowsEverything(t *testing.T) {
	// A deployment that has not configured throttling must still serve.
	h := unknownPrefixPlane(t, nil)
	for i := 0; i < 20; i++ {
		if code := probe(t, h, "198.51.100.7"); code != http.StatusNotFound {
			t.Fatalf("probe %d = %d, want 404 with no limiter configured", i, code)
		}
	}
}
