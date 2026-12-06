package routing

import (
	"testing"
	"time"
)

// --- helpers ---

func TestStampAndParseStampRoundTrip(t *testing.T) {
	want := time.Date(2026, 8, 25, 10, 30, 0, 123456789, time.UTC)
	if got := parseStamp(stamp(want)); !got.Equal(want) {
		t.Fatalf("round trip = %v, want %v", got, want)
	}
}

func TestParseStampOnGarbage(t *testing.T) {
	if got := parseStamp("not a timestamp"); !got.IsZero() {
		t.Fatalf("parseStamp = %v, want the zero time", got)
	}
}
