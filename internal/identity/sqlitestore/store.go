// Package sqlitestore implements the identity store interfaces against the
// database opened by internal/db, through its Ent client. All time values are
// stored as RFC3339 UTC strings; reads parse them back to time.Time.
//
// No table here has a foreign key or an edge (ID-016, AUTH-063), so nothing is
// removed or checked by the database on the store's behalf: every delete that
// used to rely on a cascade, and every insert that used to rely on a foreign
// key, does that work explicitly inside the same transaction.
package sqlitestore

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/apikey"
	"github.com/developers-homelab/qalum/internal/db/ent/authpassword"
	"github.com/developers-homelab/qalum/internal/db/ent/devicekey"
	"github.com/developers-homelab/qalum/internal/db/ent/externalidentity"
	"github.com/developers-homelab/qalum/internal/db/ent/permissiongrant"
	"github.com/developers-homelab/qalum/internal/db/ent/predicate"
	"github.com/developers-homelab/qalum/internal/db/ent/principal"
	"github.com/developers-homelab/qalum/internal/db/ent/principalrole"
	"github.com/developers-homelab/qalum/internal/db/ent/remotedevice"
	"github.com/developers-homelab/qalum/internal/db/ent/settingvalue"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/setting"
)

// PrincipalStore is the database-backed principal store.
type PrincipalStore struct {
	c *ent.Client
}

// NewPrincipalStore wraps c.
func NewPrincipalStore(c *ent.Client) *PrincipalStore { return &PrincipalStore{c: c} }

// withTx runs fn in one transaction. The SQLite handle has a single
// connection, so fn must use only the client it is given: touching the base
// client while the transaction is open would wait for itself forever.
func withTx(ctx context.Context, c *ent.Client, fn func(tx *ent.Tx) error) (err error) {
	tx, err := c.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// CountPrincipals reports the number of principals (for bootstrap ID-053/054).
func (s *PrincipalStore) CountPrincipals(ctx context.Context) (int, error) {
	return s.c.Principal.Query().Count(ctx)
}

// CountPrincipalsByStatus reports how many principals are at status.
func (s *PrincipalStore) CountPrincipalsByStatus(ctx context.Context, status identity.Status) (int, error) {
	return s.c.Principal.Query().Where(principal.Status(string(status))).Count(ctx)
}

// CreatePrincipal inserts a new principal. (issuer, subject) is unique.
func (s *PrincipalStore) CreatePrincipal(ctx context.Context, p *identity.Principal) error {
	err := s.c.Principal.Create().
		SetID(p.ID).
		SetIssuer(p.Issuer).
		SetSubject(p.Subject).
		SetDisplayName(p.DisplayName).
		SetEmail(p.Email).
		SetEmailVerified(p.EmailVerified).
		SetStatus(string(p.Status)).
		SetIsAdmin(p.IsAdmin).
		SetCreatedAt(nowStamp(p.CreatedAt)).
		Exec(ctx)
	if err != nil {
		return normalizeUniqueErr(err, identity.ErrAlreadyExists)
	}
	// A new account gets the `user` role (AUTH-071), and `admin` when it is
	// created as one.
	if err := grantRole(ctx, s.c.PrincipalRole, p.ID, identity.RoleUser); err != nil {
		return err
	}
	if p.IsAdmin {
		return grantRole(ctx, s.c.PrincipalRole, p.ID, identity.RoleAdmin)
	}
	return nil
}

// The roles are the record (AUTH-070) and the is_admin column is legacy.
// Principal.IsAdmin is therefore read from the admin role, never from the
// column: an administrator made by the seed, `admin role grant` or an OIDC
// claim holds the role without the flag, and a caller deciding whether a
// change demotes somebody has to see what authorisation sees (AUTH-072).
//
// Writing it is the other half. UpdatePrincipal grants or revokes the admin
// role only when IsAdmin differs from the role held, and touches no other
// role. It used to rewrite the roles from the flag on every update, so a
// rename handed back a `user` role an administrator had taken away and took
// `admin` from anybody granted it without the flag -- the deployment's only
// administrator included, past the last-administrator guard.

// adminHolders reports which of ids hold the admin role.
func adminHolders(ctx context.Context, c *ent.Client, ids ...string) (map[string]bool, error) {
	if len(ids) == 0 {
		return map[string]bool{}, nil
	}
	held, err := c.PrincipalRole.Query().
		Where(principalrole.PrincipalIDIn(ids...), principalrole.RoleName(identity.RoleAdmin)).
		Select(principalrole.FieldPrincipalID).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(held))
	for _, id := range held {
		out[id] = true
	}
	return out, nil
}

// principalsOf converts rows to principals, reading IsAdmin from the roles.
func (s *PrincipalStore) principalsOf(ctx context.Context, rows []*ent.Principal) ([]*identity.Principal, error) {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	admins, err := adminHolders(ctx, s.c, ids...)
	if err != nil {
		return nil, err
	}
	out := make([]*identity.Principal, len(rows))
	for i, r := range rows {
		out[i] = toPrincipal(r, admins[r.ID])
	}
	return out, nil
}

func (s *PrincipalStore) principalOf(ctx context.Context, row *ent.Principal, err error) (*identity.Principal, error) {
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, identity.ErrNotFound
		}
		return nil, err
	}
	ps, err := s.principalsOf(ctx, []*ent.Principal{row})
	if err != nil {
		return nil, err
	}
	return ps[0], nil
}

func toPrincipal(e *ent.Principal, isAdmin bool) *identity.Principal {
	return &identity.Principal{
		ID:            e.ID,
		Issuer:        e.Issuer,
		Subject:       e.Subject,
		DisplayName:   e.DisplayName,
		Email:         e.Email,
		EmailVerified: e.EmailVerified,
		Status:        identity.Status(e.Status),
		IsAdmin:       isAdmin,
		CreatedAt:     parseStamp(e.CreatedAt),
	}
}

// grantRole records a grant that does not exist yet and leaves one that does.
func grantRole(ctx context.Context, prc *ent.PrincipalRoleClient, principalID, roleName string) error {
	err := prc.Create().
		SetPrincipalID(principalID).
		SetRoleName(roleName).
		SetGrantedAt(nowStamp(time.Now().UTC())).
		OnConflictColumns(principalrole.FieldPrincipalID, principalrole.FieldRoleName).
		DoNothing().
		Exec(ctx)
	return ignoreNoInsert(err)
}

// ignoreNoInsert treats Ent's "nothing inserted" signal from DoNothing as
// success.
func ignoreNoInsert(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// PrincipalByID fetches a principal by id.
func (s *PrincipalStore) PrincipalByID(ctx context.Context, id string) (*identity.Principal, error) {
	row, err := s.c.Principal.Get(ctx, id)
	return s.principalOf(ctx, row, err)
}

// PrincipalByKey fetches a principal by (issuer, subject). ID-010.
func (s *PrincipalStore) PrincipalByKey(ctx context.Context, issuer, subject string) (*identity.Principal, error) {
	row, err := s.c.Principal.Query().
		Where(principal.Issuer(issuer), principal.Subject(subject)).
		First(ctx)
	return s.principalOf(ctx, row, err)
}

// UpdatePrincipal updates mutable fields. issuer and subject are immutable
// (ID-056); the store refuses to change them by only setting the mutable
// columns. IsAdmin is applied to the admin role only when it differs from the
// role held; see adminHolders.
func (s *PrincipalStore) UpdatePrincipal(ctx context.Context, p *identity.Principal) error {
	return withTx(ctx, s.c, func(tx *ent.Tx) error {
		held, err := tx.PrincipalRole.Query().
			Where(principalrole.PrincipalID(p.ID), principalrole.RoleName(identity.RoleAdmin)).
			Count(ctx)
		if err != nil {
			return err
		}
		// The column is still written, so a binary rolled back to one that reads
		// it finds it agreeing with the role.
		n, err := tx.Principal.Update().
			Where(principal.ID(p.ID)).
			SetDisplayName(p.DisplayName).
			SetEmail(p.Email).
			SetEmailVerified(p.EmailVerified).
			SetStatus(string(p.Status)).
			SetIsAdmin(p.IsAdmin).
			Save(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return identity.ErrNotFound
		}
		switch {
		case p.IsAdmin && held == 0:
			return grantRole(ctx, tx.PrincipalRole, p.ID, identity.RoleAdmin)
		case !p.IsAdmin && held > 0:
			_, err := tx.PrincipalRole.Delete().
				Where(principalrole.PrincipalID(p.ID), principalrole.RoleName(identity.RoleAdmin)).
				Exec(ctx)
			return err
		}
		return nil
	})
}

// Page-size bounds for listings (CN-042). An unbounded list endpoint is a
// denial-of-service path against the server and a rendering hazard in the
// browser, so the store caps what the caller may ask for rather than trusting
// the query string.
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

// CountAdmins reports how many active principals hold the admin flag (CN-024).
func (s *PrincipalStore) CountAdmins(ctx context.Context) (int, error) {
	return s.c.Principal.Query().
		Where(principal.IsAdmin(true), principal.Status(string(identity.StatusActive))).
		Count(ctx)
}

// principalsHoldingRole matches principals holding roleName, by role and not by the legacy
// flag.
func principalsHoldingRole(roleName string) predicate.Principal {
	return func(s *entsql.Selector) {
		t := entsql.Table(principalrole.Table)
		s.Where(entsql.In(s.C(principal.FieldID),
			entsql.Select(t.C(principalrole.FieldPrincipalID)).From(t).
				Where(entsql.EQ(t.C(principalrole.FieldRoleName), roleName))))
	}
}

// ListPrincipals returns one page of principals, newest first.
//
// Paging is keyset, not OFFSET: an administrator suspending accounts while
// paging through them would make an offset skip rows, and the skipped row is
// precisely the one being acted on. The cursor is the (created_at, id) of the
// last row returned, which is unique because id is the primary key.
func (s *PrincipalStore) ListPrincipals(ctx context.Context, f identity.PrincipalFilter) (*identity.PrincipalPage, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}

	q := s.c.Principal.Query()
	if f.Status != "" {
		q.Where(principal.Status(string(f.Status)))
	}
	if f.Role != "" {
		// By role, not by the legacy flag. `is_admin` is only ever set by the
		// promote path, so filtering on it hid every administrator granted the
		// role another way -- the seeded one, `admin role grant`, an OIDC
		// claim. "List my administrators" answered with a subset and said
		// nothing about it, which is the worst way for a security question to
		// be wrong.
		q.Where(principalsHoldingRole(f.Role))
	}
	if f.Query != "" {
		q.Where(principal.Or(
			principal.DisplayNameContainsFold(f.Query),
			principal.SubjectContainsFold(f.Query),
		))
	}
	if f.Cursor != "" {
		createdAt, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return nil, err
		}
		// The keyset comparison (created_at, id) < (createdAt, id) -- or >
		// when paging from the oldest -- spelled out so it means the same on
		// every database.
		if f.OldestFirst {
			q.Where(principal.Or(
				principal.CreatedAtGT(createdAt),
				principal.And(principal.CreatedAtEQ(createdAt), principal.IDGT(id)),
			))
		} else {
			q.Where(principal.Or(
				principal.CreatedAtLT(createdAt),
				principal.And(principal.CreatedAtEQ(createdAt), principal.IDLT(id)),
			))
		}
	}
	order := []principal.OrderOption{ent.Desc(principal.FieldCreatedAt), ent.Desc(principal.FieldID)}
	if f.OldestFirst {
		order = []principal.OrderOption{ent.Asc(principal.FieldCreatedAt), ent.Asc(principal.FieldID)}
	}
	// One row beyond the page, to learn whether a next page exists without a
	// second COUNT query over the same predicate.
	rows, err := q.
		Order(order...).
		Limit(limit + 1).
		All(ctx)
	if err != nil {
		return nil, err
	}

	principals, err := s.principalsOf(ctx, rows)
	if err != nil {
		return nil, err
	}
	page := &identity.PrincipalPage{}
	if len(principals) > 0 {
		page.Principals = principals
	}
	if len(page.Principals) > limit {
		last := page.Principals[limit-1]
		page.Principals = page.Principals[:limit]
		page.NextCursor = encodeCursor(nowStamp(last.CreatedAt), last.ID)
	}
	return page, nil
}

// encodeCursor packs the keyset into one opaque token. It is base64 so a
// caller cannot read an ordering into it and start constructing its own --
// the cursor is a position in a result set, not an API.
func encodeCursor(createdAt, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(createdAt + "\x00" + id))
}

func decodeCursor(cursor string) (createdAt, id string, err error) {
	raw, derr := base64.RawURLEncoding.DecodeString(cursor)
	if derr != nil {
		return "", "", identity.ErrInvalidCursor
	}
	parts := strings.SplitN(string(raw), "\x00", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", identity.ErrInvalidCursor
	}
	return parts[0], parts[1], nil
}

// DeletePrincipal removes the principal row and its password, and nothing
// else (ID-059). Session and audit rows keep the identifier and the label
// snapshot taken at the time, which is what AUD-012 is for: the history of
// what an account did outlives the account.
//
// It is deliberately not on the PrincipalStore interface. Most holders of that
// interface authenticate people; deletion belongs to the one administrative
// caller, and widening the interface would hand it to all of them.
func (s *PrincipalStore) DeletePrincipal(ctx context.Context, id string) error {
	return withTx(ctx, s.c, func(tx *ent.Tx) error {
		// AUTH-064 fixes the order. Deleting the principal first was the whole
		// defect: credentials are revoked rather than deleted, so their rows were
		// still there, and with the foreign key of the day the very first
		// statement failed -- after the tunnels had already been closed.
		// Revoke, then unlink, then delete the row itself.
		exists, err := tx.Principal.Query().Where(principal.ID(id)).Exist(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return identity.ErrNotFound
		}

		now := nowStamp(time.Now().UTC())

		// Credentials are revoked rather than deleted: a session row names the
		// credential that opened it (AUD-001), and dropping the row would leave
		// that reference pointing at nothing.
		if _, err := tx.DeviceKey.Update().
			Where(devicekey.PrincipalID(id), devicekey.RevokedAtIsNil()).
			SetRevokedAt(now).SetRevokeReason("user deleted").Save(ctx); err != nil {
			return err
		}
		if _, err := tx.APIKey.Update().
			Where(apikey.PrincipalID(id), apikey.RevokedAtIsNil()).
			SetRevokedAt(now).SetRevokeReason("user deleted").Save(ctx); err != nil {
			return err
		}

		// The password, the external identities and the role grants are part of
		// the account, not of its history. Nothing cascades from the principal
		// row, so each is removed here.
		if _, err := tx.AuthPassword.Delete().Where(authpassword.ID(id)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.ExternalIdentity.Delete().Where(externalidentity.PrincipalID(id)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.PrincipalRole.Delete().Where(principalrole.PrincipalID(id)).Exec(ctx); err != nil {
			return err
		}
		// The account's own setting values go with it
		// (DESIGN.qalum-settings.md).
		if _, err := tx.SettingValue.Delete().Where(
			settingvalue.Provider(setting.ProviderUser), settingvalue.ProviderKey(id),
		).Exec(ctx); err != nil {
			return err
		}
		// Permissions granted straight to the account go with it, as its
		// roles do (AUTH-070's user provider).
		if _, err := tx.PermissionGrant.Delete().Where(
			permissiongrant.Provider(identity.ProviderUser), permissiongrant.ProviderKey(id),
		).Exec(ctx); err != nil {
			return err
		}
		// Remote pairings go with the account (RM-071). The caller closes
		// their channels first; the rows are the account's, not its history.
		if _, err := tx.RemoteDevice.Delete().Where(remotedevice.PrincipalID(id)).Exec(ctx); err != nil {
			return err
		}
		_, err = tx.Principal.Delete().Where(principal.ID(id)).Exec(ctx)
		return err
	})
}

// SetPrincipalStatus flips status. Used by suspension/resume (ID-036).
func (s *PrincipalStore) SetPrincipalStatus(ctx context.Context, id string, status identity.Status) error {
	n, err := s.c.Principal.Update().Where(principal.ID(id)).SetStatus(string(status)).Save(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrNotFound
	}
	return nil
}

// PasswordStore persists Argon2id password hashes keyed by principal id.
type PasswordStore struct {
	c *ent.Client
}

// NewPasswordStore wraps c.
func NewPasswordStore(c *ent.Client) *PasswordStore { return &PasswordStore{c: c} }

// SetPasswordHash stores a password hash and salt. Only those two columns are
// rewritten on an existing row; the username and its timestamp are not this
// method's to touch.
func (s *PasswordStore) SetPasswordHash(ctx context.Context, principalID, hash string, salt []byte) error {
	return s.c.AuthPassword.Create().
		SetID(principalID).
		SetHash(hash).
		SetSalt(salt).
		OnConflictColumns(authpassword.FieldID).
		Update(func(u *ent.AuthPasswordUpsert) {
			u.UpdateHash()
			u.UpdateSalt()
		}).
		Exec(ctx)
}

// PasswordHash retrieves the stored hash and salt.
func (s *PasswordStore) PasswordHash(ctx context.Context, principalID string) (string, []byte, error) {
	row, err := s.c.AuthPassword.Get(ctx, principalID)
	if err != nil {
		if ent.IsNotFound(err) {
			return "", nil, identity.ErrNotFound
		}
		return "", nil, err
	}
	return row.Hash, row.Salt, nil
}

// --- helpers ---

func statusForInt(i int) string {
	switch i {
	case 0:
		return "active"
	case 1:
		return "suspended"
	default:
		return "active"
	}
}

func parseInt(i int) int { return i }

func nowStamp(t time.Time) string {
	if t.IsZero() {
		return time.Now().UTC().Format(time.RFC3339Nano)
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseStamp(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// parseOptStamp reads a nullable timestamp column; NULL is the zero time.
func parseOptStamp(s *string) time.Time {
	if s == nil {
		return time.Time{}
	}
	return parseStamp(*s)
}

// normalizeUniqueErr converts a unique-constraint violation into the
// identity-package sentinel so callers can errors.Is it.
func normalizeUniqueErr(err error, target error) error {
	if err == nil {
		return nil
	}
	if ent.IsConstraintError(err) {
		return fmt.Errorf("%w: %v", target, err)
	}
	return err
}

// HasPassword reports whether an account can still be logged into with a
// password. It is what decides whether unbinding the last external sign-in
// would lock the account out (AUTH-042).
func (s *PasswordStore) HasPassword(ctx context.Context, principalID string) (bool, error) {
	return s.c.AuthPassword.Query().Where(authpassword.ID(principalID)).Exist(ctx)
}
