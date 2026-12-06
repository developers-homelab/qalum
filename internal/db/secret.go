package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/serversecret"
)

// secret.go holds the server-side keys that MUST survive a restart (CN-017).
//
// A key minted per process looks harmless until a deploy: every browser session
// signed with the old key is refused, and "my session died" becomes
// indistinguishable from a real revocation.
//
// CN-031: the value is never exposed through an API, a log line, or an audit
// detail. Nothing in this file returns it in an error message either.

// Secret names in the server_secret table. New names are added here rather
// than spelled at call sites, so the set is enumerable.
const (
	// SecretConsoleJWTKey signs console access tokens (CN-011).
	SecretConsoleJWTKey = "console_jwt_key"
	// SecretOIDCClientKey seals the client secrets of console-configured OIDC
	// providers at rest.
	SecretOIDCClientKey = "oidc_client_key"
	// SecretSettingKey seals the setting values whose definition is
	// encrypted (an OIDC provider's client secret), as ABP's setting
	// encryption service does.
	SecretSettingKey = "setting_key"
	// SecretRemoteSigningSeed is the Ed25519 seed of the key the server signs
	// Remote commands with (RM-040). A paired device keeps the public half and
	// refuses any command it does not verify, so the key has to survive a
	// restart: a new one would strand every pairing.
	SecretRemoteSigningSeed = "remote_signing_seed"
)

// secretSize is the length in bytes of a generated secret. 32 bytes is the
// HMAC-SHA256 block-appropriate size and comfortably above the 128 bits ID-031
// requires of anything secret.
const secretSize = 32

// SecretKey returns the named secret, generating and persisting one on first
// use. Concurrent callers converge on the same value: the insert is
// conditional and the read that follows is what the caller gets.
func (s *Store) SecretKey(ctx context.Context, name string) ([]byte, error) {
	if name == "" {
		return nil, errors.New("db: secret name is empty")
	}
	if v, err := s.secretValue(ctx, name); err == nil {
		return v, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	fresh := make([]byte, secretSize)
	if _, err := rand.Read(fresh); err != nil {
		return nil, fmt.Errorf("db: generate secret %s: %w", name, err)
	}
	// Insert, then read: if another process or goroutine won the race, its
	// value is the one everybody uses. Reading after the insert rather than
	// returning `fresh` is what makes that true.
	//
	// The conflict clause fills in a row whose value is empty and leaves any
	// real one alone. A plain OR IGNORE would leave a degenerate row in place
	// forever, and an unconditional upsert would rotate the key on every
	// start -- the defect this store exists to remove.
	created := time.Now().UTC().Format(time.RFC3339Nano)
	if err := ignoreConflict(s.Ent.ServerSecret.Create().SetID(name).SetValue(fresh).SetCreatedAt(created).
		OnConflictColumns(serversecret.FieldID).DoNothing().Exec(ctx)); err != nil {
		return nil, fmt.Errorf("db: store secret %s: %w", name, err)
	}
	if _, err := s.Ent.ServerSecret.Update().
		Where(serversecret.IDEQ(name), serversecret.ValueEQ([]byte{})).
		SetValue(fresh).SetCreatedAt(created).Save(ctx); err != nil {
		return nil, fmt.Errorf("db: store secret %s: %w", name, err)
	}
	v, err := s.secretValue(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("db: read secret %s: %w", name, err)
	}
	return v, nil
}

func (s *Store) secretValue(ctx context.Context, name string) ([]byte, error) {
	row, err := s.Ent.ServerSecret.Get(ctx, name)
	if ent.IsNotFound(err) {
		return nil, sql.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	v := row.Value
	if len(v) == 0 {
		// A row with an empty value would silently produce an HMAC key of
		// nothing. Treat it as absent so the caller regenerates.
		return nil, sql.ErrNoRows
	}
	return v, nil
}
