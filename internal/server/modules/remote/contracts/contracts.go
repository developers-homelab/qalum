package contracts

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// RemoteAccess is a Remote eligibility setting (RM-001).
type RemoteAccess string

const (
	RemoteFollow RemoteAccess = "follow"
	RemoteAllow  RemoteAccess = "allow"
	RemoteDeny   RemoteAccess = "deny"
)

// DefaultRemotePolicy is the system default when unset (RM-001): fail-closed deny.
const DefaultRemotePolicy = RemoteDeny

// RemoteEligibility is RM-001 resolved for one account.
type RemoteEligibility struct {
	Default   RemoteAccess `json:"default"`
	Access    RemoteAccess `json:"access"`
	Effective RemoteAccess `json:"effective"`
	Source    string       `json:"source"` // "default" or "account"
}

// Allowed reports whether the account may currently use Remote.
func (e RemoteEligibility) Allowed() bool { return e.Effective == RemoteAllow }

// RemotePairingStatus is the lifecycle state of a Remote pairing (RM-012).
type RemotePairingStatus string

const (
	RemotePending RemotePairingStatus = "pending"
	RemoteActive  RemotePairingStatus = "active"
	RemoteRevoked RemotePairingStatus = "revoked"
	RemoteExpired RemotePairingStatus = "expired"
)

// Canonical revocation and refusal reasons shared across DB, wire, and audit.
const (
	RemoteReasonNotAllowed        = "not_allowed"
	RemoteReasonSuspended         = "principal_suspended"
	RemoteReasonDeleted           = "principal_deleted"
	RemoteReasonDeviceKeyRevoked  = "device_key_revoked"
	RemoteReasonRevokedByOwner    = "revoked_by_owner"
	RemoteReasonDeviceDeleted     = "device_deleted"
	RemoteReasonReplaced          = "pairing_replaced"
	RemoteReasonNotActive         = "pairing_revoked"
	RemoteReasonPermissionMissing = "permission_missing"
)

// Pairing & challenge constants (RM-010, RM-011, RM-020).
const (
	RemoteCodeTTL        = 10 * time.Minute
	RemoteCodeAttempts   = 5
	RemoteReauthWindow   = 10 * time.Minute
	RemoteChallengeTTL   = 2 * time.Minute
	RemoteDeviceIDPrefix = "rd_"
	DefaultDevicePage    = 50
	MaxDevicePage        = 200
)

// Sentinel errors returned by modules/remote.
var (
	ErrNotFound                = errors.New("remote: not found")
	ErrForbidden               = errors.New("remote: forbidden")
	ErrInvalid                 = errors.New("remote: invalid input")
	ErrInvalidCursor           = errors.New("remote: invalid cursor")
	ErrRemoteNotAllowed        = errors.New("remote: Remote is not allowed for this account")
	ErrRemotePairingRevoked    = errors.New("remote: the Remote pairing is not active")
	ErrRemoteDeviceKeyRevoked  = errors.New("remote: the device key that started this pairing has been revoked")
	ErrRemotePairingExpired    = errors.New("remote: the Remote pairing code has expired or run out of attempts")
	ErrRemotePairingConfirmed  = errors.New("remote: the Remote pairing is already confirmed")
	ErrRemoteCodeMismatch      = errors.New("remote: the Remote pairing code does not match")
	ErrRemoteBadKey            = errors.New("remote: the Remote public key is not a 32-byte Ed25519 key")
	ErrRemoteBadHostname       = errors.New("remote: the hostname is too long or holds control characters")
	ErrNoAudience              = errors.New("remote: server control host audience is not configured")
	ErrInvalidToken            = errors.New("remote: invalid device credentials")
	ErrUnknownChallenge        = errors.New("remote: unknown or already used challenge")
	ErrBadSignature            = errors.New("remote: invalid challenge signature")
	ErrRemoteOffline           = errors.New("remote: the device is not online on this node")
	ErrRemoteNotSynced         = errors.New("remote: the device has not reported a valid connection list")
	ErrRemoteConnectionChanged = errors.New("remote: the connection has changed; refresh")
	ErrRemoteBusy              = errors.New("remote: the device has too many commands waiting")
	ErrRemoteOpConflict        = errors.New("remote: that op_id was used for a different operation")
	ErrRemoteManageDisabled    = errors.New("remote: the device does not let this server change its connections")
	ErrRemoteConnectionExists  = errors.New("remote: the device already has a connection of that name")
	ErrRemoteNotEditable       = errors.New("remote: only connections of the user config can be changed remotely")
)

// RemoteCodeMismatchError carries remaining confirmation attempts.
type RemoteCodeMismatchError struct {
	Remaining int
}

func (e *RemoteCodeMismatchError) Error() string {
	return fmt.Sprintf("%v; attempts left: %d", ErrRemoteCodeMismatch, e.Remaining)
}

func (e *RemoteCodeMismatchError) Is(target error) bool { return target == ErrRemoteCodeMismatch }

// RemoteRefusal explains why a Remote channel may not open or remain open.
type RemoteRefusal struct {
	Err         error
	Reason      string
	PairingKept bool
}

func (e *RemoteRefusal) Error() string { return e.Err.Error() + " (" + e.Reason + ")" }
func (e *RemoteRefusal) Unwrap() error { return e.Err }

// RemoteDevice is one paired (or pending/revoked) device record.
type RemoteDevice struct {
	ID              string
	PrincipalID     string
	DeviceKeyID     string
	RemotePublicKey ed25519.PublicKey
	Hostname        string
	Status          RemotePairingStatus
	PairingVersion  int
	CodeDigest      []byte
	CodeExpiresAt   time.Time
	FailedAttempts  int
	CreatedAt       time.Time
	ConfirmedAt     *time.Time
	LastSeenAt      *time.Time
	RevokedAt       *time.Time
	RevokeReason    string
}

// StatusAt returns the effective status at now (RM-012).
func (d *RemoteDevice) StatusAt(now time.Time) RemotePairingStatus {
	if d.Status == RemotePending &&
		(now.After(d.CodeExpiresAt) || d.FailedAttempts >= RemoteCodeAttempts) {
		return RemoteExpired
	}
	return d.Status
}

// Clone returns a deep copy of d.
func (d *RemoteDevice) Clone() *RemoteDevice {
	if d == nil {
		return nil
	}
	c := *d
	c.RemotePublicKey = append(ed25519.PublicKey(nil), d.RemotePublicKey...)
	c.CodeDigest = append([]byte(nil), d.CodeDigest...)
	for _, tp := range []**time.Time{&c.ConfirmedAt, &c.LastSeenAt, &c.RevokedAt} {
		if *tp != nil {
			v := **tp
			*tp = &v
		}
	}
	return &c
}

// RemotePairing is the one-time outcome of StartPairing (code shown once).
type RemotePairing struct {
	Device   *RemoteDevice
	Code     string
	Replaced *RemoteDevice
}

// RemoteDeviceFilter pages admin Remote device listings (RM-060).
type RemoteDeviceFilter struct {
	SeenBefore time.Time
	Cursor     string
	Limit      int
}

// RemoteDevicePage is one newest-first keyset page of paired devices.
type RemoteDevicePage struct {
	Devices    []*RemoteDevice
	NextCursor string
}

// RemoteLiveState is one device's live state on this node (RM-030..RM-032).
type RemoteLiveState struct {
	Online            bool
	Synced            bool
	Generation        int64
	ConnectedAt       time.Time
	Connections       []protocol.RemoteConnection
	ManageConnections bool
}

// RemoteOpState is the lifecycle state of a Remote command (RM-043).
type RemoteOpState string

const (
	RemoteOpPending RemoteOpState = "pending"
	RemoteOpDone    RemoteOpState = "done"
	RemoteOpFailed  RemoteOpState = "failed"
	RemoteOpUnknown RemoteOpState = "unknown"
)

// Server-generated operation failure/unknown codes.
const (
	RemoteOpCodeDisconnected = "disconnected"
	RemoteOpCodeTimeout      = "timeout"
	RemoteOpCodeSendFailed   = "send_failed"
)

// RemoteCommand is a command requested by the console (RM-040).
type RemoteCommand struct {
	DeviceID      string
	OwnerID       string
	OperatorID    string
	OpID          string
	Action        string
	ConnectionID  string
	ConfigVersion string
	InstanceID    string
	Settings      *protocol.RemoteSettings
}

// RemoteOp tracks one dispatched Remote command and its outcome.
type RemoteOp struct {
	OpID           string
	DeviceID       string
	ConnectionID   string
	ConnectionName string
	Action         string
	OwnerID        string
	OperatorID     string
	State          RemoteOpState
	Code           string
	Message        string
	PublicURL      string
	InstanceID     string
	CreatedAt      time.Time
	FinishedAt     time.Time
}

// SnapshotOutcome classifies an incoming Remote snapshot message (RM-030).
type SnapshotOutcome int

const (
	SnapshotStale SnapshotOutcome = iota
	SnapshotTaken
	SnapshotInvalid
)

// RemoteChannelHandle abstracts one open WebSocket Remote channel owned by
// transport/edge so modules/remote stays 100% transport-agnostic.
type RemoteChannelHandle interface {
	Send(msg protocol.RemoteMessage) error
	Revoke(reason string)
	Refuse(reason string)
	Replace()
	CloseGoingAway(reason string)
}

// RemoteCommandFinishedEvent is published on foundation.EventBus whenever a
// Remote command reaches done, failed, or unknown (RM-070).
type RemoteCommandFinishedEvent struct {
	Op RemoteOp
}

// RemotePairingService is the pairing, eligibility, and inventory contract.
type RemotePairingService interface {
	ServerPublicKey() ed25519.PublicKey
	DefaultAccess(ctx context.Context) (RemoteAccess, error)
	SetDefaultAccess(ctx context.Context, actorID string, v RemoteAccess) (prev RemoteAccess, revoked []*RemoteDevice, err error)
	Eligibility(ctx context.Context, principalID string) (RemoteEligibility, error)
	EligibilityOf(ctx context.Context, principalIDs ...string) (RemoteAccess, map[string]RemoteEligibility, error)
	SetAccountAccess(ctx context.Context, actorID, principalID string, v RemoteAccess) (prev RemoteAccess, now RemoteEligibility, revoked []*RemoteDevice, err error)

	StartPairing(ctx context.Context, principalID, deviceKeyID string, remoteKey ed25519.PublicKey, hostname string) (*RemotePairing, error)
	Pairing(ctx context.Context, principalID, deviceID string) (*RemoteDevice, error)
	Device(ctx context.Context, deviceID string) (*RemoteDevice, error)
	Devices(ctx context.Context, principalID string) ([]*RemoteDevice, error)
	ListDevices(ctx context.Context, f RemoteDeviceFilter) (*RemoteDevicePage, error)
	ConfirmPairing(ctx context.Context, principalID, deviceID, code string) (*RemoteDevice, error)
	RevokeDevice(ctx context.Context, principalID, deviceID, reason string) (*RemoteDevice, bool, error)
	DeleteDevice(ctx context.Context, actorID, deviceID string) (*RemoteDevice, error)
	RevokeAllOf(ctx context.Context, principalID, reason string) ([]*RemoteDevice, error)
	RevokeForDeviceKey(ctx context.Context, deviceKeyID string) ([]*RemoteDevice, error)
}

// RemoteAuthenticator verifies Remote channel handshakes and periodic checks (RM-020).
type RemoteAuthenticator interface {
	IssueRemoteChallenge(ctx context.Context, deviceID string) ([]byte, time.Duration, error)
	AuthenticateRemote(ctx context.Context, deviceID string, nonce []byte, sig string) (*RemoteDevice, error)
	ValidateRemote(ctx context.Context, deviceID string, pairingVersion int) error
	TouchRemote(ctx context.Context, deviceID string, at time.Time) error
}

// RemoteCommandPort coordinates live Remote channels, snapshots, and signed commands (RM-021..RM-082).
type RemoteCommandPort interface {
	Attach(deviceID, principalID string, pairingVersion int, handle RemoteChannelHandle) int64
	Detach(deviceID string, gen int64)
	ApplySnapshot(deviceID string, gen int64, msg protocol.RemoteMessage, valid bool) SnapshotOutcome
	ApplyResult(deviceID string, gen int64, msg protocol.RemoteMessage) (RemoteOp, bool)
	RevokeChannel(deviceID, reason string)
	RevokeConn(deviceID string, gen int64, reason string)
	RefuseConn(deviceID string, gen int64, refusal *RemoteRefusal)
	Shutdown()
	StartSweep(ctx context.Context)

	State(deviceID string) RemoteLiveState
	Command(ctx context.Context, cmd RemoteCommand) (*RemoteOp, error)
	Op(deviceID, opID string) (*RemoteOp, bool)
	Await(ctx context.Context, deviceID, opID string) (*RemoteOp, bool)
}
