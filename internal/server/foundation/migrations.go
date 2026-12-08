package foundation

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"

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
	if err := runner.Apply(ctx, mods); err != nil {
		return fmt.Errorf("foundation: apply migrations: %w", err)
	}
	return nil
}
