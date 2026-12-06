package routing

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// request_body_limit_test.go is the LIM-001 regression for request bodies.
//
// The limit was declared in the configuration schema and read by nothing: a
// 40MiB body against a configured 32MiB ceiling reached the upstream whole,
// with the tunnel returning 200. What that ceiling protects is not this
// server -- it is the service on somebody's laptop, which is the layer the
// whole product exists to expose.
//
// The check has to sit past routing: an unknown prefix is 404 (HM-007) and no
// body goes anywhere, so a limit tested against a prefix with no tunnel proves
// nothing. These allocate a real prefix and attach a live mux.

func liveTunnel(t *testing.T, dp *DataPlane, alloc *PrefixAllocator, muxes map[string]wireMux) *fakeMux {
	t.Helper()
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	// A prefix is allocated but not serveable until a channel is attached;
	// without this the data plane answers 503 (HM-017) and never reaches the
	// forwarding path the limit lives on.
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	fm := newFakeMux()
	fm.respond = replyOK(http.StatusOK, map[string]string{"Content-Type": "text/plain"}, "ok")
	muxes["demo"] = fm
	return fm
}

func postBody(n int) *http.Request {
	body := bytes.Repeat([]byte("x"), n)
	r := httptest.NewRequest(http.MethodPost, "http://demo.tunnel.example.com/upload", bytes.NewReader(body))
	r.ContentLength = int64(n)
	return r
}

func TestABodyOverTheLimitIsRefusedWith413(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	dp.MaxRequestBody = 4 << 10
	fm := liveTunnel(t, dp, alloc, muxes)

	rec := serve(dp, "demo", postBody(64<<10))

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("a 64KB body against a 4KB limit returned %d, want 413 (LIM-001, ERR table)", rec.Code)
	}
	// ERR-005: the refusal is the documented error document, not a bare status.
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("error document: %v (body %q)", err, rec.Body.String())
	}
	// The document names the category in "error" and the status in "code".
	if doc["error"] != "request_too_large" {
		t.Errorf("error = %v, want request_too_large (document %v)", doc["error"], doc)
	}
	// And the point of refusing early: nothing was forwarded. A limit that
	// answers 413 after streaming the body to the local service has not
	// protected the thing it exists to protect.
	if _, sent := fm.requestFrame(); sent {
		t.Error("the request was forwarded to the tunnel despite exceeding the limit")
	}
}

func TestABodyUnderTheLimitIsForwarded(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	dp.MaxRequestBody = 1 << 20
	fm := liveTunnel(t, dp, alloc, muxes)

	rec := serve(dp, "demo", postBody(1<<10))

	if rec.Code != http.StatusOK {
		t.Fatalf("a 1KB body against a 1MB limit returned %d, want 200", rec.Code)
	}
	if _, sent := fm.requestFrame(); !sent {
		t.Error("the request was not forwarded")
	}
}

func TestZeroMeansUnbounded(t *testing.T) {
	// A deployment that configures nothing keeps the behaviour it had.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	dp.MaxRequestBody = 0
	liveTunnel(t, dp, alloc, muxes)

	rec := serve(dp, "demo", postBody(256<<10))
	if rec.Code == http.StatusRequestEntityTooLarge {
		t.Error("an unset limit refused a body as too large")
	}
}

func TestAChunkedBodyOverTheLimitIsRefusedWith413(t *testing.T) {
	// When the application has not answered by the time the body runs past
	// the limit, nothing has been sent to the caller yet, so the ERR table's
	// 413 is still possible. Waiting instead gave the caller the response
	// header timeout's 504 -- or, once the client learned to fail the cut-off
	// upload, the 502 of an application whose request broke.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	dp.MaxRequestBody = 4 << 10
	dp.RespHeaderTO = 100 * time.Millisecond
	liveTunnel(t, dp, alloc, muxes).respond = nil // the application never answers

	r := httptest.NewRequest(http.MethodPost, "http://demo.tunnel.example.com/upload",
		bytes.NewReader(bytes.Repeat([]byte("x"), 64<<10)))
	r.ContentLength = -1 // chunked: length unknown
	rec := serve(dp, "demo", r)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("a chunked 64KB body against a 4KB limit returned %d, want 413 (LIM-001, ERR table)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "request_too_large") {
		t.Errorf("body = %q, want the error document", rec.Body.String())
	}
}

// TestTheConfiguredValueReachesTheDataPlane is the cheap check for the whole
// class of defect this file exists for: a configuration key that parses, is
// accepted at startup, and is read by nothing looks -- from outside -- exactly
// like one that works.
func TestTheLimitFieldIsNotIgnoredByForward(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	liveTunnel(t, dp, alloc, muxes)

	dp.MaxRequestBody = 1
	rec := serve(dp, "demo", postBody(1<<10))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("setting MaxRequestBody changed nothing: status %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "request_too_large") {
		t.Errorf("body = %q", rec.Body.String())
	}
}
