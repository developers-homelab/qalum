package console

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	srverrors "github.com/developers-homelab/qalum/internal/server/errors"
)

// oidcadmin.go is where an administrator sees and manages the OIDC providers.
//
// A provider has one of two sources. One defined in the server configuration or
// environment is shown but never changed here: the deployment owns it, and a
// console edit would be a second copy that the next restart quietly discards.
// One created here lives in the database and is edited here.

// OIDC provider sources.
const (
	OIDCSourceConfig = "config"
	OIDCSourceUI     = "ui"
)

// Audit events for provider changes.
const (
	auditOIDCProviderCreated = "oidc_provider_created"
	auditOIDCProviderUpdated = "oidc_provider_updated"
	auditOIDCProviderDeleted = "oidc_provider_deleted"
)

// ErrOIDCInvalid, ErrOIDCConflict, ErrOIDCNotFound, ErrOIDCReadOnly and
// ErrOIDCLockout are what an OIDCProviderAdmin reports, mapped to statuses
// below.
var (
	ErrOIDCInvalid  = errors.New("console: invalid oidc provider")
	ErrOIDCConflict = errors.New("console: oidc provider conflict")
	ErrOIDCNotFound = errors.New("console: no such oidc provider")
	ErrOIDCReadOnly = errors.New("console: oidc provider is read-only")
	ErrOIDCLockout  = errors.New("console: change would leave no way to sign in")
)

// OIDCProviderView is one provider as the admin page shows it. The client
// secret is never part of it, only whether one is set.
type OIDCProviderView struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Issuer      string `json:"issuer"`
	ClientID    string `json:"client_id"`
	HasSecret   bool   `json:"has_secret"`
	// Source is "config" (read-only) or "ui".
	Source   string `json:"source"`
	Editable bool   `json:"editable"`
	Enabled  bool   `json:"enabled"`
	// Scopes are the extra scopes asked for (openid is always sent).
	Scopes []string `json:"scopes"`
	// Group settings: the claim that lists groups, who may sign in (empty means
	// everyone), and who becomes an admin.
	GroupsClaim   string   `json:"groups_claim"`
	AllowedGroups []string `json:"allowed_groups"`
	AdminGroups   []string `json:"admin_groups"`
	// Registration is what a new sign-in through this provider becomes: auto,
	// approval, disabled, or empty to use the deployment's default (listed once
	// as default_registration).
	Registration string `json:"registration"`
	CAPEM        string `json:"ca_pem,omitempty"`
	// InsecureSkipVerify is true when certificate checking is off for this
	// provider. The page flags it.
	InsecureSkipVerify bool `json:"insecure_skip_verify"`
	// Active is whether the provider is offered at sign-in now.
	Active         bool       `json:"active"`
	InactiveReason string     `json:"inactive_reason,omitempty"`
	CreatedAt      *time.Time `json:"created_at,omitempty"`
	UpdatedAt      *time.Time `json:"updated_at,omitempty"`
}

// OIDCProviderInput is a create or update body. On update an empty
// client_secret keeps the stored one.
type OIDCProviderInput struct {
	ID           string `json:"id"`
	DisplayName  string `json:"display_name"`
	Issuer       string `json:"issuer"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	Enabled      *bool  `json:"enabled"`
	// Scopes is space- or comma-separated; CAPEM is a PEM bundle.
	Scopes             string   `json:"scopes"`
	GroupsClaim        string   `json:"groups_claim"`
	AllowedGroups      []string `json:"allowed_groups"`
	AdminGroups        []string `json:"admin_groups"`
	Registration       string   `json:"registration"`
	CAPEM              string   `json:"ca_pem"`
	InsecureSkipVerify bool     `json:"insecure_skip_verify"`
}

// OIDCProviderAdmin is the identity layer's side of the provider settings.
type OIDCProviderAdmin interface {
	List(ctx context.Context) ([]OIDCProviderView, error)
	Create(ctx context.Context, in OIDCProviderInput, enabled bool) (OIDCProviderView, error)
	Update(ctx context.Context, in OIDCProviderInput, enabled bool) (OIDCProviderView, error)
	Delete(ctx context.Context, id string) error
	// LocalAccounts reports whether password sign-in exists.
	LocalAccounts() bool
	// DefaultRegistration is the deployment-wide mode a provider with no
	// setting of its own gets (identity.registration).
	DefaultRegistration() string
}

func (h *Handler) handleOIDCProviders(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.OIDCAdmin == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	if r.Method == http.MethodPost {
		var in OIDCProviderInput
		if !decodeBody(w, r, &in) {
			return
		}
		v, err := h.OIDCAdmin.Create(r.Context(), in, enabledOrDefault(in.Enabled))
		if err != nil {
			h.oidcAdminError(w, r, "create oidc provider", err)
			return
		}
		h.auditAction(r.Context(), actor, nil, auditOIDCProviderCreated, oidcAuditDetail(v))
		writeJSON(w, http.StatusCreated, map[string]interface{}{"provider": v})
		return
	}
	req, ok := listParams(w, r)
	if !ok {
		return
	}
	all, err := h.OIDCAdmin.List(r.Context())
	if err != nil {
		h.internal(w, r, "list oidc providers", err)
		return
	}
	// Configuration-file providers first, then the ones added here in the
	// order they were added: the order the page has always shown, keyed so a
	// cursor keeps its place when a provider is added or removed.
	// The file's order cannot change while the server runs, so its position
	// is a stable key.
	position := map[string]int{}
	for i, v := range all {
		position[v.ID] = i
	}
	list, next, err := pageOf(all, func(v OIDCProviderView) sortKey {
		if v.Source == "config" || v.CreatedAt == nil {
			return sortKey{at: fmt.Sprintf("0%06d", position[v.ID]), id: v.ID}
		}
		return sortKey{at: "1" + stampKey(*v.CreatedAt), id: v.ID}
	}, false, req)
	if err != nil {
		badCursor(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"providers":      list,
		"next_cursor":    next,
		"local_accounts": h.OIDCAdmin.LocalAccounts(),
		// What a provider with no registration of its own does.
		"default_registration": h.OIDCAdmin.DefaultRegistration(),
		// What to register at the provider: the same address the sign-in uses.
		"redirect_url": h.oidcRedirectURL(r),
	})
}

func (h *Handler) handleOIDCProvider(w http.ResponseWriter, r *http.Request, actor *Actor) {
	if h.OIDCAdmin == nil {
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "")
		return
	}
	id := r.PathValue("id")
	if r.Method == http.MethodDelete {
		if err := h.OIDCAdmin.Delete(r.Context(), id); err != nil {
			h.oidcAdminError(w, r, "delete oidc provider", err)
			return
		}
		h.auditAction(r.Context(), actor, nil, auditOIDCProviderDeleted, map[string]interface{}{"provider_id": id})
		writeJSON(w, http.StatusOK, map[string]interface{}{"deleted": id})
		return
	}
	var in OIDCProviderInput
	if !decodeBody(w, r, &in) {
		return
	}
	if in.ID != "" && in.ID != id {
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, "the id cannot change")
		return
	}
	in.ID = id
	v, err := h.OIDCAdmin.Update(r.Context(), in, enabledOrDefault(in.Enabled))
	if err != nil {
		h.oidcAdminError(w, r, "update oidc provider", err)
		return
	}
	h.auditAction(r.Context(), actor, nil, auditOIDCProviderUpdated, oidcAuditDetail(v))
	writeJSON(w, http.StatusOK, map[string]interface{}{"provider": v})
}

// enabledOrDefault treats an absent flag as enabled: a provider somebody took
// the trouble to create is expected to work.
func enabledOrDefault(p *bool) bool { return p == nil || *p }

// oidcAuditDetail records what changed about a provider, never its secret.
func oidcAuditDetail(v OIDCProviderView) map[string]interface{} {
	return map[string]interface{}{
		"provider_id":  v.ID,
		"issuer":       v.Issuer,
		"client_id":    v.ClientID,
		"enabled":      v.Enabled,
		"scopes":       v.Scopes,
		"groups_claim": v.GroupsClaim, "allowed_groups": v.AllowedGroups, "admin_groups": v.AdminGroups,
		// Recorded because "auto" is a statement of trust in the provider and a
		// change to it should be attributable.
		"registration": v.Registration,
		// Recorded on every change so turning verification off leaves a trace.
		"insecure_skip_verify": v.InsecureSkipVerify,
		"custom_ca":            v.CAPEM != "",
	}
}

func (h *Handler) oidcAdminError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, ErrOIDCInvalid):
		srverrors.WriteJSON(w, r, http.StatusBadRequest, srverrors.CodeBadRequest, err.Error())
	case errors.Is(err, ErrOIDCNotFound):
		srverrors.WriteJSON(w, r, http.StatusNotFound, srverrors.CodeNotFound, "no such provider")
	case errors.Is(err, ErrOIDCReadOnly):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict,
			"this provider is defined by the server configuration; change it there")
	case errors.Is(err, ErrOIDCConflict), errors.Is(err, ErrOIDCLockout):
		srverrors.WriteJSON(w, r, http.StatusConflict, srverrors.CodeConflict, err.Error())
	default:
		h.internal(w, r, op, err)
	}
}
