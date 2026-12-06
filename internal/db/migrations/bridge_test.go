//go:build integration

package migrations_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/migrations"
)

// A database written by the last hand-written release (V9) is taken over by
// Ent in place. These tests pin what that hand-over must not lose.

func buildV9(t *testing.T) (path string) {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "qalum.db")
	s, err := db.OpenLegacy(context.Background(), path, schema)
	if err != nil {
		t.Fatalf("OpenLegacy: %v", err)
	}
	for _, q := range []string{
		`INSERT INTO principal(id,issuer,subject,display_name,email,status,is_admin) VALUES
		 ('p1','local','alice','Alice','a@x','active',1),
		 ('p2','https://idp','bob','Bob','b@x','active',0),
		 ('p3','','','Carol','c@x','suspended',0)`,
		`INSERT INTO principal_role(principal_id,role_name) VALUES ('p1','admin'),('p1','user'),('p2','user')`,
		`INSERT INTO server_secret(name,value,created_at) VALUES ('k', X'0102030405','2026-01-01T00:00:00Z')`,
		`INSERT INTO audit_event(id,event_type,hash,prev_hash) VALUES ('e1','login','h1',NULL),('e2','login','h2','h1')`,
		`INSERT INTO console_session(id,principal_id,created_at,last_seen_at,expires_at) VALUES ('s1','p1','t','t','t')`,
		`INSERT INTO console_refresh(id,session_id,token_hash,issued_at) VALUES ('r1','s1','th','t')`,
	} {
		if _, err := s.DB.Exec(q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func tableCounts(t *testing.T, d *sql.DB) map[string]int {
	t.Helper()
	rows, err := d.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name <> 'schema_meta'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		names = append(names, n)
	}
	rows.Close()
	out := map[string]int{}
	for _, n := range names {
		var c int
		if err := d.QueryRow(fmt.Sprintf(`SELECT count(*) FROM "%s"`, n)).Scan(&c); err != nil {
			t.Fatal(err)
		}
		out[n] = c
	}
	return out
}

func indexNames(t *testing.T, d *sql.DB) map[string]bool {
	t.Helper()
	rows, err := d.Query(`SELECT name FROM sqlite_master WHERE type='index' AND sql IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		out[n] = true
	}
	return out
}

func TestEntTakesOverAV9DatabaseWithoutLosingRows(t *testing.T) {
	path := buildV9(t)
	before := tableCounts(t, rawDB(t, path))
	schema, _ := migrations.Schema()

	s, err := db.Open(context.Background(), path, schema)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if v, err := s.CurrentVersion(context.Background()); err != nil || v != db.SchemaVersion {
		t.Fatalf("version = (%d, %v), want %d", v, err, db.SchemaVersion)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	after := tableCounts(t, rawDB(t, path))
	// The tables meant to go: version 12 drops the credential table of the
	// `pth_` model AUTH-001 replaced, version 15 drops role_permission and
	// permission (AUTH-070), and version 17 drops server_setting, whose one
	// value moved into setting_value. Every other table keeps every row.
	for _, gone := range []string{"credential", "role_permission", "permission", "server_setting"} {
		if _, ok := after[gone]; ok {
			t.Errorf("the %s table survived the takeover", gone)
		}
	}
	delete(before, "credential")
	// Version 15 carries every role_permission link over into permission_grant
	// as a role grant; versions 14 and 16 add five for Qalum Remote
	// (RM-003): remote:use, remote:enable and remote:manage to admin,
	// remote:use and remote:enable to user; version 17 adds
	// roles.permissions:write and users.permissions:write to admin,
	// version 18 roles:write to admin, and version 19 remote:configure to
	// admin.
	before["permission_grant"] = before["role_permission"] + 5 + 2 + 1 + 1
	delete(before, "role_permission")
	delete(before, "permission")
	// The tables versions 14 and 17 add, which start empty. Nothing that was
	// there changes.
	before["remote_device"], before["setting_value"] = 0, 0
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("row counts changed:\n before=%v\n after =%v", before, after)
	}
}

func TestEntTakeoverKeepsEveryIndexAndTheirGuarantees(t *testing.T) {
	path := buildV9(t)
	d := rawDB(t, path)
	wantIdx := indexNames(t, d)
	delete(wantIdx, "sqlite_autoindex") // never listed (sql IS NOT NULL)
	// Dropped with its table by version 12 (see the row-count test above).
	delete(wantIdx, "idx_credential_principal")
	schema, _ := migrations.Schema()
	s, err := db.Open(context.Background(), path, schema)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	d2 := rawDB(t, path)
	got := indexNames(t, d2)
	for name := range wantIdx {
		if !got[name] {
			t.Errorf("index %s was lost in the takeover", name)
		}
	}
	ins := func(id, iss, sub string) error {
		_, err := d2.Exec(`INSERT INTO principal(id,issuer,subject,display_name,created_at) VALUES(?,?,?,'','t')`, id, iss, sub)
		return err
	}
	if err := ins("n1", "https://idp", "dup"); err != nil {
		t.Fatal(err)
	}
	if err := ins("n2", "https://idp", "dup"); err == nil {
		t.Error("duplicate (issuer, subject) accepted: idx_principal_is is not enforced")
	}
	if err := ins("n3", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := ins("n4", "", ""); err != nil {
		t.Errorf("a second empty-issuer principal was refused: %v", err)
	}
}

func TestEntTakeoverRemovesTheAuditTriggersAndKeepsForeignKeysOn(t *testing.T) {
	path := buildV9(t)
	schema, _ := migrations.Schema()
	s, err := db.Open(context.Background(), path, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	if err := s.DB.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='trigger'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("triggers = (%d, %v), want none", n, err)
	}
	var fk int
	_ = s.DB.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	if fk != 1 {
		t.Fatalf("foreign_keys = %d after the takeover, want 1", fk)
	}
	rows, err := s.DB.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign_key_check reports a violation after the takeover")
	}
}

func TestReopeningATakenOverDatabaseChangesNothing(t *testing.T) {
	path := buildV9(t)
	schema, _ := migrations.Schema()
	for i := 0; i < 2; i++ {
		s, err := db.Open(context.Background(), path, schema)
		if err != nil {
			t.Fatalf("open #%d: %v", i+1, err)
		}
		_ = s.Close()
	}
	counts := tableCounts(t, rawDB(t, path))
	// 36 links from version 9, carried over as grants, the five versions 14
	// and 16 add (RM-003), the two version 17 adds, the one version 18 adds
	// and the one version 19 adds (RM-080).
	if counts["principal"] != 3 || counts["permission_grant"] != 45 {
		t.Fatalf("counts after two opens = %v", counts)
	}
}

// The chain's order was rowid; the takeover must turn it into seq without
// reordering a single row.
func TestEntTakeoverNumbersTheAuditChainInInsertionOrder(t *testing.T) {
	path := buildV9(t)
	schema, _ := migrations.Schema()
	s, err := db.Open(context.Background(), path, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.DB.Query(`SELECT id, seq FROM audit_event ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id string
		var seq int
		_ = rows.Scan(&id, &seq)
		got = append(got, fmt.Sprintf("%s=%d", id, seq))
	}
	if want := []string{"e1=1", "e2=2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("audit order after takeover = %v, want %v", got, want)
	}
}
