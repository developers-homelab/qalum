package foundation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ProvisionPostgresRuntime runs only in the administrator migrator. An empty
// runtime URL leaves login provisioning to the deployment's database operator.
// Existing credentials are never reset by a migration.
func ProvisionPostgresRuntime(ctx context.Context, db *sql.DB, adminURL, runtimeURL string) error {
	if runtimeURL == "" {
		return nil
	}
	admin, err := pgx.ParseConfig(adminURL)
	if err != nil {
		return errors.New("foundation: invalid PostgreSQL administrator URL")
	}
	runtime, err := pgx.ParseConfig(runtimeURL)
	if err != nil {
		return errors.New("foundation: invalid PostgreSQL runtime URL")
	}
	if admin.Host != runtime.Host || admin.Port != runtime.Port || admin.Database != runtime.Database {
		return errors.New("foundation: migration and runtime URLs must name the same PostgreSQL host, port and database")
	}
	if runtime.User == "" || runtime.User == admin.User || runtime.User == "pangolin_app" || runtime.User == "pangolin_worker" || len(runtime.User) > 63 || runtime.Password == "" {
		return errors.New("foundation: runtime URL requires a separate login role and a password")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize repeat deployments against this database.
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('qalum:runtime-role'))"); err != nil {
		return err
	}
	var login, elevated bool
	err = tx.QueryRowContext(ctx, "SELECT rolcanlogin, rolsuper OR rolcreatedb OR rolcreaterole OR rolbypassrls FROM pg_roles WHERE rolname=$1", runtime.User).Scan(&login, &elevated)
	if errors.Is(err, sql.ErrNoRows) {
		var statement string
		if err := tx.QueryRowContext(ctx, "SELECT format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD %L', $1::text, $2::text)", runtime.User, runtime.Password).Scan(&statement); err != nil {
			return fmt.Errorf("foundation: prepare runtime login: %w", redactError(err, runtime.Password))
		}
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("foundation: create runtime login: %w", redactError(err, statement, runtime.Password))
		}
	} else if err != nil {
		return err
	} else if !login || elevated {
		return errors.New("foundation: existing runtime role must allow login without administrator privileges")
	}
	role := pgx.Identifier{runtime.User}.Sanitize()
	if _, err := tx.ExecContext(ctx, "GRANT pangolin_app TO "+role); err != nil {
		return fmt.Errorf("foundation: grant runtime membership: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "GRANT CONNECT ON DATABASE "+pgx.Identifier{runtime.Database}.Sanitize()+" TO "+role); err != nil {
		return fmt.Errorf("foundation: grant runtime connection: %w", err)
	}
	return tx.Commit()
}
