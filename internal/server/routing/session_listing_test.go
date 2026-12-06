//go:build integration

package routing

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/migrations"
)

// session_listing_test.go covers the paged session history behind
// /v1/console/admin/sessions.

func newListingStore(t *testing.T) (SessionStore, *db.Store) {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	store := dbtest.Open(t, schema)
	return NewSessionStore(store.Ent), store
}

// seedSessions inserts n sessions for principalID, one minute apart.
func seedSessions(t *testing.T, s SessionStore, principalID string, n int, closed bool) []*SessionRecord {
	t.Helper()
	base := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	out := make([]*SessionRecord, 0, n)
	for i := 0; i < n; i++ {
		rec := &SessionRecord{
			ID:              fmt.Sprintf("%s-s%02d", principalID, i),
			PrincipalID:     principalID,
			CredentialID:    "cred-" + principalID,
			AllocatedPrefix: fmt.Sprintf("p%02d", i),
			StartedAt:       base.Add(time.Duration(i) * time.Minute),
		}
		if err := s.InsertSession(context.Background(), rec); err != nil {
			t.Fatalf("InsertSession: %v", err)
		}
		if closed {
			if err := s.UpdateSessionOnClose(context.Background(), rec.ID,
				rec.StartedAt.Add(time.Minute), "closed", 10, 20, 3); err != nil {
				t.Fatalf("UpdateSessionOnClose: %v", err)
			}
		}
		out = append(out, rec)
	}
	return out
}

func TestListSessionsReturnsNewestFirst(t *testing.T) {
	s, _ := newListingStore(t)
	seedSessions(t, s, "alice", 4, true)

	page, err := s.ListSessions(context.Background(), SessionFilter{})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(page.Sessions) != 4 {
		t.Fatalf("got %d sessions, want 4", len(page.Sessions))
	}
	for i := 1; i < len(page.Sessions); i++ {
		if !page.Sessions[i-1].StartedAt.After(page.Sessions[i].StartedAt) {
			t.Fatalf("not newest first at %d: %v then %v", i,
				page.Sessions[i-1].StartedAt, page.Sessions[i].StartedAt)
		}
	}
	// Closed rows carry what AUD-002 asks them to.
	first := page.Sessions[0]
	if first.EndedAt == nil || first.EndReason == "" {
		t.Fatal("a closed session has no ended_at or end_reason")
	}
	if first.BytesIn != 10 || first.BytesOut != 20 || first.RequestCount != 3 {
		t.Fatalf("counters = %d/%d/%d, want 10/20/3", first.BytesIn, first.BytesOut, first.RequestCount)
	}
}

func TestListSessionsFiltersByPrincipal(t *testing.T) {
	s, _ := newListingStore(t)
	seedSessions(t, s, "alice", 3, true)
	seedSessions(t, s, "bob", 2, true)

	page, err := s.ListSessions(context.Background(), SessionFilter{PrincipalID: "alice"})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(page.Sessions) != 3 {
		t.Fatalf("alice has %d sessions, want 3", len(page.Sessions))
	}
	for _, rec := range page.Sessions {
		if rec.PrincipalID != "alice" {
			t.Fatalf("listing for alice returned %q", rec.PrincipalID)
		}
	}
	n, err := s.CountSessionsByPrincipal(context.Background(), "bob")
	if err != nil {
		t.Fatalf("CountSessionsByPrincipal: %v", err)
	}
	if n != 2 {
		t.Fatalf("bob session count = %d, want 2", n)
	}
}

func TestListSessionsFiltersByTimeAndOpenState(t *testing.T) {
	s, _ := newListingStore(t)
	base := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	seedSessions(t, s, "alice", 5, true)        // 00:00 .. 00:04, closed
	open := seedSessions(t, s, "bob", 1, false) // 00:00, still open

	page, err := s.ListSessions(context.Background(), SessionFilter{Since: base.Add(3 * time.Minute)})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(page.Sessions) != 2 {
		t.Fatalf("since-filtered listing = %d rows, want 2", len(page.Sessions))
	}

	page, err = s.ListSessions(context.Background(), SessionFilter{Until: base.Add(time.Minute)})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	// alice at 00:00 and 00:01, plus bob at 00:00.
	if len(page.Sessions) != 3 {
		t.Fatalf("until-filtered listing = %d rows, want 3", len(page.Sessions))
	}

	page, err = s.ListSessions(context.Background(), SessionFilter{OpenOnly: true})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(page.Sessions) != 1 || page.Sessions[0].ID != open[0].ID {
		t.Fatalf("open listing = %v, want just %q", page.Sessions, open[0].ID)
	}
}

func TestListSessionsPagesWithoutGapsOrRepeats(t *testing.T) {
	s, _ := newListingStore(t)
	seedSessions(t, s, "alice", 11, true)

	seen := map[string]bool{}
	filter := SessionFilter{Limit: 4}
	for i := 0; ; i++ {
		if i > 20 {
			t.Fatal("paging did not terminate")
		}
		page, err := s.ListSessions(context.Background(), filter)
		if err != nil {
			t.Fatalf("ListSessions: %v", err)
		}
		for _, rec := range page.Sessions {
			if seen[rec.ID] {
				t.Fatalf("%q appeared on two pages", rec.ID)
			}
			seen[rec.ID] = true
		}
		if page.NextCursor == "" {
			break
		}
		filter.Cursor = page.NextCursor
	}
	if len(seen) != 11 {
		t.Fatalf("paged %d sessions, want 11", len(seen))
	}
}

func TestSessionPageSizeIsCapped(t *testing.T) {
	s, _ := newListingStore(t)
	seedSessions(t, s, "alice", MaxSessionPageSize+3, true)

	page, err := s.ListSessions(context.Background(), SessionFilter{Limit: 5000})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(page.Sessions) != MaxSessionPageSize {
		t.Fatalf("page size = %d, want the %d cap", len(page.Sessions), MaxSessionPageSize)
	}
}

func TestSessionListingRefusesAnInvalidCursor(t *testing.T) {
	s, _ := newListingStore(t)
	seedSessions(t, s, "alice", 2, true)

	_, err := s.ListSessions(context.Background(), SessionFilter{Cursor: "!!!not-a-cursor"})
	if !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("err = %v, want ErrInvalidCursor", err)
	}
}
