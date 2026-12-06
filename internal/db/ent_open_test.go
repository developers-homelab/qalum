//go:build integration

package db

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/db/ent/permissiongrant"
	"github.com/developers-homelab/qalum/internal/db/ent/serversecret"
	"github.com/developers-homelab/qalum/internal/identity"
)

func openFresh(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "qalum.db"), nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestOpenCreatesTheSchemaAtTheCurrentVersion(t *testing.T) {
	s := openFresh(t)
	got, err := s.CurrentVersion(context.Background())
	if err != nil || got != SchemaVersion {
		t.Fatalf("version = (%d, %v), want %d", got, err, SchemaVersion)
	}
}

// The model and the database must agree after Open: a second plan is empty. A
// non-empty plan means the Ent schema changed without Open creating it, which
// is the drift SchemaVersion exists to catch.
func TestOpenLeavesNothingForASecondMigrationToDo(t *testing.T) {
	s := openFresh(t)
	var plan bytes.Buffer
	if err := s.Ent.Schema.WriteTo(context.Background(), &plan); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(plan.String()) != "" {
		t.Fatalf("schema drift after Open:\n%s", plan.String())
	}
}

func TestOpenSeedsTheShippedRolesAndPermissions(t *testing.T) {
	s := openFresh(t)
	ctx := context.Background()
	roles, _ := s.Ent.Role.Query().Count(ctx)
	grants, _ := s.Ent.PermissionGrant.Query().Count(ctx)
	if want := len(identity.BuiltinRoleGrants()); roles != 2 || grants != want {
		t.Fatalf("roles=%d grants=%d, want 2/%d", roles, grants, want)
	}
	// The admin role holds every definition.
	admin, _ := s.Ent.PermissionGrant.Query().
		Where(permissiongrant.Provider(identity.ProviderRole), permissiongrant.ProviderKey(identity.RoleAdmin)).Count(ctx)
	if admin != len(identity.PermissionDefinitions()) {
		t.Fatalf("admin holds %d grants, want every one of the %d definitions", admin, len(identity.PermissionDefinitions()))
	}
}

// Reopening must not undo an operator's edit to a shipped role.
func TestReopeningDoesNotReseedARevokedPermission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()
	s, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ent.PermissionGrant.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s, err = Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, _ := s.Ent.PermissionGrant.Query().Count(ctx); n != 0 {
		t.Fatalf("permission_grant has %d rows after reopen, want the operator's 0", n)
	}
}

// downgradeTo14 puts back what version 14 had instead of permission_grant:
// the permission table and role_permission, as Ent created them, holding the
// shipped roles' links as they were then. Nothing else changed between 14 and
// 15; version 16 only adds remote:enable.
func downgradeTo14(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	for _, stmt := range []string{
		`DROP TABLE permission_grant`,
		`CREATE TABLE permission (name text NOT NULL, description text NOT NULL DEFAULT '', PRIMARY KEY (name))`,
		`CREATE TABLE role_permission (id integer PRIMARY KEY AUTOINCREMENT, role_name text NOT NULL, permission_name text NOT NULL)`,
		`CREATE UNIQUE INDEX uq_role_permission ON role_permission (role_name, permission_name)`,
	} {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	// remote:enable came with version 16; a version 14 database never had it.
	for _, d := range identity.PermissionDefinitions() {
		if d.Name == identity.PermRemoteEnable {
			continue
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO permission (name) VALUES (?)`, string(d.Name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, g := range identity.BuiltinRoleGrants() {
		if g.Permission == identity.PermRemoteEnable {
			continue
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO role_permission (role_name, permission_name) VALUES (?, ?)`,
			g.ProviderKey, string(g.Permission)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.setVersion(ctx, 14); err != nil {
		t.Fatal(err)
	}
}

// holdsGrant reports whether role holds perm under the role provider.
func holdsGrant(t *testing.T, s *Store, role, perm string) bool {
	t.Helper()
	n, err := s.Ent.PermissionGrant.Query().Where(
		permissiongrant.Permission(perm),
		permissiongrant.Provider(identity.ProviderRole),
		permissiongrant.ProviderKey(role),
	).Count(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// Version 15 replaces role_permission with permission_grant (AUTH-070). Every
// link a version 14 database holds becomes a grant under the role provider --
// a role the operator defined included -- and both old tables are gone.
func TestUpgradingFrom14CarriesEveryRoleLinkOverAsAGrant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()
	s, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	downgradeTo14(t, s)
	for _, stmt := range []string{
		`INSERT INTO role (name, description, builtin) VALUES ('auditor', 'Reads the trail', false)`,
		`INSERT INTO role_permission (role_name, permission_name) VALUES ('auditor', 'audit:read'), ('auditor', 'audit:export')`,
	} {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = s.Close()

	s, err = Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("Open a version 14 database: %v", err)
	}
	defer s.Close()
	if got, err := s.CurrentVersion(ctx); err != nil || got != SchemaVersion {
		t.Fatalf("version = (%d, %v), want %d", got, err, SchemaVersion)
	}
	for _, perm := range []string{"audit:read", "audit:export"} {
		if !holdsGrant(t, s, "auditor", perm) {
			t.Errorf("the operator's auditor role lost %s in the upgrade", perm)
		}
	}
	if n, _ := s.Ent.PermissionGrant.Query().Count(ctx); n != len(identity.BuiltinRoleGrants())+2 {
		t.Errorf("permission_grant has %d rows, want the %d shipped grants and the auditor's 2", n, len(identity.BuiltinRoleGrants()))
	}
	for _, table := range []string{"role_permission", "permission"} {
		if has, err := s.tableExists(ctx, table); err != nil || has {
			t.Errorf("table %s after the upgrade: (%v, %v), want it dropped", table, has, err)
		}
	}
	var plan bytes.Buffer
	if err := s.Ent.Schema.WriteTo(ctx, &plan); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(plan.String()) != "" {
		t.Fatalf("schema drift after the upgrade:\n%s", plan.String())
	}
}

// Version 16 splits Remote's permission (RM-003): remote:enable pairs and holds
// the channel, remote:use operates from the console. A version 15 database
// holds remote:use only; opening it gives both built-in roles remote:enable,
// so nobody's Remote stops working on the upgrade.
func TestUpgradingFrom15GivesTheBuiltInRolesRemoteEnable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()
	s, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ent.PermissionGrant.Delete().Where(permissiongrant.Permission("remote:enable")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.setVersion(ctx, 15); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("Open a version 15 database: %v", err)
	}
	defer s.Close()
	for _, role := range []string{identity.RoleAdmin, identity.RoleUser} {
		if !holdsGrant(t, s, role, "remote:enable") || !holdsGrant(t, s, role, "remote:use") {
			t.Errorf("%s does not hold remote:enable and remote:use after the upgrade", role)
		}
	}
}

// Version 19 adds remote:configure (RM-080). A version 18 database does not
// hold it; opening it gives it to admin and not to user.
func TestUpgradingFrom18GivesAdminRemoteConfigure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()
	s, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ent.PermissionGrant.Delete().Where(permissiongrant.Permission("remote:configure")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.setVersion(ctx, 18); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("Open a version 18 database: %v", err)
	}
	defer s.Close()
	if !holdsGrant(t, s, identity.RoleAdmin, "remote:configure") {
		t.Error("admin does not hold remote:configure after the upgrade")
	}
	if holdsGrant(t, s, identity.RoleUser, "remote:configure") {
		t.Error("the user role was given remote:configure")
	}
}

// A migration that stopped after the carry-over but before role_permission was
// dropped is finished by the next start, which carries the same rows over a
// second time without failing on them.
func TestACarryOverThatStoppedHalfWayIsFinishedByTheNextOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()
	s, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	downgradeTo14(t, s)
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO role_permission (role_name, permission_name) VALUES ('user', 'audit:read')`); err != nil {
		t.Fatal(err)
	}
	// The first half of a migration: the new table, the carry-over, and then
	// nothing -- version 14 is still recorded and both old tables are there.
	if err := s.Ent.Schema.Create(ctx, s.migrateOptions()...); err != nil {
		t.Fatal(err)
	}
	if err := s.carryOverRolePermissions(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("Open after a half-finished migration: %v", err)
	}
	defer s.Close()
	if got, _ := s.CurrentVersion(ctx); got != SchemaVersion {
		t.Fatalf("version = %d, want %d", got, SchemaVersion)
	}
	if !holdsGrant(t, s, identity.RoleUser, "audit:read") {
		t.Error("the link carried over before the stop is gone")
	}
	if has, _ := s.tableExists(ctx, "role_permission"); has {
		t.Error("role_permission survived the finished migration")
	}
}

func TestOpenRefusesAFutureSchemaVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()
	s, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setVersion(ctx, SchemaVersion+1); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := Open(ctx, path, nil); err == nil || !strings.Contains(err.Error(), "ID-019") {
		t.Fatalf("Open on a newer schema: err = %v, want a refusal citing ID-019", err)
	}
}

// AUTH-063. A foreign key onto principal was the reason deleting a user
// answered 500: a tunnel credential is revoked and not deleted, so the row
// outlives the principal and DELETE FROM principal always violated the
// constraint -- and it failed only after the tunnels had been closed.
func TestTunnelCredentialsHaveNoForeignKeyOntoPrincipal(t *testing.T) {
	s := openFresh(t)
	for _, table := range []string{"device_key", "api_key"} {
		var n int
		if err := s.DB.QueryRow(`SELECT count(*) FROM pragma_foreign_key_list(?)`, table).Scan(&n); err != nil {
			t.Fatalf("pragma_foreign_key_list(%s): %v", table, err)
		}
		if n != 0 {
			t.Errorf("%s has %d foreign key(s); AUTH-063 forbids one onto principal", table, n)
		}
	}
}

// Version 12 drops the credential table of the `pth_` model AUTH-001 replaced,
// and the signing key of the device flow AUTH-010 removed. A version 11
// database still has both, next to everything else; upgrading takes those two
// away and leaves the rest as it was -- including the secrets still in use.
func TestUpgradingDropsTheReplacedCredentialTableAndNothingElse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()
	s, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The table as version 11 created it, holding one credential.
	for _, stmt := range []string{
		`CREATE TABLE credential (id TEXT PRIMARY KEY, principal_id TEXT NOT NULL, secret_hash TEXT NOT NULL,
			label TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, last_used_at TEXT, revoked_at TEXT)`,
		`CREATE INDEX idx_credential_principal ON credential (principal_id)`,
		`INSERT INTO credential (id, principal_id, secret_hash, created_at) VALUES ('c1', 'p1', 'h', '2026-08-01T00:00:00Z')`,
	} {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.Ent.Principal.Create().SetID("p1").SetIssuer("local").SetSubject("alice").
		SetCreatedAt("2026-08-01T00:00:00Z").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Ent.ServerSecret.Create().SetID("deviceflow_cookie_key").SetValue([]byte("old")).
		SetCreatedAt("2026-08-01T00:00:00Z").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	jwtKey, err := s.SecretKey(ctx, SecretConsoleJWTKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setVersion(ctx, 11); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("Open a version 11 database: %v", err)
	}
	defer s.Close()
	if got, err := s.CurrentVersion(ctx); err != nil || got != SchemaVersion {
		t.Fatalf("version = (%d, %v), want %d", got, err, SchemaVersion)
	}
	if has, err := s.tableExists(ctx, "credential"); err != nil || has {
		t.Fatalf("credential table still there after the upgrade: (%v, %v)", has, err)
	}
	if p, err := s.Ent.Principal.Get(ctx, "p1"); err != nil || p.Subject != "alice" {
		t.Fatalf("the principal did not survive the upgrade: (%v, %v)", p, err)
	}
	if roles, _ := s.Ent.Role.Query().Count(ctx); roles != 2 {
		t.Fatalf("roles = %d after the upgrade, want the 2 shipped", roles)
	}
	if n, err := s.Ent.ServerSecret.Query().Where(serversecret.IDEQ("deviceflow_cookie_key")).Count(ctx); err != nil || n != 0 {
		t.Fatalf("deviceflow_cookie_key rows after the upgrade = (%d, %v), want none", n, err)
	}
	if again, err := s.SecretKey(ctx, SecretConsoleJWTKey); err != nil || !bytes.Equal(again, jwtKey) {
		t.Fatalf("the console signing key changed across the upgrade (err %v): every session would be logged out", err)
	}
}

// Version 14 added Qalum Remote: remote_device and the Remote setting. A
// version 13 database has neither. Opening it adds remote_device, leaves every
// existing account with no Remote value of its own -- so the system default,
// deny on a new installation, decides for it (RM-001) -- and seeds the
// permissions (RM-003), while the rows it had stay as they were.
func TestUpgradingFrom13AddsRemoteAndKeepsEverything(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()
	s, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Back to what version 13 created, holding one account.
	downgradeTo14(t, s)
	for _, stmt := range []string{
		`DROP TABLE remote_device`,
		`DELETE FROM role_permission WHERE permission_name IN ('remote:use', 'remote:manage')`,
		`DELETE FROM permission WHERE name IN ('remote:use', 'remote:manage')`,
		`INSERT INTO principal (id, issuer, subject, display_name, email, email_verified, status, is_admin, created_at)
			VALUES ('p1', 'local', 'alice', 'Alice', '', false, 'active', false, '2026-08-01T00:00:00Z')`,
	} {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.setVersion(ctx, 13); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("Open a version 13 database: %v", err)
	}
	defer s.Close()
	if got, err := s.CurrentVersion(ctx); err != nil || got != SchemaVersion {
		t.Fatalf("version = (%d, %v), want %d", got, err, SchemaVersion)
	}
	if has, err := s.tableExists(ctx, "remote_device"); err != nil || !has {
		t.Errorf("table remote_device after the upgrade: (%v, %v)", has, err)
	}
	p, err := s.Ent.Principal.Get(ctx, "p1")
	if err != nil || p.Subject != "alice" || p.DisplayName != "Alice" {
		t.Fatalf("the account did not survive the upgrade: (%v, %v)", p, err)
	}
	if n, _ := s.Ent.SettingValue.Query().Count(ctx); n != 0 {
		t.Errorf("setting_value has %d rows: an existing account follows the default with no value of its own", n)
	}
	for role, want := range map[string][]string{"admin": {"remote:enable", "remote:use", "remote:manage"}, "user": {"remote:enable", "remote:use"}} {
		for _, perm := range want {
			if !holdsGrant(t, s, role, perm) {
				t.Errorf("%s does not hold %s after the upgrade", role, perm)
			}
		}
	}
	if holdsGrant(t, s, "user", "remote:manage") {
		t.Error("the user role was given remote:manage")
	}
	var plan bytes.Buffer
	if err := s.Ent.Schema.WriteTo(ctx, &plan); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(plan.String()) != "" {
		t.Fatalf("schema drift after the upgrade:\n%s", plan.String())
	}
}

func TestOpenDoesNotInstallAuditTriggers(t *testing.T) {
	s := openFresh(t)
	var n int
	if err := s.DB.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='trigger'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("triggers = (%d, %v), want none", n, err)
	}
}

// Version 17 moves the stored settings into setting_value
// (DESIGN.qalum-settings.md): remote.default becomes remote.access's
// global value, an account's own allow or deny its user value, a confirmation
// that is on likewise, and server_setting is dropped. Values equal to the
// built-in defaults are not carried, as ABP's setting manager would not store
// them. The admin role gains the two grant-management permissions.
func TestUpgradingFrom16CarriesTheStoredSettingsIntoSettingValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	ctx := context.Background()
	s, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`DROP TABLE setting_value`,
		`CREATE TABLE server_setting ("key" text NOT NULL, value text NOT NULL DEFAULT '', updated_at text NOT NULL, updated_by text NOT NULL DEFAULT '', PRIMARY KEY ("key"))`,
		`INSERT INTO server_setting ("key", value, updated_at) VALUES ('remote.default', 'allow', '2026-11-01T00:00:00Z')`,
		`ALTER TABLE principal ADD COLUMN device_login_confirmation bool NOT NULL DEFAULT false`,
		`ALTER TABLE principal ADD COLUMN remote_access text NOT NULL DEFAULT 'follow'`,
		`INSERT INTO principal (id, issuer, subject, display_name, email, email_verified, status, is_admin, created_at, device_login_confirmation, remote_access)
			VALUES ('p1', 'local', 'alice', 'Alice', '', false, 'active', false, '2026-08-01T00:00:00Z', true, 'deny'),
			       ('p2', 'local', 'bob', 'Bob', '', false, 'active', false, '2026-08-01T00:00:00Z', false, 'follow'),
			       ('p3', 'local', 'carol', 'Carol', '', false, 'active', false, '2026-08-01T00:00:00Z', false, 'allow')`,
		`DELETE FROM permission_grant WHERE permission IN ('roles.permissions:write', 'users.permissions:write')`,
	} {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.setVersion(ctx, 16); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("Open a version 16 database: %v", err)
	}
	defer s.Close()
	rows, err := s.Ent.SettingValue.Query().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Name+"|"+r.Provider+"|"+r.ProviderKey] = r.Value
	}
	want := map[string]string{
		"remote.access|global|":                    "allow",
		"remote.access|user|p1":                    "deny",
		"remote.access|user|p3":                    "allow",
		"identity.deviceLoginConfirmation|user|p1": "true",
	}
	if len(got) != len(want) {
		t.Errorf("setting_value = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if has, _ := s.tableExists(ctx, "server_setting"); has {
		t.Error("server_setting is still there")
	}
	for _, perm := range []string{"roles.permissions:write", "users.permissions:write"} {
		if !holdsGrant(t, s, "admin", perm) {
			t.Errorf("admin does not hold %s after the upgrade", perm)
		}
		if holdsGrant(t, s, "user", perm) {
			t.Errorf("the user role was given %s", perm)
		}
	}
}
