//go:build integration

package db_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/schemameta"
	"github.com/developers-homelab/qalum/internal/db/ent/serversecret"
)

// These tests need a MySQL (see dbtest.MySQLEnv) and skip without one.

func TestMySQLOpenCreatesTheSchemaAtTheCurrentVersion(t *testing.T) {
	url := dbtest.MySQLURL(t)
	s, err := db.OpenURL(context.Background(), url)
	if err != nil {
		t.Fatalf("OpenURL: %v", err)
	}
	defer s.Close()
	ctx := context.Background()
	if v, err := s.CurrentVersion(ctx); err != nil || v != db.SchemaVersion {
		t.Fatalf("version = (%d, %v), want %d", v, err, db.SchemaVersion)
	}
	if s.Dialect() != "mysql" {
		t.Fatalf("Dialect() = %q, want mysql", s.Dialect())
	}
	if n, _ := s.Ent.Role.Query().Count(ctx); n != 2 {
		t.Fatalf("roles = %d, want the 2 shipped ones", n)
	}
}

// Servers started together must converge on one schema and one seed.
func TestMySQLServersStartingTogetherMigrateOnce(t *testing.T) {
	url := dbtest.MySQLURL(t)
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
	var keep *db.Store
	for s := range stores {
		if keep == nil {
			keep = s
			continue
		}
		_ = s.Close()
	}
	defer keep.Close()
	ctx := context.Background()
	if n, _ := keep.Ent.Role.Query().Count(ctx); n != 2 {
		t.Fatalf("roles = %d after concurrent start, want 2", n)
	}
	// The partial unique indexes exist once, and still behave.
	if err := keep.Ent.Principal.Create().SetID("a").SetIssuer("").SetSubject("").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := keep.Ent.Principal.Create().SetID("b").SetIssuer("").SetSubject("").Exec(ctx); err != nil {
		t.Fatalf("a second principal with no issuer was refused: %v", err)
	}
}

func TestMySQLRefusesAFutureSchemaVersion(t *testing.T) {
	url := dbtest.MySQLURL(t)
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

// A later version bump runs the migration again over a populated database. It
// must not try to rebuild the partial unique indexes as plain ones, which the
// rows with no issuer would refuse.
func TestMySQLRemigratingAPopulatedDatabaseKeepsThePartialIndexes(t *testing.T) {
	url := dbtest.MySQLURL(t)
	ctx := context.Background()
	s, err := db.OpenURL(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		if err := s.Ent.Principal.Create().SetID(id).SetIssuer("").SetSubject("").Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Ent.Principal.Create().SetID("d").SetIssuer("https://idp").SetSubject("x").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	// Pretend this database was last migrated by an older build.
	if err := s.Ent.SchemaMeta.Update().Where(schemameta.IDEQ("version")).SetValue(db.SchemaVersion - 1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = db.OpenURL(ctx, url)
	if err != nil {
		t.Fatalf("re-migrating a populated database: %v", err)
	}
	defer s.Close()
	if v, _ := s.CurrentVersion(ctx); v != db.SchemaVersion {
		t.Fatalf("version = %d, want %d", v, db.SchemaVersion)
	}
	if n, _ := s.Ent.Principal.Query().Count(ctx); n != 4 {
		t.Fatalf("principals = %d after re-migration, want 4", n)
	}
	if err := s.Ent.Principal.Create().SetID("e").SetIssuer("https://idp").SetSubject("x").Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("a duplicate (issuer, subject) after re-migration: err = %v, want a constraint error", err)
	}
	if err := s.Ent.Principal.Create().SetID("f").SetIssuer("").SetSubject("").Exec(ctx); err != nil {
		t.Fatalf("a principal with no issuer after re-migration: %v", err)
	}
}

// MySQL cannot roll DDL back, so a migration that stopped half way has to be
// finished by running it again. The version is recorded last for that reason.
func TestMySQLFinishesAMigrationThatStoppedHalfWay(t *testing.T) {
	url := dbtest.MySQLURL(t)
	ctx := context.Background()
	s, err := db.OpenURL(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"DROP TABLE `session`", "DROP TABLE `api_key`"} {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Ent.SchemaMeta.Update().Where(schemameta.IDEQ("version")).SetValue(db.SchemaVersion - 1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = db.OpenURL(ctx, url)
	if err != nil {
		t.Fatalf("finishing the migration: %v", err)
	}
	defer s.Close()
	if _, err := s.Ent.Session.Query().Count(ctx); err != nil {
		t.Fatalf("session table was not recreated: %v", err)
	}
	if _, err := s.Ent.APIKey.Query().Count(ctx); err != nil {
		t.Fatalf("api_key table was not recreated: %v", err)
	}
}

// Version 12 drops the credential table of the `pth_` model AUTH-001 replaced,
// on MySQL as on SQLite.
func TestMySQLUpgradingDropsTheReplacedCredentialTable(t *testing.T) {
	url := dbtest.MySQLURL(t)
	ctx := context.Background()
	s, err := db.OpenURL(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"CREATE TABLE `credential` (`id` varchar(64) NOT NULL PRIMARY KEY, `principal_id` varchar(64) NOT NULL, `secret_hash` varchar(128) NOT NULL)",
		"CREATE INDEX `idx_credential_principal` ON `credential` (`principal_id`)",
		"INSERT INTO `credential` (`id`, `principal_id`, `secret_hash`) VALUES ('c1', 'p1', 'h')",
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
	if left, err := s.Ent.ServerSecret.Query().Where(serversecret.IDEQ("deviceflow_cookie_key")).Count(ctx); err != nil || left != 0 {
		t.Fatalf("deviceflow_cookie_key rows after the upgrade = (%d, %v), want none", left, err)
	}
	var n int
	if err := s.DB.QueryRowContext(ctx,
		"SELECT count(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = 'credential'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("the credential table survived the upgrade")
	}
	if v, err := s.CurrentVersion(ctx); err != nil || v != db.SchemaVersion {
		t.Fatalf("version = (%d, %v), want %d", v, err, db.SchemaVersion)
	}
}

func TestMySQLURLNeverQuotesThePassword(t *testing.T) {
	_, err := db.OpenURL(context.Background(), "mysql://qalum:hunter2-secret@127.0.0.1:1/qalum?timeout=1s")
	if err == nil {
		t.Fatal("OpenURL succeeded against a closed port")
	}
	if strings.Contains(err.Error(), "hunter2-secret") {
		t.Fatalf("the error repeats the password: %v", err)
	}
}

func TestOpenURLRefusesAnUnknownScheme(t *testing.T) {
	_, err := db.OpenURL(context.Background(), "oracle://u:hunter2@h/db")
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("OpenURL with an unknown scheme: err = %v, want a refusal without the password", err)
	}
}
