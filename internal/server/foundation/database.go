package foundation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/persistence/database"
	pgmysql "github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"

	"github.com/developers-homelab/qalum/internal/config"
)

const (
	defaultServerPoolSize = 20
	defaultSQLitePoolSize = 1
)

// DBHandle owns an opened panGOlin database.Resource together with a standard
// *sql.DB handle (used by Goose migrations and panGOlin DB stores outside UOW)
// and its corresponding Dialect.
type DBHandle struct {
	Resource database.Resource
	SQL      *sql.DB
	Dialect  database.Dialect
	Close    func() error
}

// DetectEngine returns the panGOlin database.Engine implied by cfg without
// opening a network connection or creating files on disk.
func DetectEngine(cfg *config.Config) (database.Engine, error) {
	if cfg == nil {
		return database.EngineSQLite, errors.New("foundation: config is required")
	}
	rawURL := strings.TrimSpace(cfg.Database.URL)
	if rawURL == "" {
		return database.EngineSQLite, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return database.EngineSQLite, errors.New("foundation: database.url is not a valid URL")
	}
	switch u.Scheme {
	case "postgres", "postgresql":
		return database.EnginePostgres, nil
	case "mysql":
		return database.EngineMySQL, nil
	default:
		return database.EngineSQLite, fmt.Errorf("foundation: unsupported database.url scheme %q", u.Scheme)
	}
}

// OpenDatabase opens the database described by cfg (embedded SQLite under
// server.dataDir when database.url is empty, or PostgreSQL/MySQL when
// database.url is configured). Any secrets in database.url are redacted from
// returned errors.
func OpenDatabase(ctx context.Context, cfg *config.Config) (*DBHandle, error) {
	if cfg == nil {
		return nil, errors.New("foundation: config is required")
	}
	rawURL := strings.TrimSpace(cfg.Database.URL)
	if rawURL == "" {
		dataDir := strings.TrimSpace(cfg.Server.DataDir)
		if dataDir == "" {
			dataDir = config.DefaultDataDir
		}
		if abs, err := filepath.Abs(dataDir); err == nil {
			dataDir = abs
		}
		return OpenSQLiteFile(ctx, filepath.Join(dataDir, "qalum.db"))
	}
	return OpenDatabaseURL(ctx, rawURL)
}

// OpenSQLiteFile opens an embedded SQLite database at path with WAL,
// busy_timeout, foreign_keys=1, and _txlock=immediate (required for serializing
// audit hash-chain appends on SQLite).
func OpenSQLiteFile(ctx context.Context, path string) (*DBHandle, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("foundation: sqlite path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("foundation: create sqlite dir: %w", err)
	}
	dsn := "file:" + filepath.ToSlash(path) + "?_txlock=immediate"
	res, err := sqlite.Open(sqlite.Config{
		Path:    dsn,
		MaxOpen: defaultSQLitePoolSize,
	})
	if err != nil {
		return nil, fmt.Errorf("foundation: open sqlite: %w", err)
	}
	if err := res.Pool().PingContext(ctx); err != nil {
		_ = res.Pool().Close()
		return nil, fmt.Errorf("foundation: ping sqlite: %w", err)
	}
	return &DBHandle{
		Resource: res,
		SQL:      res.Pool(),
		Dialect:  res.Dialect(),
		Close:    res.Pool().Close,
	}, nil
}

// OpenDatabaseURL opens a PostgreSQL (postgres:// or postgresql://) or MySQL
// (mysql://) database via panGOlin's native database adapters.
func OpenDatabaseURL(ctx context.Context, rawURL string) (*DBHandle, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("foundation: database.url is not a valid URL")
	}
	secrets := []string{rawURL}
	if pw, ok := u.User.Password(); ok && pw != "" {
		secrets = append(secrets, pw)
	}
	switch u.Scheme {
	case "postgres", "postgresql":
		return openPostgres(ctx, rawURL, secrets)
	case "mysql":
		return openMySQL(ctx, u, secrets)
	default:
		return nil, fmt.Errorf("foundation: unsupported database.url scheme %q", u.Scheme)
	}
}

func openPostgres(ctx context.Context, rawURL string, secrets []string) (*DBHandle, error) {
	pcfg, err := pgxpool.ParseConfig(rawURL)
	if err != nil {
		return nil, fmt.Errorf("foundation: parse postgres url: %w", redactError(err, secrets...))
	}
	if pcfg.MaxConns == 0 || pcfg.MaxConns > defaultServerPoolSize {
		pcfg.MaxConns = defaultServerPoolSize
	}
	pool, err := pgxpool.NewWithConfig(ctx, pcfg)
	if err != nil {
		return nil, fmt.Errorf("foundation: open postgres: %w", redactError(err, secrets...))
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("foundation: ping postgres: %w", redactError(err, secrets...))
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	res := &postgres.Resource{Pool: pool}
	return &DBHandle{
		Resource: res,
		SQL:      sqlDB,
		Dialect:  database.PostgresDialect,
		Close: func() error {
			err := sqlDB.Close()
			pool.Close()
			return err
		},
	}, nil
}

func openMySQL(ctx context.Context, u *url.URL, secrets []string) (*DBHandle, error) {
	mcfg, err := parseMySQLURL(u)
	if err != nil {
		return nil, fmt.Errorf("foundation: parse mysql url: %w", err)
	}
	secrets = append(secrets, mcfg.FormatDSN())
	res, err := pgmysql.Open(pgmysql.Config{
		DSNConfig: mcfg,
		MaxOpen:   defaultServerPoolSize,
	})
	if err != nil {
		return nil, fmt.Errorf("foundation: open mysql: %w", redactError(err, secrets...))
	}
	if err := res.Pool().PingContext(ctx); err != nil {
		_ = res.Pool().Close()
		return nil, fmt.Errorf("foundation: ping mysql: %w", redactError(err, secrets...))
	}
	return &DBHandle{
		Resource: res,
		SQL:      res.Pool(),
		Dialect:  res.Dialect(),
		Close:    res.Pool().Close,
	}, nil
}

func parseMySQLURL(u *url.URL) (*gomysql.Config, error) {
	if u.Host == "" {
		return nil, errors.New("no host")
	}
	cfg := gomysql.NewConfig()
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
	cfg.ClientFoundRows = true
	cfg.ParseTime = true
	cfg.Loc = time.UTC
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
	return cfg, nil
}

func redactError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "(redacted)")
		}
	}
	return errors.New(msg)
}
