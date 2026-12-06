//go:build integration

package audit

import (
	"context"
	"database/sql"
	"sync"
	"testing"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/migrations"
)

func newTestDB(t *testing.T) *db.Store {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatal(err)
	}
	store := dbtest.Open(t, schema)
	return store
}

// TestHashChain verifies AUD-011: hash chain over record content + predecessor.
func TestHashChain(t *testing.T) {
	store := newTestDB(t)
	svc := New(store.Ent)
	ctx := context.Background()

	// Record three events.
	_ = svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{"method": "device_key"})
	_ = svc.Record(ctx, "p1", "c1", EventCredentialIssued, map[string]interface{}{"label": "laptop"})
	_ = svc.Record(ctx, "p1", "", EventPrefixClaimed, map[string]interface{}{"prefix": "demo"})

	// Verify chain intact.
	brokenID, err := svc.VerifyChain(ctx)
	if err != nil {
		t.Fatalf("chain broken at %s: %v", brokenID, err)
	}
	if brokenID != "" {
		t.Fatalf("expected chain intact, broken at %s", brokenID)
	}
}

// TestHashChainTamperingDetected verifies ID-061: altering one row makes
// admin audit verify fail at that row.
func TestHashChainTamperingDetected(t *testing.T) {
	store := newTestDB(t)
	svc := New(store.Ent)
	ctx := context.Background()

	_ = svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{})
	_ = svc.Record(ctx, "p1", "c1", EventCredentialIssued, map[string]interface{}{})
	_ = svc.Record(ctx, "p2", "c2", EventAuthSuccess, map[string]interface{}{})

	// Tamper with the second row's detail.
	bypassAppendOnly(t, store.DB)
	_, err := raw(store).Exec(`UPDATE audit_event SET detail='{"tampered":true}' WHERE id=?`, idAt(t, store, 1))
	if err != nil {
		t.Fatal(err)
	}

	// Verify chain should detect the tampering.
	brokenID, err := svc.VerifyChain(ctx)
	if err == nil {
		t.Fatal("expected chain broken, got nil error")
	}
	if brokenID == "" {
		t.Fatal("expected broken ID, got empty")
	}
}

// TestExportFilterable verifies AUD-014: JSON Lines export filterable by
// time, principal, event type.
func TestExportFilterable(t *testing.T) {
	store := newTestDB(t)
	svc := New(store.Ent)
	ctx := context.Background()

	_ = svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{})
	_ = svc.Record(ctx, "p2", "c2", EventAuthSuccess, map[string]interface{}{})
	_ = svc.Record(ctx, "p1", "c1", EventPrefixClaimed, map[string]interface{}{})

	// Export all records (AUD-015: also records an audit_read event).
	lines, err := svc.Export(ctx, ExportFilter{}, "admin-actor")
	if err != nil {
		t.Fatal(err)
	}
	// 3 events + 1 audit_read = 4
	if len(lines) != 4 {
		t.Fatalf("expected 4 lines, got %d", len(lines))
	}

	// Filter by principal.
	lines, _ = svc.Export(ctx, ExportFilter{PrincipalID: "p1"}, "admin-actor")
	// Only original p1 events (auth success + prefix claimed) = 2
	if len(lines) != 2 {
		t.Fatalf("filter principal=p1: expected 2, got %d", len(lines))
	}

	// Filter by event type.
	lines, _ = svc.Export(ctx, ExportFilter{EventTypes: []string{EventAuthSuccess}}, "admin-actor")
	// Expected: 2 original auth success events (p1 + p2). audit Reads are
	// recorded with actor "admin-actor" (not EventAuthSuccess), so they
	// don't match the event type filter.
	if len(lines) != 2 {
		t.Fatalf("filter event=auth_success: expected 2, got %d", len(lines))
	}
}

// TestAUD015AuditReadsAreAudited verifies that export calls record an
// audit_read event (AUD-015).
func TestAUD015AuditReadsAreAudited(t *testing.T) {
	store := newTestDB(t)
	svc := New(store.Ent)
	ctx := context.Background()

	_ = svc.Record(ctx, "p1", "c1", EventAuthSuccess, map[string]interface{}{})

	// Before export: 1 record.
	_, _ = svc.Export(ctx, ExportFilter{}, "admin")
	// After first export: 2 records (original + audit_read).

	_, _ = svc.Export(ctx, ExportFilter{}, "admin")
	// After second export: 4 (original + 2 audit_reads + 1 more audit_read).
	lines, _ := svc.Export(ctx, ExportFilter{EventTypes: []string{EventAuditRead}}, "admin")
	// 2 prior audit_reads + 1 more = 3 audit_read lines
	if len(lines) != 3 {
		t.Fatalf("expected 3 audit_read events, got %d", len(lines))
	}
}

func TestConcurrentAppendsDoNotForkTheChain(t *testing.T) {
	// AUD-011 / ID-061: the chain is the evidence that records have not been
	// altered. Reading the head and inserting as two statements lets two
	// events recorded in the same instant both claim the same predecessor --
	// three tunnels closing together is enough. The chain forks, and `admin
	// audit verify` reports a break indistinguishable from tampering on a
	// system where nothing was tampered with.
	store := newTestDB(t)
	svc := New(store.Ent)
	db := store.DB

	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs <- svc.Record(context.Background(), "p1", "c1", "prefix_released",
				map[string]interface{}{"i": i})
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	rows, err := db.Query(`SELECT prev_hash, hash FROM audit_event ORDER BY seq`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	var prevs, hashes []string
	for rows.Next() {
		var p, h sql.NullString
		if err := rows.Scan(&p, &h); err != nil {
			t.Fatalf("scan: %v", err)
		}
		prevs = append(prevs, p.String)
		hashes = append(hashes, h.String)
	}
	if len(hashes) != n {
		t.Fatalf("wrote %d records, want %d", len(hashes), n)
	}
	if prevs[0] != "" {
		t.Fatalf("the first record chains from %q, want an empty predecessor", prevs[0])
	}
	for i := 1; i < len(hashes); i++ {
		if prevs[i] != hashes[i-1] {
			t.Fatalf("chain forks at record %d: prev_hash %q does not match the previous record's hash %q",
				i, prevs[i], hashes[i-1])
		}
	}
	// Each predecessor is claimed exactly once; a fork shows up as a repeat.
	seen := map[string]int{}
	for _, p := range prevs[1:] {
		seen[p]++
		if seen[p] > 1 {
			t.Fatalf("predecessor %q is claimed by %d records; the chain forked", p, seen[p])
		}
	}

	if broken, err := svc.VerifyChain(context.Background()); err != nil || broken != "" {
		t.Fatalf("VerifyChain reported a break at %q (err %v) on an untampered chain", broken, err)
	}
}
