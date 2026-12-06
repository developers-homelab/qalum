//go:build integration

package db

import (
	"context"
	"path/filepath"
	"testing"
)

// secret_test.go covers the persisted secret store (CN-017). The property is
// stability: a key that changes on restart turns every deploy into a mass
// revocation, and makes a real revocation indistinguishable from one.

// secretSchema is the minimal schema these tests need. The real migrations
// live in internal/db/migrations, which imports this package, so the table is
// declared here rather than imported.
func secretSchema(t *testing.T) *Schema {
	t.Helper()
	s, err := NewSchema(Migration{
		Version: 1,
		Statements: []string{
			`CREATE TABLE IF NOT EXISTS server_secret (
    name       TEXT PRIMARY KEY,
    value      BLOB NOT NULL,
    created_at TEXT NOT NULL
);`,
		},
	})
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	return s
}

func openSecretStore(t *testing.T, path string) *Store {
	t.Helper()
	store, err := Open(context.Background(), path, secretSchema(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestSecretKeyIsGeneratedOnceAndThenReused(t *testing.T) {
	store := openSecretStore(t, filepath.Join(t.TempDir(), "qalum.db"))
	ctx := context.Background()

	first, err := store.SecretKey(ctx, SecretConsoleJWTKey)
	if err != nil {
		t.Fatalf("SecretKey: %v", err)
	}
	if len(first) != secretSize {
		t.Fatalf("length = %d, want %d", len(first), secretSize)
	}
	allZero := true
	for _, b := range first {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		t.Fatal("the generated secret is all zeroes")
	}

	second, err := store.SecretKey(ctx, SecretConsoleJWTKey)
	if err != nil {
		t.Fatalf("second SecretKey: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("a second call generated a new secret instead of returning the stored one")
	}
}

func TestSecretKeySurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()

	first := openSecretStore(t, path)
	want, err := first.SecretKey(ctx, SecretConsoleJWTKey)
	if err != nil {
		t.Fatalf("SecretKey: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second := openSecretStore(t, path)
	got, err := second.SecretKey(ctx, SecretConsoleJWTKey)
	if err != nil {
		t.Fatalf("SecretKey after reopen: %v", err)
	}
	if string(got) != string(want) {
		t.Fatal("the secret changed across a reopen (CN-017)")
	}
}

func TestSecretKeysAreDistinctPerName(t *testing.T) {
	store := openSecretStore(t, filepath.Join(t.TempDir(), "qalum.db"))
	ctx := context.Background()

	console, err := store.SecretKey(ctx, SecretConsoleJWTKey)
	if err != nil {
		t.Fatalf("SecretKey(console): %v", err)
	}
	oidcKey, err := store.SecretKey(ctx, SecretOIDCClientKey)
	if err != nil {
		t.Fatalf("SecretKey(oidc): %v", err)
	}
	if string(console) == string(oidcKey) {
		t.Fatal("two named secrets are the same bytes; one compromise would be two")
	}
}

func TestSecretKeyRequiresAName(t *testing.T) {
	store := openSecretStore(t, filepath.Join(t.TempDir(), "qalum.db"))
	if _, err := store.SecretKey(context.Background(), ""); err == nil {
		t.Fatal("an empty secret name was accepted")
	}
}

// A row whose value is empty would silently produce an HMAC key of nothing.
// Rather than returning it, the store fills it in -- and must not disturb the
// other rows while doing so.
func TestSecretKeyRepairsAnEmptyRow(t *testing.T) {
	store := openSecretStore(t, filepath.Join(t.TempDir(), "qalum.db"))
	ctx := context.Background()

	other, err := store.SecretKey(ctx, SecretOIDCClientKey)
	if err != nil {
		t.Fatalf("SecretKey: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO server_secret(name, value, created_at) VALUES(?, X'', '2026-08-26T00:00:00Z')`,
		SecretConsoleJWTKey); err != nil {
		t.Fatalf("insert degenerate row: %v", err)
	}

	repaired, err := store.SecretKey(ctx, SecretConsoleJWTKey)
	if err != nil {
		t.Fatalf("SecretKey on a degenerate row: %v", err)
	}
	if len(repaired) != secretSize {
		t.Fatalf("length = %d, want %d", len(repaired), secretSize)
	}
	again, err := store.SecretKey(ctx, SecretOIDCClientKey)
	if err != nil {
		t.Fatalf("SecretKey: %v", err)
	}
	if string(again) != string(other) {
		t.Fatal("repairing one secret rotated another")
	}
}
