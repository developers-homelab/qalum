// Package console implements Qalum's pure HTTP BFF for /v1/console/*,
// /v1/auth/*, and the embedded Vue 3 SPA at /console/*. All business logic and
// persistence are delegated exclusively to module contracts.
package console

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	remotecontracts "github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
	telemetrycontracts "github.com/developers-homelab/qalum/internal/server/modules/telemetry/contracts"
	"github.com/developers-homelab/qalum/internal/server/trust"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

const (
	// PathPrefix is the console management API path prefix (CN-003).
	PathPrefix = "/v1/console/"

	refreshCookieName = "qalum_console_refresh"
	refreshCookiePath = PathPrefix + "auth/"
	maxWriteBody      = 8 << 10
	maxSignedBody     = 64 << 10
)

var errSignedBodyTooLarge = errors.New("console: signed request body too large")

// Handler serves the /v1/console/* BFF API over module contracts.
type Handler struct {
	Access     accesscontracts.AccessService
	Verifier   accesscontracts.TunnelCredentialVerifier
	Settings   accesscontracts.SettingsService
	Exposure   exposurecontracts.ExposurePort
	Live       exposurecontracts.LiveTunnelQueryPort
	Telemetry  telemetrycontracts.SessionLedgerPort
	Remote     remotecontracts.RemotePairingService
	RemoteAuth remotecontracts.RemoteAuthenticator
	RemoteCmd  remotecontracts.RemoteCommandPort
	Events     *foundation.EventBus

	Trust           *trust.Resolver
	Logger          *slog.Logger
	SecureCookies   bool
	BaseURL         string
	NodeID          string
	Version         string
	AuditArchiveDir string
	RemoteWait      time.Duration
	CookieKey       []byte
	Clock           func() time.Time

	foreignReads  *foreignReadLog
	streamsMu     sync.Mutex
	streamsDone   chan struct{}
	streamKicks   map[string]map[chan struct{}]struct{}
	eventSubOnce  sync.Once
	cookieKeyOnce sync.Once
	fallbackKey   []byte
}

// Actor represents the authenticated caller of a console request, resolved
// fresh on every request (CN-012) from either a Bearer JWT or a signed device key.
type Actor struct {
	Account     accesscontracts.Account
	SessionID   string
	DeviceKeyID string
	Permissions map[string]bool
}

// Can reports whether actor holds perm.
func (a *Actor) Can(perm string) bool {
	return a != nil && a.Permissions[perm]
}

// CanActOn applies Qalum's AUTH-073 `.any` rule for acting on ownerID's resource.
func (a *Actor) CanActOn(perm, ownerID string) bool {
	if a == nil {
		return false
	}
	return foundation.Allows(a.Permissions, perm, a.Account.ID, ownerID)
}

// Routes returns the HTTP handler for /v1/console/* with CN-074 security headers.
func (h *Handler) Routes() http.Handler {
	if h.foreignReads == nil {
		h.foreignReads = newForeignReadLog(foreignReadWindow)
	}
	mux := http.NewServeMux()

	// Auth & Session lifecycle
	mux.HandleFunc(PathPrefix+"auth/login", h.handleLogin)
	mux.HandleFunc(PathPrefix+"auth/refresh", h.handleRefresh)
	mux.HandleFunc(PathPrefix+"auth/logout", h.handleLogout)
	mux.HandleFunc(PathPrefix+"auth/methods", h.handleOIDCMethods)
	mux.HandleFunc(PathPrefix+"auth/oidc/start", h.handleOIDCStart)
	mux.HandleFunc(PathPrefix+"auth/oidc/callback", h.handleOIDCCallback)
	mux.HandleFunc(PathPrefix+"auth/oidc/pending", h.handleOIDCPending)
	mux.HandleFunc(PathPrefix+"auth/oidc/create", h.handleOIDCCreate)
	mux.HandleFunc(PathPrefix+"auth/oidc/bind", h.handleOIDCBind)

	// Self profile & password
	mux.HandleFunc(PathPrefix+"me", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:   h.authenticated(h.handleMe),
		http.MethodHead:  h.authenticated(h.handleMe),
		http.MethodPatch: h.authenticated(h.handlePatchMe),
	}))
	mux.HandleFunc(PathPrefix+"me/password",
		h.methodIs(http.MethodPost, h.authenticated(h.handleChangeMyPassword)))

	// Live connections & event stream
	mux.HandleFunc(PathPrefix+"me/connections",
		h.readOnly(h.requireAnyPermission([]string{foundation.PermTunnelsRead, foundation.PermTunnelsReadAny}, h.handleMyConnections)))
	mux.HandleFunc(PathPrefix+"me/connections/{session_id}/close",
		h.methodIs(http.MethodPost, h.requireAnyPermission([]string{foundation.PermTunnelsClose, foundation.PermTunnelsCloseAny}, h.handleCloseMyConnection)))
	mux.HandleFunc(PathPrefix+"events",
		h.readOnly(h.authenticated(h.handleEvents)))

	// Self credentials & external identities
	mux.HandleFunc(PathPrefix+"me/devicekeys",
		h.readOnly(h.authenticated(h.handleMyDeviceKeys)))
	mux.HandleFunc(PathPrefix+"me/devicekeys/{key_id}",
		h.methodIs(http.MethodDelete, h.authenticated(h.handleRevokeMyDeviceKey)))
	mux.HandleFunc(PathPrefix+"me/apikeys", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:  h.authenticated(h.handleMyAPIKeys),
		http.MethodPost: h.requirePermission(foundation.PermAPIKeysCreate, h.handleCreateAPIKey),
	}))
	mux.HandleFunc(PathPrefix+"me/apikeys/{key_id}",
		h.methodIs(http.MethodDelete, h.authenticated(h.handleRevokeMyAPIKey)))
	mux.HandleFunc(PathPrefix+"me/identities",
		h.readOnly(h.authenticated(h.handleMyIdentities)))
	mux.HandleFunc(PathPrefix+"me/identities/{id}",
		h.methodIs(http.MethodDelete, h.requirePermission(foundation.PermIdentitiesBind, h.handleUnbindIdentity)))

	// Device-key approval & manual import
	mux.HandleFunc(PathPrefix+"device/pending/{handle}",
		h.readOnly(h.authenticated(h.handlePendingDevice)))
	mux.HandleFunc(PathPrefix+"device/pending/{handle}/approve",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermDeviceKeysCreate, h.handleApproveDevice)))
	mux.HandleFunc(PathPrefix+"device/pending/{handle}/reject",
		h.methodIs(http.MethodPost, h.authenticated(h.handleRejectDevice)))
	mux.HandleFunc(PathPrefix+"device/manual",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermDeviceKeysCreate, h.handleManualDevice)))

	// Layered Settings
	mux.HandleFunc(PathPrefix+"settings", h.authenticated(h.handleSettings))

	// Admin users, approval queue, roles, permission grants
	mux.HandleFunc(PathPrefix+"admin/users", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:  h.requirePermission(foundation.PermUsersRead, h.handleListUsers),
		http.MethodPost: h.requirePermission(foundation.PermUsersCreate, h.handleCreateUser),
	}))
	mux.HandleFunc(PathPrefix+"admin/users/pending",
		h.readOnly(h.requirePermission(foundation.PermUsersApprove, h.handlePendingUsers)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:    h.requirePermission(foundation.PermUsersRead, h.handleShowUser),
		http.MethodPatch:  h.requirePermission(foundation.PermUsersWrite, h.handlePatchUser),
		http.MethodDelete: h.requirePermission(foundation.PermUsersDelete, h.handleDeleteUser),
	}))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/password",
		h.methodIs(http.MethodPut, h.requirePermission(foundation.PermUsersWrite, h.handleResetPassword)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/suspend",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermUsersSuspend, h.handleSuspend)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/resume",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermUsersSuspend, h.handleResume)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/approve",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermUsersApprove, h.handleApproveUser)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/reject",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermUsersApprove, h.handleRejectUser)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/roles",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermRolesAssign, h.handleGrantRole)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/roles/{role}",
		h.methodIs(http.MethodDelete, h.requirePermission(foundation.PermRolesAssign, h.handleRevokeRole)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/devicekeys",
		h.readOnly(h.requirePermission(foundation.PermDeviceKeysReadAny, h.handleUserDeviceKeys)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/devicekeys/{key_id}",
		h.methodIs(http.MethodDelete, h.requirePermission(foundation.PermDeviceKeysRevokeAny, h.handleRevokeUserDeviceKey)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/apikeys",
		h.readOnly(h.requirePermission(foundation.PermAPIKeysReadAny, h.handleUserAPIKeys)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/apikeys/{key_id}",
		h.methodIs(http.MethodDelete, h.requirePermission(foundation.PermAPIKeysRevokeAny, h.handleRevokeUserAPIKey)))

	roleReadPerms := []string{
		foundation.PermRolesAssign,
		foundation.PermRolesWrite,
		foundation.PermRolesPermissionsWrite,
		foundation.PermUsersPermissionsWrite,
	}
	mux.HandleFunc(PathPrefix+"admin/permissions",
		h.readOnly(h.requireAnyPermission(roleReadPerms, h.handleListPermissions)))
	mux.HandleFunc(PathPrefix+"admin/roles", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:  h.requireAnyPermission(roleReadPerms, h.handleListRoles),
		http.MethodHead: h.requireAnyPermission(roleReadPerms, h.handleListRoles),
		http.MethodPost: h.requirePermission(foundation.PermRolesWrite, h.handleCreateRole),
	}))
	mux.HandleFunc(PathPrefix+"admin/roles/{role}", h.byMethod(map[string]http.HandlerFunc{
		http.MethodPatch:  h.requirePermission(foundation.PermRolesWrite, h.handleUpdateRole),
		http.MethodDelete: h.requirePermission(foundation.PermRolesWrite, h.handleDeleteRole),
	}))
	mux.HandleFunc(PathPrefix+"admin/permission-grants", h.requireAnyPermission(
		[]string{foundation.PermRolesPermissionsWrite, foundation.PermUsersPermissionsWrite},
		h.handleGrants))

	// Audit governance
	mux.HandleFunc(PathPrefix+"admin/audit/export",
		h.readOnly(h.requirePermission(foundation.PermAuditExport, h.handleAuditExport)))
	mux.HandleFunc(PathPrefix+"admin/audit/events",
		h.readOnly(h.requirePermission(foundation.PermAuditRead, h.handleAuditEvents)))
	mux.HandleFunc(PathPrefix+"admin/audit/archive",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermAuditExport, h.handleAuditArchive)))
	mux.HandleFunc(PathPrefix+"admin/audit/verify",
		h.readOnly(h.requirePermission(foundation.PermAuditRead, h.handleAuditVerify)))

	// OIDC admin
	mux.HandleFunc(PathPrefix+"admin/oidc/providers", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet:  h.requirePermission(foundation.PermSettingsWrite, h.handleOIDCProviders),
		http.MethodPost: h.requirePermission(foundation.PermSettingsWrite, h.handleOIDCProviders),
	}))
	mux.HandleFunc(PathPrefix+"admin/oidc/providers/{id}", h.byMethod(map[string]http.HandlerFunc{
		http.MethodPut:    h.requirePermission(foundation.PermSettingsWrite, h.handleOIDCProvider),
		http.MethodDelete: h.requirePermission(foundation.PermSettingsWrite, h.handleOIDCProvider),
	}))

	// Admin tunnels & session history
	mux.HandleFunc(PathPrefix+"admin/connections",
		h.readOnly(h.requirePermission(foundation.PermTunnelsReadAny, h.handleAdminConnections)))
	mux.HandleFunc(PathPrefix+"admin/connections/{session_id}/close",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermTunnelsCloseAny, h.handleCloseAnyConnection)))
	mux.HandleFunc(PathPrefix+"admin/sessions",
		h.readOnly(h.requirePermission(foundation.PermTunnelsReadAny, h.handleAdminSessions)))

	// Qalum Remote (RM-060)
	mux.HandleFunc(PathPrefix+"me/remote/pairings",
		h.methodIs(http.MethodPost, h.authenticated(h.handleStartRemotePairing)))
	mux.HandleFunc(PathPrefix+"me/remote/pairings/{id}",
		h.readOnly(h.requirePermission(foundation.PermRemoteEnable, h.handleRemotePairing)))
	mux.HandleFunc(PathPrefix+"me/remote/pairings/{id}/confirm",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermRemoteEnable, h.handleConfirmRemotePairing)))
	mux.HandleFunc(PathPrefix+"me/remote/devices",
		h.readOnly(h.requireAnyPermission([]string{foundation.PermRemoteEnable, foundation.PermRemoteUse, foundation.PermRemoteConfigure}, h.handleMyRemoteDevices)))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}",
		h.methodIs(http.MethodDelete, h.authenticated(h.handleRevokeMyRemoteDevice)))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/connections",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermRemoteConfigure, h.handleRemoteCreate)))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/connections/{cid}", h.byMethod(map[string]http.HandlerFunc{
		http.MethodPut:    h.requirePermission(foundation.PermRemoteConfigure, h.handleRemoteUpdate),
		http.MethodDelete: h.requirePermission(foundation.PermRemoteConfigure, h.handleRemoteDelete),
	}))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/connections/{cid}/open",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermRemoteUse, h.handleRemoteOpen)))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/connections/{cid}/close",
		h.methodIs(http.MethodPost, h.requirePermission(foundation.PermRemoteUse, h.handleRemoteClose)))
	mux.HandleFunc(PathPrefix+"me/remote/devices/{id}/ops/{op_id}",
		h.readOnly(h.requireAnyPermission([]string{foundation.PermRemoteUse, foundation.PermRemoteConfigure}, h.handleRemoteOp)))
	mux.HandleFunc(PathPrefix+"admin/remote/policy", h.byMethod(map[string]http.HandlerFunc{
		http.MethodGet: h.requirePermission(foundation.PermRemoteManage, h.handleRemotePolicy),
		http.MethodPut: h.requirePermission(foundation.PermRemoteManage, h.handleSetRemotePolicy),
	}))
	mux.HandleFunc(PathPrefix+"admin/remote/users",
		h.readOnly(h.requirePermission(foundation.PermRemoteManage, h.handleRemoteUsers)))
	mux.HandleFunc(PathPrefix+"admin/users/{id}/remote",
		h.methodIs(http.MethodPut, h.requirePermission(foundation.PermRemoteManage, h.handleSetRemoteAccess)))
	mux.HandleFunc(PathPrefix+"admin/remote/devices",
		h.readOnly(h.requirePermission(foundation.PermRemoteManage, h.handleAdminRemoteDevices)))
	mux.HandleFunc(PathPrefix+"admin/remote/devices/{id}",
		h.methodIs(http.MethodDelete, h.requirePermission(foundation.PermRemoteManage, h.handleDeleteRemoteDevice)))

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
	})
	return h.withSecurityHeaders(mux)
}

func (h *Handler) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) authenticated(next func(http.ResponseWriter, *http.Request, *Actor)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.Access == nil {
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
			return
		}
		var (
			acc       accesscontracts.Account
			sessionID string
			keyID     string
			err       error
		)
		// AUTH-100: signed device-key HTTP request (only when no Bearer token).
		if bearerToken(r) == "" && strings.TrimSpace(r.Header.Get(protocol.HeaderDeviceKeyID)) != "" {
			acc, keyID, err = h.authenticateDeviceKeyHTTP(r)
			if errors.Is(err, errSignedBodyTooLarge) {
				srverrors.WriteJSON(w, r, http.StatusRequestEntityTooLarge, srverrors.CodeTooLarge,
					"the request body is larger than this API accepts")
				return
			}
			if errors.Is(err, accesscontracts.ErrAccountSuspended) {
				srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this account is not active")
				return
			}
			if err != nil {
				srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized,
					"this device key could not be verified; run qalum login")
				return
			}
		} else {
			acc, sessionID, err = h.Access.VerifyAccessToken(r.Context(), bearerToken(r))
			if err != nil {
				srverrors.WriteJSON(w, r, http.StatusUnauthorized, srverrors.CodeUnauthorized, "")
				return
			}
		}
		perms := make(map[string]bool, len(acc.Permissions))
		for _, p := range acc.Permissions {
			perms[p] = true
		}
		next(w, r, &Actor{
			Account:     acc,
			SessionID:   sessionID,
			DeviceKeyID: keyID,
			Permissions: perms,
		})
	}
}

func (h *Handler) authenticateDeviceKeyHTTP(r *http.Request) (accesscontracts.Account, string, error) {
	if h.Verifier == nil {
		return accesscontracts.Account{}, "", accesscontracts.ErrUnauthorized
	}
	var body []byte
	if r.Body != nil {
		limited := io.LimitReader(r.Body, maxSignedBody+1)
		raw, err := io.ReadAll(limited)
		if err != nil {
			return accesscontracts.Account{}, "", err
		}
		if len(raw) > maxSignedBody {
			return accesscontracts.Account{}, "", errSignedBodyTooLarge
		}
		body = raw
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	reqURI := r.URL.RequestURI()
	tp, acc, err := h.Verifier.VerifyDeviceKeyHTTPRequest(r.Context(), accesscontracts.SignedRequest{
		KeyID:      strings.TrimSpace(r.Header.Get(protocol.HeaderDeviceKeyID)),
		Challenge:  strings.TrimSpace(r.Header.Get(protocol.HeaderChallenge)),
		Signature:  strings.TrimSpace(r.Header.Get(protocol.HeaderSignature)),
		Method:     r.Method,
		RequestURI: reqURI,
		Body:       body,
	})
	if err != nil {
		return accesscontracts.Account{}, "", err
	}
	return acc, tp.CredentialID, nil
}

func (h *Handler) requirePermission(perm string, next func(http.ResponseWriter, *http.Request, *Actor)) http.HandlerFunc {
	return h.authenticated(func(w http.ResponseWriter, r *http.Request, actor *Actor) {
		if !actor.Can(perm) {
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
				"this endpoint requires the "+perm+" permission")
			return
		}
		next(w, r, actor)
	})
}

func (h *Handler) requireAnyPermission(perms []string, next func(http.ResponseWriter, *http.Request, *Actor)) http.HandlerFunc {
	return h.authenticated(func(w http.ResponseWriter, r *http.Request, actor *Actor) {
		for _, p := range perms {
			if actor.Can(p) {
				next(w, r, actor)
				return
			}
		}
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
			"this endpoint requires one of the "+strings.Join(perms, ", ")+" permissions")
	})
}

func (h *Handler) allow(w http.ResponseWriter, r *http.Request, actor *Actor, perm, ownerID string) bool {
	if actor.CanActOn(perm, ownerID) {
		return true
	}
	want := perm
	if actor == nil || actor.Account.ID != ownerID {
		want = perm + ".any"
	}
	srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
		"this action requires the "+want+" permission")
	return false
}

func (h *Handler) requireBrowser(w http.ResponseWriter, r *http.Request, actor *Actor) bool {
	if actor != nil && actor.SessionID != "" {
		return true
	}
	srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
		"approve and register device keys from the console in a browser")
	return false
}

func (h *Handler) readOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.methodNotAllowed(w, r, http.MethodGet)
			return
		}
		next(w, r)
	}
}

func (h *Handler) methodIs(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			h.methodNotAllowed(w, r, method)
			return
		}
		next(w, r)
	}
}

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

func (h *Handler) methodNotAllowed(w http.ResponseWriter, r *http.Request, allow ...string) {
	w.Header().Set("Allow", strings.Join(allow, ", "))
	srverrors.WriteJSON(w, r, http.StatusMethodNotAllowed, srverrors.CodeBadRequest, "method not allowed on this endpoint")
}

func (h *Handler) now() time.Time {
	if h.Clock != nil {
		return h.Clock().UTC()
	}
	return time.Now().UTC()
}

func (h *Handler) logger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.Default()
}

func (h *Handler) clientInfo(r *http.Request) (string, bool) {
	if h.Trust == nil {
		return r.RemoteAddr, false
	}
	info := h.Trust.Resolve(r)
	return info.ClientIP, info.ClientIPTrusted
}

func (h *Handler) pollInterval(ctx context.Context) time.Duration {
	if h.Settings != nil {
		if d := h.Settings.Duration(ctx, "console.pollInterval"); d > 0 {
			return d
		}
	}
	return 5 * time.Second
}

func (h *Handler) pollSeconds(ctx context.Context) int {
	return int(h.pollInterval(ctx).Seconds())
}

func (h *Handler) auditRetention(ctx context.Context) time.Duration {
	if h.Settings != nil {
		return h.Settings.Duration(ctx, "audit.retention")
	}
	return 0
}

func (h *Handler) tunnelHost() string {
	if h.Live != nil {
		return h.Live.DefaultTunnelHost()
	}
	return ""
}

func (h *Handler) cookieSigningKey() []byte {
	if len(h.CookieKey) >= 32 {
		return h.CookieKey
	}
	h.cookieKeyOnce.Do(func() {
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		h.fallbackKey = b
	})
	return h.fallbackKey
}

func (h *Handler) internal(w http.ResponseWriter, r *http.Request, op string, err error) {
	h.logger().ErrorContext(r.Context(), "console operation failed", "op", op, "error", err)
	srverrors.WriteJSON(w, r, http.StatusInternalServerError, srverrors.CodeInternal, "")
}

func (h *Handler) auditForeignRead(ctx context.Context, actor *Actor, ownerID, what string) {
	if actor == nil || actor.Account.ID == ownerID || h.Access == nil {
		return
	}
	if h.foreignReads == nil || !h.foreignReads.shouldRecord(actor.Account.ID, ownerID, what, h.now()) {
		return
	}
	_ = h.Access.RecordAudit(ctx, ownerID, "", "foreign_detail_read", map[string]any{
		"actor_id": actor.Account.ID,
		"detail":   what,
	})
}

func (h *Handler) auditForeignReadOf(ctx context.Context, actor *Actor, conns []exposurecontracts.LiveTunnel, what string) {
	if actor == nil {
		return
	}
	seen := map[string]bool{}
	for _, c := range conns {
		if c.PrincipalID == "" || c.PrincipalID == actor.Account.ID || seen[c.PrincipalID] {
			continue
		}
		seen[c.PrincipalID] = true
		h.auditForeignRead(ctx, actor, c.PrincipalID, what)
	}
}

func (h *Handler) namesOf(ctx context.Context, ids map[string]bool) map[string]string {
	out := map[string]string{}
	if h.Access == nil {
		return out
	}
	for id := range ids {
		if id == "" || id == "*" {
			continue
		}
		if acc, err := h.Access.GetAccount(ctx, id); err == nil {
			out[id] = accountDisplayName(acc)
		}
	}
	return out
}

func accountDisplayName(acc accesscontracts.Account) string {
	if acc.DisplayName != "" {
		return acc.DisplayName
	}
	if acc.Username != "" {
		return acc.Username
	}
	return acc.ID
}

func bearerToken(r *http.Request) string {
	v := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(v) > 7 && strings.EqualFold(v[:7], "Bearer ") {
		return strings.TrimSpace(v[7:])
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxWriteBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "request body: "+err.Error())
		return false
	}
	return true
}
