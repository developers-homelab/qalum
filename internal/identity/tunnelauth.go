package identity

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// tunnelauth.go authenticates a control channel with one of the two
// credentials of AUTH-001, and closes channels when one is taken away
// (AUTH-032).
//
// The two paths differ because what the server holds differs. A device key is
// verified by a challenge the server issues and the client signs (AUTH-030),
// so the secret never crosses the wire at all. An API key is compared against
// a stored hash, because a machine with nobody at the keyboard has to be able
// to present something it was handed.
//
// Neither is re-validated for the life of the channel (AUTH-031). The
// authority is the server's own key table and the connection is in the
// server's own hand: when a credential goes, the server closes the channel
// rather than waiting for the client to prove itself again.

// ChallengeTTL bounds how long an issued nonce stays good. It covers one
// round trip plus a WebSocket upgrade, and nothing else -- a nonce that
// outlives the handshake is a replay window.
const ChallengeTTL = 60 * time.Second

// ErrNoCredential is returned when a request carries neither of the two.
var ErrNoCredential = errors.New("identity: no tunnel credential presented")

// ErrUnknownChallenge is returned when a presented nonce is not one this
// server issued for this key, or was already used, or has expired.
var ErrUnknownChallenge = errors.New("identity: challenge is not outstanding")

// ChallengeStore holds issued nonces until they are spent. It is never the
// database: a nonce outlives one handshake, and putting a value whose entire
// purpose is to be forgotten into a table would buy nothing. It is this
// process's memory by default, or Redis when cache.url is set, so that a nonce
// issued by one instance can be spent at another.
//
// Every implementation keeps the same contract (identitytest.ChallengeStoreContract):
//
//   - at most MaxOutstandingChallenges per key id; issuing one more drops the
//     oldest, so an unauthenticated caller asking in a loop cannot grow it;
//   - a nonce is spendable until its expiry and not after;
//   - Consume reports true exactly once for a given (keyID, nonce);
//   - a failure to reach the store is an error wrapping ErrUnavailable, never
//     a false: "not outstanding" is a statement about the nonce, and the
//     client acts on it by fetching another.
type ChallengeStore interface {
	Issue(ctx context.Context, keyID string, nonce []byte, expires time.Time) error
	Consume(ctx context.Context, keyID string, nonce []byte, now time.Time) (bool, error)
}

// memoryChallengeStore is the in-memory ChallengeStore.
type memoryChallengeStore struct {
	mu sync.Mutex
	// keyed by key id: a client may have a handshake in flight while
	// retrying, and the second attempt must not invalidate the first.
	outstanding map[string][]pendingChallenge
}

type pendingChallenge struct {
	nonce   []byte
	expires time.Time
}

// NewMemoryChallengeStore returns a ChallengeStore backed by a map.
func NewMemoryChallengeStore() ChallengeStore {
	return &memoryChallengeStore{outstanding: map[string][]pendingChallenge{}}
}

// MaxOutstandingChallenges bounds how many unspent challenges one key id may
// accumulate. Without it, an unauthenticated caller could ask for challenges
// in a loop and grow the store without limit; with it, the oldest fall out.
const MaxOutstandingChallenges = 8

func (s *memoryChallengeStore) Issue(_ context.Context, keyID string, nonce []byte, expires time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := append(s.outstanding[keyID], pendingChallenge{nonce: nonce, expires: expires})
	if len(list) > MaxOutstandingChallenges {
		list = list[len(list)-MaxOutstandingChallenges:]
	}
	s.outstanding[keyID] = list
	return nil
}

func (s *memoryChallengeStore) Consume(_ context.Context, keyID string, nonce []byte, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.outstanding[keyID]
	kept := list[:0]
	found := false
	for _, c := range list {
		if c.expires.Before(now) {
			continue // drop it; an expired nonce is no longer a nonce
		}
		if !found && subtle.ConstantTimeCompare(c.nonce, nonce) == 1 {
			found = true
			continue // spend it
		}
		kept = append(kept, c)
	}
	if len(kept) == 0 {
		delete(s.outstanding, keyID)
	} else {
		s.outstanding[keyID] = kept
	}
	return found, nil
}

// TunnelAuthService authenticates control channels and revokes what opened
// them.
type TunnelAuthService struct {
	Keys       DeviceKeyStore
	APIKeys    APIKeyStore
	Principals PrincipalStore
	Challenges ChallengeStore
	Channels   ChannelMap
	// Prefixes frees the names a revoked credential was holding. Optional: a
	// service wired without it still closes the channels, it just leaves the
	// prefixes to expire on the grace timer.
	Prefixes PrefixReleaser

	// Audience is the name this server answers to -- its Control Host, as
	// protocol.Audience normalises it. A device-key signature made for any
	// other name is refused, so a server the client was pointed at cannot
	// relay what the client signed for it. Empty refuses every device key.
	Audience string

	Now func() time.Time
}

// ErrNoAudience is returned when the service has no name to hold device-key
// signatures to. Failing closed is the point: verifying against an empty name
// would accept a signature made for nobody in particular.
var ErrNoAudience = errors.New("identity: no audience configured for device-key signatures")

// unavailable makes a store failure an ErrUnavailable, keeping the cause for
// the log. A store that already said ErrUnavailable is passed on as it is.
func unavailable(what string, err error) error {
	if errors.Is(err, ErrUnavailable) {
		return fmt.Errorf("%s: %w", what, err)
	}
	return fmt.Errorf("%s: %w: %v", what, ErrUnavailable, err)
}

// PrefixReleaser frees what a credential holds without waiting out the grace
// window.
type PrefixReleaser interface {
	ReleaseAllOfCredentialOnClose(credentialID string) int
}

func (s *TunnelAuthService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

// IssueChallenge returns a nonce for a device key to sign. The key must exist
// and be live: issuing for an unknown key would let a caller confirm which key
// ids are registered.
func (s *TunnelAuthService) IssueChallenge(ctx context.Context, keyID string) ([]byte, time.Duration, error) {
	key, err := s.Keys.DeviceKeyByID(ctx, keyID)
	if err != nil {
		return nil, 0, err
	}
	if key.IsRevoked() {
		return nil, 0, ErrRevoked
	}
	nonce, err := NewChallenge()
	if err != nil {
		return nil, 0, err
	}
	if err := s.Challenges.Issue(ctx, keyID, nonce, s.now().Add(ChallengeTTL)); err != nil {
		return nil, 0, unavailable("issue challenge", err)
	}
	return nonce, ChallengeTTL, nil
}

// AuthenticateDeviceKey verifies a control-channel handshake: a signature over
// a nonce this server issued, made for this server (AUTH-030).
func (s *TunnelAuthService) AuthenticateDeviceKey(
	ctx context.Context, keyID string, nonce, signature []byte,
) (*Credential, error) {
	return s.authenticateDeviceKey(ctx, keyID, nonce, signature, func(key *DeviceKey) []byte {
		return ChallengeMessage(s.Audience, key.ID, nonce)
	})
}

// AuthenticateDeviceKeyRequest verifies a signed management request
// (AUTH-100): the signature covers the method, the request target and the
// body, so it authorises the one request it was made for and no other.
func (s *TunnelAuthService) AuthenticateDeviceKeyRequest(
	ctx context.Context, keyID string, nonce, signature []byte,
	method, requestURI string, body []byte,
) (*Credential, error) {
	return s.authenticateDeviceKey(ctx, keyID, nonce, signature, func(key *DeviceKey) []byte {
		return protocol.RequestMessage(s.Audience, key.ID, nonce, method, requestURI, body)
	})
}

// authenticateDeviceKey is what the two have in common: a live key, a nonce
// this server issued and has not seen spent, a signature over message, and an
// active principal.
func (s *TunnelAuthService) authenticateDeviceKey(
	ctx context.Context, keyID string, nonce, signature []byte,
	message func(*DeviceKey) []byte,
) (*Credential, error) {
	if s.Audience == "" {
		return nil, ErrNoAudience
	}
	key, err := s.Keys.DeviceKeyByID(ctx, keyID)
	if err != nil {
		return nil, ErrInvalidToken
	}
	if key.IsRevoked() {
		return nil, ErrRevoked
	}
	// The nonce is checked before the signature so that a replayed response
	// fails as a stale challenge rather than as a bad key -- the two are
	// different problems and the client is told which it has.
	spent, err := s.Challenges.Consume(ctx, keyID, nonce, s.now())
	if err != nil {
		// Not ErrUnknownChallenge: the client would fetch another nonce and
		// fail the same way, told its challenge expired when the server
		// could not look.
		return nil, unavailable("consume challenge", err)
	}
	if !spent {
		return nil, ErrUnknownChallenge
	}
	if err := verifySignature(key, message(key), signature); err != nil {
		return nil, err
	}
	if err := s.checkPrincipal(ctx, key.PrincipalID); err != nil {
		return nil, err
	}
	_ = s.Keys.TouchDeviceKey(ctx, key.ID, s.now())

	return &Credential{
		ID:          key.ID,
		PrincipalID: key.PrincipalID,
		Kind:        KindDeviceKey,
		Label:       displayLabel(key.Label, key.Hostname),
		CreatedAt:   key.CreatedAt,
		LastUsedAt:  s.now(),
	}, nil
}

// AuthenticateAPIKey compares a presented secret against the stored hash
// (AUTH-030).
func (s *TunnelAuthService) AuthenticateAPIKey(ctx context.Context, secret string) (*Credential, error) {
	if !LooksLikeAPIKey(secret) {
		return nil, ErrInvalidToken
	}
	key, err := s.APIKeys.APIKeyBySecretHash(ctx, HashAPIKeySecret(secret))
	if err != nil {
		return nil, ErrInvalidToken
	}
	if key.IsRevoked() {
		return nil, ErrRevoked
	}
	if err := s.checkPrincipal(ctx, key.PrincipalID); err != nil {
		return nil, err
	}
	_ = s.APIKeys.TouchAPIKey(ctx, key.ID, s.now())

	return &Credential{
		ID:          key.ID,
		PrincipalID: key.PrincipalID,
		Kind:        KindAPIKey,
		Label:       key.Label,
		CreatedAt:   key.CreatedAt,
		LastUsedAt:  s.now(),
	}, nil
}

func (s *TunnelAuthService) checkPrincipal(ctx context.Context, principalID string) error {
	if s.Principals == nil {
		return nil
	}
	p, err := s.Principals.PrincipalByID(ctx, principalID)
	if err != nil {
		return ErrInvalidToken
	}
	// A pending registration is not an account yet (AUTH-054), and a
	// suspended one has had its access taken away (AUTH-061). Neither opens a
	// tunnel.
	if p.Status != StatusActive {
		return ErrSuspended
	}
	return nil
}

// RevokeDeviceKey revokes a key and closes the channels it holds, immediately
// (AUTH-032). The close reason is distinguishable from a transport failure so
// the client stops retrying (ID-035).
func (s *TunnelAuthService) RevokeDeviceKey(ctx context.Context, id, reason string) error {
	if _, err := s.Keys.DeviceKeyByID(ctx, id); err != nil {
		return err
	}
	if err := s.Keys.RevokeDeviceKey(ctx, id, reason, s.now()); err != nil {
		return err
	}
	s.closeChannels(id)
	return nil
}

// RevokeAPIKey revokes a key and closes the channels it holds (AUTH-032).
func (s *TunnelAuthService) RevokeAPIKey(ctx context.Context, id, reason string) error {
	if _, err := s.APIKeys.APIKeyByID(ctx, id); err != nil {
		return err
	}
	if err := s.APIKeys.RevokeAPIKey(ctx, id, reason, s.now()); err != nil {
		return err
	}
	s.closeChannels(id)
	return nil
}

// CloseTunnelsOf closes every channel opened by any credential belonging to a
// principal, and reports how many credentials it acted on.
//
// AUTH-061: suspending or deleting a user deletes that user's tunnels
// immediately, whichever credential opened them. Doing it credential by
// credential rather than by principal is deliberate -- the channel map is
// keyed by credential, and a second index would be a second thing to keep
// correct.
func (s *TunnelAuthService) CloseTunnelsOf(ctx context.Context, principalID string, reason CloseReason) (int, error) {
	if s.Channels == nil {
		return 0, nil
	}
	var closed int
	if s.Keys != nil {
		keys, err := s.Keys.DeviceKeysByPrincipal(ctx, principalID)
		if err != nil {
			return 0, fmt.Errorf("identity: list device keys: %w", err)
		}
		for _, k := range keys {
			s.closeChannelsWith(k.ID, reason)
			closed++
		}
	}
	if s.APIKeys != nil {
		keys, err := s.APIKeys.APIKeysByPrincipal(ctx, principalID)
		if err != nil {
			return 0, fmt.Errorf("identity: list api keys: %w", err)
		}
		for _, k := range keys {
			s.closeChannelsWith(k.ID, reason)
			closed++
		}
	}
	return closed, nil
}

// closeChannelsWith closes for a stated reason, freeing the prefixes first the
// same way a revocation does: a suspended or deleted account is not coming
// back to reclaim them either.
func (s *TunnelAuthService) closeChannelsWith(credentialID string, reason CloseReason) {
	if s.Prefixes != nil {
		s.Prefixes.ReleaseAllOfCredentialOnClose(credentialID)
	}
	if s.Channels != nil {
		s.Channels.CloseByCredential(credentialID, reason)
	}
}

func (s *TunnelAuthService) closeChannels(credentialID string) {
	// Mark before closing. The wire loop releases the prefix on its way out,
	// so the flag has to be set by then; setting it afterwards would find
	// nothing left to mark.
	if s.Prefixes != nil {
		s.Prefixes.ReleaseAllOfCredentialOnClose(credentialID)
	}
	if s.Channels != nil {
		s.Channels.CloseByCredential(credentialID, CloseReasonRevoked)
	}
}

// displayLabel prefers an explicit label and falls back to the hostname, so a
// session row names something a person recognises rather than a key id
// (AUTH-015).
func displayLabel(label, hostname string) string {
	if label != "" {
		return label
	}
	return hostname
}
