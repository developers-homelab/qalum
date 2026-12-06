// Package dbtest opens a fresh database for a test, so one suite can run against
// every database the server supports.
//
// By default that is embedded SQLite in a temporary directory. Set
// QALUM_TEST_POSTGRES_URL to a PostgreSQL URL, or QALUM_TEST_MYSQL_URL to
// a MySQL URL, whose user may create schemas (databases, for MySQL), and the
// same tests run there instead, each in a schema of its own that is dropped
// when the test ends. PostgreSQL wins when both are set.
package dbtest

import (
	"context"
	"database/sql"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/developers-homelab/qalum/internal/db"
)

// PostgresEnv names the environment variable that switches a run to PostgreSQL.
const PostgresEnv = "QALUM_TEST_POSTGRES_URL"

// MySQLEnv names the environment variable that switches a run to MySQL.
const MySQLEnv = "QALUM_TEST_MYSQL_URL"

var schemaSeq atomic.Int64

// Open returns a store on a new, empty database and closes it when the test
// ends. legacy is passed to db.Open and only matters for SQLite.
func Open(t testing.TB, legacy *db.Schema) *db.Store {
	t.Helper()
	ctx := context.Background()
	var s *db.Store
	var err error
	switch Backend() {
	case "postgres":
		s, err = db.OpenURL(ctx, PostgresURL(t))
	case "mysql":
		s, err = db.OpenURL(ctx, MySQLURL(t))
	default:
		s, err = db.Open(ctx, filepath.Join(t.TempDir(), "qalum.db"), legacy)
	}
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// Backend names the database Open will return: "postgres", "mysql" or "sqlite".
func Backend() string {
	switch {
	case postgresURL() != "":
		return "postgres"
	case mysqlURL() != "":
		return "mysql"
	}
	return "sqlite"
}

// UsingPostgres reports whether Open will return a PostgreSQL store.
func UsingPostgres() bool { return Backend() == "postgres" }

// uniqueName names a schema or database no other test can be using: go test
// runs packages as separate processes against the same server, and two of them
// can read the same clock tick (Windows' clock is coarse) for their first name,
// so the process id is part of it, not only the time and this process's count.
func uniqueName() string {
	return "t" + strconv.FormatInt(time.Now().UnixNano(), 36) + "_" + strconv.Itoa(os.Getpid()) + "_" +
		strconv.FormatInt(schemaSeq.Add(1), 10)
}

// PostgresURL creates an empty schema of its own in the database named by
// QALUM_TEST_POSTGRES_URL and returns a URL whose connections use it, for a
// test that opens, closes and reopens the database itself. The schema is
// dropped when the test ends. It skips the test when no PostgreSQL is
// configured.
func PostgresURL(t testing.TB) string {
	t.Helper()
	raw := postgresURL()
	if raw == "" {
		t.Skipf("%s is not set", PostgresEnv)
	}
	ctx := context.Background()
	name := uniqueName()

	admin, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatalf("postgres admin connection: %v", err)
	}
	if _, err := admin.ExecContext(ctx, `CREATE SCHEMA `+name); err != nil {
		_ = admin.Close()
		t.Fatalf("create schema %s: %v", name, err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), `DROP SCHEMA `+name+` CASCADE`)
		_ = admin.Close()
	})

	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %s: %v", PostgresEnv, err)
	}
	q := u.Query()
	q.Set("search_path", name)
	u.RawQuery = q.Encode()
	return u.String()
}

// MySQLURL creates an empty database of its own on the server named by
// QALUM_TEST_MYSQL_URL and returns a URL that connects to it. The database
// is dropped when the test ends. It skips the test when no MySQL is configured.
func MySQLURL(t testing.TB) string {
	t.Helper()
	raw := mysqlURL()
	if raw == "" {
		t.Skipf("%s is not set", MySQLEnv)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %s: %v", MySQLEnv, err)
	}
	cfg := mysql.NewConfig()
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.Net = "tcp"
	port := u.Port()
	if port == "" {
		port = "3306"
	}
	cfg.Addr = net.JoinHostPort(u.Hostname(), port)

	name := uniqueName()
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatalf("mysql admin connection: %v", err)
	}
	if _, err := admin.ExecContext(context.Background(),
		"CREATE DATABASE `"+name+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"); err != nil {
		_ = admin.Close()
		t.Fatalf("create database %s: %v", name, err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP DATABASE `"+name+"`")
		_ = admin.Close()
	})
	u.Path = "/" + name
	return u.String()
}

func postgresURL() string { return strings.TrimSpace(os.Getenv(PostgresEnv)) }

func mysqlURL() string { return strings.TrimSpace(os.Getenv(MySQLEnv)) }
