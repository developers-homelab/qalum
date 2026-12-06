package db

import (
	"context"
	"fmt"
)

// OpenLegacy opens the database and applies only the frozen hand-written
// migrations in schema, exactly as Open did before the move to Ent. It never
// creates the Ent schema.
//
// It exists so the tests of those migrations can keep exercising them against
// a real database, and so a test can build a database as an older release left
// it before handing it to Open. Production code calls Open.
func OpenLegacy(ctx context.Context, path string, schema *Schema) (*Store, error) {
	s, err := openSQLite(ctx, path, schema)
	if err != nil {
		return nil, err
	}
	if err := s.migrateLegacyOnly(ctx); err != nil {
		_ = s.DB.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrateLegacyOnly(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS schema_meta (
    key   TEXT PRIMARY KEY,
    value INTEGER NOT NULL
);`); err != nil {
		return fmt.Errorf("create schema_meta: %w", err)
	}
	current, err := s.currentVersion(ctx)
	if err != nil {
		return err
	}
	latest := s.schema.LatestVersion()
	if current > latest {
		return fmt.Errorf("schema version %d is newer than the highest migration %d; refusing to start (ID-019)", current, latest)
	}
	return s.migrateLegacy(ctx, current)
}
