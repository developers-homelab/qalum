//go:build integration

package bootstrap

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
)

// archive_itest_test.go drives ID-064..ID-067 through the server: archiving
// on demand over the admin API, the refusals, and verify across the boundary
// it leaves -- of the trail and of the archives.

func archiveBody(t *testing.T, before time.Time, dryRun bool) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]interface{}{"before": before.UTC().Format(time.RFC3339), "dry_run": dryRun})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func auditRows(t *testing.T, a *adminClient) int {
	t.Helper()
	var n int
	if err := a.deps.DB.DB.QueryRow(`SELECT count(*) FROM audit_event`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

func TestArchivingOnDemandWritesFirstThenMovesTheRecordsOut(t *testing.T) {
	dir := t.TempDir()
	a := newAdminClientWith(t, func(cfg *config.Config) { cfg.Audit.Archive.Dir = dir },
		identity.RoleAdmin, identity.RoleUser)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := a.deps.Audit.Record(ctx, "p-admin", "", "old_event", map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	time.Sleep(1100 * time.Millisecond)
	before := time.Now()

	// A dry run says what would happen and does nothing.
	resp, body := a.doBody(http.MethodPost, "/v1/console/admin/audit/archive", archiveBody(t, before, true))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dry run = %d (%s)", resp.StatusCode, body)
	}
	var dry struct{ Count, Deleted int }
	_ = json.Unmarshal(body, &dry)
	rowsBefore := auditRows(t, a)
	if dry.Count < 3 || dry.Deleted != 0 {
		t.Fatalf("dry run = %s, want the records counted and none deleted", body)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("a dry run wrote %d files", len(entries))
	}

	resp, body = a.doBody(http.MethodPost, "/v1/console/admin/audit/archive", archiveBody(t, before, false))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("archive = %d (%s)", resp.StatusCode, body)
	}
	var res struct {
		Count, Deleted int
		File           string
		LastSeq        int64 `json:"last_seq"`
	}
	_ = json.Unmarshal(body, &res)
	if res.Deleted == 0 || res.Deleted != res.Count || res.File == "" {
		t.Fatalf("archive = %s, want the records written to a file and then deleted", body)
	}
	if _, err := os.Stat(filepath.Join(dir, res.File)); err != nil {
		t.Fatalf("the archive file: %v", err)
	}
	if after := auditRows(t, a); after >= rowsBefore {
		t.Errorf("%d rows after archiving, %d before", after, rowsBefore)
	}

	// Verify accepts the boundary and checks the archive too.
	resp, body = a.do(http.MethodGet, "/v1/console/admin/audit/verify")
	var v struct {
		Intact             bool
		ArchivedThroughSeq int64 `json:"archived_through_seq"`
		Archives           struct {
			Files  int
			Intact bool
		}
	}
	if err := json.Unmarshal(body, &v); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("verify = %d (%s)", resp.StatusCode, body)
	}
	if !v.Intact || v.ArchivedThroughSeq != res.LastSeq || v.Archives.Files != 1 || !v.Archives.Intact {
		t.Fatalf("verify after archiving = %s, want intact, archived through %d, one intact archive", body, res.LastSeq)
	}
}

func TestArchivingWithoutAnArchiveDirectoryChangesNothing(t *testing.T) {
	a := newAdminClient(t, identity.RoleAdmin, identity.RoleUser)
	if err := a.deps.Audit.Record(context.Background(), "p-admin", "", "old_event", nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	rows := auditRows(t, a)
	resp, body := a.doBody(http.MethodPost, "/v1/console/admin/audit/archive", archiveBody(t, time.Now(), false))
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("archive with no directory = %d (%s), want 409", resp.StatusCode, body)
	}
	if after := auditRows(t, a); after != rows {
		t.Fatalf("%d rows after a refused archive, want %d", after, rows)
	}
}

func TestArchivingRefusesADateInTheFuture(t *testing.T) {
	a := newAdminClientWith(t, func(cfg *config.Config) { cfg.Audit.Archive.Dir = t.TempDir() },
		identity.RoleAdmin, identity.RoleUser)
	resp, body := a.doBody(http.MethodPost, "/v1/console/admin/audit/archive", archiveBody(t, time.Now().Add(time.Hour), false))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("archive before a future date = %d (%s), want 400", resp.StatusCode, body)
	}
}

func TestArchivingNeedsTheExportPermission(t *testing.T) {
	a := newAdminClientWith(t, func(cfg *config.Config) { cfg.Audit.Archive.Dir = t.TempDir() }, identity.RoleUser)
	resp, body := a.doBody(http.MethodPost, "/v1/console/admin/audit/archive", archiveBody(t, time.Now(), true))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("archive as an ordinary user = %d (%s), want 403", resp.StatusCode, body)
	}
}

func TestStartupRetentionArchivesWhatExpired(t *testing.T) {
	// The startup job takes the same path: with an archive directory, what is
	// past the window is written and checked before it goes.
	dir := t.TempDir()
	ls := startServer(t, func(cfg *config.Config) {
		cfg.Audit.Archive.Dir = dir
		cfg.Audit.Retention = 24 * time.Hour
	})
	ctx := context.Background()
	if err := ls.deps.Audit.Record(ctx, "p1", "", "old_event", nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	// Age every row past the window, as a year of running would.
	if _, err := ls.deps.DB.DB.Exec(`UPDATE audit_event SET occurred_at = '2020-01-01T00:00:00Z'`); err != nil {
		t.Fatalf("age: %v", err)
	}
	applyAuditRetention(ctx, ls.deps.Audit, config.AuditConfig{Retention: 24 * time.Hour, Archive: config.AuditArchiveConfig{Dir: dir}})
	matches, _ := filepath.Glob(filepath.Join(dir, "audit-*.jsonl"))
	if len(matches) != 1 {
		t.Fatalf("archives after the startup job: %v, want one", matches)
	}
	var left int
	_ = ls.deps.DB.DB.QueryRow(`SELECT count(*) FROM audit_event WHERE event_type <> 'audit_archived'`).Scan(&left)
	if left != 0 {
		t.Errorf("%d expired rows left after the startup job", left)
	}
}
