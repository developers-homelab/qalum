package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"golang.org/x/oauth2"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	accessdb "github.com/developers-homelab/qalum/internal/server/modules/access/database"
	"github.com/developers-homelab/qalum/internal/server/modules/access/domain"
)

const (
	defaultOIDCStateTTL      = 10 * time.Minute
	defaultOIDCTicketTTL     = 15 * time.Minute
	defaultMaxOIDCStates     = 4096
	defaultMaxOIDCTickets    = 4096
	oidcEphemeralStatePrefix = "qalum:oidc:state:"
	oidcEphemeralTktPrefix   = "qalum:oidc:ticket:"
)

var oidcCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")

// oidcMetaStore extends MetaStore with Qalum's external identity and single-row
// OIDC provider metadata queries implemented by access/database.Store.
type oidcMetaStore interface {
	UpsertExternalIdentity(ctx context.Context, id accessdb.ExternalIdentity) error
	GetExternalIdentityByIssuerSubject(ctx context.Context, issuerURL, subject string) (accessdb.ExternalIdentity, bool, error)
	ListAccountExternalIdentities(ctx context.Context, accountID string) ([]accessdb.ExternalIdentity, error)
	DeleteExternalIdentityByIssuerSubject(ctx context.Context, issuerURL, subject string) (bool, error)
	DeleteExternalIdentityByProviderSubject(ctx context.Context, providerID, subject string) (bool, error)
	DeleteAccountExternalIdentities(ctx context.Context, accountID string) error
	GetOIDCProviderMeta(ctx context.Context, providerID string) (accessdb.OIDCProviderMeta, bool, error)
}

var _ oidcMetaStore = (*accessdb.Store)(nil)

type qalumOIDCAuthState struct {
	TenantID     string    `json:"tenant_id"`
	ProviderID   string    `json:"provider_id"`
	Nonce        string    `json:"nonce"`
	CodeVerifier string    `json:"code_verifier"`
	RedirectURL  string    `json:"redirect_url,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type qalumOIDCLinkTicket struct {
	TenantID      string                     `json:"tenant_id"`
	ProviderID    string                     `json:"provider_id"`
	IssuerURL     string                     `json:"issuer_url"`
	Subject       string                     `json:"subject"`
	Email         string                     `json:"email,omitempty"`
	EmailVerified bool                       `json:"email_verified"`
	DisplayName   string                     `json:"display_name,omitempty"`
	Groups        []string                   `json:"groups,omitempty"`
	RawClaims     map[string]json.RawMessage `json:"raw_claims,omitempty"`
	ExpiresAt     time.Time                  `json:"expires_at"`
}

type oidcNetPolicy struct {
	allowPrivateNetworks  bool
	allowLoopbackHTTPS    bool
	allowInsecureLoopback bool
}

type resolvedOIDCProvider struct {
	ID                 string
	Source             string
	DisplayName        string
	IssuerURL          string
	ClientID           string
	ClientSecret       string // Plaintext for config providers (may be empty for public PKCE clients).
	ClientSecretEnc    string // Envelope ciphertext for UI providers (may be empty for public PKCE clients).
	Scopes             []string
	Labels             map[string]string
	GroupClaim         string
	AllowedGroups      []string
	AdminGroups        []string
	RegistrationMode   string
	CAPEM              string
	InsecureSkipVerify bool
	Enabled            bool
}

// oidcRuntime orchestrates Qalum's OIDC Auth-Code + PKCE flows directly over
// go-oidc, oauth2, s.stack.OIDCStore, s.stack.Encryptor, qalum_external_identities,
// and s.stack.Cache.Ephemeral (with an in-memory fallback when Ephemeral is nil).
type oidcRuntime struct {
	svc         *Service
	defaultHTTP *http.Client
	stateTTL    time.Duration
	ticketTTL   time.Duration

	memMu      sync.Mutex
	memStates  map[string]qalumOIDCAuthState
	memTickets map[string]qalumOIDCLinkTicket
}

func newOIDCRuntime(s *Service) (*oidcRuntime, error) {
	cli, _, err := buildSafeOIDCHTTPClient(s.oidcNetPolicy(), "", false)
	if err != nil {
		return nil, fmt.Errorf("access: oidc runtime: %w", err)
	}
	return &oidcRuntime{
		svc:         s,
		defaultHTTP: cli,
		stateTTL:    defaultOIDCStateTTL,
		ticketTTL:   defaultOIDCTicketTTL,
		memStates:   map[string]qalumOIDCAuthState{},
		memTickets:  map[string]qalumOIDCLinkTicket{},
	}, nil
}

func (s *Service) extStore() (oidcMetaStore, error) {
	if st, ok := s.meta.(oidcMetaStore); ok {
		return st, nil
	}
	return nil, fmt.Errorf("%w: external identity store unavailable", contracts.ErrUnavailable)
}

func (s *Service) oidcNetPolicy() oidcNetPolicy {
	return oidcNetPolicy{
		allowPrivateNetworks:  true,
		allowLoopbackHTTPS:    s.stack.AllowLoopbackOIDC,
		allowInsecureLoopback: s.stack.AllowInsecureLoopbackOIDC,
	}
}

func oidcSecretAAD(tenantID, providerID string) []byte {
	return []byte("oidc:client_secret:" + tenantID + ":" + providerID)
}

func isAllowedOIDCIP(ip netip.Addr, pol oidcNetPolicy) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	// Always block link-local (including cloud metadata 169.254.169.254 and fe80::/10),
	// multicast, and unspecified addresses regardless of network policy.
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if ip.IsLoopback() {
		return pol.allowLoopbackHTTPS || pol.allowInsecureLoopback
	}
	if ip.IsPrivate() || oidcCGNATPrefix.Contains(ip) {
		return pol.allowPrivateNetworks
	}
	return true
}

func validateOIDCNetworkURL(raw string, pol oidcNetPolicy) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("%w: invalid oidc url", contracts.ErrInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: invalid oidc url", contracts.ErrInvalid)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return fmt.Errorf("%w: invalid oidc url host", contracts.ErrInvalid)
	}
	scheme := strings.ToLower(u.Scheme)
	isLocalHost := host == "localhost" || strings.HasSuffix(host, ".localhost")
	ip, ipErr := netip.ParseAddr(host)
	isLoopbackHost := isLocalHost || (ipErr == nil && ip.Unmap().IsLoopback())

	switch scheme {
	case "https":
	case "http":
		if !pol.allowInsecureLoopback || !isLoopbackHost {
			return fmt.Errorf("%w: issuer url must use https", contracts.ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: unsupported url scheme %q", contracts.ErrInvalid, u.Scheme)
	}
	if isLocalHost && !(pol.allowLoopbackHTTPS || pol.allowInsecureLoopback) {
		return fmt.Errorf("%w: loopback oidc host is not allowed", contracts.ErrInvalid)
	}
	if ipErr == nil && !isAllowedOIDCIP(ip, pol) {
		return fmt.Errorf("%w: oidc host ip is not allowed", contracts.ErrInvalid)
	}
	return nil
}

func buildSafeOIDCHTTPClient(pol oidcNetPolicy, caPEM string, insecureSkipVerify bool) (*http.Client, func(), error) {
	var tlsCfg *tls.Config
	trimmedCA := strings.TrimSpace(caPEM)
	if trimmedCA != "" || insecureSkipVerify {
		tlsCfg = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: insecureSkipVerify, //nolint:gosec // explicitly configured per provider
		}
		if trimmedCA != "" {
			pool, err := x509.SystemCertPool()
			if err != nil || pool == nil {
				pool = x509.NewCertPool()
			}
			if !pool.AppendCertsFromPEM([]byte(trimmedCA)) {
				return nil, nil, fmt.Errorf("%w: invalid ca_pem", contracts.ErrInvalid)
			}
			tlsCfg.RootCAs = pool
		}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:           nil,
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid dial address", contracts.ErrInvalid)
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("%w: no ips resolved for %q", contracts.ErrInvalid, host)
			}
			// Validate every resolved IP before attempting any dial so DNS responses
			// mixing allowed and blocked addresses cannot bypass SSRF checks.
			for _, ip := range ips {
				if !isAllowedOIDCIP(ip, pol) {
					return nil, fmt.Errorf("%w: blocked remote ip %s", contracts.ErrInvalid, ip)
				}
			}
			var lastErr error
			for _, ip := range ips {
				conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("%w: too many redirects", contracts.ErrInvalid)
			}
			return validateOIDCNetworkURL(req.URL.String(), pol)
		},
	}, tr.CloseIdleConnections, nil
}

func (rt *oidcRuntime) httpClientFor(caPEM string, insecureSkipVerify bool) (*http.Client, func(), error) {
	if strings.TrimSpace(caPEM) != "" || insecureSkipVerify {
		return buildSafeOIDCHTTPClient(rt.svc.oidcNetPolicy(), caPEM, insecureSkipVerify)
	}
	return rt.defaultHTTP, func() {}, nil
}

func (rt *oidcRuntime) ttlFor(expiresAt time.Time) time.Duration {
	ttl := expiresAt.Sub(rt.svc.now())
	if ttl <= 0 {
		return time.Second
	}
	return ttl
}

func (rt *oidcRuntime) pruneMemLocked(now time.Time) {
	for k, v := range rt.memStates {
		if !v.ExpiresAt.After(now) {
			delete(rt.memStates, k)
		}
	}
	for k, v := range rt.memTickets {
		if !v.ExpiresAt.After(now) {
			delete(rt.memTickets, k)
		}
	}
}

func (rt *oidcRuntime) putState(ctx context.Context, state string, val qalumOIDCAuthState) error {
	if rt.svc.stack.Cache != nil && rt.svc.stack.Cache.Ephemeral != nil {
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		ok, err := rt.svc.stack.Cache.Ephemeral.SetNX(ctx, oidcEphemeralStatePrefix+state, raw, rt.ttlFor(val.ExpiresAt))
		if err != nil {
			return fmt.Errorf("%w: %v", contracts.ErrUnavailable, err)
		}
		if !ok {
			return contracts.ErrConflict
		}
		return nil
	}
	now := rt.svc.now()
	rt.memMu.Lock()
	defer rt.memMu.Unlock()
	rt.pruneMemLocked(now)
	if len(rt.memStates) >= defaultMaxOIDCStates {
		return fmt.Errorf("%w: pending oidc auth state capacity exceeded", contracts.ErrConflict)
	}
	if _, exists := rt.memStates[state]; exists {
		return contracts.ErrConflict
	}
	rt.memStates[state] = val
	return nil
}

func (rt *oidcRuntime) takeState(ctx context.Context, state string) (qalumOIDCAuthState, bool, error) {
	if rt.svc.stack.Cache != nil && rt.svc.stack.Cache.Ephemeral != nil {
		raw, found, err := rt.svc.stack.Cache.Ephemeral.GetAndDelete(ctx, oidcEphemeralStatePrefix+state)
		if err != nil {
			return qalumOIDCAuthState{}, false, fmt.Errorf("%w: %v", contracts.ErrUnavailable, err)
		}
		if !found {
			return qalumOIDCAuthState{}, false, nil
		}
		var val qalumOIDCAuthState
		if err := json.Unmarshal(raw, &val); err != nil {
			return qalumOIDCAuthState{}, false, nil
		}
		return val, true, nil
	}
	rt.memMu.Lock()
	defer rt.memMu.Unlock()
	val, ok := rt.memStates[state]
	delete(rt.memStates, state)
	return val, ok, nil
}

func (rt *oidcRuntime) putTicket(ctx context.Context, ticket string, val qalumOIDCLinkTicket) error {
	if rt.svc.stack.Cache != nil && rt.svc.stack.Cache.Ephemeral != nil {
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		ok, err := rt.svc.stack.Cache.Ephemeral.SetNX(ctx, oidcEphemeralTktPrefix+ticket, raw, rt.ttlFor(val.ExpiresAt))
		if err != nil {
			return fmt.Errorf("%w: %v", contracts.ErrUnavailable, err)
		}
		if !ok {
			return contracts.ErrConflict
		}
		return nil
	}
	now := rt.svc.now()
	rt.memMu.Lock()
	defer rt.memMu.Unlock()
	rt.pruneMemLocked(now)
	if len(rt.memTickets) >= defaultMaxOIDCTickets {
		return fmt.Errorf("%w: pending oidc link ticket capacity exceeded", contracts.ErrConflict)
	}
	if _, exists := rt.memTickets[ticket]; exists {
		return contracts.ErrConflict
	}
	rt.memTickets[ticket] = val
	return nil
}

func (rt *oidcRuntime) peekTicket(ctx context.Context, ticket string) (qalumOIDCLinkTicket, bool, error) {
	ticket = strings.TrimSpace(ticket)
	if ticket == "" {
		return qalumOIDCLinkTicket{}, false, nil
	}
	if rt.svc.stack.Cache != nil && rt.svc.stack.Cache.Ephemeral != nil {
		raw, found, err := rt.svc.stack.Cache.Ephemeral.Get(ctx, oidcEphemeralTktPrefix+ticket)
		if err != nil {
			return qalumOIDCLinkTicket{}, false, fmt.Errorf("%w: %v", contracts.ErrUnavailable, err)
		}
		if !found {
			return qalumOIDCLinkTicket{}, false, nil
		}
		var val qalumOIDCLinkTicket
		if err := json.Unmarshal(raw, &val); err != nil {
			return qalumOIDCLinkTicket{}, false, nil
		}
		return val, true, nil
	}
	now := rt.svc.now()
	rt.memMu.Lock()
	defer rt.memMu.Unlock()
	rt.pruneMemLocked(now)
	val, ok := rt.memTickets[ticket]
	return val, ok, nil
}

func (rt *oidcRuntime) takeTicket(ctx context.Context, ticket string) (qalumOIDCLinkTicket, bool, error) {
	ticket = strings.TrimSpace(ticket)
	if ticket == "" {
		return qalumOIDCLinkTicket{}, false, nil
	}
	if rt.svc.stack.Cache != nil && rt.svc.stack.Cache.Ephemeral != nil {
		raw, found, err := rt.svc.stack.Cache.Ephemeral.GetAndDelete(ctx, oidcEphemeralTktPrefix+ticket)
		if err != nil {
			return qalumOIDCLinkTicket{}, false, fmt.Errorf("%w: %v", contracts.ErrUnavailable, err)
		}
		if !found {
			return qalumOIDCLinkTicket{}, false, nil
		}
		var val qalumOIDCLinkTicket
		if err := json.Unmarshal(raw, &val); err != nil {
			return qalumOIDCLinkTicket{}, false, nil
		}
		return val, true, nil
	}
	rt.memMu.Lock()
	defer rt.memMu.Unlock()
	val, ok := rt.memTickets[ticket]
	delete(rt.memTickets, ticket)
	return val, ok, nil
}

func configProviderDisplayName(p config.OIDCProviderConfig) string {
	if lbl := strings.TrimSpace(p.Labels["display"]); lbl != "" {
		return lbl
	}
	if lbl := strings.TrimSpace(p.Labels["en"]); lbl != "" {
		return lbl
	}
	return p.ID
}

func (s *Service) defaultRegistrationMode(ctx context.Context) string {
	reg := strings.ToLower(strings.TrimSpace(s.settings.String(ctx, "identity.registration")))
	if reg == "" {
		return oidc.RegistrationApproval
	}
	return reg
}

func (s *Service) configOIDCProviderViews() []contracts.OIDCProviderView {
	out := make([]contracts.OIDCProviderView, 0, len(s.stack.Config.Identity.Providers))
	for _, p := range s.stack.Config.Identity.Providers {
		groupClaim := strings.TrimSpace(p.GroupsClaim)
		if groupClaim == "" {
			groupClaim = "groups"
		}
		out = append(out, contracts.OIDCProviderView{
			ID:            p.ID,
			DisplayName:   configProviderDisplayName(p),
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

func (s *Service) resolveConfigOIDCProvider(ctx context.Context, providerID string) (resolvedOIDCProvider, bool) {
	for _, cfgP := range s.stack.Config.Identity.Providers {
		if cfgP.ID != providerID {
			continue
		}
		regMode := strings.ToLower(strings.TrimSpace(cfgP.Registration))
		if regMode == "" {
			regMode = s.defaultRegistrationMode(ctx)
		}
		groupClaim := strings.TrimSpace(cfgP.GroupsClaim)
		if groupClaim == "" {
			groupClaim = "groups"
		}
		return resolvedOIDCProvider{
			ID:               cfgP.ID,
			Source:           contracts.OIDCSourceConfig,
			DisplayName:      configProviderDisplayName(cfgP),
			IssuerURL:        strings.TrimRight(strings.TrimSpace(cfgP.Issuer), "/"),
			ClientID:         strings.TrimSpace(cfgP.ClientID),
			ClientSecret:     cfgP.ClientSecret,
			Scopes:           domain.EnsureOpenIDScopes(cfgP.Scopes),
			Labels:           cfgP.Labels,
			GroupClaim:       groupClaim,
			AllowedGroups:    domain.CleanStringList(cfgP.AllowedGroups),
			AdminGroups:      domain.CleanStringList(cfgP.AdminGroups),
			RegistrationMode: regMode,
			Enabled:          true,
		}, true
	}
	return resolvedOIDCProvider{}, false
}

func (s *Service) resolveOIDCProviderInUOW(work context.Context, providerID string) (resolvedOIDCProvider, error) {
	if cfgP, ok := s.resolveConfigOIDCProvider(work, providerID); ok {
		return cfgP, nil
	}
	p, err := s.stack.OIDCStore.GetProvider(work, foundation.HostTenantID, providerID)
	if err != nil {
		return resolvedOIDCProvider{}, mapOIDCErr(err)
	}
	var adminGroups []string
	var labels map[string]string
	if ext, ok := s.meta.(oidcMetaStore); ok {
		if meta, found, merr := ext.GetOIDCProviderMeta(work, providerID); merr == nil && found {
			adminGroups = domain.CleanStringList(meta.AdminGroups)
			labels = meta.Labels
		}
	} else if metaMap, merr := s.meta.ListOIDCProviderMeta(work); merr == nil {
		adminGroups = domain.CleanStringList(metaMap[providerID].AdminGroups)
		labels = metaMap[providerID].Labels
	}
	if adminGroups == nil {
		adminGroups = []string{}
	}
	regMode := strings.ToLower(strings.TrimSpace(p.RegistrationMode))
	if regMode == "" {
		regMode = s.defaultRegistrationMode(work)
	}
	groupClaim := strings.TrimSpace(p.GroupClaim)
	if groupClaim == "" {
		groupClaim = "groups"
	}
	return resolvedOIDCProvider{
		ID:                 p.ID,
		Source:             contracts.OIDCSourceUI,
		DisplayName:        p.Name,
		IssuerURL:          strings.TrimRight(strings.TrimSpace(p.IssuerURL), "/"),
		ClientID:           strings.TrimSpace(p.ClientID),
		ClientSecretEnc:    p.ClientSecretEnc,
		Scopes:             domain.EnsureOpenIDScopes(p.Scopes),
		Labels:             labels,
		GroupClaim:         groupClaim,
		AllowedGroups:      domain.CleanStringList(p.AllowedGroups),
		AdminGroups:        adminGroups,
		RegistrationMode:   regMode,
		CAPEM:              strings.TrimSpace(p.CAPEM),
		InsecureSkipVerify: p.InsecureSkipVerify,
		Enabled:            p.Enabled,
	}, nil
}

func (s *Service) resolveOIDCProvider(ctx context.Context, providerID string) (resolvedOIDCProvider, error) {
	if cfgP, ok := s.resolveConfigOIDCProvider(ctx, providerID); ok {
		return cfgP, nil
	}
	if _, inUOW := s.stack.UOW.Current(ctx); inUOW {
		return s.resolveOIDCProviderInUOW(ctx, providerID)
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return resolvedOIDCProvider{}, err
	}
	var out resolvedOIDCProvider
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var rerr error
		out, rerr = s.resolveOIDCProviderInUOW(work, providerID)
		return rerr
	})
	return out, err
}

func (s *Service) decryptProviderSecret(ctx context.Context, p resolvedOIDCProvider) (string, error) {
	if p.Source == contracts.OIDCSourceConfig {
		return p.ClientSecret, nil
	}
	if p.ClientSecretEnc == "" {
		return "", nil
	}
	plain, err := s.stack.Encryptor.Decrypt(ctx, keyring.PurposeOIDCSecret, []byte(p.ClientSecretEnc), oidcSecretAAD(foundation.HostTenantID, p.ID))
	if err != nil {
		return "", err
	}
	return string(plain), nil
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
			Scopes:             domain.CleanStringList(p.Scopes),
			Labels:             meta.Labels,
			GroupsClaim:        p.GroupClaim,
			AllowedGroups:      domain.CleanStringList(p.AllowedGroups),
			AdminGroups:        domain.CleanStringList(meta.AdminGroups),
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
// Empty ClientSecret is accepted for public PKCE clients.
func (s *Service) CreateOIDCProvider(ctx context.Context, actorID string, in contracts.OIDCProviderInput) (contracts.OIDCProviderView, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermSettingsWrite)
	if err != nil {
		return contracts.OIDCProviderView{}, err
	}
	if err := domain.ValidateOIDCProviderInput(in); err != nil {
		return contracts.OIDCProviderView{}, err
	}
	id := strings.TrimSpace(in.ID)
	issuer := strings.TrimRight(strings.TrimSpace(in.Issuer), "/")
	if err := validateOIDCNetworkURL(issuer, s.oidcNetPolicy()); err != nil {
		return contracts.OIDCProviderView{}, err
	}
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
	scopes := domain.EnsureOpenIDScopes(in.Scopes)
	allowedGroups := domain.CleanStringList(in.AllowedGroups)
	adminGroups := domain.CleanStringList(in.AdminGroups)
	regMode := strings.ToLower(strings.TrimSpace(in.Registration))
	caPEM := strings.TrimSpace(in.CAPEM)
	secret := strings.TrimSpace(in.ClientSecret)
	defaultRedirect := foundation.ControlBaseURL(s.stack.Config.Control.Host) + "/v1/console/auth/oidc/callback"

	var out contracts.OIDCProviderView
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := s.stack.OIDCStore.GetProvider(work, foundation.HostTenantID, id); err == nil {
			return contracts.ErrConflict
		} else if !errors.Is(err, oidc.ErrProviderNotFound) {
			return err
		}
		var secretEnc string
		if secret != "" {
			sealed, err := s.stack.Encryptor.Encrypt(work, keyring.PurposeOIDCSecret, []byte(secret), oidcSecretAAD(foundation.HostTenantID, id))
			if err != nil {
				return err
			}
			secretEnc = string(sealed)
		}
		now := s.now()
		saved := oidc.ProviderConfig{
			TenantID:           foundation.HostTenantID,
			ID:                 id,
			Name:               displayName,
			IssuerURL:          issuer,
			ClientID:           strings.TrimSpace(in.ClientID),
			ClientSecretEnc:    secretEnc,
			RedirectURL:        defaultRedirect,
			Scopes:             scopes,
			GroupClaim:         groupClaim,
			GroupRoleMap:       map[string]string{},
			AllowedGroups:      allowedGroups,
			RegistrationMode:   regMode,
			CAPEM:              caPEM,
			InsecureSkipVerify: in.InsecureSkipVerify,
			Enabled:            enabled,
			CreatedAt:          now,
			UpdatedAt:          now,
		}
		if err := s.stack.OIDCStore.UpsertProvider(work, saved); err != nil {
			return mapOIDCErr(err)
		}
		if err := s.meta.UpsertOIDCProviderMeta(work, accessdb.OIDCProviderMeta{
			ProviderID:  id,
			AdminGroups: adminGroups,
			Labels:      in.Labels,
		}, now); err != nil {
			return err
		}
		created := saved.CreatedAt
		updated := saved.UpdatedAt
		inactiveReason := ""
		if !saved.Enabled {
			inactiveReason = "disabled"
		}
		out = contracts.OIDCProviderView{
			ID:                 saved.ID,
			DisplayName:        saved.Name,
			Issuer:             saved.IssuerURL,
			ClientID:           saved.ClientID,
			HasSecret:          saved.ClientSecretEnc != "",
			Source:             contracts.OIDCSourceUI,
			Editable:           true,
			Enabled:            saved.Enabled,
			Scopes:             saved.Scopes,
			Labels:             in.Labels,
			GroupsClaim:        saved.GroupClaim,
			AllowedGroups:      saved.AllowedGroups,
			AdminGroups:        adminGroups,
			Registration:       saved.RegistrationMode,
			CAPEM:              saved.CAPEM,
			InsecureSkipVerify: saved.InsecureSkipVerify,
			Active:             saved.Enabled,
			InactiveReason:     inactiveReason,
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

// UpdateOIDCProvider updates a UI-managed OIDC provider (including shadowed UI
// providers), refusing config-only providers (ErrOIDCReadOnly), immutable
// issuer edits (ErrInvalid), and lockout changes (ErrOIDCLockout).
func (s *Service) UpdateOIDCProvider(ctx context.Context, actorID string, in contracts.OIDCProviderInput) (contracts.OIDCProviderView, error) {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermSettingsWrite)
	if err != nil {
		return contracts.OIDCProviderView{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return contracts.OIDCProviderView{}, fmt.Errorf("%w: provider id is required", contracts.ErrInvalid)
	}
	defaultRedirect := foundation.ControlBaseURL(s.stack.Config.Control.Host) + "/v1/console/auth/oidc/callback"

	var out contracts.OIDCProviderView
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		existing, err := s.stack.OIDCStore.GetProvider(work, foundation.HostTenantID, id)
		if err != nil {
			if errors.Is(err, oidc.ErrProviderNotFound) {
				if s.isConfigOIDCProvider(id) {
					return contracts.ErrOIDCReadOnly
				}
				return contracts.ErrNotFound
			}
			return err
		}
		var existingMeta accessdb.OIDCProviderMeta
		if ext, ok := s.meta.(oidcMetaStore); ok {
			if m, found, merr := ext.GetOIDCProviderMeta(work, id); merr != nil {
				return merr
			} else if found {
				existingMeta = m
			}
		} else if metaMap, merr := s.meta.ListOIDCProviderMeta(work); merr != nil {
			return merr
		} else {
			existingMeta = metaMap[id]
		}

		reqIssuer := strings.TrimRight(strings.TrimSpace(in.Issuer), "/")
		if reqIssuer == "" {
			reqIssuer = existing.IssuerURL
		} else if reqIssuer != existing.IssuerURL {
			return fmt.Errorf("%w: issuer cannot change", contracts.ErrInvalid)
		}

		checkIn := in
		checkIn.ID = id
		checkIn.Issuer = reqIssuer
		if err := domain.ValidateOIDCProviderInput(checkIn); err != nil {
			return err
		}

		enabled := existing.Enabled
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		labels := existingMeta.Labels
		if in.Labels != nil {
			labels = in.Labels
		}
		secretEnc := existing.ClientSecretEnc
		if secret := strings.TrimSpace(in.ClientSecret); secret != "" {
			sealed, err := s.stack.Encryptor.Encrypt(work, keyring.PurposeOIDCSecret, []byte(secret), oidcSecretAAD(foundation.HostTenantID, id))
			if err != nil {
				return err
			}
			secretEnc = string(sealed)
		}
		displayName := strings.TrimSpace(in.DisplayName)
		if displayName == "" {
			displayName = id
		}
		groupClaim := strings.TrimSpace(in.GroupsClaim)
		if groupClaim == "" {
			groupClaim = "groups"
		}
		scopes := domain.EnsureOpenIDScopes(in.Scopes)
		allowedGroups := domain.CleanStringList(in.AllowedGroups)
		adminGroups := domain.CleanStringList(in.AdminGroups)
		regMode := strings.ToLower(strings.TrimSpace(in.Registration))
		caPEM := existing.CAPEM
		if in.CAPEMSet || strings.TrimSpace(in.CAPEM) != "" {
			caPEM = strings.TrimSpace(in.CAPEM)
		}

		all, err := s.listOIDCProvidersInUOW(work)
		if err != nil {
			return err
		}
		if err := domain.CheckNotLastLoginMethod(s.LocalAccountsEnabled(), all, id, enabled); err != nil {
			return err
		}

		now := s.now()
		groupRoleMap := existing.GroupRoleMap
		if groupRoleMap == nil {
			groupRoleMap = map[string]string{}
		}
		saved := oidc.ProviderConfig{
			TenantID:           foundation.HostTenantID,
			ID:                 id,
			Name:               displayName,
			IssuerURL:          reqIssuer,
			ClientID:           strings.TrimSpace(in.ClientID),
			ClientSecretEnc:    secretEnc,
			RedirectURL:        defaultRedirect,
			Scopes:             scopes,
			GroupClaim:         groupClaim,
			GroupRoleMap:       groupRoleMap,
			AllowedGroups:      allowedGroups,
			RegistrationMode:   regMode,
			CAPEM:              caPEM,
			InsecureSkipVerify: in.InsecureSkipVerify,
			Enabled:            enabled,
			CreatedAt:          existing.CreatedAt,
			UpdatedAt:          now,
			Generation:         existing.Generation,
			Revision:           existing.Revision + 1,
			Incarnation:        existing.Incarnation,
		}
		if existing.Revision == math.MaxInt64 {
			return contracts.ErrConflict
		}
		if saved.ClientID != existing.ClientID {
			if existing.Generation == math.MaxInt64 {
				return contracts.ErrConflict
			}
			saved.Generation++
		}
		if err := s.stack.OIDCStore.CompareAndSwapProvider(work, saved, existing.Revision); err != nil {
			return mapOIDCErr(err)
		}
		if err := s.meta.UpsertOIDCProviderMeta(work, accessdb.OIDCProviderMeta{
			ProviderID:  id,
			AdminGroups: adminGroups,
			Labels:      labels,
		}, now); err != nil {
			return err
		}
		created := saved.CreatedAt
		updated := saved.UpdatedAt
		active := saved.Enabled
		inactiveReason := ""
		if s.isConfigOIDCProvider(id) {
			active = false
			inactiveReason = "shadowed_by_config"
		} else if !saved.Enabled {
			active = false
			inactiveReason = "disabled"
		}
		out = contracts.OIDCProviderView{
			ID:                 saved.ID,
			DisplayName:        saved.Name,
			Issuer:             saved.IssuerURL,
			ClientID:           saved.ClientID,
			HasSecret:          saved.ClientSecretEnc != "",
			Source:             contracts.OIDCSourceUI,
			Editable:           true,
			Enabled:            saved.Enabled,
			Scopes:             saved.Scopes,
			Labels:             labels,
			GroupsClaim:        saved.GroupClaim,
			AllowedGroups:      saved.AllowedGroups,
			AdminGroups:        adminGroups,
			Registration:       saved.RegistrationMode,
			CAPEM:              saved.CAPEM,
			InsecureSkipVerify: saved.InsecureSkipVerify,
			Active:             active,
			InactiveReason:     inactiveReason,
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

// DeleteOIDCProvider deletes a UI-managed OIDC provider (including shadowed UI
// providers), refusing config-only providers (ErrOIDCReadOnly) and lockout
// changes (ErrOIDCLockout). External identity links in qalum_external_identities
// are intentionally preserved so re-creating the provider restores user sign-in.
func (s *Service) DeleteOIDCProvider(ctx context.Context, actorID, providerID string) error {
	actorCtx, err := s.requirePerm(ctx, actorID, foundation.PermSettingsWrite)
	if err != nil {
		return err
	}
	providerID = strings.TrimSpace(providerID)
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := s.stack.OIDCStore.GetProvider(work, foundation.HostTenantID, providerID); err != nil {
			if errors.Is(err, oidc.ErrProviderNotFound) {
				if s.isConfigOIDCProvider(providerID) {
					return contracts.ErrOIDCReadOnly
				}
				return contracts.ErrNotFound
			}
			return err
		}
		all, err := s.listOIDCProvidersInUOW(work)
		if err != nil {
			return err
		}
		if err := domain.CheckNotLastLoginMethod(s.LocalAccountsEnabled(), all, providerID, false); err != nil {
			return err
		}
		if err := s.stack.OIDCStore.DeleteProvider(work, foundation.HostTenantID, providerID); err != nil {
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

// BeginOIDCAuth starts an Auth-Code + PKCE (S256) OIDC sign-in flow against providerID.
func (s *Service) BeginOIDCAuth(ctx context.Context, providerID, redirectURL string) (contracts.OIDCStartResult, error) {
	providerID = strings.TrimSpace(providerID)
	p, err := s.resolveOIDCProvider(ctx, providerID)
	if err != nil {
		return contracts.OIDCStartResult{}, err
	}
	if !p.Enabled {
		return contracts.OIDCStartResult{}, contracts.ErrUnauthorized
	}
	pol := s.oidcNetPolicy()
	if err := validateOIDCNetworkURL(p.IssuerURL, pol); err != nil {
		return contracts.OIDCStartResult{}, err
	}
	redir := strings.TrimSpace(redirectURL)
	if redir == "" {
		redir = foundation.ControlBaseURL(s.stack.Config.Control.Host) + "/v1/console/auth/oidc/callback"
	}

	cli, cleanup, err := s.oidc.httpClientFor(p.CAPEM, p.InsecureSkipVerify)
	if err != nil {
		return contracts.OIDCStartResult{}, err
	}
	defer cleanup()

	oidcCtx := gooidc.ClientContext(ctx, cli)
	discovered, err := gooidc.NewProvider(oidcCtx, p.IssuerURL)
	if err != nil {
		return contracts.OIDCStartResult{}, err
	}
	if err := validateOIDCNetworkURL(discovered.Endpoint().AuthURL, pol); err != nil {
		return contracts.OIDCStartResult{}, err
	}

	state, err := randomOIDCToken(24)
	if err != nil {
		return contracts.OIDCStartResult{}, err
	}
	nonce, err := randomOIDCToken(24)
	if err != nil {
		return contracts.OIDCStartResult{}, err
	}
	verifier := oauth2.GenerateVerifier()

	if err := s.oidc.putState(ctx, state, qalumOIDCAuthState{
		TenantID:     foundation.HostTenantID,
		ProviderID:   providerID,
		Nonce:        nonce,
		CodeVerifier: verifier,
		RedirectURL:  redir,
		ExpiresAt:    s.now().Add(s.oidc.stateTTL),
	}); err != nil {
		return contracts.OIDCStartResult{}, err
	}

	oauthCfg := &oauth2.Config{
		ClientID:    p.ClientID,
		RedirectURL: redir,
		Endpoint:    discovered.Endpoint(),
		Scopes:      domain.EnsureOpenIDScopes(p.Scopes),
	}
	authURL := oauthCfg.AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(verifier),
		gooidc.Nonce(nonce),
	)
	return contracts.OIDCStartResult{
		AuthURL: authURL,
		State:   state,
	}, nil
}

// HandleOIDCCallback completes the OIDC code exchange with PKCE, validates
// global AllowedClaims and provider AllowedGroups, resolves links by
// (issuer, subject) in qalum_external_identities, syncs claim-derived admin
// roles (provider AdminGroups + global AdminClaim), or returns a LinkTicket.
func (s *Service) HandleOIDCCallback(ctx context.Context, providerID, state, code, redirectURL, clientIP, userAgent string) (contracts.OIDCCallbackResult, error) {
	providerID = strings.TrimSpace(providerID)
	state = strings.TrimSpace(state)
	code = strings.TrimSpace(code)
	if providerID == "" || state == "" || code == "" {
		return contracts.OIDCCallbackResult{}, contracts.ErrUnauthorized
	}

	now := s.now()
	pending, ok, err := s.oidc.takeState(ctx, state)
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}
	if !ok || pending.TenantID != foundation.HostTenantID || pending.ProviderID != providerID || !pending.ExpiresAt.After(now) {
		return contracts.OIDCCallbackResult{}, contracts.ErrUnauthorized
	}

	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}

	// Resolve provider and decrypt optional secret in a short ReadOnly UOW
	// so no DB transaction is held open across outbound IdP network calls.
	var p resolvedOIDCProvider
	var clientSecret string
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var rerr error
		p, rerr = s.resolveOIDCProviderInUOW(work, providerID)
		if rerr != nil {
			return rerr
		}
		if !p.Enabled {
			return contracts.ErrUnauthorized
		}
		clientSecret, rerr = s.decryptProviderSecret(work, p)
		return rerr
	})
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}

	pol := s.oidcNetPolicy()
	if err := validateOIDCNetworkURL(p.IssuerURL, pol); err != nil {
		return contracts.OIDCCallbackResult{}, err
	}

	cli, cleanup, err := s.oidc.httpClientFor(p.CAPEM, p.InsecureSkipVerify)
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}
	defer cleanup()

	oidcCtx := gooidc.ClientContext(ctx, cli)
	discovered, err := gooidc.NewProvider(oidcCtx, p.IssuerURL)
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}
	if err := validateOIDCNetworkURL(discovered.Endpoint().TokenURL, pol); err != nil {
		return contracts.OIDCCallbackResult{}, err
	}

	redir := strings.TrimSpace(redirectURL)
	if redir == "" {
		redir = pending.RedirectURL
	}
	if redir == "" {
		redir = foundation.ControlBaseURL(s.stack.Config.Control.Host) + "/v1/console/auth/oidc/callback"
	}

	oauthCfg := &oauth2.Config{
		ClientID:     p.ClientID,
		ClientSecret: clientSecret,
		RedirectURL:  redir,
		Endpoint:     discovered.Endpoint(),
		Scopes:       domain.EnsureOpenIDScopes(p.Scopes),
	}
	tok, err := oauthCfg.Exchange(oidcCtx, code, oauth2.VerifierOption(pending.CodeVerifier))
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}
	rawIDToken, ok := tok.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return contracts.OIDCCallbackResult{}, fmt.Errorf("%w: missing id_token", contracts.ErrUnauthorized)
	}
	verifier := discovered.Verifier(&gooidc.Config{
		ClientID: p.ClientID,
		Now:      s.now,
	})
	idToken, err := verifier.Verify(oidcCtx, rawIDToken)
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}
	if idToken.Nonce != pending.Nonce {
		return contracts.OIDCCallbackResult{}, contracts.ErrUnauthorized
	}
	subject := strings.TrimSpace(idToken.Subject)
	if subject == "" {
		return contracts.OIDCCallbackResult{}, fmt.Errorf("%w: missing subject claim", contracts.ErrUnauthorized)
	}

	var rawClaims map[string]json.RawMessage
	if err := idToken.Claims(&rawClaims); err != nil {
		return contracts.OIDCCallbackResult{}, err
	}
	email := extractOIDCStringClaim(rawClaims, "email")
	emailVerified := extractOIDCBoolClaim(rawClaims, "email_verified")
	displayName := extractOIDCStringClaim(rawClaims, "name")
	if displayName == "" {
		displayName = extractOIDCStringClaim(rawClaims, "preferred_username")
	}
	groups := domain.ExtractNestedStringSliceClaim(rawClaims, p.GroupClaim)

	// Enforce global AllowedClaims and provider AllowedGroups BEFORE issuing tokens or tickets.
	if len(s.stack.Config.Identity.AllowedClaims) > 0 && !domain.MatchesAllowedClaims(rawClaims, s.stack.Config.Identity.AllowedClaims) {
		return contracts.OIDCCallbackResult{}, contracts.ErrOIDCGroupDenied
	}
	if len(p.AllowedGroups) > 0 && !domain.MatchesAnyGroup(groups, p.AllowedGroups) {
		return contracts.OIDCCallbackResult{}, contracts.ErrOIDCGroupDenied
	}

	issuerURL := strings.TrimRight(strings.TrimSpace(idToken.Issuer), "/")
	if issuerURL == "" {
		issuerURL = p.IssuerURL
	}

	ext, err := s.extStore()
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}

	var outTokens *contracts.AuthTokens
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		link, found, err := ext.GetExternalIdentityByIssuerSubject(work, issuerURL, subject)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}
		acc, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, link.AccountID)
		if err != nil {
			if errors.Is(err, modid.ErrNotFound) {
				// Clean up stale link pointing to a removed account and fall through to unbound.
				_, derr := ext.DeleteExternalIdentityByIssuerSubject(work, issuerURL, subject)
				return derr
			}
			return err
		}
		switch acc.State {
		case modid.StatePending:
			return contracts.ErrAccountPending
		case modid.StateSuspended, modid.StateRejected:
			return contracts.ErrAccountSuspended
		}

		// Refresh link metadata (provider_id in case recreated under a new ID, email, verified flag).
		if err := ext.UpsertExternalIdentity(work, accessdb.ExternalIdentity{
			IssuerURL:       issuerURL,
			ExternalSubject: subject,
			ProviderID:      providerID,
			AccountID:       acc.ID,
			Email:           email,
			EmailVerified:   emailVerified,
			LinkedAt:        link.LinkedAt,
		}); err != nil {
			return err
		}

		// ID-011: only ever store verified emails onto Account (never unverified).
		if emailVerified && acc.Email == "" && isValidOIDCEmail(email) {
			normEmail := strings.ToLower(strings.TrimSpace(email))
			if _, ferr := s.stack.IdentityStore.FindAccountByIdentifier(work, foundation.HostTenantID, normEmail); errors.Is(ferr, modid.ErrNotFound) {
				if updated, uerr := s.stack.Identity.UpdateProfile(work, foundation.HostTenantID, acc.ID, acc.DisplayName, &normEmail); uerr != nil {
					return mapIdentityErr(uerr)
				} else {
					acc = updated
				}
			}
		}

		// Sync admin role unconditionally from both provider AdminGroups and global AdminClaim
		// so clearing admin groups/claims properly revokes prior claim-granted admin.
		shouldAdmin := s.shouldGrantOIDCAdminInUOW(work, providerID, groups, rawClaims)
		if err := s.syncClaimRoleInUOW(work, acc.ID, foundation.RoleAdmin, shouldAdmin); err != nil {
			return err
		}

		tokens, err := s.stack.Identity.IssueTokensForExternalLogin(work, foundation.HostTenantID, acc.ID, providerID, clientIP, userAgent)
		if err != nil {
			return mapIdentityErr(err)
		}
		accView, err := s.mapAccountWithRoles(work, tokens.Account)
		if err != nil {
			return err
		}
		if err := s.recordAuditInUOW(work, accView.ID, "", "console_login", map[string]any{
			"method":      "oidc",
			"provider_id": providerID,
			"issuer":      issuerURL,
			"session_id":  tokens.SessionID,
			"client_ip":   clientIP,
		}); err != nil {
			return err
		}
		outTokens = &contracts.AuthTokens{
			Account:      accView,
			SessionID:    tokens.SessionID,
			SessionToken: tokens.SessionToken,
			AccessToken:  tokens.AccessToken,
			RefreshToken: tokens.RefreshToken,
			ExpiresAt:    tokens.ExpiresAt,
		}
		return nil
	})
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}

	if outTokens != nil {
		return contracts.OIDCCallbackResult{
			Status:        string(oidc.CallbackAuthenticated),
			Tokens:        outTokens,
			ProviderID:    providerID,
			Email:         email,
			EmailVerified: emailVerified,
			DisplayName:   displayName,
			Groups:        groups,
			Registration:  p.RegistrationMode,
		}, nil
	}

	// Unbound external subject: issue short-lived LinkTicket for create/bind completion.
	rawTicket, err := randomOIDCToken(24)
	if err != nil {
		return contracts.OIDCCallbackResult{}, err
	}
	ticket := "olt_" + rawTicket
	if err := s.oidc.putTicket(ctx, ticket, qalumOIDCLinkTicket{
		TenantID:      foundation.HostTenantID,
		ProviderID:    providerID,
		IssuerURL:     issuerURL,
		Subject:       subject,
		Email:         email,
		EmailVerified: emailVerified,
		DisplayName:   displayName,
		Groups:        slices.Clone(groups),
		RawClaims:     rawClaims,
		ExpiresAt:     s.now().Add(s.oidc.ticketTTL),
	}); err != nil {
		return contracts.OIDCCallbackResult{}, err
	}

	return contracts.OIDCCallbackResult{
		Status:        string(oidc.CallbackUnbound),
		LinkTicket:    ticket,
		ProviderID:    providerID,
		Email:         email,
		EmailVerified: emailVerified,
		DisplayName:   displayName,
		Groups:        groups,
		Registration:  p.RegistrationMode,
	}, nil
}

// PeekOIDCLinkTicket previews an unconsumed LinkTicket for the console link/create page.
func (s *Service) PeekOIDCLinkTicket(ctx context.Context, ticket string) (contracts.OIDCLinkTicketPreview, error) {
	t, ok, err := s.oidc.peekTicket(ctx, ticket)
	if err != nil {
		return contracts.OIDCLinkTicketPreview{}, err
	}
	if !ok || t.TenantID != foundation.HostTenantID || !t.ExpiresAt.After(s.now()) {
		return contracts.OIDCLinkTicketPreview{}, contracts.ErrUnauthorized
	}
	return contracts.OIDCLinkTicketPreview{
		ProviderID:    t.ProviderID,
		Issuer:        t.IssuerURL,
		Subject:       t.Subject,
		Email:         t.Email,
		EmailVerified: t.EmailVerified,
		DisplayName:   t.DisplayName,
		Registration:  s.effectiveProviderRegistration(ctx, t.ProviderID),
		LocalAccounts: s.LocalAccountsEnabled(),
		ExpiresAt:     t.ExpiresAt,
	}, nil
}

// CompleteOIDCUnboundCreate finishes unbound OIDC account creation inside a
// single ReadWrite UOW (atomically persisting the account + qalum_external_identities
// + roles + audit). Registration="disabled" refuses without destroying the ticket.
func (s *Service) CompleteOIDCUnboundCreate(ctx context.Context, ticket, username, clientIP, userAgent string) (contracts.AuthTokens, contracts.Account, error) {
	peeked, ok, err := s.oidc.peekTicket(ctx, ticket)
	if err != nil {
		return contracts.AuthTokens{}, contracts.Account{}, err
	}
	if !ok || peeked.TenantID != foundation.HostTenantID || !peeked.ExpiresAt.After(s.now()) {
		return contracts.AuthTokens{}, contracts.Account{}, contracts.ErrUnauthorized
	}

	ext, err := s.extStore()
	if err != nil {
		return contracts.AuthTokens{}, contracts.Account{}, err
	}
	sysCtx, err := s.bindSystem(ctx)
	if err != nil {
		return contracts.AuthTokens{}, contracts.Account{}, err
	}

	// ID-011: only persist verified email onto Account.
	var accountEmail string
	if peeked.EmailVerified && isValidOIDCEmail(peeked.Email) {
		accountEmail = strings.ToLower(strings.TrimSpace(peeked.Email))
	}
	uname := strings.TrimSpace(username)
	if uname == "" && accountEmail == "" {
		uname = synthesizeOIDCUsername(peeked.IssuerURL, peeked.Subject)
	}

	var outTokens contracts.AuthTokens
	var outAcc contracts.Account
	var pending bool
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		prov, err := s.resolveOIDCProviderInUOW(work, peeked.ProviderID)
		if err != nil {
			if errors.Is(err, contracts.ErrNotFound) {
				return contracts.ErrUnauthorized
			}
			return err
		}
		if !prov.Enabled {
			return contracts.ErrUnauthorized
		}

		var initialState modid.AccountState
		switch prov.RegistrationMode {
		case oidc.RegistrationDisabled:
			return contracts.ErrOIDCRegistrationDisabled
		case oidc.RegistrationAuto:
			initialState = modid.StateActive
		default:
			initialState = modid.StatePending
		}

		if _, found, err := ext.GetExternalIdentityByIssuerSubject(work, peeked.IssuerURL, peeked.Subject); err != nil {
			return err
		} else if found {
			return contracts.ErrConflict
		}

		acc, err := s.stack.Identity.CreateExternalAccountWithOptions(work, modid.ExternalAccountRequest{
			TenantID:     foundation.HostTenantID,
			Email:        accountEmail,
			Username:     uname,
			DisplayName:  strings.TrimSpace(peeked.DisplayName),
			InitialState: initialState,
		})
		if err != nil {
			return mapIdentityErr(err)
		}

		if err := ext.UpsertExternalIdentity(work, accessdb.ExternalIdentity{
			IssuerURL:       peeked.IssuerURL,
			ExternalSubject: peeked.Subject,
			ProviderID:      peeked.ProviderID,
			AccountID:       acc.ID,
			Email:           peeked.Email,
			EmailVerified:   peeked.EmailVerified,
			LinkedAt:        s.now(),
		}); err != nil {
			return err
		}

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

		if acc.State == modid.StatePending {
			pending = true
			if err := s.recordAuditInUOW(work, acc.ID, "", "principal_created", map[string]any{
				"provider_id": peeked.ProviderID,
				"issuer":      peeked.IssuerURL,
				"status":      string(contracts.StatusPendingApproval),
			}); err != nil {
				return err
			}
			outAcc, err = s.mapAccountWithRoles(work, acc)
			if err != nil {
				return err
			}
		} else {
			if s.shouldGrantOIDCAdminInUOW(work, peeked.ProviderID, peeked.Groups, peeked.RawClaims) {
				if err := s.syncClaimRoleInUOW(work, acc.ID, foundation.RoleAdmin, true); err != nil {
					return err
				}
			}
			tokens, err := s.stack.Identity.IssueTokensForExternalLogin(work, foundation.HostTenantID, acc.ID, peeked.ProviderID, clientIP, userAgent)
			if err != nil {
				return mapIdentityErr(err)
			}
			if err := s.recordAuditInUOW(work, acc.ID, "", "principal_created", map[string]any{
				"provider_id": peeked.ProviderID,
				"issuer":      peeked.IssuerURL,
				"status":      string(contracts.StatusActive),
			}); err != nil {
				return err
			}
			outAcc, err = s.mapAccountWithRoles(work, tokens.Account)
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
		}

		// Consume the ticket atomically right before commit so validation/conflict
		// failures never destroy a still-usable link ticket and concurrent replays roll back.
		consumed, found, err := s.oidc.takeTicket(work, ticket)
		if err != nil {
			return err
		}
		if !found || consumed.TenantID != foundation.HostTenantID || !consumed.ExpiresAt.After(s.now()) {
			return contracts.ErrUnauthorized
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
	peeked, ok, err := s.oidc.peekTicket(ctx, ticket)
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	if !ok || peeked.TenantID != foundation.HostTenantID || !peeked.ExpiresAt.After(s.now()) {
		return contracts.AuthTokens{}, contracts.ErrUnauthorized
	}
	return s.completeOIDCBindInUOW(actorCtx, actorID, ticket, peeked, clientIP, userAgent)
}

// CompleteOIDCUnboundBindPassword implements AUTH-051: an unauthenticated caller
// proves ownership of a local account via password (guarded by LoginThrottler,
// without creating a throwaway session or bogus login/logout audit events) and
// binds the pending OIDC LinkTicket to that local account.
func (s *Service) CompleteOIDCUnboundBindPassword(ctx context.Context, ticket, identifier, password, clientIP, userAgent string) (contracts.AuthTokens, error) {
	if !s.LocalAccountsEnabled() {
		return contracts.AuthTokens{}, contracts.ErrLocalAccountsDisabled
	}
	peeked, ok, err := s.oidc.peekTicket(ctx, ticket)
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	if !ok || peeked.TenantID != foundation.HostTenantID || !peeked.ExpiresAt.After(s.now()) {
		return contracts.AuthTokens{}, contracts.ErrUnauthorized
	}

	acc, err := s.VerifyLocalPassword(ctx, identifier, password, clientIP)
	if err != nil {
		return contracts.AuthTokens{}, err
	}

	actorCtx, err := s.requirePerm(ctx, acc.ID, foundation.PermIdentitiesBind)
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	return s.completeOIDCBindInUOW(actorCtx, acc.ID, ticket, peeked, clientIP, userAgent)
}

func (s *Service) completeOIDCBindInUOW(actorCtx context.Context, accountID, ticket string, peeked qalumOIDCLinkTicket, clientIP, userAgent string) (contracts.AuthTokens, error) {
	ext, err := s.extStore()
	if err != nil {
		return contracts.AuthTokens{}, err
	}
	var out contracts.AuthTokens
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		prov, err := s.resolveOIDCProviderInUOW(work, peeked.ProviderID)
		if err != nil {
			if errors.Is(err, contracts.ErrNotFound) {
				return contracts.ErrUnauthorized
			}
			return err
		}
		if !prov.Enabled {
			return contracts.ErrUnauthorized
		}

		acc, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, accountID)
		if err != nil {
			return mapIdentityErr(err)
		}
		switch acc.State {
		case modid.StatePending:
			return contracts.ErrAccountPending
		case modid.StateSuspended, modid.StateRejected:
			return contracts.ErrAccountSuspended
		}

		if _, found, err := ext.GetExternalIdentityByIssuerSubject(work, peeked.IssuerURL, peeked.Subject); err != nil {
			return err
		} else if found {
			return contracts.ErrConflict
		}

		if err := ext.UpsertExternalIdentity(work, accessdb.ExternalIdentity{
			IssuerURL:       peeked.IssuerURL,
			ExternalSubject: peeked.Subject,
			ProviderID:      peeked.ProviderID,
			AccountID:       accountID,
			Email:           peeked.Email,
			EmailVerified:   peeked.EmailVerified,
			LinkedAt:        s.now(),
		}); err != nil {
			return err
		}

		shouldAdmin := s.shouldGrantOIDCAdminInUOW(work, peeked.ProviderID, peeked.Groups, peeked.RawClaims)
		if err := s.syncClaimRoleInUOW(work, accountID, foundation.RoleAdmin, shouldAdmin); err != nil {
			return err
		}

		tokens, err := s.stack.Identity.IssueTokensForExternalLogin(work, foundation.HostTenantID, accountID, peeked.ProviderID, clientIP, userAgent)
		if err != nil {
			return mapIdentityErr(err)
		}
		accView, err := s.mapAccountWithRoles(work, tokens.Account)
		if err != nil {
			return err
		}
		if err := s.recordAuditInUOW(work, accountID, "", "identity_bound", map[string]any{
			"actor_id":    accountID,
			"provider_id": peeked.ProviderID,
			"issuer":      peeked.IssuerURL,
		}); err != nil {
			return err
		}

		// Consume the ticket atomically right before commit.
		consumed, found, err := s.oidc.takeTicket(work, ticket)
		if err != nil {
			return err
		}
		if !found || consumed.TenantID != foundation.HostTenantID || !consumed.ExpiresAt.After(s.now()) {
			return contracts.ErrUnauthorized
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
	ext, err := s.extStore()
	if err != nil {
		return nil, err
	}
	var out []contracts.OIDCLinkInfo
	err = s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		links, err := ext.ListAccountExternalIdentities(work, targetID)
		if err != nil {
			return err
		}
		out = make([]contracts.OIDCLinkInfo, 0, len(links))
		for _, l := range links {
			out = append(out, contracts.OIDCLinkInfo{
				ProviderID:      l.ProviderID,
				Issuer:          l.IssuerURL,
				ExternalSubject: l.ExternalSubject,
				Email:           l.Email,
				EmailVerified:   l.EmailVerified,
				LinkedAt:        l.LinkedAt,
			})
		}
		return nil
	})
	return out, err
}

// UnbindAccountOIDCLink removes an external OIDC link from targetID while
// refusing to remove the account's only remaining sign-in method.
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
	providerID = strings.TrimSpace(providerID)
	externalSubject = strings.TrimSpace(externalSubject)
	if providerID == "" || externalSubject == "" {
		return contracts.ErrNotFound
	}
	ext, err := s.extStore()
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(actorCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		acc, err := s.stack.IdentityStore.GetAccount(work, foundation.HostTenantID, targetID)
		if err != nil {
			return mapIdentityErr(err)
		}
		links, err := ext.ListAccountExternalIdentities(work, targetID)
		if err != nil {
			return err
		}
		var matched *accessdb.ExternalIdentity
		for i := range links {
			l := &links[i]
			if l.ExternalSubject == externalSubject && (l.ProviderID == providerID || l.IssuerURL == providerID) {
				matched = l
				break
			}
		}
		if matched == nil {
			return contracts.ErrNotFound
		}
		hasLocalSignIn := acc.PasswordHash != "" && s.LocalAccountsEnabled()
		if !hasLocalSignIn && len(links) <= 1 {
			return fmt.Errorf("%w: cannot unlink the only sign-in method for this account", contracts.ErrConflict)
		}
		deleted, err := ext.DeleteExternalIdentityByIssuerSubject(work, matched.IssuerURL, matched.ExternalSubject)
		if err != nil {
			return err
		}
		if !deleted {
			return contracts.ErrNotFound
		}
		return s.recordAuditInUOW(work, targetID, "", "identity_unbound", map[string]any{
			"actor_id":    actorID,
			"provider_id": matched.ProviderID,
			"issuer":      matched.IssuerURL,
		})
	})
}

func (s *Service) effectiveProviderRegistration(ctx context.Context, providerID string) string {
	for _, p := range s.stack.Config.Identity.Providers {
		if p.ID == providerID {
			if reg := strings.ToLower(strings.TrimSpace(p.Registration)); reg != "" {
				return reg
			}
			// Config owns this provider ID: never fall through to a shadowed DB UI provider.
			return s.defaultRegistrationMode(ctx)
		}
	}
	if p, err := s.stack.OIDCStore.GetProvider(ctx, foundation.HostTenantID, providerID); err == nil {
		if reg := strings.ToLower(strings.TrimSpace(p.RegistrationMode)); reg != "" {
			return reg
		}
	}
	return s.defaultRegistrationMode(ctx)
}

func (s *Service) providerAdminGroupsInUOW(work context.Context, providerID string) []string {
	for _, p := range s.stack.Config.Identity.Providers {
		if p.ID == providerID {
			return domain.CleanStringList(p.AdminGroups)
		}
	}
	if ext, ok := s.meta.(oidcMetaStore); ok {
		if m, found, err := ext.GetOIDCProviderMeta(work, providerID); err == nil && found {
			return domain.CleanStringList(m.AdminGroups)
		}
		return []string{}
	}
	metaMap, err := s.meta.ListOIDCProviderMeta(work)
	if err != nil {
		return []string{}
	}
	return domain.CleanStringList(metaMap[providerID].AdminGroups)
}

func (s *Service) shouldGrantOIDCAdminInUOW(work context.Context, providerID string, groups []string, rawClaims map[string]json.RawMessage) bool {
	adminGroups := s.providerAdminGroupsInUOW(work, providerID)
	if len(adminGroups) > 0 && domain.MatchesAnyGroup(groups, adminGroups) {
		return true
	}
	if len(s.stack.Config.Identity.AdminClaim) == 2 {
		k := strings.TrimSpace(s.stack.Config.Identity.AdminClaim[0])
		v := s.stack.Config.Identity.AdminClaim[1]
		if k != "" && domain.ClaimMatches(rawClaims, k, v) {
			return true
		}
	}
	return false
}

func extractOIDCStringClaim(claims map[string]json.RawMessage, key string) string {
	raw, ok := claims[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func extractOIDCBoolClaim(claims map[string]json.RawMessage, key string) bool {
	raw, ok := claims[key]
	if !ok {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false
	}
	return b
}

func isValidOIDCEmail(raw string) bool {
	email := strings.ToLower(strings.TrimSpace(raw))
	at := strings.IndexByte(email, '@')
	return email != "" && len(email) <= 254 && !strings.ContainsAny(email, " \t\r\n") && at > 0 && at < len(email)-1 && strings.LastIndexByte(email, '@') == at
}

func synthesizeOIDCUsername(issuerURL, subject string) string {
	sum := sha256.Sum256([]byte(issuerURL + "\x00" + subject))
	return "oidc_" + hex.EncodeToString(sum[:8])
}

func randomOIDCToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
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
