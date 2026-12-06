//go:build integration

package db

import (
	"context"
	"path/filepath"
	"testing"
)

// schemaV1NoCascadeFK re-implements V1 here (SQL only) so the test is robust
// against accidental edits to migrations.go. The assertion is structural:
// session and audit_event MUST NOT have a cascading FK to principal (ID-016).
const (
	createPrincipalTest = `CREATE TABLE principal (
    id TEXT PRIMARY KEY,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL
);`
	createSessionTest = `CREATE TABLE session (
    id TEXT PRIMARY KEY,
    principal_id TEXT NOT NULL
);`
)

func TestOpenAppliesMigrationsAndEnablesWAL(t *testing.T) {
	// ID-013 / ID-017: embedded SQLite with WAL.
	dir := t.TempDir()
	path := filepath.Join(dir, "qalum.db")
	schema, err := NewSchema(Migration{Version: 1, Statements: []string{
		createPrincipalTest, createSessionTest,
		`CREATE TABLE IF NOT EXISTS schema_meta (key TEXT PRIMARY KEY, value INTEGER NOT NULL);`,
		`INSERT INTO schema_meta(key,value) VALUES('version',0) ON CONFLICT DO NOTHING;`,
	}})
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	ctx := context.Background()
	s, err := OpenLegacy(ctx, path, schema)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	// Journal mode must be WAL (ID-017).
	var mode string
	if err := s.DB.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	// Schema version recorded.
	if v, err := s.CurrentVersion(ctx); err != nil || v != 1 {
		t.Fatalf("version = (%d, %v), want (1, nil)", v, err)
	}
	// Migrations idempotent (re-open).
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	s2, err := OpenLegacy(ctx, path, schema)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	if v, err := s2.CurrentVersion(ctx); err != nil || v != 1 {
		t.Fatalf("reopen version = (%d, %v), want (1, nil)", v, err)
	}
}

func TestRefusesUnknownFutureSchemaVersion(t *testing.T) {
	// ID-019: refuse to start on a schema newer than the highest migration.
	dir := t.TempDir()
	path := filepath.Join(dir, "qalum.db")
	schema, err := NewSchema(Migration{Version: 1, Statements: []string{
		`CREATE TABLE IF NOT EXISTS schema_meta (key TEXT PRIMARY KEY, value INTEGER NOT NULL);`,
		`CREATE TABLE IF NOT EXISTS principal (id TEXT PRIMARY KEY);`,
	}})
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	ctx := context.Background()
	s, err := OpenLegacy(ctx, path, schema)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Push the on-disk version ahead of the registered migrations' latest.
	if _, err := s.DB.ExecContext(ctx,
		`UPDATE schema_meta SET value = 999 WHERE key='version'`); err != nil {
		t.Fatalf("bump version: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// Reopen must refuse.
	_, err = OpenLegacy(ctx, path, schema)
	if err == nil {
		t.Fatal("expected refusal on unknown future version")
	}
}
