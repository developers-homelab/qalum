package routing

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// forward_meta_test.go covers the HM-015 Retry-After hint, the HH-003
// forwarded metadata helpers, and the LIM-001 response body cap.

// --- HM-015: Retry-After derives from the grace window ---

func TestRetryAfterRoundsUpToAWholeSecond(t *testing.T) {
	// Retry-After is expressed in seconds. A 1500ms grace rounded down to 1
	// would send the caller back before the prefix could be live again.
	dp, _, _ := newDataPlane(t, 1500*time.Millisecond)
	if got := dp.retryAfter(); got != "2" {
		t.Fatalf("retryAfter = %q for a 1.5s grace, want 2", got)
	}
}

func TestRetryAfterIsNeverZero(t *testing.T) {
	// A sub-second grace still has to produce a usable hint; "0" invites an
	// immediate retry loop.
	dp, _, _ := newDataPlane(t, time.Millisecond)
	if got := dp.retryAfter(); got == "0" || got == "" {
		t.Fatalf("retryAfter = %q, want at least 1", got)
	}
}

func TestRetryAfterFallsBackWithoutAnAllocator(t *testing.T) {
	dp := &DataPlane{}
	if got := dp.retryAfter(); got != "60" {
		t.Fatalf("retryAfter = %q with no allocator, want the HM-015 default of 60", got)
	}
}

// --- HH-003: forwarded metadata ---

func TestForwardedProtoPrefersATrustedHopsValue(t *testing.T) {
	// A TLS-terminating edge proxy is the only thing that knows the caller
	// used https; the listener behind it sees plain HTTP.
	r := httptest.NewRequest(http.MethodGet, "http://demo.tunnel.example.com/", nil)
	r.Header.Set("X-Forwarded-Proto", "https")
	if got := forwardedProto(r); got != "https" {
		t.Fatalf("forwardedProto = %q, want https", got)
	}
}

func TestForwardedProtoTakesTheFirstHopFromAChain(t *testing.T) {
	// Later entries are hops closer to us; the caller's own scheme is first.
	r := httptest.NewRequest(http.MethodGet, "http://demo.tunnel.example.com/", nil)
	r.Header.Set("X-Forwarded-Proto", "https, http")
	if got := forwardedProto(r); got != "https" {
		t.Fatalf("forwardedProto = %q, want the originating scheme", got)
	}
}

func TestForwardedProtoFallsBackToTheListener(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "http://demo.tunnel.example.com/", nil)
	if got := forwardedProto(r); got != "http" {
		t.Fatalf("forwardedProto = %q, want http for a plain listener", got)
	}
}

func TestClientHopStripsThePort(t *testing.T) {
	// The forwarded chain names addresses, not connections.
	r := httptest.NewRequest(http.MethodGet, "http://demo.tunnel.example.com/", nil)
	r.RemoteAddr = "203.0.113.9:54321"
	if got := clientHop(r); got != "203.0.113.9" {
		t.Fatalf("clientHop = %q, want the address without the port", got)
	}
}

func TestClientHopHandlesAnAddressWithoutAPort(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "http://demo.tunnel.example.com/", nil)
	r.RemoteAddr = "203.0.113.9"
	if got := clientHop(r); got != "203.0.113.9" {
		t.Fatalf("clientHop = %q, want the address as given", got)
	}
	r.RemoteAddr = ""
	if got := clientHop(r); got != "" {
		t.Fatalf("clientHop = %q for an empty RemoteAddr, want empty", got)
	}
}

func TestForwardedMetadataReachesTheApplication(t *testing.T) {
	// HH-003: without the scheme and the originating address, a tunnelled app
	// cannot tell an https caller from an http one or apply its own IP rules.
	fr := forwardAndCaptureRequest(t, func(r *http.Request) {
		r.RemoteAddr = "203.0.113.9:5555"
	})
	if fr.Header().Get("X-Forwarded-Proto") == "" {
		t.Error("no X-Forwarded-Proto reached the application (HH-003)")
	}
	if fr.Header().Get("X-Forwarded-Host") == "" {
		t.Error("no X-Forwarded-Host reached the application (HH-003)")
	}
	if fr.Header().Get("X-Forwarded-For") != "203.0.113.9" {
		t.Errorf("X-Forwarded-For = %q, want the originating address", fr.Header().Get("X-Forwarded-For"))
	}
}

// --- LIM-001: the response body limit ---

func TestResponseBodyIsTruncatedAtTheLimit(t *testing.T) {
	// A tunnelled application is not trusted to be well behaved; an unbounded
	// response ties up the connection indefinitely. The headers are sent by
	// then, so ERR-006 applies too: a response cut at the limit has to end
	// abnormally, or the caller takes the first 8 bytes for the whole answer.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	dp.MaxResponseBody = 8
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{}, strings.Repeat("x", 1024))
	muxes["demo"] = m

	rec, aborted := serveAborting(dp, "demo", tunnelRequest())
	if got := rec.Body.Len(); got > 8 {
		t.Fatalf("response body was %d bytes, want it capped at 8 (LIM-001)", got)
	}
	if !aborted {
		t.Fatal("a response cut off at the limit ended normally (ERR-006)")
	}
}

func TestAResponseExactlyAtTheLimitIsDeliveredWhole(t *testing.T) {
	// The limit is a ceiling, not a trigger: a body of exactly that size has
	// not exceeded it.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	dp.MaxResponseBody = 8
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{}, strings.Repeat("x", 8))
	muxes["demo"] = m

	rec, aborted := serveAborting(dp, "demo", tunnelRequest())
	if aborted {
		t.Fatal("a response exactly at the limit was aborted")
	}
	if got := rec.Body.Len(); got != 8 {
		t.Fatalf("response body was %d bytes, want all 8", got)
	}
}

func TestResponseBodyIsUnboundedWhenNoLimitIsSet(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{}, strings.Repeat("x", 1024))
	muxes["demo"] = m

	rec := serve(dp, "demo", tunnelRequest())
	if rec.Body.Len() != 1024 {
		t.Fatalf("response body was %d bytes, want all 1024 with no limit set", rec.Body.Len())
	}
}
