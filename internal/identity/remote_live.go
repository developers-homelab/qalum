package identity

import (
	"errors"
	"time"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_live.go is the shape of what a node knows about its online Remote
// devices (RM-030..RM-043): which are connected, what they last reported, and
// the commands sent to them. It lives here, beside the pairing it belongs to,
// so the channel in internal/server and the console that reads it share one
// vocabulary without either importing the other.

// RemoteLiveState is one device as this node sees it right now.
type RemoteLiveState struct {
	// Online is whether the device's Remote channel is open on this node.
	Online bool
	// Synced is whether its latest snapshot was valid (RM-030). Operations
	// wait for it.
	Synced bool
	// Generation is the open channel's generation (RM-021).
	Generation int64
	// ConnectedAt is when the open channel was accepted.
	ConnectedAt time.Time
	// Connections is the last valid snapshot, whole. Empty unless Synced.
	Connections []protocol.RemoteConnection
	// ManageConnections is the device's switch for this server, as its last
	// valid snapshot reported it (RM-080). False unless Synced.
	ManageConnections bool
}

// RemoteOpState is where an operation stands (RM-043).
type RemoteOpState string

const (
	// RemoteOpPending: sent, no result yet.
	RemoteOpPending RemoteOpState = "pending"
	// RemoteOpDone: the device reported success.
	RemoteOpDone RemoteOpState = "done"
	// RemoteOpFailed: the device reported a refusal or a failure.
	RemoteOpFailed RemoteOpState = "failed"
	// RemoteOpUnknown: no result will come on the channel the command went
	// out on -- it closed, or the command outlived its expiry. The device's
	// next snapshot shows what actually happened.
	RemoteOpUnknown RemoteOpState = "unknown"
)

// Codes an operation carries when the server, not the device, ended it.
const (
	// RemoteOpCodeDisconnected: the channel closed before a result came.
	RemoteOpCodeDisconnected = "disconnected"
	// RemoteOpCodeTimeout: the command expired with no result.
	RemoteOpCodeTimeout = "timeout"
	// RemoteOpCodeSendFailed: the command could not be written to the
	// channel; whether any of it arrived is not known.
	RemoteOpCodeSendFailed = "send_failed"
)

// RemoteCommand is one operation the console asks for (RM-040).
type RemoteCommand struct {
	DeviceID string
	// OwnerID is the device's owner and OperatorID who asked. In v1 they are
	// always the same person (RM-061); both are kept because the audit trail
	// records them apart (RM-070).
	OwnerID    string
	OperatorID string
	// OpID is the browser's id for the click: the same one twice is one
	// command (RM-043).
	OpID string
	// Action is one of protocol.RemoteOpen, RemoteClose, RemoteCreate,
	// RemoteUpdate and RemoteDelete.
	Action string
	// ConnectionID is empty for a create: the device names the connection
	// it adds.
	ConnectionID string
	// ConfigVersion must equal the snapshot's version for an open, an update
	// and a delete (RM-061, RM-081).
	ConfigVersion string
	// InstanceID must equal the running instance for a close (RM-041).
	InstanceID string
	// Settings is what a create or an update saves (RM-082).
	Settings *protocol.RemoteSettings
}

// RemoteOp is an operation and what came of it.
type RemoteOp struct {
	OpID         string
	DeviceID     string
	ConnectionID string
	// ConnectionName is the connection a create, update or delete is for, as
	// the console named it, for the audit record; empty for open and close.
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

// Errors a node answers a command with before anything is sent.
var (
	// ErrRemoteOffline: the device has no Remote channel open on this node.
	ErrRemoteOffline = errors.New("identity: the device is not online on this node")
	// ErrRemoteNotSynced: the device is online but has not sent a valid
	// snapshot on this channel yet (RM-030).
	ErrRemoteNotSynced = errors.New("identity: the device has not reported a valid connection list")
	// ErrRemoteConnectionChanged: the connection is not in the snapshot, or
	// its version or instance is not the one the console showed (RM-061).
	ErrRemoteConnectionChanged = errors.New("identity: the connection has changed; refresh")
	// ErrRemoteBusy: the device already has as many commands waiting as it
	// may (RM-023).
	ErrRemoteBusy = errors.New("identity: the device has too many commands waiting")
	// ErrRemoteOpConflict: the op id was already used for a different
	// operation on this device.
	ErrRemoteOpConflict = errors.New("identity: that op_id was used for a different operation")
	// ErrRemoteManageDisabled: the device's last snapshot says its owner has
	// not let this server change its connections (RM-080).
	ErrRemoteManageDisabled = errors.New("identity: the device does not let this server change its connections")
	// ErrRemoteConnectionExists: a create names a connection the device's
	// snapshot already lists (RM-081).
	ErrRemoteConnectionExists = errors.New("identity: the device already has a connection of that name")
	// ErrRemoteNotEditable: an update or delete names a connection of a local
	// config, which no console changes (RM-080).
	ErrRemoteNotEditable = errors.New("identity: only connections of the user config can be changed remotely")
)
