//go:build integration

package sqlitestore

import (
	"context"
	"crypto/ed25519"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// devicelogin_test.go drives the login flow of AUTH-010..AUTH-015 and
// AUTH-026 with the registrations in the cache (here, its in-memory form) and
// the keys in a real database, because the properties that matter are about
// the two together: what survives a second decision, what an expired window
// does, and that no decision leaves a key nobody asked for.

func newLoginService(t *testing.T) (*PrincipalStore, *KeyStore, *identity.DeviceLoginService) {
	t.Helper()
	ps, ks := newKeyStore(t)
	return ps, ks, &identity.DeviceLoginService{Regs: identity.NewMemoryRegistrationStore(), Keys: ks}
}

func register(t *testing.T, svc *identity.DeviceLoginService, pub ed25519.PublicKey, hostname string) *identity.DeviceRegistration {
	t.Helper()
	reg, err := svc.Register(context.Background(), identity.RegistrationRequest{PublicKey: pub, Hostname: hostname})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	return reg
}

// confirmFor asks for a confirmation code from the named accounts only.
type confirmFor map[string]bool

func (c confirmFor) DeviceLoginConfirmation(_ context.Context, principalID string) (bool, error) {
	return c[principalID], nil
}

func TestLoginIsNotADeviceAuthorizationGrant(t *testing.T) {
	// AUTH-010: no user code, and nothing a person is asked to type. What the
	// client gets back is a handle it polls with, and its entropy is the
	// reason it is not typeable.
	_, _, svc := newLoginService(t)
	pub, _ := newKeyPair(t)

	reg := register(t, svc, pub, "remote-box")
	if len(reg.Handle) != 43 {
		t.Errorf("handle is %d characters; a user code would be eight", len(reg.Handle))
	}
	if reg.Status != identity.RegistrationPending {
		t.Errorf("status = %q, want pending", reg.Status)
	}
}

func TestApprovalTurnsAPendingKeyIntoACredential(t *testing.T) {
	ps, ks, svc := newLoginService(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)

	reg, err := svc.Register(ctx, identity.RegistrationRequest{
		PublicKey: pub, Hostname: "laptop", Label: "work",
		ClientAddress: "198.51.100.7", ClientAddressTrusted: true,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Before approval the key authenticates nobody.
	if _, err := ks.DeviceKeyByPublicKey(ctx, pub); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("a pending registration already created a device key: %v", err)
	}

	approval, err := svc.Approve(ctx, reg.Handle, "p1")
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	key := approval.Key
	if key == nil || approval.ConfirmationCode != "" {
		t.Fatalf("approval = %+v, want a key and no code: p1 does not ask for one", approval)
	}
	if key.PrincipalID != "p1" {
		t.Errorf("the key belongs to %q, want p1", key.PrincipalID)
	}
	if key.Hostname != "laptop" {
		t.Errorf("hostname = %q; the registration's hostname did not carry over (AUTH-015)", key.Hostname)
	}
	stored, err := ks.DeviceKeyByID(ctx, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RegisteredFrom != "198.51.100.7" || !stored.RegisteredFromTrusted {
		t.Errorf("stored key came from %q (trusted %v), want 198.51.100.7 (trusted): AUTH-027",
			stored.RegisteredFrom, stored.RegisteredFromTrusted)
	}

	polled, err := svc.Poll(ctx, reg.Handle)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if polled.Status != identity.RegistrationApproved || polled.DeviceKeyID != key.ID {
		t.Errorf("poll after approval = %+v, want approved naming %s", polled, key.ID)
	}
}

func TestRejectionIsReportedToThePollingClient(t *testing.T) {
	// Otherwise the CLI waits out the whole window and the user is left
	// guessing whether they clicked the wrong button.
	ps, _, svc := newLoginService(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)

	reg := register(t, svc, pub, "laptop")
	if err := svc.Reject(ctx, reg.Handle, "p1"); err != nil {
		t.Fatalf("Reject: %v", err)
	}
	polled, err := svc.Poll(ctx, reg.Handle)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if polled.Status != identity.RegistrationRejected {
		t.Errorf("status = %q, want rejected", polled.Status)
	}
}

func TestAnExpiredRegistrationIsReportedExpiredAndCannotBeApproved(t *testing.T) {
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")

	clock := time.Now().UTC()
	svc := &identity.DeviceLoginService{
		Regs: identity.NewMemoryRegistrationStore(), Keys: ks, TTL: time.Minute,
		Now: func() time.Time { return clock },
	}
	pub, _ := newKeyPair(t)
	reg := register(t, svc, pub, "laptop")

	clock = clock.Add(2 * time.Minute)

	polled, err := svc.Poll(ctx, reg.Handle)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if polled.Status != identity.RegistrationExpired {
		t.Errorf("status = %q, want expired; a client would poll on forever", polled.Status)
	}
	if _, err := svc.Approve(ctx, reg.Handle, "p1"); !errors.Is(err, identity.ErrRegistrationExpired) {
		t.Fatalf("approving after the window = %v, want ErrRegistrationExpired", err)
	}
	if _, err := ks.DeviceKeyByPublicKey(ctx, pub); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("an expired registration produced a key: %v", err)
	}
}

func TestOnlyOneApprovalProducesACredential(t *testing.T) {
	ps, ks, svc := newLoginService(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	seedPrincipal(t, ps, "p2", "local", "ops")
	pub, _ := newKeyPair(t)

	reg := register(t, svc, pub, "laptop")
	if _, err := svc.Approve(ctx, reg.Handle, "p1"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if _, err := svc.Approve(ctx, reg.Handle, "p2"); !errors.Is(err, identity.ErrRegistrationDecided) {
		t.Fatalf("a second approval was accepted: %v", err)
	}

	keys, err := ks.DeviceKeysByPrincipal(ctx, "p2")
	if err != nil {
		t.Fatalf("DeviceKeysByPrincipal: %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("the second approver got %d key(s) from an already-decided registration", len(keys))
	}
}

func TestRacingDecisionsLeaveNoKeyBehind(t *testing.T) {
	// The defect this replaces: the key was written before the decision, so
	// when an approval lost to a rejection (or to another approval) its key
	// stayed in the table, live, bound to the loser.
	ps, ks, svc := newLoginService(t)
	ctx := context.Background()
	for _, id := range []string{"p1", "p2", "p3", "p4"} {
		seedPrincipal(t, ps, id, "local", id)
	}
	for round := 0; round < 20; round++ {
		pub, _ := newKeyPair(t)
		reg := register(t, svc, pub, "laptop")

		var wg sync.WaitGroup
		var mu sync.Mutex
		approved, rejected := 0, 0
		for i, id := range []string{"p1", "p2", "p3", "p4"} {
			wg.Add(1)
			go func(reject bool, id string) {
				defer wg.Done()
				var err error
				if reject {
					err = svc.Reject(ctx, reg.Handle, id)
				} else {
					_, err = svc.Approve(ctx, reg.Handle, id)
				}
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil && reject:
					rejected++
				case err == nil:
					approved++
				case !errors.Is(err, identity.ErrRegistrationDecided):
					t.Errorf("decision: %v", err)
				}
			}(i%2 == 1, id)
		}
		wg.Wait()
		if approved+rejected != 1 {
			t.Fatalf("round %d: %d approvals and %d rejections landed, want exactly one decision", round, approved, rejected)
		}
		_, err := ks.DeviceKeyByPublicKey(ctx, pub)
		if rejected == 1 && !errors.Is(err, identity.ErrNotFound) {
			t.Fatalf("round %d: the rejection won and a key exists anyway (%v)", round, err)
		}
		if approved == 1 && err != nil {
			t.Fatalf("round %d: the approval won and there is no key: %v", round, err)
		}
	}
}

func TestThePublicKeyCannotBeBoundToASecondAccount(t *testing.T) {
	// Two rows for one key pair make revocation ambiguous: revoking one leaves
	// the machine working through the other.
	ps, _, svc := newLoginService(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	seedPrincipal(t, ps, "p2", "local", "ops")
	pub, _ := newKeyPair(t)

	first := register(t, svc, pub, "laptop")
	if _, err := svc.Approve(ctx, first.Handle, "p1"); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	second := register(t, svc, pub, "laptop")
	if _, err := svc.Approve(ctx, second.Handle, "p2"); !errors.Is(err, identity.ErrAlreadyExists) {
		t.Fatalf("the same public key was bound to a second principal: %v", err)
	}
	polled, _ := svc.Poll(ctx, second.Handle)
	if polled.Status != identity.RegistrationFailed {
		t.Errorf("status = %q after the key could not be written, want failed: the CLI would poll a registration nobody will finish", polled.Status)
	}
}

func TestTheSameAccountApprovingTheSameKeyAgainGetsTheSameKey(t *testing.T) {
	// The key is written by public key, idempotently, which is what lets the
	// decision and the write live in different stores: a retry finds the row
	// the first attempt wrote rather than failing on it.
	ps, ks, svc := newLoginService(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)

	first, err := svc.Approve(ctx, register(t, svc, pub, "laptop").Handle, "p1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.Approve(ctx, register(t, svc, pub, "laptop").Handle, "p1")
	if err != nil {
		t.Fatalf("second approval by the same account: %v", err)
	}
	if second.Key.ID != first.Key.ID {
		t.Errorf("second approval made key %s, want the existing %s", second.Key.ID, first.Key.ID)
	}
	keys, _ := ks.DeviceKeysByPrincipal(ctx, "p1")
	if len(keys) != 1 {
		t.Errorf("p1 holds %d keys for one key pair", len(keys))
	}
}

func TestAnAccountThatAsksForACodeGetsNoKeyUntilTheCodeIsTyped(t *testing.T) {
	// AUTH-026: the approver is shown a code; the key exists only once the
	// CLI presents it. Somebody phished into approving an attacker's login is
	// left holding a code the attacker does not have.
	ps, ks, svc := newLoginService(t)
	svc.Confirmation = confirmFor{"p1": true}
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)
	reg := register(t, svc, pub, "laptop")

	if need, _ := svc.ConfirmationRequired(ctx, "p1"); !need {
		t.Fatal("ConfirmationRequired(p1) = false")
	}
	approval, err := svc.Approve(ctx, reg.Handle, "p1")
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if approval.Key != nil || len(approval.ConfirmationCode) != 9 {
		t.Fatalf("approval = %+v, want no key and a XXXX-XXXX code", approval)
	}
	if _, err := ks.DeviceKeyByPublicKey(ctx, pub); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("a key exists before the code was typed: %v", err)
	}
	polled, _ := svc.Poll(ctx, reg.Handle)
	if polled.Status != identity.RegistrationAwaitingConfirmation {
		t.Fatalf("status = %q, want awaiting_confirmation", polled.Status)
	}
	if string(polled.ConfirmationDigest) == approval.ConfirmationCode {
		t.Fatal("the code itself is stored")
	}

	// Typed loosely: lower case, no separator, O for 0 and so on.
	code := approval.ConfirmationCode
	key, err := svc.Confirm(ctx, reg.Handle, strings.ToLower(" "+code[:4]+code[5:]+" "))
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if key.PrincipalID != "p1" {
		t.Errorf("key belongs to %q, want p1", key.PrincipalID)
	}
	polled, _ = svc.Poll(ctx, reg.Handle)
	if polled.Status != identity.RegistrationApproved || polled.DeviceKeyID != key.ID {
		t.Errorf("after the code: %+v", polled)
	}
	if _, err := svc.Confirm(ctx, reg.Handle, approval.ConfirmationCode); !errors.Is(err, identity.ErrRegistrationDecided) {
		t.Errorf("a second Confirm = %v, want ErrRegistrationDecided", err)
	}
}

func TestWrongCodesEndTheRegistration(t *testing.T) {
	ps, ks, svc := newLoginService(t)
	svc.Confirmation = confirmFor{"p1": true}
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)
	reg := register(t, svc, pub, "laptop")
	approval, err := svc.Approve(ctx, reg.Handle, "p1")
	if err != nil {
		t.Fatal(err)
	}

	for want := identity.ConfirmationAttempts - 1; want >= 0; want-- {
		_, err := svc.Confirm(ctx, reg.Handle, "0000-0000")
		var mismatch *identity.ConfirmationMismatchError
		if !errors.As(err, &mismatch) || mismatch.Remaining != want {
			t.Fatalf("Confirm(wrong) = %v, want a mismatch with %d left", err, want)
		}
	}
	polled, _ := svc.Poll(ctx, reg.Handle)
	if polled.Status != identity.RegistrationRejected {
		t.Fatalf("status after %d wrong codes = %q, want rejected", identity.ConfirmationAttempts, polled.Status)
	}
	if _, err := svc.Confirm(ctx, reg.Handle, approval.ConfirmationCode); err == nil {
		t.Fatal("the right code was accepted after the attempts ran out")
	}
	if _, err := ks.DeviceKeyByPublicKey(ctx, pub); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("a key exists after the registration was rejected: %v", err)
	}
}

func TestOnlyTheApproverCanCancelWhileTheCodeIsOutstanding(t *testing.T) {
	ps, _, svc := newLoginService(t)
	svc.Confirmation = confirmFor{"p1": true}
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	seedPrincipal(t, ps, "p2", "local", "ops")
	pub, _ := newKeyPair(t)
	reg := register(t, svc, pub, "laptop")
	if _, err := svc.Approve(ctx, reg.Handle, "p1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Reject(ctx, reg.Handle, "p2"); !errors.Is(err, identity.ErrRegistrationDecided) {
		t.Fatalf("somebody else cancelled p1's approval: %v", err)
	}
	if err := svc.Reject(ctx, reg.Handle, "p1"); err != nil {
		t.Fatalf("the approver could not cancel: %v", err)
	}
	polled, _ := svc.Poll(ctx, reg.Handle)
	if polled.Status != identity.RegistrationRejected {
		t.Errorf("status = %q, want rejected", polled.Status)
	}
}

func TestACodeOfferedBeforeApprovalIsNotACodeForAnything(t *testing.T) {
	_, _, svc := newLoginService(t)
	pub, _ := newKeyPair(t)
	reg := register(t, svc, pub, "laptop")
	if _, err := svc.Confirm(context.Background(), reg.Handle, "ABCD-EFGH"); !errors.Is(err, identity.ErrNotAwaitingConfirmation) {
		t.Errorf("Confirm on a pending registration = %v, want ErrNotAwaitingConfirmation", err)
	}
}

func TestManualEntryProducesTheSameCredential(t *testing.T) {
	// AUTH-014: a machine that can neither open a browser nor copy a URL out
	// of one is still able to get a key registered, and what it gets is an
	// ordinary device key rather than a lesser one. Nobody else is asked, so
	// there is no confirmation code either.
	ps, ks, svc := newLoginService(t)
	svc.Confirmation = confirmFor{"p1": true}
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)

	key, err := svc.RegisterDirect(ctx, "p1", pub, "airgapped", "manual")
	if err != nil {
		t.Fatalf("RegisterDirect: %v", err)
	}
	got, err := ks.DeviceKeyByPublicKey(ctx, pub)
	if err != nil {
		t.Fatalf("DeviceKeyByPublicKey: %v", err)
	}
	if got.ID != key.ID || got.PrincipalID != "p1" || got.IsRevoked() {
		t.Errorf("manual entry produced %+v", got)
	}
}

func TestRegisteringAKeyOfTheWrongSizeIsRefused(t *testing.T) {
	_, _, svc := newLoginService(t)
	if _, err := svc.Register(context.Background(), identity.RegistrationRequest{PublicKey: []byte("too short")}); err == nil {
		t.Fatal("a public key that is not Ed25519-sized was accepted")
	}
}

func TestAnApprovalOutlivesTheRequestThatClaimedIt(t *testing.T) {
	// Once the decision is claimed, the browser closing the tab (the
	// request's context ending) must not leave the registration half-way.
	ps, ks, svc := newLoginService(t)
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)
	reg := register(t, svc, pub, "laptop")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	approval, err := svc.Approve(ctx, reg.Handle, "p1")
	if err != nil {
		t.Fatalf("Approve with a cancelled request: %v", err)
	}
	if _, err := ks.DeviceKeyByID(context.Background(), approval.Key.ID); err != nil {
		t.Fatalf("the key was not written: %v", err)
	}
}

func TestARegistrationLeftApprovingCatchesUpWithItsKey(t *testing.T) {
	// The key was written and the process stopped before recording it: the
	// poll finds the key and reports the login approved.
	ps, ks, svc := newLoginService(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)
	reg := register(t, svc, pub, "laptop")
	now := time.Now().UTC()
	if _, err := svc.Regs.UpdateRegistration(ctx, reg.Handle, func(r *identity.DeviceRegistration) error {
		r.Status, r.DecidedBy, r.DecidedAt = identity.RegistrationApproving, "p1", &now
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := ks.CreateDeviceKey(ctx, &identity.DeviceKey{ID: "dk-left", PrincipalID: "p1", PublicKey: pub, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	polled, err := svc.Poll(ctx, reg.Handle)
	if err != nil {
		t.Fatal(err)
	}
	if polled.Status != identity.RegistrationApproved || polled.DeviceKeyID != "dk-left" {
		t.Fatalf("poll = %s %s, want approved dk-left", polled.Status, polled.DeviceKeyID)
	}
}
