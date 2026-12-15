//go:build integration

package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/transport/console"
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
	const runtimePassword = "regression-only'\\; password"
	runtimeTarget := *target
	runtimeTarget.User = url.UserPassword(runtimeRole, runtimePassword)
	runtimeURL := runtimeTarget.String()
	migrate := func(runtimeURL string) error {
		if binary := os.Getenv("QALUM_TEST_SERVER_BINARY"); binary != "" {
			cmd := exec.CommandContext(ctx, binary, "-migrate")
			cmd.Env = append(os.Environ(), "QALUM_SERVER_CONFIG=", "QALUM__DATABASE__URL="+cfg.Database.URL, "QALUM_MIGRATION_RUNTIME_URL="+runtimeURL)
			if output, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("migrator process: %w: %s", err, output)
			}
			return nil
		}
		return MigrateDatabase(ctx, cfg, runtimeURL)
	}
	if err := migrate(runtimeURL); err != nil {
		t.Fatalf("administrator migration: %v", err)
	}
	// An existing role retains its password even when deployment defaults change.
	runtimeTarget.User = url.UserPassword(runtimeRole, "must-not-reset-existing-password")
	if err := migrate(runtimeTarget.String()); err != nil {
		t.Fatalf("idempotent migration: %v", err)
	}
	adminTarget, err := foundation.OpenDatabase(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer adminTarget.Close()
	err = foundation.CheckMigrations(ctx, adminTarget.SQL, adminTarget.Dialect, modules.AllMigrations(adminTarget.Dialect.Engine)...)
	if err == nil || !strings.Contains(err.Error(), "non-administrator app role") {
		t.Fatalf("administrator allowed as runtime: %v", err)
	}
	cfg.Database.URL = runtimeURL
	runtimeDB, err := foundation.OpenDatabase(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer runtimeDB.Close()
	if err := foundation.CheckMigrations(ctx, runtimeDB.SQL, runtimeDB.Dialect, modules.AllMigrations(runtimeDB.Dialect.Engine)...); err != nil {
		t.Fatalf("read-only compatibility: %v", err)
	}
	// A higher application version cannot hide the new framework index migration.
	if _, err := adminTarget.SQL.ExecContext(ctx, "UPDATE pangolin.goose_db_version SET is_applied=false WHERE version_id=4930001"); err != nil {
		t.Fatal(err)
	}
	if err := foundation.CheckMigrations(ctx, runtimeDB.SQL, runtimeDB.Dialect, modules.AllMigrations(runtimeDB.Dialect.Engine)...); err == nil || !strings.Contains(err.Error(), "4930001") {
		t.Fatalf("missing framework migration accepted: %v", err)
	}
	var applied bool
	if err := adminTarget.SQL.QueryRowContext(ctx, "SELECT is_applied FROM pangolin.goose_db_version WHERE version_id=4930001 ORDER BY id DESC LIMIT 1").Scan(&applied); err != nil || applied {
		t.Fatalf("runtime compatibility check changed the ledger: %v, %v", applied, err)
	}
	if _, err := adminTarget.SQL.ExecContext(ctx, "UPDATE pangolin.goose_db_version SET is_applied=true WHERE version_id=4930001"); err != nil {
		t.Fatal(err)
	}
	var checksum string
	if err := adminTarget.SQL.QueryRowContext(ctx, "SELECT sha256 FROM pangolin.migration_checksums WHERE version_id=4930001").Scan(&checksum); err != nil {
		t.Fatal(err)
	}
	if _, err := adminTarget.SQL.ExecContext(ctx, "UPDATE pangolin.migration_checksums SET sha256=$1 WHERE version_id=4930001", strings.Repeat("0", 64)); err != nil {
		t.Fatal(err)
	}
	if err := foundation.CheckMigrations(ctx, runtimeDB.SQL, runtimeDB.Dialect, modules.AllMigrations(runtimeDB.Dialect.Engine)...); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("modified migration checksum accepted: %v", err)
	}
	if _, err := adminTarget.SQL.ExecContext(ctx, "UPDATE pangolin.migration_checksums SET sha256=$1 WHERE version_id=4930001", checksum); err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []string{"CREATE TABLE public.must_not_create(id int)", "CREATE ROLE must_not_create", "UPDATE pangolin.migration_checksums SET sha256='forbidden' WHERE version_id=4930001"} {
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
	app, err := NewApp(ctx, config.ResolvedOf(cfg), "migration-test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("least-privilege server bootstrap: %v", err)
	}
	defer app.Close()
	// Exercise the production BFF and real PostgreSQL permission checks.
	h := (&console.Handler{Access: app.root.Contracts.Access}).Routes()
	login := func(username string) (string, accesscontracts.Account) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": username, "password": cfg.Seed.Password})
		req := httptest.NewRequest(http.MethodPost, "/v1/console/auth/login", strings.NewReader(string(body))).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("login: status %d", res.Code)
		}
		var session struct {
			AccessToken string `json:"access_token"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &session); err != nil {
			t.Fatal(err)
		}
		account, _, err := app.root.Contracts.Access.VerifyAccessToken(ctx, session.AccessToken)
		if err != nil {
			t.Fatal(err)
		}
		return session.AccessToken, account
	}
	adminToken, adminAccount := login(cfg.Seed.Username)
	check := func(token, path string, status int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != status {
			t.Errorf("%s: status %d, want %d: %s", path, res.Code, status, res.Body.String())
		}
	}
	for _, path := range []string{"/v1/console/admin/audit/events", "/v1/console/admin/audit/verify", "/v1/console/admin/audit/export"} {
		check(adminToken, path, http.StatusOK)
	}
	member, err := app.root.Contracts.Access.CreateAccount(ctx, adminAccount.ID, accesscontracts.CreateAccountRequest{
		Username: "postgres-member", Password: cfg.Seed.Password, Roles: []string{foundation.RoleUser}, Status: accesscontracts.StatusActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	memberToken, _ := login(member.Username)
	issued, err := app.root.Contracts.Access.CreateAPIKey(ctx, member.ID, "v080-creator-bound", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.root.Contracts.Verifier.VerifyAPIKey(ctx, issued.Secret); err != nil {
		t.Fatalf("creator-bound key: %v", err)
	}
	check(memberToken, "/v1/console/me/apikeys", http.StatusOK)
	check(memberToken, "/v1/console/admin/audit/events", http.StatusForbidden)
	if err := app.root.Contracts.Access.GrantRole(ctx, adminAccount.ID, member.ID, foundation.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	check(memberToken, "/v1/console/admin/audit/events", http.StatusOK)
	if err := app.root.Contracts.Access.RevokeRole(ctx, adminAccount.ID, member.ID, foundation.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	check(memberToken, "/v1/console/admin/audit/events", http.StatusForbidden)
	// A direct deny must still take precedence over the administrator role.
	sysCtx, err := app.stack.BindSystem(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return app.stack.PolicyStore.SetGrant(work, policy.Grant{Scope: foundation.HostScopeRef, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{Kind: "user", ID: member.ID}), Permission: foundation.PermTunnelsRead, Decision: policy.Deny})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.root.Contracts.Verifier.VerifyAPIKey(ctx, issued.Secret); !errors.Is(err, accesscontracts.ErrForbidden) {
		t.Fatalf("key retained withdrawn creator authority: %v", err)
	}
	if err := app.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return app.stack.PolicyStore.SetGrant(work, policy.Grant{
			Scope: foundation.HostScopeRef, Provider: policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(scope.PrincipalRef{Kind: "user", ID: adminAccount.ID}),
			Permission:  foundation.PermAuditRead, Decision: policy.Deny,
		})
	}); err != nil {
		t.Fatal(err)
	}
	check(adminToken, "/v1/console/admin/audit/events", http.StatusForbidden)
	// API startup must not acquire DDL rights or change role attributes.
	var elevated bool
	if err := admin.SQL.QueryRowContext(ctx, "SELECT rolsuper OR rolcreaterole OR rolcreatedb OR rolbypassrls FROM pg_roles WHERE rolname=$1", runtimeRole).Scan(&elevated); err != nil {
		t.Fatal(err)
	}
	if elevated {
		t.Fatal("runtime gained administrative privileges")
	}
}
