//go:build integration

package foundation

import (
	"context"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
)

func TestLegacyRoleSourcesUpgradeWithoutChangingOwnership(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		name := "recorded-sources"
		if unknown {
			name = "unknown-source-blocked"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			db, err := OpenSQLiteFile(ctx, filepath.Join(t.TempDir(), "legacy.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			sqlFiles := policydb.MigrationsFor(database.EngineSQLite)
			apply := func(name string) {
				t.Helper()
				raw, err := fs.ReadFile(sqlFiles, name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.SQL.ExecContext(ctx, strings.Split(string(raw), "-- +goose Down")[0]); err != nil {
					t.Fatal(err)
				}
			}
			// This immutable migration reconstructs the published pre-v0.8.0 table.
			apply("4300001_permissions.sql")
			for _, statement := range []string{
				"CREATE TABLE qalum_role_grant_sources(tenant_id TEXT, principal_id TEXT, role_id TEXT, source TEXT)",
				"INSERT INTO pangolin_security_roles(tenant_id,scope_kind,scope_id,role_id,name,name_norm,created_at,updated_at) VALUES('host','tenant','host','admin','admin','admin','2026-12-13T00:00:00Z','2026-12-13T00:00:00Z')",
			} {
				if _, err := db.SQL.ExecContext(ctx, statement); err != nil {
					t.Fatal(err)
				}
			}
			for _, source := range []string{"manual", "seed", "claim"} {
				if _, err := db.SQL.ExecContext(ctx, "INSERT INTO pangolin_security_role_assignments VALUES('host','tenant','host','user',?,'admin','2026-12-13T00:00:00Z')", source); err != nil {
					t.Fatal(err)
				}
				if !unknown || source != "claim" {
					if _, err := db.SQL.ExecContext(ctx, "INSERT INTO qalum_role_grant_sources VALUES('host',?,'admin',?)", source, source); err != nil {
						t.Fatal(err)
					}
				}
			}
			err = prepareLegacyRoleOrigins(ctx, db.SQL, db.Dialect)
			if unknown {
				if err == nil || !strings.Contains(err.Error(), "no recorded source") {
					t.Fatalf("unknown origin: %v", err)
				}
				var count int
				if err := db.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM pangolin_security_role_assignments").Scan(&count); err != nil || count != 3 {
					t.Fatalf("legacy assignments changed: %d, %v", count, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := prepareLegacyRoleOrigins(ctx, db.SQL, db.Dialect); err != nil {
				t.Fatal(err)
			}
			apply("4920005_policy_role_assignment_origin.sql")
			for principal, want := range map[string]string{"manual": "manual", "seed": "manual", "claim": RoleOriginClaim} {
				var got string
				if err := db.SQL.QueryRowContext(ctx, "SELECT origin FROM pangolin_security_role_assignments WHERE principal_id=?", principal).Scan(&got); err != nil || got != want {
					t.Fatalf("%s ownership: %q, want %q (%v)", principal, got, want, err)
				}
			}
			if err := prepareLegacyRoleOrigins(ctx, db.SQL, db.Dialect); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFrameworkUpgradeBackfillsBelowApplicationVersion(t *testing.T) {
	for _, firstNewVersion := range []int64{4920001, 4930001} {
		t.Run(strconv.FormatInt(firstNewVersion, 10), func(t *testing.T) {
			testFrameworkUpgradeBackfill(t, firstNewVersion)
		})
	}
}

func testFrameworkUpgradeBackfill(t *testing.T, firstNewVersion int64) {
	ctx := context.Background()
	db, err := OpenSQLiteFile(ctx, filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Reconstruct either the v0.7.x or v0.8.0 bundle, plus an application
	// migration above all framework versions. Historical SQL remains unchanged.
	sources := map[string]fs.FS{}
	var mods []migration.ModuleMigrations
	for _, source := range CoreMigrations(database.EngineSQLite) {
		files := fstest.MapFS{}
		entries, err := fs.ReadDir(source.FS, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			prefix, _, _ := strings.Cut(entry.Name(), "_")
			version, _ := strconv.ParseInt(prefix, 10, 64)
			if version >= firstNewVersion {
				continue
			}
			raw, err := fs.ReadFile(source.FS, entry.Name())
			if err != nil {
				t.Fatal(err)
			}
			files[entry.Name()] = &fstest.MapFile{Data: raw}
		}
		sources[source.Module] = files
		mods = append(mods, migration.ModuleMigrations{Module: source.Module, DependsOn: source.DependsOn, Directory: source.Module})
	}
	appSQL := []byte("-- +goose Up\nCREATE TABLE qalum_role_grant_sources(tenant_id TEXT,principal_id TEXT,role_id TEXT,source TEXT);\n-- +goose Down\nSELECT 1;\n")
	app := MigrationSource{Module: "qalum_fixture", DependsOn: []string{"policy"}, FS: fstest.MapFS{"5000001_fixture.sql": &fstest.MapFile{Data: appSQL}}}
	sources[app.Module] = app.FS
	mods = append(mods, migration.ModuleMigrations{Module: app.Module, DependsOn: app.DependsOn, Directory: app.Module})
	legacy, err := migration.New(db.SQL, db.Dialect, migration.JoinFS(sources), MinSchemaVersion, MaxSchemaVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Apply(ctx, mods); err != nil {
		t.Fatal(err)
	}
	// A changed applied app migration must stop before any framework backfill.
	changed := app
	changed.FS = fstest.MapFS{"5000001_fixture.sql": &fstest.MapFile{Data: append(append([]byte{}, appSQL...), []byte("-- changed\n")...)}}
	if err := ApplyMigrations(ctx, db.SQL, db.Dialect, changed); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("changed migration accepted: %v", err)
	}
	var count int
	if err := db.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM pangolin_goose_db_version WHERE version_id=? AND is_applied=1", firstNewVersion).Scan(&count); err != nil || count != 0 {
		t.Fatalf("framework changed before checksum validation: %d, %v", count, err)
	}
	if err := ApplyMigrations(ctx, db.SQL, db.Dialect, app); err != nil {
		t.Fatal(err)
	}
	if err := ApplyMigrations(ctx, db.SQL, db.Dialect, app); err != nil {
		t.Fatalf("repeat upgrade: %v", err)
	}
	for _, version := range []int64{4920001, 4920004, 4920005, 4920006, 4920008, 4920009, 4930001, 5000001} {
		if err := db.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM pangolin_goose_db_version WHERE version_id=? AND is_applied=1", version).Scan(&count); err != nil || count != 1 {
			t.Fatalf("migration %d applied %d times: %v", version, count, err)
		}
		if err := db.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM pangolin_migration_checksums WHERE version_id=?", version).Scan(&count); err != nil || count != 1 {
			t.Fatalf("migration %d checksum missing: %d, %v", version, count, err)
		}
	}
	if err := db.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_api_keys_scope_created','idx_api_keys_creator_created')").Scan(&count); err != nil || count != 2 {
		t.Fatalf("API key pagination indexes: %d, %v", count, err)
	}
}
