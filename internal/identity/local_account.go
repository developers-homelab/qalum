package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// LocalAccountService handles local username/password authentication
// (ID-020..ID-023). Passwords are hashed with Argon2id (ID-021) and throttled
// per account and per source address with exponential backoff (ID-022, see
// throttle.go). A password signs in to the console and opens no channel
// (AUTH-001): nothing exchanges one for a tunnel credential.
type LocalAccountService struct {
	principals PrincipalStore
	passwords  PasswordStore
	throttle   LoginThrottle
	now        func() time.Time
}

// PasswordStore persists password hashes keyed by principal id.
type PasswordStore interface {
	SetPasswordHash(ctx context.Context, principalID, hash string, salt []byte) error
	PasswordHash(ctx context.Context, principalID string) (hash string, salt []byte, err error)
}

// NewLocalAccountService constructs the service with the throttle in this
// process's memory. UseThrottle moves it to the shared cache.
func NewLocalAccountService(p PrincipalStore, pw PasswordStore) *LocalAccountService {
	return &LocalAccountService{
		principals: p,
		passwords:  pw,
		throttle:   NewMemoryThrottle(),
		now:        func() time.Time { return time.Now().UTC() },
	}
}

// UseThrottle replaces the throttle, for a deployment whose login state lives
// in the shared cache (§2.3).
func (s *LocalAccountService) UseThrottle(t LoginThrottle) { s.throttle = t }

// CreateOrUpdateAccount provisions a local account with a set password and
// returns the principal. It is the administration path; auto-provisioning is
// NOT offered for local accounts (ID-040 default false applies to providers).
func (s *LocalAccountService) CreateOrUpdateAccount(ctx context.Context, username, password, displayName string) (*Principal, error) {
	if username == "" || password == "" {
		return nil, errors.New("identity: username and password required")
	}
	p, err := s.principals.PrincipalByKey(ctx, "local", username)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		// Provision new local principal (ID-012): issuer="local", subject=username.
		p = &Principal{
			ID:          randomID(),
			Issuer:      "local",
			Subject:     username,
			DisplayName: displayName,
			Status:      StatusActive,
			CreatedAt:   time.Now().UTC(),
		}
		if err := s.principals.CreatePrincipal(ctx, p); err != nil {
			return nil, fmt.Errorf("create local principal: %w", err)
		}
	}
	if err := s.SetPassword(ctx, p.ID, password); err != nil {
		return nil, err
	}
	return p, nil
}

// Password length bounds, in characters. The minimum follows NIST SP 800-63B
// for a memorised secret chosen by its owner; the maximum is generous for a
// passphrase and bounds the input to Argon2id. There are no composition rules,
// for the same reason the guidance gives: they make passwords harder to
// remember without making them harder to guess.
const (
	MinPasswordLength = 8
	MaxPasswordLength = 256
)

// CheckPassword reports what is wrong with a password someone is about to
// set, or nil. It is applied where a person chooses one -- the console's
// create, change and set paths -- and not to a login, so an existing shorter
// password still works until it is changed.
func CheckPassword(password string) error {
	n := utf8.RuneCountInString(password)
	switch {
	case n < MinPasswordLength:
		return fmt.Errorf("the password must be at least %d characters", MinPasswordLength)
	case n > MaxPasswordLength:
		return fmt.Errorf("the password must be at most %d characters", MaxPasswordLength)
	}
	return nil
}

// SetPassword replaces the password of an existing account, with a fresh salt
// (ID-021). It checks nothing about who asked: the console decides that -- the
// account itself after proving the current password, or a caller holding
// users:write -- and ends the account's other sessions itself.
func (s *LocalAccountService) SetPassword(ctx context.Context, principalID, password string) error {
	if principalID == "" || password == "" {
		return errors.New("identity: principal and password required")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	hash := argon2id([]byte(password), salt)
	if err := s.passwords.SetPasswordHash(ctx, principalID, hash, salt); err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	return nil
}

// Authenticate verifies a local username/password (ID-020/021). It is
// throttled per account from each source, per source and per account with
// exponential backoff (ID-022; throttle.go says which does what): a refused
// attempt is a *RateLimitedError saying how long to wait.
// sourceAddr is the originating peer; the console login passes the trusted
// resolved address per §7 (TP-014).
//
// The attempt is reserved -- counted as a failure -- before the password is
// checked, in one atomic step with the check that it may be made at all, so a
// burst of parallel guesses cannot all slip in before any is counted. A right
// password takes the failure back. An unknown account counts the same as a
// wrong password, so the throttle does not tell anybody which accounts exist.
//
// A throttle that cannot be reached refuses the attempt (ErrUnavailable): an
// unthrottled password check is the one thing ID-022 exists to prevent.
func (s *LocalAccountService) Authenticate(ctx context.Context, username, password, sourceAddr string) (*Principal, error) {
	wait, err := s.throttle.Reserve(ctx, username, sourceAddr, s.now())
	if err != nil {
		return nil, unavailable("password throttle", err)
	}
	if wait > 0 {
		return nil, &RateLimitedError{RetryAfter: wait}
	}
	p, err := s.check(ctx, username, password)
	if err != nil {
		return nil, err
	}
	if err := s.throttle.Succeed(ctx, username, sourceAddr, s.now()); err != nil {
		return nil, unavailable("password throttle", err)
	}
	return p, nil
}

// check compares the password, and nothing else.
func (s *LocalAccountService) check(ctx context.Context, username, password string) (*Principal, error) {
	p, err := s.principals.PrincipalByKey(ctx, "local", username)
	if err != nil {
		// Constant-time-ish: still compute a dummy hash to even timing.
		_ = argon2id([]byte(password), []byte("nonexistent-salt"))
		return nil, ErrInvalidCredentials
	}
	if p.Status == StatusSuspended {
		return nil, ErrSuspended
	}
	stored, salt, err := s.passwords.PasswordHash(ctx, p.ID)
	if err != nil || stored == "" {
		return nil, ErrInvalidCredentials
	}
	got := argon2id([]byte(password), salt)
	if subtle.ConstantTimeCompare([]byte(stored), []byte(got)) != 1 {
		return nil, ErrInvalidCredentials
	}
	return p, nil
}

// ErrInvalidCredentials is returned by Authenticate on a wrong password or
// unknown account. The two are indistinguishable to callers (no oracle).
var ErrInvalidCredentials = errors.New("identity: invalid credentials")

// ErrRateLimited is returned when the per-account or per-source throttle
// refuses an attempt. The error is a *RateLimitedError carrying the wait.
var ErrRateLimited = errors.New("identity: rate limited")

func randomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// argon2id hashes a low-entropy password with memory-hard parameters (ID-021).
// Parameters are conservative defaults; tune via config when needed.
func argon2id(password, salt []byte) string {
	const (
		time    = 3
		memory  = 64 * 1024
		threads = 4
		keyLen  = 32
	)
	hash := argon2.IDKey(password, salt, time, memory, threads, keyLen)
	return hex.EncodeToString(hash)
}
