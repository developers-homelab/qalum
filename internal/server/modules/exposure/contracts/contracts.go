package contracts

import (
	"context"
	"errors"
	"time"
)

// Domain & application errors returned by modules/exposure.
var (
	// ErrPrefixUnavailable is a uniform refusal — HM-013 forbids distinguishing
	// taken, reserved, and policy-refused prefixes.
	ErrPrefixUnavailable = errors.New("prefix not available")
	// ErrTooManyTunnels is the LIM-001 refusal when a principal reaches its
	// concurrent tunnel prefix budget.
	ErrTooManyTunnels = errors.New("prefix budget exhausted for this identity")
	// ErrTunnelNotFound indicates no live tunnel exists with the requested session ID.
	ErrTunnelNotFound = errors.New("exposure: live tunnel not found")
	// ErrForbidden indicates the actor lacks permission to close the target tunnel.
	ErrForbidden = errors.New("exposure: forbidden")
)

// PrefixMode selects HM-010's prefix allocation behavior.
type PrefixMode int

const (
	PrefixEphemeral PrefixMode = iota
	PrefixClaimed
)

// String returns the canonical wire/audit spelling ("ephemeral" or "claimed").
func (m PrefixMode) String() string {
	if m == PrefixClaimed {
		return "claimed"
	}
	return "ephemeral"
}

// Domain represents one configured or dynamic tunnel domain.
type Domain struct {
	ID             string
	Host           string
	Default        bool
	ReservedLabels []string
}

// MatchKind classifies an incoming HTTP request authority.
type MatchKind int

const (
	MatchNone MatchKind = iota
	MatchControl
	MatchTunnel
	MatchCustom
)

// HostMatch is the result of resolving a request authority (HM-001..HM-008).
type HostMatch struct {
	Kind     MatchKind
	Domain   *Domain
	Prefix   string
	Wildcard bool
}

// AllocationResult reports the outcome of a prefix allocation request (HM-009).
type AllocationResult struct {
	Requested    string
	Allocated    string
	Mode         PrefixMode
	Reason       string
	Reclaimed    bool
	NoSubstitute bool
}

// ChannelHandle abstracts a live Control Channel owned by transport/edge so
// modules/exposure stays 100% transport-agnostic and zero-SQL.
type ChannelHandle interface {
	CredentialID() string
	Close(reason string)
}

// CounterSource reads atomic byte/request counters from a live wire loop without
// taking wire-loop locks.
type CounterSource interface {
	Counters() (bytesIn, bytesOut, requests int64)
}

// LiveTunnel is a point-in-time snapshot of one live tunnel served by this node (CN-050).
type LiveTunnel struct {
	SessionID            string    `json:"session_id"`
	PrincipalID          string    `json:"principal_id"`
	CredentialID         string    `json:"credential_id"`
	CredentialLabel      string    `json:"credential_label"`
	Prefix               string    `json:"prefix"`
	PublicHost           string    `json:"public_host"`
	ClientAddress        string    `json:"client_address"`
	ClientAddressTrusted bool      `json:"client_address_trusted"`
	StartedAt            time.Time `json:"started_at"`
	BytesIn              int64     `json:"bytes_in"`
	BytesOut             int64     `json:"bytes_out"`
	Requests             int64     `json:"requests"`
	CloseReason          string    `json:"-"`
	PrefixReleased       bool      `json:"-"`
}

// OpenTunnelRequest registers a new (or grace-reclaimed) live tunnel.
type OpenTunnelRequest struct {
	PrincipalID          string
	PrincipalLabel       string
	CredentialID         string
	CredentialLabel      string
	RequestedPrefix      string
	Mode                 PrefixMode
	AcceptRandomFallback bool
	ClientAddress        string
	ClientAddressTrusted bool
	Counters             CounterSource
	Channel              ChannelHandle
}

// OpenTunnelResult returns the allocated prefix, public host, and session ID.
type OpenTunnelResult struct {
	SessionID  string
	PublicHost string
	Allocation AllocationResult
}

// CloseTunnelRequest ends a live tunnel and transitions its prefix according to
// grace/noGrace rules.
type CloseTunnelRequest struct {
	SessionID      string
	PrincipalID    string
	CredentialID   string
	Prefix         string
	FallbackReason string
	BytesIn        int64
	BytesOut       int64
	Requests       int64
}

// Domain events published on foundation.EventBus for telemetry and audit.
type (
	TunnelOpenedEvent struct {
		SessionID            string
		PrincipalID          string
		PrincipalLabel       string
		CredentialID         string
		RequestedPrefix      string
		AllocatedPrefix      string
		PublicHost           string
		Mode                 PrefixMode
		Reclaimed            bool
		ClientAddress        string
		ClientAddressTrusted bool
		StartedAt            time.Time
	}

	TunnelClosedEvent struct {
		SessionID    string
		PrincipalID  string
		CredentialID string
		Prefix       string
		Reason       string
		GracePeriod  time.Duration
		BytesIn      int64
		BytesOut     int64
		Requests     int64
		EndedAt      time.Time
	}
)

// ExposurePort is the write/command contract of modules/exposure.
type ExposurePort interface {
	// Channel tracking (covers pre-registration and active channels for ID-034).
	TrackChannel(principalID string, ch ChannelHandle)
	UntrackChannel(principalID string, ch ChannelHandle)

	// Tunnel lifecycle.
	OpenTunnel(ctx context.Context, req OpenTunnelRequest) (OpenTunnelResult, error)
	CloseTunnel(ctx context.Context, req CloseTunnelRequest) (effectiveReason string)

	// Administrative / owner forced disconnects (CN-053..CN-055).
	ForceDisconnect(ctx context.Context, actorID, sessionID string) (LiveTunnel, error)
	ForceDisconnectByCredential(ctx context.Context, credentialID, reason, closeWireReason string) int
	ForceDisconnectByPrincipal(ctx context.Context, principalID, reason, closeWireReason string) int
	CloseAllChannels(reason string)

	// Runtime policy & domain updates (also triggered via SettingsChangedEvent).
	ReloadDomains(ctx context.Context) error
	ReplaceDomains(domains []Domain)
	SetGracePeriod(d time.Duration)
	SetRandomFallback(on bool)
	SetMaxPerPrincipal(n int)
	CleanupExpired(now time.Time)
	StartCleanup(ctx context.Context, every time.Duration)
}

// LiveTunnelQueryPort is the read-only query contract of modules/exposure.
type LiveTunnelQueryPort interface {
	ResolveHost(authority string) HostMatch
	DefaultTunnelHost() string
	GracePeriod() time.Duration
	Serveable(prefix string) (live bool, exists bool)
	ClosingReason(sessionID string) string

	List() []LiveTunnel
	ByPrincipal(principalID string) []LiveTunnel
	Get(sessionID string) (LiveTunnel, bool)
	Count() int
	CountByPrincipal(principalID string) int
	HasChannelFor(credentialID string) bool
	Watch() (<-chan string, func())
}
