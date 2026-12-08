package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/server/foundation"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the 3-dialect access metadata SQL migrations for engine.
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

// MigrationSource returns the Goose migration module descriptor for modules/access.
func MigrationSource(engine dbport.Engine) foundation.MigrationSource {
	return foundation.MigrationSource{
		Module:    "qalum_access",
		DependsOn: []string{"identity", "oidc", "policy"},
		FS:        MigrationsFor(engine),
	}
}

// OIDCProviderMeta holds Qalum-specific metadata for UI-managed OIDC providers
// that sits alongside panGOlin's pangolin_identity_oidc_providers rows.
type OIDCProviderMeta struct {
	ProviderID  string
	AdminGroups []string
	Labels      map[string]string
}

// ExternalIdentity maps one external OIDC (issuer_url, external_subject) pair
// to a Qalum account in qalum_external_identities. Storing links keyed by
// (tenant_id, issuer_url, external_subject) supports both config-defined and
// UI-managed providers and survives UI provider deletion/recreation.
type ExternalIdentity struct {
	IssuerURL       string
	ExternalSubject string
	ProviderID      string
	AccountID       string
	Email           string
	EmailVerified   bool
	LinkedAt        time.Time
}

// Store persists Qalum-specific access metadata strictly inside an active UOW
// transaction via persistence/database.Current(ctx).
type Store struct {
	dialect dbport.Dialect
}

// NewStore creates a UOW-only access metadata store for dialect.
func NewStore(dialect dbport.Dialect) *Store {
	return &Store{dialect: dialect.Effective()}
}

// SetRoleGrantSource records whether a principal's role assignment came from
// "manual", "claim", or "seed".
func (s *Store) SetRoleGrantSource(ctx context.Context, principalID, roleID, source string, now time.Time) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	var q string
	switch d.Engine {
	case dbport.EngineMySQL:
		q = fmt.Sprintf(
			"INSERT INTO qalum_role_grant_sources (tenant_id, principal_id, role_id, source, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE source = VALUES(source), updated_at = VALUES(updated_at)",
			d.Placeholders(1, 5),
		)
	default:
		q = fmt.Sprintf(
			"INSERT INTO qalum_role_grant_sources (tenant_id, principal_id, role_id, source, updated_at) VALUES (%s) "+
				"ON CONFLICT (tenant_id, principal_id, role_id) DO UPDATE SET source = EXCLUDED.source, updated_at = EXCLUDED.updated_at",
			d.Placeholders(1, 5),
		)
	}
	_, err = ex.Exec(ctx, q, owner.TenantID, principalID, roleID, source, dbport.TimestampParam(d, now.UTC()))
	return err
}

// GetRoleGrantSources returns a map of roleID -> source for principalID.
func (s *Store) GetRoleGrantSources(ctx context.Context, principalID string) (map[string]string, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT role_id, source FROM qalum_role_grant_sources WHERE tenant_id = %s AND principal_id = %s",
		d.Placeholder(1), d.Placeholder(2),
	)
	rows, err := ex.Query(ctx, q, owner.TenantID, principalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var roleID, src string
		if err := rows.Scan(&roleID, &src); err != nil {
			return nil, err
		}
		out[roleID] = src
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteRoleGrantSource removes the grant source record for one (principalID, roleID).
func (s *Store) DeleteRoleGrantSource(ctx context.Context, principalID, roleID string) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"DELETE FROM qalum_role_grant_sources WHERE tenant_id = %s AND principal_id = %s AND role_id = %s",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	_, err = ex.Exec(ctx, q, owner.TenantID, principalID, roleID)
	return err
}

// DeletePrincipalGrantSources removes all grant source rows for a deleted principal.
func (s *Store) DeletePrincipalGrantSources(ctx context.Context, principalID string) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"DELETE FROM qalum_role_grant_sources WHERE tenant_id = %s AND principal_id = %s",
		d.Placeholder(1), d.Placeholder(2),
	)
	_, err = ex.Exec(ctx, q, owner.TenantID, principalID)
	return err
}

// DeleteRoleAllGrantSources removes all grant source rows for a deleted custom role.
func (s *Store) DeleteRoleAllGrantSources(ctx context.Context, roleID string) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"DELETE FROM qalum_role_grant_sources WHERE tenant_id = %s AND role_id = %s",
		d.Placeholder(1), d.Placeholder(2),
	)
	_, err = ex.Exec(ctx, q, owner.TenantID, roleID)
	return err
}

// UpsertOIDCProviderMeta stores admin_groups and localized labels for a UI OIDC provider.
func (s *Store) UpsertOIDCProviderMeta(ctx context.Context, meta OIDCProviderMeta, now time.Time) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	groups := meta.AdminGroups
	if groups == nil {
		groups = []string{}
	}
	labels := meta.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	groupsJSON, err := json.Marshal(groups)
	if err != nil {
		return err
	}
	labelsJSON, err := json.Marshal(labels)
	if err != nil {
		return err
	}
	d := s.dialect
	var q string
	switch d.Engine {
	case dbport.EngineMySQL:
		q = fmt.Sprintf(
			"INSERT INTO qalum_oidc_provider_meta (tenant_id, provider_id, admin_groups_json, labels_json, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE admin_groups_json = VALUES(admin_groups_json), labels_json = VALUES(labels_json), updated_at = VALUES(updated_at)",
			d.Placeholders(1, 5),
		)
	default:
		q = fmt.Sprintf(
			"INSERT INTO qalum_oidc_provider_meta (tenant_id, provider_id, admin_groups_json, labels_json, updated_at) VALUES (%s) "+
				"ON CONFLICT (tenant_id, provider_id) DO UPDATE SET admin_groups_json = EXCLUDED.admin_groups_json, labels_json = EXCLUDED.labels_json, updated_at = EXCLUDED.updated_at",
			d.Placeholders(1, 5),
		)
	}
	_, err = ex.Exec(ctx, q, owner.TenantID, meta.ProviderID, string(groupsJSON), string(labelsJSON), dbport.TimestampParam(d, now.UTC()))
	return err
}

// ListOIDCProviderMeta loads all OIDC provider metadata rows for the active tenant.
func (s *Store) ListOIDCProviderMeta(ctx context.Context) (map[string]OIDCProviderMeta, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT provider_id, admin_groups_json, labels_json FROM qalum_oidc_provider_meta WHERE tenant_id = %s",
		d.Placeholder(1),
	)
	rows, err := ex.Query(ctx, q, owner.TenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]OIDCProviderMeta{}
	for rows.Next() {
		var id, groupsRaw, labelsRaw string
		if err := rows.Scan(&id, &groupsRaw, &labelsRaw); err != nil {
			return nil, err
		}
		var m OIDCProviderMeta
		m.ProviderID = id
		_ = json.Unmarshal([]byte(groupsRaw), &m.AdminGroups)
		if m.AdminGroups == nil {
			m.AdminGroups = []string{}
		}
		_ = json.Unmarshal([]byte(labelsRaw), &m.Labels)
		out[id] = m
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetOIDCProviderMeta loads metadata for one UI OIDC provider in the active tenant.
func (s *Store) GetOIDCProviderMeta(ctx context.Context, providerID string) (OIDCProviderMeta, bool, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return OIDCProviderMeta{}, false, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT provider_id, admin_groups_json, labels_json FROM qalum_oidc_provider_meta WHERE tenant_id = %s AND provider_id = %s",
		d.Placeholder(1), d.Placeholder(2),
	)
	var id, groupsRaw, labelsRaw string
	if err := ex.QueryRow(ctx, q, owner.TenantID, providerID).Scan(&id, &groupsRaw, &labelsRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return OIDCProviderMeta{}, false, nil
		}
		return OIDCProviderMeta{}, false, err
	}
	m := OIDCProviderMeta{ProviderID: id}
	_ = json.Unmarshal([]byte(groupsRaw), &m.AdminGroups)
	if m.AdminGroups == nil {
		m.AdminGroups = []string{}
	}
	_ = json.Unmarshal([]byte(labelsRaw), &m.Labels)
	return m, true, nil
}

// DeleteOIDCProviderMeta removes metadata for a deleted UI OIDC provider.
func (s *Store) DeleteOIDCProviderMeta(ctx context.Context, providerID string) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"DELETE FROM qalum_oidc_provider_meta WHERE tenant_id = %s AND provider_id = %s",
		d.Placeholder(1), d.Placeholder(2),
	)
	_, err = ex.Exec(ctx, q, owner.TenantID, providerID)
	return err
}

func boolParam(d dbport.Dialect, b bool) any {
	if d.Engine == dbport.EnginePostgres {
		return b
	}
	if b {
		return 1
	}
	return 0
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanExternalIdentity(row rowScanner) (ExternalIdentity, error) {
	var (
		ext         ExternalIdentity
		verifiedRaw any
		linkedRaw   any
	)
	if err := row.Scan(
		&ext.IssuerURL,
		&ext.ExternalSubject,
		&ext.ProviderID,
		&ext.AccountID,
		&ext.Email,
		&verifiedRaw,
		&linkedRaw,
	); err != nil {
		return ExternalIdentity{}, err
	}
	verified, err := dbport.ParseBool(verifiedRaw)
	if err != nil {
		return ExternalIdentity{}, err
	}
	linkedAt, err := dbport.ParseTimestamp(linkedRaw)
	if err != nil {
		return ExternalIdentity{}, err
	}
	ext.EmailVerified = verified
	ext.LinkedAt = linkedAt
	return ext, nil
}

// UpsertExternalIdentity inserts or updates an external OIDC identity link
// keyed by (tenant_id, issuer_url, external_subject).
func (s *Store) UpsertExternalIdentity(ctx context.Context, id ExternalIdentity) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	linkedAt := id.LinkedAt.UTC()
	if linkedAt.IsZero() {
		linkedAt = time.Now().UTC()
	}
	d := s.dialect
	var q string
	switch d.Engine {
	case dbport.EngineMySQL:
		q = fmt.Sprintf(
			"INSERT INTO qalum_external_identities (tenant_id, issuer_url, external_subject, provider_id, account_id, email, email_verified, linked_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE provider_id = VALUES(provider_id), account_id = VALUES(account_id), email = VALUES(email), email_verified = VALUES(email_verified), linked_at = VALUES(linked_at)",
			d.Placeholders(1, 8),
		)
	default:
		q = fmt.Sprintf(
			"INSERT INTO qalum_external_identities (tenant_id, issuer_url, external_subject, provider_id, account_id, email, email_verified, linked_at) VALUES (%s) "+
				"ON CONFLICT (tenant_id, issuer_url, external_subject) DO UPDATE SET provider_id = EXCLUDED.provider_id, account_id = EXCLUDED.account_id, email = EXCLUDED.email, email_verified = EXCLUDED.email_verified, linked_at = EXCLUDED.linked_at",
			d.Placeholders(1, 8),
		)
	}
	_, err = ex.Exec(ctx, q,
		owner.TenantID,
		id.IssuerURL,
		id.ExternalSubject,
		id.ProviderID,
		id.AccountID,
		id.Email,
		boolParam(d, id.EmailVerified),
		dbport.TimestampParam(d, linkedAt),
	)
	return err
}

// GetExternalIdentityByIssuerSubject looks up a linked external identity by (issuerURL, subject).
func (s *Store) GetExternalIdentityByIssuerSubject(ctx context.Context, issuerURL, subject string) (ExternalIdentity, bool, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return ExternalIdentity{}, false, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT issuer_url, external_subject, provider_id, account_id, email, email_verified, linked_at FROM qalum_external_identities WHERE tenant_id = %s AND issuer_url = %s AND external_subject = %s",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	ext, err := scanExternalIdentity(ex.QueryRow(ctx, q, owner.TenantID, issuerURL, subject))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExternalIdentity{}, false, nil
		}
		return ExternalIdentity{}, false, err
	}
	return ext, true, nil
}

// ListAccountExternalIdentities lists all external OIDC links belonging to accountID.
func (s *Store) ListAccountExternalIdentities(ctx context.Context, accountID string) ([]ExternalIdentity, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return nil, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"SELECT issuer_url, external_subject, provider_id, account_id, email, email_verified, linked_at FROM qalum_external_identities WHERE tenant_id = %s AND account_id = %s ORDER BY linked_at ASC, issuer_url ASC, external_subject ASC",
		d.Placeholder(1), d.Placeholder(2),
	)
	rows, err := ex.Query(ctx, q, owner.TenantID, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExternalIdentity{}
	for rows.Next() {
		ext, err := scanExternalIdentity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ext)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteExternalIdentityByIssuerSubject deletes one external link by (issuerURL, subject).
func (s *Store) DeleteExternalIdentityByIssuerSubject(ctx context.Context, issuerURL, subject string) (bool, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return false, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"DELETE FROM qalum_external_identities WHERE tenant_id = %s AND issuer_url = %s AND external_subject = %s",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	res, err := ex.Exec(ctx, q, owner.TenantID, issuerURL, subject)
	if err != nil {
		return false, err
	}
	return res.RowsAffected > 0, nil
}

// DeleteExternalIdentityByProviderSubject deletes one external link by (providerID, subject).
func (s *Store) DeleteExternalIdentityByProviderSubject(ctx context.Context, providerID, subject string) (bool, error) {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return false, err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"DELETE FROM qalum_external_identities WHERE tenant_id = %s AND provider_id = %s AND external_subject = %s",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	res, err := ex.Exec(ctx, q, owner.TenantID, providerID, subject)
	if err != nil {
		return false, err
	}
	return res.RowsAffected > 0, nil
}

// DeleteAccountExternalIdentities removes all external OIDC links for a deleted account.
func (s *Store) DeleteAccountExternalIdentities(ctx context.Context, accountID string) error {
	ex, owner, err := dbport.CurrentWithScope(ctx)
	if err != nil {
		return err
	}
	d := s.dialect
	q := fmt.Sprintf(
		"DELETE FROM qalum_external_identities WHERE tenant_id = %s AND account_id = %s",
		d.Placeholder(1), d.Placeholder(2),
	)
	_, err = ex.Exec(ctx, q, owner.TenantID, accountID)
	return err
}
