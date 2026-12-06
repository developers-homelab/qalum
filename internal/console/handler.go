package console

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/setting"
)

// handler.go serves the console API. W1 covers the session endpoints:
//
//	POST /v1/console/auth/login    local password login (ID-020)
//	POST /v1/console/auth/refresh  rotate the refresh token (CN-013)
//	POST /v1/console/auth/logout   revoke the session (CN-016)
//	GET  /v1/console/me            who am I, and may I administer
//	PATCH /v1/console/me           my display name (account.go)
//
// The path space is mounted only on the Control Host (CN-003); routing in
// internal/server guarantees a tunnel domain never reaches here.

// PathPrefix is the console API path space.
const PathPrefix = "/v1/console/"

// refreshCookieName and refreshCookiePath scope the refresh cookie to the one
// endpoint that consumes it (CN-015). A cookie sent to every console request
// would be readable by nothing extra but presentable by much more.
const (
	refreshCookieName = "qalum_console_refresh"
	refreshCookiePath = PathPrefix + "auth/refresh"
)

// maxLoginBody bounds the login request body. A login form is a few hundred
// bytes; anything larger is not one.
const maxLoginBody = 4 << 10

// LocalAuthenticator is the ID-020 local account path. Rate limiting per
// account and per source lives inside it (ID-022), which is what CN-019 asks
// the console to reuse rather than reimplement.
type LocalAuthenticator interface {
	Authenticate(ctx context.Context, username, password, sourceAddr string) (*identity.Principal, error)
}

// ClientResolver reports the address a request came from and whether that came
// from a trusted hop (TP-004/TP-014). The console records the resolved value,
// so a client cannot choose what its session says about it.
type ClientResolver interface {
	ClientInfo(r *http.Request) (addr string, trusted bool)
}

// Handler serves the console API.
type Handler struct {
	Sessions *Service
	Local    LocalAuthenticator
	Client   ClientResolver
	Logger   *slog.Logger
	// SecureCookies marks the refresh cookie Secure (CN-015). It is true in
	// every deployment reachable off-host; a loopback development server is
	// the documented exception, because a browser will not store a Secure
	// cookie from http://127.0.0.1 in every case.
	SecureCookies bool
	// PollInterval is how often the event stream checks for changes and sends
	// a heartbeat, and how often a view polls when it has no stream (CN-075).
	// It is handed to the frontend so the interval is a server-side decision.
	PollInterval time.Duration
	// PollIntervalFunc, when set, is read at each use in place of
	// PollInterval: an administrator's setting.
	PollIntervalFunc func() time.Duration
	// NodeID names the process answering. The live view is this node's
	// registry, and CN-052 forbids presenting it as the whole deployment.
	NodeID string
	// Version is the build answering, shown in the console's navigation. It is
	// reported on /me, which needs a session, and never in an error document
	// (ERR-004).
	Version string

	// W2 read sources. Each may be nil, in which case its endpoints answer
	// 404 rather than pretending the data is empty.
	Live      LiveTunnels
	Directory Directory
	History   SessionHistory
	// TunnelKeys lists the two credentials of AUTH-001 so that suspending or
	// deleting a user closes every tunnel they hold, including one that has
	// not registered a prefix yet (AUTH-061).
	TunnelKeys TunnelKeyLister

	// W3 mutation sources. Same rule: absent means the endpoint is not there,
	// not that it silently does nothing.
	Admin    Admin
	Accounts Accounts
	Channels Channels
	Prefixes PrefixReleaser
	// Console ends browser sessions when an account is suspended or deleted.
	Console ConsoleSessions

	// Roles records who holds which role (AUTH-070, AUTH-071): the role
	// list, granting and revoking, and the roles a user view shows.
	Roles identity.RoleStore
	// Permissions resolves what the caller may do (AUTH-070..AUTH-074). Every
	// authorisation decision in this package goes through it; nothing asks
	// whether the caller is an administrator (AUTH-072).
	//
	// Nil is fail-closed: an authenticated caller resolves to no permissions
	// at all, so an endpoint behind one answers 403. A handler that cannot
	// tell what a caller may do must not guess in the permissive direction.
	Permissions *identity.Permissions

	// The 2026-09-06 authentication surface. Each may be nil, in which case
	// its endpoints answer 404 rather than pretending to work.
	//
	// Keys reads and creates the two tunnel credentials; TunnelAuth revokes
	// them and closes what they hold open (AUTH-032). They are separate
	// because reading is not revoking, and only one of them may close a live
	// channel.
	Keys        KeyAdmin
	TunnelAuth  TunnelRevoker
	DeviceLogin DeviceApprovals
	Identities  identity.ExternalIdentityStore
	Users       *identity.UserService
	Passwords   PasswordPresence
	// DeviceAuth lets `qalum admin` reach this API with the credential the
	// machine already holds (AUTH-100), rather than a third credential
	// invented for the administrative path.
	DeviceAuth DeviceAuthenticator
	// Audit serves §13: the export, the audit page's reads, the verification
	// and archiving on demand.
	Audit AuditAccess
	// AuditArchiveDir is audit.archive.dir: where an archive goes, and which
	// archives verify checks. Empty means none (ID-064).
	AuditArchiveDir string
	// AuditRetention is audit.retention, the cutoff an archive request with
	// no date of its own takes.
	AuditRetention time.Duration
	// AuditRetentionFunc, when set, is read at each use in place of
	// AuditRetention.
	AuditRetentionFunc func() time.Duration

	// foreignReads deduplicates the CN-083 audit rows. It is built lazily by
	// Routes, so a Handler constructed as a literal needs no extra field set.
	foreignReads *foreignReadLog

	// OIDC is the browser authorization-code path (CN-018). Nil when no
	// provider is configured, in which case the login page offers only the
	// password form.
	OIDC OIDCLogin
	// BaseURL is the console's external address, used to build the OIDC
	// callback the provider must be configured with. Empty derives it from the
	// request, which is right for a single-host deployment and wrong behind a
	// proxy that rewrites the host.
	BaseURL string
	// TxnKey signs the short-lived OIDC transaction cookie. Falls back to the
	// session signing key.
	TxnKey []byte
	// AdminClaimConfigured is whether the deployment defines an admin claim
	// (ID-043). Without one a sign-in says nothing about the admin role, so it
	// is left as it is.
	AdminClaimConfigured bool
	// OIDCAdmin is the provider settings page's backend. Nil answers 404.
	OIDCAdmin OIDCProviderAdmin

	// Remote is Qalum Remote's eligibility, pairing and revocation
	// (RM-001..RM-013, remote.go). Nil answers 404 on every Remote route.
	Remote *identity.RemoteService
	// RemoteHub is this node's Remote channels: which devices are online
	// here, what they reported, and the commands sent to them. Nil reads as
	// every device offline.
	RemoteHub RemoteControl
	// RemoteWait bounds how long an open or close waits for the device's
	// result before answering 202 with the operation pending. Zero is 15
	// seconds.
	RemoteWait time.Duration
	// TunnelHost is the domain tunnel names are allocated under, from which a
	// Remote connection's expected_url is built.
	TunnelHost string
	// TunnelHostFunc, when set, is read at each use in place of TunnelHost:
	// the tunnel domains change at run time.
	TunnelHostFunc func() string
	// Settings is the setting system the settings endpoints read and write
	// (DESIGN.qalum-settings.md). Nil turns them off.
	Settings *setting.Settings

	// Changes tells the event stream of tunnels opening and closing as it
	// happens (CN-075). Nil leaves the stream to notice them at its next tick.
	Changes LiveChanges
	// streamsDone ends every event stream at shutdown (CloseStreams).
	streamsMu   sync.Mutex
	streamsDone chan struct{}
}

// Routes returns the mux for the console API. Unknown paths under the prefix
// answer with the JSON envelope, never HTML (CN-073).
func (h *Handler) Routes() http.Handler {
	if h.foreignReads == nil {
		h.foreignReads = newForeignReadLog(foreignReadWindow)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(PathPrefix+"auth/login", h.handleLogin)
	mux.HandleFunc(PathPrefix+"auth/refresh", h.handleRefresh)
	mux.HandleFunc(PathPrefix+"auth/logout", h.handleLogout)
	// CN-018: the browser authorization-code flow, and the discovery the login
	// page needs to know it exists.
	mux.HandleFunc(PathPrefix+"auth/methods", h.handleOIDCMethods)
	mux.HandleFunc(PathPrefix+"auth/oidc/start", h.handleOIDCStart)
	mux.HandleFunc(PathPrefix+"auth/oidc/callback", h.handleOIDCCallback)
	// AUTH-050: the two branches a sign-in that resolves to nobody is offered.
	// Neither needs a session -- the pending sign-in in the link cookie is
	// what authorises them, and bind additionally needs the account password.
	mux.HandleFunc(PathPrefix+"auth/oidc/pending", h.handleOIDCPending)
	mux.HandleFunc(PathPrefix+"auth/oidc/create", h.handleOIDCCreate)
	mux.HandleFunc(PathPrefix+"auth/oidc/bind", h.handleOIDCBind)
	// readOnly for the same reason every other read endpoint has it. Without
	// it this one path answered POST, PUT and DELETE with 200 and a session
	// document -- the only endpoint in the console whose method contract
	// differed from the one its neighbours advertise.
	//
	// PATCH changes only the caller's own display name, and the password has
	// its own path because it needs the current one (account.go).
	mux.HandleFunc(PathPrefix+"me", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:   h.authenticated(h.handleMe),
		http.MethodHead:  h.authenticated(h.handleMe),
		http.MethodPatch: h.authenticated(h.handlePatchMe),
	}))
	mux.HandleFunc(PathPrefix+"me/password",
		h.methodIs(http.MethodPost, h.authenticated(h.handleChangeMyPassword)))

	// W2 read endpoints.
	//
	// The method check is in readOnly rather than in a "GET ..." pattern: the
	// JSON catch-all below matches every path under the prefix, so a
	// method-qualified pattern would lose the mismatch to the catch-all and a
	// POST to a real endpoint would answer 404 instead of 405.
	mux.HandleFunc(PathPrefix+"me/connections", h.readOnly(h.requirePermission(identity.PermTunnelsRead, h.handleMyConnections)))
	// CN-075: which live view has changed, pushed. Open to every session:
	// what it tells is narrowed to what the caller may read.
	mux.HandleFunc(PathPrefix+"events", h.readOnly(h.authenticated(h.handleEvents)))
	mux.HandleFunc(PathPrefix+"admin/users", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:  h.requirePermission(identity.PermUsersRead, h.handleListUsers),
		http.MethodPost: h.requirePermission(identity.PermUsersCreate, h.handleCreateUser),
	}))
	mux.HandleFunc(PathPrefix+"admin/users/{id}", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:    h.requirePermission(identity.PermUsersRead, h.handleShowUser),
		http.MethodPatch:  h.requirePermission(identity.PermUsersWrite, h.handlePatchUser),
		http.MethodDelete: h.requirePermission(identity.PermUsersDelete, h.handleDeleteUser),
	}))
	// Setting somebody's password is changing the account, so it is users:write
	// like the display name -- not a permission of its own (AUTH-074).
	mux.HandleFunc(PathPrefix+"admin/users/{id}/password",
		h.methodIs(http.MethodPut, h.requirePermission(identity.PermUsersWrite, h.handleResetPassword)))

	// AUTH-001..AUTH-005: the two tunnel credentials, each on its own path.
	// `devicekeys` and `apikeys` rather than one merged `credentials` list:
	// they are revoked through different calls and carry different columns, so
	// one endpoint would need a discriminator in every branch.
	//
	// A /me route acts on the caller's own keys only, and an /admin/users/{id}
	// route on that user's (CN-022): somebody else's key is not reachable
	// through either, whatever the caller may do.
	mux.HandleFunc(PathPrefix+"me/devicekeys",
		h.readOnly(h.authenticated(h.handleMyDeviceKeys)))
	mux.HandleFunc(PathPrefix+"me/devicekeys/{key_id}",
		h.methodIs(http.MethodDelete, h.authenticated(h.handleRevokeMyDeviceKey)))
	mux.HandleFunc(PathPrefix+"me/apikeys", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:  h.authenticated(h.handleMyAPIKeys),
		http.MethodPost: h.requirePermission(identity.PermAPIKeysCreate, h.handleCreateAPIKey),
	}))
	mux.HandleFunc(PathPrefix+"me/apikeys/{key_id}",
		h.methodIs(http.MethodDelete, h.authenticated(h.handleRevokeMyAPIKey)))
	mux.HandleFunc(PathPrefix+"me/identities",
		h.readOnly(h.authenticated(h.handleMyIdentities)))
	mux.HandleFunc(PathPrefix+"me/identities/{id}",
		h.methodIs(http.MethodDelete, h.requirePermission(identity.PermIdentitiesBind, h.handleUnbindIdentity)))

	// AUTH-023: approving a device key is something the logged-in user does
	// for their own machine. Approving and pasting a key in (AUTH-014) both
	// make a credential, so like apikeys:create they need devicekeys:create;
	// a session alone would let an account stripped of every role go on
	// minting keys. Reading and rejecting make nothing and stay open to the
	// session. A registration is reached by the handle in the URL its machine
	// printed, and is never listed.
	mux.HandleFunc(PathPrefix+"device/pending/{handle}",
		h.readOnly(h.authenticated(h.handlePendingDevice)))
	mux.HandleFunc(PathPrefix+"device/pending/{handle}/approve",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermDeviceKeysCreate, h.handleApproveDevice)))
	mux.HandleFunc(PathPrefix+"device/pending/{handle}/reject",
		h.methodIs(http.MethodPost, h.authenticated(h.handleRejectDevice)))
	mux.HandleFunc(PathPrefix+"device/manual",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermDeviceKeysCreate, h.handleManualDevice)))
	// AUTH-026: whether approving one of this account's logins asks for a
	// confirmation code. Device keys only; an API key is made by its owner
	// and nobody else is asked.
	// The settings pages (DESIGN.qalum-settings.md): ?scope=user is the
	// caller's own values, ?scope=global the server's; each definition says
	// who may see and change it.
	mux.HandleFunc(PathPrefix+"settings", h.authenticated(h.handleSettings))

	// AUTH-054 and AUTH-070: the approval queue and role assignment.
	mux.HandleFunc(PathPrefix+"admin/users/pending",
		h.readOnly(h.requirePermission(identity.PermUsersApprove, h.handlePendingUsers)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/approve",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermUsersApprove, h.handleApproveUser)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/reject",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermUsersApprove, h.handleRejectUser)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/roles",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermRolesAssign, h.handleGrantRole)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/roles/{role}",
		h.methodIs(http.MethodDelete, h.requirePermission(identity.PermRolesAssign, h.handleRevokeRole)))
	mux.HandleFunc(PathPrefix+"admin/permissions",
		h.readOnly(h.requirePermission(identity.PermRolesAssign, h.handleListPermissions)))
	mux.HandleFunc(PathPrefix+"admin/roles", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:  h.requirePermission(identity.PermRolesAssign, h.handleListRoles),
		http.MethodHead: h.requirePermission(identity.PermRolesAssign, h.handleListRoles),
		http.MethodPost: h.requirePermission(identity.PermRolesWrite, h.handleCreateRole),
	}))
	// Custom roles: a built-in role cannot be changed or deleted.
	mux.HandleFunc(PathPrefix+"admin/roles/{role}", h.byMethod(map[string]http.HandlerFunc{
		http.MethodPatch:  h.requirePermission(identity.PermRolesWrite, h.handleUpdateRole),
		http.MethodDelete: h.requirePermission(identity.PermRolesWrite, h.handleDeleteRole),
	}))
	// Permission grants (AUTH-070). Each provider's own policy is checked in
	// the handler, as ABP's ProviderPolicies do.
	mux.HandleFunc(PathPrefix+"admin/permission-grants", h.requireAnyPermission(
		[]identity.Permission{identity.PermRolesPermissionsWrite, identity.PermUsersPermissionsWrite},
		h.handleGrants))
	// §13 audit access. Both operations existed and had no caller: nothing
	// outside the package could reach either, so a trail designed to be
	// tamper-evident could not actually be checked.
	mux.HandleFunc(PathPrefix+"admin/audit/export",
		h.readOnly(h.requirePermission(identity.PermAuditExport, h.handleAuditExport)))
	// CN-085: the trail as the console's audit page reads it.
	mux.HandleFunc(PathPrefix+"admin/audit/events",
		h.readOnly(h.requirePermission(identity.PermAuditRead, h.handleAuditEvents)))
	// ID-067: archiving on demand. It writes the records out to the archive
	// directory before they leave the trail, so it is the export permission.
	mux.HandleFunc(PathPrefix+"admin/audit/archive",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermAuditExport, h.handleAuditArchive)))
	mux.HandleFunc(PathPrefix+"admin/audit/verify",
		h.readOnly(h.requirePermission(identity.PermAuditRead, h.handleAuditVerify)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/devicekeys",
		h.readOnly(h.requirePermission(identity.PermDeviceKeysReadAny, h.handleUserDeviceKeys)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/devicekeys/{key_id}",
		h.methodIs(http.MethodDelete, h.requirePermission(identity.PermDeviceKeysRevokeAny, h.handleRevokeUserDeviceKey)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/apikeys",
		h.readOnly(h.requirePermission(identity.PermAPIKeysReadAny, h.handleUserAPIKeys)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/apikeys/{key_id}",
		h.methodIs(http.MethodDelete, h.requirePermission(identity.PermAPIKeysRevokeAny, h.handleRevokeUserAPIKey)))
	// OIDC provider settings. Reading is behind the write permission too: the
	// page exists to change them, and client ids are not for every account.
	mux.HandleFunc(PathPrefix+"admin/oidc/providers",
		h.byMethod(map[string]http.HandlerFunc{
			http.MethodGet:  h.requirePermission(identity.PermSettingsWrite, h.handleOIDCProviders),
			http.MethodPost: h.requirePermission(identity.PermSettingsWrite, h.handleOIDCProviders),
		}))
	mux.HandleFunc(PathPrefix+"admin/oidc/providers/{id}",
		h.byMethod(map[string]http.HandlerFunc{
			http.MethodPut:    h.requirePermission(identity.PermSettingsWrite, h.handleOIDCProvider),
			http.MethodDelete: h.requirePermission(identity.PermSettingsWrite, h.handleOIDCProvider),
		}))
	mux.HandleFunc(PathPrefix+"admin/connections", h.readOnly(h.requirePermission(identity.PermTunnelsReadAny, h.handleAdminConnections)))
	mux.HandleFunc(PathPrefix+"admin/sessions", h.readOnly(h.requirePermission(identity.PermTunnelsReadAny, h.handleAdminSessions)))

	// Qalum Remote (RM-060, remote.go). Pairing is remote:enable's:
	// starting one is the CLI's, signed with the device key that will own it,
	// and checks the permission itself so that a missing grant answers
	// remote_not_allowed as RM-010 says; confirming is a person at a browser.
	// Operating a device is remote:use's. Listing one's devices takes either;
	// revoking one's own pairing takes neither -- narrowing what is exposed is
	// never refused. Every /me route acts on the caller's own pairings only,
	// and v1 has no route that operates somebody else's device.
	mux.HandleFunc(PathPrefix+"me/remote/pairings",
		h.methodIs(http.MethodPost, h.authenticated(h.handleStartRemotePairing)))
	mux.HandleFunc(PathPrefix+"me/remote/pairings/{id}",
		h.readOnly(h.requirePermission(identity.PermRemoteEnable, h.handleRemotePairing)))
	mux.HandleFunc(PathPrefix+"me/remote/pairings/{id}/confirm",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermRemoteEnable, h.handleConfirmRemotePairing)))
	mux.HandleFunc(PathPrefix+"me/remote/devices",
		h.readOnly(h.requireAnyPermission([]identity.Permission{identity.PermRemoteEnable, identity.PermRemoteUse}, h.handleMyRemoteDevices)))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}",
		h.methodIs(http.MethodDelete, h.authenticated(h.handleRevokeMyRemoteDevice)))
	// Adding, changing and removing a device's connection is remote:configure's
	// (RM-080); the device's own switch decides too.
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/connections",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermRemoteConfigure, h.handleRemoteCreate)))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/connections/{cid}", h.byMethod(map[string]http.HandlerFunc{
		http.MethodPut:    h.requirePermission(identity.PermRemoteConfigure, h.handleRemoteUpdate),
		http.MethodDelete: h.requirePermission(identity.PermRemoteConfigure, h.handleRemoteDelete),
	}))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/connections/{cid}/open",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermRemoteUse, h.handleRemoteOpen)))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/connections/{cid}/close",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermRemoteUse, h.handleRemoteClose)))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/ops/{op_id}",
		h.readOnly(h.requirePermission(identity.PermRemoteUse, h.handleRemoteOp)))
	mux.HandleFunc(PathPrefix+"admin/remote/policy", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet: h.requirePermission(identity.PermRemoteManage, h.handleRemotePolicy),
		http.MethodPut: h.requirePermission(identity.PermRemoteManage, h.handleSetRemotePolicy),
	}))
	mux.HandleFunc(PathPrefix+"admin/remote/users",
		h.readOnly(h.requirePermission(identity.PermRemoteManage, h.handleRemoteUsers)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/remote",
		h.methodIs(http.MethodPut, h.requirePermission(identity.PermRemoteManage, h.handleSetRemoteAccess)))
	mux.HandleFunc(PathPrefix+"admin/remote/devices",
		h.readOnly(h.requirePermission(identity.PermRemoteManage, h.handleAdminRemoteDevices)))
	mux.HandleFunc(PathPrefix+"admin/remote/devices/{id}",
		h.methodIs(http.MethodDelete, h.requirePermission(identity.PermRemoteManage, h.handleDeleteRemoteDevice)))

	// W3 mutations. Each is registered on its own path so the catch-all never
	// sees it, and each states the method it accepts for the same reason
	// readOnly exists.
	mux.HandleFunc(PathPrefix+"me/connections/{session_id}/close",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermTunnelsClose, h.handleCloseMyConnection)))
	mux.HandleFunc(PathPrefix+"admin/connections/{session_id}/close",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermTunnelsCloseAny, h.handleCloseAnyConnection)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/suspend",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermUsersSuspend, h.handleSuspend)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/resume",
		h.methodIs(http.MethodPost, h.requirePermission(identity.PermUsersSuspend, h.handleResume)))

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
	})
	return h.withSecurityHeaders(mux)
}

// withSecurityHeaders applies the response headers CN-074 requires. They are
// set on the API too, not only on the page: an API response that a browser can
// be talked into rendering is the same hazard as a page without them.
func (h *Handler) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		// A management response is never cacheable: it is per-session by
		// definition, and a shared cache holding one is a cross-user leak.
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// --- login ---

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type principalView struct {
	ID          string `json:"id"`
	Issuer      string `json:"issuer"`
	Subject     string `json:"subject"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email,omitempty"`
	Status      string `json:"status"`
	// Roles is what this account holds. It replaces the is_admin field, which
	// reported false for anybody granted the role directly -- the seeded
	// administrator among them -- because the legacy column was only ever
	// synced in the other direction.
	//
	// Nothing conditions on a role name (AUTH-072); this is for display, and
	// the permissions in the /me response are what the frontend renders from.
	Roles []string `json:"roles,omitempty"`
	// Identities is who this account is at an identity provider. AUTH-041 took
	// (issuer, subject) off the principal row and put identities in their own
	// table, so for an externally-authenticated account those two fields above
	// are empty -- and a response that carries only them describes such an
	// account as nobody at all.
	Identities []identityView `json:"identities,omitempty"`
}

type sessionResponse struct {
	AccessToken string        `json:"access_token"`
	TokenType   string        `json:"token_type"`
	ExpiresIn   int           `json:"expires_in"`
	Principal   principalView `json:"principal"`
	// PollInterval tells the frontend how often to refresh the live view
	// (CN-075), so the interval is not hard-coded in two places.
	PollInterval int `json:"poll_interval_seconds,omitempty"`
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	if h.Local == nil {
		// ID-020 turned off and no other browser login path configured yet.
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"local accounts are disabled on this deployment")
		return
	}
	var req loginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLoginBody)).Decode(&req); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "")
		return
	}
	if req.Username == "" || req.Password == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"username and password are required")
		return
	}
	addr, trusted := h.clientInfo(r)
	p, err := h.Local.Authenticate(r.Context(), req.Username, req.Password, addr)
	if err != nil {
		h.Sessions.RecordLoginFailure(r.Context(), "", req.Username, loginFailureReason(err), addr, trusted)
		switch {
		case errors.Is(err, identity.ErrUnavailable):
			// The throttle could not be consulted, so the password was not
			// checked. Not an answer about the password.
			srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
		case errors.Is(err, identity.ErrRateLimited):
			// ID-022: back off, and say for how long -- the wait doubles with
			// each failure, so a fixed figure would be wrong both ways.
			srverrors.WriteWithRetry(w, r, http.StatusTooManyRequests, srverrors.CodeRateLimited, "",
				strconv.Itoa(identity.RetryAfterSeconds(err)))
		default:
			// CN-019: an unknown account and a wrong password are one answer.
			srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized, "")
		}
		return
	}
	issued, err := h.Sessions.Login(r.Context(), p, SessionMeta{
		UserAgent:            r.UserAgent(),
		ClientAddress:        addr,
		ClientAddressTrusted: trusted,
	})
	if err != nil {
		h.sessionError(w, r, err, "login")
		return
	}
	h.setRefreshCookie(w, issued)
	h.writeSession(w, r, issued)
}

// loginFailureReason maps an authentication error to a stable audit reason. It
// never carries the submitted password or any part of it (AUD-016).
func loginFailureReason(err error) string {
	switch {
	case errors.Is(err, identity.ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, identity.ErrUnavailable):
		return "unavailable"
	case errors.Is(err, identity.ErrSuspended):
		return "suspended"
	default:
		return "invalid_credentials"
	}
}

// --- refresh ---

func (h *Handler) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	cookie, err := r.Cookie(refreshCookieName)
	if err != nil || cookie.Value == "" {
		srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized, "")
		return
	}
	addr, trusted := h.clientInfo(r)
	issued, err := h.Sessions.Refresh(r.Context(), cookie.Value, SessionMeta{
		UserAgent:            r.UserAgent(),
		ClientAddress:        addr,
		ClientAddressTrusted: trusted,
	})
	if err != nil {
		// Whatever went wrong, the cookie is not usable again: leaving it in
		// the browser would send the client back here on every retry.
		h.clearRefreshCookie(w)
		h.sessionError(w, r, err, "refresh")
		return
	}
	h.setRefreshCookie(w, issued)
	h.writeSession(w, r, issued)
}

// --- logout ---

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	// Either credential identifies the session, and logout must work with only
	// one of them: the access token expires in minutes, and a browser that has
	// been idle still has to be able to sign out.
	var sess *Session
	if _, s, err := h.Sessions.Resolve(r.Context(), bearerToken(r)); err == nil {
		sess = s
	} else if cookie, cerr := r.Cookie(refreshCookieName); cerr == nil && cookie.Value != "" {
		if row, rerr := h.Sessions.store.RefreshByHash(r.Context(), HashRefreshToken(cookie.Value)); rerr == nil {
			if s, serr := h.Sessions.store.SessionByID(r.Context(), row.SessionID); serr == nil {
				sess = s
			}
		}
	}
	h.clearRefreshCookie(w)
	if sess == nil {
		// Nothing to revoke. Logging out of a session that has already ended
		// is a success, not an error: the caller wanted to be signed out and
		// it is.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := h.Sessions.Logout(r.Context(), sess); err != nil {
		h.logger().Error("console logout failed", "error", err, "session_id", sess.ID)
		srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal, "")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- me ---

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request, actor *Actor) {
	// The frontend decides what to render from the permissions it is told it
	// holds, not from a role name it recognises (AUTH-072). Roles come along
	// for display -- the account screen says which roles a user holds -- but
	// nothing conditions on them.
	perms := actor.Permissions.Sorted()
	names := make([]string, 0, len(perms))
	for _, p := range perms {
		names = append(names, string(p))
	}
	var roles []string
	if h.Roles != nil && actor.Principal != nil {
		var err error
		if roles, err = h.Roles.RolesOf(r.Context(), actor.Principal.ID); err != nil {
			h.internal(w, r, "resolve roles", err)
			return
		}
	}

	body := map[string]interface{}{
		"principal":             h.viewWithRoles(r.Context(), actor.Principal),
		"roles":                 roles,
		"permissions":           names,
		"poll_interval_seconds": h.pollSeconds(),
		// Whether the account page offers a password form (account.go).
		"has_password": h.canChangePassword(actor.Principal),
	}
	if h.Version != "" {
		body["server_version"] = h.Version
	}
	// A device-key caller has no browser session, and reporting a blank one
	// would have the frontend believe a session it could refresh.
	if actor.Session != nil {
		body["session_id"] = actor.Session.ID
		body["session_expires_at"] = actor.Session.ExpiresAt.Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, body)
}

// --- authentication middleware ---

// Actor is the authenticated caller of a console request. Both fields are read
// fresh from the store on every request (CN-012).
type Actor struct {
	Principal *identity.Principal
	Session   *Session
	// DeviceKeyID is the device key that signed the request (AUTH-100), and
	// empty for a browser session. Exactly one of it and Session is set.
	DeviceKeyID string
	// Permissions is what this caller may do, resolved from its role grants
	// on this request. It is deliberately not carried in the token: a role
	// taken away takes effect on the next request, without anyone having to
	// revoke a session.
	Permissions identity.PermissionSet
}

// Can reports whether the actor holds a permission outright.
func (a *Actor) Can(p identity.Permission) bool { return a.Permissions.Has(p) }

// CanActOn reports whether the actor may do something to rows owned by
// ownerID, applying the `.any` rule of AUTH-073.
func (a *Actor) CanActOn(p identity.Permission, ownerID string) bool {
	id := ""
	if a.Principal != nil {
		id = a.Principal.ID
	}
	return a.Permissions.Allows(p, id, ownerID)
}

// authenticated wraps a handler that requires a live session.
func (h *Handler) authenticated(next func(http.ResponseWriter, *http.Request, *Actor)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var (
			p     *identity.Principal
			sess  *Session
			keyID string
			err   error
		)
		// AUTH-100: a request signed with a device key is `qalum admin`.
		// Tried first only when there is no session token, so a browser and
		// the CLI can never disagree about who the caller is.
		if signed, signer, present, derr := h.deviceActor(r); present {
			if errors.Is(derr, errSignedBodyTooLarge) {
				srverrors.WriteJSON(w, r, http.StatusRequestEntityTooLarge, srverrors.CodeTooLarge,
					"the request body is larger than this API accepts")
				return
			}
			if errors.Is(derr, identity.ErrUnavailable) {
				// Telling the CLI to log in again would be wrong: nothing about
				// its key was judged.
				h.logger().ErrorContext(r.Context(), "verify device-key request", "error", derr)
				srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
				return
			}
			if derr != nil {
				srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized,
					"this device key could not be verified; run qalum login")
				return
			}
			p, keyID = signed, signer
			if p.Status != identity.StatusActive {
				srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
					"this account is not active")
				return
			}
		} else {
			p, sess, err = h.Sessions.Resolve(r.Context(), bearerToken(r))
			if err != nil {
				h.sessionError(w, r, err, "resolve")
				return
			}
		}
		actor := &Actor{Principal: p, Session: sess, DeviceKeyID: keyID, Permissions: identity.PermissionSet{}}
		if h.Permissions != nil && p != nil {
			perms, err := h.Permissions.PermissionsOf(r.Context(), p.ID)
			if err != nil {
				h.logger().ErrorContext(r.Context(), "resolve permissions",
					"principal_id", p.ID, "error", err)
				srverrors.WriteJSON(w, r, http.StatusInternalServerError,
					srverrors.CodeInternal, "could not resolve permissions")
				return
			}
			actor.Permissions = perms
		}
		next(w, r, actor)
	}
}

// readOnly answers 405 with an Allow header for anything but GET (and HEAD,
// which net/http serves from the GET handler).
func (h *Handler) readOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.methodNotAllowed(w, r, http.MethodGet)
			return
		}
		next(w, r)
	}
}

// methodIs restricts a path to one method.
func (h *Handler) methodIs(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			h.methodNotAllowed(w, r, method)
			return
		}
		next(w, r)
	}
}

// byMethod dispatches one path across several methods, answering 405 with the
// full Allow list for anything else. The mux cannot do this for us: the JSON
// catch-all matches every path under the prefix, so a method-qualified pattern
// would hand a mismatch to the catch-all as a 404.
func (h *Handler) byMethod(routes map[string]http.HandlerFunc) http.HandlerFunc {
	allow := make([]string, 0, len(routes))
	for m := range routes {
		allow = append(allow, m)
	}
	sort.Strings(allow)
	return func(w http.ResponseWriter, r *http.Request) {
		if next, ok := routes[r.Method]; ok {
			next(w, r)
			return
		}
		h.methodNotAllowed(w, r, allow...)
	}
}

// requirePermission wraps a handler that needs one permission (CN-021,
// AUTH-072). The permissions come from the role grants as they stand now,
// resolved by authenticated() on this request and never from a claim inside
// the token, so revoking a role takes effect on the next request without
// anyone having to revoke a session.
func (h *Handler) requirePermission(
	perm identity.Permission,
	next func(http.ResponseWriter, *http.Request, *Actor),
) http.HandlerFunc {
	return h.authenticated(func(w http.ResponseWriter, r *http.Request, actor *Actor) {
		if actor.Principal == nil || !actor.Can(perm) {
			// 403, not 404: the caller is authenticated and this endpoint
			// exists. Hiding it would leave an administrator debugging a
			// missing route instead of a missing grant. The message names the
			// permission, so the fix is "grant this" rather than a guess at
			// which role is meant.
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
				"this endpoint requires the "+string(perm)+" permission")
			return
		}
		next(w, r, actor)
	})
}

// requireAnyPermission is requirePermission for an endpoint any one of
// several permissions opens.
func (h *Handler) requireAnyPermission(
	perms []identity.Permission,
	next func(http.ResponseWriter, *http.Request, *Actor),
) http.HandlerFunc {
	return h.authenticated(func(w http.ResponseWriter, r *http.Request, actor *Actor) {
		if actor.Principal != nil {
			for _, p := range perms {
				if actor.Can(p) {
					next(w, r, actor)
					return
				}
			}
		}
		names := make([]string, len(perms))
		for i, p := range perms {
			names[i] = string(p)
		}
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"this endpoint requires one of the "+strings.Join(names, ", ")+" permissions")
	})
}

// --- helpers ---

func (h *Handler) writeSession(w http.ResponseWriter, r *http.Request, issued *Issued) {
	writeJSON(w, http.StatusOK, sessionResponse{
		AccessToken:  issued.AccessToken,
		TokenType:    "Bearer",
		ExpiresIn:    int(issued.ExpiresIn.Seconds()),
		Principal:    viewOf(issued.Principal),
		PollInterval: h.pollSeconds(),
	})
}

// sessionError maps the package sentinels to statuses. Every authentication
// failure is 401 with one message: the client's move is the same in all of
// them, and distinguishing them would describe the state of someone else's
// account to whoever asked.
func (h *Handler) sessionError(w http.ResponseWriter, r *http.Request, err error, op string) {
	switch {
	case errors.Is(err, ErrInvalidToken), errors.Is(err, ErrNotFound),
		errors.Is(err, ErrSessionEnded), errors.Is(err, ErrRefreshReuse),
		errors.Is(err, ErrSuspended):
		srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized, "")
	default:
		h.logger().Error("console session operation failed", "op", op, "error", err)
		srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal, "")
	}
}

func (h *Handler) methodNotAllowed(w http.ResponseWriter, r *http.Request, allow ...string) {
	w.Header().Set("Allow", strings.Join(allow, ", "))
	srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest,
		"method not allowed on this endpoint")
}

// setRefreshCookie stores the rotated refresh token (CN-015): HttpOnly so
// script cannot read it, SameSite=Strict so no cross-site request can send it,
// and Path scoped to the refresh endpoint so it is not attached to anything
// else.
func (h *Handler) setRefreshCookie(w http.ResponseWriter, issued *Issued) {
	maxAge := int(time.Until(issued.Session.ExpiresAt).Seconds())
	if maxAge < 0 {
		maxAge = 0
	}
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    issued.RefreshToken,
		Path:     refreshCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.SecureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

func (h *Handler) clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     refreshCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.SecureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

func (h *Handler) clientInfo(r *http.Request) (string, bool) {
	if h.Client != nil {
		return h.Client.ClientInfo(r)
	}
	return r.RemoteAddr, false
}

func (h *Handler) pollSeconds() int {
	d := h.pollInterval()
	if d <= 0 {
		return 0
	}
	return int(d.Seconds())
}

// pollInterval is the live view's update interval, as of now.
func (h *Handler) pollInterval() time.Duration {
	if h.PollIntervalFunc != nil {
		return h.PollIntervalFunc()
	}
	return h.PollInterval
}

// auditRetention is audit.retention, as of now.
func (h *Handler) auditRetention() time.Duration {
	if h.AuditRetentionFunc != nil {
		return h.AuditRetentionFunc()
	}
	return h.AuditRetention
}

// tunnelHost is the domain tunnels are allocated under, as of now.
func (h *Handler) tunnelHost() string {
	if h.TunnelHostFunc != nil {
		return h.TunnelHostFunc()
	}
	return h.TunnelHost
}

func (h *Handler) logger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.Default()
}

// bearerToken extracts the access token from the Authorization header. The
// access token is never read from a cookie (CN-015): a credential a browser
// attaches automatically is one an attacker can make it attach.
func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(h[len(prefix):])
}

func viewOf(p *identity.Principal) principalView {
	if p == nil {
		return principalView{}
	}
	v := principalView{
		ID:          p.ID,
		Issuer:      p.Issuer,
		Subject:     p.Subject,
		DisplayName: p.DisplayName,
		Status:      string(p.Status),
	}
	// ID-011: email is display-only and only shown when the provider verified
	// it. An unverified address rendered next to a name is an impersonation
	// aid, which is the whole reason the column has a companion flag.
	if p.EmailVerified {
		v.Email = p.Email
	}
	return v
}

func writeJSON(w http.ResponseWriter, status int, body interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// viewWithRoles renders a principal together with the roles it holds and the
// external sign-ins bound to it.
//
// Separate from viewOf because both are queries. A path that renders a page of
// principals uses viewWithRolesNamed with one providerNamer for the whole
// page, so the provider list is read once rather than once per row.
func (h *Handler) viewWithRoles(ctx context.Context, p *identity.Principal) principalView {
	return h.viewWithRolesNamed(ctx, p, h.providerNamer(ctx))
}

func (h *Handler) viewWithRolesNamed(ctx context.Context, p *identity.Principal, provider func(issuer string) string) principalView {
	v := viewOf(p)
	if h.Roles == nil || p == nil {
		return v
	}
	roles, err := h.Roles.RolesOf(ctx, p.ID)
	if err != nil {
		h.logger().ErrorContext(ctx, "resolve roles", "principal_id", p.ID, "error", err)
		return v
	}
	v.Roles = roles
	v.Identities = h.identitiesOf(ctx, p, provider)
	return v
}

// providerNamer answers which provider a sign-in came through, by the name
// the login page shows for it, given the sign-in's issuer. An empty answer
// means no configured provider has that issuer any more -- it was deleted --
// and the console shows the issuer instead.
//
// The binding records the issuer, not the provider, so the name is looked up
// here rather than stored: renaming a provider renames it everywhere. The
// provider list is read on first use only, so a request about accounts with
// no external sign-in reads nothing.
func (h *Handler) providerNamer(ctx context.Context) func(issuer string) string {
	var names map[string]string
	return func(issuer string) string {
		if names == nil {
			names = h.providerNames(ctx)
		}
		return names[issuer]
	}
}

// providerNames maps each provider's issuer to its display name. Two providers
// can share an issuer (one IdP, two clients); the first in the registry's
// order -- configuration before console -- names it, so the answer is stable.
//
// A failure to read the list costs the names, not the response: the page then
// shows issuers, as it did before names existed.
func (h *Handler) providerNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	if h.OIDCAdmin == nil {
		return names
	}
	list, err := h.OIDCAdmin.List(ctx)
	if err != nil {
		h.logger().ErrorContext(ctx, "resolve provider names", "error", err)
		return names
	}
	for _, p := range list {
		name := p.DisplayName
		if name == "" {
			name = p.ID
		}
		if _, taken := names[p.Issuer]; !taken {
			names[p.Issuer] = name
		}
	}
	return names
}

// identitiesOf renders the external sign-ins bound to an account.
//
// A local account has none and carries its identity in issuer/subject; an
// externally-authenticated one is the other way round, and reading only the
// principal row showed it as nobody at all.
func (h *Handler) identitiesOf(ctx context.Context, p *identity.Principal, provider func(issuer string) string) []identityView {
	if h.Identities == nil || p == nil {
		return nil
	}
	list, err := h.Identities.IdentitiesByPrincipal(ctx, p.ID)
	if err != nil {
		h.logger().ErrorContext(ctx, "resolve identities", "principal_id", p.ID, "error", err)
		return nil
	}
	out := make([]identityView, 0, len(list))
	for _, e := range list {
		out = append(out, identityView{
			ID: e.ID, Issuer: e.Issuer, Provider: provider(e.Issuer), Subject: e.Subject, Email: e.Email,
			CreatedAt: e.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
