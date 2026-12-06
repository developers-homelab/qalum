// Command seedadmin provisions a single local administrator directly in the
// database.
//
// The ordinary way to get the first administrator is the `seed:` configuration
// block (AUTH-080), which needs no filesystem access to the server host and
// works through the same three configuration sources as everything else. This
// tool remains for the case that block cannot cover: a database whose server
// will not start, or one being prepared before its configuration exists.
//
// It opens the server's database directly, so it must be pointed at the same
// file the server uses: -db, or the directory named by server.dataDir.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/migrations"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "seedadmin:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr *os.File) error {
	fs := flag.NewFlagSet("seedadmin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPath := fs.String("db", "qalum.db", "path to the server database, or a directory containing qalum.db")
	user := fs.String("user", "admin", "local account username to create or update")
	password := fs.String("password", "", "password for the account; generated and printed when empty")
	if err := fs.Parse(args); err != nil {
		return err
	}

	path, err := resolveDBPath(*dbPath)
	if err != nil {
		return err
	}

	pw := *password
	generated := false
	if pw == "" {
		pw, err = generatePassword()
		if err != nil {
			return fmt.Errorf("generate password: %w", err)
		}
		generated = true
	}

	ctx := context.Background()
	schema, err := migrations.Schema()
	if err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	store, err := db.Open(ctx, path, schema)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer store.Close()

	ps := sqlitestore.NewPrincipalStore(store.Ent)
	pws := sqlitestore.NewPasswordStore(store.Ent)

	la := identity.NewLocalAccountService(ps, pws)
	p, err := la.CreateOrUpdateAccount(ctx, *user, pw, "Admin")
	if err != nil {
		return fmt.Errorf("create account: %w", err)
	}

	// AUTH-070: administration is authorised by permissions, which come from
	// roles. Granting the role is what makes this account an administrator;
	// there is no flag to set any more.
	roles := sqlitestore.NewRoleStore(store.Ent)
	for _, role := range []string{identity.RoleUser, identity.RoleAdmin} {
		if err := roles.GrantRole(ctx, p.ID, role, ""); err != nil {
			return fmt.Errorf("grant %s: %w", role, err)
		}
	}

	fmt.Fprintf(stdout, "database   %s\n", path)
	fmt.Fprintf(stdout, "username   %s\n", *user)
	// Stated in the output because -user can name an existing account, and
	// promoting someone is not something a tool should do silently.
	fmt.Fprintf(stdout, "roles      admin, user\n")
	if generated {
		fmt.Fprintf(stdout, "password   %s\n", pw)
	}
	// AUTH-001: no tunnel credential is issued here. A password signs into the
	// console; opening a tunnel needs a device key, which the machine that
	// wants one produces for itself.
	fmt.Fprintf(stderr, "\nSign in to the console with this password, then run `qalum login`\n"+
		"on each machine that needs a tunnel.\n\n"+
		"For an ordinary deployment prefer the seed: configuration block, which\n"+
		"needs no access to the server host:\n\n"+
		"    seed:\n      username: %s\n      password: \"...\"\n", *user)
	return nil
}

// resolveDBPath accepts either the database file or the directory holding it,
// so the value of server.dataDir can be passed straight through.
func resolveDBPath(p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("-db is empty")
	}
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		return filepath.Join(p, "qalum.db"), nil
	}
	return p, nil
}

// generatePassword returns a password with enough entropy that a seeded admin
// account is not a standing weakness. A fixed default would be worse than no
// default: it ends up in every deployment that followed the quick start.
func generatePassword() (string, error) {
	var b [20]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	enc := base32.NewEncoding("abcdefghijkmnpqrstuvwxyz23456789").WithPadding(base32.NoPadding)
	return strings.ToLower(enc.EncodeToString(b[:])), nil
}
