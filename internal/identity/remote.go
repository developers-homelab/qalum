package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote.go is the identity half of Qalum Remote (DESIGN.qalum-remote.md):
// who may use it (RM-001..RM-003), the pairing of a device's Remote key
// (RM-010..RM-013), and what a Remote channel has to pass to open and to stay
// open (RM-020, RM-002). The channel itself, and what it carries, lives in
// internal/server; this file decides and that one enforces.
//
// The server holds no secret of a device's here either: a pairing is a public
// key, and the pairing code is kept only as a digest.

// RemoteAccess is a Remote setting (RM-001). The system default is allow or
// deny; an account's own setting is follow, allow or deny.
type RemoteAccess string

const (
	RemoteFollow RemoteAccess = "follow"
	RemoteAllow  RemoteAccess = "allow"
	RemoteDeny   RemoteAccess = "deny"
)

// RemoteDefaultSetting is the server_setting key of the system default.
const RemoteDefaultSetting = "remote.default"

// DefaultRemotePolicy is the system default of a deployment that never set
// one (RM-001): Remote lets a browser open a tunnel on somebody's machine, so a
// new installation offers it to nobody until an administrator says so.
const DefaultRemotePolicy = RemoteDeny

// ParseRemoteDefault reads a system default: allow or deny.
func ParseRemoteDefault(s string) (RemoteAccess, bool) {
	switch v := RemoteAccess(strings.ToLower(strings.TrimSpace(s))); v {
	case RemoteAllow, RemoteDeny:
		return v, true
	}
	return "", false
}

// ParseRemoteAccess reads an account setting: follow, allow or deny.
func ParseRemoteAccess(s string) (RemoteAccess, bool) {
	if v := RemoteAccess(strings.ToLower(strings.TrimSpace(s))); v == RemoteFollow {
		return v, true
	}
	return ParseRemoteDefault(s)
}

// RemoteEligibility is RM-001 worked out for one account.
type RemoteEligibility struct {
	// Default is the system default, allow or deny.
	Default RemoteAccess
	// Access is the account's own setting, follow, allow or deny.
	Access RemoteAccess
	// Effective is the result, allow or deny.
	Effective RemoteAccess
	// Source says where Effective came from: "default" when the account
	// follows the system, "account" when it overrides it.
	Source string
}

// Allowed reports whether the account may use Remote.
func (e RemoteEligibility) Allowed() bool { return e.Effective == RemoteAllow }

// EffectiveRemoteAccess applies RM-001: an account that follows takes the
// system default; one that says allow or deny gets that. Anything unreadable
// on either side is deny, so a corrupt row fails closed.
func EffectiveRemoteAccess(def, account RemoteAccess) RemoteEligibility {
	if def != RemoteAllow {
		def = RemoteDeny
	}
	e := RemoteEligibility{Default: def, Access: account}
	switch account {
	case RemoteAllow, RemoteDeny:
		e.Effective, e.Source = account, "account"
	case RemoteFollow:
		e.Effective, e.Source = def, "default"
	default:
		e.Access, e.Effective, e.Source = RemoteDeny, RemoteDeny, "account"
	}
	return e
}

// RemotePairingStatus is where a pairing stands (RM-012). Expired is never
// stored: it is a pending pairing past its code's lifetime or out of attempts.
type RemotePairingStatus string

const (
	RemotePending RemotePairingStatus = "pending"
	RemoteActive  RemotePairingStatus = "active"
	RemoteRevoked RemotePairingStatus = "revoked"
	RemoteExpired RemotePairingStatus = "expired"
)

// Why a pairing was revoked. The same word is stored on the row, sent to the
// device in the revoke message, and written to the audit trail, so the three
// cannot tell different stories.
const (
	// RemoteReasonNotAllowed: the account's effective setting turned to deny
	// (RM-002), by the system default or by its own setting.
	RemoteReasonNotAllowed = "not_allowed"
	// RemoteReasonSuspended and RemoteReasonDeleted: the account was suspended
	// or deleted (RM-002).
	RemoteReasonSuspended = "principal_suspended"
	RemoteReasonDeleted   = "principal_deleted"
	// RemoteReasonDeviceKeyRevoked: the device key that started the pairing
	// was revoked (RM-013).
	RemoteReasonDeviceKeyRevoked = "device_key_revoked"
	// RemoteReasonRevokedByOwner: the owner revoked it in the console.
	RemoteReasonRevokedByOwner = "revoked_by_owner"
	// RemoteReasonDeviceDeleted: an administrator deleted the device.
	RemoteReasonDeviceDeleted = "device_deleted"
	// RemoteReasonReplaced: the same device key started a new pairing, which
	// takes the old one's place.
	RemoteReasonReplaced = "pairing_replaced"
	// RemoteReasonNotActive is given for a pairing that is not active and
	// carries no reason of its own: a pending one.
	RemoteReasonNotActive = "pairing_revoked"
)

// RemoteReasonPermissionMissing is why a channel is refused while its account
// holds no remote:enable (RM-002). It is not a revocation: the pairing stands,
// and the channel opens again once the permission is back.
const RemoteReasonPermissionMissing = "permission_missing"

// Pairing limits (RM-010, RM-011).
const (
	// RemoteCodeTTL is how long a pairing code can be confirmed.
	RemoteCodeTTL = 10 * time.Minute
	// RemoteCodeAttempts is how many wrong codes void a pairing.
	RemoteCodeAttempts = 5
	// RemoteReauthWindow is how new a session without a password to type has
	// to be to confirm a pairing.
	RemoteReauthWindow = 10 * time.Minute
	// RemoteDeviceIDPrefix marks a Remote device id.
	RemoteDeviceIDPrefix = "rd_"
	// maxRemoteHostname bounds the display name a device sends, in characters.
	maxRemoteHostname = 255
)

// RemoteDevice is one pairing: a row of remote_device.
type RemoteDevice struct {
	ID          string
	PrincipalID string
	// DeviceKeyID is the original device key (AUTH-001) that started the
	// pairing and still opens the device's tunnels.
	DeviceKeyID     string
	RemotePublicKey ed25519.PublicKey
	Hostname        string
	// Status is what is stored: pending, active or revoked. StatusAt says
	// whether a pending one has expired.
	Status         RemotePairingStatus
	PairingVersion int
	// CodeDigest is the SHA-256 of the normalised pairing code while the
	// pairing is pending, and empty after.
	CodeDigest     []byte
	CodeExpiresAt  time.Time
	FailedAttempts int
	CreatedAt      time.Time
	ConfirmedAt    *time.Time
	LastSeenAt     *time.Time
	RevokedAt      *time.Time
	RevokeReason   string
}

// StatusAt is the status RM-012 reports: a pending pairing past its code's
// lifetime, or out of attempts, is expired.
func (d *RemoteDevice) StatusAt(now time.Time) RemotePairingStatus {
	if d.Status == RemotePending &&
		(now.After(d.CodeExpiresAt) || d.FailedAttempts >= RemoteCodeAttempts) {
		return RemoteExpired
	}
	return d.Status
}

// Clone returns a copy that shares nothing with d.
func (d *RemoteDevice) Clone() *RemoteDevice {
	c := *d
	c.RemotePublicKey = append(ed25519.PublicKey(nil), d.RemotePublicKey...)
	c.CodeDigest = append([]byte(nil), d.CodeDigest...)
	for _, t := range []**time.Time{&c.ConfirmedAt, &c.LastSeenAt, &c.RevokedAt} {
		if *t != nil {
			v := **t
			*t = &v
		}
	}
	return &c
}

// RemoteDeviceFilter pages the administrator's device list (RM-060).
type RemoteDeviceFilter struct {
	// SeenBefore keeps devices last seen before it, and devices never seen
	// that were paired before it: both are what "not used since" means.
	SeenBefore time.Time
	Cursor     string
	Limit      int
}

// RemoteDevicePage is one page of devices, newest first.
type RemoteDevicePage struct {
	Devices    []*RemoteDevice
	NextCursor string
}

// RemoteRevokeScope picks the pairings a revocation ends. Exactly one field is
// set. Only pending and active pairings are touched; a revoked one keeps the
// reason it was first revoked for.
type RemoteRevokeScope struct {
	DeviceID    string
	PrincipalID string
	DeviceKeyID string
	// Followers is every account whose own setting is follow: the ones a
	// change of the system default reaches (RM-001).
	Followers bool
}

// RemoteStore persists pairings and the two Remote settings.
type RemoteStore interface {
	// RemoteDefault returns the stored system default, and false when none
	// was ever stored.
	RemoteDefault(ctx context.Context) (RemoteAccess, bool, error)
	SetRemoteDefault(ctx context.Context, v RemoteAccess, by string, at time.Time) error
	// RemoteAccessOf returns the own setting of each principal that exists;
	// one that does not is absent from the map.
	RemoteAccessOf(ctx context.Context, principalIDs ...string) (map[string]RemoteAccess, error)
	// SetRemoteAccess is ErrNotFound for a principal that does not exist.
	SetRemoteAccess(ctx context.Context, principalID string, v RemoteAccess) error

	// PutRemotePairing stores a new pending pairing for d.DeviceKeyID. When
	// the device key already has a row, that row is replaced: d takes its id
	// and the next pairing version, and the row as it was is returned.
	// Otherwise d is inserted as it is, at version 1, and prev is nil.
	PutRemotePairing(ctx context.Context, d *RemoteDevice) (prev *RemoteDevice, err error)
	RemoteDeviceByID(ctx context.Context, id string) (*RemoteDevice, error)
	RemoteDevicesByPrincipal(ctx context.Context, principalID string) ([]*RemoteDevice, error)
	// UpdateRemoteDevice applies fn to the stored row atomically. If fn
	// returns an error nothing is written.
	UpdateRemoteDevice(ctx context.Context, id string, fn func(*RemoteDevice) error) (*RemoteDevice, error)
	// RevokeRemoteDevices revokes the pending and active pairings in scope and
	// returns them as they now are.
	RevokeRemoteDevices(ctx context.Context, scope RemoteRevokeScope, reason string, at time.Time) ([]*RemoteDevice, error)
	DeleteRemoteDevice(ctx context.Context, id string) error
	TouchRemoteDevice(ctx context.Context, id string, at time.Time) error
	ListRemoteDevices(ctx context.Context, f RemoteDeviceFilter) (*RemoteDevicePage, error)
}

// RemoteLink reaches the devices whose Remote channel is open on this node.
type RemoteLink interface {
	// Revoke tells a device its pairing has ended and closes its Remote
	// channel (RM-002). A device not online here is not an error: it is
	// refused when it next connects.
	Revoke(deviceID, reason string)
}

// Errors of the pairing flow and the Remote channel. The console and the
// channel map each to the error code the design names.
var (
	// ErrRemoteNotAllowed: the account's effective setting is deny, or the
	// account is not active (RM-001, RM-020). remote_not_allowed.
	ErrRemoteNotAllowed = errors.New("identity: Remote is not allowed for this account")
	// ErrRemotePairingRevoked: the pairing is not active. pairing_revoked.
	ErrRemotePairingRevoked = errors.New("identity: the Remote pairing is not active")
	// ErrRemoteDeviceKeyRevoked: the device key that started the pairing is
	// revoked (RM-013). device_key_revoked.
	ErrRemoteDeviceKeyRevoked = errors.New("identity: the device key that started this pairing has been revoked")
	// ErrRemotePairingExpired: the code's lifetime is over, or the attempts
	// are (RM-011). expired.
	ErrRemotePairingExpired = errors.New("identity: the Remote pairing code has expired or run out of attempts")
	// ErrRemotePairingConfirmed: the pairing is already active.
	ErrRemotePairingConfirmed = errors.New("identity: the Remote pairing is already confirmed")
	// ErrRemoteCodeMismatch: a wrong code; RemoteCodeMismatchError says how
	// many tries are left.
	ErrRemoteCodeMismatch = errors.New("identity: the Remote pairing code does not match")
	// ErrRemoteBadKey: the Remote public key is not an Ed25519 public key.
	ErrRemoteBadKey = errors.New("identity: the Remote public key is not a 32-byte Ed25519 key")
	// ErrRemoteBadHostname: the display name is too long or holds control
	// characters.
	ErrRemoteBadHostname = errors.New("identity: the hostname is too long or holds control characters")
)

// RemoteCodeMismatchError is a wrong pairing code with tries left.
type RemoteCodeMismatchError struct{ Remaining int }

func (e *RemoteCodeMismatchError) Error() string {
	return fmt.Sprintf("%v; attempts left: %d", ErrRemoteCodeMismatch, e.Remaining)
}

func (e *RemoteCodeMismatchError) Is(target error) bool { return target == ErrRemoteCodeMismatch }

// RemoteRefusal is why a pairing may not open, or keep, a Remote channel. Err
// is one of ErrRemotePairingRevoked, ErrRemoteNotAllowed and
// ErrRemoteDeviceKeyRevoked, which is what the channel answers; Reason is the
// word a device that is already online is sent with its revoke message.
type RemoteRefusal struct {
	Err    error
	Reason string
	// PairingKept says the pairing stands: the channel is refused for now,
	// not revoked, so a device already online is disconnected without being
	// told to forget its pairing (RM-002).
	PairingKept bool
}

func (e *RemoteRefusal) Error() string { return e.Err.Error() + " (" + e.Reason + ")" }
func (e *RemoteRefusal) Unwrap() error { return e.Err }

// RemoteService runs eligibility, pairing and revocation.
type RemoteService struct {
	Store      RemoteStore
	Principals PrincipalStore
	Keys       DeviceKeyStore
	// Challenges holds the nonces the Remote channel is opened with, under
	// "remote:<device id>" so they can never be spent as a device key's.
	Challenges ChallengeStore
	// Audience is this server's Control Host as protocol.Audience gives it:
	// the name a Remote challenge is signed for and a command is signed with.
	Audience string
	// SigningKey signs commands (RM-040); paired devices hold its public half.
	SigningKey ed25519.PrivateKey
	// Link closes the Remote channels of pairings revoked here (RM-002). Nil
	// leaves them to the channel's own re-validation.
	Link RemoteLink
	// Permissions resolves whether the account holds remote:enable, which
	// every channel check asks (RM-003). Nil refuses every channel: a check
	// that cannot be made must not pass.
	Permissions *Permissions

	Now   func() time.Time
	NewID func() string
}

func (s *RemoteService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func (s *RemoteService) newDeviceID() string {
	if s.NewID != nil {
		return RemoteDeviceIDPrefix + s.NewID()
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	return RemoteDeviceIDPrefix + hex.EncodeToString(b[:])
}

// ServerPublicKey is what a device keeps at pairing to verify commands with.
func (s *RemoteService) ServerPublicKey() ed25519.PublicKey {
	if len(s.SigningKey) != ed25519.PrivateKeySize {
		return nil
	}
	return s.SigningKey.Public().(ed25519.PublicKey)
}

// kick closes the Remote channel of each device given, if it is online here.
func (s *RemoteService) kick(devices []*RemoteDevice, reason string) {
	if s.Link == nil {
		return
	}
	for _, d := range devices {
		s.Link.Revoke(d.ID, reason)
	}
}

// --- eligibility (RM-001) ---

// Default is the system default: the stored one, or deny when none was ever
// stored. A stored value that is neither allow nor deny reads as deny.
func (s *RemoteService) Default(ctx context.Context) (RemoteAccess, error) {
	v, ok, err := s.Store.RemoteDefault(ctx)
	if err != nil {
		return "", err
	}
	if !ok {
		return DefaultRemotePolicy, nil
	}
	if v != RemoteAllow {
		return RemoteDeny, nil
	}
	return v, nil
}

// Eligibility works RM-001 out for one account. ErrNotFound when there is no
// such account.
func (s *RemoteService) Eligibility(ctx context.Context, principalID string) (RemoteEligibility, error) {
	def, all, err := s.EligibilityOf(ctx, principalID)
	if err != nil {
		return RemoteEligibility{}, err
	}
	e, ok := all[principalID]
	if !ok {
		return RemoteEligibility{Default: def}, ErrNotFound
	}
	return e, nil
}

// EligibilityOf works RM-001 out for several accounts with one read of the
// default and one of the settings. An account that does not exist is absent.
func (s *RemoteService) EligibilityOf(ctx context.Context, principalIDs ...string) (RemoteAccess, map[string]RemoteEligibility, error) {
	def, err := s.Default(ctx)
	if err != nil {
		return "", nil, err
	}
	access, err := s.Store.RemoteAccessOf(ctx, principalIDs...)
	if err != nil {
		return "", nil, err
	}
	out := make(map[string]RemoteEligibility, len(access))
	for id, a := range access {
		out[id] = EffectiveRemoteAccess(def, a)
	}
	return def, out, nil
}

// SetDefault changes the system default. Every account that follows it takes
// the new value at once (RM-001); turning it to deny revokes their pairings
// and closes their Remote channels (RM-002).
func (s *RemoteService) SetDefault(ctx context.Context, v RemoteAccess, actorID string) (prev RemoteAccess, revoked []*RemoteDevice, err error) {
	if v != RemoteAllow && v != RemoteDeny {
		return "", nil, fmt.Errorf("identity: a Remote default is allow or deny, not %q", v)
	}
	if prev, err = s.Default(ctx); err != nil {
		return "", nil, err
	}
	if err := s.Store.SetRemoteDefault(ctx, v, actorID, s.now()); err != nil {
		return "", nil, err
	}
	if v == RemoteDeny {
		// Not only on the change from allow: a second deny also sweeps a
		// pairing an earlier failure left behind, and revoking is idempotent.
		if revoked, err = s.Store.RevokeRemoteDevices(ctx, RemoteRevokeScope{Followers: true},
			RemoteReasonNotAllowed, s.now()); err != nil {
			return prev, nil, err
		}
		s.kick(revoked, RemoteReasonNotAllowed)
	}
	return prev, revoked, nil
}

// SetAccess changes one account's own setting, and revokes its pairings when
// the result is deny (RM-002).
func (s *RemoteService) SetAccess(ctx context.Context, principalID string, v RemoteAccess) (prev RemoteAccess, now RemoteEligibility, revoked []*RemoteDevice, err error) {
	if _, ok := ParseRemoteAccess(string(v)); !ok {
		return "", RemoteEligibility{}, nil, fmt.Errorf("identity: a Remote setting is follow, allow or deny, not %q", v)
	}
	before, err := s.Eligibility(ctx, principalID)
	if err != nil {
		return "", RemoteEligibility{}, nil, err
	}
	if err := s.Store.SetRemoteAccess(ctx, principalID, v); err != nil {
		return "", RemoteEligibility{}, nil, err
	}
	if now, err = s.Eligibility(ctx, principalID); err != nil {
		return before.Access, RemoteEligibility{}, nil, err
	}
	if !now.Allowed() {
		if revoked, err = s.Store.RevokeRemoteDevices(ctx, RemoteRevokeScope{PrincipalID: principalID},
			RemoteReasonNotAllowed, s.now()); err != nil {
			return before.Access, now, nil, err
		}
		s.kick(revoked, RemoteReasonNotAllowed)
	}
	return before.Access, now, revoked, nil
}

// --- pairing (RM-010..RM-013) ---

// RemotePairing is a pairing just started: the row, the code to show once, and
// the pairing it replaced, if any.
type RemotePairing struct {
	Device   *RemoteDevice
	Code     string
	Replaced *RemoteDevice
}

// StartPairing records a pending pairing for the device key that signed the
// request (RM-010). The code is returned once and only its digest is kept. A
// pairing the same device key already had -- pending, active or revoked -- is
// replaced; an active one's channel is closed, since its key is no longer the
// pairing's.
func (s *RemoteService) StartPairing(ctx context.Context, principalID, deviceKeyID string, remoteKey ed25519.PublicKey, hostname string) (*RemotePairing, error) {
	if len(remoteKey) != ed25519.PublicKeySize {
		return nil, ErrRemoteBadKey
	}
	hostname = strings.TrimSpace(hostname)
	if utf8.RuneCountInString(hostname) > maxRemoteHostname || strings.IndexFunc(hostname, unicode.IsControl) >= 0 {
		return nil, ErrRemoteBadHostname
	}
	elig, err := s.Eligibility(ctx, principalID)
	if err != nil {
		return nil, err
	}
	if !elig.Allowed() {
		return nil, ErrRemoteNotAllowed
	}
	key, err := s.Keys.DeviceKeyByID(ctx, deviceKeyID)
	if err != nil {
		return nil, err
	}
	if key.PrincipalID != principalID {
		return nil, ErrNotFound
	}
	if key.IsRevoked() {
		return nil, ErrRemoteDeviceKeyRevoked
	}
	code, err := NewConfirmationCode()
	if err != nil {
		return nil, err
	}
	now := s.now()
	d := &RemoteDevice{
		ID:              s.newDeviceID(),
		PrincipalID:     principalID,
		DeviceKeyID:     deviceKeyID,
		RemotePublicKey: append(ed25519.PublicKey(nil), remoteKey...),
		Hostname:        hostname,
		Status:          RemotePending,
		PairingVersion:  1,
		CodeDigest:      confirmationDigest(code),
		CodeExpiresAt:   now.Add(RemoteCodeTTL),
		CreatedAt:       now,
	}
	prev, err := s.Store.PutRemotePairing(ctx, d)
	if err != nil {
		return nil, err
	}
	if prev != nil && prev.Status == RemoteActive {
		s.kick([]*RemoteDevice{prev}, RemoteReasonReplaced)
	}
	return &RemotePairing{Device: d, Code: code, Replaced: prev}, nil
}

// Pairing returns one of principalID's pairings. Another account's, and one
// that does not exist, are both ErrNotFound (RM-011).
func (s *RemoteService) Pairing(ctx context.Context, principalID, deviceID string) (*RemoteDevice, error) {
	d, err := s.Store.RemoteDeviceByID(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if d.PrincipalID != principalID {
		return nil, ErrNotFound
	}
	return d, nil
}

// Device returns any pairing, whoever's it is. For the administrator.
func (s *RemoteService) Device(ctx context.Context, deviceID string) (*RemoteDevice, error) {
	return s.Store.RemoteDeviceByID(ctx, deviceID)
}

// Devices lists principalID's pairings, newest first.
func (s *RemoteService) Devices(ctx context.Context, principalID string) ([]*RemoteDevice, error) {
	return s.Store.RemoteDevicesByPrincipal(ctx, principalID)
}

// ListDevices pages every pairing, for the administrator.
func (s *RemoteService) ListDevices(ctx context.Context, f RemoteDeviceFilter) (*RemoteDevicePage, error) {
	return s.Store.ListRemoteDevices(ctx, f)
}

// ConfirmPairing is RM-011 after the console has re-authenticated the owner:
// the code the CLI printed makes the pairing active. A wrong code costs one of
// RemoteCodeAttempts, and the last one voids the pairing. The account has to
// be allowed and the original device key live at the moment of confirming,
// not only when the pairing started.
func (s *RemoteService) ConfirmPairing(ctx context.Context, principalID, deviceID, code string) (*RemoteDevice, error) {
	d, err := s.Pairing(ctx, principalID, deviceID)
	if err != nil {
		return nil, err
	}
	elig, err := s.Eligibility(ctx, principalID)
	if err != nil {
		return nil, err
	}
	if !elig.Allowed() {
		return nil, ErrRemoteNotAllowed
	}
	if key, err := s.Keys.DeviceKeyByID(ctx, d.DeviceKeyID); err != nil || key.IsRevoked() {
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		return nil, ErrRemoteDeviceKeyRevoked
	}
	digest := confirmationDigest(code)
	now := s.now()
	var mismatch *RemoteCodeMismatchError
	updated, err := s.Store.UpdateRemoteDevice(ctx, deviceID, func(cur *RemoteDevice) error {
		mismatch = nil
		if cur.PrincipalID != principalID {
			return ErrNotFound
		}
		switch cur.StatusAt(now) {
		case RemoteActive:
			return ErrRemotePairingConfirmed
		case RemoteRevoked:
			return ErrRemotePairingRevoked
		case RemoteExpired:
			return ErrRemotePairingExpired
		}
		if len(cur.CodeDigest) == 0 || subtle.ConstantTimeCompare(cur.CodeDigest, digest) != 1 {
			// The attempt is written, which is why this is not an error
			// returned from fn: an error would roll it back.
			cur.FailedAttempts++
			mismatch = &RemoteCodeMismatchError{Remaining: RemoteCodeAttempts - cur.FailedAttempts}
			return nil
		}
		cur.Status = RemoteActive
		confirmed := now
		cur.ConfirmedAt = &confirmed
		cur.CodeDigest = nil
		cur.FailedAttempts = 0
		return nil
	})
	if err != nil {
		return nil, err
	}
	if mismatch != nil {
		if mismatch.Remaining <= 0 {
			return nil, ErrRemotePairingExpired
		}
		return nil, mismatch
	}
	return updated, nil
}

// RevokeDevice ends one of principalID's pairings (RM-013) and closes its
// Remote channel. Revoking one already revoked changes nothing and is not an
// error; the second return says whether this call revoked it.
func (s *RemoteService) RevokeDevice(ctx context.Context, principalID, deviceID, reason string) (*RemoteDevice, bool, error) {
	d, err := s.Pairing(ctx, principalID, deviceID)
	if err != nil {
		return nil, false, err
	}
	revoked, err := s.Store.RevokeRemoteDevices(ctx, RemoteRevokeScope{DeviceID: d.ID}, reason, s.now())
	if err != nil {
		return nil, false, err
	}
	s.kick(revoked, reason)
	if len(revoked) == 0 {
		return d, false, nil
	}
	return revoked[0], true, nil
}

// DeleteDevice closes a device's Remote channel and removes the pairing, for
// the administrator (RM-060). The device has to pair again.
func (s *RemoteService) DeleteDevice(ctx context.Context, deviceID string) (*RemoteDevice, error) {
	d, err := s.Store.RemoteDeviceByID(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if err := s.Store.DeleteRemoteDevice(ctx, deviceID); err != nil {
		return nil, err
	}
	s.kick([]*RemoteDevice{d}, RemoteReasonDeviceDeleted)
	return d, nil
}

// RevokeAllOf revokes every pairing of an account, for a suspension or a
// deletion (RM-002), and closes their channels.
func (s *RemoteService) RevokeAllOf(ctx context.Context, principalID, reason string) ([]*RemoteDevice, error) {
	revoked, err := s.Store.RevokeRemoteDevices(ctx, RemoteRevokeScope{PrincipalID: principalID}, reason, s.now())
	if err != nil {
		return nil, err
	}
	s.kick(revoked, reason)
	return revoked, nil
}

// RevokeForDeviceKey revokes the pairing a device key started, when that key
// is revoked (RM-013).
func (s *RemoteService) RevokeForDeviceKey(ctx context.Context, deviceKeyID string) ([]*RemoteDevice, error) {
	revoked, err := s.Store.RevokeRemoteDevices(ctx, RemoteRevokeScope{DeviceKeyID: deviceKeyID},
		RemoteReasonDeviceKeyRevoked, s.now())
	if err != nil {
		return nil, err
	}
	s.kick(revoked, RemoteReasonDeviceKeyRevoked)
	return revoked, nil
}

// --- the Remote channel (RM-020) ---

// remoteChallengeKey is where a Remote nonce is held in the challenge store.
// The prefix keeps it apart from a device key's: a device id and a key id can
// never name the same set of outstanding nonces.
func remoteChallengeKey(deviceID string) string { return "remote:" + deviceID }

// IssueRemoteChallenge returns a nonce for an active pairing's Remote key to
// sign (RM-020). Anything else -- unknown, pending, revoked -- is ErrNotFound:
// the caller has no key to sign with in any of them, and telling them apart
// would tell an unauthenticated caller which device ids exist.
func (s *RemoteService) IssueRemoteChallenge(ctx context.Context, deviceID string) ([]byte, time.Duration, error) {
	d, err := s.Store.RemoteDeviceByID(ctx, deviceID)
	if err != nil {
		return nil, 0, err
	}
	if d.Status != RemoteActive {
		return nil, 0, ErrNotFound
	}
	nonce, err := NewChallenge()
	if err != nil {
		return nil, 0, err
	}
	if err := s.Challenges.Issue(ctx, remoteChallengeKey(deviceID), nonce, s.now().Add(ChallengeTTL)); err != nil {
		return nil, 0, unavailable("issue remote challenge", err)
	}
	return nonce, ChallengeTTL, nil
}

// AuthenticateRemote verifies a Remote channel's upgrade (RM-020): a nonce this
// server issued for the device and has not seen spent, signed by the pairing's
// Remote key for this server, and then everything check asks of the pairing.
//
// The signature is checked before the pairing's state, so only the holder of
// the Remote key learns why its pairing is refused.
func (s *RemoteService) AuthenticateRemote(ctx context.Context, deviceID string, nonce []byte, sig string) (*RemoteDevice, error) {
	if s.Audience == "" {
		return nil, ErrNoAudience
	}
	d, err := s.Store.RemoteDeviceByID(ctx, deviceID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}
	spent, err := s.Challenges.Consume(ctx, remoteChallengeKey(deviceID), nonce, s.now())
	if err != nil {
		return nil, unavailable("consume remote challenge", err)
	}
	if !spent {
		return nil, ErrUnknownChallenge
	}
	if !protocol.VerifyRemoteChallenge(d.RemotePublicKey, s.Audience, d.ID, nonce, sig) {
		return nil, ErrBadSignature
	}
	if err := s.check(ctx, d); err != nil {
		return nil, err
	}
	_ = s.Store.TouchRemoteDevice(ctx, d.ID, s.now())
	return d, nil
}

// ValidateRemote is the check a Remote channel that is already open repeats:
// on every operation and every ping (RM-002's backstop for a revocation that
// did not reach this node). pairingVersion is the one the channel opened
// with; a pairing started again since is a different pairing.
func (s *RemoteService) ValidateRemote(ctx context.Context, deviceID string, pairingVersion int) error {
	d, err := s.Store.RemoteDeviceByID(ctx, deviceID)
	if errors.Is(err, ErrNotFound) {
		return &RemoteRefusal{Err: ErrRemotePairingRevoked, Reason: RemoteReasonDeviceDeleted}
	}
	if err != nil {
		return err
	}
	if d.PairingVersion != pairingVersion {
		return &RemoteRefusal{Err: ErrRemotePairingRevoked, Reason: RemoteReasonReplaced}
	}
	return s.check(ctx, d)
}

// TouchRemote records when a device was last online.
func (s *RemoteService) TouchRemote(ctx context.Context, deviceID string, at time.Time) error {
	return s.Store.TouchRemoteDevice(ctx, deviceID, at)
}

// check is what RM-020 asks of a pairing besides its key: active, its account
// active and allowed, its original device key live, and the account holding
// remote:enable. Each refusal says which, and with what word a device already
// online is told. The last one alone keeps the pairing.
func (s *RemoteService) check(ctx context.Context, d *RemoteDevice) error {
	if d.Status != RemoteActive {
		reason := d.RevokeReason
		if reason == "" {
			reason = RemoteReasonNotActive
		}
		return &RemoteRefusal{Err: ErrRemotePairingRevoked, Reason: reason}
	}
	p, err := s.Principals.PrincipalByID(ctx, d.PrincipalID)
	if errors.Is(err, ErrNotFound) {
		return &RemoteRefusal{Err: ErrRemotePairingRevoked, Reason: RemoteReasonDeleted}
	}
	if err != nil {
		return err
	}
	if p.Status != StatusActive {
		return &RemoteRefusal{Err: ErrRemoteNotAllowed, Reason: RemoteReasonSuspended}
	}
	elig, err := s.Eligibility(ctx, d.PrincipalID)
	if err != nil {
		return err
	}
	if !elig.Allowed() {
		return &RemoteRefusal{Err: ErrRemoteNotAllowed, Reason: RemoteReasonNotAllowed}
	}
	key, err := s.Keys.DeviceKeyByID(ctx, d.DeviceKeyID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if err != nil || key.IsRevoked() {
		return &RemoteRefusal{Err: ErrRemoteDeviceKeyRevoked, Reason: RemoteReasonDeviceKeyRevoked}
	}
	permitted := false
	if s.Permissions != nil {
		perms, err := s.Permissions.PermissionsOf(ctx, d.PrincipalID)
		if err != nil {
			return err
		}
		permitted = perms.Has(PermRemoteEnable)
	}
	if !permitted {
		return &RemoteRefusal{Err: ErrRemoteNotAllowed, Reason: RemoteReasonPermissionMissing, PairingKept: true}
	}
	return nil
}
