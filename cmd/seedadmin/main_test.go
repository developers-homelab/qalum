//go:build integration

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules"
	"github.com/developers-homelab/qalum/internal/server/modules/access"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

// capture runs the tool with args, returning stdout and stderr. The tool takes
// *os.File so it can write to real pipes; tests read them back.
func capture(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	runErr := run(args, outW, errW)
	_ = outW.Close()
	_ = errW.Close()

	var out, errb strings.Builder
	buf := make([]byte, 4096)
	for _, pair := range []struct {
		f *os.File
		b *strings.Builder
	}{{outR, &out}, {errR, &errb}} {
		for {
			n, rerr := pair.f.Read(buf)
			if n > 0 {
				pair.b.Write(buf[:n])
			}
			if rerr != nil {
				break
			}
		}
		_ = pair.f.Close()
	}
	return out.String(), errb.String(), runErr
}

func TestSeedAdminCreatesAnAdministratorAndIssuesNoTunnelCredential(t *testing.T) {
	// AUTH-001: a password signs into the console; opening a tunnel needs a
	// device key, which the machine that wants one produces for itself. This
	// tool used to hand out a `pth_` credential as well, which is the model
	// the redesign replaced.
	dbPath := filepath.Join(t.TempDir(), "qalum.db")
	out, errOut, err := capture(t, "-db", dbPath)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out, "username   admin") {
		t.Fatalf("stdout = %q, want the username reported", out)
	}
	if !strings.Contains(out, "roles      admin, user") {
		t.Fatalf("stdout = %q, want the granted roles reported", out)
	}
	if strings.Contains(out, "pth_") || strings.Contains(out, "pthk_") {
		t.Fatalf("stdout = %q; a tunnel credential was issued (AUTH-001)", out)
	}
	// And it points at the ordinary path, so nobody reaches for this tool by
	// default.
	if !strings.Contains(errOut, "seed:") {
		t.Errorf("stderr = %q, want it to name the seed: configuration block", errOut)
	}
}

func TestSeedAdminAcceptsTheDataDirectory(t *testing.T) {
	// server.dataDir names a directory, so passing it straight through must
	// work; requiring the operator to append the filename is a trap.
	dir := t.TempDir()
	out, _, err := capture(t, "-db", dir)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out, filepath.Join(dir, "qalum.db")) {
		t.Fatalf("stdout = %q, want the resolved database path", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "qalum.db")); err != nil {
		t.Fatalf("database not created in the data directory: %v", err)
	}
}

func TestSeedAdminGeneratesAPasswordRatherThanShippingOne(t *testing.T) {
	// A fixed default password ends up in every deployment that followed the
	// quick start, so an unset -password must produce a fresh one and print it.
	dir1, dir2 := t.TempDir(), t.TempDir()
	out1, _, err := capture(t, "-db", dir1)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	out2, _, err := capture(t, "-db", dir2)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	pw1, pw2 := fieldValue(out1, "password"), fieldValue(out2, "password")
	if pw1 == "" || pw2 == "" {
		t.Fatalf("password not printed:\n%s\n%s", out1, out2)
	}
	if pw1 == pw2 {
		t.Fatalf("both runs produced the same password %q", pw1)
	}
	if len(pw1) < 24 {
		t.Fatalf("password %q is too short to be worth generating", pw1)
	}
}

func TestSeedAdminKeepsAnExplicitPasswordOutOfTheOutput(t *testing.T) {
	// The operator already knows a password they supplied; echoing it only
	// widens where it lands.
	dir := t.TempDir()
	out, _, err := capture(t, "-db", dir, "-password", "correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.Contains(out, "correct-horse-battery-staple") {
		t.Fatalf("stdout = %q, want the supplied password not echoed", out)
	}
}

func TestSeedAdminIsRerunnable(t *testing.T) {
	// Re-running resets the password rather than failing, so a forgotten one
	// is recoverable on a database whose server will not start.
	dir := t.TempDir()
	if _, _, err := capture(t, "-db", dir); err != nil {
		t.Fatalf("first run: %v", err)
	}
	out, _, err := capture(t, "-db", dir)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if fieldValue(out, "password") == "" {
		t.Fatalf("stdout = %q, want a fresh password", out)
	}
}

func fieldValue(out, key string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, key) {
			return strings.TrimSpace(strings.TrimPrefix(line, key))
		}
	}
	return ""
}

// AUTH-070: administrative authorisation is a permission that comes from a
// role. This tool exists to give a fresh deployment an administrator, and an
// account without the role is an ordinary user however it is named.
func TestSeedAdminGrantsTheAdminRole(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := capture(t, "-db", dir); err != nil {
		t.Fatalf("seedadmin: %v", err)
	}

	svc := openSeeded(t, filepath.Join(dir, "qalum.db"))
	accounts, err := svc.ListAccounts(context.Background(), accesscontracts.StatusActive)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	var p *accesscontracts.Account
	for i := range accounts {
		if accounts[i].Username == "admin" {
			p = &accounts[i]
			break
		}
	}
	if p == nil {
		t.Fatalf("seeded account admin not found in %+v", accounts)
	}
	if p.Status != accesscontracts.StatusActive {
		t.Fatalf("status = %q, want active", p.Status)
	}

	perms, err := svc.EffectivePermissions(context.Background(), p.ID)
	if err != nil {
		t.Fatalf("EffectivePermissions: %v", err)
	}
	for _, want := range []string{
		foundation.PermRolesAssign, foundation.PermUsersDelete, foundation.PermUsersApprove,
	} {
		if !perms[want] {
			t.Errorf("the seeded account does not hold %q; a fresh deployment would have no administrator", want)
		}
	}
}

// Re-running the tool must not demote the account.
func TestSeedAdminKeepsTheAdminRoleOnRerun(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := capture(t, "-db", dir); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if _, _, err := capture(t, "-db", dir); err != nil {
		t.Fatalf("second run: %v", err)
	}

	svc := openSeeded(t, filepath.Join(dir, "qalum.db"))
	accounts, err := svc.ListAccounts(context.Background(), accesscontracts.StatusActive)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	var p *accesscontracts.Account
	for i := range accounts {
		if accounts[i].Username == "admin" {
			p = &accounts[i]
			break
		}
	}
	if p == nil {
		t.Fatalf("seeded account admin not found")
	}
	perms, err := svc.EffectivePermissions(context.Background(), p.ID)
	if err != nil {
		t.Fatalf("EffectivePermissions: %v", err)
	}
	if !perms[foundation.PermRolesAssign] {
		t.Fatal("re-running seedadmin took the admin role away")
	}
}

// openSeeded reopens the database the tool wrote.
func openSeeded(t *testing.T, path string) accesscontracts.AccessService {
	t.Helper()
	stack, err := foundation.Open(context.Background(), foundation.Options{
		Config:          &config.Config{Control: config.ControlConfig{Host: "localhost"}},
		SQLitePath:      path,
		ExtraMigrations: modules.AllMigrations(dbport.EngineSQLite),
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = stack.Close() })
	svc, _, _, err := access.WireDirect(stack)
	if err != nil {
		t.Fatalf("WireDirect: %v", err)
	}
	return svc
}
