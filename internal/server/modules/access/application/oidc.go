package application

import (
	"context"
	"errors"
	"fmt"
	"strings"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	accessdb "github.com/developers-homelab/qalum/internal/server/modules/access/database"
	"github.com/developers-homelab/qalum/internal/server/modules/access/domain"
)

type oidcRedirectURLKey struct{}

func withOIDCRedirectURL(ctx context.Context, redirectURL string) context.Context {
	if strings.TrimSpace(redirectURL) == "" {
		return ctx
	}
	return context.WithValue(ctx, oidcRedirectURLKey{}, strings.TrimSpace(redirectURL))
}

func oidcRedirectURLFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(oidcRedirectURLKey{}).(string); ok {
		return v
	}
	return ""
}

// oidcRuntime wraps panGOlin's oidc.Service over dualOIDCStore so both
// read-only config providers and DB UI providers share the exact same
// Auth-Code + PKCE, private-network TLS, AllowedGroups, RegistrationMode, and
// LinkTicket engine.
type oidcRuntime struct {
	svc   *oidc.Service
	store *dualOIDCStore
}

func newOIDCRuntime(s *Service) (*oidcRuntime, error) {
	ds := &dualOIDCStore{svc: s}
	allowLoopback := strings.Contains(strings.ToLower(foundation.ControlBaseURL(s.stack.Config.Control.Host)), "localhost") ||
		strings.Contains(foundation.ControlBaseURL(s.stack.Config.Control.Host), "127.0.0.1") ||
		strings.Contains(foundation.ControlBaseURL(s.stack.Config.Control.Host), "[::1]")
	oidcSvc, err := oidc.NewService(oidc.Config{
		Store:                           ds,
		Identity:                        s.stack.Identity,
		Encryptor:                       s.stack.Encryptor,
		RoleStore:                       nil,
		StateStore:                      s.stack.Cache.OIDCStateStore,
		AllowPrivateNetworks:            true,
		AllowLoopback:                   allowLoopback,
		AllowInsecureLoopbackForTesting: allowLoopback,
		Clock:                           s.stack.Clock,
	})
	if err != nil {
		return nil, fmt.Errorf("access: oidc runtime: %w", err)
	}
	return &oidcRuntime{svc: oidcSvc, store: ds}, nil
}

// dualOIDCStore merges read-only config.yaml providers with DB-backed UI
// providers, injecting dynamic per-request RedirectURL and fallback
// identity.registration mode at runtime.
type dualOIDCStore struct {
	svc *Service
}

func (d *dualOIDCStore) UpsertProvider(ctx context.Context, p oidc.ProviderConfig) error {
	return d.svc.stack.OIDCStore.UpsertProvider(ctx, p)
}

func (d *dualOIDCStore) GetProvider(ctx context.Context, tenantID, providerID string) (oidc.ProviderConfig, error) {
	fallbackReg := d.svc.settings.String(ctx, "identity.registration")
	if fallbackReg == "" {
		fallbackReg = oidc.RegistrationApproval
	}
	reqRedirect := oidcRedirectURLFromCtx(ctx)
	defaultRedirect := foundation.ControlBaseURL(d.svc.stack.Config.Control.Host) + "/v1/console/auth/oidc/callback"

	for _, cfgP := range d.svc.stack.Config.Identity.Providers {
		if cfgP.ID != providerID {
			continue
		}
		regMode := strings.ToLower(strings.TrimSpace(cfgP.Registration))
		if regMode == "" {
			regMode = fallbackReg
		}
		redir := reqRedirect
		if redir == "" {
			redir = defaultRedirect
		}
		groupClaim := strings.TrimSpace(cfgP.GroupsClaim)
		if groupClaim == "" {
			groupClaim = "groups"
		}
		secret := cfgP.ClientSecret
		if secret == "" {
			secret = "public-pkce-client"
		}
		sealed, err := d.svc.stack.Encryptor.Encrypt(
			ctx,
			keyring.PurposeOIDCSecret,
			[]byte(secret),
			[]byte("oidc:client_secret:"+tenantID+":"+cfgP.ID),
		)
		if err != nil {
			return oidc.ProviderConfig{}, err
		}
		displayName := cfgP.ID
		if lbl := cfgP.Labels["en"]; lbl != "" {
			displayName = lbl
		}
		return oidc.ProviderConfig{
			TenantID:         tenantID,
			ID:               cfgP.ID,
			Name:             displayName,
			IssuerURL:        strings.TrimRight(strings.TrimSpace(cfgP.Issuer), "/"),
			ClientID:         strings.TrimSpace(cfgP.ClientID),
			ClientSecretEnc:  string(sealed),
			RedirectURL:      redir,
			Scopes:           domain.EnsureOpenIDScopes(cfgP.Scopes),
			GroupClaim:       groupClaim,
			AllowedGroups:    domain.CleanStringList(cfgP.AllowedGroups),
			RegistrationMode: regMode,
			Enabled:          true,
		}, nil
	}

	p, err := d.svc.stack.OIDCStore.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		return oidc.ProviderConfig{}, err
	}
	if reqRedirect != "" {
		p.RedirectURL = reqRedirect
	} else if p.RedirectURL == "" {
		p.RedirectURL = defaultRedirect
	}
	if strings.TrimSpace(p.RegistrationMode) == "" {
		p.RegistrationMode = fallbackReg
	}
	return p, nil
}

func (d *dualOIDCStore) ListProviders(ctx context.Context, tenantID string) ([]oidc.ProviderConfig, error) {
	return d.svc.stack.OIDCStore.ListProviders(ctx, tenantID)
}

func (d *dualOIDCStore) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	return d.svc.stack.OIDCStore.DeleteProvider(ctx, tenantID, providerID)
}

func (d *dualOIDCStore) GetLink(ctx context.Context, tenantID, providerID, subject string) (oidc.ExternalLink, error) {
	return d.svc.stack.OIDCStore.GetLink(ctx, tenantID, providerID, subject)
}

func (d *dualOIDCStore) CreateLink(ctx context.Context, link oidc.ExternalLink) error {
	return d.svc.stack.OIDCStore.CreateLink(ctx, link)
}

func (d *dualOIDCStore) UpdateLinkSyncedRoles(ctx context.Context, tenantID, providerID, subject string, roles []string) error {
	return d.svc.stack.OIDCStore.UpdateLinkSyncedRoles(ctx, tenantID, providerID, subject, roles)
}

func (d *dualOIDCStore) ListAccountLinks(ctx context.Context, tenantID, accountID string) ([]oidc.ExternalLink, error) {
	return d.svc.stack.OIDCStore.ListAccountLinks(ctx, tenantID, accountID)
}

func (d *dualOIDCStore) DeleteLink(ctx context.Context, tenantID, providerID, subject string) error {
	return d.svc.stack.OIDCStore.DeleteLink(ctx, tenantID, providerID, subject)
}

var _ oidc.Store = (*dualOIDCStore)(nil)

func (s *Service) configOIDCProviderViews() []contracts.OIDCProviderView {
	out := make([]contracts.OIDCProviderView, 0, len(s.stack.Config.Identity.Providers))
	for _, p := range s.stack.Config.Identity.Providers {
		displayName := p.ID
		if lbl := p.Labels["en"]; lbl != "" {
			displayName = lbl
		}
		groupClaim := strings.TrimSpace(p.GroupsClaim)
		if groupClaim == "" {
			groupClaim = "groups"
		}
		out = append(out, contracts.OIDCProviderView{
			ID:            p.ID,
			DisplayName:   displayName,
			Issuer:        strings.TrimRight(strings.TrimSpace(p.Issuer), "/"),
			ClientID:      strings.TrimSpace(p.ClientID),
			HasSecret:     p.ClientSecret != "",
			Source:        contracts.OIDCSourceConfig,
			Editable:      false,
			Enabled:       true,
			Scopes:        domain.EnsureOpenIDScopes(p.Scopes),
			Labels:        p.Labels,
			GroupsClaim:   groupClaim,
			AllowedGroups: domain.CleanStringList(p.AllowedGroups),
			AdminGroups:   domain.CleanStringList(p.AdminGroups),
			Registration:  strings.ToLower(strings.TrimSpace(p.Registration)),
			Active:        true,
		})
	}
	return out
}

func (s *Service) isConfigOIDCProvider(id string) bool {
	for _, p := range s.stack.Config.Identity.Providers {
		if p.ID == id {
			return true
		}
	}
	return false
}

func (s *Service) listOIDCProvidersInUOW(work context.Context) ([]contracts.OIDCProviderView, error) {
	dbList, err := s.stack.OIDCStore.ListProviders(work, foundation.HostTenantID)
	if err != nil {
		return nil, err
	}
	metaMap, err := s.meta.ListOIDCProviderMeta(work)
	if err != nil {
		return nil, err
	}
	uiViews := make([]contracts.OIDCProviderView, 0, len(dbList))
	for _, p := range dbList {
		meta := metaMap[p.ID]
		created := p.CreatedAt
		updated := p.UpdatedAt
		uiViews = append(uiViews, contracts.OIDCProviderView{
			ID:                 p.ID,
			DisplayName:        p.Name,
			Issuer:             p.IssuerURL,
			ClientID:           p.ClientID,
			HasSecret:          p.ClientSecretEnc != "",
			Source:             contracts.OIDCSourceUI,
			Editable:           true,
			Enabled:            p.Enabled,
			Scopes:             p.Scopes,
			Labels:             meta.Labels,
			GroupsClaim:        p.GroupClaim,
			AllowedGroups:      p.AllowedGroups,
			AdminGroups:        meta.AdminGroups,
			Registration:       p.RegistrationMode,
			CAPEM:              p.CAPEM,
			InsecureSkipVerify: p.InsecureSkipVerify,
			Active:             p.Enabled,
			CreatedAt:          &created,
			UpdatedAt:          &updated,
		})
	}
	return domain.MergeOIDCProviders(s.configOIDCProviderViews(), uiViews), nil
}

// ListOIDCProviders returns config (read-only) + ui (DB) providers in stable order.
func (s *Service) ListOIDCProviders(ctx context.Context) ([]contracts.OIDCProviderView, error) {
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var out []contracts.OIDCProviderView
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		out, e = s.listOIDCProvidersInUOW(work)
		return e
	})
	return out, err
}

// CreateOIDCProvider adds a UI-managed OIDC provider (requires settings:write).
func (s *Service) CreateOIDCProvider(ctx context.Context, actorID string, in contracts.OIDCProviderInput) (contracts.OIDCProviderView, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermSettingsWrite)
	if err != nil {
		return contracts.OIDCProviderView{}, err
	}
	if err := domain.ValidateOIDCProviderInput(in); err != nil {
		return contracts.OIDCProviderView{}, err
	}
	id := strings.TrimSpace(in.ID)
	if s.isConfigOIDCProvider(id) {
		return contracts.OIDCProviderView{}, contracts.ErrConflict
	}
	enabled := in.Enabled == nil || *in.Enabled
	displayName := strings.TrimSpace(in.DisplayName)
	if displayName == "" {
		displayName = id
	}
	groupClaim := strings.TrimSpace(in.GroupsClaim)
	if groupClaim == "" {
		groupClaim = "groups"
	}
	secret := strings.TrimSpace(in.ClientSecret)
	if secret == "" {
		return contracts.OIDCProviderView{}, fmt.Errorf("%w: client_secret is required", contracts.ErrInvalid)
	}
	defaultRedirect := foundation.ControlBaseURL(s.stack.Config.Control.Host) + "/v1/console/auth/oidc/callback"

	var out contracts.OIDCProviderView
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := s.stack.OIDCStore.GetProvider(work, foundation.HostTenantID, id); err == nil {
			return contracts.ErrConflict
		} else if !errors.Is(err, oidc.ErrProviderNotFound) {
			return err
		}
		saved, err := s.oidc.svc.UpsertProvider(work, oidc.ProviderConfig{
			TenantID:           foundation.HostTenantID,
			ID:                 id,
			Name:               displayName,
			IssuerURL:          strings.TrimRight(strings.TrimSpace(in.Issuer), "/"),
			ClientID:           strings.TrimSpace(in.ClientID),
			ClientSecret:       secret,
			RedirectURL:        defaultRedirect,
			Scopes:             domain.EnsureOpenIDScopes(in.Scopes),
			GroupClaim:         groupClaim,
			AllowedGroups:      domain.CleanStringList(in.AllowedGroups),
			RegistrationMode:   strings.ToLower(strings.TrimSpace(in.Registration)),
			CAPEM:              strings.TrimSpace(in.CAPEM),
			InsecureSkipVerify: in.InsecureSkipVerify,
			Enabled:            enabled,
		})
		if err != nil {
			return mapOIDCErr(err)
		}
		if err := s.meta.UpsertOIDCProviderMeta(work, accessdb.OIDCProviderMeta{
			ProviderID:  id,
			AdminGroups: domain.CleanStringList(in.AdminGroups),
			Labels:      in.Labels,
		}, s.now()); err != nil {
			return err
		}
		created := saved.CreatedAt
		updated := saved.UpdatedAt
		out = contracts.OIDCProviderView{
			ID:                 saved.ID,
			DisplayName:        saved.Name,
			Issuer:             saved.IssuerURL,
			ClientID:           saved.ClientID,
			HasSecret:          true,
			Source:             contracts.OIDCSourceUI,
			Editable:           true,
			Enabled:            saved.Enabled,
			Scopes:             saved.Scopes,
			Labels:             in.Labels,
			GroupsClaim:        saved.GroupClaim,
			AllowedGroups:      saved.AllowedGroups,
			AdminGroups:        domain.CleanStringList(in.AdminGroups),
			Registration:       saved.RegistrationMode,
			CAPEM:              saved.CAPEM,
			InsecureSkipVerify: saved.InsecureSkipVerify,
			Active:             saved.Enabled,
			CreatedAt:          &created,
			UpdatedAt:          &updated,
		}
		return s.recordAuditInUOW(work, actorID, "", "oidc_provider_created", map[string]any{
			"actor_id":             actorID,
			"provider_id":          out.ID,
			"issuer":               out.Issuer,
			"client_id":            out.ClientID,
			"enabled":              out.Enabled,
			"registration":         out.Registration,
			"insecure_skip_verify": out.InsecureSkipVerify,
			"custom_ca":            out.CAPEM != "",
		})
	})
	return out, err
}

// UpdateOIDCProvider updates a UI-managed OIDC provider, refusing config providers
// (ErrOIDCReadOnly) and lockout changes (ErrOIDCLockout).
func (s *Service) UpdateOIDCProvider(ctx context.Context, actorID string, in contracts.OIDCProviderInput) (contracts.OIDCProviderView, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermSettingsWrite)
	if err != nil {
		return contracts.OIDCProviderView{}, err
	}
	id := strings.TrimSpace(in.ID)
	if s.isConfigOIDCProvider(id) {
		return contracts.OIDCProviderView{}, contracts.ErrOIDCReadOnly
	}
	if err := domain.ValidateOIDCProviderInput(in); err != nil {
		return contracts.OIDCProviderView{}, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	displayName := strings.TrimSpace(in.DisplayName)
	if displayName == "" {
		displayName = id
	}
	groupClaim := strings.TrimSpace(in.GroupsClaim)
	if groupClaim == "" {
		groupClaim = "groups"
	}
	defaultRedirect := foundation.ControlBaseURL(s.stack.Config.Control.Host) + "/v1/console/auth/oidc/callback"

	var out contracts.OIDCProviderView
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		existing, err := s.stack.OIDCStore.GetProvider(work, foundation.HostTenantID, id)
		if err != nil {
			return mapOIDCErr(err)
		}
		all, err := s.listOIDCProvidersInUOW(work)
		if err != nil {
			return err
		}
		if err := domain.CheckNotLastLoginMethod(s.LocalAccountsEnabled(), all, id, enabled); err != nil {
			return err
		}
		saved, err := s.oidc.svc.UpsertProvider(work, oidc.ProviderConfig{
			TenantID:           foundation.HostTenantID,
			ID:                 id,
			Name:               displayName,
			IssuerURL:          strings.TrimRight(strings.TrimSpace(in.Issuer), "/"),
			ClientID:           strings.TrimSpace(in.ClientID),
			ClientSecret:       strings.TrimSpace(in.ClientSecret),
			ClientSecretEnc:    existing.ClientSecretEnc,
			RedirectURL:        defaultRedirect,
			Scopes:             domain.EnsureOpenIDScopes(in.Scopes),
			GroupClaim:         groupClaim,
			AllowedGroups:      domain.CleanStringList(in.AllowedGroups),
			RegistrationMode:   strings.ToLower(strings.TrimSpace(in.Registration)),
			CAPEM:              strings.TrimSpace(in.CAPEM),
			InsecureSkipVerify: in.InsecureSkipVerify,
			Enabled:            enabled,
			CreatedAt:          existing.CreatedAt,
		})
		if err != nil {
			return mapOIDCErr(err)
		}
		if err := s.meta.UpsertOIDCProviderMeta(work, accessdb.OIDCProviderMeta{
			ProviderID:  id,
			AdminGroups: domain.CleanStringList(in.AdminGroups),
			Labels:      in.Labels,
		}, s.now()); err != nil {
			return err
		}
		created := saved.CreatedAt
		updated := saved.UpdatedAt
		out = contracts.OIDCProviderView{
			ID:                 saved.ID,
			DisplayName:        saved.Name,
			Issuer:             saved.IssuerURL,
			ClientID:           saved.ClientID,
			HasSecret:          true,
			Source:             contracts.OIDCSourceUI,
			Editable:           true,
			Enabled:            saved.Enabled,
			Scopes:             saved.Scopes,
			Labels:             in.Labels,
			GroupsClaim:        saved.GroupClaim,
			AllowedGroups:      saved.AllowedGroups,
			AdminGroups:        domain.CleanStringList(in.AdminGroups),
			Registration:       saved.RegistrationMode,
			CAPEM:              saved.CAPEM,
			InsecureSkipVerify: saved.InsecureSkipVerify,
			Active:             saved.Enabled,
			CreatedAt:          &created,
			UpdatedAt:          &updated,
		}
		return s.recordAuditInUOW(work, actorID, "", "oidc_provider_updated", map[string]any{
			"actor_id":             actorID,
			"provider_id":          out.ID,
			"issuer":               out.Issuer,
			"client_id":            out.ClientID,
			"enabled":              out.Enabled,
			"registration":         out.Registration,
			"insecure_skip_verify": out.InsecureSkipVerify,
			"custom_ca":            out.CAPEM != "",
		})
	})
	return out, err
}

// DeleteOIDCProvider deletes a UI-managed OIDC provider (refuses config providers and lockout).
func (s *Service) DeleteOIDCProvider(ctx context.Context, actorID, providerID string) error {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermSettingsWrite)
	if err != nil {
		return err
	}
	providerID = strings.TrimSpace(providerID)
	if s.isConfigOIDCProvider(providerID) {
		return contracts.ErrOIDCReadOnly
	}
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := s.stack.OIDCStore.GetProvider(work, foundation.HostTenantID, providerID); err != nil {
			return mapOIDCErr(err)
		}
		all, err := s.listOIDCProvidersInUOW(work)
		if err != nil {
			return err
		}
		if err := domain.CheckNotLastLoginMethod(s.LocalAccountsEnabled(), all, providerID, false); err != nil {
			return err
		}
		if err := s.oidc.svc.DeleteProvider(work, foundation.HostTenantID, providerID); err != nil {
			return mapOIDCErr(err)
		}
		if err := s.meta.DeleteOIDCProviderMeta(work, providerID); err != nil {
			return err
		}
		return s.recordAuditInUOW(work, actorID, "", "oidc_provider_deleted", map[string]any{
			"actor_id":    actorID,
			"provider_id": providerID,
		})
	})
}

// BeginOIDCAuth starts an Auth-Code + PKCE OIDC sign-in flow against providerID.
func (s *Service) BeginOIDCAuth(ctx context.Context, providerID, redirectURL string) (contracts.OIDCStartResult, error) {
	ctx = withOIDCRedirectURL(ctx, redirectURL)
	res, err := s.oidc.svc.BeginAuth(ctx, foundation.HostTenantID, strings.TrimSpace(providerID))
	if err != nil {
		return contracts.OIDCStartResult{}, mapOIDCErr(err)
	}
	return contracts.OIDCStartResult{
		AuthURL: res.AuthURL,
		State:   res.State,
	}, nil
}

// HandleOIDCCallback completes the OIDC code exchange, validates AllowedGroups,
// syncs claim-derived admin roles for linked accounts, or returns a LinkTicket.
func (s *Service) HandleOIDCCallback(ctx context.Context, providerID, state, code, redirectURL, clientIP, userAgent string) (contracts.OIDCCallbackResult, error) {
	ctx = withOIDCRedirectURL(ctx, redirectURL)
	res, err := s.oidc.svc.HandleCallback(ctx, foundation.HostTenantID, strings.TrimSpace(providerID), state, code, clientIP, userAgent)
	if err != nil {
		return contracts.OIDCCallbackResult{}, mapOIDCErr(err)
	}

	effectiveReg := s.effectiveProviderRegistration(ctx, providerID)
	if res.Status == oidc.CallbackUnbound {
		return contracts.OIDCCallbackResult{
			Status:        string(res.Status),
			LinkTicket:    res.LinkTicket,
			ProviderID:    res.ProviderID,
			Email:         res.Email,
			EmailVerified: res.EmailVerified,
			DisplayName:   res.DisplayName,
			Groups:        res.Groups,
			Registration:  effectiveReg,
		}, nil
	}

	// Authenticated existing linked account: sync Qalum adminGroups claim role & audit login.
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}
	var outTokens contracts.AuthTokens
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		adminGroups := s.providerAdminGroupsInUOW(work, providerID)
		if len(adminGroups) > 0 {
			shouldAdmin := domain.MatchesAnyGroup(res.Groups, adminGroups)
			if err := s.syncClaimRoleInUOW(work, res.Tokens.Account.ID, foundation.RoleAdmin, shouldAdmin); err != nil {
				return err
			}
		}
		accView, err := s.mapAccountWithRoles(work, res.Tokens.Account)
		if err != nil {
			return err
		}
		if err := s.recordAuditInUOW(work, accView.ID, "", "console_login", map[string]any{
			"method":      "oidc",
			"provider_id": providerID,
			"session_id":  res.Tokens.SessionID,
			"client_ip":   clientIP,
		}); err != nil {
			return err
		}
		outTokens = contracts.AuthTokens{
			Account:      accView,
			SessionID:    res.Tokens.SessionID,
			SessionToken: res.Tokens.SessionToken,
			AccessToken:  res.Tokens.AccessToken,
			RefreshToken: res.Tokens.RefreshToken,
			ExpiresAt:    res.Tokens.ExpiresAt,
		}
		return nil
	})
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}
	return contracts.OIDCCallbackResult{
		Status:        string(res.Status),
		Tokens:        &outTokens,
		ProviderID:    res.ProviderID,
		Email:         res.Email,
		EmailVerified: res.EmailVerified,
		DisplayName:   res.DisplayName,
		Groups:        res.Groups,
		Registration:  effectiveReg,
	}, nil
}

// PeekOIDCLinkTicket previews an unconsumed LinkTicket for the console link/create page.
func (s *Service) PeekOIDCLinkTicket(ctx context.Context, ticket string) (contracts.OIDCLinkTicketPreview, error) {
	info, err := s.oidc.svc.PeekLinkTicket(ctx, foundation.HostTenantID, ticket)
	if err != nil {
		return contracts.OIDCLinkTicketPreview{}, mapOIDCErr(err)
	}
	subject := ""
	if s.stack.Cache != nil && s.stack.Cache.OIDCStateStore != nil {
		if raw, ok, err := s.stack.Cache.OIDCStateStore.PeekTicket(ctx, ticket); err == nil && ok {
			subject = raw.Subject
		}
	}
	issuer := ""
	if sysCtx, berr := s.bindSystem(ctx); berr == nil {
		_ = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			if prov, perr := s.oidc.store.GetProvider(work, foundation.HostTenantID, info.ProviderID); perr == nil {
				issuer = prov.IssuerURL
			}
			return nil
		})
	}
	return contracts.OIDCLinkTicketPreview{
		ProviderID:    info.ProviderID,
		Issuer:        issuer,
		Subject:       subject,
		Email:         info.Email,
		EmailVerified: info.EmailVerified,
		DisplayName:   info.DisplayName,
		Registration:  s.effectiveProviderRegistration(ctx, info.ProviderID),
		ExpiresAt:     info.ExpiresAt,
	}, nil
}

// CompleteOIDCUnboundCreate finishes unbound OIDC account creation inside a
// single ReadWrite UOW (atomically persisting the account + ExternalLink + roles + audit).
func (s *Service) CompleteOIDCUnboundCreate(ctx context.Context, ticket, username, clientIP, userAgent string) (contracts.AuthTokens, contracts.Account, error) {
	preview, err := s.oidc.svc.PeekLinkTicket(ctx, foundation.HostTenantID, ticket)
	if err != nil {
		return contracts.AuthTokens{}, contracts.Account{}, mapOIDCErr(err)
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.AuthTokens{}, contracts.Account{}, err
	}
	var outTokens contracts.AuthTokens
	var outAcc contracts.Account
	var pending bool
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		tokens, acc, cerr := s.oidc.svc.CompleteUnboundCreate(work, foundation.HostTenantID, ticket, strings.TrimSpace(username), clientIP, userAgent)
		if cerr != nil {
			if errors.Is(cerr, modid.ErrAccountPending) {
				pending = true
				// Account + ExternalLink are already persisted atomically in this UOW!
				if err := s.stack.PolicyStore.AssignRole(work, policy.RoleAssignment{
					Scope:     foundation.HostScopeRef,
					Principal: scope.PrincipalRef{Kind: "user", ID: acc.ID},
					RoleID:    foundation.RoleUser,
				}); err != nil {
					return err
				}
				if err := s.meta.SetRoleGrantSource(work, acc.ID, foundation.RoleUser, contracts.GrantSourceManual, s.now()); err != nil {
					return err
				}
				if err := s.recordAuditInUOW(work, acc.ID, "", "principal_created", map[string]any{
					"provider_id": preview.ProviderID,
					"status":      string(contracts.StatusPendingApproval),
				}); err != nil {
					return err
				}
				outAcc, err = s.mapAccountWithRoles(work, acc)
				return err
			}
			return mapOIDCErr(cerr)
		}

		// Active account created via registration="auto": grant user role + optional claim admin role.
		if err := s.stack.PolicyStore.AssignRole(work, policy.RoleAssignment{
			Scope:     foundation.HostScopeRef,
			Principal: scope.PrincipalRef{Kind: "user", ID: acc.ID},
			RoleID:    foundation.RoleUser,
		}); err != nil {
			return err
		}
		if err := s.meta.SetRoleGrantSource(work, acc.ID, foundation.RoleUser, contracts.GrantSourceManual, s.now()); err != nil {
			return err
		}
		adminGroups := s.providerAdminGroupsInUOW(work, preview.ProviderID)
		if len(adminGroups) > 0 && domain.MatchesAnyGroup(preview.Groups, adminGroups) {
			if err := s.syncClaimRoleInUOW(work, acc.ID, foundation.RoleAdmin, true); err != nil {
				return err
			}
		}
		if err := s.recordAuditInUOW(work, acc.ID, "", "principal_created", map[string]any{
			"provider_id": preview.ProviderID,
			"status":      string(contracts.StatusActive),
		}); err != nil {
			return err
		}
		outAcc, err = s.mapAccountWithRoles(work, acc)
		if err != nil {
			return err
		}
		outTokens = contracts.AuthTokens{
			Account:      outAcc,
			SessionID:    tokens.SessionID,
			SessionToken: tokens.SessionToken,
			AccessToken:  tokens.AccessToken,
			RefreshToken: tokens.RefreshToken,
			ExpiresAt:    tokens.ExpiresAt,
		}
		return nil
	})
	if err != nil {
		return contracts.AuthTokens{}, contracts.Account{}, err
	}
	if pending {
		return contracts.AuthTokens{}, outAcc, contracts.ErrAccountPending
	}
	return outTokens, outAcc, nil
}

// CompleteOIDCUnboundBindAuthenticated binds a LinkTicket to the already-signed-in actorID (requires identities:bind).
func (s *Service) CompleteOIDCUnboundBindAuthenticated(ctx context.Context, actorID, ticket, clientIP, userAgent string) (contracts.AuthTokens, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermIdentitiesBind)
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	preview, err := s.oidc.svc.PeekLinkTicket(ctx, foundation.HostTenantID, ticket)
	if err != nil {
		return contracts.AuthTokens{}, mapOIDCErr(err)
	}
	return s.completeOIDCBindInUOW(actorCtx, actorID, ticket, preview, clientIP, userAgent)
}

// CompleteOIDCUnboundBindPassword implements AUTH-051: an unauthenticated caller
// proves ownership of a local account via password (guarded by LoginThrottler)
// and binds the pending OIDC LinkTicket to that local account even when the
// local account has no email address.
func (s *Service) CompleteOIDCUnboundBindPassword(ctx context.Context, ticket, identifier, password, clientIP, userAgent string) (contracts.AuthTokens, error) {
	if !s.LocalAccountsEnabled() {
		return contracts.AuthTokens{}, contracts.ErrLocalAccountsDisabled
	}
	preview, err := s.oidc.svc.PeekLinkTicket(ctx, foundation.HostTenantID, ticket)
	if err != nil {
		return contracts.AuthTokens{}, mapOIDCErr(err)
	}
	// Authenticate local credentials first (enforces brute-force throttle + CN-019).
	loginTokens, err := s.LoginPassword(ctx, identifier, password, clientIP, userAgent)
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	// Clean up the transient verification session; CompleteUnboundBindForAccount issues the final session.
	_ = s.LogoutSession(ctx, loginTokens.SessionID)

	actorCtx, err := s.requirePerm(ctx, loginTokens.Account.ID, foundation.PermIdentitiesBind)
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	return s.completeOIDCBindInUOW(actorCtx, loginTokens.Account.ID, ticket, preview, clientIP, userAgent)
}

func (s *Service) completeOIDCBindInUOW(actorCtx context.Context, accountID, ticket string, preview oidc.LinkTicketInfo, clientIP, userAgent string) (contracts.AuthTokens, error) {
	var out contracts.AuthTokens
	err := s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		tokens, err := s.oidc.svc.CompleteUnboundBindForAccount(work, oidc.BindRequest{
			TenantID:       foundation.HostTenantID,
			LinkTicket:     ticket,
			AccountID:      accountID,
			ClientIP:       clientIP,
			UserAgent:      userAgent,
			SkipEmailMatch: true,
		})
		if err != nil {
			return mapOIDCErr(err)
		}
		adminGroups := s.providerAdminGroupsInUOW(work, preview.ProviderID)
		if len(adminGroups) > 0 {
			shouldAdmin := domain.MatchesAnyGroup(preview.Groups, adminGroups)
			if err := s.syncClaimRoleInUOW(work, accountID, foundation.RoleAdmin, shouldAdmin); err != nil {
				return err
			}
		}
		accView, err := s.mapAccountWithRoles(work, tokens.Account)
		if err != nil {
			return err
		}
		if err := s.recordAuditInUOW(work, accountID, "", "identity_bound", map[string]any{
			"actor_id":    accountID,
			"provider_id": preview.ProviderID,
		}); err != nil {
			return err
		}
		out = contracts.AuthTokens{
			Account:      accView,
			SessionID:    tokens.SessionID,
			SessionToken: tokens.SessionToken,
			AccessToken:  tokens.AccessToken,
			RefreshToken: tokens.RefreshToken,
			ExpiresAt:    tokens.ExpiresAt,
		}
		return nil
	})
	return out, err
}

// ListAccountOIDCLinks lists external OIDC identities bound to targetID.
func (s *Service) ListAccountOIDCLinks(ctx context.Context, actorID, targetID string) ([]contracts.OIDCLinkInfo, error) {
	var actorCtx context.Context
	var err error
	if actorID == targetID {
		actorCtx, err = s.bindActor(ctx, actorID)
	} else {
		actorCtx, err = s.requirePerm(ctx, actorID, foundation.PermUsersRead)
	}
	if err != nil {
		return nil, err
	}
	var out []contracts.OIDCLinkInfo
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		links, err := s.oidc.svc.ListAccountLinks(work, foundation.HostTenantID, targetID)
		if err != nil {
			return mapOIDCErr(err)
		}
		out = make([]contracts.OIDCLinkInfo, 0, len(links))
		for _, l := range links {
			out = append(out, contracts.OIDCLinkInfo{
				ProviderID:      l.ProviderID,
				ExternalSubject: l.ExternalSubject,
				Email:           l.Email,
				LinkedAt:        l.LinkedAt,
			})
		}
		return nil
	})
	return out, err
}

// UnbindAccountOIDCLink removes an external OIDC link from targetID.
func (s *Service) UnbindAccountOIDCLink(ctx context.Context, actorID, targetID, providerID, externalSubject string) error {
	var actorCtx context.Context
	var err error
	if actorID == targetID {
		actorCtx, err = s.requirePerm(ctx, actorID, foundation.PermIdentitiesBind)
	} else {
		actorCtx, err = s.requirePerm(ctx, actorID, foundation.PermUsersWrite)
	}
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if err := s.oidc.svc.UnbindAccountLink(work, foundation.HostTenantID, targetID, providerID, externalSubject); err != nil {
			return mapOIDCErr(err)
		}
		return s.recordAuditInUOW(work, targetID, "", "identity_unbound", map[string]any{
			"actor_id":    actorID,
			"provider_id": providerID,
		})
	})
}

func (s *Service) effectiveProviderRegistration(ctx context.Context, providerID string) string {
	for _, p := range s.stack.Config.Identity.Providers {
		if p.ID == providerID {
			if reg := strings.ToLower(strings.TrimSpace(p.Registration)); reg != "" {
				return reg
			}
			break
		}
	}
	if p, err := s.stack.OIDCStore.GetProvider(ctx, foundation.HostTenantID, providerID); err == nil {
		if reg := strings.ToLower(strings.TrimSpace(p.RegistrationMode)); reg != "" {
			return reg
		}
	}
	reg := s.settings.String(ctx, "identity.registration")
	if reg == "" {
		return oidc.RegistrationApproval
	}
	return reg
}

func (s *Service) providerAdminGroupsInUOW(work context.Context, providerID string) []string {
	for _, p := range s.stack.Config.Identity.Providers {
		if p.ID == providerID {
			return domain.CleanStringList(p.AdminGroups)
		}
	}
	metaMap, err := s.meta.ListOIDCProviderMeta(work)
	if err != nil {
		return nil
	}
	return domain.CleanStringList(metaMap[providerID].AdminGroups)
}

func mapOIDCErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, oidc.ErrProviderNotFound), errors.Is(err, oidc.ErrLinkNotFound):
		return contracts.ErrNotFound
	case errors.Is(err, oidc.ErrConflict):
		return contracts.ErrConflict
	case errors.Is(err, oidc.ErrGroupNotAllowed):
		return contracts.ErrOIDCGroupDenied
	case errors.Is(err, oidc.ErrRegistrationDisabled):
		return contracts.ErrOIDCRegistrationDisabled
	case errors.Is(err, oidc.ErrStateInvalid), errors.Is(err, oidc.ErrTicketInvalid), errors.Is(err, oidc.ErrProviderDisabled):
		return contracts.ErrUnauthorized
	case errors.Is(err, oidc.ErrInvalid):
		return fmt.Errorf("%w: %v", contracts.ErrInvalid, err)
	case errors.Is(err, modid.ErrAccountPending):
		return contracts.ErrAccountPending
	case errors.Is(err, modid.ErrAccountSuspended):
		return contracts.ErrAccountSuspended
	case errors.Is(err, modid.ErrConflict):
		return contracts.ErrConflict
	case errors.Is(err, scope.ErrDenied):
		return contracts.ErrForbidden
	default:
		return err
	}
}
