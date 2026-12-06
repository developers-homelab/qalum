//go:build integration

package sqlitestore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db/ent/devicekey"
	"github.com/developers-homelab/qalum/internal/identity"
)

// keys_test.go covers the two tunnel credentials of AUTH-001. Pending
// registrations are login state and live in the cache; their contract is
// identitytest.RegistrationStoreContract.

// The store is the implementation the design names for each contract; if a
// method signature drifts, this fails at compile time rather than at wiring.
var (
	_ identity.DeviceKeyStore = (*KeyStore)(nil)
	_ identity.APIKeyStore    = (*KeyStore)(nil)
)

func newKeyStore(t *testing.T) (*PrincipalStore, *KeyStore) {
	t.Helper()
	ps, _, _, store := newStores(t)
	return ps, NewKeyStore(store.Ent)
}

func newKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return pub, priv
}

// --- device keys ---

func TestDeviceKeyRoundTripsAndStoresOnlyThePublicHalf(t *testing.T) {
	// AUTH-002: the server keeps the public key and nothing else. A leaked
	// database has to authenticate nobody.
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)

	want := &identity.DeviceKey{
		ID: "k1", PrincipalID: "p1", PublicKey: pub,
		Hostname: "build-box", Label: "CI", CreatedAt: time.Now().UTC(),
	}
	if err := ks.CreateDeviceKey(ctx, want); err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}

	got, err := ks.DeviceKeyByID(ctx, "k1")
	if err != nil {
		t.Fatalf("DeviceKeyByID: %v", err)
	}
	if !got.PublicKey.Equal(pub) {
		t.Error("the public key did not round-trip")
	}
	if got.Hostname != "build-box" {
		t.Errorf("hostname = %q, want build-box", got.Hostname)
	}
	if got.IsRevoked() {
		t.Error("a fresh key reads as revoked")
	}
	if !got.LastUsedAt.IsZero() {
		t.Errorf("a never-used key has last_used_at = %v, want the zero time", got.LastUsedAt)
	}

	// There is no column that could hold a private key.
	cols := map[string]bool{}
	for _, name := range devicekey.Columns {
		cols[name] = true
	}
	for _, forbidden := range []string{"private_key", "secret", "secret_hash", "seed"} {
		if cols[forbidden] {
			t.Errorf("device_key has a %q column; AUTH-002 stores the public key only", forbidden)
		}
	}
}

func TestDeviceKeyLookupByPublicKeyFindsTheSameRow(t *testing.T) {
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)
	if err := ks.CreateDeviceKey(ctx, &identity.DeviceKey{
		ID: "k1", PrincipalID: "p1", PublicKey: pub, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}

	got, err := ks.DeviceKeyByPublicKey(ctx, pub)
	if err != nil {
		t.Fatalf("DeviceKeyByPublicKey: %v", err)
	}
	if got.ID != "k1" {
		t.Errorf("id = %q, want k1", got.ID)
	}

	other, _ := newKeyPair(t)
	if _, err := ks.DeviceKeyByPublicKey(ctx, other); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("an unknown public key resolved: %v", err)
	}
}

func TestRevokingOneDeviceKeyLeavesTheOthersAlone(t *testing.T) {
	// AUTH-003: one machine, one key; revoking one must not disturb the rest.
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	for _, id := range []string{"laptop", "desktop", "ci"} {
		pub, _ := newKeyPair(t)
		if err := ks.CreateDeviceKey(ctx, &identity.DeviceKey{
			ID: id, PrincipalID: "p1", PublicKey: pub,
			Hostname: id, CreatedAt: time.Now().UTC()}); err != nil {
			t.Fatalf("CreateDeviceKey %s: %v", id, err)
		}
	}

	if err := ks.RevokeDeviceKey(ctx, "laptop", "lost", time.Now().UTC()); err != nil {
		t.Fatalf("RevokeDeviceKey: %v", err)
	}

	keys, err := ks.DeviceKeysByPrincipal(ctx, "p1")
	if err != nil {
		t.Fatalf("DeviceKeysByPrincipal: %v", err)
	}
	if len(keys) != 3 {
		t.Fatalf("listed %d keys, want 3 (revoked keys stay listed)", len(keys))
	}
	for _, k := range keys {
		switch k.ID {
		case "laptop":
			if !k.IsRevoked() {
				t.Error("the revoked key does not read as revoked")
			}
			if k.RevokeReason != "lost" {
				t.Errorf("revoke reason = %q, want lost", k.RevokeReason)
			}
		default:
			if k.IsRevoked() {
				t.Errorf("key %q was revoked as collateral", k.ID)
			}
		}
	}
}

func TestRevokingAnUnknownDeviceKeyIsNotFound(t *testing.T) {
	_, ks := newKeyStore(t)
	err := ks.RevokeDeviceKey(context.Background(), "nope", "", time.Now().UTC())
	if !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("revoking a key that was never there = %v, want ErrNotFound", err)
	}
}

func TestRevokingTwiceKeepsTheFirstDecision(t *testing.T) {
	// The time and reason that matter are the ones from when access actually
	// stopped, not from the second click.
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)
	if err := ks.CreateDeviceKey(ctx, &identity.DeviceKey{
		ID: "k1", PrincipalID: "p1", PublicKey: pub, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}
	first := time.Now().UTC().Truncate(time.Second)
	if err := ks.RevokeDeviceKey(ctx, "k1", "lost", first); err != nil {
		t.Fatalf("RevokeDeviceKey: %v", err)
	}
	if err := ks.RevokeDeviceKey(ctx, "k1", "second thoughts", first.Add(time.Hour)); err != nil {
		t.Fatalf("RevokeDeviceKey (again): %v", err)
	}

	got, err := ks.DeviceKeyByID(ctx, "k1")
	if err != nil {
		t.Fatalf("DeviceKeyByID: %v", err)
	}
	if got.RevokeReason != "lost" {
		t.Errorf("revoke reason = %q; the second revoke overwrote the first", got.RevokeReason)
	}
	if !got.RevokedAt.Equal(first) {
		t.Errorf("revoked_at = %v, want %v", got.RevokedAt, first)
	}
}

func TestADeviceKeyNeedsAPrincipalThatExists(t *testing.T) {
	_, ks := newKeyStore(t)
	pub, _ := newKeyPair(t)
	err := ks.CreateDeviceKey(context.Background(), &identity.DeviceKey{
		ID: "k1", PrincipalID: "ghost", PublicKey: pub, CreatedAt: time.Now().UTC()})
	if !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("a device key for a principal that does not exist = %v, want ErrNotFound", err)
	}
}

func TestTheSamePublicKeyCannotBeRegisteredTwice(t *testing.T) {
	// Two rows for one key pair would make revocation ambiguous: revoking one
	// would leave the machine working through the other.
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	seedPrincipal(t, ps, "p2", "local", "ops")
	pub, _ := newKeyPair(t)
	if err := ks.CreateDeviceKey(ctx, &identity.DeviceKey{
		ID: "k1", PrincipalID: "p1", PublicKey: pub, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}
	err := ks.CreateDeviceKey(ctx, &identity.DeviceKey{
		ID: "k2", PrincipalID: "p2", PublicKey: pub, CreatedAt: time.Now().UTC()})
	if !errors.Is(err, identity.ErrAlreadyExists) {
		t.Fatalf("the same public key was accepted for a second principal: %v", err)
	}
}

func TestTouchDeviceKeyRecordsUse(t *testing.T) {
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	pub, _ := newKeyPair(t)
	if err := ks.CreateDeviceKey(ctx, &identity.DeviceKey{
		ID: "k1", PrincipalID: "p1", PublicKey: pub, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("CreateDeviceKey: %v", err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	if err := ks.TouchDeviceKey(ctx, "k1", at); err != nil {
		t.Fatalf("TouchDeviceKey: %v", err)
	}
	got, err := ks.DeviceKeyByID(ctx, "k1")
	if err != nil {
		t.Fatalf("DeviceKeyByID: %v", err)
	}
	if !got.LastUsedAt.Equal(at) {
		t.Errorf("last_used_at = %v, want %v", got.LastUsedAt, at)
	}
}

// --- API keys ---

func TestAPIKeySecretIsMintedOnceAndOnlyItsHashIsStored(t *testing.T) {
	// AUTH-005: 256 bits, a recognisable prefix, shown once. ID-031: SHA-256,
	// not Argon2id, because there is no low-entropy input to slow down.
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")

	secret, hash, err := identity.NewAPIKeySecret()
	if err != nil {
		t.Fatalf("NewAPIKeySecret: %v", err)
	}
	if !identity.LooksLikeAPIKey(secret) {
		t.Errorf("secret %q does not carry the %q prefix", secret, identity.APIKeyPrefix)
	}
	// 32 random bytes are 43 base64url characters with no padding.
	if body := secret[len(identity.APIKeyPrefix):]; len(body) != 43 {
		t.Errorf("secret body is %d characters, want 43 (256 bits of base64url)", len(body))
	}

	if err := ks.CreateAPIKey(ctx, &identity.APIKey{
		ID: "a1", PrincipalID: "p1", Label: "ci", CreatedAt: time.Now().UTC()}, hash); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	row, err := ks.c.APIKey.Get(ctx, "a1")
	if err != nil {
		t.Fatalf("read secret_hash: %v", err)
	}
	stored := row.SecretHash
	if stored == secret {
		t.Fatal("the plaintext secret was stored")
	}
	if stored != identity.HashAPIKeySecret(secret) {
		t.Error("the stored hash is not the hash of the secret")
	}

	got, err := ks.APIKeyBySecretHash(ctx, identity.HashAPIKeySecret(secret))
	if err != nil {
		t.Fatalf("APIKeyBySecretHash: %v", err)
	}
	if got.ID != "a1" {
		t.Errorf("id = %q, want a1", got.ID)
	}
}

func TestAnEmptyHashNeverMatches(t *testing.T) {
	// A lookup on the empty string must not resolve to a row whose hash
	// column somehow ended up empty; the create path refuses one, and the
	// read path refuses to ask.
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	if err := ks.CreateAPIKey(ctx, &identity.APIKey{
		ID: "a1", PrincipalID: "p1", CreatedAt: time.Now().UTC()}, ""); err == nil {
		t.Fatal("an API key with an empty hash was stored")
	}
	if _, err := ks.APIKeyBySecretHash(ctx, ""); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("looking up the empty hash = %v, want ErrNotFound", err)
	}
}

func TestRevokingAnAPIKeyIsImmediateAndScoped(t *testing.T) {
	ps, ks := newKeyStore(t)
	ctx := context.Background()
	seedPrincipal(t, ps, "p1", "local", "dev")
	hashes := map[string]string{}
	for _, id := range []string{"a1", "a2"} {
		secret, hash, err := identity.NewAPIKeySecret()
		if err != nil {
			t.Fatalf("NewAPIKeySecret: %v", err)
		}
		hashes[id] = identity.HashAPIKeySecret(secret)
		if err := ks.CreateAPIKey(ctx, &identity.APIKey{
			ID: id, PrincipalID: "p1", CreatedAt: time.Now().UTC()}, hash); err != nil {
			t.Fatalf("CreateAPIKey %s: %v", id, err)
		}
	}
	if err := ks.RevokeAPIKey(ctx, "a1", "rotated", time.Now().UTC()); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}

	revoked, err := ks.APIKeyBySecretHash(ctx, hashes["a1"])
	if err != nil {
		t.Fatalf("APIKeyBySecretHash: %v", err)
	}
	if !revoked.IsRevoked() {
		t.Error("the revoked key does not read as revoked")
	}
	alive, err := ks.APIKeyBySecretHash(ctx, hashes["a2"])
	if err != nil {
		t.Fatalf("APIKeyBySecretHash: %v", err)
	}
	if alive.IsRevoked() {
		t.Error("revoking one API key revoked another")
	}
}
