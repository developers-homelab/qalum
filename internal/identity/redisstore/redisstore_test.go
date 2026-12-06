//go:build integration

package redisstore

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/developers-homelab/qalum/internal/cache"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/identitytest"
)

// testRedis connects to the Redis named by QALUM_TEST_REDIS_URL, or skips.
// Tests share the database and keep apart by using random key ids.
func testRedis(t *testing.T) redis.UniversalClient {
	t.Helper()
	url := os.Getenv("QALUM_TEST_REDIS_URL")
	if url == "" {
		t.Skip("QALUM_TEST_REDIS_URL is not set")
	}
	c, err := cache.Open(context.Background(), url)
	if err != nil {
		t.Fatalf("cache.Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestTheRedisChallengeStoreKeepsTheContract(t *testing.T) {
	rdb := testRedis(t)
	identitytest.ChallengeStoreContract(t, func(*testing.T) identity.ChallengeStore {
		return NewChallengeStore(rdb)
	})
}

func TestTheRedisRegistrationStoreKeepsTheContract(t *testing.T) {
	rdb := testRedis(t)
	identitytest.RegistrationStoreContract(t, func(*testing.T) identity.DeviceRegistrationStore {
		return NewRegistrationStore(rdb)
	})
}

func TestRedisForgetsARegistrationOnItsOwn(t *testing.T) {
	// #4 in Redis: the key carries its own expiry, so nothing has to come
	// along and delete it. An update keeps that expiry.
	rdb := testRedis(t)
	s := NewRegistrationStore(rdb)
	ctx := context.Background()
	r := identitytest.NewRegistration(t)
	if err := s.CreateRegistration(ctx, r); err != nil {
		t.Fatal(err)
	}
	want := time.Until(r.ExpiresAt.Add(identity.RegistrationRetention))
	check := func(when string) {
		t.Helper()
		ttl, err := rdb.PTTL(ctx, registrationKey(r.Handle)).Result()
		if err != nil {
			t.Fatal(err)
		}
		if ttl <= 0 || ttl > want+time.Second || ttl < want-5*time.Second {
			t.Fatalf("%s: TTL = %v, want about %v", when, ttl, want)
		}
	}
	check("after create")
	if _, err := s.UpdateRegistration(ctx, r.Handle, func(x *identity.DeviceRegistration) error {
		x.Status = identity.RegistrationRejected
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check("after update")
}

func TestTheRedisThrottleKeepsTheContract(t *testing.T) {
	rdb := testRedis(t)
	identitytest.LoginThrottleContract(t, func(*testing.T) identity.LoginThrottle {
		return NewThrottle(rdb)
	})
}

func TestInstancesSharingTheCacheShareTheCount(t *testing.T) {
	// The defect: with the count in each process, N instances meant N times
	// the guesses. Two clients, as two instances would have.
	a, b := NewThrottle(testRedis(t)), NewThrottle(testRedis(t))
	ctx := context.Background()
	// Milliseconds, as Redis keeps them.
	now := time.Now().UTC().Truncate(time.Millisecond)
	account := "shared-" + identitytest.NewRegistration(t).Handle
	for i := 0; i <= identity.PairThrottle.Free; i++ {
		th := a
		if i%2 == 1 {
			th = b
		}
		if w, err := th.Reserve(ctx, account, "", now); err != nil || w != 0 {
			t.Fatalf("attempt %d: wait = %v, %v; want it allowed", i+1, w, err)
		}
	}
	for name, th := range map[string]*Throttle{"a": a, "b": b} {
		if w, err := th.Reserve(ctx, account, "", now); err != nil || w != time.Second {
			t.Errorf("instance %s: wait = %v, %v; want 1s from failures counted at both", name, w, err)
		}
	}
}

func TestTheRedisRegistrationStoreIsBounded(t *testing.T) {
	// Like the in-memory store: a flood of anonymous registrations stops at
	// the bound with a 503 instead of filling the cache the challenges and
	// the throttle share.
	rdb := testRedis(t)
	s := NewRegistrationStore(rdb)
	s.index = keyPrefix + "reg-index-test-" + identitytest.NewRegistration(t).Handle
	s.max = 2
	ctx := context.Background()
	t.Cleanup(func() { rdb.Del(ctx, s.index) })
	for i := 0; i < 2; i++ {
		if err := s.CreateRegistration(ctx, identitytest.NewRegistration(t)); err != nil {
			t.Fatalf("registration %d: %v", i+1, err)
		}
	}
	if err := s.CreateRegistration(ctx, identitytest.NewRegistration(t)); !errors.Is(err, identity.ErrUnavailable) {
		t.Fatalf("a third registration in a store of two = %v, want ErrUnavailable", err)
	}
	// Lapsed entries make room: one created long ago is no longer counted.
	old := identitytest.NewRegistration(t)
	old.CreatedAt = old.CreatedAt.Add(time.Hour)
	if n, _ := rdb.ZRemRangeByScore(ctx, s.index, "-inf", "+inf").Result(); n != 2 {
		t.Fatalf("index held %d entries, want 2", n)
	}
	if err := s.CreateRegistration(ctx, old); err != nil {
		t.Fatalf("after the index emptied: %v", err)
	}
}
