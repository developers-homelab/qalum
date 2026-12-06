package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// keys.go holds the two credentials that can open a control channel
// (AUTH-001): a device key and an API key. There is no third one, and a
// password is not one of them.
//
// They differ in what the server keeps. For a device key it keeps a public
// key, so a copy of the database authenticates nobody. For an API key it keeps
// a SHA-256 hash, which is the best available when the credential has to be
// presentable by a machine with nobody at the keyboard.

// --- device keys (AUTH-002, AUTH-003, AUTH-015) ---

// DeviceKey is one machine's Ed25519 key pair, of which the server holds only
// the public half.
type DeviceKey struct {
	ID          string
	PrincipalID string
	PublicKey   ed25519.PublicKey
	Hostname    string
	Label       string
	// RegisteredFrom is the address the login that produced this key came
	// from (AUTH-027), so its owner can tell a machine they ran login on
	// from one somebody else did. Empty for a key pasted in by hand.
	RegisteredFrom        string
	RegisteredFromTrusted bool
	CreatedAt             time.Time
	LastUsedAt            time.Time
	RevokedAt             *time.Time
	RevokeReason          string
}

// IsRevoked reports whether the key has been revoked.
func (k *DeviceKey) IsRevoked() bool { return k.RevokedAt != nil }

// Fingerprint is the short form shown next to a hostname in the console
// (AUTH-015) and on the approval page, so a person can tell one machine's key
// from another's before approving it.
//
// It is the SHA-256 of the public key, rendered like an SSH fingerprint.
func (k *DeviceKey) Fingerprint() string { return Fingerprint(k.PublicKey) }

// Fingerprint renders a public key for display.
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "SHA256:" + strings.TrimRight(base64.StdEncoding.EncodeToString(sum[:]), "=")
}

// DeviceKeyStore persists device keys.
type DeviceKeyStore interface {
	CreateDeviceKey(ctx context.Context, k *DeviceKey) error
	DeviceKeyByID(ctx context.Context, id string) (*DeviceKey, error)
	DeviceKeyByPublicKey(ctx context.Context, pub ed25519.PublicKey) (*DeviceKey, error)
	DeviceKeysByPrincipal(ctx context.Context, principalID string) ([]*DeviceKey, error)
	RevokeDeviceKey(ctx context.Context, id, reason string, at time.Time) error
	TouchDeviceKey(ctx context.Context, id string, at time.Time) error
}

// --- API keys (AUTH-004, AUTH-005, ID-031) ---

// APIKeyPrefix marks a qalum API key in a log line or a secret scanner,
// the way GitHub's `ghp_` does (AUTH-005). It is part of the secret's text,
// not a separate field, so a scanner sees it wherever the value is pasted.
const APIKeyPrefix = "pthk_"

// apiKeySecretBytes is 256 bits (AUTH-005).
const apiKeySecretBytes = 32

// APIKey is a credential for a machine with nobody at the keyboard. It does
// not expire (AUTH-005); revocation is the control.
type APIKey struct {
	ID           string
	PrincipalID  string
	Label        string
	CreatedAt    time.Time
	LastUsedAt   time.Time
	RevokedAt    *time.Time
	RevokeReason string
}

// IsRevoked reports whether the key has been revoked.
func (k *APIKey) IsRevoked() bool { return k.RevokedAt != nil }

// APIKeyStore persists API keys. The secret itself is never stored, only its
// hash (ID-031).
type APIKeyStore interface {
	CreateAPIKey(ctx context.Context, k *APIKey, secretHash string) error
	APIKeyBySecretHash(ctx context.Context, secretHash string) (*APIKey, error)
	APIKeysByPrincipal(ctx context.Context, principalID string) ([]*APIKey, error)
	APIKeyByID(ctx context.Context, id string) (*APIKey, error)
	RevokeAPIKey(ctx context.Context, id, reason string, at time.Time) error
	TouchAPIKey(ctx context.Context, id string, at time.Time) error
}

// NewAPIKeySecret mints a secret and returns it with its hash. The plaintext
// is returned exactly once, to be shown to the user and then forgotten
// (AUTH-005); nothing in the server holds on to it.
func NewAPIKeySecret() (secret, hash string, err error) {
	buf := make([]byte, apiKeySecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("identity: mint api key: %w", err)
	}
	secret = APIKeyPrefix + base64.RawURLEncoding.EncodeToString(buf)
	return secret, HashAPIKeySecret(secret), nil
}

// HashAPIKeySecret hashes a presented secret for lookup.
//
// SHA-256 and not Argon2id: the value carries 256 bits of entropy, so there is
// nothing to guess, and a memory-hard function here would only add work to
// every connection (ID-031).
func HashAPIKeySecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// LooksLikeAPIKey reports whether a presented string is shaped like one. It
// lets the channel handshake tell "this is an API key that did not match" from
// "this is not an API key at all", without comparing against stored values.
func LooksLikeAPIKey(s string) bool { return strings.HasPrefix(s, APIKeyPrefix) }

// --- the challenge the control channel runs (AUTH-030) ---

// ChallengeBytes is the size of the nonce the server issues, from the wire
// package both binaries share.
const ChallengeBytes = protocol.ChallengeBytes

// ErrBadSignature is returned when a challenge response does not verify.
var ErrBadSignature = errors.New("identity: signature does not verify")

// NewChallenge returns a fresh nonce for a control-channel handshake.
func NewChallenge() ([]byte, error) {
	buf := make([]byte, ChallengeBytes)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("identity: challenge: %w", err)
	}
	return buf, nil
}

// ChallengeMessage is what the client actually signs. It is defined in
// pkg/protocol, the one package CD-071 lets both binaries import, so a signer
// and a verifier cannot drift apart.
func ChallengeMessage(audience, keyID string, nonce []byte) []byte {
	return protocol.ChallengeMessage(audience, keyID, nonce)
}

// VerifyChallenge checks a control-channel response, made for audience,
// against a device key's public half.
func VerifyChallenge(k *DeviceKey, audience string, nonce, signature []byte) error {
	return verifySignature(k, ChallengeMessage(audience, k.ID, nonce), signature)
}

// verifySignature checks a signature over msg against a device key's public
// half.
func verifySignature(k *DeviceKey, msg, signature []byte) error {
	if k.IsRevoked() {
		return ErrRevoked
	}
	if len(k.PublicKey) != ed25519.PublicKeySize {
		return fmt.Errorf("identity: device key %q has a %d-byte public key", k.ID, len(k.PublicKey))
	}
	if !ed25519.Verify(k.PublicKey, msg, signature) {
		return ErrBadSignature
	}
	return nil
}

// SignChallenge produces the response a client sends. It lives here rather
// than in the CLI so that both halves of the exchange are defined together;
// a signer and a verifier that disagree about what is signed fail in a way
// that reads as a bad key.
func SignChallenge(audience, keyID string, priv ed25519.PrivateKey, nonce []byte) []byte {
	return ed25519.Sign(priv, ChallengeMessage(audience, keyID, nonce))
}

// --- pending device-key registrations (AUTH-011, AUTH-013, AUTH-023) ---

// RegistrationStatus is where a pending registration stands.
type RegistrationStatus string

const (
	// RegistrationPending waits for somebody with an account to decide.
	RegistrationPending RegistrationStatus = "pending"
	// RegistrationApproving has been claimed by an approver, and the device
	// key is being written. It is a moment, not a state anybody waits in; the
	// poll endpoint reports it as pending.
	RegistrationApproving RegistrationStatus = "approving"
	// RegistrationAwaitingConfirmation has been approved by an account that
	// asks for a confirmation code (AUTH-026): no key exists until the code
	// shown to the approver is typed into the CLI.
	RegistrationAwaitingConfirmation RegistrationStatus = "awaiting_confirmation"
	RegistrationApproved             RegistrationStatus = "approved"
	RegistrationRejected             RegistrationStatus = "rejected"
	RegistrationExpired              RegistrationStatus = "expired"
	// RegistrationFailed means the approval was accepted and the key could
	// not be written. The CLI has to start again, and is told so rather than
	// left polling a registration nobody will finish.
	RegistrationFailed RegistrationStatus = "failed"
)

// DeviceRegistration is a public key waiting for somebody to say it may act
// for them. It is not an RFC 8628 device authorization grant (AUTH-010):
// there is no user code, and the handle is a polling token, never something a
// person types.
type DeviceRegistration struct {
	Handle    string
	PublicKey ed25519.PublicKey
	Hostname  string
	Label     string
	// ClientAddress is where the register request came from, resolved by the
	// same rules as every other client address (§7). It is shown to the
	// person deciding (AUTH-025) and carried onto the key it becomes.
	ClientAddress        string
	ClientAddressTrusted bool
	CreatedAt            time.Time
	ExpiresAt            time.Time
	Status               RegistrationStatus
	DecidedAt            *time.Time
	DecidedBy            string
	DeviceKeyID          string
	// ConfirmationDigest is the SHA-256 of the code the approver was shown,
	// set only while the registration awaits it (AUTH-026). The code itself
	// is never stored.
	ConfirmationDigest []byte
	// ConfirmationAttempts is how many wrong codes are still allowed.
	ConfirmationAttempts int
}

// Expired reports whether the registration has timed out at the given moment.
func (r *DeviceRegistration) Expired(now time.Time) bool { return now.After(r.ExpiresAt) }

// Clone returns a copy that shares nothing with r, for stores that hand out
// what they hold.
func (r *DeviceRegistration) Clone() *DeviceRegistration {
	c := *r
	c.PublicKey = append(ed25519.PublicKey(nil), r.PublicKey...)
	c.ConfirmationDigest = append([]byte(nil), r.ConfirmationDigest...)
	if len(r.ConfirmationDigest) == 0 {
		c.ConfirmationDigest = nil
	}
	if r.DecidedAt != nil {
		at := *r.DecidedAt
		c.DecidedAt = &at
	}
	return &c
}

// RegistrationRetention is how long a store keeps a registration after it
// expires. Long enough for a CLI to poll once more and learn how it ended,
// short enough that an anonymous endpoint cannot accumulate rows: the store
// holds at most what the Edge Proxy lets through in TTL plus this.
const RegistrationRetention = 10 * time.Minute

// MaxRegistrations bounds the in-memory store. The register endpoint takes no
// credential, so without a bound a flood of requests would grow the process
// until it fell over; with it, registration answers 503 while the flood
// lasts and everything else keeps working.
const MaxRegistrations = 100_000

// DeviceRegistrationStore holds registrations until RegistrationRetention
// after they expire, and then forgets them on its own. It is this process's
// memory by default, or Redis when cache.url is set (§2.3). Every
// implementation keeps the contract in identitytest.RegistrationStoreContract.
type DeviceRegistrationStore interface {
	// CreateRegistration stores a new registration. A handle already in use
	// is ErrAlreadyExists.
	CreateRegistration(ctx context.Context, r *DeviceRegistration) error
	// RegistrationByHandle returns a copy, or ErrNotFound once it is gone.
	RegistrationByHandle(ctx context.Context, handle string) (*DeviceRegistration, error)
	// UpdateRegistration applies fn to the stored registration atomically: no
	// other update can land between the read fn sees and the write of what fn
	// left. If fn returns an error nothing is written and the error is
	// returned. fn may be called more than once when updates race, so it must
	// decide from what it is given and nothing else.
	UpdateRegistration(ctx context.Context, handle string, fn func(*DeviceRegistration) error) (*DeviceRegistration, error)
}

// NewHandle mints the value the CLI polls with. It is a bearer token for one
// pending registration, so it carries 256 bits like any other.
func NewHandle() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("identity: handle: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
