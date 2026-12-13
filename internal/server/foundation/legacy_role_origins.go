package foundation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
)

// prepareLegacyRoleOrigins supplies v0.8.0's reconciliation table from Qalum's
// persisted grant-source records. It never classifies an unknown assignment or
// changes a framework migration/ledger. Re-running preserves reviewed origins.
func prepareLegacyRoleOrigins(ctx context.Context, db *sql.DB, dialect database.Dialect) error {
	d := dialect.Effective()
	assignments := d.Table("pangolin_security", "role_assignments")
	rows, err := db.QueryContext(ctx, "SELECT origin FROM "+assignments+" LIMIT 0")
	if err == nil {
		return rows.Close() // Already upgraded.
	}
	if missingSQLObject(err, "table") {
		return nil
	} // Fresh installation.
	if !missingSQLObject(err, "column") {
		return fmt.Errorf("foundation: inspect legacy role assignments: %w", err)
	}

	// Use the exact table definition shipped by the immutable upstream migration.
	raw, err := fs.ReadFile(policydb.MigrationsFor(d.Engine), "4920005_policy_role_assignment_origin.sql")
	if err != nil {
		return err
	}
	start := strings.Index(string(raw), "CREATE TABLE IF NOT EXISTS")
	if start < 0 {
		return errors.New("foundation: legacy role reconciliation definition missing")
	}
	statement := string(raw)[start:]
	end := strings.Index(statement, ";")
	if end < 0 {
		return errors.New("foundation: legacy role reconciliation definition incomplete")
	}
	if _, err := db.ExecContext(ctx, statement[:end+1]); err != nil {
		return fmt.Errorf("foundation: prepare legacy role reconciliation: %w", err)
	}

	rows, err = db.QueryContext(ctx, "SELECT a.tenant_id,a.scope_kind,a.scope_id,a.principal_kind,a.principal_id,a.role_id,s.source FROM "+assignments+" a JOIN qalum_role_grant_sources s ON s.tenant_id=a.tenant_id AND s.principal_id=a.principal_id AND s.role_id=a.role_id WHERE a.principal_kind='user'")
	if err != nil {
		return fmt.Errorf("foundation: read recorded Qalum role sources before upgrading: %w", err)
	}
	var values [][]any
	for rows.Next() {
		var tenant, kind, id, principalKind, principal, role, source string
		if err := rows.Scan(&tenant, &kind, &id, &principalKind, &principal, &role, &source); err != nil {
			rows.Close()
			return err
		}
		if tenant != HostTenantID || kind != HostScopeRef.Kind || id != HostScopeRef.ID {
			continue
		}
		origin := ""
		switch source {
		case "manual", "seed":
			origin = policy.OriginManual
		case "claim":
			origin = RoleOriginClaim
		}
		if origin != "" {
			values = append(values, []any{tenant, kind, id, principalKind, principal, role, origin})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	table := d.Table("pangolin_security", "legacy_role_origins")
	insert := d.InsertIgnoreSQL(table, []string{"tenant_id", "scope_kind", "scope_id", "principal_kind", "principal_id", "role_id", "origin"})
	for _, value := range values {
		if _, err := tx.ExecContext(ctx, insert, value...); err != nil {
			return err
		}
	}
	var unknown int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+assignments+" a WHERE NOT EXISTS (SELECT 1 FROM "+table+" d WHERE a.tenant_id=d.tenant_id AND a.scope_kind=d.scope_kind AND a.scope_id=d.scope_id AND a.principal_kind=d.principal_kind AND a.principal_id=d.principal_id AND a.role_id=d.role_id)").Scan(&unknown); err != nil {
		return err
	}
	if unknown != 0 {
		return fmt.Errorf("foundation: %d legacy role assignments have no recorded source; reconcile pangolin_security.legacy_role_origins before upgrading to panGOlin v0.8.0", unknown)
	}
	return tx.Commit()
}

func missingSQLObject(err error, object string) bool {
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		if object == "table" {
			return state.SQLState() == "42P01" || state.SQLState() == "42S02"
		}
		return state.SQLState() == "42703" || state.SQLState() == "42S22"
	}
	message := strings.ToLower(err.Error())
	if object == "table" {
		return strings.Contains(message, "no such table") || strings.Contains(message, "doesn't exist")
	}
	return strings.Contains(message, "no such column") || strings.Contains(message, "unknown column")
}
