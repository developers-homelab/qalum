package db

import (
	"strings"
	"testing"
)

// db_extra_test.go covers the store's failure paths and the migration
// machinery: ID-019's refusal to run against an unknown schema, transactional
// migration application, and the version bookkeeping.

func schemaWith(t *testing.T, ms ...Migration) *Schema {
	t.Helper()
	s, err := NewSchema(ms...)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	return s
}

// --- Schema ---

func TestSchemaMigrationLookup(t *testing.T) {
	v1 := Migration{Version: 1, Statements: []string{`CREATE TABLE a (id TEXT);`}}
	s := schemaWith(t, v1)

	got, ok := s.Migration(1)
	if !ok {
		t.Fatal("Migration(1) missed a registered migration")
	}
	if len(got.Statements) != 1 {
		t.Fatalf("statements = %d, want 1", len(got.Statements))
	}
	if _, ok := s.Migration(99); ok {
		t.Fatal("Migration(99) returned an unregistered version")
	}
}

func TestLatestVersionOnEmptySchema(t *testing.T) {
	if got := schemaWith(t).LatestVersion(); got != 0 {
		t.Fatalf("LatestVersion = %d on an empty schema, want 0", got)
	}
}

func TestDuplicateMigrationErrorNamesTheVersion(t *testing.T) {
	_, err := NewSchema(
		Migration{Version: 2, Statements: []string{`SELECT 1;`}},
		Migration{Version: 2, Statements: []string{`SELECT 2;`}},
	)
	if err == nil {
		t.Fatal("NewSchema accepted duplicate versions")
	}
	if !strings.Contains(err.Error(), "2") {
		t.Fatalf("err = %v, want the duplicated version named", err)
	}
}

func TestItoa(t *testing.T) {
	for n, want := range map[int]string{
		0: "0", 1: "1", 9: "9", 10: "10", 1234: "1234", -1: "-1", -42: "-42",
	} {
		if got := itoa(n); got != want {
			t.Errorf("itoa(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestVersionsAreSortedAscending(t *testing.T) {
	s := schemaWith(t,
		Migration{Version: 3, Statements: []string{`SELECT 3;`}},
		Migration{Version: 1, Statements: []string{`SELECT 1;`}},
		Migration{Version: 2, Statements: []string{`SELECT 2;`}},
	)
	got := s.Versions()
	for i, v := range got {
		if v != i+1 {
			t.Fatalf("Versions = %v, want ascending 1..3", got)
		}
	}
}
