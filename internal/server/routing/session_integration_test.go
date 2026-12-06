//go:build integration

package routing

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/migrations"
)

// session_test.go covers §13.1: a session row exists while the tunnel is open
// (AUD-002), reconnection continues it rather than starting a new one
// (AUD-003), rows survive restart (AUD-004), and an unclean shutdown is
// reconciled on startup (ID-014).

func newSessionStore(t *testing.T) (SessionStore, *db.Store) {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	store := dbtest.Open(t, schema)
	return NewSessionStore(store.Ent), store
}

func openSession(t *testing.T, s SessionStore, id string) *SessionRecord {
	t.Helper()
	r := &SessionRecord{
		ID:                     id,
		PrincipalID:            "p1",
		PrincipalLabelSnapshot: "Dev User",
		CredentialID:           "c1",
		RequestedPrefix:        "demo",
		AllocatedPrefix:        "demo",
		StartedAt:              time.Now().UTC(),
		ClientAddress:          "203.0.113.9",
		ClientAddressTrusted:   true,
	}
	if err := s.InsertSession(context.Background(), r); err != nil {
		t.Fatalf("InsertSession: %v", err)
	}
	return r
}

func TestSessionRowExistsWhileTheTunnelIsOpen(t *testing.T) {
	// AUD-002: the row is written when the session opens, not only when it
	// closes; a session that never closes cleanly must still appear.
	s, _ := newSessionStore(t)
	openSession(t, s, "s1")

	got, err := s.SessionByID(context.Background(), "s1")
	if err != nil {
		t.Fatalf("SessionByID: %v", err)
	}
	if got.EndedAt != nil {
		t.Fatal("a freshly opened session already has ended_at set")
	}
	if got.PrincipalID != "p1" || got.CredentialID != "c1" {
		t.Fatalf("attribution = %+v", got)
	}
}

func TestSessionIdentifiesTheCredentialNotOnlyThePrincipal(t *testing.T) {
	// AUD-001: which device is the first question after a suspected
	// compromise.
	s, _ := newSessionStore(t)
	openSession(t, s, "s1")

	got, err := s.SessionByID(context.Background(), "s1")
	if err != nil {
		t.Fatalf("SessionByID: %v", err)
	}
	if got.CredentialID == "" {
		t.Fatal("session carries no credential id (AUD-001)")
	}
}

func TestSessionRecordsBothRequestedAndAllocatedPrefix(t *testing.T) {
	// HM-009 / AUD-001: what the user asked for and what they got are
	// different questions, and both are recorded.
	s, _ := newSessionStore(t)
	r := &SessionRecord{
		ID: "s1", PrincipalID: "p1", CredentialID: "c1",
		RequestedPrefix: "demo", AllocatedPrefix: "demo-a7f3k2xz",
		StartedAt: time.Now().UTC(),
	}
	if err := s.InsertSession(context.Background(), r); err != nil {
		t.Fatalf("InsertSession: %v", err)
	}
	got, err := s.SessionByID(context.Background(), "s1")
	if err != nil {
		t.Fatalf("SessionByID: %v", err)
	}
	if got.RequestedPrefix != "demo" || got.AllocatedPrefix != "demo-a7f3k2xz" {
		t.Fatalf("prefixes = %q / %q", got.RequestedPrefix, got.AllocatedPrefix)
	}
}

func TestSessionRecordsTheClientAddressTrustDetermination(t *testing.T) {
	// AUD-001: the address is recorded "with its trust determination"; an
	// address whose provenance is unknown cannot be relied on later.
	s, _ := newSessionStore(t)
	openSession(t, s, "trusted")

	untrusted := &SessionRecord{
		ID: "untrusted", PrincipalID: "p1", CredentialID: "c1",
		StartedAt: time.Now().UTC(), ClientAddress: "198.51.100.7",
		ClientAddressTrusted: false,
	}
	if err := s.InsertSession(context.Background(), untrusted); err != nil {
		t.Fatalf("InsertSession: %v", err)
	}

	a, _ := s.SessionByID(context.Background(), "trusted")
	b, _ := s.SessionByID(context.Background(), "untrusted")
	if !a.ClientAddressTrusted {
		t.Error("trusted determination lost on round trip")
	}
	if b.ClientAddressTrusted {
		t.Error("untrusted determination recorded as trusted")
	}
}

func TestSessionCloseRecordsUsageAndReason(t *testing.T) {
	s, _ := newSessionStore(t)
	ctx := context.Background()
	openSession(t, s, "s1")

	ended := time.Now().UTC()
	if err := s.UpdateSessionOnClose(ctx, "s1", ended, "client_closed", 1024, 2048, 17); err != nil {
		t.Fatalf("UpdateSessionOnClose: %v", err)
	}
	got, err := s.SessionByID(ctx, "s1")
	if err != nil {
		t.Fatalf("SessionByID: %v", err)
	}
	if got.EndedAt == nil {
		t.Fatal("ended_at not set on close")
	}
	if got.EndReason != "client_closed" {
		t.Errorf("end_reason = %q", got.EndReason)
	}
	if got.BytesIn != 1024 || got.BytesOut != 2048 || got.RequestCount != 17 {
		t.Errorf("usage = in:%d out:%d reqs:%d", got.BytesIn, got.BytesOut, got.RequestCount)
	}
}

func TestSessionEndReasonUsesTheSpecifiedVocabulary(t *testing.T) {
	// AUD-001 fixes the end_reason values so a query can group by them.
	s, _ := newSessionStore(t)
	ctx := context.Background()
	for _, reason := range []string{"client_closed", "revoked", "server_shutdown", "timeout", "error"} {
		id := "s-" + reason
		openSession(t, s, id)
		if err := s.UpdateSessionOnClose(ctx, id, time.Now().UTC(), reason, 0, 0, 0); err != nil {
			t.Fatalf("close %s: %v", reason, err)
		}
		got, err := s.SessionByID(ctx, id)
		if err != nil {
			t.Fatalf("SessionByID %s: %v", id, err)
		}
		if got.EndReason != reason {
			t.Errorf("end_reason = %q, want %q", got.EndReason, reason)
		}
	}
}

func TestSessionDurationIsAnswerableByQuery(t *testing.T) {
	// AUD-001: "how long was this tunnel open" must be a query.
	s, _ := newSessionStore(t)
	ctx := context.Background()
	started := time.Date(2026, 8, 25, 10, 0, 0, 0, time.UTC)
	if err := s.InsertSession(ctx, &SessionRecord{
		ID: "s1", PrincipalID: "p1", CredentialID: "c1", StartedAt: started,
	}); err != nil {
		t.Fatalf("InsertSession: %v", err)
	}
	if err := s.UpdateSessionOnClose(ctx, "s1", started.Add(30*time.Minute), "client_closed", 0, 0, 0); err != nil {
		t.Fatalf("UpdateSessionOnClose: %v", err)
	}

	got, err := s.SessionByID(ctx, "s1")
	if err != nil {
		t.Fatalf("SessionByID: %v", err)
	}
	if got.EndedAt == nil {
		t.Fatal("ended_at is nil after close")
	}
	seconds := got.EndedAt.Sub(got.StartedAt).Seconds()
	if seconds < 1799 || seconds > 1801 {
		t.Fatalf("duration = %.1fs, want about 1800", seconds)
	}
}

func TestReconnectContinuesTheExistingSession(t *testing.T) {
	// AUD-003: reconnection within the grace period is a continuation, not a
	// new session; otherwise "how long was this open" is unanswerable for
	// exactly the unstable connections the audit is meant to characterise.
	s, store := newSessionStore(t)
	ctx := context.Background()
	openSession(t, s, "s1")

	if err := s.UpdateSessionOnClose(ctx, "s1", time.Now().UTC(), "error", 10, 20, 3); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := s.UpdateSessionOnReclaim(ctx, "s1"); err != nil {
		t.Fatalf("UpdateSessionOnReclaim: %v", err)
	}

	got, err := s.SessionByID(ctx, "s1")
	if err != nil {
		t.Fatalf("SessionByID: %v", err)
	}
	if got.EndedAt != nil {
		t.Fatal("the reclaimed session is still marked ended")
	}
	if got.EndReason != "" {
		t.Fatalf("end_reason = %q, want cleared on reclaim", got.EndReason)
	}

	n, err := store.Ent.Session.Query().Count(ctx)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("session rows = %d, want 1 (a reconnect must not insert a second)", n)
	}
}

func TestUncleanShutdownIsReconciledOnStartup(t *testing.T) {
	// ID-014 / AUD-002: a row with ended_at NULL and no live channel indicates
	// an unclean shutdown and MUST be reconciled rather than left open.
	s, _ := newSessionStore(t)
	ctx := context.Background()
	openSession(t, s, "s1")
	openSession(t, s, "s2")

	if err := s.ReconcileOpenSessions(ctx, ""); err != nil {
		t.Fatalf("ReconcileOpenSessions: %v", err)
	}
	for _, id := range []string{"s1", "s2"} {
		got, err := s.SessionByID(ctx, id)
		if err != nil {
			t.Fatalf("SessionByID %s: %v", id, err)
		}
		if got.EndedAt == nil {
			t.Errorf("%s left open after reconciliation", id)
		}
		if got.EndReason != "error" {
			t.Errorf("%s end_reason = %q, want error", id, got.EndReason)
		}
	}
}

func TestReconcileAcceptsAnExplicitReason(t *testing.T) {
	s, _ := newSessionStore(t)
	ctx := context.Background()
	openSession(t, s, "s1")

	if err := s.ReconcileOpenSessions(ctx, "server_shutdown"); err != nil {
		t.Fatalf("ReconcileOpenSessions: %v", err)
	}
	got, _ := s.SessionByID(ctx, "s1")
	if got.EndReason != "server_shutdown" {
		t.Fatalf("end_reason = %q", got.EndReason)
	}
}

func TestReconcileLeavesClosedSessionsAlone(t *testing.T) {
	// Reconciliation must not rewrite the reason of a session that ended
	// cleanly before the restart.
	s, _ := newSessionStore(t)
	ctx := context.Background()
	openSession(t, s, "s1")
	if err := s.UpdateSessionOnClose(ctx, "s1", time.Now().UTC(), "client_closed", 0, 0, 0); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := s.ReconcileOpenSessions(ctx, "error"); err != nil {
		t.Fatalf("ReconcileOpenSessions: %v", err)
	}
	got, _ := s.SessionByID(ctx, "s1")
	if got.EndReason != "client_closed" {
		t.Fatalf("end_reason = %q, want the original close reason preserved", got.EndReason)
	}
}

func TestSessionsSurviveAReopen(t *testing.T) {
	// AUD-004: session records MUST survive server restart.
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()

	first, err := db.Open(ctx, path, schema)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	s1 := NewSessionStore(first.Ent)
	if err := s1.InsertSession(ctx, &SessionRecord{
		ID: "s1", PrincipalID: "p1", CredentialID: "c1",
		AllocatedPrefix: "demo", StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("InsertSession: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second, err := db.Open(ctx, path, schema)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer second.Close()
	got, err := NewSessionStore(second.Ent).SessionByID(ctx, "s1")
	if err != nil {
		t.Fatalf("SessionByID after restart: %v", err)
	}
	if got.AllocatedPrefix != "demo" {
		t.Fatalf("allocated_prefix = %q", got.AllocatedPrefix)
	}
}

func TestSessionSurvivesPrincipalDeletion(t *testing.T) {
	// AUD-012 / ID-016: audit attribution must remain resolvable after the
	// principal no longer exists.
	s, store := newSessionStore(t)
	ctx := context.Background()
	if _, err := store.Ent.Principal.Create().SetID("p1").SetIssuer("local").
		SetSubject("dev").SetDisplayName("Dev User").Save(ctx); err != nil {
		t.Fatalf("insert principal: %v", err)
	}
	openSession(t, s, "s1")

	if err := store.Ent.Principal.DeleteOneID("p1").Exec(ctx); err != nil {
		t.Fatalf("delete principal: %v", err)
	}
	got, err := s.SessionByID(ctx, "s1")
	if err != nil {
		t.Fatalf("SessionByID after principal delete: %v", err)
	}
	if got.PrincipalID != "p1" {
		t.Errorf("principal_id = %q, want it retained", got.PrincipalID)
	}
	if got.PrincipalLabelSnapshot != "Dev User" {
		t.Errorf("label snapshot = %q, want it retained", got.PrincipalLabelSnapshot)
	}
}

func TestSessionByIDMissingRow(t *testing.T) {
	s, _ := newSessionStore(t)
	if _, err := s.SessionByID(context.Background(), "absent"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("SessionByID = %v, want sql.ErrNoRows", err)
	}
}

func TestDuplicateSessionIDIsRejected(t *testing.T) {
	s, _ := newSessionStore(t)
	openSession(t, s, "s1")
	err := s.InsertSession(context.Background(), &SessionRecord{
		ID: "s1", PrincipalID: "p1", CredentialID: "c1", StartedAt: time.Now().UTC(),
	})
	if err == nil {
		t.Fatal("a duplicate session id was accepted")
	}
}
