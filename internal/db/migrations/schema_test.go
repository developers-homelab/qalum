package migrations

import (
	"testing"
)

func TestSchemaBuilds(t *testing.T) {
	s, err := Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	if s.LatestVersion() != 9 {
		t.Fatalf("latest version = %d, want 9", s.LatestVersion())
	}
}

func TestAllReturnsOrderedMigrations(t *testing.T) {
	ms, err := All()
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(ms) == 0 {
		t.Fatal("All returned no migrations")
	}
	for i, m := range ms {
		if m.Version != i+1 {
			t.Fatalf("migration %d has version %d; versions must be gapless from 1", i, m.Version)
		}
		if len(m.Statements) == 0 {
			t.Fatalf("migration %d has no statements", m.Version)
		}
	}
}
