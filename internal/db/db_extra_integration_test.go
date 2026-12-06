//go:build integration

package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openAt(t *testing.T, path string, s *Schema) (*Store, error) {
	t.Helper()
	store, err := OpenLegacy(context.Background(), path, s)
	if store != nil {
		t.Cleanup(func() { _ = store.Close() })
	}
	return store, err
}

func TestPathReportsTheOnDiskLocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	store, err := openAt(t, path, schemaWith(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if store.Path() != path {
		t.Fatalf("Path = %q, want %q", store.Path(), path)
	}
}

func TestOpenCreatesTheParentDirectory(t *testing.T) {
	// A deployment pointing at a fresh data volume must not have to pre-create
	// the directory.
	path := filepath.Join(t.TempDir(), "nested", "deeper", "qalum.db")
	if _, err := openAt(t, path, schemaWith(t)); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(path)); err != nil {
		t.Fatalf("parent directory not created: %v", err)
	}
}

func TestOpenFailsWhenTheParentCannotBeCreated(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocked")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, err := openAt(t, filepath.Join(blocker, "sub", "qalum.db"), schemaWith(t))
	if err == nil {
		t.Fatal("Open succeeded with an uncreatable parent directory")
	}
}

func TestOpenIsIdempotentAcrossRestarts(t *testing.T) {
	// AUD-004: session records must survive a restart, which starts with the
	// store reopening cleanly against an existing file.
	path := filepath.Join(t.TempDir(), "qalum.db")
	s := schemaWith(t, Migration{Version: 1, Statements: []string{
		`CREATE TABLE t (id TEXT PRIMARY KEY);`,
	}})

	first, err := OpenLegacy(context.Background(), path, s)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, err := first.DB.Exec(`INSERT INTO t(id) VALUES('row-1')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second, err := openAt(t, path, s)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	var n int
	if err := second.DB.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("rows after restart = %d, want 1", n)
	}
}

func TestMigrationsAdvanceTheRecordedVersion(t *testing.T) {
	// ID-019: migrations are versioned and applied at startup.
	path := filepath.Join(t.TempDir(), "qalum.db")
	v1 := Migration{Version: 1, Statements: []string{`CREATE TABLE a (id TEXT);`}}
	v2 := Migration{Version: 2, Statements: []string{`CREATE TABLE b (id TEXT);`}}

	store, err := OpenLegacy(context.Background(), path, schemaWith(t, v1))
	if err != nil {
		t.Fatalf("Open v1: %v", err)
	}
	if got, _ := store.CurrentVersion(context.Background()); got != 1 {
		t.Fatalf("version after v1 = %d, want 1", got)
	}
	_ = store.Close()

	store2, err := openAt(t, path, schemaWith(t, v1, v2))
	if err != nil {
		t.Fatalf("Open v2: %v", err)
	}
	if got, _ := store2.CurrentVersion(context.Background()); got != 2 {
		t.Fatalf("version after v2 = %d, want 2", got)
	}
	if _, err := store2.DB.Exec(`INSERT INTO b(id) VALUES('x')`); err != nil {
		t.Fatalf("v2 table missing: %v", err)
	}
}

func TestMigrationsAreNotReapplied(t *testing.T) {
	// A migration re-run against an already-migrated database would fail on
	// anything not written with IF NOT EXISTS, so the version gate has to hold.
	path := filepath.Join(t.TempDir(), "qalum.db")
	s := schemaWith(t, Migration{Version: 1, Statements: []string{
		`CREATE TABLE once (id TEXT);`, // no IF NOT EXISTS
	}})

	first, err := OpenLegacy(context.Background(), path, s)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	_ = first.Close()

	if _, err := openAt(t, path, s); err != nil {
		t.Fatalf("second Open re-applied the migration: %v", err)
	}
}

func TestFutureSchemaVersionIsRefused(t *testing.T) {
	// ID-019: refuse to start on an unknown future version rather than
	// operating against a schema this binary does not understand.
	path := filepath.Join(t.TempDir(), "qalum.db")
	v1 := Migration{Version: 1, Statements: []string{`CREATE TABLE a (id TEXT);`}}
	v2 := Migration{Version: 2, Statements: []string{`CREATE TABLE b (id TEXT);`}}

	newer, err := OpenLegacy(context.Background(), path, schemaWith(t, v1, v2))
	if err != nil {
		t.Fatalf("Open with v2: %v", err)
	}
	_ = newer.Close()

	// An older binary knows only v1.
	_, err = openAt(t, path, schemaWith(t, v1))
	if err == nil {
		t.Fatal("an older binary opened a newer schema")
	}
	if !strings.Contains(err.Error(), "refusing to start") {
		t.Fatalf("err = %v, want an explicit refusal (ID-019)", err)
	}
	if !strings.Contains(err.Error(), "ID-019") {
		t.Fatalf("err = %v, want the requirement cited so the operator can look it up", err)
	}
}

func TestAFailingMigrationRollsBack(t *testing.T) {
	// A partially applied migration would leave the schema in a state no
	// version number describes.
	path := filepath.Join(t.TempDir(), "qalum.db")
	s := schemaWith(t, Migration{Version: 1, Statements: []string{
		`CREATE TABLE good (id TEXT);`,
		`THIS IS NOT SQL;`,
	}})

	_, err := openAt(t, path, s)
	if err == nil {
		t.Fatal("Open succeeded with a failing migration")
	}
	if !strings.Contains(err.Error(), "migration 1") {
		t.Fatalf("err = %v, want the failing migration identified", err)
	}

	// Reopen with a working schema: the half-applied table must be gone, and
	// the version must still be 0.
	ok, err := openAt(t, path, schemaWith(t))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if v, _ := ok.CurrentVersion(context.Background()); v != 0 {
		t.Fatalf("version = %d after a failed migration, want 0", v)
	}
	var name string
	err = ok.DB.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='good'`).Scan(&name)
	if err == nil {
		t.Fatal("the first statement of a failed migration was committed")
	}
}

func TestMigrationRegisteredWithGapIsReported(t *testing.T) {
	// Versions are monotonic and gapless from 1; a gap means a migration is
	// registered but its SQL is missing.
	path := filepath.Join(t.TempDir(), "qalum.db")
	s := schemaWith(t,
		Migration{Version: 1, Statements: []string{`CREATE TABLE a (id TEXT);`}},
		Migration{Version: 3, Statements: []string{`CREATE TABLE c (id TEXT);`}},
	)
	_, err := openAt(t, path, s)
	if err == nil {
		t.Fatal("Open succeeded with a gap in the migration versions")
	}
	if !strings.Contains(err.Error(), "missing its SQL") {
		t.Fatalf("err = %v, want the gap reported", err)
	}
}

func TestEmptySchemaLeavesVersionZero(t *testing.T) {
	store, err := openAt(t, filepath.Join(t.TempDir(), "qalum.db"), schemaWith(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if v, _ := store.CurrentVersion(context.Background()); v != 0 {
		t.Fatalf("version = %d on a schema with no migrations, want 0", v)
	}
}

func TestOpenFailsWhenThePathIsADirectory(t *testing.T) {
	// A misconfigured data path must surface at startup, not at the first
	// audit write.
	dir := filepath.Join(t.TempDir(), "qalum.db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := openAt(t, dir, schemaWith(t)); err == nil {
		t.Fatal("Open succeeded against a directory")
	}
}

func TestUnreadableSchemaVersionIsReported(t *testing.T) {
	// A schema_meta row that will not scan is corruption, not a fresh
	// database; treating it as version 0 would re-run every migration.
	path := filepath.Join(t.TempDir(), "qalum.db")
	store, err := OpenLegacy(context.Background(), path, schemaWith(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := store.DB.Exec(
		`INSERT INTO schema_meta(key, value) VALUES('version','not-a-number')`); err != nil {
		t.Fatalf("corrupt schema_meta: %v", err)
	}
	_ = store.Close()

	if _, err := openAt(t, path, schemaWith(t)); err == nil {
		t.Fatal("Open accepted an unreadable schema version")
	} else if !strings.Contains(err.Error(), "read schema version") {
		t.Fatalf("err = %v, want a schema-version read failure", err)
	}
}
