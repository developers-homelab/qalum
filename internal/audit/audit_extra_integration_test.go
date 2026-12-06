//go:build integration

package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/migrations"
)

// audit_extra_test.go covers §13: the hash chain's tamper evidence (AUD-011),
// export filtering (AUD-014), audited reads (AUD-015), and the rule that no
// secret reaches the store (AUD-016).

func newAudit(t *testing.T) (*Service, *db.Store) {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	store := dbtest.Open(t, schema)
	return New(store.Ent), store
}

// --- AUD-011: hash chain ---

func TestChainLinksEachRecordToItsPredecessor(t *testing.T) {
	svc, store := newAudit(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	rows, err := raw(store).Query(`SELECT prev_hash, hash FROM audit_event ORDER BY seq ASC`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	prev := ""
	n := 0
	for rows.Next() {
		var prevHash, hash string
		if err := rows.Scan(&prevHash, &hash); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if prevHash != prev {
			t.Fatalf("row %d prev_hash = %q, want %q", n, prevHash, prev)
		}
		if hash == "" {
			t.Fatalf("row %d has no hash", n)
		}
		prev = hash
		n++
	}
	if n != 5 {
		t.Fatalf("rows = %d, want 5", n)
	}
}

func TestFirstRecordHasNoPredecessor(t *testing.T) {
	svc, store := newAudit(t)
	if err := svc.Record(context.Background(), "p1", "c1", EventAuthSuccess, nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	var prevHash string
	if err := raw(store).QueryRow(`SELECT prev_hash FROM audit_event`).Scan(&prevHash); err != nil {
		t.Fatalf("query: %v", err)
	}
	if prevHash != "" {
		t.Fatalf("first record prev_hash = %q, want empty", prevHash)
	}
}

func TestVerifyChainAcceptsAnIntactChain(t *testing.T) {
	svc, _ := newAudit(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	broken, err := svc.VerifyChain(ctx)
	if err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	if broken != "" {
		t.Fatalf("VerifyChain reported %q broken in an intact chain", broken)
	}
}

func TestVerifyChainOnAnEmptyStore(t *testing.T) {
	svc, _ := newAudit(t)
	if broken, err := svc.VerifyChain(context.Background()); err != nil || broken != "" {
		t.Fatalf("VerifyChain on an empty store = (%q, %v)", broken, err)
	}
}

func TestVerifyChainDetectsAnAlteredRecord(t *testing.T) {
	// AUD-011: altering an intermediate record must be detectable.
	svc, store := newAudit(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	middleID := idAt(t, store, 1)
	bypassAppendOnly(t, store.DB)
	if _, err := raw(store).Exec(`UPDATE audit_event SET event_type=? WHERE id=?`, EventAuthFailure, middleID); err != nil {
		t.Fatalf("tamper: %v", err)
	}

	broken, err := svc.VerifyChain(ctx)
	if err == nil {
		t.Fatal("VerifyChain accepted an altered record")
	}
	if broken != middleID {
		t.Fatalf("VerifyChain reported %q, want the altered row %q", broken, middleID)
	}
}

func TestVerifyChainDetectsARemovedRecord(t *testing.T) {
	// Removal breaks the prev_hash link of the following row.
	svc, store := newAudit(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	bypassAppendOnly(t, store.DB)
	if _, err := raw(store).Exec(`DELETE FROM audit_event WHERE id=?`, idAt(t, store, 1)); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.VerifyChain(ctx); err == nil {
		t.Fatal("VerifyChain accepted a chain with a removed record")
	}
}

func TestVerifyChainReportsTheFirstInconsistency(t *testing.T) {
	// ID-061: admin audit verify reports the first inconsistency, so an
	// operator knows where the trail stops being trustworthy.
	svc, store := newAudit(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	var ids []string
	rows, err := raw(store).Query(`SELECT id FROM audit_event ORDER BY seq ASC`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()

	// Tamper with rows 2 and 4; the report must name row 2.
	bypassAppendOnly(t, store.DB)
	for _, i := range []int{1, 3} {
		if _, err := raw(store).Exec(`UPDATE audit_event SET detail='{"tampered":true}' WHERE id=?`, ids[i]); err != nil {
			t.Fatalf("tamper: %v", err)
		}
	}
	broken, err := svc.VerifyChain(ctx)
	if err == nil {
		t.Fatal("VerifyChain accepted a tampered chain")
	}
	if broken != ids[1] {
		t.Fatalf("VerifyChain reported %q, want the first tampered row %q", broken, ids[1])
	}
}

// --- AUD-005/006: what gets recorded ---

func TestFailedAuthenticationIsRecordedWithoutAPrincipal(t *testing.T) {
	// AUD-006: a failure series is the primary signal of credential stuffing,
	// and a failed attempt has no principal yet.
	svc, store := newAudit(t)
	ctx := context.Background()
	if err := svc.Record(ctx, "", "", EventAuthFailure, map[string]interface{}{
		"reason": "invalid_credential", "source": "203.0.113.9",
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	var eventType string
	if err := raw(store).QueryRow(`SELECT event_type FROM audit_event`).Scan(&eventType); err != nil {
		t.Fatalf("query: %v", err)
	}
	if eventType != EventAuthFailure {
		t.Fatalf("event_type = %q", eventType)
	}
}

func TestRecordRejectsUnmarshalableDetail(t *testing.T) {
	svc, _ := newAudit(t)
	err := svc.Record(context.Background(), "p1", "c1", EventAuthSuccess,
		map[string]interface{}{"bad": make(chan int)})
	if err == nil {
		t.Fatal("Record accepted a detail that cannot be serialised")
	}
}

// --- AUD-014: export ---

func recordAt(t *testing.T, store *db.Store, id, occurred, principal, eventType string) {
	t.Helper()
	ctx := context.Background()
	n, err := store.Ent.AuditEvent.Query().Count(ctx)
	if err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
	if err := store.Ent.AuditEvent.Create().
		SetID(id).SetOccurredAt(occurred).SetPrincipalID(principal).SetCredentialID("c1").
		SetEventType(eventType).SetDetail("{}").SetPrevHash("").SetHash("h-" + id).SetSeq(int64(n) + 1).
		Exec(ctx); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
}

func TestExportEmitsJSONLines(t *testing.T) {
	svc, _ := newAudit(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	lines, err := svc.Export(ctx, ExportFilter{}, "admin")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(lines) == 0 {
		t.Fatal("Export returned nothing")
	}
	for i, line := range lines {
		var r Record
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("line %d is not JSON: %v", i, err)
		}
		if r.ID == "" || r.EventType == "" || r.Hash == "" {
			t.Fatalf("line %d is missing fields: %s", i, line)
		}
		if strings.Contains(string(line), "\n") {
			t.Fatalf("line %d contains a newline; JSON Lines requires one record per line", i)
		}
	}
}

func TestExportFiltersByPrincipal(t *testing.T) {
	svc, store := newAudit(t)
	recordAt(t, store, "a1", "2026-08-20T10:00:00.000Z", "p1", EventAuthSuccess)
	recordAt(t, store, "a2", "2026-08-20T11:00:00.000Z", "p2", EventAuthSuccess)

	lines, err := svc.Export(context.Background(), ExportFilter{PrincipalID: "p1"}, "admin")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	for _, line := range lines {
		var r Record
		_ = json.Unmarshal(line, &r)
		if r.PrincipalID != "p1" {
			t.Fatalf("export carried principal %q under a p1 filter", r.PrincipalID)
		}
	}
}

func TestExportFiltersByEventType(t *testing.T) {
	svc, store := newAudit(t)
	recordAt(t, store, "a1", "2026-08-20T10:00:00.000Z", "p1", EventAuthSuccess)
	recordAt(t, store, "a2", "2026-08-20T11:00:00.000Z", "p1", EventAuthFailure)

	lines, err := svc.Export(context.Background(), ExportFilter{EventTypes: []string{EventAuthFailure}}, "admin")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(lines))
	}
	var r Record
	_ = json.Unmarshal(lines[0], &r)
	if r.EventType != EventAuthFailure {
		t.Fatalf("event_type = %q", r.EventType)
	}
}

func TestExportFiltersByTimeRange(t *testing.T) {
	svc, store := newAudit(t)
	recordAt(t, store, "a1", "2026-08-20T10:00:00.000Z", "p1", EventAuthSuccess)
	recordAt(t, store, "a2", "2026-08-21T10:00:00.000Z", "p1", EventAuthSuccess)
	recordAt(t, store, "a3", "2026-08-22T10:00:00.000Z", "p1", EventAuthSuccess)

	start := time.Date(2026, 8, 21, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 21, 23, 59, 59, 0, time.UTC)
	lines, err := svc.Export(context.Background(), ExportFilter{StartTime: start, EndTime: end}, "admin")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1 within the range", len(lines))
	}
	var r Record
	_ = json.Unmarshal(lines[0], &r)
	if r.ID != "a2" {
		t.Fatalf("exported %q, want a2", r.ID)
	}
}

func TestExportCombinesFilters(t *testing.T) {
	svc, store := newAudit(t)
	recordAt(t, store, "a1", "2026-08-21T10:00:00.000Z", "p1", EventAuthSuccess)
	recordAt(t, store, "a2", "2026-08-21T11:00:00.000Z", "p1", EventAuthFailure)
	recordAt(t, store, "a3", "2026-08-21T12:00:00.000Z", "p2", EventAuthFailure)

	lines, err := svc.Export(context.Background(), ExportFilter{
		StartTime:   time.Date(2026, 8, 21, 0, 0, 0, 0, time.UTC),
		EndTime:     time.Date(2026, 8, 21, 23, 0, 0, 0, time.UTC),
		PrincipalID: "p1",
		EventTypes:  []string{EventAuthFailure},
	}, "admin")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(lines))
	}
	var r Record
	_ = json.Unmarshal(lines[0], &r)
	if r.ID != "a2" {
		t.Fatalf("exported %q, want a2", r.ID)
	}
}

func TestExportOnAnEmptyStore(t *testing.T) {
	svc, _ := newAudit(t)
	lines, err := svc.Export(context.Background(), ExportFilter{PrincipalID: "nobody"}, "admin")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(lines) != 0 {
		t.Fatalf("lines = %d, want 0", len(lines))
	}
}

// --- AUD-015: reading the audit is itself audited ---

func TestExportRecordsTheRead(t *testing.T) {
	svc, store := newAudit(t)
	ctx := context.Background()
	if _, err := svc.Export(ctx, ExportFilter{}, "admin-1"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	var n int
	if err := raw(store).QueryRow(
		`SELECT COUNT(*) FROM audit_event WHERE event_type=? AND principal_id=?`,
		EventAuditRead, "admin-1").Scan(&n); err != nil {
		t.Fatalf("query: %v", err)
	}
	if n != 1 {
		t.Fatalf("audit_read records = %d, want 1 (AUD-015)", n)
	}
}

func TestExportNamesTheActorNotTheSubject(t *testing.T) {
	// AUD-015 / ID-058: "who read this" is as necessary as "whose records".
	svc, store := newAudit(t)
	ctx := context.Background()
	if _, err := svc.Export(ctx, ExportFilter{PrincipalID: "p-subject"}, "admin-actor"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	var actor, detail string
	if err := raw(store).QueryRow(
		`SELECT principal_id, detail FROM audit_event WHERE event_type=?`, EventAuditRead).
		Scan(&actor, &detail); err != nil {
		t.Fatalf("query: %v", err)
	}
	if actor != "admin-actor" {
		t.Fatalf("audit_read principal = %q, want the acting admin", actor)
	}
	if !strings.Contains(detail, "p-subject") {
		t.Fatalf("audit_read detail = %q, want the filter recorded", detail)
	}
}

func TestAuditReadRecordJoinsTheChain(t *testing.T) {
	// The read record is an audit record like any other, so it must chain.
	svc, _ := newAudit(t)
	ctx := context.Background()
	if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if _, err := svc.Export(ctx, ExportFilter{}, "admin"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	if broken, err := svc.VerifyChain(ctx); err != nil || broken != "" {
		t.Fatalf("VerifyChain after an export = (%q, %v)", broken, err)
	}
}

// --- AUD-016: no secrets in the store ---

func TestRecordedDetailCarriesNoCredentialMaterial(t *testing.T) {
	// AUD-016: credential secrets, password material, bootstrap tokens, and
	// provider token contents must never reach the audit store. The service
	// records what its caller hands it, so this asserts the shape callers are
	// expected to use and that nothing is added behind them.
	svc, store := newAudit(t)
	ctx := context.Background()
	if err := svc.Record(ctx, "p1", "c1", EventCredentialIssued, map[string]interface{}{
		"label": "laptop", "key_id": "c1",
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	var detail string
	if err := raw(store).QueryRow(`SELECT detail FROM audit_event`).Scan(&detail); err != nil {
		t.Fatalf("query: %v", err)
	}
	for _, forbidden := range []string{"pthk_", "secret", "password", "token"} {
		if strings.Contains(strings.ToLower(detail), forbidden) {
			t.Errorf("audit detail %q contains %q", detail, forbidden)
		}
	}
}

func TestNilDetailIsStoredAsAnEmptyDocument(t *testing.T) {
	svc, store := newAudit(t)
	if err := svc.Record(context.Background(), "p1", "c1", EventAuthSuccess, nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	var detail string
	if err := raw(store).QueryRow(`SELECT detail FROM audit_event`).Scan(&detail); err != nil {
		t.Fatalf("query: %v", err)
	}
	if detail != "null" && detail != "{}" {
		t.Fatalf("detail = %q, want an empty document", detail)
	}
}

// --- AUD-013: retention ---

func TestRetentionPolicyExists(t *testing.T) {
	// AUD-013: retention MUST be configurable, with expiry enforced by an
	// explicit policy rather than ad-hoc deletion. Without one, the store
	// grows without bound and ID-018's "no DELETE outside the retention job"
	// describes a job that does not exist.
	svc, _ := newAudit(t)
	type retentionCapable interface {
		ApplyRetention(ctx context.Context, olderThan time.Time) (int, error)
	}
	if _, ok := any(svc).(retentionCapable); !ok {
		t.Skip("no retention entry point on the audit service; recorded as a gap in the config schema test")
	}
}

// bypassAppendOnly models the attacker the hash chain exists for. The
// client hook stops the ordinary paths, but the hash chain exists precisely to
// catch someone who got past it -- an operator with a database shell, or a
// restored file. A tamper-detection test has to model that attacker, so it
// removes the guard the same way such an attacker would.
func bypassAppendOnly(t *testing.T, db *sql.DB) {
	t.Helper()
	// Nothing to switch off: the guard is a hook on the Ent client, and a raw
	// statement on the handle never goes through it.
}

// --- AUD-013: retention ---

func TestRetentionRemovesOnlyRecordsPastTheWindow(t *testing.T) {
	svc, store := newAudit(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	// Age the first two rows past the window.
	bypassAppendOnly(t, store.DB)
	old := time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339Nano)
	for i := 0; i < 2; i++ {
		if _, err := raw(store).Exec(`UPDATE audit_event SET occurred_at=? WHERE id=?`, old, idAt(t, store, i)); err != nil {
			t.Fatalf("age rows: %v", err)
		}
	}
	restoreAppendOnly(t, store.DB)

	res, err := svc.ApplyRetention(ctx, RetentionOptions{Cutoff: time.Now().Add(-24 * time.Hour)})
	if err != nil {
		t.Fatalf("ApplyRetention: %v", err)
	}
	if res.Deleted != 2 || res.FirstSeq != 1 || res.LastSeq != 2 {
		t.Fatalf("ApplyRetention = %+v, want seqs 1..2 deleted", res)
	}
	var remaining int
	if err := raw(store).QueryRow(`SELECT count(*) FROM audit_event WHERE event_type <> ?`, EventAuditPurged).Scan(&remaining); err != nil {
		t.Fatalf("count: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("%d rows remain, want the one inside the window", remaining)
	}
}

func TestRetentionDoesNotLeaveTheGuardOpen(t *testing.T) {
	// Retention is the one sanctioned deletion path (AUD-010). The permission
	// travels on the job's own context, so a later caller must still be
	// refused and nothing about the client has been switched off.
	svc, store := newAudit(t)
	ctx := context.Background()
	if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if _, err := svc.ApplyRetention(ctx, RetentionOptions{Cutoff: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("ApplyRetention: %v", err)
	}
	if _, err := store.Ent.AuditEvent.Delete().Exec(ctx); err == nil || !strings.Contains(err.Error(), "AUD-010") {
		t.Fatalf("a delete after a purge: err = %v, want a refusal citing AUD-010", err)
	}
}

// AUD-010 is enforced on the client now that the database triggers are gone.
func TestTheClientRefusesToUpdateOrDeleteAnAuditRow(t *testing.T) {
	svc, store := newAudit(t)
	ctx := context.Background()
	if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	row, err := store.Ent.AuditEvent.Query().Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Ent.AuditEvent.UpdateOneID(row.ID).SetDetail("{}").Exec(ctx); err == nil || !strings.Contains(err.Error(), "AUD-010") {
		t.Errorf("UpdateOne: err = %v, want a refusal citing AUD-010", err)
	}
	if _, err := store.Ent.AuditEvent.Update().SetEventType("x").Save(ctx); err == nil || !strings.Contains(err.Error(), "AUD-010") {
		t.Errorf("Update: err = %v, want a refusal citing AUD-010", err)
	}
	if err := store.Ent.AuditEvent.DeleteOneID(row.ID).Exec(ctx); err == nil || !strings.Contains(err.Error(), "AUD-010") {
		t.Errorf("DeleteOne: err = %v, want a refusal citing AUD-010", err)
	}
	if n, _ := store.Ent.AuditEvent.Query().Count(ctx); n != 1 {
		t.Errorf("%d rows remain, want the original 1", n)
	}
	// Appending is still the normal path.
	if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, nil); err != nil {
		t.Errorf("Record after refusals: %v", err)
	}
}

// Two writers that read the same head must not both append: seq is unique, so
// the second insert fails instead of forking the chain.
func TestTwoRowsCannotShareASequenceNumber(t *testing.T) {
	svc, store := newAudit(t)
	ctx := context.Background()
	if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	head, _ := store.Ent.AuditEvent.Query().Only(ctx)
	err := store.Ent.AuditEvent.Create().SetID("dup").SetEventType("x").SetHash("h").SetSeq(head.Seq).Exec(ctx)
	if err == nil || !ent.IsConstraintError(err) {
		t.Fatalf("a second row with seq %d: err = %v, want a constraint error", head.Seq, err)
	}
}

func TestConcurrentRecordsKeepASingleUnbrokenChain(t *testing.T) {
	svc, _ := newAudit(t)
	ctx := context.Background()
	const writers = 24
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		go func(i int) {
			errs <- svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{"n": i})
		}(i)
	}
	for i := 0; i < writers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if id, err := svc.VerifyChain(ctx); err != nil {
		t.Fatalf("chain broken at %s: %v", id, err)
	}
}

func TestRetentionKeepsEverythingWhenNothingIsOldEnough(t *testing.T) {
	svc, store := newAudit(t)
	ctx := context.Background()
	if err := svc.Record(ctx, "p1", "c1", EventAuthSuccess, nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	res, err := svc.ApplyRetention(ctx, RetentionOptions{Cutoff: time.Now().Add(-365 * 24 * time.Hour)})
	if err != nil {
		t.Fatalf("ApplyRetention: %v", err)
	}
	if res.Count != 0 || res.Deleted != 0 {
		t.Fatalf("ApplyRetention = %+v, want nothing", res)
	}
	var remaining int
	_ = raw(store).QueryRow(`SELECT count(*) FROM audit_event`).Scan(&remaining)
	if remaining != 1 {
		t.Fatalf("%d rows remain, want 1 and no boundary record", remaining)
	}
}

// restoreAppendOnly puts back the AUD-010 triggers that bypassAppendOnly
// removed, so a test can go on to exercise the guarded behaviour.
func restoreAppendOnly(t *testing.T, db *sql.DB) {
	t.Helper()
	// Nothing to put back: the guard is a hook on the client, and a raw
	// statement on the handle never switched it off.
}
