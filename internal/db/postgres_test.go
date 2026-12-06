//go:build integration

package db_test

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/ent/schemameta"
	"github.com/developers-homelab/qalum/internal/db/ent/serversecret"
)

// These tests need a PostgreSQL (see dbtest.PostgresEnv) and skip without one.

func TestPostgresOpenCreatesTheSchemaAtTheCurrentVersion(t *testing.T) {
	url := dbtest.PostgresURL(t)
	s, err := db.OpenURL(context.Background(), url)
	if err != nil {
		t.Fatalf("OpenURL: %v", err)
	}
	defer s.Close()
	ctx := context.Background()
	if v, err := s.CurrentVersion(ctx); err != nil || v != db.SchemaVersion {
		t.Fatalf("version = (%d, %v), want %d", v, err, db.SchemaVersion)
	}
	var plan bytes.Buffer
	if err := s.Ent.Schema.WriteTo(ctx, &plan); err != nil {
		t.Fatal(err)
	}
	// PostgreSQL keeps a partial index predicate in its own normalised form,
	// which Ent compares as text, so it plans to rebuild these two indexes on
	// every run. That is cosmetic -- the predicate is the same and migration only
	// runs when SchemaVersion moves -- and nothing else may drift.
	for _, line := range strings.Split(plan.String(), "\n") {
		if strings.TrimSpace(line) == "" || strings.Contains(line, "idx_principal_is") ||
			strings.Contains(line, "idx_auth_password_username") {
			continue
		}
		t.Errorf("unexpected schema drift after OpenURL: %s", line)
	}
	if n, _ := s.Ent.Role.Query().Count(ctx); n != 2 {
		t.Fatalf("roles = %d, want the 2 shipped ones", n)
	}
}

// Servers started together must converge on one schema and one seed: the
// advisory lock is what serialises them.
func TestPostgresServersStartingTogetherMigrateOnce(t *testing.T) {
	url := dbtest.PostgresURL(t)
	const servers = 6
	var wg sync.WaitGroup
	errs := make(chan error, servers)
	stores := make(chan *db.Store, servers)
	for i := 0; i < servers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := db.OpenURL(context.Background(), url)
			errs <- err
			if err == nil {
				stores <- s
			}
		}()
	}
	wg.Wait()
	close(errs)
	close(stores)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent OpenURL failed: %v", err)
		}
	}
	var any *db.Store
	for s := range stores {
		if any == nil {
			any = s
			continue
		}
		_ = s.Close()
	}
	defer any.Close()
	ctx := context.Background()
	if n, _ := any.Ent.PermissionGrant.Query().Count(ctx); n < 20 {
		t.Fatalf("permission grants = %d after concurrent start", n)
	}
	if n, _ := any.Ent.Role.Query().Count(ctx); n != 2 {
		t.Fatalf("roles = %d after concurrent start, want 2", n)
	}
}

func TestPostgresRefusesAFutureSchemaVersion(t *testing.T) {
	url := dbtest.PostgresURL(t)
	ctx := context.Background()
	s, err := db.OpenURL(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Ent.SchemaMeta.Update().Where(schemameta.IDEQ("version")).SetValue(db.SchemaVersion + 1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := db.OpenURL(ctx, url); err == nil || !strings.Contains(err.Error(), "ID-019") {
		t.Fatalf("OpenURL on a newer schema: err = %v, want a refusal citing ID-019", err)
	}
}

// Version 12 drops the credential table of the `pth_` model AUTH-001 replaced,
// on PostgreSQL as on SQLite.
func TestPostgresUpgradingDropsTheReplacedCredentialTable(t *testing.T) {
	url := dbtest.PostgresURL(t)
	ctx := context.Background()
	s, err := db.OpenURL(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE credential (id text PRIMARY KEY, principal_id text NOT NULL, secret_hash text NOT NULL)`,
		`CREATE INDEX idx_credential_principal ON credential (principal_id)`,
		`INSERT INTO credential (id, principal_id, secret_hash) VALUES ('c1', 'p1', 'h')`,
	} {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.Ent.ServerSecret.Create().SetID("deviceflow_cookie_key").SetValue([]byte("old")).
		SetCreatedAt("2026-08-01T00:00:00Z").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Ent.SchemaMeta.Update().Where(schemameta.IDEQ("version")).SetValue(11).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = db.OpenURL(ctx, url)
	if err != nil {
		t.Fatalf("upgrading a version 11 database: %v", err)
	}
	defer s.Close()
	var found bool
	if err := s.DB.QueryRowContext(ctx, `SELECT to_regclass('credential') IS NOT NULL`).Scan(&found); err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("the credential table survived the upgrade")
	}
	if n, err := s.Ent.ServerSecret.Query().Where(serversecret.IDEQ("deviceflow_cookie_key")).Count(ctx); err != nil || n != 0 {
		t.Fatalf("deviceflow_cookie_key rows after the upgrade = (%d, %v), want none", n, err)
	}
	if v, err := s.CurrentVersion(ctx); err != nil || v != db.SchemaVersion {
		t.Fatalf("version = (%d, %v), want %d", v, err, db.SchemaVersion)
	}
}

func TestPostgresReopeningDoesNotReseedARevokedPermission(t *testing.T) {
	url := dbtest.PostgresURL(t)
	ctx := context.Background()
	s, err := db.OpenURL(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ent.PermissionGrant.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s, err = db.OpenURL(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, _ := s.Ent.PermissionGrant.Query().Count(ctx); n != 0 {
		t.Fatalf("permission_grant has %d rows after reopen, want the operator's 0", n)
	}
}

// The URL carries the password; no error may repeat it.
func TestOpenURLNeverQuotesThePassword(t *testing.T) {
	_, err := db.OpenURL(context.Background(), "postgres://qalum:hunter2-secret@127.0.0.1:1/qalum?sslmode=disable&connect_timeout=1")
	if err == nil {
		t.Fatal("OpenURL succeeded against a closed port")
	}
	if strings.Contains(err.Error(), "hunter2-secret") {
		t.Fatalf("the error repeats the password: %v", err)
	}
}
