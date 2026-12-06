//go:build integration

package sqlitestore

import (
	"context"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/ent/principal"
	"github.com/developers-homelab/qalum/internal/db/migrations"
	"github.com/developers-homelab/qalum/internal/identity"
)

func openTestDB(t *testing.T) (*db.Store, func()) {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	s := dbtest.Open(t, schema)
	return s, func() {}
}

func TestIntegrationPrincipalCreateByKeyAndImmutableIssuer(t *testing.T) {
	// ID-010/012: principal keyed on (issuer, subject); local accounts too.
	s, stop := openTestDB(t)
	defer stop()
	ctx := context.Background()
	ps := NewPrincipalStore(s.Ent)

	p := &identity.Principal{
		ID: "p1", Issuer: "local", Subject: "alice",
		DisplayName: "Alice", Status: identity.StatusActive,
	}
	if err := ps.CreatePrincipal(ctx, p); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := ps.PrincipalByKey(ctx, "local", "alice")
	if err != nil {
		t.Fatalf("by key: %v", err)
	}
	if got.ID != "p1" {
		t.Fatalf("id = %q", got.ID)
	}
	// Duplicate (issuer, subject) rejected (ID-010 uniqueness).
	if err := ps.CreatePrincipal(ctx, &identity.Principal{
		ID: "p2", Issuer: "local", Subject: "alice",
	}); err == nil {
		t.Fatal("duplicate (issuer, subject) accepted")
	}
}

func TestIntegrationUpdatePrincipalIgnoresIssuerSubject(t *testing.T) {
	// ID-056: issuer and subject MUST NOT be mutable. The store only sets
	// mutable columns, so trying to change them via UpdatePrincipal is a no-op
	// for those fields.
	s, stop := openTestDB(t)
	defer stop()
	ctx := context.Background()
	ps := NewPrincipalStore(s.Ent)
	p := &identity.Principal{
		ID: "p1", Issuer: "local", Subject: "alice", Status: identity.StatusActive,
	}
	_ = ps.CreatePrincipal(ctx, p)

	// Attempt to mutate identity key — must not stick.
	p.Issuer = "https://evil"
	p.Subject = "mallory"
	p.DisplayName = "Mallory"
	if err := ps.UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ := ps.PrincipalByKey(ctx, "local", "alice")
	if got == nil {
		t.Fatal("original (issuer, subject) lost — ID-056 violated")
	}
	if got.DisplayName != "Mallory" {
		t.Fatalf("display name not updated: %q", got.DisplayName)
	}
	if _, err := ps.PrincipalByKey(ctx, "https://evil", "mallory"); err != identity.ErrNotFound {
		t.Fatalf("identity key changed (ID-056): err=%v", err)
	}
}

func TestIntegrationSessionHasNoCascadingFKToPrincipal(t *testing.T) {
	// ID-016/R-13: deleting a principal MUST NOT destroy session/audit rows.
	// The migration that defines session intentionally omits the FK with ON
	// DELETE CASCADE; this test inserts a session and a principal, deletes the
	// principal, and confirms the session row survives.
	s, stop := openTestDB(t)
	defer stop()
	ctx := context.Background()
	if err := s.Ent.Principal.Create().SetID("p1").SetIssuer("local").SetSubject("alice").
		SetCreatedAt(nowStamp(time.Time{})).Exec(ctx); err != nil {
		t.Fatalf("insert principal: %v", err)
	}
	if err := s.Ent.Session.Create().SetID("s1").SetPrincipalID("p1").
		SetPrincipalLabelSnapshot("Alice").Exec(ctx); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	// Delete the principal.
	if _, err := s.Ent.Principal.Delete().Where(principal.ID("p1")).Exec(ctx); err != nil {
		t.Fatalf("delete principal: %v", err)
	}
	// The session row MUST survive (ID-016).
	sess, err := s.Ent.Session.Get(ctx, "s1")
	if err != nil {
		t.Fatalf("session row did not survive principal delete (ID-016/R-13): %v", err)
	}
	if sess.PrincipalID != "p1" || sess.PrincipalLabelSnapshot != "Alice" {
		t.Fatalf("session = %q/%q/%q", sess.ID, sess.PrincipalID, sess.PrincipalLabelSnapshot)
	}
}
