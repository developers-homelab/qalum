//go:build integration

package sqlitestore

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

// listing_test.go covers the paged principal listing (CN-042). The properties
// worth asserting are the ones an offset-based implementation gets wrong: no
// row is skipped or repeated while the table changes underneath the reader,
// and a full last page is still a last page.

func seedPrincipals(t *testing.T, s *PrincipalStore, n int) []*identity.Principal {
	t.Helper()
	base := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	out := make([]*identity.Principal, 0, n)
	for i := 0; i < n; i++ {
		p := &identity.Principal{
			ID:      fmt.Sprintf("p-%02d", i),
			Issuer:  "local",
			Subject: fmt.Sprintf("user%02d", i),
			Status:  identity.StatusActive,
			// One minute apart, so the ordering is deterministic and the
			// cursor has something to be a position in.
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
		}
		if err := s.CreatePrincipal(context.Background(), p); err != nil {
			t.Fatalf("CreatePrincipal: %v", err)
		}
		out = append(out, p)
	}
	return out
}

// pageThrough walks every page and returns the ids in order.
func pageThrough(t *testing.T, s *PrincipalStore, f identity.PrincipalFilter) []string {
	t.Helper()
	var ids []string
	seen := map[string]bool{}
	for i := 0; ; i++ {
		if i > 50 {
			t.Fatal("paging did not terminate")
		}
		page, err := s.ListPrincipals(context.Background(), f)
		if err != nil {
			t.Fatalf("ListPrincipals: %v", err)
		}
		for _, p := range page.Principals {
			if seen[p.ID] {
				t.Fatalf("%q appeared on two pages", p.ID)
			}
			seen[p.ID] = true
			ids = append(ids, p.ID)
		}
		if page.NextCursor == "" {
			return ids
		}
		f.Cursor = page.NextCursor
	}
}

func TestListPrincipalsReturnsNewestFirst(t *testing.T) {
	s, _, _, _ := newStores(t)
	seedPrincipals(t, s, 5)

	page, err := s.ListPrincipals(context.Background(), identity.PrincipalFilter{})
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if len(page.Principals) != 5 {
		t.Fatalf("got %d principals, want 5", len(page.Principals))
	}
	want := []string{"p-04", "p-03", "p-02", "p-01", "p-00"}
	for i, p := range page.Principals {
		if p.ID != want[i] {
			t.Fatalf("position %d = %q, want %q", i, p.ID, want[i])
		}
	}
	if page.NextCursor != "" {
		t.Error("a complete listing reported a next page")
	}
}

func TestListPrincipalsPagesWithoutGapsOrRepeats(t *testing.T) {
	s, _, _, _ := newStores(t)
	seedPrincipals(t, s, 12)

	ids := pageThrough(t, s, identity.PrincipalFilter{Limit: 5})
	if len(ids) != 12 {
		t.Fatalf("paged %d principals, want 12: %v", len(ids), ids)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] >= ids[i-1] {
			t.Fatalf("order broke at %d: %v", i, ids)
		}
	}
}

// The classic off-by-one: when the last page is exactly full, a caller that
// stops on "fewer rows than the limit" never stops, and one that reports a
// cursor sends the caller to an empty page. The row-beyond-the-page approach
// has to get this exactly right.
func TestAFullLastPageIsStillTheLastPage(t *testing.T) {
	s, _, _, _ := newStores(t)
	seedPrincipals(t, s, 10)

	first, err := s.ListPrincipals(context.Background(), identity.PrincipalFilter{Limit: 5})
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if first.NextCursor == "" {
		t.Fatal("the first of two pages reported no next page")
	}
	second, err := s.ListPrincipals(context.Background(), identity.PrincipalFilter{Limit: 5, Cursor: first.NextCursor})
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if len(second.Principals) != 5 {
		t.Fatalf("second page has %d rows, want 5", len(second.Principals))
	}
	if second.NextCursor != "" {
		t.Fatal("a full last page reported another page after it")
	}
}

// Rows are created while an operator pages. Keyset paging must not shift the
// rows they have not read yet -- with an offset, a row inserted at the head
// pushes one row into the next page unseen.
func TestPagingIsStableWhenRowsAreInserted(t *testing.T) {
	s, _, _, _ := newStores(t)
	seeded := seedPrincipals(t, s, 6)

	first, err := s.ListPrincipals(context.Background(), identity.PrincipalFilter{Limit: 3})
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}

	// A newer principal arrives between the two reads.
	newer := &identity.Principal{
		ID: "p-99", Issuer: "local", Subject: "latecomer",
		Status: identity.StatusActive, CreatedAt: time.Now().UTC(),
	}
	if err := s.CreatePrincipal(context.Background(), newer); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}

	second, err := s.ListPrincipals(context.Background(), identity.PrincipalFilter{Limit: 3, Cursor: first.NextCursor})
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	got := []string{}
	for _, p := range second.Principals {
		got = append(got, p.ID)
	}
	// The second page is the three older ones, unaffected by the insert.
	want := []string{seeded[2].ID, seeded[1].ID, seeded[0].ID}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("second page = %v, want %v -- an insert shifted the window", got, want)
		}
	}
}

func TestListPrincipalsFiltersByStatusAndAdminFlag(t *testing.T) {
	s, _, _, _ := newStores(t)
	ps := seedPrincipals(t, s, 4)

	if err := s.SetPrincipalStatus(context.Background(), ps[0].ID, identity.StatusSuspended); err != nil {
		t.Fatalf("SetPrincipalStatus: %v", err)
	}
	ps[1].IsAdmin = true
	if err := s.UpdatePrincipal(context.Background(), ps[1]); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}

	suspended, err := s.ListPrincipals(context.Background(), identity.PrincipalFilter{Status: identity.StatusSuspended})
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if len(suspended.Principals) != 1 || suspended.Principals[0].ID != ps[0].ID {
		t.Fatalf("suspended listing = %v, want just %q", suspended.Principals, ps[0].ID)
	}

	admins, err := s.ListPrincipals(context.Background(), identity.PrincipalFilter{Role: identity.RoleAdmin})
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if len(admins.Principals) != 1 || admins.Principals[0].ID != ps[1].ID {
		t.Fatalf("admin listing = %v, want just %q", admins.Principals, ps[1].ID)
	}
}

// CN-042: the page size is bounded by the store, not by the caller. A client
// asking for a million rows gets the maximum, not a million.
func TestPageSizeIsCappedByTheStore(t *testing.T) {
	s, _, _, _ := newStores(t)
	seedPrincipals(t, s, MaxPageSize+5)

	page, err := s.ListPrincipals(context.Background(), identity.PrincipalFilter{Limit: 100000})
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if len(page.Principals) != MaxPageSize {
		t.Fatalf("page size = %d, want the %d cap", len(page.Principals), MaxPageSize)
	}
	if page.NextCursor == "" {
		t.Error("the capped page reported no continuation, so the rest is unreachable")
	}
}

func TestAnInvalidCursorIsRefused(t *testing.T) {
	s, _, _, _ := newStores(t)
	seedPrincipals(t, s, 2)

	for name, cursor := range map[string]string{
		"not base64":   "!!!!",
		"no separator": "aGVsbG8",
		"empty half":   "AGFiYw",
	} {
		_, err := s.ListPrincipals(context.Background(), identity.PrincipalFilter{Cursor: cursor})
		if !errors.Is(err, identity.ErrInvalidCursor) {
			t.Errorf("%s: err = %v, want ErrInvalidCursor", name, err)
		}
	}
}

func TestCountAdminsCountsOnlyActiveAdmins(t *testing.T) {
	s, _, _, _ := newStores(t)
	ps := seedPrincipals(t, s, 3)

	if n, err := s.CountAdmins(context.Background()); err != nil || n != 0 {
		t.Fatalf("CountAdmins = %d, %v; want 0", n, err)
	}
	for _, p := range ps[:2] {
		p.IsAdmin = true
		if err := s.UpdatePrincipal(context.Background(), p); err != nil {
			t.Fatalf("UpdatePrincipal: %v", err)
		}
	}
	if n, err := s.CountAdmins(context.Background()); err != nil || n != 2 {
		t.Fatalf("CountAdmins = %d, %v; want 2", n, err)
	}
	// CN-024 counts administrators who can actually act, so a suspended one
	// does not hold the deployment's last admin slot.
	if err := s.SetPrincipalStatus(context.Background(), ps[0].ID, identity.StatusSuspended); err != nil {
		t.Fatalf("SetPrincipalStatus: %v", err)
	}
	if n, err := s.CountAdmins(context.Background()); err != nil || n != 1 {
		t.Fatalf("CountAdmins after suspension = %d, %v; want 1", n, err)
	}
}
