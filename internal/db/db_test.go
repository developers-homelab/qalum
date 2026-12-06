package db

import (
	"testing"
)

func TestSchemaRejectsDuplicateVersions(t *testing.T) {
	m := Migration{Version: 1, Statements: []string{"SELECT 1"}}
	if _, err := NewSchema(m, m); err == nil {
		t.Fatal("expected error for duplicate migration version")
	}
}

func TestSchemaVersionsAscends(t *testing.T) {
	s, err := NewSchema(
		Migration{Version: 3, Statements: []string{"SELECT 3"}},
		Migration{Version: 1, Statements: []string{"SELECT 1"}},
		Migration{Version: 2, Statements: []string{"SELECT 2"}},
	)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	got := s.Versions()
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("versions = %v, want [1 2 3]", got)
	}
	if s.LatestVersion() != 3 {
		t.Fatalf("latest = %d, want 3", s.LatestVersion())
	}
}
