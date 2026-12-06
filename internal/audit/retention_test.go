//go:build integration

package audit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/auditevent"
)

// retention_test.go covers ID-064..ID-067: the retention job archives before
// it deletes, deletes nothing when the archive fails, records the boundary in
// the chain, and verify -- of the trail and of the archives -- holds across
// it.

// chainAt appends records that occurred at the given times, hashed into the
// chain exactly as Record would hash them.
func chainAt(t *testing.T, store *db.Store, times ...time.Time) {
	t.Helper()
	ctx := context.Background()
	for _, at := range times {
		prev, seq := "", int64(1)
		if head, err := store.Ent.AuditEvent.Query().Order(ent.Desc(auditevent.FieldSeq)).First(ctx); err == nil {
			prev, seq = head.Hash, head.Seq+1
		}
		id := newID()
		occurred := at.UTC().Format(time.RFC3339Nano)
		detail := `{}`
		if err := store.Ent.AuditEvent.Create().
			SetID(id).SetOccurredAt(occurred).SetPrincipalID("p1").SetCredentialID("").
			SetEventType(EventAuthSuccess).SetDetail(detail).
			SetPrevHash(prev).SetHash(computeHash(id, occurred, "p1", "", EventAuthSuccess, detail, prev)).SetSeq(seq).
			Exec(ctx); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
}

func countRows(t *testing.T, store *db.Store) int {
	t.Helper()
	n, err := store.Ent.AuditEvent.Query().Count(context.Background())
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

func TestRetentionArchivesBeforeItDeletes(t *testing.T) {
	svc, store := newAudit(t)
	now := time.Now()
	chainAt(t, store, now.Add(-72*time.Hour), now.Add(-71*time.Hour), now.Add(-70*time.Hour), now.Add(-time.Minute))
	dir := t.TempDir()

	res, err := svc.ApplyRetention(context.Background(), RetentionOptions{Cutoff: now.Add(-24 * time.Hour), ArchiveDir: dir, Trigger: "test"})
	if err != nil {
		t.Fatalf("ApplyRetention: %v", err)
	}
	if res.Deleted != 3 || res.File != archiveName(1, 3) {
		t.Fatalf("ApplyRetention = %+v, want three records archived to %s and deleted", res, archiveName(1, 3))
	}
	// The archive holds the three, and checks out on its own.
	check, err := VerifyArchives(dir)
	if err != nil || !check.Intact || check.Files != 1 || check.LastSeq != 3 || check.TailHash != res.TailHash {
		t.Fatalf("VerifyArchives = %+v, %v", check, err)
	}
	// The trail starts after it, and verify accepts the start because the
	// boundary record says what went.
	v, broken, err := svc.Verify(context.Background())
	if err != nil || broken != "" {
		t.Fatalf("Verify after archiving = %q, %v", broken, err)
	}
	if v.StartsAtSeq != 4 || v.ArchivedThroughSeq != 3 {
		t.Errorf("Verify = %+v, want the trail to start at 4 after archives through 3", v)
	}
	var boundary int
	_ = raw(store).QueryRow(`SELECT count(*) FROM audit_event WHERE event_type = ?`, EventAuditArchived).Scan(&boundary)
	if boundary != 1 {
		t.Errorf("%d audit_archived records, want 1", boundary)
	}
}

func TestADryRunChangesNothing(t *testing.T) {
	svc, store := newAudit(t)
	now := time.Now()
	chainAt(t, store, now.Add(-72*time.Hour), now.Add(-time.Minute))
	dir := t.TempDir()
	res, err := svc.ApplyRetention(context.Background(), RetentionOptions{Cutoff: now.Add(-time.Hour), ArchiveDir: dir, DryRun: true})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if res.Count != 1 || res.Deleted != 0 || res.File != "" || !res.DryRun {
		t.Fatalf("dry run = %+v, want one record counted and nothing done", res)
	}
	if n := countRows(t, store); n != 2 {
		t.Errorf("%d rows after a dry run, want 2", n)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a dry run wrote %d files", len(entries))
	}
}

func TestAnArchiveThatCannotBeWrittenDeletesNothing(t *testing.T) {
	svc, store := newAudit(t)
	now := time.Now()
	chainAt(t, store, now.Add(-72*time.Hour), now.Add(-71*time.Hour), now.Add(-time.Minute))
	// The archive "directory" is a file: nothing can be written under it.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := svc.ApplyRetention(context.Background(), RetentionOptions{Cutoff: now.Add(-time.Hour), ArchiveDir: blocker})
	if !errors.Is(err, ErrArchive) {
		t.Fatalf("ApplyRetention = %v, want ErrArchive", err)
	}
	if n := countRows(t, store); n != 3 {
		t.Fatalf("%d rows after a failed archive, want all 3", n)
	}
	if _, broken, err := svc.Verify(context.Background()); err != nil || broken != "" {
		t.Errorf("Verify after a failed archive = %q, %v", broken, err)
	}
}

func TestWhenEverythingExpiresTheChainStillJoinsTheArchive(t *testing.T) {
	svc, store := newAudit(t)
	now := time.Now()
	chainAt(t, store, now.Add(-72*time.Hour), now.Add(-71*time.Hour))
	dir := t.TempDir()
	res, err := svc.ApplyRetention(context.Background(), RetentionOptions{Cutoff: now, ArchiveDir: dir})
	if err != nil {
		t.Fatalf("ApplyRetention: %v", err)
	}
	// Only the boundary record is left, and it continues from the archive's
	// last record instead of starting a new chain.
	rows, _ := store.Ent.AuditEvent.Query().All(context.Background())
	if len(rows) != 1 || rows[0].EventType != EventAuditArchived || deref(rows[0].PrevHash) != res.TailHash || rows[0].Seq != 3 {
		t.Fatalf("after expiring everything: %d rows, first %+v; want the boundary record joined to %s at seq 3", len(rows), rows, res.TailHash)
	}
	if _, broken, err := svc.Verify(context.Background()); err != nil || broken != "" {
		t.Errorf("Verify = %q, %v", broken, err)
	}
}

func TestVerifyFindsAStartNoBoundaryAccountsFor(t *testing.T) {
	// Removing the oldest records by hand looks like retention, except that
	// nothing in the chain says it happened.
	svc, store := newAudit(t)
	now := time.Now()
	chainAt(t, store, now.Add(-3*time.Hour), now.Add(-2*time.Hour), now.Add(-time.Hour))
	if _, err := raw(store).Exec(`DELETE FROM audit_event WHERE seq = 1`); err != nil {
		t.Fatalf("remove: %v", err)
	}
	_, broken, err := svc.Verify(context.Background())
	if !errors.Is(err, ErrChainBroken) || broken != idAt(t, store, 0) {
		t.Fatalf("Verify = %q, %v; want the new first record reported broken", broken, err)
	}
}

func TestVerifyArchivesFindsAnAlteredArchive(t *testing.T) {
	svc, store := newAudit(t)
	now := time.Now()
	chainAt(t, store, now.Add(-72*time.Hour), now.Add(-71*time.Hour), now.Add(-time.Minute))
	dir := t.TempDir()
	res, err := svc.ApplyRetention(context.Background(), RetentionOptions{Cutoff: now.Add(-time.Hour), ArchiveDir: dir})
	if err != nil {
		t.Fatalf("ApplyRetention: %v", err)
	}
	path := filepath.Join(dir, res.File)
	content, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(content), `"p1"`, `"p2"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	check, err := VerifyArchives(dir)
	if err != nil || check.Intact || check.FirstBrokenFile != res.File {
		t.Fatalf("VerifyArchives of an altered file = %+v, %v; want it reported", check, err)
	}
}

func TestTheTrailMustContinueTheLastArchive(t *testing.T) {
	// Each archive joining the one before is not enough: with the newest
	// archive deleted, the rest still join each other, and only the trail's
	// boundary says something is missing.
	svc, store := newAudit(t)
	now := time.Now()
	chainAt(t, store, now.Add(-72*time.Hour), now.Add(-48*time.Hour), now.Add(-time.Minute))
	dir := t.TempDir()
	var last *RetentionResult
	for _, cutoff := range []time.Time{now.Add(-60 * time.Hour), now.Add(-24 * time.Hour)} {
		res, err := svc.ApplyRetention(context.Background(), RetentionOptions{Cutoff: cutoff, ArchiveDir: dir})
		if err != nil {
			t.Fatalf("ApplyRetention: %v", err)
		}
		last = res
	}
	v, broken, err := svc.Verify(context.Background())
	if err != nil || broken != "" {
		t.Fatalf("Verify = %q, %v", broken, err)
	}
	check, _ := VerifyArchives(dir)
	if !check.JoinsTrail(v) {
		t.Fatalf("intact archives %+v do not join the trail %+v", check, v)
	}
	for _, name := range []string{last.File, manifestName(last.File)} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	check, _ = VerifyArchives(dir)
	if !check.Intact || check.JoinsTrail(v) {
		t.Fatalf("with the newest archive gone: %+v joins %v; want the remaining file intact and the join refused", check, check.JoinsTrail(v))
	}
}

func TestSuccessiveArchivesJoinEachOther(t *testing.T) {
	svc, store := newAudit(t)
	now := time.Now()
	chainAt(t, store, now.Add(-72*time.Hour), now.Add(-48*time.Hour), now.Add(-time.Minute))
	dir := t.TempDir()
	for _, cutoff := range []time.Time{now.Add(-60 * time.Hour), now.Add(-24 * time.Hour)} {
		if _, err := svc.ApplyRetention(context.Background(), RetentionOptions{Cutoff: cutoff, ArchiveDir: dir}); err != nil {
			t.Fatalf("ApplyRetention(%s): %v", cutoff, err)
		}
	}
	check, err := VerifyArchives(dir)
	if err != nil || !check.Intact || check.Files != 2 {
		t.Fatalf("two archives: %+v, %v; want both intact and joined", check, err)
	}
	if _, broken, err := svc.Verify(context.Background()); err != nil || broken != "" {
		t.Errorf("Verify after two runs = %q, %v", broken, err)
	}
}
