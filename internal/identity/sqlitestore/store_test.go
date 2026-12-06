package sqlitestore

import (
	"errors"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/identity"
)

// --- helpers ---

func TestNowStampAndParseStampRoundTrip(t *testing.T) {
	want := time.Date(2026, 8, 25, 10, 30, 0, 123456789, time.UTC)
	if got := parseStamp(nowStamp(want)); !got.Equal(want) {
		t.Fatalf("round trip = %v, want %v", got, want)
	}
}

func TestNowStampSubstitutesNowForTheZeroTime(t *testing.T) {
	// Now as the stamp was made, however long that took: between the two
	// readings of the clock around it (wall clock; the stamp has no monotonic).
	before := time.Now().Round(0)
	got := parseStamp(nowStamp(time.Time{}))
	after := time.Now().Round(0)
	if got.IsZero() {
		t.Fatal("a zero time was stored as a zero stamp")
	}
	if got.Before(before) || got.After(after) {
		t.Fatalf("substituted stamp = %v, want the time it was made, between %v and %v", got, before, after)
	}
}

func TestParseStampOnGarbageYieldsZeroTime(t *testing.T) {
	if got := parseStamp("not a timestamp"); !got.IsZero() {
		t.Fatalf("parseStamp = %v, want the zero time", got)
	}
}

func TestNormalizeUniqueErrOnlyWrapsConstraintViolations(t *testing.T) {
	if got := normalizeUniqueErr(nil, identity.ErrAlreadyExists); got != nil {
		t.Fatalf("normalizeUniqueErr(nil) = %v, want nil", got)
	}
	other := errors.New("disk full")
	if got := normalizeUniqueErr(other, identity.ErrAlreadyExists); !errors.Is(got, other) || errors.Is(got, identity.ErrAlreadyExists) {
		t.Fatalf("an unrelated error was rewritten: %v", got)
	}
	unique := &ent.ConstraintError{}
	if got := normalizeUniqueErr(unique, identity.ErrAlreadyExists); !errors.Is(got, identity.ErrAlreadyExists) {
		t.Fatalf("a constraint violation was not normalised: %v", got)
	}
}

func TestUnusedStatusHelpersAreDeadCode(t *testing.T) {
	// statusForInt and parseInt are not referenced anywhere: status is stored
	// as text and read back as text, so the integer mapping describes a schema
	// that does not exist. Kept covered so the behaviour is at least pinned
	// while they remain in the tree.
	if got := statusForInt(0); got != "active" {
		t.Errorf("statusForInt(0) = %q, want active", got)
	}
	if got := statusForInt(1); got != "suspended" {
		t.Errorf("statusForInt(1) = %q, want suspended", got)
	}
	if got := statusForInt(99); got != "active" {
		t.Errorf("statusForInt(99) = %q, want active", got)
	}
	if got := parseInt(42); got != 42 {
		t.Errorf("parseInt(42) = %d, want 42", got)
	}
}
