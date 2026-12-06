package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// devicelogin.go is the CLI login of AUTH-010..AUTH-015.
//
// It is deliberately not RFC 8628. There is no user code and no page to type
// one into: the CLI makes a key pair, hands the public half to the server, and
// polls a handle until somebody with an account says that key may act for them.
// The URL the CLI prints refers to that one pending key, so it authorises the
// machine it was printed on wherever it is opened -- which is the property the
// SSH case needs and a localhost callback cannot have (AUTH-013).
//
// An account may ask for one more step (AUTH-026): after it approves, the page
// shows a confirmation code and no key exists until that code is typed into
// the CLI. It runs the other way from a user code -- shown by the server,
// typed at the machine -- so a person phished into approving somebody else's
// login is left holding a code the attacker does not have.

// Defaults for the registration window. Both are conventional values for this
// kind of flow, and both are overridable on the service.
const (
	// DefaultRegistrationTTL bounds how long a printed URL stays good. Long
	// enough to switch to another machine and log in, short enough that an
	// abandoned registration is not left approvable for the afternoon.
	DefaultRegistrationTTL = 10 * time.Minute
	// DefaultPollInterval is what the server tells the client to wait between
	// polls. The server states it rather than the client choosing, so the
	// deployment can slow it down without a client release.
	DefaultPollInterval = 2 * time.Second
	// ConfirmationAttempts is how many wrong codes a registration survives.
	// The code carries 40 bits, so five guesses are not a way in; the limit
	// is there so that guessing ends the registration rather than the window.
	ConfirmationAttempts = 5
	// finishTimeout bounds the steps after a decision has been claimed. They
	// run on their own clock rather than the request's: a browser tab closed
	// mid-approval must not leave the registration half-way.
	finishTimeout = 10 * time.Second
)

// ErrRegistrationExpired is returned when a handle is polled or decided after
// its window closed.
var ErrRegistrationExpired = errors.New("identity: registration expired")

// ErrRegistrationDecided is returned when a registration already has an
// answer. It is not an error for the polling client -- Poll returns the
// registration -- only for a second decision.
var ErrRegistrationDecided = errors.New("identity: registration already decided")

// ErrNotAwaitingConfirmation is returned when a code is offered for a
// registration that has not been approved yet, so there is no code to match.
var ErrNotAwaitingConfirmation = errors.New("identity: registration is not awaiting a confirmation code")

// ErrConfirmationMismatch is returned for a wrong confirmation code.
var ErrConfirmationMismatch = errors.New("identity: confirmation code does not match")

// ConfirmationMismatchError says how many attempts remain. At zero the
// registration has been rejected and the CLI has to start again. Approver and
// Fingerprint name what was being confirmed, for the audit record of somebody
// running out of guesses.
type ConfirmationMismatchError struct {
	Remaining   int
	Approver    string
	Fingerprint string
}

func (e *ConfirmationMismatchError) Error() string {
	return fmt.Sprintf("%v; attempts left: %d", ErrConfirmationMismatch, e.Remaining)
}

func (e *ConfirmationMismatchError) Is(target error) bool { return target == ErrConfirmationMismatch }

// ConfirmationPolicy answers whether an account asks for a confirmation code
// when it approves a device key (AUTH-026). It applies to device-key login
// only: an API key is made by its owner in the console, and nobody else is
// asked to approve it.
type ConfirmationPolicy interface {
	DeviceLoginConfirmation(ctx context.Context, principalID string) (bool, error)
}

// DeviceLoginService runs the registration side of login.
type DeviceLoginService struct {
	Regs DeviceRegistrationStore
	Keys DeviceKeyStore
	// Confirmation says which accounts ask for a code. Nil asks nobody.
	Confirmation ConfirmationPolicy

	// TTL and PollInterval default to the constants above when zero.
	TTL          time.Duration
	PollInterval time.Duration

	// Now and NewID are injectable for tests. Both default to the obvious
	// thing.
	Now   func() time.Time
	NewID func() string
}

func (s *DeviceLoginService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func (s *DeviceLoginService) newID() string {
	if s.NewID != nil {
		return s.NewID()
	}
	return randomID()
}

func (s *DeviceLoginService) ttl() time.Duration {
	if s.TTL > 0 {
		return s.TTL
	}
	return DefaultRegistrationTTL
}

// Interval is what the server tells the client to wait between polls.
func (s *DeviceLoginService) Interval() time.Duration {
	if s.PollInterval > 0 {
		return s.PollInterval
	}
	return DefaultPollInterval
}

// RegistrationRequest is what the register endpoint hands over: the key, the
// names the client gave itself, and where the request came from.
type RegistrationRequest struct {
	PublicKey            ed25519.PublicKey
	Hostname             string
	Label                string
	ClientAddress        string
	ClientAddressTrusted bool
}

// Register opens a pending registration for a public key and returns it. The
// caller has no credential yet, so this is the one authentication endpoint
// reachable without one -- which is why it stores nothing but a public key and
// grants nothing until a person approves it.
func (s *DeviceLoginService) Register(ctx context.Context, req RegistrationRequest) (*DeviceRegistration, error) {
	if len(req.PublicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("identity: public key is %d bytes, want %d", len(req.PublicKey), ed25519.PublicKeySize)
	}
	handle, err := NewHandle()
	if err != nil {
		return nil, err
	}
	now := s.now()
	reg := &DeviceRegistration{
		Handle:               handle,
		PublicKey:            req.PublicKey,
		Hostname:             req.Hostname,
		Label:                req.Label,
		ClientAddress:        req.ClientAddress,
		ClientAddressTrusted: req.ClientAddressTrusted,
		CreatedAt:            now,
		ExpiresAt:            now.Add(s.ttl()),
		Status:               RegistrationPending,
	}
	if err := s.Regs.CreateRegistration(ctx, reg); err != nil {
		return nil, err
	}
	return reg, nil
}

// unfinished reports whether a status still waits on somebody.
func unfinished(st RegistrationStatus) bool {
	return st == RegistrationPending || st == RegistrationApproving || st == RegistrationAwaitingConfirmation
}

// Poll reports where a registration stands (AUTH-013). An unfinished
// registration past its window is reported as expired rather than as still
// waiting, so a client that lost the window is told to start again instead of
// polling on.
func (s *DeviceLoginService) Poll(ctx context.Context, handle string) (*DeviceRegistration, error) {
	reg, err := s.Regs.RegistrationByHandle(ctx, handle)
	if err != nil {
		return nil, err
	}
	if reg.Status == RegistrationApproving {
		// Claimed, and the key may have been written by a step that never
		// got to record it (the process stopped between the two). The key
		// is the fact; the registration catches up with it.
		if key := s.writtenKey(ctx, reg); key != nil {
			reg.Status, reg.DeviceKeyID = RegistrationApproved, key.ID
			_, _ = s.Regs.UpdateRegistration(ctx, reg.Handle, func(r *DeviceRegistration) error {
				if r.Status != RegistrationApproving {
					return ErrRegistrationDecided
				}
				r.Status, r.DeviceKeyID = RegistrationApproved, key.ID
				return nil
			})
			return reg, nil
		}
	}
	if unfinished(reg.Status) && reg.Expired(s.now()) {
		reg.Status = RegistrationExpired
	}
	return reg, nil
}

// writtenKey is the live key a claimed registration became, if it was
// written: same public key, same account.
func (s *DeviceLoginService) writtenKey(ctx context.Context, reg *DeviceRegistration) *DeviceKey {
	key, err := s.Keys.DeviceKeyByPublicKey(ctx, reg.PublicKey)
	if err != nil || key.PrincipalID != reg.DecidedBy || key.IsRevoked() {
		return nil
	}
	return key
}

// ConfirmationRequired reports whether approving as principalID will ask for a
// confirmation code, so the page can say so before the button is pressed.
func (s *DeviceLoginService) ConfirmationRequired(ctx context.Context, principalID string) (bool, error) {
	if s.Confirmation == nil {
		return false, nil
	}
	return s.Confirmation.DeviceLoginConfirmation(ctx, principalID)
}

// Approval is what an approval produced: a device key, or -- for an account
// that asks for one -- a confirmation code to show the person who approved.
type Approval struct {
	Registration *DeviceRegistration
	// Key is nil while the registration awaits its confirmation code.
	Key *DeviceKey
	// ConfirmationCode is shown once, to the approver, and never stored.
	ConfirmationCode string
}

// Approve decides a pending registration for principalID.
//
// The decision is claimed in the registration store before anything is
// written to the key table, so of two people approving at once exactly one
// gets past the claim, and nobody's key is left behind by the other. The key
// is then written idempotently -- keyed by its public half -- which is what
// lets the claim and the write live in different stores.
func (s *DeviceLoginService) Approve(ctx context.Context, handle, principalID string) (*Approval, error) {
	confirm := false
	if s.Confirmation != nil {
		var err error
		if confirm, err = s.Confirmation.DeviceLoginConfirmation(ctx, principalID); err != nil {
			return nil, err
		}
	}
	code, digest := "", []byte(nil)
	if confirm {
		var err error
		if code, err = NewConfirmationCode(); err != nil {
			return nil, err
		}
		digest = confirmationDigest(code)
	}

	now := s.now()
	reg, err := s.Regs.UpdateRegistration(ctx, handle, func(r *DeviceRegistration) error {
		if r.Status != RegistrationPending {
			return ErrRegistrationDecided
		}
		if r.Expired(now) {
			return ErrRegistrationExpired
		}
		r.DecidedBy, r.DecidedAt = principalID, &now
		if confirm {
			r.Status = RegistrationAwaitingConfirmation
			r.ConfirmationDigest, r.ConfirmationAttempts = digest, ConfirmationAttempts
			return nil
		}
		r.Status = RegistrationApproving
		return nil
	})
	if err != nil {
		return nil, err
	}
	if confirm {
		return &Approval{Registration: reg, ConfirmationCode: code}, nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer cancel()
	key, err := s.finish(ctx, reg)
	if err != nil {
		return nil, err
	}
	return &Approval{Registration: reg, Key: key}, nil
}

// Confirm takes the code the CLI was given by its user (AUTH-026). A wrong
// code costs one of ConfirmationAttempts; the last one rejects the
// registration.
func (s *DeviceLoginService) Confirm(ctx context.Context, handle, code string) (*DeviceKey, error) {
	digest := confirmationDigest(code)
	now := s.now()
	remaining := -1
	var approver, fingerprint string
	reg, err := s.Regs.UpdateRegistration(ctx, handle, func(r *DeviceRegistration) error {
		remaining = -1 // the function may run again when updates race
		switch {
		case r.Status == RegistrationPending:
			return ErrNotAwaitingConfirmation
		case r.Status != RegistrationAwaitingConfirmation:
			return ErrRegistrationDecided
		case r.Expired(now):
			return ErrRegistrationExpired
		}
		if subtle.ConstantTimeCompare(r.ConfirmationDigest, digest) != 1 {
			r.ConfirmationAttempts--
			if r.ConfirmationAttempts <= 0 {
				r.ConfirmationAttempts = 0
				r.Status = RegistrationRejected
				r.ConfirmationDigest = nil
			}
			remaining = r.ConfirmationAttempts
			approver, fingerprint = r.DecidedBy, Fingerprint(r.PublicKey)
			return nil // the spent attempt has to be written
		}
		r.Status = RegistrationApproving
		r.ConfirmationDigest = nil
		return nil
	})
	if err != nil {
		return nil, err
	}
	if remaining >= 0 {
		return nil, &ConfirmationMismatchError{Remaining: remaining, Approver: approver, Fingerprint: fingerprint}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer cancel()
	return s.finish(ctx, reg)
}

// finish writes the key for a claimed registration and records it. If the key
// cannot be written the registration is marked failed, so the CLI stops
// rather than polling a registration nobody will finish.
func (s *DeviceLoginService) finish(ctx context.Context, reg *DeviceRegistration) (*DeviceKey, error) {
	key, err := s.bindRegistration(ctx, reg)
	if err != nil {
		if _, ferr := s.Regs.UpdateRegistration(ctx, reg.Handle, func(r *DeviceRegistration) error {
			if r.Status != RegistrationApproving {
				return ErrRegistrationDecided
			}
			r.Status = RegistrationFailed
			return nil
		}); ferr != nil {
			slog.Default().WarnContext(ctx, "device login: could not record a failed approval; it will show as expired",
				"error", ferr)
		}
		return nil, err
	}
	// If this last write is lost -- the cache went away between the two --
	// the key exists and the registration still says approving. Poll notices
	// the key and reports the registration approved, so the CLI still learns
	// its id once the cache is back.
	if _, err := s.Regs.UpdateRegistration(ctx, reg.Handle, func(r *DeviceRegistration) error {
		if r.Status != RegistrationApproving {
			return ErrRegistrationDecided
		}
		r.Status = RegistrationApproved
		r.DeviceKeyID = key.ID
		return nil
	}); err != nil {
		return nil, err
	}
	return key, nil
}

// Reject records a refusal. The CLI stops polling and says so, rather than
// timing out and leaving the user to guess whether they clicked the wrong
// button. A registration waiting for its confirmation code can be cancelled
// by the person who approved it, and by nobody else.
func (s *DeviceLoginService) Reject(ctx context.Context, handle, principalID string) error {
	now := s.now()
	_, err := s.Regs.UpdateRegistration(ctx, handle, func(r *DeviceRegistration) error {
		switch {
		case r.Status == RegistrationPending:
		case r.Status == RegistrationAwaitingConfirmation && r.DecidedBy == principalID:
		default:
			return ErrRegistrationDecided
		}
		if r.Expired(now) {
			return ErrRegistrationExpired
		}
		r.Status = RegistrationRejected
		r.DecidedBy, r.DecidedAt = principalID, &now
		r.ConfirmationDigest = nil
		return nil
	})
	return err
}

// RegisterDirect is the manual entry of AUTH-014: a person pastes a public key
// into the console for a machine that can neither open a browser nor copy a
// URL out of one. It skips the pending step because the person doing the
// pasting is already authenticated -- there is nobody else to ask, and so no
// confirmation code either.
func (s *DeviceLoginService) RegisterDirect(
	ctx context.Context, principalID string, pub ed25519.PublicKey, hostname, label string,
) (*DeviceKey, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("identity: public key is %d bytes, want %d", len(pub), ed25519.PublicKeySize)
	}
	if existing, err := s.Keys.DeviceKeyByPublicKey(ctx, pub); err == nil {
		return nil, fmt.Errorf("%w: this key is already registered as %s", ErrAlreadyExists, existing.ID)
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return s.createKey(ctx, &DeviceKey{
		PrincipalID: principalID, PublicKey: pub, Hostname: hostname, Label: label,
	})
}

// bindRegistration writes the key a claimed registration becomes. A key
// already registered under the same public half is handed back if it is the
// same account's and live -- that is a retry of this very approval -- and
// refused otherwise: two rows for one key pair would make revocation
// ambiguous, revoking one leaving the machine working through the other.
func (s *DeviceLoginService) bindRegistration(ctx context.Context, reg *DeviceRegistration) (*DeviceKey, error) {
	if existing, err := s.Keys.DeviceKeyByPublicKey(ctx, reg.PublicKey); err == nil {
		if existing.PrincipalID == reg.DecidedBy && !existing.IsRevoked() {
			return existing, nil
		}
		return nil, fmt.Errorf("%w: this key is already registered as %s", ErrAlreadyExists, existing.ID)
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return s.createKey(ctx, &DeviceKey{
		PrincipalID: reg.DecidedBy, PublicKey: reg.PublicKey,
		Hostname: reg.Hostname, Label: reg.Label,
		RegisteredFrom: reg.ClientAddress, RegisteredFromTrusted: reg.ClientAddressTrusted,
	})
}

func (s *DeviceLoginService) createKey(ctx context.Context, k *DeviceKey) (*DeviceKey, error) {
	k.ID = s.newID()
	k.CreatedAt = s.now()
	if err := s.Keys.CreateDeviceKey(ctx, k); err != nil {
		return nil, err
	}
	return k, nil
}

// confirmationAlphabet is Crockford's base32: digits and capitals without I,
// L, O and U, so nothing on the page can be read two ways.
const confirmationAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewConfirmationCode returns eight characters (40 bits) grouped as
// XXXX-XXXX for reading aloud or across two windows.
func NewConfirmationCode() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("identity: confirmation code: %w", err)
	}
	out := make([]byte, 0, 9)
	for i, b := range buf {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, confirmationAlphabet[int(b)%len(confirmationAlphabet)])
	}
	return string(out), nil
}

// NormalizeConfirmationCode is what a typed code is compared as: separators
// and spaces dropped, upper case, and the letters Crockford's alphabet leaves
// out read as the digits they look like.
func NormalizeConfirmationCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		switch r {
		case '-', ' ', '\t':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func confirmationDigest(code string) []byte {
	sum := sha256.Sum256([]byte(NormalizeConfirmationCode(code)))
	return sum[:]
}
