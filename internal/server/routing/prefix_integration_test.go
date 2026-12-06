//go:build integration

package routing

import (
	"testing"
	"time"
)

func TestGraceExpiryReallocatable(t *testing.T) {
	// HM-015: after the grace period expires, the prefix becomes allocatable.
	a := NewPrefixAllocator(reservedFn(DefaultReservedLabels()), 10*time.Millisecond, false)
	_, _ = a.Allocate("c1", "p1", "demo", PrefixEphemeral, false)
	a.Release("demo", "c1")
	time.Sleep(20 * time.Millisecond)
	a.Cleanup(time.Now())
	if _, err := a.Allocate("c2", "p2", "demo", PrefixEphemeral, false); err != nil {
		t.Fatalf("after grace expired, reallocate = %v, want ok (HM-015)", err)
	}
}
