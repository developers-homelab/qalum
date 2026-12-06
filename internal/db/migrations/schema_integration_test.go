//go:build integration

package migrations

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/db"
)

// schema_test.go asserts the schema properties the Identity and Audit designs
// pin down: no cascading delete onto audit rows (ID-016 / AUD-012), the
// session columns AUD-001 enumerates, WAL mode (ID-017), and versioned
// migrations applied at startup (ID-019).

func openTestDB(t *testing.T) *db.Store {
	t.Helper()
	schema, err := Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	store, err := db.OpenLegacy(context.Background(), filepath.Join(t.TempDir(), "qalum.db"), schema)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestV4CreatesTheOIDCProviderTable(t *testing.T) {
	store := openTestDB(t)
	var n int
	if err := store.DB.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('oidc_provider') WHERE name IN
		 ('id','display_name','issuer','client_id','client_secret_enc','enabled','created_at','updated_at')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 8 {
		t.Fatalf("oidc_provider has %d of the 8 expected columns", n)
	}
}

func TestV1CreatesEveryRequiredTable(t *testing.T) {
	store := openTestDB(t)
	for _, table := range []string{"principal", "credential", "session", "audit_event", "schema_meta"} {
		var name string
		err := store.DB.QueryRow(
			`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err != nil {
			t.Errorf("table %q missing: %v", table, err)
		}
	}
}

// --- ID-016 / AUD-012: audit rows outlive the principal ---

func TestSessionHasNoCascadingForeignKey(t *testing.T) {
	// ID-016: a well-meaning ON DELETE CASCADE added later would silently
	// destroy the audit trail. Assert the schema text itself.
	store := openTestDB(t)
	sql := tableSQL(t, store, "session")
	if strings.Contains(strings.ToUpper(sql), "REFERENCES PRINCIPAL") {
		t.Fatalf("session references principal; ID-016 forbids a foreign key here:\n%s", sql)
	}
	if strings.Contains(strings.ToUpper(sql), "CASCADE") {
		t.Fatalf("session carries a CASCADE clause:\n%s", sql)
	}
}

func TestAuditEventHasNoCascadingForeignKey(t *testing.T) {
	store := openTestDB(t)
	sql := tableSQL(t, store, "audit_event")
	if strings.Contains(strings.ToUpper(sql), "REFERENCES PRINCIPAL") {
		t.Fatalf("audit_event references principal; ID-016 forbids it:\n%s", sql)
	}
	if strings.Contains(strings.ToUpper(sql), "CASCADE") {
		t.Fatalf("audit_event carries a CASCADE clause:\n%s", sql)
	}
}

func TestDeletingAPrincipalLeavesAuditRowsIntact(t *testing.T) {
	// AUD-012: an audit trail a user can erase by deleting their own account
	// is not an audit trail.
	store := openTestDB(t)
	ctx := context.Background()

	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO principal(id, issuer, subject, display_name) VALUES('p1','local','dev','Dev User')`); err != nil {
		t.Fatalf("insert principal: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO session(id, principal_id, principal_label_snapshot, allocated_prefix)
		 VALUES('s1','p1','Dev User','demo')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO audit_event(id, principal_id, event_type, hash)
		 VALUES('a1','p1','auth.success','h1')`); err != nil {
		t.Fatalf("insert audit_event: %v", err)
	}

	if _, err := store.DB.ExecContext(ctx, `DELETE FROM principal WHERE id='p1'`); err != nil {
		t.Fatalf("delete principal: %v", err)
	}

	var sessions, events int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE principal_id='p1'`).Scan(&sessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_event WHERE principal_id='p1'`).Scan(&events); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if sessions != 1 {
		t.Errorf("session rows after principal delete = %d, want 1", sessions)
	}
	if events != 1 {
		t.Errorf("audit rows after principal delete = %d, want 1", events)
	}
}

func TestSessionKeepsTheDisplayNameSnapshot(t *testing.T) {
	// AUD-012 / ID-016: attribution must stay resolvable after the principal
	// is gone, which is what the label snapshot is for.
	store := openTestDB(t)
	ctx := context.Background()

	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO principal(id, issuer, subject, display_name) VALUES('p1','local','dev','Dev User')`); err != nil {
		t.Fatalf("insert principal: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO session(id, principal_id, principal_label_snapshot) VALUES('s1','p1','Dev User')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx, `DELETE FROM principal WHERE id='p1'`); err != nil {
		t.Fatalf("delete principal: %v", err)
	}

	var label string
	if err := store.DB.QueryRowContext(ctx,
		`SELECT principal_label_snapshot FROM session WHERE id='s1'`).Scan(&label); err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if label != "Dev User" {
		t.Fatalf("label snapshot = %q, want Dev User", label)
	}
}

// --- AUD-001: session record fields ---

func TestSessionCarriesEveryAUD001Field(t *testing.T) {
	store := openTestDB(t)
	cols := tableColumns(t, store, "session")
	for _, want := range []string{
		"id",
		"principal_id",
		"credential_id",
		"requested_prefix",
		"allocated_prefix",
		"started_at",
		"ended_at",
		"end_reason",
		"client_address",
		"bytes_in",
		"bytes_out",
		"request_count",
	} {
		if !cols[want] {
			t.Errorf("session has no %q column (AUD-001)", want)
		}
	}
}

func TestSessionRecordsTheTrustDeterminationOfTheClientAddress(t *testing.T) {
	// AUD-001 records the client address "resolved per §7, with its trust
	// determination" — an address whose provenance is unrecorded cannot be
	// relied on months later.
	store := openTestDB(t)
	if cols := tableColumns(t, store, "session"); !cols["client_address_trusted"] {
		t.Fatal("session has no column recording whether the client address came from a trusted hop")
	}
}

func TestSessionEndedAtIsNullableSoOpenSessionsAreVisible(t *testing.T) {
	// AUD-002 / ID-014: a row with ended_at NULL and no live channel is how an
	// unclean shutdown is detected on startup.
	store := openTestDB(t)
	if notNull := columnNotNull(t, store, "session", "ended_at"); notNull {
		t.Fatal("session.ended_at is NOT NULL; an open session could not be represented")
	}
}

func TestSessionDurationIsQueryable(t *testing.T) {
	// AUD-001: "how long was this tunnel open" must be a query, not a
	// log-reconstruction exercise.
	store := openTestDB(t)
	ctx := context.Background()
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO session(id, principal_id, started_at, ended_at)
		 VALUES('s1','p1','2026-08-25T10:00:00.000Z','2026-08-25T10:30:00.000Z')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	var seconds float64
	if err := store.DB.QueryRowContext(ctx,
		`SELECT (julianday(ended_at) - julianday(started_at)) * 86400.0 FROM session WHERE id='s1'`).
		Scan(&seconds); err != nil {
		t.Fatalf("duration query: %v", err)
	}
	if seconds < 1799 || seconds > 1801 {
		t.Fatalf("duration = %.1fs, want about 1800", seconds)
	}
}

// --- AUD-011: hash chain columns ---

func TestAuditEventCarriesTheHashChainColumns(t *testing.T) {
	store := openTestDB(t)
	cols := tableColumns(t, store, "audit_event")
	for _, want := range []string{"prev_hash", "hash", "occurred_at", "event_type", "detail"} {
		if !cols[want] {
			t.Errorf("audit_event has no %q column (AUD-011)", want)
		}
	}
	if columnNotNull(t, store, "audit_event", "principal_id") {
		t.Error("audit_event.principal_id is NOT NULL; a failed authentication has no principal yet (AUD-006)")
	}
}

func TestAuditStoreIsAppendOnlyAtTheDatabase(t *testing.T) {
	// AUD-010: the audit store MUST be append-only through every interface the
	// server exposes. Confining that to the data layer leaves the guarantee to
	// convention; anything holding the handle can still rewrite history.
	store := openTestDB(t)
	ctx := context.Background()
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO audit_event(id, event_type, hash) VALUES('a1','auth.success','h1')`); err != nil {
		t.Fatalf("insert: %v", err)
	}

	if _, err := store.DB.ExecContext(ctx,
		`UPDATE audit_event SET event_type='auth.failure' WHERE id='a1'`); err == nil {
		t.Error("an UPDATE against audit_event succeeded; the schema does not enforce append-only (AUD-010)")
	}
	if _, err := store.DB.ExecContext(ctx, `DELETE FROM audit_event WHERE id='a1'`); err == nil {
		t.Error("a DELETE against audit_event succeeded; the schema does not enforce append-only (AUD-010)")
	}
}

// --- ID-017: WAL ---

func TestWALModeIsEnabled(t *testing.T) {
	// ID-017: audit writes happen on every session open and close while
	// queries run concurrently; the default rollback journal would serialise
	// them.
	store := openTestDB(t)
	var mode string
	if err := store.DB.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal (ID-017)", mode)
	}
}

func TestForeignKeysAreEnforced(t *testing.T) {
	// The credential → principal reference is a real constraint; without
	// enforcement a credential could outlive its principal unnoticed.
	store := openTestDB(t)
	var on int
	if err := store.DB.QueryRow(`PRAGMA foreign_keys`).Scan(&on); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if on != 1 {
		t.Fatalf("foreign_keys = %d, want 1", on)
	}
}

func TestPrincipalIsUniqueOnIssuerAndSubject(t *testing.T) {
	// ID-010: the principal is keyed on (issuer, subject), never on email.
	store := openTestDB(t)
	ctx := context.Background()
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO principal(id, issuer, subject, email) VALUES('p1','local','dev','a@example.com')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO principal(id, issuer, subject, email) VALUES('p2','local','dev','b@example.com')`); err == nil {
		t.Fatal("a duplicate (issuer, subject) was accepted")
	}
	// The same subject under a different issuer is a different person.
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO principal(id, issuer, subject) VALUES('p3','https://idp.example.com','dev')`); err != nil {
		t.Fatalf("same subject under another issuer rejected: %v", err)
	}
}

func TestPrincipalIsNotKeyedOnEmail(t *testing.T) {
	// ID-010: email changes, and some directories reassign a departed
	// employee's address to a successor.
	store := openTestDB(t)
	ctx := context.Background()
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO principal(id, issuer, subject, email) VALUES('p1','local','dev-a','shared@example.com')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO principal(id, issuer, subject, email) VALUES('p2','local','dev-b','shared@example.com')`); err != nil {
		t.Fatalf("a shared email was rejected; the principal is keyed on email: %v", err)
	}
}

func TestIndexesExistForTheHotQueries(t *testing.T) {
	// ID-013: indexed audit queries over time ranges are part of why the store
	// is relational.
	store := openTestDB(t)
	for _, idx := range []string{"idx_principal_is", "idx_session_principal", "idx_audit_occurred"} {
		var name string
		if err := store.DB.QueryRow(
			`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Errorf("index %q missing: %v", idx, err)
		}
	}
}

// --- helpers ---

func tableSQL(t *testing.T, store *db.Store, table string) string {
	t.Helper()
	var sql string
	if err := store.DB.QueryRow(
		`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&sql); err != nil {
		t.Fatalf("read schema for %q: %v", table, err)
	}
	return sql
}

func tableColumns(t *testing.T, store *db.Store, table string) map[string]bool {
	t.Helper()
	rows, err := store.DB.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatalf("pragma_table_info(%q): %v", table, err)
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan: %v", err)
		}
		cols[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return cols
}

func columnNotNull(t *testing.T, store *db.Store, table, column string) bool {
	t.Helper()
	var notNull int
	err := store.DB.QueryRow(
		`SELECT "notnull" FROM pragma_table_info(?) WHERE name=?`, table, column).Scan(&notNull)
	if err != nil {
		t.Fatalf("pragma_table_info(%q).%s: %v", table, column, err)
	}
	return notNull == 1
}

// --- V3: the v0.2 authentication baseline ---

func TestPrincipalNoLongerForcesOneIdentityPerUser(t *testing.T) {
	// AUTH-041: a user may hold several external identities, which a UNIQUE
	// (issuer, subject) on the principal row cannot express.
	store := openTestDB(t)
	sql := strings.ToUpper(tableSQL(t, store, "principal"))
	if strings.Contains(sql, "UNIQUE (ISSUER, SUBJECT)") {
		t.Fatalf("principal still carries UNIQUE (issuer, subject):\n%s",
			tableSQL(t, store, "principal"))
	}
}

func TestV3CreatesEveryAuthenticationTable(t *testing.T) {
	store := openTestDB(t)
	for _, table := range []string{
		"role", "permission", "role_permission", "principal_role",
		"external_identity", "device_key", "api_key",
		"auth_password",
	} {
		var name string
		if err := store.DB.QueryRow(
			`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err != nil {
			t.Errorf("table %q missing: %v", table, err)
		}
	}
}

func TestShippedRolesCarryTheShippedPermissions(t *testing.T) {
	// AUTH-071 and AUTH-074: two roles out of the box, and the permission
	// each of them holds is the table in the design, not a guess made here.
	store := openTestDB(t)

	userPerms := map[string]bool{
		"devicekeys:read": true, "devicekeys:revoke": true,
		"apikeys:create": true, "apikeys:read": true, "apikeys:revoke": true,
		"tunnels:read": true, "tunnels:close": true,
		"identities:bind":     true,
		"devicekeys:settings": true,
		"devicekeys:create":   true,
	}

	got := map[string]map[string]bool{}
	rows, err := store.DB.Query(`SELECT role_name, permission_name FROM role_permission`)
	if err != nil {
		t.Fatalf("query role_permission: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var role, perm string
		if err := rows.Scan(&role, &perm); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if got[role] == nil {
			got[role] = map[string]bool{}
		}
		got[role][perm] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}

	var total int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM permission`).Scan(&total); err != nil {
		t.Fatalf("count permission: %v", err)
	}
	if len(got["admin"]) != total {
		t.Errorf("admin holds %d of %d permissions; AUTH-074 gives it all of them",
			len(got["admin"]), total)
	}
	for perm := range userPerms {
		if !got["user"][perm] {
			t.Errorf("role user is missing %q", perm)
		}
	}
	for perm := range got["user"] {
		if !userPerms[perm] {
			t.Errorf("role user holds %q, which AUTH-074 does not give it", perm)
		}
	}
	if strings.Contains(strings.Join(keysOf(got["user"]), " "), ".any") {
		t.Error("role user holds a .any permission; those are the admin column")
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestUpgradeCarriesAdminFlagsAndIdentitiesIntoTheNewTables(t *testing.T) {
	// The upgrade path, not the fresh one: a database that already holds
	// principals must come out the other side with the same people admin and
	// the same (issuer, subject) pairs resolvable.
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "qalum.db")

	old, err := db.NewSchema(V1(), V2())
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	store, err := db.OpenLegacy(ctx, path, old)
	if err != nil {
		t.Fatalf("Open at v2: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO principal(id, issuer, subject, display_name, is_admin)
		   VALUES('p-admin','https://idp.example.com','boss','Boss',1)`,
		`INSERT INTO principal(id, issuer, subject, display_name, is_admin)
		   VALUES('p-user','local','dev','Dev',0)`,
	} {
		if _, err := store.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed at v2: %v", err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	schema, err := Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	store, err = db.OpenLegacy(ctx, path, schema)
	if err != nil {
		t.Fatalf("Open at v3: %v", err)
	}
	defer func() { _ = store.Close() }()

	var roles string
	if err := store.DB.QueryRowContext(ctx,
		`SELECT group_concat(role_name) FROM (
		   SELECT role_name FROM principal_role WHERE principal_id='p-admin' ORDER BY role_name)`,
	).Scan(&roles); err != nil {
		t.Fatalf("read roles: %v", err)
	}
	if roles != "admin,user" {
		t.Errorf("the admin came through with roles %q, want \"admin,user\"", roles)
	}

	var n int
	if err := store.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM principal_role WHERE principal_id='p-user' AND role_name='admin'`).Scan(&n); err != nil {
		t.Fatalf("read roles: %v", err)
	}
	if n != 0 {
		t.Error("a non-admin principal came through holding the admin role")
	}

	// The external identity moved to its own row; the local account did not
	// (ID-012: a local account is a password, not an issuer="local" identity).
	var issuer string
	if err := store.DB.QueryRowContext(ctx,
		`SELECT issuer FROM external_identity WHERE principal_id='p-admin'`).Scan(&issuer); err != nil {
		t.Fatalf("read external_identity: %v", err)
	}
	if issuer != "https://idp.example.com" {
		t.Errorf("external identity issuer = %q", issuer)
	}
	if err := store.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM external_identity WHERE principal_id='p-user'`).Scan(&n); err != nil {
		t.Fatalf("read external_identity: %v", err)
	}
	if n != 0 {
		t.Error("the local account was carried across as an external identity")
	}
}

func TestV5RecordsTheSourceOfARoleGrantAndDefaultsToManual(t *testing.T) {
	store := openTestDB(t)
	if _, err := store.DB.Exec(`INSERT INTO principal_role(principal_id, role_name) VALUES('p1','user')`); err != nil {
		t.Fatal(err)
	}
	var src string
	if err := store.DB.QueryRow(`SELECT source FROM principal_role WHERE principal_id='p1'`).Scan(&src); err != nil {
		t.Fatal(err)
	}
	if src != "manual" {
		t.Fatalf("default source = %q, want manual: only a claim grant may be withdrawn by a claim", src)
	}
}

func TestV8MovesRegistrationsOutAndRecordsTheLoginHardening(t *testing.T) {
	store := openTestDB(t)
	var name string
	err := store.DB.QueryRow(
		`SELECT name FROM sqlite_master WHERE type='table' AND name='device_registration'`).Scan(&name)
	if err == nil {
		t.Error("device_registration still exists; pending registrations are login state and live in the cache")
	}
	for table, cols := range map[string][]string{
		"device_key": {"registered_from", "registered_from_trusted"},
		"principal":  {"device_login_confirmation"},
	} {
		for _, col := range cols {
			var n int
			if err := store.DB.QueryRow(
				`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`, table, col).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 1 {
				t.Errorf("%s.%s is missing", table, col)
			}
		}
	}
	if _, err := store.DB.Exec(`INSERT INTO principal(id, issuer, subject, display_name, status) VALUES('p8','local','p8','p8','active')`); err != nil {
		t.Fatal(err)
	}
	var on int
	if err := store.DB.QueryRow(`SELECT device_login_confirmation FROM principal WHERE id='p8'`).Scan(&on); err != nil {
		t.Fatal(err)
	}
	if on != 0 {
		t.Errorf("device_login_confirmation defaults to %d, want 0: every account behaved that way before", on)
	}
}

func TestV9KeepsDeviceLoginWorkingForEveryRoleOnUpgrade(t *testing.T) {
	// devicekeys:create puts a permission where a session used to be enough.
	// A database upgraded from V8 must come out with both shipped roles
	// holding it, or every existing account stops being able to log a
	// machine in.
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "qalum.db")

	old, err := db.NewSchema(V1(), V2(), V3(), V4(), V5(), V6(), V7(), V8())
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	store, err := db.OpenLegacy(ctx, path, old)
	if err != nil {
		t.Fatalf("Open at v8: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	schema, err := Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	store, err = db.OpenLegacy(ctx, path, schema)
	if err != nil {
		t.Fatalf("Open at v9: %v", err)
	}
	defer func() { _ = store.Close() }()

	var roles string
	if err := store.DB.QueryRowContext(ctx,
		`SELECT group_concat(role_name) FROM (
		   SELECT role_name FROM role_permission WHERE permission_name='devicekeys:create' ORDER BY role_name)`,
	).Scan(&roles); err != nil {
		t.Fatalf("read role_permission: %v", err)
	}
	if roles != "admin,user" {
		t.Errorf("devicekeys:create is held by %q after the upgrade, want \"admin,user\"", roles)
	}
}
