package sqlitestore

import (
	"context"
	"crypto/ed25519"
	"errors"
	"time"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/apikey"
	"github.com/developers-homelab/qalum/internal/db/ent/devicekey"
	"github.com/developers-homelab/qalum/internal/db/ent/principal"
	"github.com/developers-homelab/qalum/internal/identity"
)

// keys.go persists the two tunnel credentials of AUTH-001 and the pending
// registrations the login flow polls.
//
// Neither table has a foreign key onto principal (AUTH-063): a credential is
// revoked rather than deleted, so its row outlives the account, and a session
// row names the credential that opened it.

// KeyStore is the database-backed device key and API key store. Pending
// registrations are not here: they are short-lived login state and live in the
// cache (identity.DeviceRegistrationStore).
type KeyStore struct {
	c *ent.Client
}

// NewKeyStore wraps c.
func NewKeyStore(c *ent.Client) *KeyStore { return &KeyStore{c: c} }

// --- device keys ---

// CreateDeviceKey records a public key against a principal. The principal must
// exist: the foreign key that used to guarantee a credential never names a
// principal that was never there is gone (AUTH-063), so the check has to be
// here or nowhere. Both statements run in one transaction, so nothing can
// delete the principal in between.
func (s *KeyStore) CreateDeviceKey(ctx context.Context, k *identity.DeviceKey) error {
	if len(k.PublicKey) != ed25519.PublicKeySize {
		return errors.New("sqlitestore: device key public key is not Ed25519-sized")
	}
	return withTx(ctx, s.c, func(tx *ent.Tx) error {
		exists, err := tx.Principal.Query().Where(principal.ID(k.PrincipalID)).Exist(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return identity.ErrNotFound
		}
		err = tx.DeviceKey.Create().
			SetID(k.ID).
			SetPrincipalID(k.PrincipalID).
			SetPublicKey([]byte(k.PublicKey)).
			SetHostname(k.Hostname).
			SetLabel(k.Label).
			SetRegisteredFrom(k.RegisteredFrom).
			SetRegisteredFromTrusted(k.RegisteredFromTrusted).
			SetCreatedAt(nowStamp(k.CreatedAt)).
			SetNillableLastUsedAt(nullableStamp(k.LastUsedAt)).
			Exec(ctx)
		return normalizeUniqueErr(err, identity.ErrAlreadyExists)
	})
}

// DeviceKeyByID fetches one key.
func (s *KeyStore) DeviceKeyByID(ctx context.Context, id string) (*identity.DeviceKey, error) {
	row, err := s.c.DeviceKey.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, identity.ErrNotFound
		}
		return nil, err
	}
	return toDeviceKey(row), nil
}

// DeviceKeyByPublicKey finds a key by the public half, which is how a
// registration recognises a machine that is re-registering.
func (s *KeyStore) DeviceKeyByPublicKey(ctx context.Context, pub ed25519.PublicKey) (*identity.DeviceKey, error) {
	row, err := s.c.DeviceKey.Query().Where(devicekey.PublicKey([]byte(pub))).First(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, identity.ErrNotFound
		}
		return nil, err
	}
	return toDeviceKey(row), nil
}

// DeviceKeysByPrincipal lists a principal's keys, newest first. Revoked keys
// are included: "which machines did I revoke and when" is part of what the
// screen is for.
func (s *KeyStore) DeviceKeysByPrincipal(ctx context.Context, principalID string) ([]*identity.DeviceKey, error) {
	rows, err := s.c.DeviceKey.Query().
		Where(devicekey.PrincipalID(principalID)).
		Order(ent.Desc(devicekey.FieldCreatedAt), ent.Asc(devicekey.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	var out []*identity.DeviceKey
	for _, r := range rows {
		out = append(out, toDeviceKey(r))
	}
	return out, nil
}

// RevokeDeviceKey marks a key revoked. Revoking an already revoked key keeps
// the first decision: the reason and time that matter are the ones from when
// access actually stopped.
func (s *KeyStore) RevokeDeviceKey(ctx context.Context, id, reason string, at time.Time) error {
	n, err := s.c.DeviceKey.Update().
		Where(devicekey.ID(id), devicekey.RevokedAtIsNil()).
		SetRevokedAt(nowStamp(at)).
		SetRevokeReason(reason).
		Save(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		// Either it does not exist or it was already revoked; tell those apart
		// so a console can answer 404 rather than reporting success for a key
		// that was never there.
		if _, err := s.DeviceKeyByID(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// TouchDeviceKey records use (ID-033). Callers sample rather than write on
// every request: the value drives pruning of idle credentials, which does not
// need per-request precision (Identity §9 Q-2).
func (s *KeyStore) TouchDeviceKey(ctx context.Context, id string, at time.Time) error {
	_, err := s.c.DeviceKey.Update().Where(devicekey.ID(id)).SetLastUsedAt(nowStamp(at)).Save(ctx)
	return err
}

// --- API keys ---

// CreateAPIKey records a key and its hash. The plaintext never reaches here.
func (s *KeyStore) CreateAPIKey(ctx context.Context, k *identity.APIKey, secretHash string) error {
	if secretHash == "" {
		return errors.New("sqlitestore: refusing to store an API key with an empty hash")
	}
	return withTx(ctx, s.c, func(tx *ent.Tx) error {
		exists, err := tx.Principal.Query().Where(principal.ID(k.PrincipalID)).Exist(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return identity.ErrNotFound
		}
		err = tx.APIKey.Create().
			SetID(k.ID).
			SetPrincipalID(k.PrincipalID).
			SetSecretHash(secretHash).
			SetLabel(k.Label).
			SetCreatedAt(nowStamp(k.CreatedAt)).
			SetNillableLastUsedAt(nullableStamp(k.LastUsedAt)).
			Exec(ctx)
		return normalizeUniqueErr(err, identity.ErrAlreadyExists)
	})
}

// APIKeyBySecretHash is the authentication lookup. secret_hash is UNIQUE, so
// this is an index probe and not a scan over the table.
func (s *KeyStore) APIKeyBySecretHash(ctx context.Context, secretHash string) (*identity.APIKey, error) {
	if secretHash == "" {
		return nil, identity.ErrNotFound
	}
	row, err := s.c.APIKey.Query().Where(apikey.SecretHash(secretHash)).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, identity.ErrNotFound
		}
		return nil, err
	}
	return toAPIKey(row), nil
}

// APIKeyByID fetches one key.
func (s *KeyStore) APIKeyByID(ctx context.Context, id string) (*identity.APIKey, error) {
	row, err := s.c.APIKey.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, identity.ErrNotFound
		}
		return nil, err
	}
	return toAPIKey(row), nil
}

// APIKeysByPrincipal lists a principal's API keys, newest first.
func (s *KeyStore) APIKeysByPrincipal(ctx context.Context, principalID string) ([]*identity.APIKey, error) {
	rows, err := s.c.APIKey.Query().
		Where(apikey.PrincipalID(principalID)).
		Order(ent.Desc(apikey.FieldCreatedAt), ent.Asc(apikey.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	var out []*identity.APIKey
	for _, r := range rows {
		out = append(out, toAPIKey(r))
	}
	return out, nil
}

// RevokeAPIKey marks a key revoked.
func (s *KeyStore) RevokeAPIKey(ctx context.Context, id, reason string, at time.Time) error {
	n, err := s.c.APIKey.Update().
		Where(apikey.ID(id), apikey.RevokedAtIsNil()).
		SetRevokedAt(nowStamp(at)).
		SetRevokeReason(reason).
		Save(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.APIKeyByID(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// TouchAPIKey records use (ID-033).
func (s *KeyStore) TouchAPIKey(ctx context.Context, id string, at time.Time) error {
	_, err := s.c.APIKey.Update().Where(apikey.ID(id)).SetLastUsedAt(nowStamp(at)).Save(ctx)
	return err
}

// --- conversion ---

func toDeviceKey(e *ent.DeviceKey) *identity.DeviceKey {
	k := &identity.DeviceKey{
		ID:                    e.ID,
		PrincipalID:           e.PrincipalID,
		PublicKey:             ed25519.PublicKey(e.PublicKey),
		Hostname:              e.Hostname,
		Label:                 e.Label,
		RegisteredFrom:        e.RegisteredFrom,
		RegisteredFromTrusted: e.RegisteredFromTrusted,
		CreatedAt:             parseStamp(e.CreatedAt),
		LastUsedAt:            parseOptStamp(e.LastUsedAt),
		RevokeReason:          e.RevokeReason,
	}
	if e.RevokedAt != nil {
		t := parseStamp(*e.RevokedAt)
		k.RevokedAt = &t
	}
	return k
}

func toAPIKey(e *ent.APIKey) *identity.APIKey {
	k := &identity.APIKey{
		ID:           e.ID,
		PrincipalID:  e.PrincipalID,
		Label:        e.Label,
		CreatedAt:    parseStamp(e.CreatedAt),
		LastUsedAt:   parseOptStamp(e.LastUsedAt),
		RevokeReason: e.RevokeReason,
	}
	if e.RevokedAt != nil {
		t := parseStamp(*e.RevokedAt)
		k.RevokedAt = &t
	}
	return k
}

// nullableStamp writes NULL for a zero time rather than a formatted zero, so
// "never used" is distinguishable from "used at the epoch".
func nullableStamp(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := nowStamp(t)
	return &s
}
