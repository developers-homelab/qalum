package identitytest

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// RegistrationStoreContract checks the contract on
// identity.DeviceRegistrationStore. Each subtest gets a fresh store.
func RegistrationStoreContract(t *testing.T, newStore func(t *testing.T) identity.DeviceRegistrationStore) {
	t.Helper()
	ctx := context.Background()

	t.Run("a registration reads back as it was written", func(t *testing.T) {
		s := newStore(t)
		want := NewRegistration(t)
		want.ClientAddress = "198.51.100.7"
		want.ClientAddressTrusted = true
		if err := s.CreateRegistration(ctx, want); err != nil {
			t.Fatalf("CreateRegistration: %v", err)
		}
		got, err := s.RegistrationByHandle(ctx, want.Handle)
		if err != nil {
			t.Fatalf("RegistrationByHandle: %v", err)
		}
		if got.Handle != want.Handle || !got.PublicKey.Equal(want.PublicKey) ||
			got.Hostname != want.Hostname || got.Label != want.Label ||
			got.ClientAddress != want.ClientAddress || got.ClientAddressTrusted != want.ClientAddressTrusted ||
			!got.CreatedAt.Equal(want.CreatedAt) || !got.ExpiresAt.Equal(want.ExpiresAt) ||
			got.Status != identity.RegistrationPending {
			t.Errorf("read back %+v, wrote %+v", got, want)
		}
	})

	t.Run("a handle is used once", func(t *testing.T) {
		s := newStore(t)
		r := NewRegistration(t)
		if err := s.CreateRegistration(ctx, r); err != nil {
			t.Fatalf("CreateRegistration: %v", err)
		}
		if err := s.CreateRegistration(ctx, r); !errors.Is(err, identity.ErrAlreadyExists) {
			t.Fatalf("second CreateRegistration = %v, want ErrAlreadyExists", err)
		}
	})

	t.Run("an unknown handle is not found", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.RegistrationByHandle(ctx, "never-issued"); !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("RegistrationByHandle = %v, want ErrNotFound", err)
		}
		_, err := s.UpdateRegistration(ctx, "never-issued", func(*identity.DeviceRegistration) error { return nil })
		if !errors.Is(err, identity.ErrNotFound) {
			t.Errorf("UpdateRegistration = %v, want ErrNotFound", err)
		}
	})

	t.Run("an update is written and returned", func(t *testing.T) {
		s := newStore(t)
		r := NewRegistration(t)
		if err := s.CreateRegistration(ctx, r); err != nil {
			t.Fatal(err)
		}
		at := r.CreatedAt.Add(time.Second)
		got, err := s.UpdateRegistration(ctx, r.Handle, func(x *identity.DeviceRegistration) error {
			x.Status = identity.RegistrationAwaitingConfirmation
			x.DecidedBy, x.DecidedAt = "p1", &at
			x.ConfirmationDigest, x.ConfirmationAttempts = []byte("digest"), 5
			return nil
		})
		if err != nil {
			t.Fatalf("UpdateRegistration: %v", err)
		}
		read, err := s.RegistrationByHandle(ctx, r.Handle)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range []*identity.DeviceRegistration{got, read} {
			if x.Status != identity.RegistrationAwaitingConfirmation || x.DecidedBy != "p1" ||
				x.DecidedAt == nil || !x.DecidedAt.Equal(at) ||
				string(x.ConfirmationDigest) != "digest" || x.ConfirmationAttempts != 5 {
				t.Errorf("after update: %+v", x)
			}
		}
	})

	t.Run("an update that fails writes nothing", func(t *testing.T) {
		s := newStore(t)
		r := NewRegistration(t)
		if err := s.CreateRegistration(ctx, r); err != nil {
			t.Fatal(err)
		}
		refuse := errors.New("refused")
		_, err := s.UpdateRegistration(ctx, r.Handle, func(x *identity.DeviceRegistration) error {
			x.Status = identity.RegistrationApproved
			return refuse
		})
		if !errors.Is(err, refuse) {
			t.Fatalf("UpdateRegistration = %v, want the function's error", err)
		}
		read, _ := s.RegistrationByHandle(ctx, r.Handle)
		if read.Status != identity.RegistrationPending {
			t.Errorf("status = %q after a refused update, want pending", read.Status)
		}
	})

	t.Run("racing updates each see the one before", func(t *testing.T) {
		// The property approval depends on: of many deciders reading
		// "pending" at once, exactly one moves it on, and every other sees
		// what that one wrote.
		s := newStore(t)
		r := NewRegistration(t)
		if err := s.CreateRegistration(ctx, r); err != nil {
			t.Fatal(err)
		}
		const racers = 12
		var wg sync.WaitGroup
		var mu sync.Mutex
		won := 0
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := s.UpdateRegistration(ctx, r.Handle, func(x *identity.DeviceRegistration) error {
					if x.Status != identity.RegistrationPending {
						return identity.ErrRegistrationDecided
					}
					x.Status = identity.RegistrationApproving
					return nil
				})
				if err == nil {
					mu.Lock()
					won++
					mu.Unlock()
				} else if !errors.Is(err, identity.ErrRegistrationDecided) {
					t.Errorf("UpdateRegistration: %v", err)
				}
			}()
		}
		wg.Wait()
		if won != 1 {
			t.Fatalf("%d of %d racing deciders moved the registration on, want exactly 1", won, racers)
		}
	})
}

// NewRegistration returns a pending registration with a fresh handle and key,
// expiring ten minutes from now.
func NewRegistration(t *testing.T) *identity.DeviceRegistration {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := identity.NewHandle()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	return &identity.DeviceRegistration{
		Handle: handle, PublicKey: pub, Hostname: "laptop", Label: "work",
		CreatedAt: now, ExpiresAt: now.Add(identity.DefaultRegistrationTTL),
		Status: identity.RegistrationPending,
	}
}
