package contracts

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"
)

// Domain & application sentinel errors mapped by edge/console transports.
var (
	ErrInvalid                  = errors.New("access: invalid input")
	ErrNotFound                 = errors.New("access: not found")
	ErrConflict                 = errors.New("access: conflict")
	ErrUnauthorized             = errors.New("access: unauthorized")
	ErrForbidden                = errors.New("access: forbidden")
	ErrAccountPending           = errors.New("access: account pending approval")
	ErrAccountSuspended         = errors.New("access: account suspended")
	ErrCredentialRevoked        = errors.New("access: credential revoked")
	ErrChallengeReplay          = errors.New("access: challenge unknown or already used")
	ErrBuiltinRole              = errors.New("access: built-in role cannot be changed or deleted")
	ErrLastAdmin                = errors.New("access: change would leave no active administrator")
	ErrOIDCReadOnly             = errors.New("access: oidc provider is defined by server configuration")
	ErrOIDCLockout              = errors.New("access: change would leave no way to sign in")
	ErrOIDCGroupDenied          = errors.New("access: account does not belong to an allowed group")
	ErrOIDCRegistrationDisabled = errors.New("access: new account registration is disabled")
	ErrLocalAccountsDisabled    = errors.New("access: local accounts are disabled")
	ErrSettingUnknown           = errors.New("access: unknown setting")
	ErrSettingReadOnly          = errors.New("access: setting cannot be changed at run time")
	ErrSettingLocked            = errors.New("access: setting is locked by deployment configuration")
	ErrSettingManagedByFeature  = errors.New("access: setting is managed by its own feature endpoint")
	ErrInvalidConfirmCode       = errors.New("access: invalid confirmation code")
	ErrThrottled                = errors.New("access: too many login attempts")
	ErrUnavailable              = errors.New("access: backing service unavailable")
)

// SettingWriteError wraps an error with the specific setting key that failed.
type SettingWriteError struct {
	Setting string
	Err     error
}

func (e *SettingWriteError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("setting %s failed", e.Setting)
	}
	return e.Err.Error()
}

func (e *SettingWriteError) Unwrap() error { return e.Err }

// SettingBatchScalar represents one scalar setting write (Value == nil means reset).
type SettingBatchScalar struct {
	Name  string
	Value *string
}

// SettingBatchDomain represents one domain mutation inside an atomic settings batch.
type SettingBatchDomain struct {
	Index          int
	Delete         bool
	ID             *string
	Host           *string
	Default        *bool
	ReservedLabels *[]string
}

// SettingsBatchRequest groups scalar and domain changes applied in a single UOW.
type SettingsBatchRequest struct {
	Scalars []SettingBatchScalar
	Domains []SettingBatchDomain
}

// InvalidConfirmCodeError wraps ErrInvalidConfirmCode with remaining attempts.
type InvalidConfirmCodeError struct {
	AttemptsLeft int
}

func (e *InvalidConfirmCodeError) Error() string {
	return fmt.Sprintf("%s (attempts_left=%d)", ErrInvalidConfirmCode.Error(), e.AttemptsLeft)
}

func (e *InvalidConfirmCodeError) Unwrap() error { return ErrInvalidConfirmCode }

// ThrottledError wraps ErrThrottled with the backoff retry duration.
type ThrottledError struct {
	RetryAfter time.Duration
	Dimension  string
}

func (e *ThrottledError) Error() string {
	return fmt.Sprintf("%s (retry_after=%s)", ErrThrottled.Error(), e.RetryAfter)
}

func (e *ThrottledError) Unwrap() error { return ErrThrottled }

// AccountStatus represents Qalum's external account lifecycle status contract.
type AccountStatus string

const (
	StatusActive          AccountStatus = "active"
	StatusPendingApproval AccountStatus = "pending_approval"
	StatusSuspended       AccountStatus = "suspended"
	StatusRejected        AccountStatus = "rejected"
)

// Role grant source values persisted in qalum_role_grant_sources.
const (
	GrantSourceManual = "manual"
	GrantSourceClaim  = "claim"
	GrantSourceSeed   = "seed"
)

// OIDC provider source values.
const (
	OIDCSourceConfig = "config"
	OIDCSourceUI     = "ui"
)

// Domain events published on foundation.EventBus for downstream modules.
type (
	PrincipalSuspendedEvent struct {
		PrincipalID string
	}
	PrincipalDeletedEvent struct {
		PrincipalID string
	}
	KeyRevokedEvent struct {
		PrincipalID string
		KeyID       string
		Kind        string // "device_key" or "api_key"
		Reason      string
	}
	SessionRevokedEvent struct {
		PrincipalID string
		SessionID   string
	}
	SettingsChangedEvent struct {
		Key      string
		Scope    string
		TargetID string
	}
)

// Account is Qalum's canonical view of a user principal.
type Account struct {
	ID            string        `json:"id"`
	Username      string        `json:"username"`
	Email         string        `json:"email,omitempty"`
	EmailVerified bool          `json:"email_verified,omitempty"`
	DisplayName   string        `json:"display_name"`
	Status        AccountStatus `json:"status"`
	HasPassword   bool          `json:"has_password"`
	Roles         []string      `json:"roles,omitempty"`
	Permissions   []string      `json:"permissions,omitempty"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
}

// AuthTokens bundles freshly issued console session and JWT tokens.
type AuthTokens struct {
	Account      Account   `json:"account"`
	SessionID    string    `json:"session_id"`
	SessionToken string    `json:"session_token"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// SessionInfo describes one active or revoked browser session.
type SessionInfo struct {
	ID         string    `json:"id"`
	AccountID  string    `json:"account_id"`
	ClientIP   string    `json:"client_ip,omitempty"`
	UserAgent  string    `json:"user_agent,omitempty"`
	Revoked    bool      `json:"revoked"`
	ExpiresAt  time.Time `json:"expires_at"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// Role describes a built-in static or custom RBAC role.
type Role struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Builtin     bool      `json:"builtin"`
	HolderCount int       `json:"holder_count"`
	Version     int64     `json:"version,omitempty"`
	CreatedAt   time.Time `json:"created_at,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
}

// GrantedBy records which provider/key granted a permission.
type GrantedBy struct {
	Provider    string `json:"provider"`
	ProviderKey string `json:"key"`
}

// GrantInfo describes one permission's effective grant state for a role or user.
type GrantInfo struct {
	Permission string      `json:"name"`
	Group      string      `json:"group"`
	Scope      string      `json:"scope"`
	Parent     string      `json:"parent,omitempty"`
	Granted    bool        `json:"granted"`
	GrantedBy  []GrantedBy `json:"granted_by"`
	Editable   bool        `json:"editable"`
}

// GrantChange requests granting or revoking a permission.
type GrantChange struct {
	Permission string `json:"name"`
	Granted    bool   `json:"granted"`
}

// DeviceKey describes an enrolled Ed25519 device key.
type DeviceKey struct {
	ID                    string     `json:"id"`
	PrincipalID           string     `json:"principal_id"`
	Hostname              string     `json:"hostname"`
	Label                 string     `json:"label"`
	Fingerprint           string     `json:"fingerprint"`
	RegisteredFrom        string     `json:"registered_from,omitempty"`
	RegisteredFromTrusted bool       `json:"registered_from_trusted,omitempty"`
	Revoked               bool       `json:"revoked"`
	RevokedAt             *time.Time `json:"revoked_at,omitempty"`
	RevokeReason          string     `json:"revoke_reason,omitempty"`
	LastUsedAt            *time.Time `json:"last_used_at,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
}

// DeviceEnrollment describes an out-of-band device key registration.
type DeviceEnrollment struct {
	Handle                string    `json:"handle"`
	Fingerprint           string    `json:"fingerprint"`
	Hostname              string    `json:"hostname"`
	Label                 string    `json:"label"`
	RegisteredFrom        string    `json:"registered_from,omitempty"`
	RegisteredFromTrusted bool      `json:"registered_from_trusted,omitempty"`
	LoginURL              string    `json:"login_url,omitempty"`
	Status                string    `json:"status"`
	KeyID                 string    `json:"key_id,omitempty"`
	ApprovedOwnerID       string    `json:"-"`
	PollIntervalSeconds   int       `json:"poll_interval_seconds"`
	ExpiresInSeconds      int       `json:"expires_in_seconds"`
	ExpiresAt             time.Time `json:"expires_at"`
	CreatedAt             time.Time `json:"created_at"`
}

// DeviceApprovalResult reports the outcome of approving an out-of-band enrollment.
type DeviceApprovalResult struct {
	Handle      string     `json:"handle"`
	Status      string     `json:"status"`
	Key         *DeviceKey `json:"key,omitempty"`
	ConfirmCode string     `json:"confirm_code,omitempty"`
	ExpiresAt   time.Time  `json:"expires_at"`
}

// DeviceConfirmResult reports successful confirmation of a pending device key.
type DeviceConfirmResult struct {
	Status string    `json:"status"`
	KeyID  string    `json:"key_id"`
	Key    DeviceKey `json:"key"`
}

// DeviceChallenge carries a single-use 32-byte server challenge.
type DeviceChallenge struct {
	Challenge        string    `json:"challenge"`
	ExpiresInSeconds int       `json:"expires_in_seconds"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// APIKey describes a non-secret API key record.
type APIKey struct {
	ID           string     `json:"id"`
	PrincipalID  string     `json:"principal_id"`
	Name         string     `json:"name"`
	Prefix       string     `json:"prefix"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	Revoked      bool       `json:"revoked"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	RevokeReason string     `json:"revoke_reason,omitempty"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// IssuedAPIKey bundles the metadata and one-time plaintext secret.
type IssuedAPIKey struct {
	Key    APIKey `json:"key"`
	Secret string `json:"secret"`
}

// OIDCProviderView is the console/admin projection of a config or UI OIDC provider.
type OIDCProviderView struct {
	ID                 string            `json:"id"`
	DisplayName        string            `json:"display_name"`
	Issuer             string            `json:"issuer"`
	ClientID           string            `json:"client_id"`
	HasSecret          bool              `json:"has_secret"`
	Source             string            `json:"source"`
	Editable           bool              `json:"editable"`
	Enabled            bool              `json:"enabled"`
	Scopes             []string          `json:"scopes"`
	Labels             map[string]string `json:"labels,omitempty"`
	GroupsClaim        string            `json:"groups_claim"`
	AllowedGroups      []string          `json:"allowed_groups"`
	AdminGroups        []string          `json:"admin_groups"`
	Registration       string            `json:"registration"`
	CAPEM              string            `json:"ca_pem,omitempty"`
	InsecureSkipVerify bool              `json:"insecure_skip_verify"`
	Active             bool              `json:"active"`
	InactiveReason     string            `json:"inactive_reason,omitempty"`
	CreatedAt          *time.Time        `json:"created_at,omitempty"`
	UpdatedAt          *time.Time        `json:"updated_at,omitempty"`
}

// OIDCProviderInput creates or updates a UI-managed OIDC provider.
type OIDCProviderInput struct {
	ID                 string            `json:"id"`
	DisplayName        string            `json:"display_name"`
	Issuer             string            `json:"issuer"`
	ClientID           string            `json:"client_id"`
	ClientSecret       string            `json:"client_secret"`
	Enabled            *bool             `json:"enabled"`
	Scopes             []string          `json:"scopes"`
	Labels             map[string]string `json:"labels,omitempty"`
	GroupsClaim        string            `json:"groups_claim"`
	AllowedGroups      []string          `json:"allowed_groups"`
	AdminGroups        []string          `json:"admin_groups"`
	Registration       string            `json:"registration"`
	CAPEM              string            `json:"ca_pem"`
	CAPEMSet           bool              `json:"-"`
	InsecureSkipVerify bool              `json:"insecure_skip_verify"`
}

// OIDCStartResult holds the redirect URL and CSRF state token.
type OIDCStartResult struct {
	AuthURL string `json:"auth_url"`
	State   string `json:"state"`
}

// OIDCCallbackResult reports the result of an OIDC callback.
type OIDCCallbackResult struct {
	Status        string      `json:"status"` // "authenticated" or "unbound"
	Tokens        *AuthTokens `json:"tokens,omitempty"`
	LinkTicket    string      `json:"link_ticket,omitempty"`
	ProviderID    string      `json:"provider_id,omitempty"`
	Email         string      `json:"email,omitempty"`
	EmailVerified bool        `json:"email_verified"`
	DisplayName   string      `json:"display_name,omitempty"`
	Groups        []string    `json:"groups,omitempty"`
	Registration  string      `json:"registration,omitempty"`
}

// OIDCLinkInfo describes one external IdP link bound to an account.
type OIDCLinkInfo struct {
	ProviderID      string    `json:"provider_id"`
	Issuer          string    `json:"issuer,omitempty"`
	ExternalSubject string    `json:"external_subject"`
	Email           string    `json:"email,omitempty"`
	EmailVerified   bool      `json:"email_verified,omitempty"`
	LinkedAt        time.Time `json:"linked_at"`
}

// OIDCLinkTicketPreview is a read-only preview of an unconsumed link ticket.
type OIDCLinkTicketPreview struct {
	ProviderID    string    `json:"provider_id"`
	Issuer        string    `json:"issuer,omitempty"`
	Subject       string    `json:"subject,omitempty"`
	Email         string    `json:"email,omitempty"`
	EmailVerified bool      `json:"email_verified"`
	DisplayName   string    `json:"display_name,omitempty"`
	Registration  string    `json:"registration,omitempty"`
	LocalAccounts bool      `json:"local_accounts"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// SettingLayerView represents one provider layer in a setting's resolution chain.
type SettingLayerView struct {
	Provider string `json:"provider"`
	Key      string `json:"key,omitempty"`
	Value    string `json:"value"`
	Has      bool   `json:"has_value"`
	Source   string `json:"source,omitempty"`
}

// SettingValueView represents one resolved Qalum setting for the console.
type SettingValueView struct {
	Name             string             `json:"name"`
	Kind             string             `json:"kind"`
	Group            string             `json:"group"`
	Apply            string             `json:"apply"`
	Value            string             `json:"value"`
	HasValue         bool               `json:"has_value"`
	Provider         string             `json:"provider"`
	Secret           bool               `json:"secret"`
	Writable         bool               `json:"writable"`
	Locked           bool               `json:"locked"`
	ManagedBy        string             `json:"managed_by,omitempty"`
	Enum             []string           `json:"enum,omitempty"`
	Providers        []string           `json:"providers,omitempty"`
	ManagePermission string             `json:"manage_permission,omitempty"`
	SelfPermission   string             `json:"self_permission,omitempty"`
	Chain            []SettingLayerView `json:"chain,omitempty"`
}

// SettingDomain describes one effective tunnel domain (config or dynamic).
type SettingDomain struct {
	Index          int      `json:"index"`
	ID             string   `json:"id"`
	Host           string   `json:"host"`
	Default        bool     `json:"default"`
	ReservedLabels []string `json:"reserved_labels"`
	Source         string   `json:"source"` // "config" or "global"
	Locked         bool     `json:"locked"`
}

// AuditEventView is the Qalum console/export view of an audit record.
type AuditEventView struct {
	Seq          int64          `json:"seq"`
	ID           string         `json:"id"`
	OccurredAt   time.Time      `json:"occurred_at"`
	PrincipalID  string         `json:"principal_id"`
	CredentialID string         `json:"credential_id"`
	EventType    string         `json:"event_type"`
	Detail       map[string]any `json:"detail"`
	PrevHash     string         `json:"prev_hash"`
	Hash         string         `json:"hash"`
}

// AuditQueryFilter filters audit log queries and exports.
type AuditQueryFilter struct {
	EventTypes   []string
	PrincipalID  string
	CredentialID string
	From         *time.Time
	To           *time.Time
	Limit        int
	Cursor       string
	Ascending    bool
}

// AuditQueryPage is a cursor-paginated page of audit events.
type AuditQueryPage struct {
	Events     []AuditEventView `json:"events"`
	NextCursor string           `json:"next_cursor,omitempty"`
	Total      int64            `json:"total,omitempty"`
}

// AuditArchiveVerifyReport summarizes integrity of archived JSONL bundles and
// their seam into the live audit hash chain.
type AuditArchiveVerifyReport struct {
	Intact          bool   `json:"intact"`
	Files           int    `json:"files"`
	FirstSeq        int64  `json:"first_seq,omitempty"`
	LastSeq         int64  `json:"last_seq,omitempty"`
	VerifiedCount   int64  `json:"verified_count,omitempty"`
	FirstBrokenFile string `json:"first_broken_file,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// AuditVerifyReport reports SHA-256 hash chain verification status.
type AuditVerifyReport struct {
	Valid              bool                      `json:"valid"`
	VerifiedCount      int64                     `json:"verified_count"`
	StartsAtSeq        int64                     `json:"starts_at_seq,omitempty"`
	LastSeq            int64                     `json:"last_seq,omitempty"`
	ArchivedThroughSeq int64                     `json:"archived_through_seq,omitempty"`
	ArchivedArchiveID  string                    `json:"archived_archive_id,omitempty"`
	FirstBrokenID      string                    `json:"first_broken_id,omitempty"`
	BrokenAtSeq        int64                     `json:"broken_at_seq,omitempty"`
	Reason             string                    `json:"reason,omitempty"`
	Archives           *AuditArchiveVerifyReport `json:"archives,omitempty"`
}

// AuditArchiveResult summarizes a retention archive run (real or dry-run).
type AuditArchiveResult struct {
	DryRun        bool      `json:"dry_run"`
	ArchiveID     string    `json:"archive_id,omitempty"`
	ArchivedCount int64     `json:"archived_count"`
	FirstSeq      int64     `json:"first_seq,omitempty"`
	LastSeq       int64     `json:"last_seq,omitempty"`
	ArchiveSHA256 string    `json:"archive_sha256,omitempty"`
	Cutoff        time.Time `json:"cutoff"`
}

// TunnelPrincipal identifies the verified human owner behind an API key or
// device key presented on the Control Channel or Remote Channel.
type TunnelPrincipal struct {
	PrincipalID    string
	Username       string
	DisplayName    string
	CredentialID   string
	CredentialKind string // "api_key" or "device_key"
}

// SignedRequest carries the transport-independent inputs for verifying a
// device-key signed channel handshake or HTTP management request.
type SignedRequest struct {
	KeyID      string
	Challenge  string
	Signature  string
	Method     string
	RequestURI string
	Body       []byte
}

// SeedResult reports the outcome of seed administrator bootstrapping.
type SeedResult struct {
	Applied     bool
	PrincipalID string
	Reason      string
}

// CreateAccountRequest creates a local account (by admin or seed).
type CreateAccountRequest struct {
	Username    string
	Email       string
	DisplayName string
	Password    string
	Roles       []string
	Status      AccountStatus
}

// StartDeviceEnrollmentRequest initiates an out-of-band Ed25519 device key registration.
type StartDeviceEnrollmentRequest struct {
	PublicKey             ed25519.PublicKey
	Hostname              string
	Label                 string
	RegisteredFrom        string
	RegisteredFromTrusted bool
}

// ImportDeviceKeyRequest manually imports an Ed25519 public key for the caller.
type ImportDeviceKeyRequest struct {
	PublicKey             ed25519.PublicKey
	Hostname              string
	Label                 string
	RegisteredFrom        string
	RegisteredFromTrusted bool
}

// AccessService is the primary exported contract of modules/access.
type AccessService interface {
	// Bootstrap / Seed
	ApplySeed(ctx context.Context) (SeedResult, error)
	SeedAdminOffline(ctx context.Context, username, password, displayName string) (Account, error)
	LocalAccountsEnabled() bool

	// Authentication & Sessions
	LoginPassword(ctx context.Context, identifier, password, clientIP, userAgent string) (AuthTokens, error)
	VerifyLocalPassword(ctx context.Context, identifier, password, clientIP string) (Account, error)
	RefreshSession(ctx context.Context, refreshToken, clientIP, userAgent string) (AuthTokens, error)
	LogoutSession(ctx context.Context, sessionID string) error
	LogoutByRefreshToken(ctx context.Context, refreshToken string) error
	VerifyAccessToken(ctx context.Context, token string) (Account, string, error)
	VerifySessionToken(ctx context.Context, token string) (Account, string, error)
	ListMySessions(ctx context.Context, principalID string) ([]SessionInfo, error)
	RevokeSession(ctx context.Context, actorID, targetPrincipalID, sessionID string) error

	// Accounts & Approval Queue
	GetAccount(ctx context.Context, accountID string) (Account, error)
	ListAccounts(ctx context.Context, status AccountStatus) ([]Account, error)
	CreateAccount(ctx context.Context, actorID string, req CreateAccountRequest) (Account, error)
	UpdateOwnProfile(ctx context.Context, actorID, displayName string, email *string) (Account, error)
	UpdateAccount(ctx context.Context, actorID, targetID, displayName string, email *string) (Account, error)
	ChangePassword(ctx context.Context, actorID, oldPassword, newPassword, keepSessionID, clientIP string) (int, error)
	AdminResetPassword(ctx context.Context, actorID, targetID, newPassword string) error
	ApproveAccount(ctx context.Context, actorID, targetID string) (Account, error)
	RejectAccount(ctx context.Context, actorID, targetID string) (Account, error)
	SuspendAccount(ctx context.Context, actorID, targetID, reason string) (Account, error)
	ResumeAccount(ctx context.Context, actorID, targetID string) (Account, error)
	DeleteAccount(ctx context.Context, actorID, targetID string) error
	AccountCredentialCounts(ctx context.Context, actorID, targetID string) (devices, revokedDevices, apiKeys, revokedAPIKeys int, err error)

	// Roles & Permissions (AUTH-070..AUTH-074)
	ListRoles(ctx context.Context) ([]Role, error)
	CreateRole(ctx context.Context, actorID, name, description string) (Role, error)
	UpdateRole(ctx context.Context, actorID, currentName, newName string, description *string) (Role, error)
	DeleteRole(ctx context.Context, actorID, name string) error
	GrantRole(ctx context.Context, actorID, targetID, roleName string) error
	RevokeRole(ctx context.Context, actorID, targetID, roleName string) error
	ListRoleGrants(ctx context.Context, roleName string) ([]GrantInfo, error)
	SetRoleGrants(ctx context.Context, actorID, roleName string, changes []GrantChange) ([]GrantChange, error)
	ListUserGrants(ctx context.Context, targetID string) ([]GrantInfo, error)
	SetUserGrants(ctx context.Context, actorID, targetID string, changes []GrantChange) ([]GrantChange, error)
	EffectivePermissions(ctx context.Context, principalID string) (map[string]bool, error)

	// Device Keys (PubKeyAuth)
	StartDeviceEnrollment(ctx context.Context, req StartDeviceEnrollmentRequest) (DeviceEnrollment, error)
	PollDeviceEnrollment(ctx context.Context, handle string) (DeviceEnrollment, error)
	GetDeviceEnrollmentForViewer(ctx context.Context, viewerID, handle string) (DeviceEnrollment, error)
	ApproveDeviceEnrollment(ctx context.Context, actorID, handle, labelOverride string) (DeviceApprovalResult, error)
	ConfirmDeviceEnrollment(ctx context.Context, handle, code string) (DeviceConfirmResult, error)
	RejectDeviceEnrollment(ctx context.Context, actorID, handle string) error
	ImportDeviceKey(ctx context.Context, actorID string, req ImportDeviceKeyRequest) (DeviceKey, error)
	IssueDeviceChallenge(ctx context.Context, keyID string) (DeviceChallenge, error)
	ListDeviceKeys(ctx context.Context, actorID, ownerID string) ([]DeviceKey, error)
	RevokeDeviceKey(ctx context.Context, actorID, ownerID, keyID, reason string) (bool, error)

	// API Keys
	CreateAPIKey(ctx context.Context, actorID, name string, expiresAt *time.Time) (IssuedAPIKey, error)
	ListAPIKeys(ctx context.Context, actorID, ownerID string) ([]APIKey, error)
	RevokeAPIKey(ctx context.Context, actorID, ownerID, keyID, reason string) (bool, error)

	// OIDC Dual-Source Governance & Sign-In / Bind (AUTH-051)
	ListOIDCProviders(ctx context.Context) ([]OIDCProviderView, error)
	CreateOIDCProvider(ctx context.Context, actorID string, in OIDCProviderInput) (OIDCProviderView, error)
	UpdateOIDCProvider(ctx context.Context, actorID string, in OIDCProviderInput) (OIDCProviderView, error)
	DeleteOIDCProvider(ctx context.Context, actorID, providerID string) error
	BeginOIDCAuth(ctx context.Context, providerID, redirectURL string) (OIDCStartResult, error)
	HandleOIDCCallback(ctx context.Context, providerID, state, code, redirectURL, clientIP, userAgent string) (OIDCCallbackResult, error)
	PeekOIDCLinkTicket(ctx context.Context, ticket string) (OIDCLinkTicketPreview, error)
	CompleteOIDCUnboundCreate(ctx context.Context, ticket, username, clientIP, userAgent string) (AuthTokens, Account, error)
	CompleteOIDCUnboundBindAuthenticated(ctx context.Context, actorID, ticket, clientIP, userAgent string) (AuthTokens, error)
	CompleteOIDCUnboundBindPassword(ctx context.Context, ticket, identifier, password, clientIP, userAgent string) (AuthTokens, error)
	ListAccountOIDCLinks(ctx context.Context, actorID, targetID string) ([]OIDCLinkInfo, error)
	UnbindAccountOIDCLink(ctx context.Context, actorID, targetID, providerID, externalSubject string) error

	// Audit Governance
	RecordAudit(ctx context.Context, subjectID, credentialID, eventType string, detail map[string]any) error
	QueryAudit(ctx context.Context, actorID string, filter AuditQueryFilter) (AuditQueryPage, error)
	ExportAudit(ctx context.Context, actorID string, filter AuditQueryFilter) (AuditQueryPage, error)
	VerifyAuditChain(ctx context.Context, actorID string) (AuditVerifyReport, error)
	ArchiveAuditBefore(ctx context.Context, actorID string, cutoff time.Time, dryRun bool) (AuditArchiveResult, error)
	ApplyStartupAuditRetention(ctx context.Context) (AuditArchiveResult, error)
}

// TunnelCredentialVerifier authenticates Control Channel, Remote Channel, and
// signed admin HTTP requests via API keys and Ed25519 device keys.
type TunnelCredentialVerifier interface {
	VerifyAPIKey(ctx context.Context, bearerToken string) (TunnelPrincipal, error)
	VerifyDeviceKeyChallenge(ctx context.Context, req SignedRequest) (TunnelPrincipal, error)
	VerifyDeviceKeyHTTPRequest(ctx context.Context, req SignedRequest) (TunnelPrincipal, Account, error)
	VerifyOwnerActive(ctx context.Context, principalID string) (Account, error)
	PermissionsOf(ctx context.Context, principalID string) (map[string]bool, error)
	GetDeviceKey(ctx context.Context, keyID string) (DeviceKey, error)
}

// SettingsService exposes Qalum's layered flat-key settings and dynamic domain list.
type SettingsService interface {
	List(ctx context.Context, actorID, targetPrincipalID string) ([]SettingValueView, error)
	Get(ctx context.Context, name, targetPrincipalID string) (SettingValueView, error)
	Set(ctx context.Context, actorID, scopeKind, targetPrincipalID, name, value string) (SettingValueView, error)
	Reset(ctx context.Context, actorID, scopeKind, targetPrincipalID, name string) (SettingValueView, error)
	ApplyBatch(ctx context.Context, actorID, scopeKind, targetPrincipalID string, req SettingsBatchRequest) error
	ListDomains(ctx context.Context) ([]SettingDomain, error)
	AddDomain(ctx context.Context, actorID, id, host string, isDefault bool, reservedLabels []string) (SettingDomain, error)
	UpdateDomain(ctx context.Context, actorID string, index int, id, host string, isDefault bool, reservedLabels []string) (SettingDomain, error)
	DeleteDomain(ctx context.Context, actorID string, index int) error

	// Typed runtime getters for exposure, telemetry, remote, edge, and console.
	String(ctx context.Context, name string) string
	Bool(ctx context.Context, name string) bool
	Int(ctx context.Context, name string) int
	Duration(ctx context.Context, name string) time.Duration
	ByteSize(ctx context.Context, name string) int64
	RemoteAccessAllowed(ctx context.Context, principalID string) (bool, error)
	SetRemoteAccess(ctx context.Context, actorID, targetPrincipalID, mode string) error
	ResetRemoteAccess(ctx context.Context, actorID, targetPrincipalID string) error
	DeviceLoginConfirmationRequired(ctx context.Context, principalID string) (bool, error)
}
