package identity

import "github.com/developers-homelab/qalum/pkg/protocol"

// CloseReason names why a Control Channel is being closed. ReasonRevoked is
// distinguishable from transport failure so the client stops retrying a
// credential that will never work again (ID-035, CLI-003, CD-021).
//
// The values come from pkg/protocol, the one package both binaries import, so
// the string the server sends and the string the client classifies cannot
// drift apart.
type CloseReason string

const (
	// CloseReasonRevoked means the credential was revoked or the principal
	// suspended. The client MUST treat this as terminal (failed, not reconnect).
	CloseReasonRevoked CloseReason = protocol.CloseReasonRevoked
	// CloseReasonShutdown means the server is gracefully draining (SC-005).
	CloseReasonShutdown CloseReason = protocol.CloseReasonShutdown
	// CloseReasonError covers an unexpected transport fault.
	CloseReasonError CloseReason = protocol.CloseReasonError
	// CloseReasonClosedByOwner means a human closed this tunnel from the
	// console (CN-054). Terminal for the client, and deliberately not
	// "revoked": the credential is still valid and will work on the next
	// connect.
	CloseReasonClosedByOwner CloseReason = protocol.CloseReasonClosedByOwner
)

// Channel is a live Control Channel authenticated by exactly one credential.
type Channel interface {
	// CredentialID returns the credential id that authenticated the channel.
	CredentialID() string
	// Close terminates the channel with a reason the client can interpret.
	Close(reason CloseReason)
}

// ChannelMap tracks live Control Channels by credential id so revocation can
// close them immediately (ID-034). Implementations MUST make Register and
// CloseByCredential safe to call concurrently.
type ChannelMap interface {
	Register(c Channel)
	Unregister(credentialID string, channel Channel)
	CloseByCredential(credentialID string, reason CloseReason)
	CloseAll(reason CloseReason)
}
