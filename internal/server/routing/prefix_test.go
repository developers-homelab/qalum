package routing

import (
	"testing"
	"time"
)

func reservedFn(labels []string) func(string) bool {
	return func(p string) bool { return IsReserved(p, labels) }
}

func TestAllocateEphemeralRequestedWhenFree(t *testing.T) {
	// HM-009: prefix is a request; when free the allocation is unchanged and
	// reported back.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, false)
	res, err := a.Allocate("c1", "p1", "demo", PrefixEphemeral, false)
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if res.Allocated != "demo" || res.Requested != "demo" {
		t.Fatalf("res = %+v, want demo/demo", res)
	}
}

func TestAllocateEphemeralConflictRefusedByDefault(t *testing.T) {
	// HM-011: with random fallback disabled (server AND client), conflict → refuse.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, false)
	if _, err := a.Allocate("c1", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("first: %v", err)
	}
	_, err := a.Allocate("c2", "p2", "demo", PrefixEphemeral, false)
	if err != ErrPrefixUnavailable {
		t.Fatalf("conflict = %v, want ErrPrefixUnavailable (HM-011)", err)
	}
}

func TestAllocateEphemeralConflictRandomFallbackWhenBothAccept(t *testing.T) {
	// HM-011: random fallback requires server support AND client acceptance.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, true)
	if _, err := a.Allocate("c1", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("first: %v", err)
	}
	res, err := a.Allocate("c2", "p2", "demo", PrefixEphemeral, true)
	if err != nil {
		t.Fatalf("conflict with both accept: %v", err)
	}
	if res.Allocated == "demo" {
		t.Fatal("substitution did not happen")
	}
	if res.Requested != "demo" {
		t.Fatalf("requested = %q, want demo (HM-009 keeps requested)", res.Requested)
	}
	// Server fallback disabled → client accept alone insufficient.
	a2 := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, false)
	_, _ = a2.Allocate("c1", "p1", "demo", PrefixEphemeral, false)
	if _, err := a2.Allocate("c2", "p2", "demo", PrefixEphemeral, true); err != ErrPrefixUnavailable {
		t.Fatalf("server-only-disabled + client accept = %v, want refused (HM-011)", err)
	}
}

func TestAllocatePrefixlessReceivesPurelyRandom(t *testing.T) {
	// HM-012: prefix-less request → purely random, no semantic portion.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, false)
	res, err := a.Allocate("c1", "p1", "", PrefixEphemeral, false)
	if err != nil {
		t.Fatalf("Allocate empty: %v", err)
	}
	if res.Allocated == "" || len(res.Allocated) != 8 {
		t.Fatalf("allocated = %q, want 8-char random", res.Allocated)
	}
	if res.Requested != "" {
		t.Fatalf("requested = %q, want empty", res.Requested)
	}
}

func TestAllocateRefusalIndistinguishable(t *testing.T) {
	// HM-013: taken/reserved/policy all return the same error string.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, false)
	// Take it.
	_, _ = a.Allocate("c1", "p1", "demo", PrefixEphemeral, false)
	_, takenErr := a.Allocate("c2", "p2", "demo", PrefixEphemeral, false)
	// Reserved label.
	_, reservedErr := a.Allocate("c3", "p3", "admin", PrefixEphemeral, false)
	if takenErr.Error() != reservedErr.Error() {
		t.Fatalf("error strings differ: taken=%q reserved=%q (HM-013)", takenErr.Error(), reservedErr.Error())
	}
}

func TestARefusalSaysTheServerMakesNoSubstituteOnlyToACallerThatAccepted(t *testing.T) {
	// HM-011: with fallback disabled, a caller that accepted a substitute is
	// told the server makes none. HM-013: the statement is the server's
	// setting, so a taken and a reserved prefix get the same refusal.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, false)
	if _, err := a.Allocate("c1", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("first: %v", err)
	}
	taken, takenErr := a.Allocate("c2", "p2", "demo", PrefixEphemeral, true)
	reserved, reservedErr := a.Allocate("c3", "p3", "admin", PrefixEphemeral, true)
	if takenErr != ErrPrefixUnavailable || reservedErr != ErrPrefixUnavailable {
		t.Fatalf("errors = %v, %v; want ErrPrefixUnavailable for both", takenErr, reservedErr)
	}
	if taken.Reason != reserved.Reason || taken.NoSubstitute != reserved.NoSubstitute {
		t.Fatalf("refusals differ: taken=%+v reserved=%+v (HM-013)", taken, reserved)
	}
	if !taken.NoSubstitute {
		t.Fatalf("refusal to a caller that accepted = %+v, want NoSubstitute (HM-011)", taken)
	}
	if declined, _ := a.Allocate("c4", "p4", "demo", PrefixEphemeral, false); declined.NoSubstitute {
		t.Fatalf("refusal to a caller that declined = %+v, want no NoSubstitute", declined)
	}

	// A server with fallback enabled substitutes; it never says it does not.
	b := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, true)
	_, _ = b.Allocate("c1", "p1", "demo", PrefixEphemeral, false)
	if res, err := b.Allocate("c2", "p2", "demo", PrefixEphemeral, false); err == nil || res.NoSubstitute {
		t.Fatalf("declined on an enabled server = %+v, %v; want a refusal without NoSubstitute", res, err)
	}
}

func TestAllocateClaimedNeverSubstituted(t *testing.T) {
	// HM-010/CD-016: claimed prefixes are never substituted on conflict.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, true)
	if _, err := a.Allocate("c1", "p1", "demo", PrefixClaimed, false); err != nil {
		t.Fatalf("first claimed: %v", err)
	}
	_, err := a.Allocate("c2", "p2", "demo", PrefixClaimed, true)
	if err != ErrPrefixUnavailable {
		t.Fatalf("claimed conflict = %v, want refused (HM-010)", err)
	}
}

func TestGracePeriodRetainsPrefixForSameCredential(t *testing.T) {
	// HM-015/016: after release the prefix is held in grace and reclaimable
	// by the SAME credential; other credentials (even same principal) cannot.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, false)
	_, _ = a.Allocate("c1", "p1", "demo", PrefixEphemeral, false)
	a.Release("demo", "c1")
	// Same credential reclaims.
	if !a.Reclaim("demo", "c1") {
		t.Fatal("same credential could not reclaim in grace (HM-016)")
	}
	// Release again, try other credential of same principal.
	a.Release("demo", "c1")
	if a.Reclaim("demo", "c2") {
		t.Fatal("other credential reclaimed — HM-016 forbids (same principal is not enough)")
	}
}

func TestGracePeriodServes503Not404(t *testing.T) {
	// HM-017: during grace the prefix exists but not live → caller returns 503,
	// NOT 404.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, false)
	_, _ = a.Allocate("c1", "p1", "demo", PrefixEphemeral, false)
	a.Release("demo", "c1")
	live, exists := a.Serveable("demo")
	if live || !exists {
		t.Fatalf("grace: live=%v exists=%v, want false,true (HM-017)", live, exists)
	}
}

func TestClaimedPrefixUnaffectedByRelease(t *testing.T) {
	// HM-018: Release does not move a claimed prefix into grace.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), time.Minute, false)
	_, _ = a.Allocate("c1", "p1", "demo", PrefixClaimed, false)
	a.Release("demo", "c1")
	if _, err := a.Allocate("c2", "p2", "demo", PrefixClaimed, false); err != ErrPrefixUnavailable {
		t.Fatalf("claimed after release = %v, want still unavailable (HM-018)", err)
	}
}
