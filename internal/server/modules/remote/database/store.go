package database

import (
	"context"
	"crypto/ed25519"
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
	"github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the 3-dialect Remote SQL migrations for engine.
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

// MigrationSource returns the Goose migration module descriptor for modules/remote.
func MigrationSource(engine dbport.Engine) foundation.MigrationSource {
	return foundation.MigrationSource{
		Module:    "qalum_remote",
		DependsOn: []string{"tenancy"},
		FS:        MigrationsFor(engine),
	}
}

const deviceCols = "id, principal_id, device_key_id, remote_public_key, hostname, status, pairing_version, code_digest, code_expires_at, failed_attempts, created_at, confirmed_at, last_seen_at, revoked_at, revoke_reason"

// Store persists qalum_remote_devices strictly inside an active UOW.
type Store struct {
	dialect dbport.Dialect
}

// NewStore builds a UOW-only Remote device store for dialect.
func NewStore(dialect dbport.Dialect) *Store {
	return &Store{dialect: dialect.Effective()}
}

// PutPairing inserts a new pending pairing, or replaces an existing pairing
// belonging to d.DeviceKeyID (preserving its ID and incrementing PairingVersion).
func (s *Store) PutPairing(ctx context.Context, d *contracts.RemoteDevice) (*contracts.RemoteDevice, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	dl := s.dialect
	sel := fmt.Sprintf(
		"SELECT %s FROM qalum_remote_devices WHERE tenant_id = %s AND device_key_id = %s",
		deviceCols, dl.Placeholder(1), dl.Placeholder(2),
	)
	prev, err := scanDevice(ex.QueryRow(ctx, sel, owner.TenantID, d.DeviceKeyID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if prev != nil {
		d.ID = prev.ID
		d.PairingVersion = prev.PairingVersion + 1
		upd := fmt.Sprintf(
			"UPDATE qalum_remote_devices SET principal_id = %s, remote_public_key = %s, hostname = %s, status = %s, pairing_version = %s, code_digest = %s, code_expires_at = %s, failed_attempts = 0, created_at = %s, confirmed_at = NULL, last_seen_at = NULL, revoked_at = NULL, revoke_reason = '' WHERE tenant_id = %s AND id = %s",
			dl.Placeholder(1), dl.Placeholder(2), dl.Placeholder(3), dl.Placeholder(4),
			dl.Placeholder(5), dl.Placeholder(6), dl.Placeholder(7), dl.Placeholder(8),
			dl.Placeholder(9), dl.Placeholder(10),
		)
		if _, err := ex.Exec(ctx, upd,
			d.PrincipalID,
			[]byte(d.RemotePublicKey),
			d.Hostname,
			string(d.Status),
			d.PairingVersion,
			d.CodeDigest,
			dbport.TimestampParam(dl, d.CodeExpiresAt.UTC()),
			dbport.TimestampParam(dl, d.CreatedAt.UTC()),
			owner.TenantID,
			d.ID,
		); err != nil {
			return nil, err
		}
		return prev, nil
	}

	ins := fmt.Sprintf(
		"INSERT INTO qalum_remote_devices (tenant_id, %s) VALUES (%s)",
		deviceCols, dl.Placeholders(1, 16),
	)
	if _, err := ex.Exec(ctx, ins,
		owner.TenantID,
		d.ID,
		d.PrincipalID,
		d.DeviceKeyID,
		[]byte(d.RemotePublicKey),
		d.Hostname,
		string(d.Status),
		d.PairingVersion,
		d.CodeDigest,
		dbport.TimestampParam(dl, d.CodeExpiresAt.UTC()),
		d.FailedAttempts,
		dbport.TimestampParam(dl, d.CreatedAt.UTC()),
		optTimeParam(dl, d.ConfirmedAt),
		optTimeParam(dl, d.LastSeenAt),
		optTimeParam(dl, d.RevokedAt),
		d.RevokeReason,
	); err != nil {
		return nil, err
	}
	return nil, nil
}

// ByID retrieves one Remote device row by ID.
func (s *Store) ByID(ctx context.Context, id string) (*contracts.RemoteDevice, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	dl := s.dialect
	q := fmt.Sprintf(
		"SELECT %s FROM qalum_remote_devices WHERE tenant_id = %s AND id = %s",
		deviceCols, dl.Placeholder(1), dl.Placeholder(2),
	)
	dev, err := scanDevice(ex.QueryRow(ctx, q, owner.TenantID, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, contracts.ErrNotFound
		}
		return nil, err
	}
	return dev, nil
}

// ByPrincipal lists all Remote devices owned by principalID, newest first.
func (s *Store) ByPrincipal(ctx context.Context, principalID string) ([]*contracts.RemoteDevice, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	dl := s.dialect
	q := fmt.Sprintf(
		"SELECT %s FROM qalum_remote_devices WHERE tenant_id = %s AND principal_id = %s ORDER BY created_at DESC, id DESC",
		deviceCols, dl.Placeholder(1), dl.Placeholder(2),
	)
	rows, err := ex.Query(ctx, q, owner.TenantID, principalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectDevices(rows)
}

// ListActiveOrPending returns every non-revoked pairing in the tenant.
func (s *Store) ListActiveOrPending(ctx context.Context) ([]*contracts.RemoteDevice, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	dl := s.dialect
	q := fmt.Sprintf(
		"SELECT %s FROM qalum_remote_devices WHERE tenant_id = %s AND status IN (%s, %s)",
		deviceCols, dl.Placeholder(1), dl.Placeholder(2), dl.Placeholder(3),
	)
	rows, err := ex.Query(ctx, q, owner.TenantID, string(contracts.RemotePending), string(contracts.RemoteActive))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectDevices(rows)
}

// Update saves status, confirmation state, and attempt counter changes.
func (s *Store) Update(ctx context.Context, d *contracts.RemoteDevice) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	dl := s.dialect
	q := fmt.Sprintf(
		"UPDATE qalum_remote_devices SET status = %s, code_digest = %s, failed_attempts = %s, confirmed_at = %s, revoked_at = %s, revoke_reason = %s WHERE tenant_id = %s AND id = %s",
		dl.Placeholder(1), dl.Placeholder(2), dl.Placeholder(3), dl.Placeholder(4),
		dl.Placeholder(5), dl.Placeholder(6), dl.Placeholder(7), dl.Placeholder(8),
	)
	_, err = ex.Exec(ctx, q,
		string(d.Status),
		d.CodeDigest,
		d.FailedAttempts,
		optTimeParam(dl, d.ConfirmedAt),
		optTimeParam(dl, d.RevokedAt),
		d.RevokeReason,
		owner.TenantID,
		d.ID,
	)
	return err
}

// RevokeMatching revokes pending and active pairings matching the given column filter.
func (s *Store) RevokeMatching(ctx context.Context, col, val, reason string, at time.Time) ([]*contracts.RemoteDevice, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	switch col {
	case "id", "principal_id", "device_key_id":
	default:
		return nil, fmt.Errorf("remote: unsupported revoke scope column %q", col)
	}
	dl := s.dialect
	sel := fmt.Sprintf(
		"SELECT %s FROM qalum_remote_devices WHERE tenant_id = %s AND %s = %s AND status IN (%s, %s)",
		deviceCols, dl.Placeholder(1), col, dl.Placeholder(2), dl.Placeholder(3), dl.Placeholder(4),
	)
	rows, err := ex.Query(ctx, sel, owner.TenantID, val, string(contracts.RemotePending), string(contracts.RemoteActive))
	if err != nil {
		return nil, err
	}
	targets, err := collectDevices(rows)
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, nil
	}
	revAt := at.UTC()
	upd := fmt.Sprintf(
		"UPDATE qalum_remote_devices SET status = %s, code_digest = NULL, revoked_at = %s, revoke_reason = %s WHERE tenant_id = %s AND %s = %s AND status IN (%s, %s)",
		dl.Placeholder(1), dl.Placeholder(2), dl.Placeholder(3), dl.Placeholder(4),
		col, dl.Placeholder(5), dl.Placeholder(6), dl.Placeholder(7),
	)
	if _, err := ex.Exec(ctx, upd,
		string(contracts.RemoteRevoked),
		dbport.TimestampParam(dl, revAt),
		reason,
		owner.TenantID,
		val,
		string(contracts.RemotePending),
		string(contracts.RemoteActive),
	); err != nil {
		return nil, err
	}
	for _, d := range targets {
		d.Status = contracts.RemoteRevoked
		d.CodeDigest = nil
		t := revAt
		d.RevokedAt = &t
		d.RevokeReason = reason
	}
	return targets, nil
}

// Delete removes one device row permanently.
func (s *Store) Delete(ctx context.Context, id string) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	dl := s.dialect
	q := fmt.Sprintf(
		"DELETE FROM qalum_remote_devices WHERE tenant_id = %s AND id = %s",
		dl.Placeholder(1), dl.Placeholder(2),
	)
	res, err := ex.Exec(ctx, q, owner.TenantID, id)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// Touch stamps last_seen_at for an active device.
func (s *Store) Touch(ctx context.Context, id string, at time.Time) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	dl := s.dialect
	q := fmt.Sprintf(
		"UPDATE qalum_remote_devices SET last_seen_at = %s WHERE tenant_id = %s AND id = %s",
		dl.Placeholder(1), dl.Placeholder(2), dl.Placeholder(3),
	)
	_, err = ex.Exec(ctx, q, dbport.TimestampParam(dl, at.UTC()), owner.TenantID, id)
	return err
}

// ListPage returns a newest-first keyset page of Remote devices (RM-060).
func (s *Store) ListPage(ctx context.Context, f contracts.RemoteDeviceFilter) (*contracts.RemoteDevicePage, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = contracts.DefaultDevicePage
	}
	if limit > contracts.MaxDevicePage {
		limit = contracts.MaxDevicePage
	}

	dl := s.dialect
	args := []any{owner.TenantID}
	nextPH := func() string { return dl.Placeholder(len(args) + 1) }
	conds := []string{"tenant_id = " + dl.Placeholder(1)}

	if !f.SeenBefore.IsZero() {
		ts := dbport.TimestampParam(dl, f.SeenBefore.UTC())
		p1 := nextPH()
		args = append(args, ts)
		p2 := nextPH()
		args = append(args, ts)
		conds = append(conds, fmt.Sprintf("((last_seen_at IS NOT NULL AND last_seen_at < %s) OR (last_seen_at IS NULL AND created_at < %s))", p1, p2))
	}
	if f.Cursor != "" {
		curTime, curID, err := decodeCursor(f.Cursor)
		if err != nil {
			return nil, err
		}
		ts := dbport.TimestampParam(dl, curTime.UTC())
		p1 := nextPH()
		args = append(args, ts)
		p2 := nextPH()
		args = append(args, ts)
		p3 := nextPH()
		args = append(args, curID)
		conds = append(conds, fmt.Sprintf("(created_at < %s OR (created_at = %s AND id < %s))", p1, p2, p3))
	}

	limitPH := nextPH()
	args = append(args, limit+1)

	q := fmt.Sprintf(
		"SELECT %s FROM qalum_remote_devices WHERE %s ORDER BY created_at DESC, id DESC LIMIT %s",
		deviceCols,
		strings.Join(conds, " AND "),
		limitPH,
	)
	rows, err := ex.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list, err := collectDevices(rows)
	if err != nil {
		return nil, err
	}
	page := &contracts.RemoteDevicePage{Devices: list}
	if len(page.Devices) > limit {
		last := page.Devices[limit-1]
		page.Devices = page.Devices[:limit]
		page.NextCursor = encodeCursor(last.CreatedAt, last.ID)
	}
	return page, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func collectDevices(rows dbport.Rows) ([]*contracts.RemoteDevice, error) {
	var out []*contracts.RemoteDevice
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanDevice(row scanner) (*contracts.RemoteDevice, error) {
	var (
		d            contracts.RemoteDevice
		pubRaw       []byte
		statusStr    string
		codeDigest   []byte
		codeExpRaw   any
		createdRaw   any
		confirmedRaw any
		lastSeenRaw  any
		revokedRaw   any
	)
	if err := row.Scan(
		&d.ID,
		&d.PrincipalID,
		&d.DeviceKeyID,
		&pubRaw,
		&d.Hostname,
		&statusStr,
		&d.PairingVersion,
		&codeDigest,
		&codeExpRaw,
		&d.FailedAttempts,
		&createdRaw,
		&confirmedRaw,
		&lastSeenRaw,
		&revokedRaw,
		&d.RevokeReason,
	); err != nil {
		return nil, err
	}
	d.RemotePublicKey = ed25519.PublicKey(append([]byte(nil), pubRaw...))
	d.Status = contracts.RemotePairingStatus(statusStr)
	if len(codeDigest) > 0 {
		d.CodeDigest = append([]byte(nil), codeDigest...)
	}
	var err error
	if d.CodeExpiresAt, err = dbport.ParseTimestamp(codeExpRaw); err != nil {
		return nil, err
	}
	if d.CreatedAt, err = dbport.ParseTimestamp(createdRaw); err != nil {
		return nil, err
	}
	if d.ConfirmedAt, err = parseOptTimestamp(confirmedRaw); err != nil {
		return nil, err
	}
	if d.LastSeenAt, err = parseOptTimestamp(lastSeenRaw); err != nil {
		return nil, err
	}
	if d.RevokedAt, err = parseOptTimestamp(revokedRaw); err != nil {
		return nil, err
	}
	return &d, nil
}

func optTimeParam(d dbport.Dialect, t *time.Time) any {
	if t == nil {
		return nil
	}
	return dbport.TimestampParam(d, t.UTC())
}

func parseOptTimestamp(raw any) (*time.Time, error) {
	if raw == nil {
		return nil, nil
	}
	t, err := dbport.ParseTimestamp(raw)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func encodeCursor(createdAt time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(createdAt.UTC().Format(time.RFC3339Nano) + "\x00" + id))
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
