package client

import (
	wire "github.com/developers-homelab/qalum/pkg/protocol"
	"strings"
	"testing"
)

// tunnel_test.go covers the client-side obligations of the CLI design:
// CD-001 (upstream TLS verification off by default), CD-002 (dial 127.0.0.1),
// CD-003 (rewrite response headers that leak the local origin), and SEC-005
// (warn on metadata / link-local upstreams).

// --- CD-002: the upstream address ---

func TestUpstreamDialsLoopbackByAddressNotName(t *testing.T) {
	// CD-002: connect to 127.0.0.1, not localhost, to avoid IPv6 resolution
	// ambiguity — a local server bound to IPv4 only is otherwise unreachable
	// half the time.
	got := upstreamBase(Upstream{Port: 3000})
	if !strings.Contains(got, "127.0.0.1") {
		t.Fatalf("upstream = %q, want 127.0.0.1 (CD-002)", got)
	}
	if strings.Contains(got, "localhost") {
		t.Fatalf("upstream = %q, want no localhost (CD-002)", got)
	}
}

func TestUpstreamDefaultsToHTTP(t *testing.T) {
	// §4.2: --service-protocol defaults to http.
	if got := upstreamBase(Upstream{Port: 3000}); got != "http://127.0.0.1:3000" {
		t.Fatalf("upstream = %q, want http://127.0.0.1:3000", got)
	}
}

func TestUpstreamHonoursHTTPS(t *testing.T) {
	if got := upstreamBase(Upstream{Port: 8443, Protocol: "https"}); got != "https://127.0.0.1:8443" {
		t.Fatalf("upstream = %q, want https://127.0.0.1:8443", got)
	}
}

func TestItoa(t *testing.T) {
	for n, want := range map[int]string{0: "0", 1: "1", 80: "80", 3000: "3000", 65535: "65535"} {
		if got := itoa(n); got != want {
			t.Errorf("itoa(%d) = %q, want %q", n, got, want)
		}
	}
}

// --- SEC-005: sensitive upstreams ---

func TestSensitiveUpstreamDetection(t *testing.T) {
	// SEC-005: the client chooses the target, so the client is where the
	// warning belongs. A tunnel to the metadata endpoint publishes cloud
	// credentials.
	for host, want := range map[string]bool{
		"169.254.169.254": true,
		"169.254.1.1":     true,
		"fe80::1":         true,
		"localhost":       false,
		"127.0.0.1":       false,
		"":                false,
		"example.com":     false,
	} {
		if got := isSensitiveUpstream(host); got != want {
			t.Errorf("isSensitiveUpstream(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestSensitiveUpstreamCoversTheWholeLinkLocalRange(t *testing.T) {
	// fe80::/10 spans fe80 through febf; a check that lists only a few
	// prefixes leaves the rest of the range unwarned.
	for _, host := range []string{"fe80::1", "fe9f::1", "feaf::1", "febf::1"} {
		if !isSensitiveUpstream(host) {
			t.Errorf("isSensitiveUpstream(%q) = false; %q is inside fe80::/10 (SEC-005)", host, host)
		}
	}
}

// --- CD-003: response rewriting ---

func TestLocationRewriteTargetsThePublicHost(t *testing.T) {
	// CD-003: `http(s)://(localhost|127.0.0.1)(:port)?/…` becomes
	// `https://<public-host>/…`. A third-party client omitting this produces
	// broken redirects, which is why the design wants it in the spec.

	for _, in := range []string{
		"http://localhost:3000/dashboard",
		"https://localhost/dashboard",
		"http://127.0.0.1:3000/dashboard",
		"https://127.0.0.1/dashboard",
	} {
		got := rewriteLocalURL(in, publicHost)
		if got != "https://demo.tunnel.example.com/dashboard" {
			t.Errorf("rewriteLocalURL(%q) = %q, want https://demo.tunnel.example.com/dashboard", in, got)
		}
	}
}

func TestLocationRewriteWithoutAPublicHostDoesNotInventOne(t *testing.T) {
	// CD-003's form is https://<public-host>/…, and the client can only
	// produce it once the server has told it what its public host is. With no
	// host known the honest output is a path a browser resolves against the
	// public host itself -- emitting an absolute URL here would mean guessing
	// an authority, and the guess would point the caller at its own loopback.
	// The case is a backstop: the alloc frame carries the host in practice,
	// which TestTunnelLearnsItsPublicHostFromTheAllocFrame covers.

	got := rewriteLocalURL("http://localhost:3000/dashboard", "")
	if strings.Contains(got, "localhost") || strings.Contains(got, "127.0.0.1") {
		t.Fatalf("rewriteLocalURL = %q, want the local origin gone (CD-003)", got)
	}
	if got != "/dashboard" {
		t.Fatalf("rewriteLocalURL = %q, want the path alone when no public host is known", got)
	}
}

func TestLocationRewriteLeavesForeignURLsAlone(t *testing.T) {
	for _, in := range []string{
		"https://example.com/elsewhere",
		"/already-relative",
		"http://192.168.1.5:3000/other-host",
	} {
		if got := rewriteLocalURL(in, publicHost); got != in {
			t.Errorf("rewriteLocalURL(%q) = %q, want it unchanged", in, got)
		}
	}
}

func TestLocationRewriteHandlesARootRedirect(t *testing.T) {
	if got := rewriteLocalURL("http://localhost:3000", publicHost); got != "https://demo.tunnel.example.com/" {
		t.Fatalf("rewriteLocalURL = %q, want the root path preserved", got)
	}
}

func TestRefreshHeaderURLIsRewritten(t *testing.T) {
	got := rewriteHeader("Refresh", "5;url=http://localhost:3000/next", publicHost)
	if got != "5;url=https://demo.tunnel.example.com/next" {
		t.Fatalf("Refresh = %q", got)
	}
}

func TestRefreshHeaderWithoutAURLIsUnchanged(t *testing.T) {
	if got := rewriteHeader("Refresh", "5", publicHost); got != "5" {
		t.Fatalf("Refresh = %q, want it unchanged", got)
	}
}

func TestRewriteHeaderIsCaseInsensitive(t *testing.T) {
	// Header names arrive in whatever case the upstream used.
	for _, key := range []string{"Location", "location", "LOCATION"} {
		got := rewriteHeader(key, "http://localhost:3000/x", publicHost)
		if !strings.Contains(got, "demo.tunnel.example.com") {
			t.Errorf("rewriteHeader(%q) = %q, want the rewrite applied", key, got)
		}
	}
}

func TestUnrelatedHeadersAreUntouched(t *testing.T) {
	for _, key := range []string{"Content-Type", "ETag", "Cache-Control"} {
		if got := rewriteHeader(key, "http://localhost:3000/x", publicHost); got != "http://localhost:3000/x" {
			t.Errorf("rewriteHeader(%q) rewrote a header CD-003 does not name: %q", key, got)
		}
	}
}

// --- CD-003: Set-Cookie ---

func TestSetCookieDropsALocalhostDomain(t *testing.T) {
	// CD-003: drop a Domain= attribute naming localhost or 127.0.0.1. Left in
	// place, the browser rejects the cookie outright on the public host.
	got := rewriteSetCookie("session=abc; Domain=localhost; Path=/; HttpOnly")
	if strings.Contains(strings.ToLower(got), "domain=") {
		t.Fatalf("Set-Cookie = %q, want the Domain attribute dropped", got)
	}
	if !strings.Contains(got, "session=abc") || !strings.Contains(got, "HttpOnly") {
		t.Fatalf("Set-Cookie = %q, want the rest of the cookie preserved", got)
	}
}

func TestSetCookieDropsALoopbackDomain(t *testing.T) {
	got := rewriteSetCookie("session=abc; Domain=127.0.0.1; Path=/")
	if strings.Contains(strings.ToLower(got), "domain=") {
		t.Fatalf("Set-Cookie = %q, want the Domain attribute dropped", got)
	}
}

func TestSetCookieDomainMatchIsCaseInsensitive(t *testing.T) {
	// Attribute names are case-insensitive in RFC 6265, and real servers emit
	// every variant.
	for _, cookie := range []string{
		"session=abc; domain=localhost; Path=/",
		"session=abc; DOMAIN=127.0.0.1; Path=/",
		"session=abc; domain=127.0.0.1; Path=/",
	} {
		got := rewriteSetCookie(cookie)
		if strings.Contains(strings.ToLower(got), "domain=") {
			t.Errorf("rewriteSetCookie(%q) = %q, want the Domain attribute dropped", cookie, got)
		}
	}
}

func TestSetCookieKeepsAForeignDomain(t *testing.T) {
	// Only localhost/127.0.0.1 are the client's to strip; anything else is the
	// application's decision.
	const in = "session=abc; Domain=example.com; Path=/"
	if got := rewriteSetCookie(in); got != in {
		t.Fatalf("rewriteSetCookie = %q, want it unchanged", got)
	}
}

func TestSetCookieWithoutADomainIsUnchanged(t *testing.T) {
	const in = "session=abc; Path=/; HttpOnly; Secure"
	if got := rewriteSetCookie(in); got != in {
		t.Fatalf("rewriteSetCookie = %q, want it unchanged", got)
	}
}

// --- helpers ---

// publicHost is the authority a test rewrites to. It used to be installed
// into a package global by a helper; the rewrite now takes it as an argument
// because the daemon holds several tunnels at once and each rewrites to its
// own host.
const publicHost = "demo.tunnel.example.com"

// --- LIM-002: which requests carry a body ---

func TestRequestCanHaveBodyFollowsTheMethod(t *testing.T) {
	// A body pipe attached to a request the server will never stream one for
	// leaves the upstream round trip blocked forever, so the decision has to
	// match what the server actually sends.
	for method, want := range map[string]bool{
		"POST":    true,
		"PUT":     true,
		"PATCH":   true,
		"post":    true,
		"GET":     false,
		"HEAD":    false,
		"DELETE":  false,
		"OPTIONS": false,
	} {
		got := requestCanHaveBody(wire.Frame{Method: method})
		if got != want {
			t.Errorf("requestCanHaveBody(%s) = %v, want %v", method, got, want)
		}
	}
}

func TestRequestCanHaveBodyHonoursAnExplicitLength(t *testing.T) {
	// A DELETE with a body is unusual but legal, and the length says so.
	if !requestCanHaveBody(wire.Frame{
		Method: "DELETE",
		H:      map[string][]string{"Content-Length": {"12"}},
	}) {
		t.Error("a request with a Content-Length was treated as having no body")
	}
	if requestCanHaveBody(wire.Frame{
		Method: "DELETE",
		H:      map[string][]string{"Content-Length": {"0"}},
	}) {
		t.Error("Content-Length: 0 was treated as a body")
	}
}

func TestRequestCanHaveBodyHonoursChunkedEncoding(t *testing.T) {
	// A streaming request has no length to declare.
	if !requestCanHaveBody(wire.Frame{
		Method: "DELETE",
		H:      map[string][]string{"Transfer-Encoding": {"chunked"}},
	}) {
		t.Error("a chunked request was treated as having no body")
	}
	if requestCanHaveBody(wire.Frame{
		Method: "GET",
		H:      map[string][]string{"Transfer-Encoding": {"identity"}},
	}) {
		t.Error("Transfer-Encoding: identity was treated as chunked")
	}
}

func TestRequestCanHaveBodyIsCaseInsensitiveOnHeaderNames(t *testing.T) {
	// The frame carries whatever casing the server forwarded.
	if !requestCanHaveBody(wire.Frame{
		Method: "DELETE",
		H:      map[string][]string{"content-length": {"5"}},
	}) {
		t.Error("a lowercase Content-Length was missed")
	}
}

func TestFeedRequestBodyIgnoresAnUnknownSession(t *testing.T) {
	// A body frame for a session that never opened a pipe -- a GET, or one
	// already completed -- must be dropped rather than panic.
	tn := &Tunnel{}
	tn.feedRequestBody(wire.Frame{T: wire.TypeBody, SID: "nope", Data: []byte("x")})
	tn.feedRequestBody(wire.Frame{T: wire.TypeBody, SID: "nope", End: true})
}

func TestOpenRequestBodyReturnsNilForABodylessRequest(t *testing.T) {
	tn := &Tunnel{}
	if got := tn.openRequestBody(wire.Frame{SID: "s-1", Method: "GET"}); got != nil {
		t.Fatal("a GET was given a body pipe, which would block the round trip")
	}
}
