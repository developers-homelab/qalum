package identitytest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// LoginThrottleContract checks the contract on identity.LoginThrottle (ID-022).
func LoginThrottleContract(t *testing.T, newThrottle func(t *testing.T) identity.LoginThrottle) {
	t.Helper()
	ctx := context.Background()
	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	pair, acct := identity.PairThrottle, identity.AccountThrottle

	reserve := func(t *testing.T, th identity.LoginThrottle, account, source string, at time.Time) time.Duration {
		t.Helper()
		w, err := th.Reserve(ctx, account, source, at)
		if err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		return w
	}
	// fail reserves n attempts that turn out wrong, all at at.
	fail := func(t *testing.T, th identity.LoginThrottle, account, source string, at time.Time, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if w := reserve(t, th, account, source, at); w != 0 {
				t.Fatalf("attempt %d of %d was refused (%v) where the policy allows it", i+1, n, w)
			}
		}
	}
	succeed := func(t *testing.T, th identity.LoginThrottle, account, source string, at time.Time) {
		t.Helper()
		if w := reserve(t, th, account, source, at); w != 0 {
			t.Fatalf("the right password was refused (%v) where the policy allows it", w)
		}
		if err := th.Succeed(ctx, account, source, at); err != nil {
			t.Fatalf("Succeed: %v", err)
		}
	}
	// spread fails n attempts at account from new sources, a few from each,
	// so that only the account as a whole adds up to anything.
	spread := func(t *testing.T, th identity.LoginThrottle, account string, at time.Time, n int) {
		t.Helper()
		prefix := uniqueKey(t)
		for i := 0; n > 0; i++ {
			k := min(pair.Free-1, n)
			fail(t, th, account, fmt.Sprintf("%s-%d", prefix, i), at, k)
			n -= k
		}
	}

	t.Run("a pair's free attempts and the first counted one are allowed", func(t *testing.T) {
		th, a, src := newThrottle(t), uniqueKey(t), uniqueKey(t)
		fail(t, th, a, src, t0, pair.Free+1)
		if w := reserve(t, th, a, src, t0); w != pair.Base {
			t.Fatalf("after %d failures: wait = %v, want %v", pair.Free+1, w, pair.Base)
		}
	})

	t.Run("each failure past the free ones doubles the wait", func(t *testing.T) {
		th, a, src := newThrottle(t), uniqueKey(t), uniqueKey(t)
		fail(t, th, a, src, t0, pair.Free+1)
		at := t0
		for _, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
			if w := reserve(t, th, a, src, at); w != want {
				t.Fatalf("wait = %v, want %v", w, want)
			}
			at = at.Add(want)
			fail(t, th, a, src, at, 1)
		}
	})

	t.Run("a refused attempt is not counted", func(t *testing.T) {
		th, a, src := newThrottle(t), uniqueKey(t), uniqueKey(t)
		fail(t, th, a, src, t0, pair.Free+1)
		for i := 0; i < 5; i++ {
			reserve(t, th, a, src, t0) // refused, and must not lengthen the wait
		}
		if w := reserve(t, th, a, src, t0); w != pair.Base {
			t.Fatalf("wait after refused attempts = %v, want still %v", w, pair.Base)
		}
	})

	t.Run("a quiet spell forgets", func(t *testing.T) {
		th, a, src := newThrottle(t), uniqueKey(t), uniqueKey(t)
		fail(t, th, a, src, t0, pair.Free+1)
		later := t0.Add(pair.Forget + time.Second)
		fail(t, th, a, src, later, pair.Free+1)
	})

	t.Run("one source's guessing does not hold up another source", func(t *testing.T) {
		// The defect this split fixed: with the account counted across every
		// source, anybody who knew a username kept its owner waiting with a
		// wrong password every quarter of an hour.
		th, a, guesser, owner := newThrottle(t), uniqueKey(t), uniqueKey(t), uniqueKey(t)
		fail(t, th, a, guesser, t0, pair.Free+1)
		if w := reserve(t, th, a, guesser, t0); w != pair.Base {
			t.Fatalf("the guessing source waits %v, want %v", w, pair.Base)
		}
		if w := reserve(t, th, a, owner, t0); w != 0 {
			t.Fatalf("another source waits %v because of the guesser", w)
		}
	})

	t.Run("guessing spread over many sources makes the account wait", func(t *testing.T) {
		th, a := newThrottle(t), uniqueKey(t)
		spread(t, th, a, t0, acct.Free+1)
		if w := reserve(t, th, a, uniqueKey(t), t0); w != acct.Base {
			t.Fatalf("a new source at an account with %d failures spread out waits %v, want %v", acct.Free+1, w, acct.Base)
		}
	})

	t.Run("a familiar source does not wait for the account but does for its own pair", func(t *testing.T) {
		th, a, home := newThrottle(t), uniqueKey(t), uniqueKey(t)
		succeed(t, th, a, home, t0)
		spread(t, th, a, t0, acct.Free+1)
		if w := reserve(t, th, a, uniqueKey(t), t0); w == 0 {
			t.Fatal("a new source did not wait for the account")
		}
		fail(t, th, a, home, t0, pair.Free+1)
		if w := reserve(t, th, a, home, t0); w != pair.Base {
			t.Fatalf("the familiar source after its own failures waits %v, want its pair's %v", w, pair.Base)
		}
	})

	t.Run("a source stops being familiar after FamiliarFor", func(t *testing.T) {
		th, a, home := newThrottle(t), uniqueKey(t), uniqueKey(t)
		succeed(t, th, a, home, t0)
		later := t0.Add(identity.FamiliarFor + time.Second)
		spread(t, th, a, later, acct.Free+1)
		if w := reserve(t, th, a, home, later); w != acct.Base {
			t.Fatalf("a source last logged in from %v ago waits %v, want the account's %v", identity.FamiliarFor+time.Second, w, acct.Base)
		}
	})

	t.Run("a success clears the pair", func(t *testing.T) {
		th, a, src := newThrottle(t), uniqueKey(t), uniqueKey(t)
		fail(t, th, a, src, t0, pair.Free)
		succeed(t, th, a, src, t0)
		fail(t, th, a, src, t0, pair.Free+1)
	})

	t.Run("a success gives the source its attempt back and keeps the rest", func(t *testing.T) {
		th, src := newThrottle(t), uniqueKey(t)
		// The source's free failures, each against a different account so
		// that no pair gets in the way.
		fail1 := func(n int) {
			for i := 0; i < n; i++ {
				fail(t, th, uniqueKey(t), src, t0, 1)
			}
		}
		fail1(identity.SourceThrottle.Free)
		succeed(t, th, uniqueKey(t), src, t0)
		// Still Free failures: one more is allowed, and then the source waits.
		fail1(1)
		if w := reserve(t, th, uniqueKey(t), src, t0); w != identity.SourceThrottle.Base {
			t.Fatalf("source wait = %v, want %v: a success must not clear the source's earlier failures", w, identity.SourceThrottle.Base)
		}
	})

	t.Run("a success gives the account its attempt back and keeps the rest", func(t *testing.T) {
		th, a := newThrottle(t), uniqueKey(t)
		spread(t, th, a, t0, acct.Free)
		succeed(t, th, a, uniqueKey(t), t0)
		spread(t, th, a, t0, 1)
		if w := reserve(t, th, a, uniqueKey(t), t0); w != acct.Base {
			t.Fatalf("account wait = %v, want %v: the owner logging in must not wipe somebody else's guesses", w, acct.Base)
		}
	})

	t.Run("accounts are separate and an empty source is one unknown source", func(t *testing.T) {
		th, a, b := newThrottle(t), uniqueKey(t), uniqueKey(t)
		fail(t, th, a, "", t0, pair.Free+1)
		if w := reserve(t, th, b, "", t0); w != 0 {
			t.Errorf("another account waits %v", w)
		}
		if w := reserve(t, th, a, "", t0); w != pair.Base {
			t.Errorf("attempts without a source at the account that failed wait %v, want %v", w, pair.Base)
		}
		// No source count: many accounts tried without one do not add up.
		for i := 0; i <= identity.SourceThrottle.Free+1; i++ {
			if w := reserve(t, th, uniqueKey(t), "", t0); w != 0 {
				t.Fatalf("attempt %d without a source at a new account waits %v", i+1, w)
			}
		}
	})

	t.Run("a parallel burst is counted one attempt at a time", func(t *testing.T) {
		// The defect: checking first and counting after the password check
		// let every request in a burst see "no wait". Of 20 at once, exactly
		// the free ones and the first counted one may go through.
		th, a, src := newThrottle(t), uniqueKey(t), uniqueKey(t)
		const burst = 20
		var wg sync.WaitGroup
		var mu sync.Mutex
		allowed := 0
		for i := 0; i < burst; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w, err := th.Reserve(ctx, a, src, t0)
				if err != nil {
					t.Errorf("Reserve: %v", err)
					return
				}
				if w == 0 {
					mu.Lock()
					allowed++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if allowed != pair.Free+1 {
			t.Fatalf("%d of %d parallel attempts went through, want %d", allowed, burst, pair.Free+1)
		}
	})
}
