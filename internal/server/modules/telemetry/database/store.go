package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/telemetry/contracts"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the 3-dialect telemetry SQL migrations for engine.
func MigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(migrationsMySQL, "migrations_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(migrationsSQLite, "migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(migrationsPostgres, "migrations_postgres")
		return sub
	}
}

// MigrationSource returns the Goose migration module descriptor for modules/telemetry.
func MigrationSource(engine dbport.Engine) foundation.MigrationSource {
	return foundation.MigrationSource{
		Module:    "qalum_telemetry",
		DependsOn: []string{"tenancy"},
		FS:        MigrationsFor(engine),
	}
}

// Store persists qalum_sessions strictly inside an active UOW via database.CurrentWithScope.
type Store struct {
	dialect dbport.Dialect
}

// NewStore constructs a UOW-only session ledger store for dialect.
func NewStore(dialect dbport.Dialect) *Store {
	return &Store{dialect: dialect.Effective()}
}

const sessionCols = "id, principal_id, principal_label_snapshot, credential_id, requested_prefix, allocated_prefix, started_at, ended_at, end_reason, client_address, client_address_trusted, bytes_in, bytes_out, request_count"

// Insert records a newly opened tunnel session.
func (s *Store) Insert(ctx context.Context, r *contracts.SessionRecord) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"INSERT INTO qalum_sessions (tenant_id, %s) VALUES (%s)",
		sessionCols,
		d.Placeholders(1, 15),
	)
	var ended any
	if r.EndedAt != nil {
		ended = dbport.TimestampParam(d, r.EndedAt.UTC())
	}
	_, err = ex.Exec(ctx, q,
		owner.TenantID,
		r.ID,
		r.PrincipalID,
		r.PrincipalLabelSnapshot,
		r.CredentialID,
		r.RequestedPrefix,
		r.AllocatedPrefix,
		dbport.TimestampParam(d, r.StartedAt.UTC()),
		ended,
		r.EndReason,
		r.ClientAddress,
		r.ClientAddressTrusted,
		r.BytesIn,
		r.BytesOut,
		r.RequestCount,
	)
	return err
}

// UpdateOnReclaim reopens a session reclaimed inside the grace period (AUD-003).
func (s *Store) UpdateOnReclaim(ctx context.Context, id string) (int64, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return 0, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"UPDATE qalum_sessions SET ended_at = NULL, end_reason = '' WHERE tenant_id = %s AND id = %s",
		d.Placeholder(1), d.Placeholder(2),
	)
	res, err := ex.Exec(ctx, q, owner.TenantID, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}

// UpdateOnClose stamps a closed session's end time, reason, and traffic counters (AUD-001/002).
func (s *Store) UpdateOnClose(ctx context.Context, id string, endedAt time.Time, reason string, bytesIn, bytesOut, reqCount int64) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"UPDATE qalum_sessions SET ended_at = %s, end_reason = %s, bytes_in = bytes_in + %s, bytes_out = bytes_out + %s, request_count = request_count + %s WHERE tenant_id = %s AND id = %s",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	_, err = ex.Exec(ctx, q,
		dbport.TimestampParam(d, endedAt.UTC()),
		reason,
		bytesIn,
		bytesOut,
		reqCount,
		owner.TenantID,
		id,
	)
	return err
}

// ReconcileOpen closes orphaned open rows after an unclean server stop (AUD-002 / ID-014).
func (s *Store) ReconcileOpen(ctx context.Context, endedAt time.Time, reason string) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	if reason == "" {
		reason = "error"
	}
	d := s.dialect
	q := fmt.Sprintf(
		"UPDATE qalum_sessions SET ended_at = %s, end_reason = %s WHERE tenant_id = %s AND ended_at IS NULL",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	_, err = ex.Exec(ctx, q, dbport.TimestampParam(d, endedAt.UTC()), reason, owner.TenantID)
	return err
}

// PruneBefore deletes closed sessions ended strictly before cutoff (AUD-014).
func (s *Store) PruneBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return 0, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"DELETE FROM qalum_sessions WHERE tenant_id = %s AND ended_at IS NOT NULL AND ended_at < %s",
		d.Placeholder(1), d.Placeholder(2),
	)
	res, err := ex.Exec(ctx, q, owner.TenantID, dbport.TimestampParam(d, cutoff.UTC()))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}

// GetByID retrieves one session record by ID.
func (s *Store) GetByID(ctx context.Context, id string) (*contracts.SessionRecord, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT %s FROM qalum_sessions WHERE tenant_id = %s AND id = %s",
		sessionCols, d.Placeholder(1), d.Placeholder(2),
	)
	rec, err := scanSession(ex.QueryRow(ctx, q, owner.TenantID, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, contracts.ErrNotFound
		}
		return nil, err
	}
	return rec, nil
}

// List returns one newest-first keyset page of session history (CN-042).
func (s *Store) List(ctx context.Context, f contracts.SessionFilter) (*contracts.SessionPage, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = contracts.DefaultSessionPageSize
	}
	if limit > contracts.MaxSessionPageSize {
		limit = contracts.MaxSessionPageSize
	}

	d := s.dialect
	args := []any{owner.TenantID}
	nextPH := func() string {
		return d.Placeholder(len(args) + 1)
	}
	conds := []string{"tenant_id = " + d.Placeholder(1)}

	if f.PrincipalID != "" {
		conds = append(conds, "principal_id = "+nextPH())
		args = append(args, f.PrincipalID)
	}
	if !f.Since.IsZero() {
		conds = append(conds, "started_at >= "+nextPH())
		args = append(args, dbport.TimestampParam(d, f.Since.UTC()))
	}
	if !f.Until.IsZero() {
		conds = append(conds, "started_at <= "+nextPH())
		args = append(args, dbport.TimestampParam(d, f.Until.UTC()))
	}
	if f.OpenOnly {
		conds = append(conds, "ended_at IS NULL")
	}
	if f.Cursor != "" {
		curTime, curID, err := decodeCursor(f.Cursor)
		if err != nil {
			return nil, err
		}
		tsParam := dbport.TimestampParam(d, curTime.UTC())
		p1 := nextPH()
		args = append(args, tsParam)
		p2 := nextPH()
		args = append(args, tsParam)
		p3 := nextPH()
		args = append(args, curID)
		conds = append(conds, fmt.Sprintf("(started_at < %s OR (started_at = %s AND id < %s))", p1, p2, p3))
	}

	limitPH := nextPH()
	args = append(args, limit+1)

	q := fmt.Sprintf(
		"SELECT %s FROM qalum_sessions WHERE %s ORDER BY started_at DESC, id DESC LIMIT %s",
		sessionCols,
		strings.Join(conds, " AND "),
		limitPH,
	)

	rows, err := ex.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	page := &contracts.SessionPage{}
	for rows.Next() {
		rec, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		page.Sessions = append(page.Sessions, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(page.Sessions) > limit {
		last := page.Sessions[limit-1]
		page.Sessions = page.Sessions[:limit]
		page.NextCursor = encodeCursor(last.StartedAt, last.ID)
	}
	return page, nil
}

// CountByPrincipal counts all historical session rows for principalID.
func (s *Store) CountByPrincipal(ctx context.Context, principalID string) (int, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return 0, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT COUNT(*) FROM qalum_sessions WHERE tenant_id = %s AND principal_id = %s",
		d.Placeholder(1), d.Placeholder(2),
	)
	var count int
	if err := ex.QueryRow(ctx, q, owner.TenantID, principalID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanSession(row scanner) (*contracts.SessionRecord, error) {
	var (
		rec        contracts.SessionRecord
		startedRaw any
		endedRaw   any
		trustedRaw any
	)
	if err := row.Scan(
		&rec.ID,
		&rec.PrincipalID,
		&rec.PrincipalLabelSnapshot,
		&rec.CredentialID,
		&rec.RequestedPrefix,
		&rec.AllocatedPrefix,
		&startedRaw,
		&endedRaw,
		&rec.EndReason,
		&rec.ClientAddress,
		&trustedRaw,
		&rec.BytesIn,
		&rec.BytesOut,
		&rec.RequestCount,
	); err != nil {
		return nil, err
	}
	startedAt, err := dbport.ParseTimestamp(startedRaw)
	if err != nil {
		return nil, err
	}
	rec.StartedAt = startedAt
	if endedRaw != nil {
		endedAt, err := dbport.ParseTimestamp(endedRaw)
		if err != nil {
			return nil, err
		}
		rec.EndedAt = &endedAt
	}
	trusted, err := dbport.ParseBool(trustedRaw)
	if err != nil {
		return nil, err
	}
	rec.ClientAddressTrusted = trusted
	return &rec, nil
}

func encodeCursor(startedAt time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(startedAt.UTC().Format(time.RFC3339Nano) + "\x00" + id))
}

func decodeCursor(cursor string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", contracts.ErrInvalidCursor
	}
	parts := strings.SplitN(string(raw), "\x00", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return time.Time{}, "", contracts.ErrInvalidCursor
	}
	t, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", contracts.ErrInvalidCursor
	}
	return t.UTC(), parts[1], nil
}
