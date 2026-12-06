//go:build integration

package routing

import (
	"context"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/migrations"
)

func openRoutingDB(t *testing.T) (*db.Store, func()) {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	s := dbtest.Open(t, schema)
	return s, func() {}
}

func TestSessionInsertReconcileAndReclaim(t *testing.T) {
	// AUD-002: insert on open; on unclean shutdown leftover open rows are
	// reconciled to "error". AUD-003: reclaim updates the SAME row (no new
	// insert). ID-016: the row survives principal delete (asserted in I1's
	// sqlitestore IT; not repeated here).
	s, stop := openRoutingDB(t)
	defer stop()
	ctx := context.Background()
	store := NewSessionStore(s.Ent)

	now := time.Now().UTC()
	r := &SessionRecord{
		ID:                     "s1",
		PrincipalID:            "p1",
		PrincipalLabelSnapshot: "Alice",
		CredentialID:           "c1",
		RequestedPrefix:        "demo",
		AllocatedPrefix:        "demo",
		StartedAt:              now,
	}
	if err := store.InsertSession(ctx, r); err != nil {
		t.Fatalf("insert: %v", err)
	}
	// Row must exist with ended_at NULL (AUD-002: write when session opens).
	got, err := store.SessionByID(ctx, "s1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.EndedAt != nil {
		t.Fatalf("ended_at not null after insert: %v", got.EndedAt)
	}
	if got.PrincipalID != "p1" || got.CredentialID != "c1" || got.AllocatedPrefix != "demo" {
		t.Fatalf("record mismatch: %+v", got)
	}

	// Reconcile open rows after unclean shutdown (AUD-002/ID-014).
	if err := store.ReconcileOpenSessions(ctx, "error"); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got, _ = store.SessionByID(ctx, "s1")
	if got.EndedAt == nil || got.EndReason != "error" {
		t.Fatalf("reconcile did not close row: ended=%v reason=%q", got.EndedAt, got.EndReason)
	}

	// AUD-003: reclaim an existing session (simulating reconnect within
	// grace) reopens the row. We simulate by setting an end, then calling
	// UpdateSessionOnReclaim and asserting ended_at is NULL again.
	if err := store.UpdateSessionOnReclaim(ctx, "s1"); err != nil {
		t.Fatalf("reclaim: %v", err)
	}
	got, _ = store.SessionByID(ctx, "s1")
	if got.EndedAt != nil {
		t.Fatalf("reclaim left ended_at set: %v", got.EndedAt)
	}

	// AUD-002: close rows survive restart (Cleanup/Reconcile are idempotent).
	if err := store.UpdateSessionOnClose(ctx, "s1", time.Now().UTC(), "client_closed", 100, 200, 5); err != nil {
		t.Fatalf("close: %v", err)
	}
	got, _ = store.SessionByID(ctx, "s1")
	if got.EndReason != "client_closed" || got.RequestCount != 5 {
		t.Fatalf("close fields wrong: %+v", got)
	}
}
