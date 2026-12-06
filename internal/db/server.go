package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"ariga.io/atlas/sql/schema"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	entschema "entgo.io/ent/dialect/sql/schema"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/developers-homelab/qalum/internal/db/ent"
)

// server.go opens the databases that run as a separate server -- PostgreSQL and
// MySQL -- and holds what differs between them and embedded SQLite.

// serverPoolSize bounds the connections one process holds to a database
// server. SQLite is a single writer and is pinned to one.
const serverPoolSize = 20

// migrateLockKey is the PostgreSQL advisory lock that serialises schema
// migration across servers starting at the same moment ("qalum" in hex).
const migrateLockKey int64 = 0x706f727468

// migrateLockName is the same lock for MySQL, where a lock is named.
const migrateLockName = "qalum_schema_migration"

// migrateLockWait is how long a starting server waits for another one to
// finish migrating before it gives up (MySQL, in seconds).
const migrateLockWait = 120

// OpenURL opens the PostgreSQL or MySQL database at rawURL (postgres://,
// postgresql:// or mysql://), brings its schema up to SchemaVersion, and
// refuses to start on an unknown future version (ID-019). The URL carries the
// password, so no error here quotes it.
func OpenURL(ctx context.Context, rawURL string) (*Store, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("database url is not a URL")
	}
	var (
		driver, dsn, dia string
		secrets          = []string{rawURL}
	)
	switch u.Scheme {
	case "postgres", "postgresql":
		driver, dsn, dia = "pgx", rawURL, dialect.Postgres
	case "mysql":
		driver, dia = "mysql", dialect.MySQL
		dsn, err = mysqlDSN(u)
		if err != nil {
			return nil, fmt.Errorf("database url: %w", err)
		}
		secrets = append(secrets, dsn)
	default:
		return nil, fmt.Errorf("database url: the scheme %q is not one of postgres, postgresql, mysql", u.Scheme)
	}
	if pw, ok := u.User.Password(); ok && pw != "" {
		secrets = append(secrets, pw)
	}

	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dia, redactErr(err, secrets...))
	}
	db.SetMaxOpenConns(serverPoolSize)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping %s: %w", dia, redactErr(err, secrets...))
	}
	s := &Store{
		DB:      db,
		Ent:     ent.NewClient(ent.Driver(entsql.OpenDB(dia, db))),
		dialect: dia,
	}
	s.Ent.AuditEvent.Use(rejectAuditRewrites)
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, redactErrWrapped(err, secrets...)
	}
	return s, nil
}

// mysqlDSN turns mysql://user:password@host:3306/dbname?tls=true into the
// driver's own DSN. Columns are utf8mb4_bin, so the connection speaks the same
// collation: a comparison against a literal must not be the one place equality
// ignores case. Other query parameters pass through to the driver.
func mysqlDSN(u *url.URL) (string, error) {
	if u.Host == "" {
		return "", errors.New("no host")
	}
	cfg := mysql.NewConfig()
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.Net = "tcp"
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "3306"
	}
	cfg.Addr = net.JoinHostPort(host, port)
	cfg.DBName = strings.TrimPrefix(u.Path, "/")
	cfg.Collation = "utf8mb4_bin"
	// Report rows matched, not rows changed: an UPDATE that sets what is already
	// there changed nothing, and the stores read zero as "no such row".
	cfg.ClientFoundRows = true
	cfg.Params = map[string]string{}
	for k, v := range u.Query() {
		if len(v) == 0 {
			continue
		}
		switch k {
		case "tls":
			cfg.TLSConfig = v[0]
		default:
			cfg.Params[k] = v[0]
		}
	}
	return cfg.FormatDSN(), nil
}

// redactErr removes every secret from an error message, in case the driver
// echoes the connection string it failed to use.
func redactErr(err error, secrets ...string) error {
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "(redacted)")
		}
	}
	return errors.New(msg)
}

// redactErrWrapped is redactErr for an error that is already ours and should
// keep its identity when nothing needed redacting.
func redactErrWrapped(err error, secrets ...string) error {
	if redacted := redactErr(err, secrets...); redacted.Error() != err.Error() {
		return redacted
	}
	return err
}

// IsRetryable reports whether a transaction that failed with err can simply be
// run again: the database picked it as a deadlock victim or could not
// serialise it. A caller that retries must start a new transaction.
func IsRetryable(err error) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code == "40001" || pg.Code == "40P01" // serialization_failure, deadlock_detected
	}
	var my *mysql.MySQLError
	if errors.As(err, &my) {
		return my.Number == 1213 // ER_LOCK_DEADLOCK
	}
	return false
}

// lockMigration serialises schema migration across servers starting together
// and returns the function that releases it. SQLite is a single process.
//
// Both locks belong to a session, so one connection holds it for the whole
// migration; the connection is what the returned release closes.
func (s *Store) lockMigration(ctx context.Context) (release func(), err error) {
	if s.dialect != dialect.Postgres && s.dialect != dialect.MySQL {
		return func() {}, nil
	}
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrate: take a connection: %w", err)
	}
	switch s.dialect {
	case dialect.Postgres:
		if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("migrate: lock: %w", err)
		}
		return func() {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, migrateLockKey)
			_ = conn.Close()
		}, nil
	default:
		var got sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, ?)`, migrateLockName, migrateLockWait).Scan(&got); err != nil || got.Int64 != 1 {
			_ = conn.Close()
			if err == nil {
				err = errors.New("another server is still migrating")
			}
			return nil, fmt.Errorf("migrate: lock: %w", err)
		}
		return func() {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT RELEASE_LOCK(?)`, migrateLockName)
			_ = conn.Close()
		}, nil
	}
}

// partialUnique is a unique index that only constrains rows with a value: the
// rows that carry an empty string for "none" must be free to repeat. SQLite and
// PostgreSQL express that as a partial index and Ent declares it that way;
// MySQL has no partial indexes, so it gets a unique index over an expression
// that is NULL for those rows, and NULLs never collide.
type partialUnique struct {
	table, index string
	// parts are the key parts of the MySQL index.
	parts string
}

var mysqlPartialUniques = []partialUnique{
	{"principal", "idx_principal_is",
		"(CASE WHEN issuer <> '' THEN issuer END), (CASE WHEN issuer <> '' THEN subject END)"},
	{"auth_password", "idx_auth_password_username",
		"(CASE WHEN username <> '' THEN username END)"},
}

// migrateOptions are the options Schema.Create runs with. On MySQL the partial
// unique indexes are left out of what Ent compares: it would build them as
// plain unique indexes, which refuse every second row with an empty issuer, and
// every later migration would try to rebuild them again.
func (s *Store) migrateOptions() []entschema.MigrateOption {
	if s.dialect != dialect.MySQL {
		return nil
	}
	return []entschema.MigrateOption{entschema.WithDiffHook(func(next entschema.Differ) entschema.Differ {
		return entschema.DiffFunc(func(current, desired *schema.Schema) ([]schema.Change, error) {
			for _, t := range desired.Tables {
				kept := t.Indexes[:0]
				for _, ix := range t.Indexes {
					if !isMySQLPartialUnique(t.Name, ix.Name) {
						kept = append(kept, ix)
					}
				}
				t.Indexes = kept
			}
			return next.Diff(current, desired)
		})
	})}
}

func isMySQLPartialUnique(table, index string) bool {
	for _, p := range mysqlPartialUniques {
		if p.table == table && p.index == index {
			return true
		}
	}
	return false
}

// ensureServerIndexes creates what Ent cannot declare for this dialect.
func (s *Store) ensureServerIndexes(ctx context.Context) error {
	if s.dialect != dialect.MySQL {
		return nil
	}
	for _, p := range mysqlPartialUniques {
		var n int
		err := s.DB.QueryRowContext(ctx,
			`SELECT count(*) FROM information_schema.statistics
			 WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?`,
			p.table, p.index).Scan(&n)
		if err != nil {
			return fmt.Errorf("inspect index %s: %w", p.index, err)
		}
		if n > 0 {
			continue
		}
		stmt := fmt.Sprintf("CREATE UNIQUE INDEX `%s` ON `%s` (%s)", p.index, p.table, p.parts)
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create index %s: %w", p.index, err)
		}
	}
	return nil
}

// Dialect names the database behind the store: "sqlite3", "postgres" or "mysql"
// (the names Ent uses).
func (s *Store) Dialect() string { return s.dialect }
