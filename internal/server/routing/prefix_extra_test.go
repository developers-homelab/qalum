package routing

import (
	"testing"
	"time"
)

// prefix_extra_test.go covers LIM-001's per-identity prefix budget and the
// resolver's default tunnel host, which the alloc frame reports to the client
// so CD-003 has something to rewrite local URLs to.

func budgetAllocator(t *testing.T, max int) *PrefixAllocator {
	t.Helper()
	a := NewPrefixAllocator(func(string) bool { return false }, time.Minute, false)
	a.SetMaxPerPrincipal(max)
	return a
}

func TestPrincipalBudgetRefusesBeyondTheLimit(t *testing.T) {
	// LIM-001: one principal must not be able to take an unbounded share of
	// the prefix space.
	a := budgetAllocator(t, 2)
	for i, name := range []string{"one", "two"} {
		if _, err := a.Allocate("cred-a", "p1", name, PrefixEphemeral, false); err != nil {
			t.Fatalf("allocation %d refused: %v", i, err)
		}
	}
	if _, err := a.Allocate("cred-a", "p1", "three", PrefixEphemeral, false); err == nil {
		t.Fatal("a third prefix was allocated against a budget of 2 (LIM-001)")
	}
}

func TestPrincipalBudgetIsPerPrincipal(t *testing.T) {
	// One principal at its budget must not block another.
	a := budgetAllocator(t, 1)
	if _, err := a.Allocate("cred-a", "p1", "one", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if _, err := a.Allocate("cred-b", "p2", "two", PrefixEphemeral, false); err != nil {
		t.Fatalf("a second principal was refused because the first was at its budget: %v", err)
	}
}

func TestPrincipalBudgetRefusalIsDistinctFromPrefixRefusal(t *testing.T) {
	// HM-013 keeps refusals about a prefix uniform so they cannot be used to
	// probe what is taken. This refusal says nothing about any prefix, only
	// about the caller's own usage, which the caller already knows, so
	// collapsing it into the uniform refusal would hide an actionable cause.
	a := budgetAllocator(t, 1)
	if _, err := a.Allocate("cred-a", "p1", "one", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	_, err := a.Allocate("cred-a", "p1", "two", PrefixEphemeral, false)
	if err == nil {
		t.Fatal("the budget was not enforced")
	}
	if err == ErrPrefixUnavailable {
		t.Fatal("the budget refusal is indistinguishable from a prefix conflict")
	}
}

func TestReclaimingAPrefixDoesNotConsumeMoreBudget(t *testing.T) {
	// HM-016: the same credential reclaims its prefix during grace. That is
	// not a new allocation, so a principal at its budget must still be able to
	// reconnect; otherwise a dropped connection locks the user out until the
	// grace window lapses.
	a := budgetAllocator(t, 1)
	if _, err := a.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	a.Release("demo", "cred-a")
	if _, err := a.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("reclaim after release was refused: %v", err)
	}
}

func TestZeroBudgetMeansUnlimited(t *testing.T) {
	a := NewPrefixAllocator(func(string) bool { return false }, time.Minute, false)
	for i := 0; i < 20; i++ {
		if _, err := a.Allocate("cred-a", "p1", "", PrefixEphemeral, true); err != nil {
			t.Fatalf("allocation %d refused with no budget configured: %v", i, err)
		}
	}
}

func TestAnonymousPrincipalIsNotBudgeted(t *testing.T) {
	// With no principal there is nothing to attribute usage to, and counting
	// every such allocation against one empty key would make them collide.
	a := budgetAllocator(t, 1)
	for i, name := range []string{"one", "two", "three"} {
		if _, err := a.Allocate("cred-a", "", name, PrefixEphemeral, false); err != nil {
			t.Fatalf("allocation %d refused for an unattributed request: %v", i, err)
		}
	}
}

func TestClaimedPrefixRespectsTheBudget(t *testing.T) {
	// HM-010's claimed mode is a stronger hold than ephemeral, so it counts
	// against the budget too.
	a := budgetAllocator(t, 1)
	if _, err := a.Allocate("cred-a", "p1", "one", PrefixClaimed, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if _, err := a.Allocate("cred-a", "p1", "two", PrefixClaimed, false); err == nil {
		t.Fatal("a claimed prefix bypassed the LIM-001 budget")
	}
}

// --- CD-003: the public host reported in the alloc frame ---

func TestDefaultTunnelHostPicksTheDefaultDomain(t *testing.T) {
	r := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "a", Host: "one.example.com"},
		{ID: "b", Host: "two.example.com", Default: true},
	})
	if got := r.DefaultTunnelHost(); got != "two.example.com" {
		t.Fatalf("DefaultTunnelHost = %q, want the domain marked default", got)
	}
}

func TestDefaultTunnelHostUsesTheOnlyDomain(t *testing.T) {
	r := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "a", Host: "tunnel.example.com"},
	})
	if got := r.DefaultTunnelHost(); got != "tunnel.example.com" {
		t.Fatalf("DefaultTunnelHost = %q, want the only configured domain", got)
	}
}

func TestDefaultTunnelHostIsEmptyWhenAmbiguous(t *testing.T) {
	// With several domains and none marked default, guessing would tell the
	// client a public host it does not actually answer on.
	r := NewResolver(ControlHost{Host: "control.example.com"}, []Domain{
		{ID: "a", Host: "one.example.com"},
		{ID: "b", Host: "two.example.com"},
	})
	if got := r.DefaultTunnelHost(); got != "" {
		t.Fatalf("DefaultTunnelHost = %q, want empty when no default is marked", got)
	}
}

func TestDefaultTunnelHostIsEmptyWithNoDomains(t *testing.T) {
	r := NewResolver(ControlHost{Host: "control.example.com"}, nil)
	if got := r.DefaultTunnelHost(); got != "" {
		t.Fatalf("DefaultTunnelHost = %q, want empty", got)
	}
}

func TestRevokingFreesEveryPrefixTheCredentialHeld(t *testing.T) {
	// CN-055 frees a prefix outright when the tunnel was closed on purpose
	// rather than lost. Only the console's close button used it, so a tunnel
	// closed by revoking its credential went into the grace window instead --
	// held for a credential that had just been made permanently unusable,
	// while its owner, re-authorised and reconnecting, was refused their own
	// name and told only "prefix refused by server".
	a := NewPrefixAllocator(func(string) bool { return false }, time.Minute, false)
	for _, p := range []string{"one", "two"} {
		if _, err := a.Allocate("cred-a", "p1", p, PrefixEphemeral, false); err != nil {
			t.Fatalf("allocate %s: %v", p, err)
		}
	}
	if _, err := a.Allocate("cred-b", "p2", "other", PrefixEphemeral, false); err != nil {
		t.Fatalf("allocate other: %v", err)
	}

	if n := a.ReleaseAllOfCredentialOnClose("cred-a"); n != 2 {
		t.Fatalf("marked %d prefixes, want 2", n)
	}
	a.Release("one", "cred-a")
	a.Release("two", "cred-a")

	// Free immediately: another request for the same name succeeds.
	for _, p := range []string{"one", "two"} {
		if _, err := a.Allocate("cred-c", "p3", p, PrefixEphemeral, false); err != nil {
			t.Errorf("%s is still held after a revocation: %v", p, err)
		}
	}

	// The other credential is untouched: releasing it still takes the grace
	// window, which is what the window is for.
	a.Release("other", "cred-b")
	if _, err := a.Allocate("cred-d", "p4", "other", PrefixEphemeral, false); err == nil {
		t.Error("an ordinary release skipped the grace window")
	}
}
