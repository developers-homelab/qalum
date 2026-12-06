package audit

import (
	"context"
	"testing"
	"time"
)

func TestHashIsUnambiguousAcrossFieldBoundaries(t *testing.T) {
	// AUD-011's hash must commit to the record's structure, not just its
	// concatenated bytes. Fields joined without a separator let content move
	// between adjacent fields without changing the hash, so a record can be
	// re-attributed — principal to credential, or event type into detail —
	// while the chain still verifies.
	a := computeHash("id", "t", "p1", "c1", "auth_success", "{}", "prev")
	b := computeHash("id", "t", "p1c1", "", "auth_success", "{}", "prev")
	if a == b {
		t.Fatal("moving content across the principal/credential boundary leaves the hash unchanged: " +
			"the record's attribution can be rewritten without breaking the chain (AUD-011)")
	}
}

func TestHashCoversEveryField(t *testing.T) {
	base := computeHash("id", "t", "p1", "c1", "auth_success", "{}", "prev")
	for name, got := range map[string]string{
		"id":            computeHash("other", "t", "p1", "c1", "auth_success", "{}", "prev"),
		"occurred_at":   computeHash("id", "other", "p1", "c1", "auth_success", "{}", "prev"),
		"principal_id":  computeHash("id", "t", "other", "c1", "auth_success", "{}", "prev"),
		"credential_id": computeHash("id", "t", "p1", "other", "auth_success", "{}", "prev"),
		"event_type":    computeHash("id", "t", "p1", "c1", "other", "{}", "prev"),
		"detail":        computeHash("id", "t", "p1", "c1", "auth_success", `{"x":1}`, "prev"),
		"prev_hash":     computeHash("id", "t", "p1", "c1", "auth_success", "{}", "other"),
	} {
		if got == base {
			t.Errorf("changing %s does not change the hash", name)
		}
	}
}

func TestHashIsDeterministic(t *testing.T) {
	a := computeHash("id", "t", "p1", "c1", "auth_success", "{}", "prev")
	b := computeHash("id", "t", "p1", "c1", "auth_success", "{}", "prev")
	if a != b {
		t.Fatal("computeHash is not deterministic")
	}
	if len(a) != 64 {
		t.Fatalf("hash length = %d, want 64 hex chars (SHA-256)", len(a))
	}
}

func TestEventIDsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 512; i++ {
		id := newID()
		if seen[id] {
			t.Fatal("audit event id collided")
		}
		seen[id] = true
	}
}

func TestEveryAUD005CategoryHasAnEventType(t *testing.T) {
	// AUD-005 enumerates the categories that MUST be recorded.
	for name, ev := range map[string]string{
		"authentication success": EventAuthSuccess,
		"authentication failure": EventAuthFailure,
		"credential issuance":    EventCredentialIssued,
		"credential revocation":  EventCredentialRevoked,
		"prefix claim":           EventPrefixClaimed,
		"prefix release":         EventPrefixReleased,
		"domain verification":    EventDomainVerified,
		"principal creation":     EventPrincipalCreated,
		"principal modification": EventPrincipalModified,
		"principal suspension":   EventPrincipalSuspended,
		"principal deletion":     EventPrincipalDeleted,
		"administrative action":  EventAdminAction,
	} {
		if ev == "" {
			t.Errorf("no event type for %s (AUD-005)", name)
		}
	}
}

func TestRecordWithoutADatabaseIsAnError(t *testing.T) {
	svc := New(nil)
	if err := svc.Record(context.Background(), "p1", "c1", EventAuthSuccess, nil); err == nil {
		t.Fatal("Record succeeded with no database")
	}
	if _, err := svc.VerifyChain(context.Background()); err == nil {
		t.Fatal("VerifyChain succeeded with no database")
	}
	if _, err := svc.Export(context.Background(), ExportFilter{}, "admin"); err == nil {
		t.Fatal("Export succeeded with no database")
	}
}

func TestRetentionWithoutADatabaseIsAnError(t *testing.T) {
	if _, err := (&Service{}).ApplyRetention(context.Background(), RetentionOptions{Cutoff: time.Now()}); err == nil {
		t.Fatal("ApplyRetention succeeded with no database configured")
	}
}
