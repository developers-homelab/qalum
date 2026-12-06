package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// write.go serves the W3 mutations: user lifecycle, credential revocation, and
// closing one live connection.
//
// Three rules run through all of them. Every action is audited with the acting
// principal as well as the affected one (CN-023/ID-058). Nothing here may leave
// the deployment without an administrator (CN-024). And an action that claims
// to have stopped something must have stopped it before it answers -- a
// suspension that returns while the tunnels are still serving is the failure
// ID-057 exists to forbid.

// maxWriteBody bounds a mutation request body. These carry a display name and
// a flag or two.
const maxWriteBody = 8 << 10

// Accounts creates and updates local accounts (ID-012/ID-020).
type Accounts interface {
	CreateOrUpdateAccount(ctx context.Context, username, password, displayName string) (*identity.Principal, error)
	// SetPassword replaces an existing account's password (account.go).
	SetPassword(ctx context.Context, principalID, password string) error
}

// Admin is the mutating half of the identity store. It is a separate interface
// from the read side because these are the operations that need the last-admin
// guard and the audit trail around them.
type Admin interface {
	PrincipalByID(ctx context.Context, id string) (*identity.Principal, error)
	PrincipalByKey(ctx context.Context, issuer, subject string) (*identity.Principal, error)
	UpdatePrincipal(ctx context.Context, p *identity.Principal) error
	SetPrincipalStatus(ctx context.Context, id string, status identity.Status) error
	DeletePrincipal(ctx context.Context, id string) error
	// CountAdmins reports active administrators, for CN-024.
	CountAdmins(ctx context.Context) (int, error)
}

// LiveConnectionRef is what the close path needs to know about a live tunnel:
// whose it is, which credential opened it, and which name it holds.
type LiveConnectionRef struct {
	PrincipalID  string
	CredentialID string
	Prefix       string
}

// Channels closes live Control Channels. Suspension closes every channel of a
// principal's credentials (ID-057); the console close targets one session
// (CN-053).
type Channels interface {
	// CloseSession closes exactly one live tunnel and reports whether it was
	// there to close.
	CloseSession(sessionID string, reason string) bool
	// CloseCredential closes every channel a credential holds.
	CloseCredential(credentialID string, reason string)
	// Lookup resolves a live session, so a close request is checked against
	// what the registry says rather than against a parameter.
	Lookup(sessionID string) (LiveConnectionRef, bool)
	// MarkClosing records why a credential's channels are about to close, and
	// closes nothing. Revocation closes them through TunnelRevoker, which does
	// not know about session rows, so the reason has to be recorded before
	// that happens or the row ends up saying "error" (AUD-002).
	MarkClosing(credentialID, reason string)
}

// PrefixReleaser frees an allocated name outright when its tunnel closes
// (CN-055), instead of holding it for the grace window.
type PrefixReleaser interface {
	ReleaseImmediatelyOnClose(prefix, credentialID string) bool
}

// TunnelKeyLister lists a principal's tunnel credentials. It is a read-only
// view of the key store, kept separate from TunnelRevoker because closing
// tunnels on suspension must not revoke anything -- resume has to restore
// access.
type TunnelKeyLister interface {
	DeviceKeysByPrincipal(ctx context.Context, principalID string) ([]*identity.DeviceKey, error)
	APIKeysByPrincipal(ctx context.Context, principalID string) ([]*identity.APIKey, error)
}

// ConsoleSessions ends browser sessions when an account is suspended or
// deleted (CN-016).
type ConsoleSessions interface {
	RevokeByPrincipal(ctx context.Context, principalID, reason string) (int, error)
	// RevokeOtherSessions is RevokeByPrincipal keeping one session: the one
	// that changed the password.
	RevokeOtherSessions(ctx context.Context, principalID, keepSessionID, reason string) (int, error)
}

// --- users ---

type createUserRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	IsAdmin     bool   `json:"is_admin"`
}

// patchUserRequest uses pointers so "absent" and "false" are different
// requests: PATCH with only a display name must not silently demote an admin.
type patchUserRequest struct {
	DisplayName *string `json:"display_name"`
	IsAdmin     *bool   `json:"is_admin"`
	// Issuer and Subject exist here only to be refused (CN-040/ID-056). They
	// form the identity key, and changing them would reassign every owned
	// resource and every historical audit record to a different person.
	Issuer  *string `json:"issuer"`
	Subject *string `json:"subject"`
}

func (h *Handler) handleCreateUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.Accounts == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"local accounts are disabled on this deployment")
		return
	}
	var req createUserRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Username) == "" || req.Password == "" {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"username and password are required")
		return
	}
	if err := identity.CheckPassword(req.Password); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		return
	}
	// An absent or blank display name falls back to the username; one that is
	// given is held to the rule every other path applies (account.go).
	display := req.Username
	if strings.TrimSpace(req.DisplayName) != "" {
		name, problem := normaliseDisplayName(req.DisplayName)
		if problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
		display = name
	}

	// CreateOrUpdateAccount is idempotent by design (it is also the seeding
	// path), so an existing username would silently become a password reset.
	// Creating a user and resetting one are different intentions, and this
	// endpoint is only the first.
	if taken, err := h.principalByLocalName(r.Context(), req.Username); err != nil {
		h.internal(w, r, "create user", err)
		return
	} else if taken != nil {
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"that username already exists")
		return
	}

	p, err := h.Accounts.CreateOrUpdateAccount(r.Context(), req.Username, req.Password, display)
	if err != nil {
		h.internal(w, r, "create user", err)
		return
	}
	if req.IsAdmin {
		p.IsAdmin = true
		if err := h.Admin.UpdatePrincipal(r.Context(), p); err != nil {
			h.internal(w, r, "create user", err)
			return
		}
	}
	h.auditAction(r.Context(), actor, p, auditPrincipalCreated, map[string]interface{}{
		"username": req.Username,
		"is_admin": req.IsAdmin,
	})
	writeJSON(w, http.StatusCreated, map[string]interface{}{"principal": h.viewWithRoles(r.Context(), p)})
}

func (h *Handler) handlePatchUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	var req patchUserRequest
	if !decodeBody(w, r, &req) {
		return
	}
	// CN-040: name the field rather than ignoring it. A caller who believed
	// they renamed an identity and did not would find out much later.
	for name, present := range map[string]bool{"issuer": req.Issuer != nil, "subject": req.Subject != nil} {
		if present {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
				"field "+name+" is immutable (ID-056): it is the identity key, and changing it would reassign every owned resource and audit record")
			return
		}
	}
	if req.DisplayName == nil && req.IsAdmin == nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"nothing to change: send display_name or is_admin")
		return
	}

	changed := map[string]interface{}{}
	if req.DisplayName != nil {
		// The same rule as the account's own path (account.go): an empty
		// name would show an account made through an identity provider as
		// nobody.
		name, problem := normaliseDisplayName(*req.DisplayName)
		if problem != "" {
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, problem)
			return
		}
		if name != p.DisplayName {
			p.DisplayName = name
			changed["display_name"] = name
		}
	}
	if req.IsAdmin != nil && *req.IsAdmin != p.IsAdmin {
		if !*req.IsAdmin {
			if !h.guardLastAdmin(w, r, p, "demote") {
				return
			}
		}
		p.IsAdmin = *req.IsAdmin
		changed["is_admin"] = *req.IsAdmin
	}
	if len(changed) == 0 {
		// Nothing to write, and nothing to audit: an unchanged update is not
		// an administrative action.
		writeJSON(w, http.StatusOK, map[string]interface{}{"principal": h.viewWithRoles(r.Context(), p)})
		return
	}
	if err := h.Admin.UpdatePrincipal(r.Context(), p); err != nil {
		h.internal(w, r, "modify user", err)
		return
	}
	h.auditAction(r.Context(), actor, p, auditPrincipalModified, changed)
	writeJSON(w, http.StatusOK, map[string]interface{}{"principal": h.viewWithRoles(r.Context(), p)})
}

// handleSuspend implements ID-036/ID-057: immediate across every credential,
// and the channels are closed before this returns.
func (h *Handler) handleSuspend(w http.ResponseWriter, r *http.Request, actor *Actor) {
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if p.Status == identity.StatusSuspended {
		writeJSON(w, http.StatusOK, map[string]interface{}{"principal": viewOf(p), "closed_tunnels": 0})
		return
	}
	if !refuseAwaitingApproval(w, r, p) {
		return
	}
	if !h.guardLastAdmin(w, r, p, "suspend") {
		return
	}
	if err := h.Admin.SetPrincipalStatus(r.Context(), p.ID, identity.StatusSuspended); err != nil {
		h.internal(w, r, "suspend user", err)
		return
	}
	p.Status = identity.StatusSuspended

	// ID-057: suspension that leaves existing tunnels running is not
	// suspension. Credentials are not revoked -- resume has to restore access
	// -- but every channel they hold goes now, and the credential check
	// refuses them from here on because it reads the principal's status.
	closed := h.closeEverything(r.Context(), p.ID, string(identity.CloseReasonRevoked))
	if h.Console != nil {
		if _, err := h.Console.RevokeByPrincipal(r.Context(), p.ID, "suspended"); err != nil {
			h.logger().Error("console sessions not revoked on suspension", "error", err, "principal_id", p.ID)
		}
	}
	// RM-002: a suspended account's Remote pairings end too, and the devices
	// online are told so now. Resuming does not bring them back.
	h.revokeRemoteOf(r.Context(), actor, p.ID, identity.RemoteReasonSuspended)
	h.auditAction(r.Context(), actor, p, auditPrincipalSuspended, map[string]interface{}{
		"closed_tunnels": closed,
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"principal":      viewOf(p),
		"closed_tunnels": closed,
	})
}

func (h *Handler) handleResume(w http.ResponseWriter, r *http.Request, actor *Actor) {
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if p.Status == identity.StatusActive {
		writeJSON(w, http.StatusOK, map[string]interface{}{"principal": h.viewWithRoles(r.Context(), p)})
		return
	}
	if !refuseAwaitingApproval(w, r, p) {
		return
	}
	if err := h.Admin.SetPrincipalStatus(r.Context(), p.ID, identity.StatusActive); err != nil {
		h.internal(w, r, "resume user", err)
		return
	}
	p.Status = identity.StatusActive
	h.auditAction(r.Context(), actor, p, auditPrincipalResumed, nil)
	writeJSON(w, http.StatusOK, map[string]interface{}{"principal": h.viewWithRoles(r.Context(), p)})
}

// refuseAwaitingApproval keeps suspend and resume off an account that is still
// awaiting approval (AUTH-054). Approval needs users:approve and records
// user_approved; resume needs only users:suspend, so letting it turn a pending
// account active -- directly, or after a suspend -- would admit a sign-up
// without either. It reports whether the caller may go on.
func refuseAwaitingApproval(w http.ResponseWriter, r *http.Request, p *identity.Principal) bool {
	if p.Status != identity.StatusPendingApproval {
		return true
	}
	srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
		"this account is awaiting approval; approve or reject it instead")
	return false
}

// handleDeleteUser implements ID-051/ID-052: refuse by default when the
// principal still holds something, list what, and require cascade.
func (h *Handler) handleDeleteUser(w http.ResponseWriter, r *http.Request, actor *Actor) {
	p, ok := h.requirePrincipal(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !h.guardLastAdmin(w, r, p, "delete") {
		return
	}
	// AUTH-061 and ID-051: live tunnels do not block the delete and there is
	// no second flag to pass. The user's tunnels go with the user, now.
	//
	// This used to refuse with 409 and ask for cascade=true. The refusal made
	// a decision that had already been taken into two steps, and the cascade
	// branch is where the 500 lived: it closed the tunnels and then failed to
	// delete the account, leaving the pair in a state no retry could fix.
	closed := h.closeEverything(r.Context(), p.ID, string(identity.CloseReasonRevoked))
	if h.Console != nil {
		if _, err := h.Console.RevokeByPrincipal(r.Context(), p.ID, "deleted"); err != nil {
			h.logger().Error("console sessions not revoked on delete", "error", err, "principal_id", p.ID)
		}
	}
	// RM-002 and RM-071: the devices online are told first; DeletePrincipal
	// then removes the pairings with the account.
	h.revokeRemoteOf(r.Context(), actor, p.ID, identity.RemoteReasonDeleted)
	if err := h.Admin.DeletePrincipal(r.Context(), p.ID); err != nil {
		if errors.Is(err, identity.ErrNotFound) {
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such user")
			return
		}
		h.internal(w, r, "delete user", err)
		return
	}
	// ID-059/AUD-012: the audit event is written after the row is gone, and
	// carries the label snapshot, because that is now the only record of who
	// this was.
	h.auditAction(r.Context(), actor, p, auditPrincipalDeleted, map[string]interface{}{
		"subject":        p.Subject,
		"display_name":   p.DisplayName,
		"closed_tunnels": closed,
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"deleted":        p.ID,
		"closed_tunnels": closed,
	})
}

// --- connections ---

func (h *Handler) handleCloseMyConnection(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.closeConnection(w, r, actor, actor.Principal.ID)
}

func (h *Handler) handleCloseAnyConnection(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.closeConnection(w, r, actor, "")
}

// closeConnection closes exactly one live tunnel (CN-053). requireOwner is the
// principal the caller is allowed to act for, or empty for an administrator.
func (h *Handler) closeConnection(w http.ResponseWriter, r *http.Request, actor *Actor, requireOwner string) {
	sessionID := r.PathValue("session_id")
	if sessionID == "" {
		badParam(w, r, "session_id", "missing")
		return
	}
	if h.Channels == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	ref, ok := h.Channels.Lookup(sessionID)
	if !ok {
		// Not live here. It may be history, or on another node (CN-052) --
		// either way this node has nothing to close.
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no live connection with that session id on this node")
		return
	}
	if requireOwner != "" && ref.PrincipalID != requireOwner {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no live connection with that session id on this node")
		return
	}

	// CN-055: the prefix is freed outright rather than held for the grace
	// window. Marked before the close, so the wire loop's own cleanup performs
	// the release and no other client can take the name while this tunnel is
	// still tearing down.
	released := false
	if h.Prefixes != nil {
		released = h.Prefixes.ReleaseImmediatelyOnClose(ref.Prefix, ref.CredentialID)
	}
	if !h.Channels.CloseSession(sessionID, string(identity.CloseReasonClosedByOwner)) {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no live connection with that session id on this node")
		return
	}
	affected := &identity.Principal{ID: ref.PrincipalID}
	if p, err := h.Admin.PrincipalByID(r.Context(), ref.PrincipalID); err == nil {
		affected = p
	}
	h.auditAction(r.Context(), actor, affected, auditConnectionClosed, map[string]interface{}{
		"session_id":    sessionID,
		"credential_id": ref.CredentialID,
		"prefix":        ref.Prefix,
		"by_owner":      requireOwner != "",
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"closed":          sessionID,
		"reason":          string(identity.CloseReasonClosedByOwner),
		"prefix_released": released,
	})
}

// --- helpers ---

// guardLastAdmin refuses an action that would leave the deployment with no
// active administrator (CN-024). Without it the console can lock everyone out
// of itself, and the only way back is cmd/seedadmin against the database file
// -- which needs filesystem access to the server host.
func (h *Handler) guardLastAdmin(w http.ResponseWriter, r *http.Request, target *identity.Principal, action string) bool {
	if target.Status != identity.StatusActive {
		return true
	}
	if h.Permissions == nil {
		// Fail closed. Without the permission resolver the guard cannot tell
		// whether this is the last way in, and guessing "it is not" is the
		// guess that locks the deployment out of itself.
		srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeInternal,
			"cannot check the last-administrator rule: permissions are unavailable")
		return false
	}

	// The question is not "is this an administrator" but "would anybody still
	// be able to grant roles afterwards" (AUTH-072). Whoever holds
	// roles:assign is the way back in, whatever their role is called.
	perms, err := h.Permissions.PermissionsOf(r.Context(), target.ID)
	if err != nil {
		h.internal(w, r, "resolve target permissions", err)
		return false
	}
	if !perms.Has(identity.PermRolesAssign) {
		return true
	}

	n, err := h.Permissions.CountPrincipalsWithPermission(
		r.Context(), identity.PermRolesAssign, identity.StatusActive)
	if err != nil {
		h.internal(w, r, "count role assigners", err)
		return false
	}
	if n > 1 {
		return true
	}
	srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
		"refusing to "+action+" the last active administrator: the deployment would have no way back in except seedadmin on the server host")
	return false
}

// closeEverything closes every live channel a principal holds and reports how
// many tunnels went. It closes by credential rather than by session so a
// channel that has not yet allocated a prefix -- and so is not in the live
// registry -- goes too.
func (h *Handler) closeEverything(ctx context.Context, principalID, reason string) int {
	if h.Channels == nil {
		return 0
	}
	live := h.live().ByPrincipal(principalID)
	seen := map[string]bool{}
	for _, c := range live {
		if seen[c.CredentialID] {
			continue
		}
		seen[c.CredentialID] = true
		h.Channels.CloseCredential(c.CredentialID, reason)
	}
	// AUTH-061 names both tunnel credentials. The live registry above catches
	// whichever of them registered a prefix; this catches a channel that is up
	// without having registered one yet.
	if h.TunnelKeys != nil {
		if keys, err := h.TunnelKeys.DeviceKeysByPrincipal(ctx, principalID); err == nil {
			for _, k := range keys {
				if seen[k.ID] || k.IsRevoked() {
					continue
				}
				seen[k.ID] = true
				h.Channels.CloseCredential(k.ID, reason)
			}
		} else {
			h.logger().Error("device keys not listed while closing tunnels",
				"error", err, "principal_id", principalID)
		}
		if keys, err := h.TunnelKeys.APIKeysByPrincipal(ctx, principalID); err == nil {
			for _, k := range keys {
				if seen[k.ID] || k.IsRevoked() {
					continue
				}
				seen[k.ID] = true
				h.Channels.CloseCredential(k.ID, reason)
			}
		} else {
			h.logger().Error("api keys not listed while closing tunnels",
				"error", err, "principal_id", principalID)
		}
	}
	return len(live)
}

// principalByLocalName resolves a local username, or nil when it is free.
// ID-012 keys local accounts as issuer="local", subject=username.
func (h *Handler) principalByLocalName(ctx context.Context, username string) (*identity.Principal, error) {
	p, err := h.Admin.PrincipalByKey(ctx, "local", username)
	if errors.Is(err, identity.ErrNotFound) {
		return nil, nil
	}
	return p, err
}

// auditAction records an administrative action with both principals: the one
// affected, and the one who did it (CN-023/ID-058). "Who suspended this
// account" is as necessary as "who was suspended", and a trail with only the
// second answers half the question.
func (h *Handler) auditAction(ctx context.Context, actor *Actor, affected *identity.Principal, event string, detail map[string]interface{}) {
	if h.Sessions == nil || h.Sessions.audit == nil {
		return
	}
	if detail == nil {
		detail = map[string]interface{}{}
	}
	if actor != nil && actor.Principal != nil {
		detail["actor_id"] = actor.Principal.ID
		detail["actor_subject"] = actor.Principal.Subject
		detail["self"] = affected != nil && affected.ID == actor.Principal.ID
	}
	detail["at"] = time.Now().UTC().Format(time.RFC3339)
	affectedID := ""
	if affected != nil {
		affectedID = affected.ID
	}
	if err := h.Sessions.audit.Record(ctx, affectedID, "", event, detail); err != nil {
		h.logger().Error("console action not audited", "event", event, "error", err)
	}
}

// decodeBody reads a bounded JSON body, answering 400 on anything unreadable.
func decodeBody(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxWriteBody))
	// An unknown field is a caller believing they set something. Refusing it
	// is how a typo in "display_name" stops being a silent no-op.
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"request body: "+err.Error())
		return false
	}
	return true
}
