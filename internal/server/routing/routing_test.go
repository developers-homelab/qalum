package routing

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeStripsPortTrailingDotAndLowercases(t *testing.T) {
	// HM-002: strip :port (non-IPv6), strip trailing dot, lowercase.
	cases := map[string]string{
		"Tunnel.Example.COM.":         "tunnel.example.com",
		"tunnel.example.com:8080":     "tunnel.example.com",
		"DEMO.Tunnel.Example.COM:443": "demo.tunnel.example.com",
	}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExactBeatsWildcard(t *testing.T) {
	// HM-003: exact match takes precedence over wildcard.
	r := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "default", Host: "tunnel.example.com"},
	})
	m := r.Resolve("tunnel.example.com")
	if m.Kind != MatchTunnel || m.Wildcard {
		t.Fatalf("bare domain = %+v, want exact tunnel", m)
	}
}

func TestWildcardMatchesExactlyOneLabel(t *testing.T) {
	// HM-004: *.tunnel.example.com matches a7f3.tunnel.example.com, NOT the
	// bare domain, NOT a.b.tunnel.example.com.
	r := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "default", Host: "tunnel.example.com"},
	})
	m := r.Resolve("a7f3.tunnel.example.com")
	if m.Kind != MatchTunnel || m.Prefix != "a7f3" || !m.Wildcard {
		t.Fatalf("one-label child = %+v, want tunnel/prefix a7f3/wildcard", m)
	}
	if m := r.Resolve("a.b.tunnel.example.com"); m.Kind != MatchNone {
		t.Fatalf("two-label child = %+v, want MatchNone (HM-004)", m)
	}
	if m := r.Resolve("tunnel.example.com"); m.Wildcard {
		t.Fatalf("bare domain matched as wildcard (HM-004 forbids): %+v", m)
	}
}

func TestControlHostReserved(t *testing.T) {
	// HM-005: the Control Host matches as MatchControl, not a tunnel.
	r := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "default", Host: "tunnel.example.com"},
	})
	if m := r.Resolve("control.example.com"); m.Kind != MatchControl {
		t.Fatalf("control host = %+v, want MatchControl", m)
	}
}

func TestUnmatchedAuthorityReturnsNoneAndNoFallthrough(t *testing.T) {
	// HM-007/008: unmatched authority → MatchNone, no default tunnel.
	r := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "default", Host: "tunnel.example.com", Default: true},
	})
	if m := r.Resolve("no-such.example.net"); m.Kind != MatchNone {
		t.Fatalf("unmatched = %+v, want MatchNone (no fall-through, HM-008)", m)
	}
}

func TestRandomPrefixIs40BitsCrockford(t *testing.T) {
	// SEC-004: ≥40 bits, 8 Crockford base32 chars.
	p, err := RandomPrefix()
	if err != nil {
		t.Fatalf("RandomPrefix: %v", err)
	}
	if len(p) != 8 {
		t.Fatalf("len = %d, want 8", len(p))
	}
	// Crockford base32 is case-insensitive by definition, and the generator
	// emits the lowercase form because the value becomes a DNS label (see
	// prefix_case_test.go: the uppercase form made randomly allocated tunnels
	// unreachable). The property that matters here is the alphabet -- no I, L,
	// O or U, so a prefix read aloud or copied by eye is unambiguous.
	const crockford = "0123456789abcdefghjkmnpqrstvwxyz"
	for _, c := range strings.ToLower(p) {
		if !strings.ContainsRune(crockford, c) {
			t.Fatalf("prefix %q contains non-Crockford char %q", p, c)
		}
	}
	// Uniqueness sanity.
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		q, _ := RandomPrefix()
		if seen[q] {
			t.Fatalf("collision after %d: %q", i, q)
		}
		seen[q] = true
	}
	_ = time.Second
}
