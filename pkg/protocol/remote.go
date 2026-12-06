package protocol

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// remote.go is the Remote channel's wire (DESIGN.qalum-remote.md): the
// messages a paired device and the server exchange, and the bytes each side
// signs. Both binaries use it, so it lives here for the reason the tunnel
// frames do (CD-070).

// Remote channel paths and headers (RM-020).
const (
	RemoteChallengePath = "/v1/remote/challenge"
	RemoteConnectPath   = "/v1/remote/connect"

	// HeaderRemoteDevice names the paired device opening the Remote channel.
	// The challenge and signature ride in HeaderChallenge and HeaderSignature.
	HeaderRemoteDevice = "Qalum-Remote-Device"
)

// Limits and timings (RM-022, RM-023, RM-030, RM-040, RM-043, RM-044).
const (
	RemoteMaxMessageBytes = 1 << 20
	RemoteMaxConnections  = 256
	RemotePingInterval    = 20 * time.Second
	RemoteIdleTimeout     = 60 * time.Second
	RemoteCommandTTL      = 30 * time.Second
	RemoteLeaseTTL        = 60 * time.Second
	RemoteOpMemory        = 10 * time.Minute
	RemoteMaxPendingOps   = 16

	// RemoteCloseReplaced is the close code of a Remote channel that a newer
	// one from the same device took over (RM-021).
	RemoteCloseReplaced = 4001
	// RemoteCloseRevoked is the close code after a revoke message (RM-002).
	RemoteCloseRevoked = 4003
	// RemoteCloseNotAllowed closes a channel whose account no longer holds
	// remote:enable (RM-002). The pairing stands: the device keeps it and
	// reconnects, and is refused until the permission is back.
	RemoteCloseNotAllowed = 4004
)

// Remote message types.
const (
	RemoteHello    = "hello"
	RemoteSnapshot = "snapshot"
	RemoteCmd      = "cmd"
	RemoteResult   = "result"
	RemoteRevoke   = "revoke"
)

// Remote command actions (RM-040). Create, update and delete change a
// connection of the user config, and only one: the device's switch for the
// server (manage_connections) must be on (RM-080).
const (
	RemoteOpen   = "open"
	RemoteClose  = "close"
	RemoteCreate = "create"
	RemoteUpdate = "update"
	RemoteDelete = "delete"
)

// RemoteChangesConfig reports whether action changes a connection's config
// rather than opening or closing its tunnel.
func RemoteChangesConfig(action string) bool {
	return action == RemoteCreate || action == RemoteUpdate || action == RemoteDelete
}

// IsRemoteAction reports whether action is one a Remote command may carry.
// Every one of them acts on a single connection; none touches the device's
// servers or which one is current (RM-080). Both the server and the daemon
// refuse anything else.
func IsRemoteAction(action string) bool {
	return action == RemoteOpen || action == RemoteClose || RemoteChangesConfig(action)
}

// Connection states and origins in a snapshot (RM-031).
const (
	RemoteStateClosed   = "closed"
	RemoteStateStarting = "starting"
	RemoteStateRunning  = "running"

	RemoteOriginLocal  = "local"
	RemoteOriginRemote = "remote"

	RemoteScopeGlobal = "global"
	RemoteScopeLocal  = "local"
)

// Result codes a device reports when it refuses or fails a command (RM-041).
const (
	RemoteErrBadSignature      = "bad_signature"
	RemoteErrWrongDevice       = "wrong_device"
	RemoteErrExpired           = "expired"
	RemoteErrDuplicate         = "duplicate"
	RemoteErrRemoteOff         = "remote_off"
	RemoteErrNotAllowed        = "not_allowed"
	RemoteErrConnectionChanged = "connection_changed"
	RemoteErrTargetChanged     = "target_changed"
	RemoteErrForbiddenTarget   = "forbidden_target"
	RemoteErrInstanceMismatch  = "instance_mismatch"
	RemoteErrAlreadyRunning    = "already_running"
	// RemoteErrLocalPortNotListening: nothing accepts connections on the
	// connection's target, so an open would publish an address that answers
	// 502 to everything. The daemon API's refusal has the same name.
	RemoteErrLocalPortNotListening = "local_port_not_listening"
	RemoteErrFailed                = "failed"

	// Refusals of create, update and delete (RM-081).
	//
	// RemoteErrManageDisabled: the device's switch for this server
	// (manage_connections) is off.
	RemoteErrManageDisabled = "manage_disabled"
	// RemoteErrConnectionExists: create with a name the user config already
	// has -- excluded from this server's Remote, or with an automatic port,
	// and so not in the snapshot, included.
	RemoteErrConnectionExists = "connection_exists"
	// RemoteErrInvalid: settings the CLI's `config connection add` would
	// refuse too. message says which.
	RemoteErrInvalid = "invalid"
	// RemoteErrNotLoopback: a service host that is not this machine's
	// loopback. A console may point a connection only at the device itself.
	RemoteErrNotLoopback = "not_loopback"
)

// RemoteMessage is one Remote channel message. T says which fields mean
// anything; the rest are empty.
type RemoteMessage struct {
	T string `json:"t"`

	// hello
	DeviceID       string `json:"device_id,omitempty"`
	PairingVersion int    `json:"pairing_version,omitempty"`
	Generation     int64  `json:"generation,omitempty"`
	ServerTime     string `json:"server_time,omitempty"`

	// snapshot
	Seq         int64              `json:"seq,omitempty"`
	Connections []RemoteConnection `json:"connections,omitempty"`
	// ManageConnections says this server's console may create, update and
	// delete connections of the user config on the device (RM-080).
	ManageConnections bool `json:"manage_connections,omitempty"`

	// cmd (with DeviceID and PairingVersion above)
	OpID          string `json:"op_id,omitempty"`
	Action        string `json:"action,omitempty"`
	ConnectionID  string `json:"connection_id,omitempty"`
	ConfigVersion string `json:"config_version,omitempty"`
	InstanceID    string `json:"instance_id,omitempty"`
	ExpiresAt     string `json:"expires_at,omitempty"`
	// Settings is what create and update save; nil for every other action.
	Settings *RemoteSettings `json:"settings,omitempty"`
	Sig      string          `json:"sig,omitempty"`

	// result (with OpID and InstanceID above)
	OK        bool   `json:"ok,omitempty"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
	PublicURL string `json:"public_url,omitempty"`

	// revoke
	Reason string `json:"reason,omitempty"`
}

// RemoteConnection is one entry of a snapshot (RM-031).
type RemoteConnection struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Scope      string `json:"scope"`
	Dir        string `json:"dir,omitempty"`
	Version    string `json:"version"`
	Target     string `json:"target"`
	Prefix     string `json:"prefix,omitempty"`
	State      string `json:"state"`
	Origin     string `json:"origin,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	PublicURL  string `json:"public_url,omitempty"`
	// Settings is a connection of the user config as it is saved, for the
	// console's edit form (RM-082). Nil for a local config's connection: a
	// console never changes one.
	Settings *RemoteSettings `json:"settings,omitempty"`
}

// RemoteSettings is a connection of the user config as a console may write it
// (RM-082): the fields of the daemon API's ConnectionRequest, under the same
// names. Every field is always sent, so a form filled from a snapshot and
// sent back unchanged saves what was there.
type RemoteSettings struct {
	Name              string `json:"name"`
	App               string `json:"app"`
	ServiceHost       string `json:"service_host"`
	ServicePort       int    `json:"service_port"`
	ServiceProtocol   string `json:"service_protocol"`
	ServiceSNI        string `json:"service_sni"`
	ServiceTLSVerify  bool   `json:"service_tls_verify"`
	Detach            bool   `json:"detach"`
	Inspect           bool   `json:"inspect"`
	InspectMaxEntries int    `json:"inspect_max_entries"`
	InspectMaxMB      int    `json:"inspect_max_mb"`
	Restart           string `json:"restart"`
}

// Field bounds a server enforces on a snapshot entry (RM-030).
const (
	RemoteMaxIDLen    = 64
	RemoteMaxNameLen  = 128
	RemoteMaxFieldLen = 512
)

// ErrRemoteSettings is settings past the protocol's bounds.
var ErrRemoteSettings = errors.New("protocol: invalid remote connection settings")

// ValidateRemoteSettings checks the bounds every message carrying settings
// keeps: a name, and no field longer than the protocol allows. Whether the
// settings make a connection is the device's to judge (RM-081).
func ValidateRemoteSettings(s RemoteSettings) error {
	switch {
	case s.Name == "" || len(s.Name) > RemoteMaxNameLen, len(s.App) > RemoteMaxNameLen,
		len(s.ServiceHost) > RemoteMaxFieldLen, len(s.ServiceProtocol) > RemoteMaxIDLen,
		len(s.ServiceSNI) > RemoteMaxFieldLen, len(s.Restart) > RemoteMaxIDLen:
		return ErrRemoteSettings
	}
	return nil
}

// ErrRemoteSnapshot is a snapshot that cannot be taken as a whole list.
var ErrRemoteSnapshot = errors.New("protocol: invalid remote snapshot")

// ValidateRemoteSnapshot checks a snapshot's entries as RM-030 requires: within
// the count, every field within bounds, ids present and unique, and the
// enumerations known. A snapshot that fails is not partly applied.
func ValidateRemoteSnapshot(conns []RemoteConnection) error {
	if len(conns) > RemoteMaxConnections {
		return ErrRemoteSnapshot
	}
	seen := make(map[string]bool, len(conns))
	for _, c := range conns {
		switch {
		case c.ID == "" || len(c.ID) > RemoteMaxIDLen || seen[c.ID]:
			return ErrRemoteSnapshot
		case c.Name == "" || len(c.Name) > RemoteMaxNameLen:
			return ErrRemoteSnapshot
		case c.Scope != RemoteScopeGlobal && c.Scope != RemoteScopeLocal:
			return ErrRemoteSnapshot
		case c.State != RemoteStateClosed && c.State != RemoteStateStarting && c.State != RemoteStateRunning:
			return ErrRemoteSnapshot
		case c.Origin != "" && c.Origin != RemoteOriginLocal && c.Origin != RemoteOriginRemote:
			return ErrRemoteSnapshot
		case c.Version == "" || len(c.Version) > RemoteMaxIDLen, len(c.Dir) > RemoteMaxFieldLen,
			len(c.Target) > RemoteMaxFieldLen, len(c.Prefix) > RemoteMaxNameLen,
			len(c.InstanceID) > RemoteMaxIDLen, len(c.PublicURL) > RemoteMaxFieldLen:
			return ErrRemoteSnapshot
		case c.Settings != nil && (c.Scope != RemoteScopeGlobal || c.Settings.Name != c.Name ||
			ValidateRemoteSettings(*c.Settings) != nil):
			return ErrRemoteSnapshot
		}
		seen[c.ID] = true
	}
	return nil
}

// The domain separators of the two things the Remote channel signs.
const (
	remoteChallengeDomain = "qalum-remote-challenge-v1"
	remoteCommandDomain   = "qalum-remote-command-v1"
)

// RemoteChallengeMessage is what a device's Remote key signs to open the
// Remote channel (RM-020): bound to this exchange, the server meant and the
// device.
func RemoteChallengeMessage(audience, deviceID string, nonce []byte) []byte {
	return signedMessage(remoteChallengeDomain, nonce, audience, deviceID)
}

// CommandMessage is what the server key signs for one command (RM-040): every
// field the device acts on, so none can be changed on the way. The audience
// binds it to the server the device paired with. A command carrying settings
// (create, update) signs their JSON encoding too; one without signs exactly
// what an open or close always has.
func CommandMessage(audience string, m RemoteMessage) []byte {
	fields := []string{audience,
		m.OpID, m.Action, m.DeviceID, strconv.Itoa(m.PairingVersion),
		m.ConnectionID, m.ConfigVersion, m.InstanceID, m.ExpiresAt}
	if m.Settings != nil {
		// A struct of strings, ints and bools always encodes, in field order.
		b, _ := json.Marshal(m.Settings)
		fields = append(fields, string(b))
	}
	return signedMessage(remoteCommandDomain, nil, fields...)
}

// SignCommand fills in m.Sig.
func SignCommand(key ed25519.PrivateKey, audience string, m *RemoteMessage) {
	m.Sig = encodeRaw(ed25519.Sign(key, CommandMessage(audience, *m)))
}

// SignRemoteChallenge signs a Remote channel challenge with the device's
// Remote key and returns the signature, base64url without padding.
func SignRemoteChallenge(key ed25519.PrivateKey, audience, deviceID string, nonce []byte) string {
	return encodeRaw(ed25519.Sign(key, RemoteChallengeMessage(audience, deviceID, nonce)))
}

// VerifyRemoteChallenge checks a signature made by SignRemoteChallenge.
func VerifyRemoteChallenge(pub ed25519.PublicKey, audience, deviceID string, nonce []byte, sig string) bool {
	raw, err := decodeRaw(sig)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	return ed25519.Verify(pub, RemoteChallengeMessage(audience, deviceID, nonce), raw)
}

// EncodeKey and DecodeKey carry a public key or a nonce as base64url without
// padding, the form every Remote field and header uses.
func EncodeKey(b []byte) string { return encodeRaw(b) }

// DecodeKey is the inverse of EncodeKey.
func DecodeKey(s string) ([]byte, error) { return decodeRaw(s) }

func encodeRaw(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func decodeRaw(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

// VerifyCommand reports whether m carries the server's signature.
func VerifyCommand(pub ed25519.PublicKey, audience string, m RemoteMessage) bool {
	sig, err := decodeRaw(m.Sig)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	return ed25519.Verify(pub, CommandMessage(audience, m), sig)
}
