package identity

import (
	"context"
	"crypto/ed25519"
	"errors"
	"testing"
	"time"
)

func memRegistration(t *testing.T, created time.Time) *DeviceRegistration {
	t.Helper()
	handle, err := NewHandle()
	if err != nil {
		t.Fatal(err)
	}
	return &DeviceRegistration{
		Handle: handle, PublicKey: make(ed25519.PublicKey, ed25519.PublicKeySize),
		CreatedAt: created, ExpiresAt: created.Add(DefaultRegistrationTTL),
		Status: RegistrationPending,
	}
}

func TestAnExpiredRegistrationIsForgottenAfterTheRetention(t *testing.T) {
	// The defect this replaces: the table had no DELETE anywhere, so every
	// login left a row forever, and the endpoint that writes them takes no
	// credential.
	s := NewMemoryRegistrationStore()
	ctx := context.Background()
	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	r := memRegistration(t, t0)
	if err := s.CreateRegistration(ctx, r); err != nil {
		t.Fatal(err)
	}

	if n := s.Cleanup(r.ExpiresAt.Add(RegistrationRetention)); n != 0 {
		t.Fatalf("Cleanup at the end of the retention removed %d; the CLI may still poll once more", n)
	}
	if _, err := s.RegistrationByHandle(ctx, r.Handle); err != nil {
		t.Fatalf("still within retention: %v", err)
	}
	if n := s.Cleanup(r.ExpiresAt.Add(RegistrationRetention + time.Second)); n != 1 {
		t.Fatalf("Cleanup past the retention removed %d, want 1", n)
	}
	if _, err := s.RegistrationByHandle(ctx, r.Handle); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RegistrationByHandle after cleanup = %v, want ErrNotFound", err)
	}
}

func TestAFullStoreRefusesRatherThanGrows(t *testing.T) {
	s := NewMemoryRegistrationStore()
	s.setMax(2)
	ctx := context.Background()
	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		if err := s.CreateRegistration(ctx, memRegistration(t, t0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateRegistration(ctx, memRegistration(t, t0)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a third registration in a store of two = %v, want ErrUnavailable", err)
	}
	// Once the first two are past retention, a new one makes room by
	// forgetting them rather than refusing.
	later := t0.Add(DefaultRegistrationTTL + RegistrationRetention + time.Minute)
	if err := s.CreateRegistration(ctx, memRegistration(t, later)); err != nil {
		t.Fatalf("a registration after the others lapsed: %v", err)
	}
}

func TestAStoredRegistrationIsNotSharedWithTheCaller(t *testing.T) {
	s := NewMemoryRegistrationStore()
	ctx := context.Background()
	r := memRegistration(t, time.Now().UTC())
	if err := s.CreateRegistration(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.Status = RegistrationApproved
	got, _ := s.RegistrationByHandle(ctx, r.Handle)
	if got.Status != RegistrationPending {
		t.Fatal("changing the caller's copy changed the stored registration")
	}
	got.Status = RegistrationRejected
	again, _ := s.RegistrationByHandle(ctx, r.Handle)
	if again.Status != RegistrationPending {
		t.Fatal("changing a returned copy changed the stored registration")
	}
}

func TestAnIPv6SourceIsCountedByItsSlash64(t *testing.T) {
	// One end user is handed a whole /64; counting per address would let
	// them change address between guesses.
	a := ThrottleSourceKey("2001:db8:1:2::1")
	b := ThrottleSourceKey("2001:db8:1:2:ffff::9")
	c := ThrottleSourceKey("2001:db8:1:3::1")
	if a != b {
		t.Errorf("two addresses in one /64 are counted apart: %q vs %q", a, b)
	}
	if a == c {
		t.Errorf("two /64s are counted together: %q", a)
	}
	if got := ThrottleSourceKey("198.51.100.9"); got != "s:198.51.100.9" {
		t.Errorf("IPv4 source key = %q", got)
	}
}
