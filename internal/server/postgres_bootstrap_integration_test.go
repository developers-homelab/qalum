//go:build integration

package server_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules"
)

func TestPostgresAdministratorMigratesAndRuntimeCannotDDL(t *testing.T) {
	adminURL := os.Getenv("QALUM_TEST_POSTGRES_ADMIN_URL")
	if adminURL == "" {
		t.Skip("set QALUM_TEST_POSTGRES_ADMIN_URL for an isolated PostgreSQL test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := foundation.OpenDatabaseURL(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	entropy := make([]byte, 8)
	if _, err := rand.Read(entropy); err != nil {
		t.Fatal(err)
	}
	name := "qalum_migration_test_" + hex.EncodeToString(entropy)
	runtimeRole := name + "_app"
	if _, err := admin.SQL.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.SQL.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_, _ = admin.SQL.ExecContext(context.Background(), "DROP ROLE IF EXISTS "+runtimeRole)
	})
	target, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	target.Path = "/" + name
	cfg := config.Default()
	cfg.Database.URL = target.String()
	if err := server.MigrateDatabase(ctx, cfg); err != nil {
		t.Fatalf("administrator migration: %v", err)
	}
	if err := server.MigrateDatabase(ctx, cfg); err != nil {
		t.Fatalf("idempotent migration: %v", err)
	}
	adminTarget, err := foundation.OpenDatabase(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	err = foundation.CheckMigrations(ctx, adminTarget.SQL, adminTarget.Dialect, modules.AllMigrations(adminTarget.Dialect.Engine)...)
	_ = adminTarget.Close()
	if err == nil || !strings.Contains(err.Error(), "non-administrator app role") {
		t.Fatalf("administrator allowed as runtime: %v", err)
	}
	if _, err := admin.SQL.ExecContext(ctx, "CREATE ROLE "+runtimeRole+" LOGIN PASSWORD 'regression-only' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.SQL.ExecContext(ctx, "GRANT pangolin_app TO "+runtimeRole); err != nil {
		t.Fatal(err)
	}
	target.User = url.UserPassword(runtimeRole, "regression-only")
	cfg.Database.URL = target.String()
	runtimeDB, err := foundation.OpenDatabase(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer runtimeDB.Close()
	if err := foundation.CheckMigrations(ctx, runtimeDB.SQL, runtimeDB.Dialect, modules.AllMigrations(runtimeDB.Dialect.Engine)...); err != nil {
		t.Fatalf("read-only compatibility: %v", err)
	}
	for _, ddl := range []string{"CREATE TABLE public.must_not_create(id int)", "CREATE ROLE must_not_create"} {
		if _, err := runtimeDB.SQL.ExecContext(ctx, ddl); err == nil {
			t.Fatalf("runtime unexpectedly allowed %s", ddl)
		}
	}
	cfg.Server.DataDir = t.TempDir()
	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Server.AdminListen = "127.0.0.1:0"
	cfg.Server.DebugListen = ""
	cfg.Control.Host = "control.example.test"
	cfg.Seed.Username = "migration-test-admin"
	cfg.Seed.Password = "regression-only-password"
	app, err := server.NewApp(ctx, config.ResolvedOf(cfg), "migration-test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("least-privilege server bootstrap: %v", err)
	}
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	// API startup must not acquire DDL rights or change role attributes.
	var elevated bool
	if err := admin.SQL.QueryRowContext(ctx, "SELECT rolsuper OR rolcreaterole OR rolcreatedb OR rolbypassrls FROM pg_roles WHERE rolname=$1", runtimeRole).Scan(&elevated); err != nil {
		t.Fatal(err)
	}
	if elevated {
		t.Fatal("runtime gained administrative privileges")
	}
}
