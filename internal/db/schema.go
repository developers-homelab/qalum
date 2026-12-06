package db

import (
	"context"
	"sort"
)

// Migration is a single forward-only schema change. Migrations are never
// edited after release; a new version is added instead. Version numbers are
// monotonic and gapless from 1.
type Migration struct {
	Version    int
	Statements []string
}

// Schema holds the registered migrations for a database.
type Schema struct {
	migrations map[int]Migration
}

// NewSchema builds a Schema from the given migrations. Duplicate versions are
// an error.
func NewSchema(ms ...Migration) (*Schema, error) {
	m := make(map[int]Migration, len(ms))
	for _, mig := range ms {
		if _, dup := m[mig.Version]; dup {
			return nil, duplicateMigrationError{mig.Version}
		}
		m[mig.Version] = mig
	}
	return &Schema{migrations: m}, nil
}

// LatestVersion returns the highest registered migration version, or 0 when
// no migrations are registered (fresh database).
func (s *Schema) LatestVersion() int {
	max := 0
	for v := range s.migrations {
		if v > max {
			max = v
		}
	}
	return max
}

// Versions returns registered versions in ascending order.
func (s *Schema) Versions() []int {
	vs := make([]int, 0, len(s.migrations))
	for v := range s.migrations {
		vs = append(vs, v)
	}
	sort.Ints(vs)
	return vs
}

// Migration returns the migration registered at version v, or (zero, false).
func (s *Schema) Migration(v int) (Migration, bool) {
	m, ok := s.migrations[v]
	return m, ok
}

// CurrentVersion reports the on-disk schema version.
func (s *Store) CurrentVersion(ctx context.Context) (int, error) {
	return s.currentVersion(ctx)
}

type duplicateMigrationError struct{ v int }

func (e duplicateMigrationError) Error() string {
	return "duplicate migration version: " + itoa(e.v)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
