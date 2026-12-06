package console

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// paging_test.go covers CN-042 and CN-044 for the listings paged in the
// handler: one page at a time, a cursor that keeps its place, and the same
// refusals the store-paged listings give.

type item struct {
	at time.Time
	id string
}

func itemKey(i item) sortKey { return sortKey{at: stampKey(i.at), id: i.id} }

func items(n int) []item {
	base := time.Date(2026, 11, 11, 14, 37, 54, 0, time.UTC)
	out := make([]item, n)
	for i := range out {
		// Whole seconds and fractions mixed: "…:54Z" and "…:54.5Z" are where a
		// variable-width timestamp sorts wrong.
		out[i] = item{at: base.Add(time.Duration(i) * 500 * time.Millisecond), id: fmt.Sprintf("i%02d", i)}
	}
	return out
}

func walk(t *testing.T, all []item, desc bool, limit int) []string {
	t.Helper()
	var got []string
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > len(all)+1 {
			t.Fatal("paging did not end")
		}
		page, next, err := pageOf(all, itemKey, desc, pageRequest{cursor: cursor, limit: limit})
		if err != nil {
			t.Fatalf("pageOf: %v", err)
		}
		if len(page) > limit {
			t.Fatalf("page of %d, limit %d", len(page), limit)
		}
		for _, it := range page {
			got = append(got, it.id)
		}
		if next == "" {
			return got
		}
		cursor = next
	}
}

func TestPageOfWalksEveryItemOnceInOrder(t *testing.T) {
	all := items(7)
	if got := fmt.Sprint(walk(t, all, true, 3)); got != "[i06 i05 i04 i03 i02 i01 i00]" {
		t.Errorf("newest first = %s", got)
	}
	if got := fmt.Sprint(walk(t, all, false, 3)); got != "[i00 i01 i02 i03 i04 i05 i06]" {
		t.Errorf("oldest first = %s", got)
	}
	// A full last page is still the last page: no empty page after it.
	if got := fmt.Sprint(walk(t, items(6), true, 3)); got != "[i05 i04 i03 i02 i01 i00]" {
		t.Errorf("exact multiple = %s", got)
	}
}

func TestPageOfKeepsItsPlaceWhenRowsChange(t *testing.T) {
	all := items(6)
	first, next, err := pageOf(all, itemKey, true, pageRequest{limit: 2})
	if err != nil || len(first) != 2 || first[1].id != "i04" {
		t.Fatalf("first page = %v, %v", first, err)
	}
	// A newer row arrives and a row already shown goes away. An offset would
	// now skip i03; the keyset continues after i04 whatever happened above it.
	changed := append([]item{{at: all[5].at.Add(time.Hour), id: "new"}}, all[:5]...)
	second, _, err := pageOf(changed, itemKey, true, pageRequest{cursor: next, limit: 2})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(second) != 2 || second[0].id != "i03" || second[1].id != "i02" {
		t.Errorf("second page = %v, want i03 i02", second)
	}
}

func TestPageOfRefusesACursorItDidNotIssue(t *testing.T) {
	for _, cursor := range []string{"%%%", "bm8tc2VwYXJhdG9y"} {
		if _, _, err := pageOf(items(3), itemKey, true, pageRequest{cursor: cursor, limit: 2}); err != errInvalidCursor {
			t.Errorf("cursor %q: err = %v, want errInvalidCursor", cursor, err)
		}
	}
}

func TestListParamsBoundThePageSize(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  int
	}{{"", defaultPageSize}, {"?limit=7", 7}, {"?limit=1000", maxPageSize}} {
		req, ok := listParams(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x"+tc.query, nil))
		if !ok || req.limit != tc.want {
			t.Errorf("%q: limit %d (ok %v), want %d", tc.query, req.limit, ok, tc.want)
		}
	}
	for _, query := range []string{"?limit=0", "?limit=-1", "?limit=x", "?limt=5"} {
		rec := httptest.NewRecorder()
		if _, ok := listParams(rec, httptest.NewRequest(http.MethodGet, "/x"+query, nil)); ok || rec.Code != http.StatusBadRequest {
			t.Errorf("%q: accepted (status %d), want 400", query, rec.Code)
		}
	}
}
