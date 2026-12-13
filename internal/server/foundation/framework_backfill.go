package foundation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pressly/goose/v3"
)

var frameworkBackfillMu sync.Mutex

// The SDK runner does not expose Goose's out-of-order option. App versions
// start at 5000000, so a later SDK release adds migrations below an installed
// app's high-water mark. Only the published v0.8.0 framework range is eligible.
// Call this only after the SDK has validated the bundle and recorded checksums
// and returned Goose's ordering error. Run the SDK again afterward, including
// on failure, so it records checksums for any successfully applied versions.
func backfillFrameworkMigrations(ctx context.Context, db *sql.DB, dialect database.Dialect) (returned error) {
	frameworkBackfillMu.Lock()
	defer frameworkBackfillMu.Unlock()
	d := dialect.Effective()
	directory, err := os.MkdirTemp("", "qalum-framework-migrations-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	for _, source := range CoreMigrations(d.Engine) {
		entries, err := fs.ReadDir(source.FS, ".")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			prefix, _, _ := strings.Cut(entry.Name(), "_")
			version, err := strconv.ParseInt(prefix, 10, 64)
			if err != nil || !strings.HasSuffix(entry.Name(), ".sql") || version < 4920001 || version > 4920009 {
				continue
			}
			raw, err := fs.ReadFile(source.FS, entry.Name())
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(directory, entry.Name()), raw, 0o600); err != nil {
				return err
			}
		}
	}
	gooseDialect, table := goose.DialectSQLite3, "pangolin_goose_db_version"
	var locker migration.Locker
	switch d.Engine {
	case database.EnginePostgres:
		gooseDialect, table = goose.DialectPostgres, "pangolin.goose_db_version"
		locker = migration.PostgresLocker{DB: db}
	case database.EngineMySQL:
		gooseDialect = goose.DialectMySQL
		locker = migration.MySQLLocker{DB: db}
	}
	if locker != nil {
		owned, err := locker.Acquire(ctx, migration.LockKey)
		if err != nil {
			return err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			returned = errors.Join(returned, owned.Release(cleanup))
		}()
	}
	provider, err := goose.NewProvider(gooseDialect, db, os.DirFS(directory), goose.WithTableName(table), goose.WithAllowOutofOrder(true))
	if err != nil {
		return err
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("framework migration backfill: %w", err)
	}
	return nil
}

// Goose exposes this condition as a formatted error, without a typed sentinel.
func frameworkOrderingError(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "detected ") && strings.Contains(err.Error(), "missing (out-of-order)")
}
