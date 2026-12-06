package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/schemameta"
	"github.com/developers-homelab/qalum/internal/db/ent/serversecret"
	"github.com/developers-homelab/qalum/internal/identity"
)

// SchemaVersion is the version of the schema the generated Ent client
// describes (ID-019). Raise it whenever internal/db/ent/schema changes: a
// database recording a higher version was written by a newer binary and is
// refused rather than operated on.
//
// Versions 1..9 were the hand-written SQL migrations in internal/db/migrations,
// which are frozen: they exist only to bring a database created before the
// move to Ent up to version 9, after which Ent takes over.
//
// Version 15 replaced role_permission with permission_grant (AUTH-070).
// Version 16 grants remote:enable to the built-in roles (RM-003).
// Version 17 adds setting_value, carries the stored settings into it, drops
// server_setting and grants roles.permissions:write and
// users.permissions:write to the admin role (DESIGN.qalum-settings.md).
// Version 18 grants roles:write to the admin role.
// Version 19 grants remote:configure to the admin role (RM-080).
const SchemaVersion = 19

// Store wraps the database handle and schema state.
type Store struct {
	// Ent is the typed client every store reads and writes through.
	Ent *ent.Client
	// DB is the underlying handle. Only the legacy migration path and tests
	// that need a raw statement use it.
	DB      *sql.DB
	path    string
	schema  *Schema
	dialect string // dialect.SQLite, dialect.Postgres or dialect.MySQL
}

// Open opens (creating if needed) the SQLite database at path, enables WAL,
// brings the schema up to SchemaVersion, and refuses to start on an unknown
// future schema version (ID-019).
//
// legacy is the frozen hand-written migration set. It is consulted only for a
// database created before Ent took over; a new database never runs it, and nil
// is fine when no such database is expected.
func Open(ctx context.Context, path string, legacy *Schema) (*Store, error) {
	s, err := openSQLite(ctx, path, legacy)
	if err != nil {
		return nil, err
	}
	if err := s.migrate(ctx); err != nil {
		_ = s.DB.Close()
		return nil, err
	}
	return s, nil
}

// openSQLite opens the database file with the pragmas every connection needs
// and wraps it in a Store, without touching the schema.
func openSQLite(ctx context.Context, path string, legacy *Schema) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	// _txlock=immediate makes every BeginTx take the write lock up front rather
	// than upgrading on first write. The audit chain needs it: appending a
	// record reads the current head hash and then inserts, and a deferred
	// transaction lets a second writer read the same head before either
	// insert lands. The result is two records claiming one predecessor -- a
	// fork that a chain verifier (AUD-011, ID-061) cannot tell from tampering.
	dsn := "file:" + path + "?_txlock=immediate" +
		"&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1) // SQLite single-writer
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	s := &Store{
		DB:      db,
		Ent:     ent.NewClient(ent.Driver(entsql.OpenDB(dialect.SQLite, db))),
		path:    path,
		schema:  legacy,
		dialect: dialect.SQLite,
	}
	s.Ent.AuditEvent.Use(rejectAuditRewrites)
	return s, nil
}

// backfillAuditSeq numbers the rows of a database from before Ent took over,
// in insertion order, which is what the chain's order has always been (rowid).
// The new column is required and unique, so it must hold a value for every row
// before the migration makes it so.
func (s *Store) backfillAuditSeq(ctx context.Context) error {
	has, err := s.columnExists(ctx, "audit_event", "seq")
	if err != nil {
		return err
	}
	if !has {
		if _, err := s.DB.ExecContext(ctx, `ALTER TABLE audit_event ADD COLUMN seq INTEGER`); err != nil {
			return fmt.Errorf("add audit_event.seq: %w", err)
		}
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE audit_event SET seq = rowid WHERE seq IS NULL`); err != nil {
		return fmt.Errorf("backfill audit_event.seq: %w", err)
	}
	return nil
}

// Close closes the underlying database.
func (s *Store) Close() error { return s.Ent.Close() }

// Path returns the on-disk path of the database file.
func (s *Store) Path() string { return s.path }

// migrate brings the database to SchemaVersion. A schema marked with a future
// version is refused (ID-019).
func (s *Store) migrate(ctx context.Context) error {
	// Two servers starting together must not both create the schema.
	release, err := s.lockMigration(ctx)
	if err != nil {
		return err
	}
	defer release()
	current, err := s.currentVersion(ctx)
	if err != nil {
		return err
	}
	if current > SchemaVersion {
		// ID-019: refuse to start on an unknown future version rather than
		// operating against a schema we do not understand.
		return fmt.Errorf("schema version %d is newer than the highest known version %d; refusing to start (ID-019)", current, SchemaVersion)
	}
	if current == SchemaVersion {
		return nil
	}
	if s.dialect == dialect.SQLite {
		if err := s.takeOverSQLite(ctx, current); err != nil {
			return err
		}
	}
	// Create is incremental, the carry-over and the seed only fill gaps, and a
	// removed table is dropped only after what it held has been carried over,
	// so a migration that stopped half way (MySQL cannot roll DDL back) is
	// finished by running it again; the version is recorded last.
	if err := s.Ent.Schema.Create(ctx, s.migrateOptions()...); err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	if err := s.ensureServerIndexes(ctx); err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	if err := s.carryOverRolePermissions(ctx); err != nil {
		return err
	}
	if err := s.carryOverSettings(ctx); err != nil {
		return err
	}
	if err := s.dropRemovedTables(ctx); err != nil {
		return err
	}
	if err := s.dropRemovedSecrets(ctx); err != nil {
		return err
	}
	if err := s.seed(ctx); err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	return s.setVersion(ctx, SchemaVersion)
}

// removedTables are tables an earlier version created and nothing reads any
// more. Ent's migration adds and alters but never drops a table, so each one
// is dropped here, by name, on the way to the current version. A table whose
// rows live on elsewhere is carried over first.
//
// credential (dropped by version 12) held the `pth_` tunnel credentials of the
// model AUTH-001 replaced. No token in it opens a channel, and no screen or
// command reads it; session and audit rows keep the credential ids they name.
//
// role_permission (dropped by version 15) linked roles to permissions; its rows
// are now grants under the role provider in permission_grant
// (carryOverRolePermissions). permission (dropped by version 15) listed the
// permission names, which are defined in code now (identity.PermissionDefinitions);
// nothing read it. role_permission goes first: version 3 gave it a foreign key
// onto permission.
//
// server_setting (dropped by version 17) held remote.default; it is the global
// value of remote.access in setting_value now (carryOverSettings).
var removedTables = []string{"credential", "role_permission", "permission", "server_setting"}

// carryOverRolePermissions copies every role_permission row -- an operator's
// own roles included -- into permission_grant as a role-provider grant, before
// the table is dropped. It only fills gaps, so running it again after a
// migration that stopped half way neither fails nor duplicates.
func (s *Store) carryOverRolePermissions(ctx context.Context) error {
	exists, err := s.tableExists(ctx, "role_permission")
	if err != nil {
		return fmt.Errorf("carry over role_permission: %w", err)
	}
	if !exists {
		return nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT role_name, permission_name FROM role_permission`)
	if err != nil {
		return fmt.Errorf("carry over role_permission: %w", err)
	}
	var grants []identity.PermissionGrant
	for rows.Next() {
		var roleName, perm string
		if err := rows.Scan(&roleName, &perm); err != nil {
			_ = rows.Close()
			return fmt.Errorf("carry over role_permission: %w", err)
		}
		grants = append(grants, identity.PermissionGrant{
			Permission: identity.Permission(perm), Provider: identity.ProviderRole, ProviderKey: roleName,
		})
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("carry over role_permission: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("carry over role_permission: %w", err)
	}
	for _, g := range grants {
		if err := s.insertGrant(ctx, g); err != nil {
			return fmt.Errorf("carry over role_permission %s %s: %w", g.ProviderKey, g.Permission, err)
		}
	}
	return nil
}

// dropRemovedTables drops removedTables. IF EXISTS makes it a no-op on a new
// database and on one that has already been through it, and every dialect
// drops a table's indexes with it.
func (s *Store) dropRemovedTables(ctx context.Context) error {
	for _, table := range removedTables {
		if _, err := s.DB.ExecContext(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return fmt.Errorf("drop removed table %s: %w", table, err)
		}
	}
	return nil
}

// removedSecrets are server_secret rows an earlier version minted and nothing
// reads any more.
//
// deviceflow_cookie_key (deleted by version 12) signed the transaction cookie
// of the RFC 8628 device flow AUTH-010 removed. A key nothing uses is still a
// key: left in the table it is one more secret to protect for no purpose.
var removedSecrets = []string{"deviceflow_cookie_key"}

// dropRemovedSecrets deletes removedSecrets. It runs after the schema exists,
// because on a new database server_secret is created by that step, and
// deleting what is not there is a no-op.
func (s *Store) dropRemovedSecrets(ctx context.Context) error {
	if _, err := s.Ent.ServerSecret.Delete().Where(serversecret.IDIn(removedSecrets...)).Exec(ctx); err != nil {
		return fmt.Errorf("delete removed server secrets: %w", err)
	}
	return nil
}

// tableExists reports whether the database holds a table by that name. It is
// the only way to ask before Ent has created the schema.
func (s *Store) tableExists(ctx context.Context, name string) (bool, error) {
	if s.dialect == dialect.Postgres {
		// to_regclass resolves the name the way a query would, through the
		// connection's search_path.
		var found bool
		err := s.DB.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&found)
		return found, err
	}
	if s.dialect == dialect.MySQL {
		var n int
		err := s.DB.QueryRowContext(ctx,
			`SELECT count(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?`,
			name).Scan(&n)
		return n > 0, err
	}
	var n int
	err := s.DB.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0, err
}

// takeOverSQLite prepares a SQLite database written before Ent for the
// migration that follows. Nothing here applies to a new database, and none of it
// exists for PostgreSQL, which never ran the hand-written migrations.
func (s *Store) takeOverSQLite(ctx context.Context, current int) error {
	if current > 0 {
		// A database from before Ent: bring it to the last hand-written
		// version first, so Ent starts from a shape it understands.
		if err := s.migrateLegacy(ctx, current); err != nil {
			return err
		}
	}
	// audit_event's append-only triggers (AUD-010) are not part of the schema
	// any more. Dropping them explicitly keeps the result the same whether or
	// not the migration below happens to rebuild the table.
	for _, trg := range []string{"audit_event_no_update", "audit_event_no_delete"} {
		if _, err := s.DB.ExecContext(ctx, `DROP TRIGGER IF EXISTS `+trg); err != nil {
			return fmt.Errorf("drop legacy trigger %s: %w", trg, err)
		}
	}
	if current > 0 {
		return s.backfillAuditSeq(ctx)
	}
	return nil
}

func (s *Store) currentVersion(ctx context.Context) (int, error) {
	ok, err := s.tableExists(ctx, "schema_meta")
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	if !ok {
		return 0, nil
	}
	m, err := s.Ent.SchemaMeta.Query().Where(schemameta.IDEQ("version")).Only(ctx)
	if err == nil {
		return m.Value, nil
	}
	if ent.IsNotFound(err) {
		return 0, nil
	}
	return 0, fmt.Errorf("read schema version: %w", err)
}

func (s *Store) setVersion(ctx context.Context, v int) error {
	err := s.Ent.SchemaMeta.Create().SetID("version").SetValue(v).
		OnConflictColumns(schemameta.FieldID).UpdateNewValues().Exec(ctx)
	if err != nil {
		return fmt.Errorf("update version: %w", err)
	}
	return nil
}

// migrateLegacy applies the frozen hand-written migrations above current.
func (s *Store) migrateLegacy(ctx context.Context, current int) error {
	if s.schema == nil {
		if current < legacyFinal {
			return fmt.Errorf("database is at schema version %d and needs the legacy migrations to reach %d, but none were supplied", current, legacyFinal)
		}
		return nil
	}
	latest := s.schema.LatestVersion()
	for v := current + 1; v <= latest; v++ {
		m, ok := s.schema.migrations[v]
		if !ok {
			return fmt.Errorf("migration %d is registered but missing its SQL", v)
		}
		if err := s.applyLegacy(ctx, v, m); err != nil {
			return fmt.Errorf("migration %d: %w", v, err)
		}
	}
	return nil
}

// legacyFinal is the last hand-written migration.
const legacyFinal = 9

func (s *Store) applyLegacy(ctx context.Context, v int, m Migration) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for _, stmt := range m.Statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("stmt %q: %w", stmt, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_meta(key,value) VALUES('version', $1)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, v); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("update version: %w", err)
	}
	return tx.Commit()
}
