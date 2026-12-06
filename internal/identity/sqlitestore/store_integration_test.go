//go:build integration

package sqlitestore

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/externalidentity"
	"github.com/developers-homelab/qalum/internal/db/ent/principalrole"
	"github.com/developers-homelab/qalum/internal/db/migrations"
	"github.com/developers-homelab/qalum/internal/identity"
)

// store_test.go covers the SQLite identity store against a real database:
// the (issuer, subject) key (ID-010), immutable identity fields (ID-056),
// passwords (ID-021), and what deleting an account does to the tunnel
// credentials it held (AUTH-063/AUTH-064). The credentials themselves are
// covered in keys_test.go.

func newStores(t *testing.T) (*PrincipalStore, *KeyStore, *PasswordStore, *db.Store) {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	store := dbtest.Open(t, schema)
	return NewPrincipalStore(store.Ent), NewKeyStore(store.Ent), NewPasswordStore(store.Ent), store
}

func seedPrincipal(t *testing.T, ps *PrincipalStore, id, issuer, subject string) *identity.Principal {
	t.Helper()
	p := &identity.Principal{
		ID: id, Issuer: issuer, Subject: subject,
		DisplayName: "Dev User", Email: "dev@example.com", EmailVerified: true,
		Status: identity.StatusActive, CreatedAt: time.Now().UTC(),
	}
	if err := ps.CreatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	return p
}

// --- principals ---

func TestCreateAndReadPrincipalRoundTrips(t *testing.T) {
	ps, _, _, _ := newStores(t)
	ctx := context.Background()
	want := seedPrincipal(t, ps, "p1", "local", "dev")

	got, err := ps.PrincipalByID(ctx, "p1")
	if err != nil {
		t.Fatalf("PrincipalByID: %v", err)
	}
	if got.Issuer != want.Issuer || got.Subject != want.Subject {
		t.Fatalf("identity key = (%q,%q)", got.Issuer, got.Subject)
	}
	if got.DisplayName != "Dev User" || got.Email != "dev@example.com" || !got.EmailVerified {
		t.Fatalf("display fields = %+v", got)
	}
	if got.Status != identity.StatusActive {
		t.Fatalf("status = %q", got.Status)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("created_at did not round-trip")
	}
}

func TestPrincipalByKeyUsesIssuerAndSubject(t *testing.T) {
	// ID-010: sub is unique only within an issuer.
	ps, _, _, _ := newStores(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "https://a.example.com", "shared-sub")
	seedPrincipal(t, ps, "p2", "https://b.example.com", "shared-sub")

	a, err := ps.PrincipalByKey(ctx, "https://a.example.com", "shared-sub")
	if err != nil {
		t.Fatalf("PrincipalByKey a: %v", err)
	}
	b, err := ps.PrincipalByKey(ctx, "https://b.example.com", "shared-sub")
	if err != nil {
		t.Fatalf("PrincipalByKey b: %v", err)
	}
	if a.ID == b.ID {
		t.Fatal("the same subject under two issuers resolved to one principal")
	}
}

func TestDuplicateIdentityKeyIsRejected(t *testing.T) {
	ps, _, _, _ := newStores(t)
	seedPrincipal(t, ps, "p1", "local", "dev")

	err := ps.CreatePrincipal(context.Background(), &identity.Principal{
		ID: "p2", Issuer: "local", Subject: "dev", Status: identity.StatusActive,
	})
	if !errors.Is(err, identity.ErrAlreadyExists) {
		t.Fatalf("CreatePrincipal = %v, want ErrAlreadyExists", err)
	}
}

func TestMissingPrincipalReturnsErrNotFound(t *testing.T) {
	ps, _, _, _ := newStores(t)
	ctx := context.Background()
	if _, err := ps.PrincipalByID(ctx, "absent"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("PrincipalByID = %v, want ErrNotFound", err)
	}
	if _, err := ps.PrincipalByKey(ctx, "local", "absent"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("PrincipalByKey = %v, want ErrNotFound", err)
	}
}

func TestUpdatePrincipalCannotChangeTheIdentityKey(t *testing.T) {
	// ID-056: changing issuer or subject would silently reassign every owned
	// resource and every historical audit record to a different person.
	ps, _, _, _ := newStores(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")

	if err := ps.UpdatePrincipal(ctx, &identity.Principal{
		ID: "p1", Issuer: "https://evil.example.com", Subject: "attacker",
		DisplayName: "Renamed", Email: "new@example.com", EmailVerified: false,
		Status: identity.StatusActive, IsAdmin: true,
	}); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}

	got, err := ps.PrincipalByID(ctx, "p1")
	if err != nil {
		t.Fatalf("PrincipalByID: %v", err)
	}
	if got.Issuer != "local" || got.Subject != "dev" {
		t.Fatalf("identity key changed to (%q,%q); ID-056 forbids it", got.Issuer, got.Subject)
	}
	// Mutable fields did change.
	if got.DisplayName != "Renamed" || !got.IsAdmin || got.EmailVerified {
		t.Fatalf("mutable fields not applied: %+v", got)
	}
}

func TestUpdateMissingPrincipalReturnsErrNotFound(t *testing.T) {
	ps, _, _, _ := newStores(t)
	err := ps.UpdatePrincipal(context.Background(), &identity.Principal{
		ID: "absent", Status: identity.StatusActive,
	})
	if !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("UpdatePrincipal = %v, want ErrNotFound", err)
	}
}

func TestSetPrincipalStatusSuspendsAndResumes(t *testing.T) {
	// ID-036 / ID-057: suspension takes effect immediately.
	ps, _, _, _ := newStores(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")

	if err := ps.SetPrincipalStatus(ctx, "p1", identity.StatusSuspended); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	got, _ := ps.PrincipalByID(ctx, "p1")
	if got.Status != identity.StatusSuspended {
		t.Fatalf("status = %q, want suspended", got.Status)
	}

	if err := ps.SetPrincipalStatus(ctx, "p1", identity.StatusActive); err != nil {
		t.Fatalf("resume: %v", err)
	}
	got, _ = ps.PrincipalByID(ctx, "p1")
	if got.Status != identity.StatusActive {
		t.Fatalf("status = %q, want active", got.Status)
	}
}

func TestSetStatusOnMissingPrincipalReturnsErrNotFound(t *testing.T) {
	ps, _, _, _ := newStores(t)
	err := ps.SetPrincipalStatus(context.Background(), "absent", identity.StatusSuspended)
	if !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("SetPrincipalStatus = %v, want ErrNotFound", err)
	}
}

func TestCountPrincipals(t *testing.T) {
	// ID-054: the bootstrap token is never reissued while any principal
	// exists, and this count is how that is decided.
	ps, _, _, _ := newStores(t)
	ctx := context.Background()

	if n, err := ps.CountPrincipals(ctx); err != nil || n != 0 {
		t.Fatalf("CountPrincipals on a fresh store = (%d, %v), want (0, nil)", n, err)
	}
	seedPrincipal(t, ps, "p1", "local", "dev")
	seedPrincipal(t, ps, "p2", "local", "ops")
	if n, err := ps.CountPrincipals(ctx); err != nil || n != 2 {
		t.Fatalf("CountPrincipals = (%d, %v), want (2, nil)", n, err)
	}
}

// --- passwords (ID-021) ---

func TestPasswordHashRoundTrips(t *testing.T) {
	ps, _, pw, _ := newStores(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")

	salt := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	if err := pw.SetPasswordHash(ctx, "p1", "argon2id-hex", salt); err != nil {
		t.Fatalf("SetPasswordHash: %v", err)
	}
	gotHash, gotSalt, err := pw.PasswordHash(ctx, "p1")
	if err != nil {
		t.Fatalf("PasswordHash: %v", err)
	}
	if gotHash != "argon2id-hex" {
		t.Fatalf("hash = %q", gotHash)
	}
	if !bytes.Equal(gotSalt, salt) {
		t.Fatalf("salt = %v, want %v", gotSalt, salt)
	}
}

func TestPasswordHashIsReplacedOnChange(t *testing.T) {
	ps, _, pw, _ := newStores(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")

	if err := pw.SetPasswordHash(ctx, "p1", "old-hash", []byte("old-salt")); err != nil {
		t.Fatalf("first SetPasswordHash: %v", err)
	}
	if err := pw.SetPasswordHash(ctx, "p1", "new-hash", []byte("new-salt")); err != nil {
		t.Fatalf("second SetPasswordHash: %v", err)
	}
	gotHash, gotSalt, err := pw.PasswordHash(ctx, "p1")
	if err != nil {
		t.Fatalf("PasswordHash: %v", err)
	}
	if gotHash != "new-hash" || string(gotSalt) != "new-salt" {
		t.Fatalf("hash/salt = %q/%q, want the replacement", gotHash, gotSalt)
	}
}

func TestPasswordHashMissingReturnsErrNotFound(t *testing.T) {
	_, _, pw, _ := newStores(t)
	if _, _, err := pw.PasswordHash(context.Background(), "absent"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("PasswordHash = %v, want ErrNotFound", err)
	}
}

func TestPasswordStoreSurvivesRepeatedConstruction(t *testing.T) {
	// The table is created on construction; wiring the store twice must not
	// fail or drop existing rows.
	ps, _, pw, store := newStores(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	if err := pw.SetPasswordHash(ctx, "p1", "hash", []byte("salt")); err != nil {
		t.Fatalf("SetPasswordHash: %v", err)
	}

	again := NewPasswordStore(store.Ent)
	got, _, err := again.PasswordHash(ctx, "p1")
	if err != nil {
		t.Fatalf("PasswordHash after re-construction: %v", err)
	}
	if got != "hash" {
		t.Fatalf("hash = %q", got)
	}
}

func TestCreatePrincipalDuplicateKeyIsErrAlreadyExists(t *testing.T) {
	ps, _, _, _ := newStores(t)
	seedPrincipal(t, ps, "p1", "local", "dev")
	err := ps.CreatePrincipal(context.Background(), &identity.Principal{ID: "p2", Issuer: "local", Subject: "dev"})
	if !errors.Is(err, identity.ErrAlreadyExists) {
		t.Fatalf("duplicate (issuer, subject) = %v, want ErrAlreadyExists", err)
	}
}

func TestStoreMethodsReportDatabaseFailures(t *testing.T) {
	// A store whose database has gone away must return errors rather than
	// reporting empty results, which would read as "no such principal" and
	// silently deny a valid credential.
	ps, _, pw, store := newStores(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	if err := pw.SetPasswordHash(ctx, "p1", "hash", []byte("salt")); err != nil {
		t.Fatalf("SetPasswordHash: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	for name, call := range map[string]func() error{
		"CountPrincipals":    func() error { _, err := ps.CountPrincipals(ctx); return err },
		"PrincipalByID":      func() error { _, err := ps.PrincipalByID(ctx, "p1"); return err },
		"PrincipalByKey":     func() error { _, err := ps.PrincipalByKey(ctx, "local", "dev"); return err },
		"CreatePrincipal":    func() error { return ps.CreatePrincipal(ctx, &identity.Principal{ID: "p9"}) },
		"UpdatePrincipal":    func() error { return ps.UpdatePrincipal(ctx, &identity.Principal{ID: "p1"}) },
		"SetPrincipalStatus": func() error { return ps.SetPrincipalStatus(ctx, "p1", identity.StatusSuspended) },
		"SetPasswordHash":    func() error { return pw.SetPasswordHash(ctx, "p1", "h", []byte("s")) },
		"PasswordHash":       func() error { _, _, err := pw.PasswordHash(ctx, "p1"); return err },
	} {
		err := call()
		if err == nil {
			t.Errorf("%s: no error against a closed database", name)
			continue
		}
		if errors.Is(err, identity.ErrNotFound) {
			t.Errorf("%s: a database failure was reported as ErrNotFound", name)
		}
	}
}

// --- AUTH-063 / AUTH-064: deleting a user who holds a credential ---

func TestDeletePrincipalSucceedsWhenItHoldsCredentials(t *testing.T) {
	// The measured defect: DELETE FROM principal ran first, credentials are
	// revoked and not deleted so their rows were still present, and the
	// foreign key of the day rejected the statement. Every user that had ever
	// been issued a credential was undeletable, and the failure landed after
	// the tunnels had been closed.
	ps, ks, _, store := newStores(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)
	if err := ks.CreateDeviceKey(ctx, &identity.DeviceKey{ID: "dk1", PrincipalID: "p1", PublicKey: pub, Hostname: "laptop"}); err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}
	if err := ks.CreateAPIKey(ctx, &identity.APIKey{ID: "ak1", PrincipalID: "p1", Label: "ci"}, "hash-1"); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	if err := ps.DeletePrincipal(ctx, "p1"); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}

	if _, err := ps.PrincipalByID(ctx, "p1"); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("principal still readable after delete: %v", err)
	}

	// AUTH-063/AUTH-064: both credential rows outlive the principal, revoked.
	device, err := store.Ent.DeviceKey.Get(ctx, "dk1")
	if err != nil {
		t.Fatalf("the device key row did not survive the delete: %v", err)
	}
	if device.RevokedAt == nil {
		t.Error("the device key survived but was not revoked")
	}
	api, err := store.Ent.APIKey.Get(ctx, "ak1")
	if err != nil {
		t.Fatalf("the API key row did not survive the delete: %v", err)
	}
	if api.RevokedAt == nil {
		t.Error("the API key survived but was not revoked")
	}
}

func TestDeletePrincipalRemovesRolesAndIdentities(t *testing.T) {
	// ID-052: role grants and external identities are part of the account,
	// not of its history, and go with it in the same transaction.
	ps, _, _, store := newStores(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "https://idp.example.com", "sub-1")

	if err := store.Ent.PrincipalRole.Create().SetPrincipalID("p1").SetRoleName("admin").Exec(ctx); err != nil {
		t.Fatalf("seed role: %v", err)
	}
	if err := store.Ent.ExternalIdentity.Create().SetID("e1").SetPrincipalID("p1").
		SetIssuer("https://idp.example.com").SetSubject("sub-1").Exec(ctx); err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	// Nothing cascades from the principal row any more (ID-016): the store
	// removes these itself, so this pins that it does.
	if err := ps.DeletePrincipal(ctx, "p1"); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}

	roles, err := store.Ent.PrincipalRole.Query().Where(principalrole.PrincipalID("p1")).Count(ctx)
	if err != nil || roles != 0 {
		t.Errorf("principal_role left %d row(s), err %v", roles, err)
	}
	ids, err := store.Ent.ExternalIdentity.Query().Where(externalidentity.PrincipalID("p1")).Count(ctx)
	if err != nil || ids != 0 {
		t.Errorf("external_identity left %d row(s), err %v", ids, err)
	}
}

// psDB exposes the handle a store was built over, for tests that need a second
// store on the same database and would otherwise thread the handle through
// every helper.
func psDB(s *PrincipalStore) *ent.Client { return s.c }
