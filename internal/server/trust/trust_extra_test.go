package trust

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

// trust_extra_test.go covers §7: what may influence the client IP, scheme, and
// host (TP-001..016). The default trust list is empty, so every case here is
// about what happens when it is not.

func resolverWith(cidrs ...string) *Resolver {
	return NewResolver(Config{TrustedProxies: cidrs})
}

func hopCountResolver(n int) *Resolver {
	return NewResolver(Config{TrustedHopCount: &n})
}

func reqFrom(peer string, headers map[string]string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://demo.tunnel.example.com/", nil)
	r.RemoteAddr = peer
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// --- TP-001..004: nothing is trusted by default ---

func TestNilResolverIgnoresForwardedMetadata(t *testing.T) {
	var r *Resolver
	got := r.Resolve(reqFrom("203.0.113.9:5555", map[string]string{
		"X-Forwarded-For": "10.9.9.9",
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q, want the transport peer", got.ClientIP)
	}
}

func TestEmptyTrustListIgnoresEveryForwardedHeader(t *testing.T) {
	// TP-003: an empty default means a misconfigured deployment fails toward
	// the true peer address rather than an attacker-supplied one.
	r := resolverWith()
	got := r.Resolve(reqFrom("203.0.113.9:5555", map[string]string{
		"Forwarded":         `for=10.9.9.9;host=evil.example.com;proto=https`,
		"X-Forwarded-For":   "10.9.9.9",
		"X-Forwarded-Host":  "evil.example.com",
		"X-Forwarded-Proto": "https",
		"X-Real-Ip":         "10.9.9.9",
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Errorf("ClientIP = %q, want the transport peer", got.ClientIP)
	}
	if got.Host != "demo.tunnel.example.com" {
		t.Errorf("Host = %q, want the request authority", got.Host)
	}
	if got.Scheme != "http" {
		t.Errorf("Scheme = %q, want the listener's scheme", got.Scheme)
	}
}

func TestUntrustedPeerCannotSetTheOriginalHost(t *testing.T) {
	// HM-001: X-Forwarded-Host counts only when the immediate peer is a
	// trusted hop. Otherwise a client could route itself onto the control host.
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("203.0.113.9:5555", map[string]string{
		"X-Forwarded-Host": "control.example.com",
	}))
	if got.Host == "control.example.com" {
		t.Fatal("an untrusted peer set the effective authority")
	}
}

func TestTrustedPeerSuppliesTheOriginalHostAndScheme(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"X-Forwarded-Host":  "apps.example.net",
		"X-Forwarded-Proto": "https",
		"X-Forwarded-For":   "203.0.113.9",
	}))
	if got.Host != "apps.example.net" {
		t.Errorf("Host = %q", got.Host)
	}
	if got.Scheme != "https" {
		t.Errorf("Scheme = %q", got.Scheme)
	}
	if got.ClientIP != "203.0.113.9" {
		t.Errorf("ClientIP = %q", got.ClientIP)
	}
}

// --- TP-002: trusted networks as CIDRs ---

func TestIsTrustedHopMatchesConfiguredRanges(t *testing.T) {
	r := resolverWith("10.0.0.0/8", "172.18.0.0/16", "2001:db8::/32")
	for addr, want := range map[string]bool{
		"10.1.2.3":       true,
		"172.18.0.1":     true,
		"2001:db8::1":    true,
		"203.0.113.9":    false,
		"172.19.0.1":     false,
		"2001:db9::1":    false,
		"not-an-address": false,
		"":               false,
	} {
		if got := r.IsTrustedHop(addr); got != want {
			t.Errorf("IsTrustedHop(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestIsTrustedHopAcceptsHostPortForm(t *testing.T) {
	// The transport peer arrives as host:port; the trust check must not fail
	// merely because the port is attached.
	r := resolverWith("10.0.0.0/8")
	if !r.IsTrustedHop("10.1.2.3:44321") {
		t.Fatal("IsTrustedHop rejected a trusted peer given as host:port")
	}
	if r.IsTrustedHop("203.0.113.9:44321") {
		t.Fatal("IsTrustedHop accepted an untrusted peer given as host:port")
	}
	if r.IsTrustedHop("garbage:port:extra") {
		t.Fatal("IsTrustedHop accepted an unparsable address")
	}
}

func TestIsTrustedHopOnAnEmptyOrNilResolver(t *testing.T) {
	var nilR *Resolver
	if nilR.IsTrustedHop("10.0.0.1") {
		t.Error("a nil resolver trusted a hop")
	}
	if resolverWith().IsTrustedHop("10.0.0.1") {
		t.Error("an empty trust list trusted a hop")
	}
}

func TestInvalidCIDREntriesAreDropped(t *testing.T) {
	// The config validator should have caught these; the resolver must not
	// widen trust because one entry was malformed.
	r := resolverWith("not-a-cidr", "10.0.0.0/8")
	if !r.IsTrustedHop("10.1.2.3") {
		t.Error("a valid range was lost alongside a malformed one")
	}
	if r.IsTrustedHop("203.0.113.9") {
		t.Error("a malformed entry widened trust")
	}
}

// --- TP-005: Forwarded wins over X-Forwarded-* ---

func TestForwardedIsPreferredOverLegacyHeaders(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"Forwarded":       `for=203.0.113.9`,
		"X-Forwarded-For": "198.51.100.7",
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q, want the Forwarded value (TP-005)", got.ClientIP)
	}
}

func TestLegacyHeadersAreUsedWhenForwardedIsAbsent(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"X-Forwarded-For": "198.51.100.7",
	}))
	if got.ClientIP != "198.51.100.7" {
		t.Fatalf("ClientIP = %q", got.ClientIP)
	}
}

// --- TP-006: right-to-left chain walk ---

func TestChainWalkSelectsTheFirstNonTrustedFromTheRight(t *testing.T) {
	// The leftmost value is fully attacker-controlled and must never be taken
	// unconditionally.
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"X-Forwarded-For": "1.1.1.1, 203.0.113.9, 10.0.0.9, 10.0.0.5",
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q, want 203.0.113.9 (first non-trusted from the right)", got.ClientIP)
	}
}

func TestForwardedChainWalkSelectsTheFirstNonTrustedFromTheRight(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"Forwarded": `for=1.1.1.1, for=203.0.113.9, for=10.0.0.9`,
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q", got.ClientIP)
	}
}

func TestSpoofedLeftmostEntryIsNotTaken(t *testing.T) {
	// The classic X-Forwarded-For spoof: the client prepends an address.
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"X-Forwarded-For": "127.0.0.1, 203.0.113.9",
	}))
	if got.ClientIP == "127.0.0.1" {
		t.Fatal("the attacker-supplied leftmost entry was taken as the client IP")
	}
}

func TestAllTrustedChainFallsBackWithoutSynthesising(t *testing.T) {
	// TP-008: if the chain yields no non-trusted entry, use the last observed
	// address rather than inventing one.
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"X-Forwarded-For": "10.0.0.9, 10.0.0.5",
	}))
	if got.ClientIP == "" {
		t.Fatal("ClientIP is empty")
	}
	if got.ClientIP != "10.0.0.5" {
		t.Fatalf("ClientIP = %q, want the transport peer when the chain is all trusted", got.ClientIP)
	}
}

// --- TP-009: malformed entries are discarded, not fatal ---

func TestMalformedChainEntriesAreDiscarded(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	for name, header := range map[string]string{
		"junk entry":     "not-an-ip, 203.0.113.9, 10.0.0.5",
		"empty entry":    ", 203.0.113.9, 10.0.0.5",
		"trailing comma": "203.0.113.9, 10.0.0.5,",
	} {
		got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{"X-Forwarded-For": header}))
		if got.ClientIP != "203.0.113.9" {
			t.Errorf("%s: ClientIP = %q, want 203.0.113.9", name, got.ClientIP)
		}
	}
}

func TestMalformedForwardedEntriesAreDiscarded(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"Forwarded": `for=garbage, for=203.0.113.9, for=10.0.0.5`,
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q", got.ClientIP)
	}
}

func TestForwardedEntryWithoutAForParameterIsSkipped(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"Forwarded": `proto=https, for=203.0.113.9`,
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q", got.ClientIP)
	}
}

func TestEmptyForwardedHeaderFallsBackToTheLegacyPath(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"Forwarded":       "",
		"X-Forwarded-For": "203.0.113.9",
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q", got.ClientIP)
	}
}

// --- TP-010: IPv6 ---

func TestIPv6AddressesInTheChain(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	for name, header := range map[string]string{
		"bare":               "2001:db8::1, 10.0.0.5",
		"bracketed":          "[2001:db8::1], 10.0.0.5",
		"bracketed withport": "[2001:db8::1]:443, 10.0.0.5",
	} {
		got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{"X-Forwarded-For": header}))
		if got.ClientIP != "2001:db8::1" {
			t.Errorf("%s: ClientIP = %q, want 2001:db8::1", name, got.ClientIP)
		}
	}
}

func TestIPv6TransportPeerIsParsed(t *testing.T) {
	r := resolverWith("2001:db8::/32")
	got := r.Resolve(reqFrom("[2001:db8::5]:5555", map[string]string{
		"X-Forwarded-For": "203.0.113.9",
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q; the IPv6 peer was not recognised as trusted", got.ClientIP)
	}
}

func TestStripPort(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.9":       "203.0.113.9",
		"203.0.113.9:443":   "203.0.113.9",
		"[2001:db8::1]:443": "2001:db8::1",
		"[2001:db8::1]":     "2001:db8::1",
		"2001:db8::1":       "2001:db8::1",
		"[malformed":        "",
		"":                  "",
	} {
		if got := stripPort(in); got != want {
			t.Errorf("stripPort(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- TP-007: hop count ---

func TestHopCountSelectsTheNthEntryFromTheRight(t *testing.T) {
	r := hopCountResolver(2)
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"X-Forwarded-For": "1.1.1.1, 203.0.113.9, 198.51.100.7",
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q, want the 2nd from the right", got.ClientIP)
	}
}

func TestHopCountOnForwardedHeader(t *testing.T) {
	r := hopCountResolver(2)
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"Forwarded": `for=1.1.1.1, for=203.0.113.9, for=198.51.100.7`,
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q", got.ClientIP)
	}
}

func TestHopCountSkipsMalformedEntriesWhenCounting(t *testing.T) {
	r := hopCountResolver(2)
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"X-Forwarded-For": "203.0.113.9, garbage, 198.51.100.7",
	}))
	if got.ClientIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q, want malformed entries not to consume a hop", got.ClientIP)
	}
}

func TestHopCountBeyondTheChainLeavesThePeer(t *testing.T) {
	r := hopCountResolver(5)
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"X-Forwarded-For": "203.0.113.9",
	}))
	if got.ClientIP != "10.0.0.5" {
		t.Fatalf("ClientIP = %q, want the transport peer when the chain is shorter than the hop count", got.ClientIP)
	}
}

func TestHopCountDoesNotRequireACIDRList(t *testing.T) {
	// TP-007 exists for deployments whose proxy addresses are not enumerable.
	r := hopCountResolver(1)
	got := r.Resolve(reqFrom("203.0.113.1:5555", map[string]string{
		"X-Forwarded-For": "198.51.100.7",
	}))
	if got.ClientIP != "198.51.100.7" {
		t.Fatalf("ClientIP = %q", got.ClientIP)
	}
}

// --- TP-015: scheme ---

func TestSchemeComesFromTheListenerWhenAbsent(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", nil))
	if got.Scheme != "http" {
		t.Fatalf("Scheme = %q, want http", got.Scheme)
	}
}

func TestSchemeIsHTTPSOnATLSListener(t *testing.T) {
	req := reqFrom("10.0.0.5:5555", nil)
	req.TLS = &tls.ConnectionState{}
	got := resolverWith("10.0.0.0/8").Resolve(req)
	if got.Scheme != "https" {
		t.Fatalf("Scheme = %q, want https", got.Scheme)
	}
}

func TestSchemeFromForwardedProto(t *testing.T) {
	r := resolverWith("10.0.0.0/8")
	got := r.Resolve(reqFrom("10.0.0.5:5555", map[string]string{
		"Forwarded": `for=203.0.113.9;proto=https`,
	}))
	if got.Scheme != "https" {
		t.Fatalf("Scheme = %q, want https", got.Scheme)
	}
}

func TestSchemeIsNeverDowngradedByAnUntrustedPeer(t *testing.T) {
	// TP-016: scheme misdetection behind a terminating proxy is the usual
	// cause of redirect loops, and a downgrade to http is the harmful
	// direction.
	req := reqFrom("203.0.113.9:5555", map[string]string{"X-Forwarded-Proto": "http"})
	req.TLS = &tls.ConnectionState{}
	got := resolverWith("10.0.0.0/8").Resolve(req)
	if got.Scheme != "https" {
		t.Fatalf("Scheme = %q; an untrusted peer downgraded https to http", got.Scheme)
	}
}

// --- header stripping (TP-004, HH-001) ---

func TestStripForwardedRemovesEveryMetadataHeader(t *testing.T) {
	h := http.Header{}
	for _, k := range []string{
		"Forwarded", "X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "X-Real-Ip",
	} {
		h.Set(k, "value")
	}
	h.Set("X-Qalum-Request-Id", "abc")
	h.Set("X-Qalum-Anything", "abc")
	h.Set("Accept", "text/html")

	StripForwarded(h)

	for _, k := range []string{
		"Forwarded", "X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "X-Real-Ip",
		"X-Qalum-Request-Id", "X-Qalum-Anything",
	} {
		if h.Get(k) != "" {
			t.Errorf("%s survived StripForwarded", k)
		}
	}
	if h.Get("Accept") != "text/html" {
		t.Error("an ordinary header was stripped")
	}
}

func TestStripResponseReservedRemovesQalumHeaders(t *testing.T) {
	// HH-002: a tunnelled app is untrusted and must not set QALUM
	// signalling headers the server itself observes.
	h := http.Header{
		"X-Qalum-Request-Id": {"forged"},
		"x-qalum-tunnel":     {"forged"},
		"Content-Type":       {"text/html"},
	}
	StripResponseReserved(h)

	if _, ok := h["X-Qalum-Request-Id"]; ok {
		t.Error("X-Qalum-Request-Id survived")
	}
	if _, ok := h["x-qalum-tunnel"]; ok {
		t.Error("a lowercase X-Qalum- header survived")
	}
	if h.Get("Content-Type") != "text/html" {
		t.Error("an ordinary response header was stripped")
	}
}

// --- Forwarded parsing ---

func TestSplitForwardedParsesParameters(t *testing.T) {
	entries := splitForwarded(`for=203.0.113.9;proto=https;host=apps.example.net, for="[2001:db8::1]:443"`)
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	if entries[0]["for"] != "203.0.113.9" || entries[0]["proto"] != "https" ||
		entries[0]["host"] != "apps.example.net" {
		t.Fatalf("first entry = %v", entries[0])
	}
	if entries[1]["for"] != "[2001:db8::1]:443" {
		t.Fatalf("second entry for = %q, want the quotes stripped", entries[1]["for"])
	}
}

func TestSplitForwardedIgnoresEmptyAndUnparsablePairs(t *testing.T) {
	entries := splitForwarded(`for=203.0.113.9;;novalue;=novalue`)
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	if entries[0]["for"] != "203.0.113.9" {
		t.Fatalf("entry = %v", entries[0])
	}
}

func TestSplitForwardedOnEmptyInput(t *testing.T) {
	if got := splitForwarded(""); len(got) != 0 {
		t.Fatalf("splitForwarded(\"\") = %v, want empty", got)
	}
}

func TestForwardedParameterNamesAreCaseInsensitive(t *testing.T) {
	// RFC 7239 parameter names are case-insensitive.
	entries := splitForwarded(`For=203.0.113.9;PROTO=https`)
	if len(entries) != 1 || entries[0]["for"] != "203.0.113.9" || entries[0]["proto"] != "https" {
		t.Fatalf("entries = %v, want case-insensitive parameter names", entries)
	}
}
