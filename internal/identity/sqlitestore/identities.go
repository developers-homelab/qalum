package sqlitestore

import (
	"context"
	"errors"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/externalidentity"
	"github.com/developers-homelab/qalum/internal/db/ent/principal"
	"github.com/developers-homelab/qalum/internal/identity"
)

// identities.go persists external identities (ID-010, AUTH-041): the
// `(issuer, subject)` pairs that let somebody log in through a provider.
//
// They are rows of their own rather than columns on the principal because a
// user may hold several, and because deleting a user removes its identities
// while leaving the audit trail that names it (ID-052, ID-059).

// IdentityStore is the database-backed external identity store.
type IdentityStore struct {
	c *ent.Client
}

// NewIdentityStore wraps c.
func NewIdentityStore(c *ent.Client) *IdentityStore { return &IdentityStore{c: c} }

// CreateIdentity binds a sign-in to a user. The UNIQUE (issuer, subject) index
// is what stops the same sign-in being bound twice: without it, a second bind
// would let one person act as another.
func (s *IdentityStore) CreateIdentity(ctx context.Context, e *identity.ExternalIdentity) error {
	if e.Issuer == "" || e.Subject == "" {
		return errors.New("sqlitestore: an external identity needs both an issuer and a subject")
	}
	return withTx(ctx, s.c, func(tx *ent.Tx) error {
		exists, err := tx.Principal.Query().Where(principal.ID(e.PrincipalID)).Exist(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return identity.ErrNotFound
		}
		err = tx.ExternalIdentity.Create().
			SetID(e.ID).
			SetPrincipalID(e.PrincipalID).
			SetIssuer(e.Issuer).
			SetSubject(e.Subject).
			SetEmail(e.Email).
			SetEmailVerified(e.EmailVerified).
			SetCreatedAt(nowStamp(e.CreatedAt)).
			Exec(ctx)
		return normalizeUniqueErr(err, identity.ErrAlreadyExists)
	})
}

// IdentityByKey is the login lookup (ID-010). Never by email: an address
// changes, and some directories hand a departed employee's address to their
// successor.
func (s *IdentityStore) IdentityByKey(ctx context.Context, issuer, subject string) (*identity.ExternalIdentity, error) {
	if issuer == "" || subject == "" {
		return nil, identity.ErrNotFound
	}
	row, err := s.c.ExternalIdentity.Query().
		Where(externalidentity.Issuer(issuer), externalidentity.Subject(subject)).
		First(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, identity.ErrNotFound
		}
		return nil, err
	}
	return toIdentity(row), nil
}

// IdentitiesByPrincipal lists a user's sign-ins, oldest first.
func (s *IdentityStore) IdentitiesByPrincipal(ctx context.Context, principalID string) ([]*identity.ExternalIdentity, error) {
	rows, err := s.c.ExternalIdentity.Query().
		Where(externalidentity.PrincipalID(principalID)).
		Order(ent.Asc(externalidentity.FieldCreatedAt), ent.Asc(externalidentity.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	var out []*identity.ExternalIdentity
	for _, r := range rows {
		out = append(out, toIdentity(r))
	}
	return out, nil
}

// DeleteIdentity unbinds one sign-in.
func (s *IdentityStore) DeleteIdentity(ctx context.Context, id string) error {
	n, err := s.c.ExternalIdentity.Delete().Where(externalidentity.ID(id)).Exec(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return identity.ErrNotFound
	}
	return nil
}

func toIdentity(e *ent.ExternalIdentity) *identity.ExternalIdentity {
	return &identity.ExternalIdentity{
		ID:            e.ID,
		PrincipalID:   e.PrincipalID,
		Issuer:        e.Issuer,
		Subject:       e.Subject,
		Email:         e.Email,
		EmailVerified: e.EmailVerified,
		CreatedAt:     parseStamp(e.CreatedAt),
	}
}
