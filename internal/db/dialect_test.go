//go:build integration

package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/migrations"
)

// These run on whichever database dbtest.Open selects. They pin the places
// where the databases differ and the code must not: the same rows must be
// accepted and refused everywhere.

func openAny(t *testing.T) *db.Store {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatal(err)
	}
	return dbtest.Open(t, schema)
}

func newPrincipal(c *ent.Client, id, issuer, subject string) error {
	return c.Principal.Create().SetID(id).SetIssuer(issuer).SetSubject(subject).Exec(context.Background())
}

// Rows carrying a legacy (issuer, subject) are unique; rows created under the
// external_identity model leave both empty and there are many of them.
func TestPrincipalIssuerAndSubjectAreUniqueOnlyWhenPresent(t *testing.T) {
	c := openAny(t).Ent
	if err := newPrincipal(c, "p1", "https://idp", "same"); err != nil {
		t.Fatal(err)
	}
	if err := newPrincipal(c, "p2", "https://idp", "same"); err == nil || !ent.IsConstraintError(err) {
		t.Errorf("a duplicate (issuer, subject): err = %v, want a constraint error", err)
	}
	for _, id := range []string{"e1", "e2", "e3"} {
		if err := newPrincipal(c, id, "", ""); err != nil {
			t.Errorf("principal %s with no issuer was refused: %v", id, err)
		}
	}
	// The same subject under another issuer is a different identity.
	if err := newPrincipal(c, "p3", "https://other", "same"); err != nil {
		t.Errorf("same subject under another issuer was refused: %v", err)
	}
}

func TestLocalUsernamesAreUniqueOnlyWhenPresent(t *testing.T) {
	c := openAny(t).Ent
	ctx := context.Background()
	add := func(id, username string) error {
		return c.AuthPassword.Create().SetID(id).SetHash("h").SetSalt([]byte{1}).SetUsername(username).Exec(ctx)
	}
	if err := add("a", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := add("b", "alice"); err == nil || !ent.IsConstraintError(err) {
		t.Errorf("a duplicate username: err = %v, want a constraint error", err)
	}
	for _, id := range []string{"c", "d", "e"} {
		if err := add(id, ""); err != nil {
			t.Errorf("a password row with no username (%s) was refused: %v", id, err)
		}
	}
}

// Identifiers, hashes and names compare exactly, as they do in SQLite.
func TestComparisonsAreCaseSensitive(t *testing.T) {
	c := openAny(t).Ent
	if err := newPrincipal(c, "Bob", "https://idp", "Subject"); err != nil {
		t.Fatal(err)
	}
	if err := newPrincipal(c, "bob", "https://idp", "subject"); err != nil {
		t.Fatalf("ids and subjects that differ only in case were treated as the same: %v", err)
	}
	if n, _ := c.Principal.Query().Count(context.Background()); n != 2 {
		t.Fatalf("principals = %d, want 2", n)
	}
}

// Values the code writes without a length limit must survive the round trip.
func TestLongTextColumnsHoldWhatTheCodeWritesToThem(t *testing.T) {
	c := openAny(t).Ent
	ctx := context.Background()
	pem := strings.Repeat("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n", 400) // ~25 KB
	// An OIDC provider's CA bundle is a setting value now
	// (identity.providers.<n>.caPEM).
	if err := c.SettingValue.Create().SetName("identity.providers.0.caPEM").SetProvider("global").
		SetValue(pem).Exec(ctx); err != nil {
		t.Fatalf("setting_value with a long CA bundle: %v", err)
	}
	got, err := c.SettingValue.Query().Only(ctx)
	if err != nil || got.Value != pem {
		t.Fatalf("CA bundle round trip: err = %v, equal = %v", err, got != nil && got.Value == pem)
	}

	agent := strings.Repeat("a", 256) // the console truncates a user agent to 256
	if err := c.ConsoleSession.Create().SetID("s1").SetPrincipalID("p").SetCreatedAt("t").
		SetLastSeenAt("t").SetExpiresAt("t").SetUserAgent(agent).Exec(ctx); err != nil {
		t.Fatalf("console_session with a 256-byte user agent: %v", err)
	}
	if s, _ := c.ConsoleSession.Get(ctx, "s1"); s == nil || s.UserAgent != agent {
		t.Fatalf("user agent did not round trip")
	}

	detail := `{"k":"` + strings.Repeat("v", 5000) + `"}`
	if err := c.AuditEvent.Create().SetID("e1").SetEventType("t").SetHash("h").SetSeq(1).SetDetail(detail).Exec(ctx); err != nil {
		t.Fatalf("audit_event with a long detail: %v", err)
	}
	if e, _ := c.AuditEvent.Get(ctx, "e1"); e == nil || e.Detail != detail {
		t.Fatalf("audit detail did not round trip")
	}
}

// A device key's public key is unique and indexed.
func TestDevicePublicKeysAreUnique(t *testing.T) {
	c := openAny(t).Ent
	ctx := context.Background()
	add := func(id string, key []byte) error {
		return c.DeviceKey.Create().SetID(id).SetPrincipalID("p").SetPublicKey(key).Exec(ctx)
	}
	key := []byte("0123456789abcdef0123456789abcdef")
	if err := add("k1", key); err != nil {
		t.Fatal(err)
	}
	if err := add("k2", key); err == nil || !ent.IsConstraintError(err) {
		t.Errorf("a duplicate public key: err = %v, want a constraint error", err)
	}
	if err := add("k3", []byte("another-key-another-key-another-")); err != nil {
		t.Errorf("a different public key was refused: %v", err)
	}
}

// Binary values with trailing zero bytes must not be trimmed or merged.
func TestBinaryValuesKeepTheirExactBytes(t *testing.T) {
	c := openAny(t).Ent
	ctx := context.Background()
	a, b := []byte{1, 2, 3}, []byte{1, 2, 3, 0}
	if err := c.DeviceKey.Create().SetID("k1").SetPrincipalID("p").SetPublicKey(a).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.DeviceKey.Create().SetID("k2").SetPrincipalID("p").SetPublicKey(b).Exec(ctx); err != nil {
		t.Fatalf("a key that differs only by a trailing zero was treated as the same: %v", err)
	}
}
