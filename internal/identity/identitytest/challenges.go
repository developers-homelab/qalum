// Package identitytest holds the contracts every implementation of an
// identity store must keep, written once and run against each backend: the
// in-memory one always, Redis when QALUM_TEST_REDIS_URL names one.
//
// A contract here is the store's half of an invariant the service relies on.
// The in-memory store used to be the only one, so those invariants lived in
// its code and nowhere else; a second backend that met the interface but not
// the invariant would have type-checked and been wrong.
package identitytest

import (
	"context"
	"crypto/rand"
	"fmt"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// ChallengeStoreContract checks the contract on identity.ChallengeStore. Each
// subtest gets a fresh store from newStore.
func ChallengeStoreContract(t *testing.T, newStore func(t *testing.T) identity.ChallengeStore) {
	t.Helper()
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

	t.Run("a nonce is spent exactly once", func(t *testing.T) {
		s := newStore(t)
		key, n := uniqueKey(t), nonce(t)
		mustIssue(t, s, key, n, now.Add(time.Minute))
		if !mustConsume(t, s, key, n, now) {
			t.Fatal("first Consume = false, want true")
		}
		if mustConsume(t, s, key, n, now) {
			t.Fatal("second Consume = true: a nonce was spent twice")
		}
	})

	t.Run("a nonce is not spendable after its expiry", func(t *testing.T) {
		s := newStore(t)
		key, n := uniqueKey(t), nonce(t)
		mustIssue(t, s, key, n, now.Add(time.Minute))
		if mustConsume(t, s, key, n, now.Add(time.Minute+time.Second)) {
			t.Fatal("Consume after expiry = true")
		}
	})

	t.Run("a nonce is spendable right up to its expiry", func(t *testing.T) {
		s := newStore(t)
		key, n := uniqueKey(t), nonce(t)
		mustIssue(t, s, key, n, now.Add(time.Minute))
		if !mustConsume(t, s, key, n, now.Add(time.Minute)) {
			t.Fatal("Consume at the expiry instant = false")
		}
	})

	t.Run("a nonce belongs to the key it was issued for", func(t *testing.T) {
		s := newStore(t)
		a, b, n := uniqueKey(t), uniqueKey(t), nonce(t)
		mustIssue(t, s, a, n, now.Add(time.Minute))
		if mustConsume(t, s, b, n, now) {
			t.Fatal("a nonce issued for one key was spent by another")
		}
		if !mustConsume(t, s, a, n, now) {
			t.Fatal("the nonce was lost by the other key's attempt")
		}
	})

	t.Run("a nonce never issued is not spendable", func(t *testing.T) {
		s := newStore(t)
		key := uniqueKey(t)
		mustIssue(t, s, key, nonce(t), now.Add(time.Minute))
		if mustConsume(t, s, key, nonce(t), now) {
			t.Fatal("an unissued nonce was accepted")
		}
	})

	t.Run("a second handshake in flight does not cancel the first", func(t *testing.T) {
		s := newStore(t)
		key, first, second := uniqueKey(t), nonce(t), nonce(t)
		mustIssue(t, s, key, first, now.Add(time.Minute))
		mustIssue(t, s, key, second, now.Add(time.Minute))
		if !mustConsume(t, s, key, second, now) || !mustConsume(t, s, key, first, now) {
			t.Fatal("both outstanding nonces should be spendable, in any order")
		}
	})

	t.Run("only the newest MaxOutstandingChallenges are kept per key", func(t *testing.T) {
		s := newStore(t)
		key := uniqueKey(t)
		var issued [][]byte
		for i := 0; i < identity.MaxOutstandingChallenges+3; i++ {
			n := nonce(t)
			issued = append(issued, n)
			mustIssue(t, s, key, n, now.Add(time.Minute))
		}
		for i, n := range issued {
			got := mustConsume(t, s, key, n, now)
			want := i >= 3
			if got != want {
				t.Errorf("nonce %d of %d: Consume = %v, want %v", i+1, len(issued), got, want)
			}
		}
	})
}

func mustIssue(t *testing.T, s identity.ChallengeStore, key string, n []byte, exp time.Time) {
	t.Helper()
	if err := s.Issue(context.Background(), key, n, exp); err != nil {
		t.Fatalf("Issue: %v", err)
	}
}

func mustConsume(t *testing.T, s identity.ChallengeStore, key string, n []byte, now time.Time) bool {
	t.Helper()
	ok, err := s.Consume(context.Background(), key, n, now)
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	return ok
}

func nonce(t *testing.T) []byte {
	t.Helper()
	n, err := identity.NewChallenge()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// uniqueKey keeps subtests apart when they share one Redis database.
func uniqueKey(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("test-key-%x", buf)
}
