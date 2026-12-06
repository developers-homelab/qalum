package routing

import (
	"strings"
	"testing"
)

// prefix_case_test.go pins the case discipline between prefix allocation and
// host resolution.
//
// They were on opposite sides of it. RandomPrefix emits uppercase Crockford
// base32, the allocator registered that string verbatim, and HM-002 lowercases
// every authority before resolving it -- so the data plane looked up
// "gsemsf29" for a tunnel registered as "GSEMSF29" and answered 404. Every
// tunnel that received a random prefix was publicly unreachable: HM-012's
// prefixless case, which is `qalum connect` with no --prefix, and HM-011's
// random fallback.
//
// It survived the test suite because every routing test allocated a prefix
// that was already lowercase.

// TestAllocatedPrefixResolvesFromItsOwnPublicHost is the property the two
// sides have to agree on: the host the server hands the client must resolve
// back to the prefix it allocated.
func TestAllocatedPrefixResolvesFromItsOwnPublicHost(t *testing.T) {
	resolver := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "default", Host: "tunnel.example.com", Default: true},
	})
	alloc := NewPrefixAllocator(func(string) bool { return false }, 0, true)

	for name, requested := range map[string]string{
		"prefixless (HM-012)": "",
		"explicit lowercase":  "demo",
		"explicit mixed case": "MixedCase",
	} {
		t.Run(name, func(t *testing.T) {
			res, err := alloc.Allocate("cred-"+name, "principal", requested, PrefixEphemeral, true)
			if err != nil {
				t.Fatalf("Allocate: %v", err)
			}
			publicHost := res.Allocated + ".tunnel.example.com"
			m := resolver.Resolve(publicHost)
			if m.Kind != MatchTunnel {
				t.Fatalf("%q did not resolve to a tunnel", publicHost)
			}
			if m.Prefix != res.Allocated {
				t.Fatalf("host %q resolves to prefix %q, but the allocator registered %q -- "+
					"the data plane would look up a key that was never set",
					publicHost, m.Prefix, res.Allocated)
			}
		})
	}
}

// A prefix is a DNS label, and DNS labels are case-insensitive. Emitting
// uppercase makes the string the client prints differ from the one the server
// can match, for no benefit.
func TestAllocatedPrefixesAreLowercase(t *testing.T) {
	alloc := NewPrefixAllocator(func(string) bool { return false }, 0, true)

	for i := 0; i < 20; i++ {
		res, err := alloc.Allocate("cred", "principal", "", PrefixEphemeral, true)
		if err != nil {
			t.Fatalf("Allocate: %v", err)
		}
		if res.Allocated != strings.ToLower(res.Allocated) {
			t.Fatalf("allocated prefix %q is not lowercase", res.Allocated)
		}
		alloc.Release(res.Allocated, "cred")
	}

	// The generator itself, so the property does not depend on the allocator
	// normalising after the fact.
	p, err := RandomPrefix()
	if err != nil {
		t.Fatalf("RandomPrefix: %v", err)
	}
	if p != strings.ToLower(p) {
		t.Fatalf("RandomPrefix returned %q, which is not a usable DNS label without normalisation", p)
	}
	if len(p) != 8 {
		t.Fatalf("RandomPrefix returned %d characters, want 8 (SEC-004 needs 40 bits)", len(p))
	}
}

// A requested prefix differing only in case is the same prefix, so it must not
// be allocatable twice.
func TestARequestedPrefixIsCaseInsensitive(t *testing.T) {
	alloc := NewPrefixAllocator(func(string) bool { return false }, 0, false)

	first, err := alloc.Allocate("cred-a", "principal-a", "Demo", PrefixEphemeral, false)
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if first.Allocated != "demo" {
		t.Fatalf("allocated %q, want the normalised %q", first.Allocated, "demo")
	}
	if _, err := alloc.Allocate("cred-b", "principal-b", "DEMO", PrefixEphemeral, false); err == nil {
		t.Fatal("the same prefix was allocated twice in different cases")
	}
}
