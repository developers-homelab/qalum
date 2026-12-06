package routing

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

// data_plane_test.go covers the public request path: the 404/503/502/504
// mapping (ERR-001, ERR-002, HM-007, HM-017), header hygiene before
// forwarding (HH-001, HH-004), cookie scope (SEC-003), and the error-document
// contract (ERR-003, ERR-004, ERR-005).

// fakeMux stands in for a live tunnel's wire mux.
type fakeMux struct {
	mu      sync.Mutex
	sent    []wire.Frame
	mux     *wire.Mux
	openErr error
	sendErr error
	// respond, when set, is called with the request frame so a test can script
	// the client's reply.
	respond func(m *fakeMux, f wire.Frame)
	// respondOnEnd, when set, is called with the frame that ends the request
	// body: an application that answers only once it has the whole body.
	respondOnEnd func(m *fakeMux, f wire.Frame)
}

func newFakeMux() *fakeMux {
	f := &fakeMux{}
	f.mux = wire.NewMux(func(fr wire.Frame) error {
		f.mu.Lock()
		f.sent = append(f.sent, keepFrame(fr))
		f.mu.Unlock()
		if f.sendErr != nil {
			return f.sendErr
		}
		if f.respond != nil && fr.T == wire.TypeReq {
			go f.respond(f, fr)
		}
		return nil
	})
	return f
}

func (f *fakeMux) OpenStream(ctx context.Context, sid string) (*wire.Stream, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}
	s := f.mux.Open(sid)
	f.mux.Register(s)
	return s, nil
}

// keepFrame copies a frame's body chunk: Send lends Data for the call, and
// the data plane reads the next chunk into the same buffer.
func keepFrame(fr wire.Frame) wire.Frame {
	fr.Data = append([]byte(nil), fr.Data...)
	return fr
}

func (f *fakeMux) Send(fr wire.Frame) error {
	f.mu.Lock()
	f.sent = append(f.sent, keepFrame(fr))
	f.mu.Unlock()
	if f.sendErr != nil {
		return f.sendErr
	}
	if f.respond != nil && fr.T == wire.TypeReq {
		go f.respond(f, fr)
	}
	if f.respondOnEnd != nil && fr.T == wire.TypeBody && fr.End {
		go f.respondOnEnd(f, fr)
	}
	return nil
}

func (f *fakeMux) requestFrame() (wire.Frame, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, fr := range f.sent {
		if fr.T == wire.TypeReq {
			return fr, true
		}
	}
	return wire.Frame{}, false
}

// replyOK scripts a 200 response with the given headers and body, one value
// per header. replyHeaders takes a header block that repeats a field.
func replyOK(status int, headers map[string]string, body string) func(*fakeMux, wire.Frame) {
	h := map[string][]string{}
	for k, v := range headers {
		h[k] = []string{v}
	}
	return replyHeaders(status, h, body)
}

// replyHeaders scripts a response whose header block may repeat a field.
func replyHeaders(status int, headers map[string][]string, body string) func(*fakeMux, wire.Frame) {
	return func(m *fakeMux, req wire.Frame) {
		m.mux.Deliver(wire.Frame{T: wire.TypeResp, SID: req.SID, Status: status, H: headers})
		if body != "" {
			m.mux.Deliver(wire.Frame{T: wire.TypeBody, SID: req.SID, Data: []byte(body)})
		}
		m.mux.Deliver(wire.Frame{T: wire.TypeBody, SID: req.SID, End: true})
	}
}

func newDataPlane(t *testing.T, grace time.Duration) (*DataPlane, *PrefixAllocator, map[string]wireMux) {
	t.Helper()
	alloc := NewPrefixAllocator(
		func(p string) bool { return IsReserved(p, DefaultReservedLabels()) },
		grace, false,
	)
	muxes := map[string]wireMux{}
	dp := &DataPlane{
		Resolver: NewResolver(
			ControlHost{Host: "control.example.com"},
			[]Domain{{ID: "default", Host: "tunnel.example.com"}},
		),
		Prefixes:     alloc,
		MuxFor:       func(prefix string) wireMux { return muxes[prefix] },
		RespHeaderTO: 2 * time.Second,
	}
	return dp, alloc, muxes
}

func serve(dp *DataPlane, prefix string, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	dp.ServeTunnel(prefix).ServeHTTP(rec, r)
	return rec
}

// serveAborting is serve for a response that may be ended abnormally. A
// handler aborts by panicking with http.ErrAbortHandler, which net/http turns
// into a broken connection; a recorder would just pass the panic on.
func serveAborting(dp *DataPlane, prefix string, r *http.Request) (rec *httptest.ResponseRecorder, aborted bool) {
	rec = httptest.NewRecorder()
	defer func() {
		if p := recover(); p != nil {
			if p != http.ErrAbortHandler {
				panic(p)
			}
			aborted = true
		}
	}()
	dp.ServeTunnel(prefix).ServeHTTP(rec, r)
	return rec, false
}

func tunnelRequest() *http.Request {
	return httptest.NewRequest(http.MethodGet, "http://demo.tunnel.example.com/path?q=1", nil)
}

// --- ERR-001: status mapping ---

func TestUnknownPrefixReturns404Unit(t *testing.T) {
	// HM-007: no match means 404, never a fall-through to a default tunnel.
	dp, _, _ := newDataPlane(t, time.Minute)
	rec := serve(dp, "no-such-prefix", tunnelRequest())

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestPrefixInGraceReturns503WithRetryAfterUnit(t *testing.T) {
	// HM-017 / ERR-001: the prefix exists and is expected to return. Reporting
	// 404 would send the caller looking for a configuration error.
	dp, alloc, _ := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.Release("demo", "cred-a")

	rec := serve(dp, "demo", tunnelRequest())
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After on a 503 (ERR-001)")
	}
}

func TestGraceRetryAfterReflectsTheGracePeriod(t *testing.T) {
	// A Retry-After that outlives the grace window tells the caller to wait
	// longer than the tunnel will actually take to come back, and one that is
	// too short invites a retry storm.
	dp, alloc, _ := newDataPlane(t, 5*time.Second)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.Release("demo", "cred-a")

	rec := serve(dp, "demo", tunnelRequest())
	if got := rec.Header().Get("Retry-After"); got != "5" {
		t.Fatalf("Retry-After = %q, want 5 to match the configured grace period", got)
	}
}

func TestLivePrefixWithoutAChannelReturns502(t *testing.T) {
	// ERR-002: the distinction between "developer's laptop is closed" (503)
	// and "developer's app crashed" (502) has to be visible from outside.
	dp, alloc, _ := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})

	rec := serve(dp, "demo", tunnelRequest())
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
}

func TestNoResponseHeadersReturns504(t *testing.T) {
	// LIM-004 / ERR-001: the per-request header timeout must be shorter than
	// the edge proxy's, so QALUM's error reaches the caller.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	m := newFakeMux() // never responds
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	muxes["demo"] = m
	dp.RespHeaderTO = 100 * time.Millisecond

	rec := serve(dp, "demo", tunnelRequest())
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", rec.Code)
	}
}

func TestSuccessfulForwardReturnsTheUpstreamResponse(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(201, map[string]string{"Content-Type": "text/plain"}, "hello from upstream")
	muxes["demo"] = m

	rec := serve(dp, "demo", tunnelRequest())
	if rec.Code != 201 {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if got := rec.Body.String(); got != "hello from upstream" {
		t.Fatalf("body = %q", got)
	}
	if rec.Header().Get("Content-Type") != "text/plain" {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
}

func TestStreamOpenFailureReturns502(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.openErr = io.ErrClosedPipe
	muxes["demo"] = m

	rec := serve(dp, "demo", tunnelRequest())
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
}

// --- ERR-003/004/005: error documents ---

func TestErrorResponsesCarryTheRequestID(t *testing.T) {
	// ERR-003: the correlation identifier must appear in both the header and
	// the body, or a user reporting an error has nothing to quote.
	dp, _, _ := newDataPlane(t, time.Minute)
	rec := serve(dp, "no-such-prefix", tunnelRequest())

	header := rec.Header().Get("X-Qalum-Request-Id")
	if header == "" {
		t.Fatal("no X-Qalum-Request-Id header on an error response")
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("error document is not JSON: %v (%s)", err, rec.Body.String())
	}
	got, _ := doc["request_id"].(string)
	if got == "" {
		t.Fatalf("error document has no request_id field (ERR-003/ERR-005): %s", rec.Body.String())
	}
	if got != header {
		t.Fatalf("request_id in body (%q) differs from the header (%q)", got, header)
	}
}

func TestErrorDocumentsAreContentNegotiated(t *testing.T) {
	// ERR-005: application/json when the request prefers JSON, text/html
	// otherwise. A browser hitting a dead tunnel should not get raw JSON.
	dp, _, _ := newDataPlane(t, time.Minute)

	req := tunnelRequest()
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec := serve(dp, "no-such-prefix", req)

	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q for an Accept of text/html, want text/html (ERR-005)", ct)
	}
}

func TestJSONErrorDocumentHasTheRequiredFields(t *testing.T) {
	// ERR-005: the JSON form MUST include at minimum error, code, request_id.
	dp, _, _ := newDataPlane(t, time.Minute)
	req := tunnelRequest()
	req.Header.Set("Accept", "application/json")
	rec := serve(dp, "no-such-prefix", req)

	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	for _, field := range []string{"error", "code", "request_id"} {
		if _, ok := doc[field]; !ok {
			t.Errorf("error document has no %q field (ERR-005): %s", field, rec.Body.String())
		}
	}
}

func TestErrorDocumentsDoNotDiscloseInternals(t *testing.T) {
	// ERR-004: error documents must not disclose internal listener addresses
	// or software details.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.openErr = &addressError{addr: "127.0.0.1:41235"}
	muxes["demo"] = m

	rec := serve(dp, "demo", tunnelRequest())
	if strings.Contains(rec.Body.String(), "127.0.0.1:41235") {
		t.Fatalf("error document discloses an internal address (ERR-004): %s", rec.Body.String())
	}
}

type addressError struct{ addr string }

func (e *addressError) Error() string { return "dial tcp " + e.addr + ": connection refused" }

// --- HH-001/HH-004: header hygiene ---

func forwardAndCaptureRequest(t *testing.T, mutate func(*http.Request)) wire.Frame {
	t.Helper()
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{}, "ok")
	muxes["demo"] = m

	req := tunnelRequest()
	mutate(req)
	serve(dp, "demo", req)

	fr, ok := m.requestFrame()
	if !ok {
		t.Fatal("no request frame was sent to the client")
	}
	return fr
}

func TestReservedHeadersAreStrippedBeforeForwarding(t *testing.T) {
	// HH-001: inbound X-Qalum-* headers are QALUM's own signalling and
	// must never reach the tunnelled application.
	fr := forwardAndCaptureRequest(t, func(r *http.Request) {
		r.Header.Set("X-Qalum-Request-Id", "forged")
		r.Header.Set("X-Qalum-Principal", "admin")
	})
	for k := range fr.H {
		if strings.HasPrefix(http.CanonicalHeaderKey(k), "X-Qalum-") {
			t.Errorf("reserved header %q reached the tunnelled app (HH-001)", k)
		}
	}
}

func TestHopByHopHeadersAreRemoved(t *testing.T) {
	// HH-004: RFC 9110 §7.6.1 hop-by-hop headers.
	fr := forwardAndCaptureRequest(t, func(r *http.Request) {
		for _, k := range []string{
			"Keep-Alive", "Te", "Trailer", "Transfer-Encoding",
			"Proxy-Authenticate", "Proxy-Authorization",
		} {
			r.Header.Set(k, "value")
		}
	})
	for _, k := range []string{
		"Keep-Alive", "Te", "Trailer", "Transfer-Encoding",
		"Proxy-Authenticate", "Proxy-Authorization", "Connection", "Upgrade",
	} {
		if _, ok := fr.H[k]; ok {
			t.Errorf("hop-by-hop header %q was forwarded (HH-004)", k)
		}
	}
}

func TestHeadersNamedInConnectionAreRemoved(t *testing.T) {
	// HH-004: "plus any header named in Connection". A proxy that forwards a
	// connection-scoped header turns it into an end-to-end one.
	fr := forwardAndCaptureRequest(t, func(r *http.Request) {
		r.Header.Set("Connection", "X-Custom-Hop, X-Another-Hop")
		r.Header.Set("X-Custom-Hop", "value")
		r.Header.Set("X-Another-Hop", "value")
	})
	for _, k := range []string{"X-Custom-Hop", "X-Another-Hop"} {
		if _, ok := fr.H[k]; ok {
			t.Errorf("%q was named in Connection but still forwarded (HH-004)", k)
		}
	}
}

func TestOrdinaryHeadersAreForwarded(t *testing.T) {
	fr := forwardAndCaptureRequest(t, func(r *http.Request) {
		r.Header.Set("Accept", "text/html")
		r.Header.Set("User-Agent", "curl/8.0")
	})
	if fr.Header().Get("Accept") != "text/html" {
		t.Errorf("Accept = %q, want it forwarded", fr.Header().Get("Accept"))
	}
	if fr.Header().Get("User-Agent") != "curl/8.0" {
		t.Errorf("User-Agent = %q, want it forwarded", fr.Header().Get("User-Agent"))
	}
}

func TestEveryValueOfARepeatedHeaderIsForwardedInOrder(t *testing.T) {
	// A caller's second Cookie or Accept line is as much its request as the
	// first; protocol 1 forwarded vs[0] and dropped the rest. A reserved
	// header stays out however many lines it arrives on (HH-001).
	fr := forwardAndCaptureRequest(t, func(r *http.Request) {
		r.Header.Add("Cookie", "a=1")
		r.Header.Add("Cookie", "b=2")
		r.Header.Add("Accept", "text/html")
		r.Header.Add("Accept", "application/json")
		r.Header.Add("X-Qalum-Forged", "one")
		r.Header.Add("X-Qalum-Forged", "two")
	})
	h := fr.Header()
	for name, want := range map[string][]string{
		"Cookie": {"a=1", "b=2"},
		"Accept": {"text/html", "application/json"},
	} {
		if !slices.Equal(h.Values(name), want) {
			t.Errorf("%s = %q, want %q", name, h.Values(name), want)
		}
	}
	if v := h.Values("X-Qalum-Forged"); len(v) != 0 {
		t.Errorf("X-Qalum-Forged = %q, want it stripped (HH-001)", v)
	}
}

func TestAForwardedChainOnSeveralLinesIsJoinedBeforeTheHop(t *testing.T) {
	// Some proxies add their own X-Forwarded-For line instead of extending
	// the existing one. The later lines are the hops nearest to us -- the
	// ones an application trusts -- and protocol 1 dropped exactly those,
	// leaving the caller's own claim next to our hop.
	fr := forwardAndCaptureRequest(t, func(r *http.Request) {
		r.RemoteAddr = "10.0.0.5:4321"
		r.Header.Add("X-Forwarded-For", "203.0.113.9")
		r.Header.Add("X-Forwarded-For", "198.51.100.7")
	})
	if got := fr.Header().Values("X-Forwarded-For"); !slices.Equal(got, []string{"203.0.113.9, 198.51.100.7, 10.0.0.5"}) {
		t.Fatalf("X-Forwarded-For = %q, want one chain with every line and then our hop", got)
	}
}

func TestEveryValueOfARepeatedResponseHeaderReachesTheCaller(t *testing.T) {
	// Two cookies are two Set-Cookie lines and cannot be joined; two CSP
	// lines are two policies the browser enforces. SEC-003 judges each
	// cookie on its own -- the widening one here is not the first -- and
	// HH-002 removes a reserved header whatever its line count.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyHeaders(200, map[string][]string{
		"Set-Cookie": {
			"sessionid=S1; Path=/; HttpOnly",
			"wide=1; Domain=tunnel.example.com; Path=/",
			"csrftoken=C1; Expires=Wed, 21 Oct 2026 07:28:00 GMT; Path=/",
		},
		"Content-Security-Policy": {"default-src 'self'", "frame-ancestors 'none'"},
		"Cache-Control":           {"no-cache", "no-store"},
		"X-Qalum-Request-Id":      {"forged-1", "forged-2"},
	}, "ok")
	muxes["demo"] = m

	rec := serve(dp, "demo", tunnelRequest())
	for name, want := range map[string][]string{
		"Set-Cookie": {
			"sessionid=S1; Path=/; HttpOnly",
			"wide=1; Path=/",
			"csrftoken=C1; Expires=Wed, 21 Oct 2026 07:28:00 GMT; Path=/",
		},
		"Content-Security-Policy": {"default-src 'self'", "frame-ancestors 'none'"},
		"Cache-Control":           {"no-cache", "no-store"},
	} {
		if got := rec.Header().Values(name); !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, v := range rec.Header().Values("X-Qalum-Request-Id") {
		if strings.HasPrefix(v, "forged") {
			t.Errorf("X-Qalum-Request-Id carries the app's %q (HH-002)", v)
		}
	}
}

func TestEffectiveAuthorityIsForwardedAsHost(t *testing.T) {
	// HH-003: the server MUST forward the normalised effective authority to
	// the tunnelled application as Host. Without it the app cannot build
	// absolute URLs, and CD-003's rewriting has nothing to rewrite to.
	fr := forwardAndCaptureRequest(t, func(r *http.Request) {
		r.Host = "demo.tunnel.example.com"
	})
	if fr.Header().Get("Host") == "" {
		t.Fatal("the effective authority was not forwarded as Host (HH-003)")
	}
	if fr.Header().Get("Host") != "demo.tunnel.example.com" {
		t.Fatalf("Host = %q, want demo.tunnel.example.com", fr.Header().Get("Host"))
	}
}

func TestForwardedChainIsAppendedNotReplaced(t *testing.T) {
	// HH-003: the server appends its own hop rather than replacing the chain,
	// so the app can still see the originating address.
	fr := forwardAndCaptureRequest(t, func(r *http.Request) {
		r.Header.Set("X-Forwarded-For", "203.0.113.9")
	})
	got := fr.Header().Get("X-Forwarded-For")
	if got == "" {
		t.Fatal("no forwarded chain reached the tunnelled app (HH-003)")
	}
	if !strings.Contains(got, "203.0.113.9") {
		t.Fatalf("X-Forwarded-For = %q, want the existing chain preserved", got)
	}
	if !strings.Contains(got, ",") {
		t.Fatalf("X-Forwarded-For = %q, want the server's own hop appended", got)
	}
}

func TestRequestMethodPathAndQueryAreForwarded(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{}, "ok")
	muxes["demo"] = m

	req := httptest.NewRequest(http.MethodPost, "http://demo.tunnel.example.com/api/items?page=2", strings.NewReader("payload"))
	serve(dp, "demo", req)

	fr, ok := m.requestFrame()
	if !ok {
		t.Fatal("no request frame")
	}
	if fr.Method != http.MethodPost {
		t.Errorf("method = %q", fr.Method)
	}
	if fr.Path != "/api/items" {
		t.Errorf("path = %q", fr.Path)
	}
	if fr.Query != "page=2" {
		t.Errorf("query = %q", fr.Query)
	}
}

// --- HH-002 / SEC-003: response hygiene ---

func TestAppSuppliedQalumHeadersAreStripped(t *testing.T) {
	// HH-002: a tunnelled app is untrusted and must not set QALUM
	// signalling headers the server itself observes.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{"X-Qalum-Request-Id": "forged-by-app"}, "ok")
	muxes["demo"] = m

	rec := serve(dp, "demo", tunnelRequest())
	if rec.Header().Get("X-Qalum-Request-Id") == "forged-by-app" {
		t.Fatal("the tunnelled app overwrote a QALUM header (HH-002)")
	}
}

func TestWideningCookieDomainIsStripped(t *testing.T) {
	// SEC-003: sibling tunnels share a registrable domain, so a cookie scoped
	// to the parent is readable by every other tunnel.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{
		"Set-Cookie": "session=abc; Domain=tunnel.example.com; Path=/; HttpOnly",
	}, "ok")
	muxes["demo"] = m

	rec := serve(dp, "demo", tunnelRequest())
	got := rec.Header().Get("Set-Cookie")
	if strings.Contains(strings.ToLower(got), "domain=") {
		t.Fatalf("Set-Cookie = %q, want the widening Domain attribute stripped (SEC-003)", got)
	}
	if !strings.Contains(got, "session=abc") || !strings.Contains(got, "HttpOnly") {
		t.Fatalf("Set-Cookie = %q, want the rest of the cookie preserved", got)
	}
}

func TestHostScopedCookieIsLeftAlone(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = replyOK(200, map[string]string{
		"Set-Cookie": "session=abc; Path=/; HttpOnly",
	}, "ok")
	muxes["demo"] = m

	rec := serve(dp, "demo", tunnelRequest())
	if got := rec.Header().Get("Set-Cookie"); got != "session=abc; Path=/; HttpOnly" {
		t.Fatalf("Set-Cookie = %q, want it unchanged", got)
	}
}

func TestStripDomainAttrVariants(t *testing.T) {
	for name, tc := range map[string]struct {
		cookie, host, want string
	}{
		"no domain":        {"a=b; Path=/", "demo.tunnel.example.com", "a=b; Path=/"},
		"matching host":    {"a=b; Domain=demo.tunnel.example.com", "demo.tunnel.example.com", "a=b; Domain=demo.tunnel.example.com"},
		"widening parent":  {"a=b; Domain=tunnel.example.com; Path=/", "demo.tunnel.example.com", "a=b; Path=/"},
		"leading dot":      {"a=b; Domain=.tunnel.example.com", "demo.tunnel.example.com", "a=b"},
		"domain last":      {"a=b; Path=/; Domain=tunnel.example.com", "demo.tunnel.example.com", "a=b; Path=/"},
		"case insensitive": {"a=b; domain=tunnel.example.com; Path=/", "demo.tunnel.example.com", "a=b; Path=/"},
		"only domain":      {"Domain=tunnel.example.com", "demo.tunnel.example.com", ""},
	} {
		if got := stripDomainAttr(tc.cookie, tc.host); got != tc.want {
			t.Errorf("%s: stripDomainAttr(%q) = %q, want %q", name, tc.cookie, got, tc.want)
		}
	}
}

// brokenBody is an upload that stops partway: the caller went away, or the
// connection failed under it.
type brokenBody struct {
	sent bool
	err  error
}

func (b *brokenBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, "partial"), nil
	}
	return 0, b.err
}

func TestABodyThatBreaksOffEndsTheStreamAbnormally(t *testing.T) {
	// A caller that disconnects mid-upload leaves net/http reporting
	// io.ErrUnexpectedEOF. Forwarding that as the end of the body handed the
	// application 10 bytes of a declared 100000 as a complete request -- and a
	// request it then acted on. An End says the body is whole; this one is not.
	for name, readErr := range map[string]error{
		"caller went away": io.ErrUnexpectedEOF,
		"read failed":      errors.New("connection reset by peer"),
	} {
		t.Run(name, func(t *testing.T) {
			dp, alloc, muxes := newDataPlane(t, time.Minute)
			if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
				t.Fatalf("Allocate: %v", err)
			}
			alloc.AttachChannel("demo", "cred-a", stubChannel{})
			m := newFakeMux() // never answers
			muxes["demo"] = m
			dp.RespHeaderTO = 50 * time.Millisecond

			req := httptest.NewRequest(http.MethodPost, "http://demo.tunnel.example.com/upload",
				&brokenBody{err: readErr})
			serve(dp, "demo", req)

			m.mu.Lock()
			defer m.mu.Unlock()
			var aborted bool
			for _, fr := range m.sent {
				if fr.T == wire.TypeBody && fr.End {
					t.Fatal("a body that broke off was forwarded as complete")
				}
				if fr.T == wire.TypeErr {
					aborted = true
				}
			}
			if !aborted {
				t.Fatal("no err frame told the client the body broke off; its upstream request is left waiting for the rest")
			}
		})
	}
}

func TestAResponseThatBreaksOffIsAborted(t *testing.T) {
	// ERR-006: the status line is already on its way when the application's
	// response breaks off, so the only honest report left is a broken
	// stream. Returning normally ended a chunked response cleanly, and the
	// caller took the part it got for the whole answer.
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = func(mm *fakeMux, req wire.Frame) {
		mm.mux.Deliver(wire.Frame{T: wire.TypeResp, SID: req.SID, Status: 200, H: map[string][]string{}})
		mm.mux.Deliver(wire.Frame{T: wire.TypeBody, SID: req.SID, Data: []byte("partial")})
		mm.mux.Deliver(wire.Frame{T: wire.TypeErr, SID: req.SID})
	}
	muxes["demo"] = m

	rec, aborted := serveAborting(dp, "demo", tunnelRequest())
	if !aborted {
		t.Fatalf("a response that broke off after %q ended normally (ERR-006)", rec.Body.String())
	}
}

func TestResponseBodyIsStreamedBack(t *testing.T) {
	dp, alloc, muxes := newDataPlane(t, time.Minute)
	if _, err := alloc.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	alloc.AttachChannel("demo", "cred-a", stubChannel{})
	m := newFakeMux()
	m.respond = func(mm *fakeMux, req wire.Frame) {
		mm.mux.Deliver(wire.Frame{T: wire.TypeResp, SID: req.SID, Status: 200, H: map[string][]string{}})
		for i := 0; i < 4; i++ {
			mm.mux.Deliver(wire.Frame{T: wire.TypeBody, SID: req.SID, Data: []byte("chunk")})
		}
		mm.mux.Deliver(wire.Frame{T: wire.TypeBody, SID: req.SID, End: true})
	}
	muxes["demo"] = m

	rec := serve(dp, "demo", tunnelRequest())
	if got := rec.Body.String(); got != "chunkchunkchunkchunk" {
		t.Fatalf("body = %q", got)
	}
}

// --- helpers ---

// stubChannel satisfies identity.Channel for AttachChannel.
type stubChannel struct{}

func (stubChannel) CredentialID() string              { return "cred-a" }
func (stubChannel) PrincipalID() string               { return "p1" }
func (stubChannel) Close(reason identity.CloseReason) {}

func TestNewSIDIsUniqueAndShort(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 256; i++ {
		sid := newSID()
		if len(sid) != 12 {
			t.Fatalf("sid length = %d, want 12", len(sid))
		}
		if seen[sid] {
			t.Fatal("stream id collided")
		}
		seen[sid] = true
	}
}
