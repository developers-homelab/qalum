package upstream

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
)

// classify_test.go covers CD-024..CD-027: the upstream may be anywhere, and
// the client says which of three things it is.

// fakeResolver answers from a table, so a test can classify a name without
// depending on what DNS says today.
type fakeResolver map[string][]string

func (f fakeResolver) LookupIP(_ context.Context, host string) ([]net.IP, error) {
	raw, ok := f[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	out := make([]net.IP, 0, len(raw))
	for _, s := range raw {
		out = append(out, net.ParseIP(s))
	}
	return out, nil
}

func classify(t *testing.T, r fakeResolver, host string) Finding {
	t.Helper()
	return ClassifyWith(context.Background(), r, host)
}

func TestLoopbackIsTheDefaultAndSaysNothing(t *testing.T) {
	// CD-024: the default is 127.0.0.1, and forwarding to this machine needs
	// no warning at all -- a warning on the ordinary case is one people learn
	// to skip past.
	for _, host := range []string{"", "127.0.0.1", "::1", "localhost"} {
		f := classify(t, fakeResolver{"localhost": {"127.0.0.1"}}, host)
		if f.Class != Loopback {
			t.Errorf("Classify(%q) = %v, want Loopback", host, f.Class)
		}
		if f.Warned() {
			t.Errorf("Classify(%q) warned about loopback: %q", host, f.Warning)
		}
	}
}

func TestANonLoopbackUpstreamIsNamedRatherThanRefused(t *testing.T) {
	// CD-024 and CD-027: a jump host exposing another machine is legitimate,
	// and what the client owes the user is to say so.
	f := classify(t, nil, "192.168.1.50")
	if f.Class != OtherHost {
		t.Fatalf("Class = %v, want OtherHost", f.Class)
	}
	if !strings.Contains(f.Warning, "192.168.1.50") {
		t.Errorf("the warning does not name the host: %q", f.Warning)
	}
	if !strings.Contains(f.Warning, "other than this machine") {
		t.Errorf("the warning does not say what is different about it: %q", f.Warning)
	}
}

func TestTheMetadataEndpointGetsItsOwnWarning(t *testing.T) {
	// CD-025: separate from the ordinary non-loopback line, because the
	// consequence differs in kind. 169.254.169.254 hands out this instance's
	// IAM credentials to anyone who asks, with no authentication.
	f := classify(t, nil, "169.254.169.254")
	if f.Class != LinkLocal {
		t.Fatalf("Class = %v, want LinkLocal", f.Class)
	}
	if !strings.Contains(f.Warning, "metadata") {
		t.Errorf("the warning does not name what this address is: %q", f.Warning)
	}
	if !strings.Contains(f.Warning, "credentials") {
		t.Errorf("the warning does not say what would be exposed: %q", f.Warning)
	}
	// And it is not the same sentence as the ordinary one.
	other := classify(t, nil, "192.168.1.50")
	if f.Warning == other.Warning {
		t.Error("the metadata endpoint got the ordinary non-loopback warning")
	}
}

func TestEveryLinkLocalAddressIsCovered(t *testing.T) {
	// CD-025 names the ranges, not one address: 169.254.0.0/16 and fe80::/10.
	for _, host := range []string{"169.254.1.1", "169.254.169.254", "fe80::1"} {
		f := classify(t, nil, host)
		if f.Class != LinkLocal {
			t.Errorf("Classify(%q) = %v, want LinkLocal", host, f.Class)
		}
	}
}

func TestTheJudgementIsOnTheResolvedAddress(t *testing.T) {
	// CD-026. `metadata.google.internal` resolves to 169.254.169.254, and a
	// filter that compared strings would be bypassed by one line of
	// configuration.
	r := fakeResolver{"metadata.google.internal": {"169.254.169.254"}}
	f := classify(t, r, "metadata.google.internal")
	if f.Class != LinkLocal {
		t.Fatalf("Class = %v, want LinkLocal: the name was judged, not the address", f.Class)
	}
	if f.Resolved != "169.254.169.254" {
		t.Errorf("Resolved = %q, want the address it resolves to", f.Resolved)
	}
}

func TestTheWorstAnswerWins(t *testing.T) {
	// A name with a loopback and a link-local answer is a link-local upstream:
	// which address the connection uses is not this code's to decide, so the
	// warning has to cover the worse case.
	r := fakeResolver{"mixed.example.com": {"127.0.0.1", "169.254.169.254"}}
	if f := classify(t, r, "mixed.example.com"); f.Class != LinkLocal {
		t.Fatalf("Class = %v, want LinkLocal", f.Class)
	}
	r = fakeResolver{"mixed2.example.com": {"127.0.0.1", "10.0.0.5"}}
	if f := classify(t, r, "mixed2.example.com"); f.Class != OtherHost {
		t.Fatalf("Class = %v, want OtherHost", f.Class)
	}
}

func TestAHostThatDoesNotResolveIsReported(t *testing.T) {
	// The tunnel is about to fail, and the reason belongs here rather than in
	// a connection error much later.
	f := classify(t, fakeResolver{}, "nowhere.invalid")
	if !f.Warned() {
		t.Fatal("an unresolvable upstream was passed over in silence")
	}
	if !strings.Contains(f.Warning, "resolve") {
		t.Errorf("the warning does not say what went wrong: %q", f.Warning)
	}
}

func TestABracketedIPv6LiteralIsUnderstood(t *testing.T) {
	if f := classify(t, nil, "[::1]"); f.Class != Loopback {
		t.Fatalf("Class = %v, want Loopback", f.Class)
	}
}

func TestTheReachabilityWarningIsSeparate(t *testing.T) {
	// CD-027: two facts, stated separately. Blurring them loses the second,
	// which is the one a user is least likely to have thought about.
	if strings.Contains(ReachabilityWarning, "other than this machine") {
		t.Error("the public-reachability line also carries the other-host fact")
	}
	f := classify(t, nil, "192.168.1.50")
	if strings.Contains(f.Warning, "publicly reachable") {
		t.Error("the other-host line also carries the reachability fact")
	}
}

func TestReachabilityWarningConstMatchesTheCatalogue(t *testing.T) {
	if got := i18n.T("upstream.reachability"); got != ReachabilityWarning {
		t.Errorf("catalogue = %q, const = %q", got, ReachabilityWarning)
	}
}
