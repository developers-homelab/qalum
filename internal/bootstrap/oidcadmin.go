package bootstrap

import (
	"context"
	"errors"

	"github.com/developers-homelab/qalum/internal/console"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/oidc"
)

// consoleOIDCAdmin adapts the provider registry to the console's settings
// page. It keeps the console free of the identity layer's types, the same seam
// consoleOIDC draws for the sign-in itself.
type consoleOIDCAdmin struct {
	registry *oidc.Registry
	// defaultRegistration is the deployment-wide mode a provider with none of
	// its own gets, so the page can say what "use the default" means.
	defaultRegistration func() string
}

func (c consoleOIDCAdmin) LocalAccounts() bool { return c.registry.LocalAccounts() }

func (c consoleOIDCAdmin) DefaultRegistration() string { return c.defaultRegistration() }

// providerRegistration answers the user service's question of what one active
// provider says about new accounts. A value that does not parse is treated as
// disabled: validation stops it at load and on save, so reaching here means
// something wrote around both, and refusing is the safe reading of "unknown".
type providerRegistration struct {
	manager *oidc.Manager
}

func (p providerRegistration) RegistrationOf(providerID string) (identity.RegistrationMode, bool) {
	raw, ok := p.manager.Registration(providerID)
	if !ok {
		return "", false
	}
	mode, err := identity.ParseProviderRegistrationMode(raw)
	if err != nil {
		return identity.RegistrationDisabled, true
	}
	return mode, true
}

func (c consoleOIDCAdmin) List(ctx context.Context) ([]console.OIDCProviderView, error) {
	views, err := c.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]console.OIDCProviderView, 0, len(views))
	for _, v := range views {
		out = append(out, toConsoleView(v))
	}
	return out, nil
}

func (c consoleOIDCAdmin) Create(ctx context.Context, in console.OIDCProviderInput, enabled bool) (console.OIDCProviderView, error) {
	v, err := c.registry.Create(ctx, toInput(in, enabled))
	return toConsoleView(v), mapOIDCErr(err)
}

func (c consoleOIDCAdmin) Update(ctx context.Context, in console.OIDCProviderInput, enabled bool) (console.OIDCProviderView, error) {
	v, err := c.registry.Update(ctx, toInput(in, enabled))
	return toConsoleView(v), mapOIDCErr(err)
}

func (c consoleOIDCAdmin) Delete(ctx context.Context, id string) error {
	return mapOIDCErr(c.registry.Delete(ctx, id))
}

func toInput(in console.OIDCProviderInput, enabled bool) oidc.Input {
	return oidc.Input{
		ID: in.ID, DisplayName: in.DisplayName, Issuer: in.Issuer,
		ClientID: in.ClientID, ClientSecret: in.ClientSecret, Enabled: enabled,
		Scopes: in.Scopes, CAPEM: in.CAPEM, InsecureSkipVerify: in.InsecureSkipVerify,
		GroupsClaim: in.GroupsClaim, AllowedGroups: in.AllowedGroups, AdminGroups: in.AdminGroups,
		Registration: in.Registration,
	}
}

func toConsoleView(v oidc.View) console.OIDCProviderView {
	out := console.OIDCProviderView{
		ID: v.ID, DisplayName: v.DisplayName, Issuer: v.Issuer, ClientID: v.ClientID,
		HasSecret: v.HasSecret, Source: v.Source, Editable: v.Source == oidc.SourceUI,
		Enabled: v.Enabled, Active: v.Active, InactiveReason: v.InactiveReason,
		Scopes: append([]string{}, v.Scopes...), CAPEM: v.CAPEM, InsecureSkipVerify: v.InsecureSkipVerify,
		GroupsClaim: v.GroupsClaim, AllowedGroups: append([]string{}, v.AllowedGroups...), AdminGroups: append([]string{}, v.AdminGroups...),
		Registration: v.Registration,
	}
	if !v.CreatedAt.IsZero() {
		t := v.CreatedAt
		out.CreatedAt = &t
	}
	if !v.UpdatedAt.IsZero() {
		t := v.UpdatedAt
		out.UpdatedAt = &t
	}
	return out
}

// mapOIDCErr translates the registry's sentinels to the console's, keeping the
// registry's message so the page can show why.
func mapOIDCErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, oidc.ErrInvalid):
		return wrapOIDC(console.ErrOIDCInvalid, err)
	case errors.Is(err, oidc.ErrConflict):
		return wrapOIDC(console.ErrOIDCConflict, err)
	case errors.Is(err, oidc.ErrNotFound):
		return console.ErrOIDCNotFound
	case errors.Is(err, oidc.ErrReadOnly):
		return console.ErrOIDCReadOnly
	case errors.Is(err, oidc.ErrLockout):
		return wrapOIDC(console.ErrOIDCLockout, err)
	}
	return err
}

type oidcErr struct{ kind, cause error }

func (e oidcErr) Error() string   { return e.cause.Error() }
func (e oidcErr) Is(t error) bool { return errors.Is(e.kind, t) }

func wrapOIDC(kind, cause error) error { return oidcErr{kind: kind, cause: cause} }
