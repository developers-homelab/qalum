//go:build integration

package routing

import (
	"testing"
	"time"
)

func TestPrincipalBudgetIgnoresGraceExpiredPrefixes(t *testing.T) {
	// Once grace lapses the prefix is no longer the principal's, so it must
	// not keep counting against them.
	a := NewPrefixAllocator(func(string) bool { return false }, time.Millisecond, false)
	a.SetMaxPerPrincipal(1)
	if _, err := a.Allocate("cred-a", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	a.Release("demo", "cred-a")
	time.Sleep(20 * time.Millisecond)

	if _, err := a.Allocate("cred-a", "p1", "other", PrefixEphemeral, false); err != nil {
		t.Fatalf("a grace-expired prefix still counted against the budget: %v", err)
	}
}

func TestAnExpiredGraceReadsAsNoSuchPrefix(t *testing.T) {
	// The data plane chooses 404 or 503 from this answer. It used to say "in
	// grace" for as long as the process ran -- the check looked at `released`
	// and never at `expires` -- so the public address of a tunnel that had
	// ended went on telling every caller to retry shortly, forever, while the
	// allocator was perfectly willing to hand the name to somebody else.
	a := NewPrefixAllocator(func(string) bool { return false }, 30*time.Millisecond, false)
	if _, err := a.Allocate("cred", "p1", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("allocate: %v", err)
	}
	a.Release("demo", "cred")

	if live, exists := a.Serveable("demo"); live || !exists {
		t.Fatalf("during grace: live=%v exists=%v, want false/true (503)", live, exists)
	}

	time.Sleep(60 * time.Millisecond)

	live, exists := a.Serveable("demo")
	if live || exists {
		t.Fatalf("after grace: live=%v exists=%v, want false/false (404)", live, exists)
	}
	// And the name really is free, which is what makes the 503 a lie.
	if _, err := a.Allocate("other", "p2", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("the expired prefix could not be re-allocated: %v", err)
	}
}

func TestCleanupRemovesExpiredAllocations(t *testing.T) {
	a := NewPrefixAllocator(func(string) bool { return false }, 10*time.Millisecond, false)
	for _, p := range []string{"one", "two"} {
		if _, err := a.Allocate("cred", "p1", p, PrefixEphemeral, false); err != nil {
			t.Fatalf("allocate %s: %v", p, err)
		}
		a.Release(p, "cred")
	}
	time.Sleep(30 * time.Millisecond)
	a.Cleanup(time.Now())

	a.mu.Lock()
	n := len(a.allocated)
	a.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d expired allocation(s) still in the table", n)
	}
}
