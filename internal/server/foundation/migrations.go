package foundation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	pubkeyauthdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/platform/audit"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

const (
	// MinSchemaVersion is the earliest framework migration version applied by Qalum.
	MinSchemaVersion int64 = 3000001
	// MaxSchemaVersion bounds compatible Qalum + panGOlin schema versions.
	MaxSchemaVersion int64 = 6000000
)

// MigrationSource pairs a module's migration metadata with its embedded SQL filesystem.
type MigrationSource struct {
	Module    string
	DependsOn []string
	FS        fs.FS
}

// CoreMigrations returns the panGOlin framework migrations required by Qalum's
// 9 Generic Subdomains for engine (PostgreSQL, MySQL 8.4, or SQLite).
func CoreMigrations(engine database.Engine) []MigrationSource {
	return []MigrationSource{
		{Module: "tenancy", FS: tenancydb.MigrationsFor(engine)},
		{Module: "audit", DependsOn: []string{"tenancy"}, FS: audit.MigrationsFor(engine)},
		{Module: "audit_chain", DependsOn: []string{"audit"}, FS: audit.ChainMigrationsFor(engine)},
		{Module: "scope", DependsOn: []string{"tenancy"}, FS: migration.ScopeMigrationsFor(engine)},
		{Module: "keyring", DependsOn: []string{"tenancy"}, FS: keyringdb.MigrationsFor(engine)},
		{Module: "policy", DependsOn: []string{"tenancy"}, FS: policydb.MigrationsFor(engine)},
		{Module: "settings", DependsOn: []string{"scope"}, FS: settingsdb.MigrationsFor(engine)},
		{Module: "identity", DependsOn: []string{"tenancy"}, FS: identitydb.MigrationsFor(engine)},
		{Module: "oidc", DependsOn: []string{"identity"}, FS: oidc.MigrationsFor(engine)},
		{Module: "apikey", DependsOn: []string{"tenancy"}, FS: apikeydb.MigrationsFor(engine)},
		{Module: "pubkeyauth", DependsOn: []string{"tenancy"}, FS: pubkeyauthdb.MigrationsFor(engine)},
	}
}

// ApplyMigrations applies panGOlin core migrations plus any Qalum business
// module migrations (5000001+) in dependency order using panGOlin's Goose runner.
func ApplyMigrations(ctx context.Context, sqlDB *sql.DB, dialect database.Dialect, extra ...MigrationSource) error {
	if sqlDB == nil {
		return fmt.Errorf("foundation: sql.DB is required for migrations")
	}
	if dialect.Effective().Engine == database.EnginePostgres {
		if _, err := sqlDB.ExecContext(ctx, postgresMigrationRoles); err != nil {
			return fmt.Errorf("foundation: prepare PostgreSQL roles using the migrator administrator: %w", err)
		}
	}
	if err := prepareLegacyRoleOrigins(ctx, sqlDB, dialect); err != nil {
		return err
	}
	all := append(CoreMigrations(dialect.Effective().Engine), extra...)
	fsMap := make(map[string]fs.FS, len(all))
	mods := make([]migration.ModuleMigrations, 0, len(all))
	for _, src := range all {
		fsMap[src.Module] = src.FS
		mods = append(mods, migration.ModuleMigrations{
			Module:    src.Module,
			DependsOn: src.DependsOn,
			Directory: src.Module,
		})
	}
	joined := migration.JoinFS(fsMap)
	runner, err := migration.New(sqlDB, dialect, joined, MinSchemaVersion, MaxSchemaVersion)
	if err != nil {
		return fmt.Errorf("foundation: create migration runner: %w", err)
	}
	err = runner.Apply(ctx, mods)
	if frameworkOrderingError(err) {
		backfillErr := backfillFrameworkMigrations(ctx, sqlDB, dialect)
		err = errors.Join(backfillErr, runner.Apply(ctx, mods))
	}
	if err != nil {
		return fmt.Errorf("foundation: apply migrations: %w", err)
	}
	return nil
}

// These are framework policy/grant targets, not login credentials. Only the
// deployment migrator executes this. Existing role attributes remain untouched.
const postgresMigrationRoles = `DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_app') THEN
  BEGIN
   CREATE ROLE pangolin_app NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
  EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL;
  END;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_worker') THEN
  BEGIN
   CREATE ROLE pangolin_worker NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
  EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL;
  END;
 END IF;
END $$;`

// CheckMigrations is read-only. API credentials never create schemas, roles or
// migration metadata. A missing upgrade names the administrator command to run.
func CheckMigrations(ctx context.Context, sqlDB *sql.DB, dialect database.Dialect, extra ...MigrationSource) error {
	if sqlDB == nil {
		return fmt.Errorf("foundation: sql.DB is required for migrations")
	}
	if dialect.Effective().Engine != database.EnginePostgres {
		return fmt.Errorf("foundation: read-only migration check requires PostgreSQL")
	}
	var administrator bool
	if err := sqlDB.QueryRowContext(ctx, "SELECT rolsuper OR rolcreatedb OR rolcreaterole OR rolbypassrls FROM pg_roles WHERE rolname=current_user").Scan(&administrator); err != nil {
		return fmt.Errorf("foundation: check PostgreSQL runtime role: %w", err)
	}
	if administrator {
		return fmt.Errorf("foundation: PostgreSQL server requires a non-administrator app role; use the administrator connection only with qalum-server -migrate")
	}
	rows, err := sqlDB.QueryContext(ctx, "SELECT version_id FROM pangolin.goose_db_version WHERE is_applied")
	if err != nil {
		return fmt.Errorf("foundation: schema unavailable; run qalum-server -migrate with the database administrator connection before starting the server: %w", err)
	}
	applied := make(map[int64]bool)
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return err
		}
		if version > MaxSchemaVersion {
			rows.Close()
			return fmt.Errorf("foundation: database schema %d is newer than this server supports", version)
		}
		applied[version] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, source := range append(CoreMigrations(database.EnginePostgres), extra...) {
		if err := fs.WalkDir(source.FS, ".", func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
				return nil
			}
			prefix, _, ok := strings.Cut(path.Base(name), "_")
			if !ok {
				return nil
			}
			version, err := strconv.ParseInt(prefix, 10, 64)
			if err != nil {
				return err
			}
			if !applied[version] {
				return fmt.Errorf("foundation: migration %d is pending; run qalum-server -migrate with the database administrator connection", version)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
