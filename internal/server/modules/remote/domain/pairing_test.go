package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/remote/domain"
)

func TestEffectiveRemoteAccessRules(t *testing.T) {
	if e := domain.EffectiveRemoteAccess(contracts.RemoteDeny, contracts.RemoteFollow); e.Allowed() || e.Source != "default" {
		t.Fatalf("expected deny/default, got %+v", e)
	}
	if e := domain.EffectiveRemoteAccess(contracts.RemoteAllow, contracts.RemoteFollow); !e.Allowed() || e.Source != "default" {
		t.Fatalf("expected allow/default, got %+v", e)
	}
	if e := domain.EffectiveRemoteAccess(contracts.RemoteDeny, contracts.RemoteAllow); !e.Allowed() || e.Source != "account" {
		t.Fatalf("expected allow/account, got %+v", e)
	}
	if e := domain.EffectiveRemoteAccess(contracts.RemoteAllow, contracts.RemoteDeny); e.Allowed() || e.Source != "account" {
		t.Fatalf("expected deny/account, got %+v", e)
	}
	// Corrupt values fail closed.
	if e := domain.EffectiveRemoteAccess("weird", "corrupt"); e.Allowed() {
		t.Fatalf("expected fail-closed deny, got %+v", e)
	}
}

func TestPairingConfirmStateMachine(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	code, err := domain.NewConfirmationCode()
	if err != nil || len(code) != 9 || code[4] != '-' {
		t.Fatalf("unexpected confirmation code %q err=%v", code, err)
	}

	d := &contracts.RemoteDevice{
		Status:        contracts.RemotePending,
		CodeDigest:    domain.ConfirmationDigest(code),
		CodeExpiresAt: now.Add(contracts.RemoteCodeTTL),
	}

	// 4 wrong attempts decrement remaining; 5th voids the pairing (RM-011).
	for i := 1; i <= 4; i++ {
		committed, err := domain.ApplyConfirmAttempt(d, "0000-0000", now)
		if !committed {
			t.Fatalf("attempt %d: expected failed attempt to be persisted", i)
		}
		var mm *contracts.RemoteCodeMismatchError
		if !errors.As(err, &mm) || mm.Remaining != contracts.RemoteCodeAttempts-i {
			t.Fatalf("attempt %d: expected remaining %d, got err=%v", i, contracts.RemoteCodeAttempts-i, err)
		}
	}
	committed, err := domain.ApplyConfirmAttempt(d, "0000-0000", now)
	if !committed || !errors.Is(err, contracts.ErrRemotePairingExpired) {
		t.Fatalf("5th miss should expire pairing, got committed=%v err=%v", committed, err)
	}
	if d.StatusAt(now) != contracts.RemoteExpired {
		t.Fatalf("expected StatusAt=expired after 5 misses")
	}

	// Fresh pairing confirms with Crockford lookalike normalization (o->0, i/l->1, lowercase, no dash).
	d2 := &contracts.RemoteDevice{
		Status:        contracts.RemotePending,
		CodeDigest:    domain.ConfirmationDigest("01AB-CD01"),
		CodeExpiresAt: now.Add(contracts.RemoteCodeTTL),
	}
	committed, err = domain.ApplyConfirmAttempt(d2, "oIab cdOl", now)
	if !committed || err != nil {
		t.Fatalf("expected normalized code to confirm, got committed=%v err=%v", committed, err)
	}
	if d2.Status != contracts.RemoteActive || d2.ConfirmedAt == nil || len(d2.CodeDigest) != 0 {
		t.Fatalf("unexpected active pairing state: %+v", d2)
	}
}
