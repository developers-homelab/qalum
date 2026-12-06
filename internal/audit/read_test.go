//go:build integration

package audit

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// read_test.go covers Read: one page of the trail at a time, in chain order
// (ID-063), with time bounds that hold to the instant (AUD-014).

func idsOf(p *Page) string {
	var ids []string
	for _, r := range p.Records {
		ids = append(ids, r.ID)
	}
	return fmt.Sprint(ids)
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("parse %s: %v", s, err)
	}
	return v
}

func TestReadTimeBoundsHoldToTheInstant(t *testing.T) {
	// Found against the real binary on 2026-11-11: `--since 14:37:54Z
	// --until 14:37:55Z` returned nothing of the 268 records of 14:37:54, and
	// `--since :53 --until :54` returned those 268 instead of the 364 of :53.
	// The bounds were compared as strings with the stored RFC3339Nano, where
	// "…:54Z" sorts after "…:54.5Z".
	svc, store := newAudit(t)
	for _, r := range []struct{ id, at string }{
		{"a", "2026-11-11T14:37:53.5Z"},
		{"b", "2026-11-11T14:37:54Z"},
		{"c", "2026-11-11T14:37:54.7357913Z"},
		{"d", "2026-11-11T14:37:55Z"},
		{"e", "2026-11-11T14:37:55.25Z"},
	} {
		recordAt(t, store, r.id, r.at, "p1", EventAuthSuccess)
	}
	ctx := context.Background()
	for _, tc := range []struct {
		since, until, want string
	}{
		{"2026-11-11T14:37:54Z", "2026-11-11T14:37:55Z", "[b c d]"},
		{"2026-11-11T14:37:53Z", "2026-11-11T14:37:54Z", "[a b]"},
		{"2026-11-11T14:37:54.5Z", "2026-11-11T14:37:55.1Z", "[c d]"},
		{"2026-11-11T14:37:55.25Z", "2026-11-11T14:37:56Z", "[e]"},
	} {
		page, err := svc.Read(ctx, Query{Filter: ExportFilter{StartTime: at(t, tc.since), EndTime: at(t, tc.until)}})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if got := idsOf(page); got != tc.want {
			t.Errorf("[%s, %s] = %s, want %s", tc.since, tc.until, got, tc.want)
		}
	}
}

func TestReadPagesTheTrailInChainOrder(t *testing.T) {
	svc, _ := newAudit(t)
	ctx := context.Background()
	for i := 0; i < 7; i++ {
		if err := svc.Record(ctx, "p1", "", EventAuthSuccess, map[string]interface{}{"n": i}); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	for _, newest := range []bool{false, true} {
		var seqs []int64
		cursor := ""
		for pages := 0; ; pages++ {
			if pages > 10 {
				t.Fatal("paging did not end")
			}
			page, err := svc.Read(ctx, Query{NewestFirst: newest, Cursor: cursor, Limit: 3})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if len(page.Records) > 3 {
				t.Fatalf("page of %d", len(page.Records))
			}
			for _, r := range page.Records {
				seqs = append(seqs, r.Seq)
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		want := "[1 2 3 4 5 6 7]"
		if newest {
			want = "[7 6 5 4 3 2 1]"
		}
		if got := fmt.Sprint(seqs); got != want {
			t.Errorf("newest first %v: %s, want %s", newest, got, want)
		}
	}
}

func TestReadKeepsPagingThroughRecordsTheBoundsDrop(t *testing.T) {
	// The database narrows by whole seconds and the exact bound is applied
	// after: a page whose fetched rows are all on the wrong side of the bound
	// must read on rather than come back short or end the listing early.
	svc, store := newAudit(t)
	for i := 0; i < 6; i++ {
		recordAt(t, store, fmt.Sprintf("early%d", i), fmt.Sprintf("2026-11-11T14:37:54.%dZ", i+1), "p1", EventAuthSuccess)
	}
	for i := 0; i < 3; i++ {
		recordAt(t, store, fmt.Sprintf("late%d", i), fmt.Sprintf("2026-11-11T14:37:54.9%dZ", i+1), "p1", EventAuthSuccess)
	}
	page, err := svc.Read(context.Background(), Query{
		Filter: ExportFilter{StartTime: at(t, "2026-11-11T14:37:54.9Z")}, Limit: 2,
	})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got := idsOf(page); got != "[late0 late1]" || page.NextCursor == "" {
		t.Fatalf("first page = %s next %q, want [late0 late1] and a cursor", got, page.NextCursor)
	}
	page, err = svc.Read(context.Background(), Query{
		Filter: ExportFilter{StartTime: at(t, "2026-11-11T14:37:54.9Z")}, Limit: 2, Cursor: page.NextCursor,
	})
	if err != nil || idsOf(page) != "[late2]" || page.NextCursor != "" {
		t.Fatalf("second page = %s next %q err %v, want [late2] and the end", idsOf(page), page.NextCursor, err)
	}
}

func TestReadRefusesACursorItDidNotIssue(t *testing.T) {
	svc, _ := newAudit(t)
	for _, c := range []string{"%%%", "c2VxOi0x", "bm90LWEtc2Vx"} {
		if _, err := svc.Read(context.Background(), Query{Cursor: c}); err != ErrInvalidCursor {
			t.Errorf("cursor %q: err = %v, want ErrInvalidCursor", c, err)
		}
	}
}
