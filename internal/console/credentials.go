package console

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/devicekey"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// credentials.go serves the screens the new authentication design needs: a
// user's device keys and API keys, the sign-ins bound to their account, and
// the queue of device keys waiting for somebody to say yes (AUTH-011,
// AUTH-014, AUTH-023).
//
// Every handler here decides with a permission and the `.any` rule of
// AUTH-073: acting on your own rows needs the bare permission, acting on
// somebody else's needs the wider one. Nothing asks whether the caller is an
// administrator.

// KeyAdmin is the console's view of the two tunnel credentials.
type KeyAdmin interface {
	TunnelKeyLister
	DeviceKeyByID(ctx context.Context, id string) (*identity.DeviceKey, error)
	APIKeyByID(ctx context.Context, id string) (*identity.APIKey, error)
	CreateAPIKey(ctx context.Context, k *identity.APIKey, secretHash string) error
}

// TunnelRevoker revokes a tunnel credential and closes what it holds open,
// immediately (AUTH-032).
type TunnelRevoker interface {
	RevokeDeviceKey(ctx context.Context, id, reason string) error
	RevokeAPIKey(ctx context.Context, id, reason string) error
}

// DeviceApprovals is the approval side of the login flow (AUTH-023).
type DeviceApprovals interface {
	Poll(ctx context.Context, handle string) (*identity.DeviceRegistration, error)
	Approve(ctx context.Context, handle, principalID string) (*identity.Approval, error)
	Reject(ctx context.Context, handle, principalID string) error
	ConfirmationRequired(ctx context.Context, principalID string) (bool, error)
	RegisterDirect(ctx context.Context, principalID string, pub ed25519.PublicKey, hostname, label string) (*identity.DeviceKey, error)
}

// --- device keys ---

type deviceKeyView struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Hostname    string `json:"hostname,omitempty"`
	Label       string `json:"label,omitempty"`
	Fingerprint string `json:"fingerprint"`
	// RegisteredFrom is where the login that made this key came from
	// (AUTH-027): the one thing that tells its owner a key they did not
	// expect apart from one they did.
	RegisteredFrom        string `json:"registered_from,omitempty"`
	RegisteredFromTrusted bool   `json:"registered_from_trusted,omitempty"`
	CreatedAt             string `json:"created_at"`
	LastUsedAt            string `json:"last_used_at,omitempty"`
	RevokedAt             string `json:"revoked_at,omitempty"`
	RevokeReason          string `json:"revoke_reason,omitempty"`
	// Connected is CN-062's "is this the machine in front of me": whether the
	// key holds a live channel on this node right now.
	Connected bool `json:"connected"`
}

func viewOfDeviceKey(k *identity.DeviceKey) deviceKeyView {
	v := deviceKeyView{
		ID: k.ID, Kind: string(identity.KindDeviceKey),
		Hostname: k.Hostname, Label: k.Label,
		Fingerprint:    k.Fingerprint(),
		RegisteredFrom: k.RegisteredFrom, RegisteredFromTrusted: k.RegisteredFromTrusted,
		CreatedAt: k.CreatedAt.UTC().Format(time.RFC3339),
	}
	if !k.LastUsedAt.IsZero() {
		v.LastUsedAt = k.LastUsedAt.UTC().Format(time.RFC3339)
	}
	if k.RevokedAt != nil {
		v.RevokedAt = k.RevokedAt.UTC().Format(time.RFC3339)
		v.RevokeReason = k.RevokeReason
	}
	return v
}

type apiKeyView struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Label        string `json:"label,omitempty"`
	CreatedAt    string `json:"created_at"`
	LastUsedAt   string `json:"last_used_at,omitempty"`
	RevokedAt    string `json:"revoked_at,omitempty"`
	RevokeReason string `json:"revoke_reason,omitempty"`
	// Connected says whether the key holds a live channel on this node, for
	// the same reason a device key does (CN-062).
	Connected bool `json:"connected"`
}

func viewOfAPIKey(k *identity.APIKey) apiKeyView {
	v := apiKeyView{
		ID: k.ID, Kind: string(identity.KindAPIKey), Label: k.Label,
		CreatedAt: k.CreatedAt.UTC().Format(time.RFC3339),
	}
	if !k.LastUsedAt.IsZero() {
		v.LastUsedAt = k.LastUsedAt.UTC().Format(time.RFC3339)
	}
	if k.RevokedAt != nil {
		v.RevokedAt = k.RevokedAt.UTC().Format(time.RFC3339)
		v.RevokeReason = k.RevokeReason
	}
	return v
}

func (h *Handler) handleMyDeviceKeys(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.listDeviceKeys(w, r, actor, actor.Principal.ID)
}

func (h *Handler) handleUserDeviceKeys(w http.ResponseWriter, r *http.Request, actor *Actor) {
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.listDeviceKeys(w, r, actor, p.ID)
}

func (h *Handler) listDeviceKeys(w http.ResponseWriter, r *http.Request, actor *Actor, ownerID string) {
	if h.Keys == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !h.allow(w, r, actor, identity.PermDeviceKeysRead, ownerID) {
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Keys.DeviceKeysByPrincipal(r.Context(), ownerID)
	if err != nil {
		h.internal(w, r, "list device keys", err)
		return
	}
	// Newest first, as the store reads them: the key a login just made is on
	// the first page, which is where the device approval page looks for it.
	keys, next, err := pageOf(all, func(k *identity.DeviceKey) sortKey {
		return sortKey{at: stampKey(k.CreatedAt), id: k.ID}
	}, true, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	out := make([]deviceKeyView, 0, len(keys))
	for _, k := range keys {
		v := viewOfDeviceKey(k)
		v.Connected = h.live().HasChannelFor(k.ID)
		out = append(out, v)
	}
	h.auditForeignRead(r.Context(), actor, ownerID, "device_keys")
	writeJSON(w, http.StatusOK, map[string]interface{}{"device_keys": out, "next_cursor": next})
}

func (h *Handler) handleRevokeMyDeviceKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.revokeDeviceKey(w, r, actor, actor.Principal.ID)
}

func (h *Handler) handleRevokeUserDeviceKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.revokeDeviceKey(w, r, actor, p.ID)
}

func (h *Handler) revokeDeviceKey(w http.ResponseWriter, r *http.Request, actor *Actor, ownerID string) {
	if h.Keys == nil || h.TunnelAuth == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	h.revokeTunnelKey(w, r, actor, ownerID, identity.KindDeviceKey, identity.PermDeviceKeysRevoke,
		func(ctx context.Context, id string) (string, bool, error) {
			k, err := h.Keys.DeviceKeyByID(ctx, id)
			if err != nil {
				return "", false, err
			}
			return k.PrincipalID, k.IsRevoked(), nil
		},
		h.TunnelAuth.RevokeDeviceKey)
}

// --- API keys ---

func (h *Handler) handleMyAPIKeys(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.listAPIKeys(w, r, actor, actor.Principal.ID)
}

func (h *Handler) handleUserAPIKeys(w http.ResponseWriter, r *http.Request, actor *Actor) {
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.listAPIKeys(w, r, actor, p.ID)
}

func (h *Handler) listAPIKeys(w http.ResponseWriter, r *http.Request, actor *Actor, ownerID string) {
	if h.Keys == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !h.allow(w, r, actor, identity.PermAPIKeysRead, ownerID) {
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Keys.APIKeysByPrincipal(r.Context(), ownerID)
	if err != nil {
		h.internal(w, r, "list api keys", err)
		return
	}
	keys, next, err := pageOf(all, func(k *identity.APIKey) sortKey {
		return sortKey{at: stampKey(k.CreatedAt), id: k.ID}
	}, true, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	out := make([]apiKeyView, 0, len(keys))
	for _, k := range keys {
		v := viewOfAPIKey(k)
		v.Connected = h.live().HasChannelFor(k.ID)
		out = append(out, v)
	}
	h.auditForeignRead(r.Context(), actor, ownerID, "api_keys")
	writeJSON(w, http.StatusOK, map[string]interface{}{"api_keys": out, "next_cursor": next})
}

type createAPIKeyRequest struct {
	Label string `json:"label"`
}

func (h *Handler) handleCreateAPIKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Keys == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	var req createAPIKeyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	secret, hash, err := identity.NewAPIKeySecret()
	if err != nil {
		h.internal(w, r, "mint api key", err)
		return
	}
	id, err := randomID()
	if err != nil {
		h.internal(w, r, "create api key", err)
		return
	}
	key := &identity.APIKey{
		ID:          id,
		PrincipalID: actor.Principal.ID,
		Label:       req.Label,
		CreatedAt:   time.Now().UTC(),
	}
	if err := h.Keys.CreateAPIKey(r.Context(), key, hash); err != nil {
		h.internal(w, r, "create api key", err)
		return
	}
	h.auditAction(r.Context(), actor, actor.Principal, auditAPIKeyCreated, map[string]interface{}{
		"api_key_id": key.ID,
		"label":      key.Label,
	})
	// AUTH-005: the plaintext is returned here and never again. The response
	// says so, because a client that does not know this stores nothing and
	// the user has to make a second key.
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"api_key": viewOfAPIKey(key),
		"secret":  secret,
		"notice":  "this secret is shown once and is not recoverable; store it now",
	})
}

func (h *Handler) handleRevokeMyAPIKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.revokeAPIKey(w, r, actor, actor.Principal.ID)
}

func (h *Handler) handleRevokeUserAPIKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.revokeAPIKey(w, r, actor, p.ID)
}

func (h *Handler) revokeAPIKey(w http.ResponseWriter, r *http.Request, actor *Actor, ownerID string) {
	if h.Keys == nil || h.TunnelAuth == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	h.revokeTunnelKey(w, r, actor, ownerID, identity.KindAPIKey, identity.PermAPIKeysRevoke,
		func(ctx context.Context, id string) (string, bool, error) {
			k, err := h.Keys.APIKeyByID(ctx, id)
			if err != nil {
				return "", false, err
			}
			return k.PrincipalID, k.IsRevoked(), nil
		},
		h.TunnelAuth.RevokeAPIKey)
}

// revokeTunnelKey revokes one of ownerID's tunnel credentials and closes what
// it holds open, immediately (AUTH-032).
//
// ownerID comes from the session on a /me route and from the path on an admin
// one, never from the key (CN-022). A key that belongs to somebody else is
// answered as absent on both: neither route confirms an id somebody guessed,
// and the admin route cannot reach one user's key through another user's path.
func (h *Handler) revokeTunnelKey(
	w http.ResponseWriter, r *http.Request, actor *Actor, ownerID string,
	kind identity.CredentialKind, perm identity.Permission,
	lookup func(ctx context.Context, id string) (owner string, revoked bool, err error),
	revoke func(ctx context.Context, id, reason string) error,
) {
	reason, ok := revokeReason(w, r)
	if !ok {
		return
	}
	id := r.PathValue("key_id")
	owner, revoked, err := lookup(r.Context(), id)
	if err == nil && owner != ownerID {
		err = identity.ErrNotFound
	}
	if err != nil {
		h.notFoundOrInternal(w, r, "revoke "+string(kind), err, "no such "+kindNoun(kind))
		return
	}
	if !h.allow(w, r, actor, perm, ownerID) {
		return
	}
	// CN-061: the row stays, so revoking it again changes nothing and is not
	// recorded as if it had.
	if revoked {
		writeJSON(w, http.StatusOK, map[string]interface{}{"revoked": id, "already": true})
		return
	}
	// Recorded before the revoke, because the revoke is what closes the
	// channels: afterwards the wire loop has already filed its own guess, and
	// the session row said "error" for a key somebody revoked (AUD-002).
	if h.Channels != nil {
		h.Channels.MarkClosing(id, string(identity.CloseReasonRevoked))
	}
	if err := revoke(r.Context(), id, reason); err != nil {
		h.internal(w, r, "revoke "+string(kind), err)
		return
	}
	h.auditCredential(r.Context(), actor, ownerID, id, string(kind), reason)
	if kind == identity.KindDeviceKey {
		// RM-013: the Remote pairing this key started ends with it.
		h.revokeRemoteForKey(r.Context(), actor, id)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"revoked": id})
}

// defaultRevokeReason is what a revocation records when the caller gave none,
// which is every caller that predates the optional body.
const defaultRevokeReason = "revoked from the console"

// maxRevokeReason bounds a stated reason, in characters: it is a sentence for
// the next person reading the key list and the audit trail, not a document.
const maxRevokeReason = 200

// revokeRequest is the optional body of a revocation. The reason travels in
// the body rather than the query string, because a query string lands in
// access logs and a reason may name a person or an incident.
type revokeRequest struct {
	Reason *string `json:"reason"`
}

// revokeReason reads the reason a revocation states, or the default when the
// body is empty or names none. It answers 400 itself and reports whether the
// request may continue.
func revokeReason(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWriteBody))
	if err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "request body: "+err.Error())
		return "", false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return defaultRevokeReason, true
	}
	var req revokeRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "request body: "+err.Error())
		return "", false
	}
	if req.Reason == nil || strings.TrimSpace(*req.Reason) == "" {
		return defaultRevokeReason, true
	}
	reason := strings.TrimSpace(*req.Reason)
	if utf8.RuneCountInString(reason) > maxRevokeReason {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			fmt.Sprintf("reason: at most %d characters", maxRevokeReason))
		return "", false
	}
	// A control character in a reason is a line break or an escape sequence
	// waiting for whoever reads the audit export in a terminal.
	if strings.IndexFunc(reason, unicode.IsControl) >= 0 {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"reason: control characters are not allowed")
		return "", false
	}
	return reason, true
}

// kindNoun is how a 404 names the credential the caller asked about.
func kindNoun(kind identity.CredentialKind) string {
	if kind == identity.KindAPIKey {
		return "API key"
	}
	return "device key"
}

// --- external identities (AUTH-041, AUTH-051) ---

type identityView struct {
	ID     string `json:"id"`
	Issuer string `json:"issuer"`
	// Provider is the display name of the provider with this issuer, which is
	// how a person recognises where they signed in; the issuer is a URL they
	// never chose. Absent when no configured provider has the issuer any more.
	Provider  string `json:"provider,omitempty"`
	Subject   string `json:"subject"`
	Email     string `json:"email,omitempty"`
	CreatedAt string `json:"created_at"`
}

func (h *Handler) handleMyIdentities(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Identities == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Identities.IdentitiesByPrincipal(r.Context(), actor.Principal.ID)
	if err != nil {
		h.internal(w, r, "list identities", err)
		return
	}
	bound, next, err := pageOf(all, func(e *identity.ExternalIdentity) sortKey {
		return sortKey{at: stampKey(e.CreatedAt), id: e.ID}
	}, true, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	provider := h.providerNamer(r.Context())
	out := make([]identityView, 0, len(bound))
	for _, e := range bound {
		v := identityView{
			ID: e.ID, Issuer: e.Issuer, Provider: provider(e.Issuer), Subject: e.Subject,
			CreatedAt: e.CreatedAt.UTC().Format(time.RFC3339),
		}
		// ID-011: an address the provider did not verify is not shown next to
		// a name, because that is an impersonation aid.
		if e.EmailVerified {
			v.Email = e.Email
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"identities": out, "next_cursor": next})
}

func (h *Handler) handleUnbindIdentity(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Users == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	hasPassword := h.principalHasPassword(r.Context(), actor.Principal)
	err := h.Users.Unbind(r.Context(), actor.Principal.ID, r.PathValue("id"), hasPassword)
	if err != nil {
		if errors.Is(err, identity.ErrNotFound) {
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such sign-in")
			return
		}
		// The refusal to unbind the last sign-in of a password-less account is
		// a conflict, not a server fault, and the message says why.
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		return
	}
	h.auditAction(r.Context(), actor, actor.Principal, auditIdentityUnbound, map[string]interface{}{
		"identity_id": r.PathValue("id"),
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{"unbound": r.PathValue("id")})
}

// --- the device-key approval queue (AUTH-023) ---

type pendingDeviceView struct {
	Handle      string `json:"handle"`
	Status      string `json:"status"`
	Hostname    string `json:"hostname,omitempty"`
	Label       string `json:"label,omitempty"`
	Fingerprint string `json:"fingerprint"`
	// ClientAddress is where `qalum login` ran; ViewerAddress is where the
	// person looking at the page is. Both come from the same resolver, so a
	// difference is real (AUTH-025). Sameness is not shown as reassurance: two
	// requests through an unconfigured proxy both look like the proxy.
	ClientAddress        string `json:"client_address,omitempty"`
	ClientAddressTrusted bool   `json:"client_address_trusted"`
	ViewerAddress        string `json:"viewer_address,omitempty"`
	// ConfirmationRequired says that approving as this account will show a
	// code to type into the CLI rather than finishing the login (AUTH-026).
	ConfirmationRequired bool   `json:"confirmation_required"`
	CreatedAt            string `json:"created_at"`
	ExpiresAt            string `json:"expires_at"`
}

// requireBrowser refuses a request signed with a device key (AUTH-100) on the
// endpoints that bring device keys into being. Approving a login is a person
// at a browser deciding about a machine; a key that could approve or paste in
// further keys would let one phished key mint others -- which the "revoke
// now" of AUTH-027 would then leave behind -- and would receive the AUTH-026
// code meant for that person.
func (h *Handler) requireBrowser(w http.ResponseWriter, r *http.Request, actor *Actor) bool {
	if actor.Session != nil {
		return true
	}
	srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
		"approve and register device keys from the console in a browser")
	return false
}

// handlePendingDevice shows the one registration a login URL names.
//
// There is no list. The registration endpoint takes no credential, so until a
// person approves it the only thing tying a pending key to anybody is the URL
// its machine printed, and the handle in that URL is also what approves it.
// Listing pending registrations to every signed-in user handed each of them
// every stranger's machine to approve into their own account, or to reject.
//
// A registration waiting for its confirmation code is shown only to the
// person who approved it, so they can still cancel it after a reload. The code
// is not shown again: it is not stored.
func (h *Handler) handlePendingDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.DeviceLogin == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !h.requireBrowser(w, r, actor) {
		return
	}
	reg, err := h.DeviceLogin.Poll(r.Context(), r.PathValue("handle"))
	if err != nil && !errors.Is(err, identity.ErrNotFound) {
		h.internal(w, r, "read pending device key", err)
		return
	}
	// Unknown, decided and expired are one answer: there is nothing here to
	// approve, and the machine has to run login again either way.
	visible := err == nil && (reg.Status == identity.RegistrationPending ||
		reg.Status == identity.RegistrationAwaitingConfirmation && reg.DecidedBy == actor.Principal.ID)
	if !visible {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no registration is waiting under this link; run qalum login again")
		return
	}
	confirm, err := h.DeviceLogin.ConfirmationRequired(r.Context(), actor.Principal.ID)
	if err != nil {
		h.internal(w, r, "read device-login confirmation setting", err)
		return
	}
	viewer, _ := h.clientInfo(r)
	writeJSON(w, http.StatusOK, map[string]interface{}{"pending": pendingDeviceView{
		Handle: reg.Handle, Status: string(reg.Status), Hostname: reg.Hostname, Label: reg.Label,
		// The fingerprint is how the person approving checks that the key is
		// the one their machine printed.
		Fingerprint:          identity.Fingerprint(reg.PublicKey),
		ClientAddress:        reg.ClientAddress,
		ClientAddressTrusted: reg.ClientAddressTrusted,
		ViewerAddress:        viewer,
		ConfirmationRequired: confirm,
		CreatedAt:            reg.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt:            reg.ExpiresAt.UTC().Format(time.RFC3339),
	}})
}

func (h *Handler) handleApproveDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.DeviceLogin == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !h.requireBrowser(w, r, actor) {
		return
	}
	handle := r.PathValue("handle")
	approval, err := h.DeviceLogin.Approve(r.Context(), handle, actor.Principal.ID)
	if err != nil {
		h.deviceDecisionError(w, r, "approve device key", err)
		return
	}
	reg := approval.Registration
	approvedFrom, _ := h.clientInfo(r)
	detail := map[string]interface{}{
		"fingerprint":             identity.Fingerprint(reg.PublicKey),
		"hostname":                reg.Hostname,
		"registered_from":         reg.ClientAddress,
		"registered_from_trusted": reg.ClientAddressTrusted,
		"approved_from":           approvedFrom,
	}
	if approval.Key == nil {
		// AUTH-026: nothing exists yet. The code goes to the person who
		// approved, once; the audit records that one was issued, not what it
		// was.
		h.auditAction(r.Context(), actor, actor.Principal, auditDeviceKeyConfirmationIssued, detail)
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"confirmation_code": approval.ConfirmationCode,
			"expires_at":        reg.ExpiresAt.UTC().Format(time.RFC3339),
		})
		return
	}
	detail["device_key_id"] = approval.Key.ID
	h.auditAction(r.Context(), actor, actor.Principal, auditDeviceKeyApproved, detail)
	writeJSON(w, http.StatusOK, map[string]interface{}{"device_key": viewOfDeviceKey(approval.Key)})
}

func (h *Handler) handleRejectDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.DeviceLogin == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !h.requireBrowser(w, r, actor) {
		return
	}
	handle := r.PathValue("handle")
	if err := h.DeviceLogin.Reject(r.Context(), handle, actor.Principal.ID); err != nil {
		h.deviceDecisionError(w, r, "reject device key", err)
		return
	}
	h.auditAction(r.Context(), actor, actor.Principal, auditDeviceKeyRejected, map[string]interface{}{
		"handle": handle,
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{"rejected": handle})
}

type manualDeviceRequest struct {
	PublicKey string `json:"public_key"`
	Hostname  string `json:"hostname"`
	Label     string `json:"label"`
}

// handleManualDevice is AUTH-014: a person pastes a public key for a machine
// that can neither open a browser nor copy a URL out of one. There is no
// pending step, because the person doing the pasting is already authenticated
// and there is nobody else to ask.
func (h *Handler) handleManualDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.DeviceLogin == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if !h.requireBrowser(w, r, actor) {
		return
	}
	var req manualDeviceRequest
	if !decodeBody(w, r, &req) {
		return
	}
	pub, err := devicekey.DecodePublicKey(req.PublicKey)
	if err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		return
	}
	key, err := h.DeviceLogin.RegisterDirect(r.Context(), actor.Principal.ID, pub, req.Hostname, req.Label)
	if err != nil {
		if errors.Is(err, identity.ErrAlreadyExists) {
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
			return
		}
		h.internal(w, r, "register device key", err)
		return
	}
	h.auditAction(r.Context(), actor, actor.Principal, auditDeviceKeyApproved, map[string]interface{}{
		"device_key_id": key.ID,
		"fingerprint":   key.Fingerprint(),
		"hostname":      key.Hostname,
		"manual":        true,
	})
	writeJSON(w, http.StatusCreated, map[string]interface{}{"device_key": viewOfDeviceKey(key)})
}

func (h *Handler) deviceDecisionError(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, identity.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such pending registration")
	case errors.Is(err, identity.ErrRegistrationExpired):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"that registration has expired; run login again on the machine")
	case errors.Is(err, identity.ErrRegistrationDecided):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"that registration has already been decided")
	case errors.Is(err, identity.ErrAlreadyExists):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
	default:
		h.internal(w, r, what, err)
	}
}

// --- shared helpers ---

// allow applies the `.any` rule of AUTH-073 and writes the refusal itself, so
// a handler is one line rather than five.
func (h *Handler) allow(
	w http.ResponseWriter, r *http.Request, actor *Actor,
	perm identity.Permission, ownerID string,
) bool {
	if actor.CanActOn(perm, ownerID) {
		return true
	}
	want := perm
	if actor.Principal == nil || actor.Principal.ID != ownerID {
		want = perm.Any()
	}
	srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden,
		"this action requires the "+string(want)+" permission")
	return false
}

func (h *Handler) notFoundOrInternal(w http.ResponseWriter, r *http.Request, what string, err error, msg string) {
	if errors.Is(err, identity.ErrNotFound) {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, msg)
		return
	}
	h.internal(w, r, what, err)
}

// principalHasPassword reports whether an account can still be logged into
// after its last sign-in is unbound.
func (h *Handler) principalHasPassword(ctx context.Context, p *identity.Principal) bool {
	if h.Passwords == nil || p == nil {
		return false
	}
	has, err := h.Passwords.HasPassword(ctx, p.ID)
	if err != nil {
		h.logger().Error("password presence not resolved", "error", err, "principal_id", p.ID)
		// Fail towards refusing the unbind: leaving an account reachable is
		// recoverable, locking one out is a support ticket.
		return false
	}
	return has
}

// PasswordPresence answers whether an account has a local password, which is
// what decides whether its last external sign-in may be unbound.
type PasswordPresence interface {
	HasPassword(ctx context.Context, principalID string) (bool, error)
}

// auditCredential records one credential revocation with both the acting and
// the affected principal (ID-058), and the reason it was revoked for.
func (h *Handler) auditCredential(ctx context.Context, actor *Actor, ownerID, credentialID, kind, reason string) {
	h.auditAction(ctx, actor, &identity.Principal{ID: ownerID}, auditCredentialRevoked, map[string]interface{}{
		"credential_id":   credentialID,
		"credential_kind": kind,
		"owner_id":        ownerID,
		"reason":          reason,
	})
}

// auditForeignRead records an administrator reading somebody else's detail
// (CN-083). Reading your own rows records nothing: the trail is about the
// exercise of a power over another person, and a row per self-read would bury
// the ones that matter.
//
// CN-083 also requires deduplication by actor, subject and time window. A
// console that polls a detail screen every few seconds would otherwise write
// one row per poll, and the trail would be unreadable exactly where it is most
// needed.
func (h *Handler) auditForeignRead(ctx context.Context, actor *Actor, ownerID, what string) {
	if actor == nil || actor.Principal == nil || actor.Principal.ID == ownerID {
		return
	}
	if h.foreignReads == nil || !h.foreignReads.shouldRecord(actor.Principal.ID, ownerID, what, time.Now()) {
		return
	}
	h.auditAction(ctx, actor, &identity.Principal{ID: ownerID}, auditForeignDetailRead, map[string]interface{}{
		"subject_id": ownerID,
		"detail":     what,
	})
}

// auditForeignReadOf records a read of a list that covers other people
// (CN-083). One row per subject actually in the view, deduplicated by the same
// window as a single read -- a live table that refreshes every few seconds
// must not write a row per person per refresh.
func (h *Handler) auditForeignReadOf(ctx context.Context, actor *Actor, conns []Connection, what string) {
	if actor == nil || actor.Principal == nil {
		return
	}
	seen := map[string]bool{}
	for _, c := range conns {
		if c.PrincipalID == "" || c.PrincipalID == actor.Principal.ID || seen[c.PrincipalID] {
			continue
		}
		seen[c.PrincipalID] = true
		h.auditForeignRead(ctx, actor, c.PrincipalID, what)
	}
}
