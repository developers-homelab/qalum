package console

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
)

const (
	defaultRevokeReason = "revoked from the console"
	maxRevokeReason     = 200
)

type deviceKeyView struct {
	ID                    string `json:"id"`
	Kind                  string `json:"kind"`
	Hostname              string `json:"hostname,omitempty"`
	Label                 string `json:"label,omitempty"`
	Fingerprint           string `json:"fingerprint"`
	RegisteredFrom        string `json:"registered_from,omitempty"`
	RegisteredFromTrusted bool   `json:"registered_from_trusted,omitempty"`
	CreatedAt             string `json:"created_at"`
	LastUsedAt            string `json:"last_used_at,omitempty"`
	RevokedAt             string `json:"revoked_at,omitempty"`
	RevokeReason          string `json:"revoke_reason,omitempty"`
	Connected             bool   `json:"connected"`
}

func (h *Handler) viewOfDeviceKey(k accesscontracts.DeviceKey) deviceKeyView {
	v := deviceKeyView{
		ID:                    k.ID,
		Kind:                  "device_key",
		Hostname:              k.Hostname,
		Label:                 k.Label,
		Fingerprint:           k.Fingerprint,
		RegisteredFrom:        k.RegisteredFrom,
		RegisteredFromTrusted: k.RegisteredFromTrusted,
		CreatedAt:             k.CreatedAt.UTC().Format(time.RFC3339),
	}
	if k.LastUsedAt != nil {
		v.LastUsedAt = k.LastUsedAt.UTC().Format(time.RFC3339)
	}
	if k.RevokedAt != nil {
		v.RevokedAt = k.RevokedAt.UTC().Format(time.RFC3339)
		v.RevokeReason = k.RevokeReason
	}
	if h.Live != nil {
		v.Connected = h.Live.HasChannelFor(k.ID)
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
	Connected    bool   `json:"connected"`
}

func (h *Handler) viewOfAPIKey(k accesscontracts.APIKey) apiKeyView {
	v := apiKeyView{
		ID:        k.ID,
		Kind:      "api_key",
		Label:     k.Name,
		CreatedAt: k.CreatedAt.UTC().Format(time.RFC3339),
	}
	if k.LastUsedAt != nil {
		v.LastUsedAt = k.LastUsedAt.UTC().Format(time.RFC3339)
	}
	if k.RevokedAt != nil {
		v.RevokedAt = k.RevokedAt.UTC().Format(time.RFC3339)
		v.RevokeReason = k.RevokeReason
	}
	if h.Live != nil {
		v.Connected = h.Live.HasChannelFor(k.ID)
	}
	return v
}

type identityView struct {
	ID        string `json:"id"`
	Issuer    string `json:"issuer"`
	Provider  string `json:"provider,omitempty"`
	Subject   string `json:"subject"`
	Email     string `json:"email,omitempty"`
	CreatedAt string `json:"created_at"`
}

// --- Device Keys ---

func (h *Handler) handleMyDeviceKeys(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.listDeviceKeys(w, r, actor, actor.Account.ID)
}

func (h *Handler) handleUserDeviceKeys(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.listDeviceKeys(w, r, actor, acc.ID)
}

func (h *Handler) listDeviceKeys(w http.ResponseWriter, r *http.Request, actor *Actor, ownerID string) {
	if !h.allow(w, r, actor, foundation.PermDeviceKeysRead, ownerID) {
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Access.ListDeviceKeys(r.Context(), actor.Account.ID, ownerID)
	if err != nil {
		h.internal(w, r, "list device keys", err)
		return
	}
	keys, next, err := pageOf(all, func(k accesscontracts.DeviceKey) sortKey {
		return sortKey{at: stampKey(k.CreatedAt), id: k.ID}
	}, true, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	out := make([]deviceKeyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, h.viewOfDeviceKey(k))
	}
	h.auditForeignRead(r.Context(), actor, ownerID, "device_keys")
	writeJSON(w, http.StatusOK, map[string]any{"device_keys": out, "next_cursor": next})
}

func (h *Handler) handleRevokeMyDeviceKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.revokeDeviceKey(w, r, actor, actor.Account.ID)
}

func (h *Handler) handleRevokeUserDeviceKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.revokeDeviceKey(w, r, actor, acc.ID)
}

func (h *Handler) revokeDeviceKey(w http.ResponseWriter, r *http.Request, actor *Actor, ownerID string) {
	reason, ok := revokeReason(w, r)
	if !ok {
		return
	}
	if !h.allow(w, r, actor, foundation.PermDeviceKeysRevoke, ownerID) {
		return
	}
	keyID := r.PathValue("key_id")
	already, err := h.Access.RevokeDeviceKey(r.Context(), actor.Account.ID, ownerID, keyID, reason)
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such device key")
		case errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "you do not have permission to revoke this device key")
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		default:
			h.internal(w, r, "revoke device key", err)
		}
		return
	}
	if already {
		writeJSON(w, http.StatusOK, map[string]any{"revoked": keyID, "already": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": keyID})
}

// --- API Keys ---

func (h *Handler) handleMyAPIKeys(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.listAPIKeys(w, r, actor, actor.Account.ID)
}

func (h *Handler) handleUserAPIKeys(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.listAPIKeys(w, r, actor, acc.ID)
}

func (h *Handler) listAPIKeys(w http.ResponseWriter, r *http.Request, actor *Actor, ownerID string) {
	if !h.allow(w, r, actor, foundation.PermAPIKeysRead, ownerID) {
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.Access.ListAPIKeys(r.Context(), actor.Account.ID, ownerID)
	if err != nil {
		h.internal(w, r, "list api keys", err)
		return
	}
	keys, next, err := pageOf(all, func(k accesscontracts.APIKey) sortKey {
		return sortKey{at: stampKey(k.CreatedAt), id: k.ID}
	}, true, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	out := make([]apiKeyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, h.viewOfAPIKey(k))
	}
	h.auditForeignRead(r.Context(), actor, ownerID, "api_keys")
	writeJSON(w, http.StatusOK, map[string]any{"api_keys": out, "next_cursor": next})
}

type createAPIKeyRequest struct {
	Label string `json:"label"`
	Name  string `json:"name"`
}

func (h *Handler) handleCreateAPIKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	var req createAPIKeyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = strings.TrimSpace(req.Name)
	}
	if label == "" {
		label = "api-key"
	}
	issued, err := h.Access.CreateAPIKey(r.Context(), actor.Account.ID, label, nil)
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "creating an API key requires the apikeys:create and tunnels:read permissions")
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		default:
			h.internal(w, r, "create api key", err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"api_key": h.viewOfAPIKey(issued.Key),
		"secret":  issued.Secret,
		"notice":  "this secret is shown once and is not recoverable; store it now",
	})
}

func (h *Handler) handleRevokeMyAPIKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	h.revokeAPIKey(w, r, actor, actor.Account.ID)
}

func (h *Handler) handleRevokeUserAPIKey(w http.ResponseWriter, r *http.Request, actor *Actor) {
	acc, ok := h.requireAccount(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	h.revokeAPIKey(w, r, actor, acc.ID)
}

func (h *Handler) revokeAPIKey(w http.ResponseWriter, r *http.Request, actor *Actor, ownerID string) {
	reason, ok := revokeReason(w, r)
	if !ok {
		return
	}
	if !h.allow(w, r, actor, foundation.PermAPIKeysRevoke, ownerID) {
		return
	}
	keyID := r.PathValue("key_id")
	already, err := h.Access.RevokeAPIKey(r.Context(), actor.Account.ID, ownerID, keyID, reason)
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such API key")
		case errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "you do not have permission to revoke this API key")
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		default:
			h.internal(w, r, "revoke api key", err)
		}
		return
	}
	if already {
		writeJSON(w, http.StatusOK, map[string]any{"revoked": keyID, "already": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": keyID})
}

type revokeRequest struct {
	Reason *string `json:"reason"`
}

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
	if strings.IndexFunc(reason, unicode.IsControl) >= 0 {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"reason: control characters are not allowed")
		return "", false
	}
	return reason, true
}

// --- External Identities ---

func (h *Handler) handleMyIdentities(w http.ResponseWriter, r *http.Request, actor *Actor) {
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	links, err := h.Access.ListAccountOIDCLinks(r.Context(), actor.Account.ID, actor.Account.ID)
	if err != nil {
		h.internal(w, r, "list identities", err)
		return
	}
	page, next, err := pageOf(links, func(l accesscontracts.OIDCLinkInfo) sortKey {
		return sortKey{at: stampKey(l.LinkedAt), id: l.ProviderID + ":" + l.ExternalSubject}
	}, true, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	provMap := h.providerMetaMap(r.Context())
	out := make([]identityView, 0, len(page))
	for _, l := range page {
		pm := provMap[l.ProviderID]
		issuer := l.Issuer
		if issuer == "" {
			issuer = pm.Issuer
		}
		email := ""
		if l.EmailVerified {
			email = l.Email
		}
		out = append(out, identityView{
			ID:        l.ProviderID + ":" + l.ExternalSubject,
			Issuer:    issuer,
			Provider:  pm.DisplayName,
			Subject:   l.ExternalSubject,
			Email:     email,
			CreatedAt: l.LinkedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"identities": out, "next_cursor": next})
}

func (h *Handler) handleUnbindIdentity(w http.ResponseWriter, r *http.Request, actor *Actor) {
	rawID := r.PathValue("id")
	providerID, subject, ok := strings.Cut(rawID, ":")
	if !ok || providerID == "" || subject == "" {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such sign-in")
		return
	}
	if err := h.Access.UnbindAccountOIDCLink(r.Context(), actor.Account.ID, actor.Account.ID, providerID, subject); err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "invalid external subject")
		case errors.Is(err, accesscontracts.ErrNotFound):
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such sign-in")
		case errors.Is(err, accesscontracts.ErrConflict):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		default:
			h.internal(w, r, "unbind identity", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unbound": rawID})
}

// --- Device Approval Queue & Manual Import ---

type pendingDeviceView struct {
	Handle               string `json:"handle"`
	Status               string `json:"status"`
	Hostname             string `json:"hostname,omitempty"`
	Label                string `json:"label,omitempty"`
	Fingerprint          string `json:"fingerprint"`
	ClientAddress        string `json:"client_address,omitempty"`
	ClientAddressTrusted bool   `json:"client_address_trusted"`
	ViewerAddress        string `json:"viewer_address,omitempty"`
	ConfirmationRequired bool   `json:"confirmation_required"`
	CreatedAt            string `json:"created_at"`
	ExpiresAt            string `json:"expires_at"`
}

func (h *Handler) handlePendingDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if !h.requireBrowser(w, r, actor) {
		return
	}
	enr, err := h.Access.GetDeviceEnrollmentForViewer(r.Context(), actor.Account.ID, r.PathValue("handle"))
	if err != nil {
		if errors.Is(err, accesscontracts.ErrNotFound) {
			srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
				"no registration is waiting under this link; run qalum login again")
			return
		}
		h.internal(w, r, "read pending device key", err)
		return
	}
	visible := enr.Status == "pending" || (enr.Status == "awaiting_confirmation" && enr.ApprovedOwnerID == actor.Account.ID)
	if !visible {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound,
			"no registration is waiting under this link; run qalum login again")
		return
	}
	confirm := false
	if h.Settings != nil {
		if v, err := h.Settings.DeviceLoginConfirmationRequired(r.Context(), actor.Account.ID); err == nil {
			confirm = v
		}
	}
	viewer, _ := h.clientInfo(r)
	writeJSON(w, http.StatusOK, map[string]any{"pending": pendingDeviceView{
		Handle:               enr.Handle,
		Status:               enr.Status,
		Hostname:             enr.Hostname,
		Label:                enr.Label,
		Fingerprint:          enr.Fingerprint,
		ClientAddress:        enr.RegisteredFrom,
		ClientAddressTrusted: enr.RegisteredFromTrusted,
		ViewerAddress:        viewer,
		ConfirmationRequired: confirm,
		CreatedAt:            enr.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt:            enr.ExpiresAt.UTC().Format(time.RFC3339),
	}})
}

func (h *Handler) handleApproveDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if !h.requireBrowser(w, r, actor) {
		return
	}
	handle := r.PathValue("handle")
	res, err := h.Access.ApproveDeviceEnrollment(r.Context(), actor.Account.ID, handle, "")
	if err != nil {
		h.deviceDecisionError(w, r, "approve device key", err)
		return
	}
	if res.Key == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"confirmation_code": res.ConfirmCode,
			"expires_at":        res.ExpiresAt.UTC().Format(time.RFC3339),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"device_key": h.viewOfDeviceKey(*res.Key)})
}

func (h *Handler) handleRejectDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if !h.requireBrowser(w, r, actor) {
		return
	}
	handle := r.PathValue("handle")
	if err := h.Access.RejectDeviceEnrollment(r.Context(), actor.Account.ID, handle); err != nil {
		h.deviceDecisionError(w, r, "reject device key", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rejected": handle})
}

type manualDeviceRequest struct {
	PublicKey string `json:"public_key"`
	Hostname  string `json:"hostname"`
	Label     string `json:"label"`
}

func (h *Handler) handleManualDevice(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if !h.requireBrowser(w, r, actor) {
		return
	}
	var req manualDeviceRequest
	if !decodeBody(w, r, &req) {
		return
	}
	pub, err := DecodePublicKey(req.PublicKey)
	if err != nil {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		return
	}
	if len(req.Hostname) > maxHostname || len(req.Label) > maxHostname {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest,
			"hostname and label must each be at most 253 characters")
		return
	}
	dk, err := h.Access.ImportDeviceKey(r.Context(), actor.Account.ID, accesscontracts.ImportDeviceKeyRequest{
		PublicKey:             pub,
		Hostname:              req.Hostname,
		Label:                 req.Label,
		RegisteredFrom:        "",
		RegisteredFromTrusted: false,
	})
	if err != nil {
		switch {
		case errors.Is(err, accesscontracts.ErrConflict):
			srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
		case errors.Is(err, accesscontracts.ErrInvalid):
			srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
		case errors.Is(err, accesscontracts.ErrForbidden):
			srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, "this action requires the devicekeys:create permission")
		default:
			h.internal(w, r, "register device key", err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"device_key": h.viewOfDeviceKey(dk)})
}

func (h *Handler) deviceDecisionError(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, accesscontracts.ErrNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such pending registration")
	case errors.Is(err, accesscontracts.ErrConflict):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
	case errors.Is(err, accesscontracts.ErrForbidden):
		srverrors.WriteJSON(w, r, http.StatusForbidden, srverrors.CodeForbidden, err.Error())
	case errors.Is(err, accesscontracts.ErrInvalid):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
	case errors.Is(err, accesscontracts.ErrUnavailable):
		srverrors.WriteJSON(w, r, http.StatusServiceUnavailable, srverrors.CodeUnavailable, "")
	default:
		h.internal(w, r, what, err)
	}
}
