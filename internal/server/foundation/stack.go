package foundation

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	pgclock "github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pubkeyauthdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

const (
	// HostTenantID is Qalum's canonical single-tenant identifier.
	HostTenantID = tenancy.DefaultHostTenantID

	// SystemPrincipalID is the service principal identity used for internal
	// bootstrap, seeding, background retention, and pre-auth audit entries.
	SystemPrincipalID = "system:qalum"

	// PurposeRemoteSigning is the KeyRing purpose for Qalum Remote's Ed25519
	// command signing key (RM-040).
	PurposeRemoteSigning = "qalum.remote.signing"

	// PurposeCookieSigning is the KeyRing purpose for signing transient console
	// OIDC state and link-ticket browser cookies.
	PurposeCookieSigning = "qalum.console.cookie"
)

// HostScopeRef is Qalum's single-tenant ScopeRef.
var HostScopeRef = scope.ScopeRef{
	TenantID: HostTenantID,
	Kind:     "tenant",
	ID:       HostTenantID,
}

type internalPrincipalKey struct{}

// Options configures foundation.Open.
type Options struct {
	Config                          *config.Config
	Resolved                        *config.Resolved
	SQLitePath                      string
	ExtraMigrations                 []MigrationSource
	Clock                           func() time.Time
	AllowLoopbackOIDC               bool
	AllowInsecureLoopbackOIDCForDev bool
	PasswordParams                  *modid.PasswordParams
}

// Authorizer evaluates the bound caller and explicit principals under the same policy.
type Authorizer interface {
	policy.Authorizer
	policy.PrincipalAuthorizer
}

// Stack bundles all 9 panGOlin Generic Subdomains, the UOW Manager, SingleTenant
// scope resolver, and Qalum's in-process domain EventBus.
type Stack struct {
	Config   *config.Config
	Resolved *config.Resolved
	Clock    func() time.Time

	DB                        *DBHandle
	UOW                       uow.UnitOfWorkManager
	Tenant                    *tenancy.SingleTenant
	KeyRing                   *keyring.Manager
	Encryptor                 *keyring.AESGCMEncryptor
	PolicyRegistry            *policy.Registry
	PolicyStore               *policydb.Store
	Authorizer                Authorizer
	PolicyManager             *policy.Manager
	SettingsStore             *settingsdb.Store
	Settings                  *settings.Service
	Audit                     *audit.Manager
	Cache                     *CacheBundle
	RateLimit                 *ratelimit.Engine
	LoginThrottler            *ratelimit.LoginThrottler
	IdentityStore             *identitydb.Store
	Identity                  *modid.Service
	OIDCStore                 *oidc.DBStore
	OIDC                      *oidc.Service
	PubKeyStore               *pubkeyauthdb.Store
	PubKey                    *pubkeyauth.Service
	APIKeyStore               *apikeydb.Store
	APIKey                    *apikey.Service
	Pipeline                  *secid.Pipeline
	Events                    *EventBus
	AllowLoopbackOIDC         bool
	AllowInsecureLoopbackOIDC bool

	hookMu           sync.RWMutex
	ttlResolver      func(context.Context, string) modid.TTLPolicy
	onSessionRevoked []func(context.Context, string, string, string)
	onAccountDeleted []func(context.Context, string, string) error
	onPubKeyRevoked  []func(context.Context, string, string)
	onAPIKeyRevoked  []func(context.Context, scope.ScopeRef, string)
}

// Open checks the PostgreSQL schema without DDL, or migrates an embedded/MySQL
// database, then seeds scoped application roles and assembles the foundation.
func Open(ctx context.Context, opts Options) (*Stack, error) {
	if opts.Config == nil {
		return nil, errors.New("foundation: Options.Config is required")
	}
	resolved := opts.Resolved
	if resolved == nil {
		resolved = config.ResolvedOf(opts.Config)
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	frameworkClock := pgclock.Func(clock)

	var dbHandle *DBHandle
	var err error
	if strings.TrimSpace(opts.SQLitePath) != "" {
		dbHandle, err = OpenSQLiteFile(ctx, opts.SQLitePath)
	} else {
		dbHandle, err = OpenDatabase(ctx, opts.Config)
	}
	if err != nil {
		return nil, err
	}
	closeOnErr := func(cause error) (*Stack, error) {
		_ = dbHandle.Close()
		return nil, cause
	}

	prepareSchema := ApplyMigrations
	if dbHandle.Dialect.Effective().Engine == database.EnginePostgres {
		// PostgreSQL DDL belongs to the separate administrator/migrator process.
		prepareSchema = CheckMigrations
	}
	if err := prepareSchema(ctx, dbHandle.SQL, dbHandle.Dialect, opts.ExtraMigrations...); err != nil {
		return closeOnErr(err)
	}
	if resource, ok := dbHandle.Resource.(*postgres.Resource); ok {
		if err := resource.ValidateAppRole(ctx, postgres.WithForceRLSTables(
			postgres.TableRef{Schema: "pangolin_security", Table: "roles"},
			postgres.TableRef{Schema: "pangolin_security", Table: "role_assignments"},
			postgres.TableRef{Schema: "pangolin_security", Table: "permission_grants"},
		)); err != nil {
			return closeOnErr(fmt.Errorf("foundation: PostgreSQL runtime isolation: %w", err))
		}
	}

	cacheBundle, err := OpenCache(ctx, opts.Config, clock)
	if err != nil {
		return closeOnErr(err)
	}
	closeAllOnErr := func(cause error) (*Stack, error) {
		_ = cacheBundle.Close()
		_ = dbHandle.Close()
		return nil, cause
	}

	// 1. KeyRing + AES-256-GCM Envelope Encryptor
	krStore, err := keyringdb.NewStore(dbHandle.SQL, dbHandle.Dialect, nil)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: keyring store: %w", err))
	}
	krMgr, err := keyring.NewManager(krStore,
		keyring.WithClock(frameworkClock),
		keyring.WithAutoInit(map[string]keyring.Algorithm{
			keyring.PurposeJWTSigning:         keyring.AlgEd25519,
			keyring.PurposeOIDCSecret:         keyring.AlgAES256GCM,
			keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
			PurposeRemoteSigning:              keyring.AlgEd25519,
			PurposeCookieSigning:              keyring.AlgHS256,
		}),
	)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: keyring manager: %w", err))
	}
	encryptor, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: encryptor: %w", err))
	}

	// 2. Policy (33 Qalum permissions + built-in static admin/user roles)
	policyReg, err := NewPolicyRegistry()
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: policy registry: %w", err))
	}
	policyStore, err := policydb.NewStore(dbHandle.SQL, dbHandle.Dialect)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: policy store: %w", err))
	}
	authorizer := &policy.GrantAuthorizer{
		Store:    policyStore,
		Registry: policyReg,
	}
	// 3. Single-Tenant ("host") Scope Resolver & UOW Manager
	identityReader := func(c context.Context) (scope.PrincipalRef, string, bool) {
		if p, tenant, ok := secid.Identity(c); ok {
			return p, tenant, true
		}
		if p, ok := c.Value(internalPrincipalKey{}).(scope.PrincipalRef); ok && p.ID != "" {
			return p, HostTenantID, true
		}
		return scope.PrincipalRef{}, "", false
	}
	singleTenant, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
		TenantID: HostTenantID,
		Identity: identityReader,
		Permission: func(c context.Context, _ scope.ScopeBinding, permission string) error {
			return authorizer.Authorize(c, permission)
		},
	})
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: single tenant: %w", err))
	}

	defaultIso := uow.ReadCommitted
	if dbHandle.Dialect.Effective().Engine == database.EngineSQLite {
		defaultIso = uow.Serializable
	}
	uowMgr, err := uow.NewManager(dbHandle.Resource, uow.DefaultOptions{
		DefaultTimeout:      30 * time.Second,
		CleanupTimeout:      5 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    defaultIso,
	})
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: uow manager: %w", err))
	}

	policyMgr, err := policy.NewManager(policyStore, policyReg, authorizer,
		policy.WithPermissionCodes(PermRolesWrite, PermRolesWrite))
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: policy manager: %w", err))
	}

	// 4. Settings Store & Service
	settingsStore, err := settingsdb.NewStore(dbHandle.SQL, dbHandle.Dialect, nil)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: settings store: %w", err))
	}
	settingsSvc, err := settings.NewWithOptions(
		settingsStore,
		cacheBundle.Cache,
		nil,
		10*time.Second,
		settings.WithEncryptor(encryptor, keyring.PurposeSettingsEncryption),
	)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: settings service: %w", err))
	}

	// 5. Audit Manager (SHA-256 hash chain + indexed attributes + archive verify)
	auditMgr, err := audit.NewManager(
		dbHandle.SQL,
		dbHandle.Dialect,
		audit.WithHashChain(true),
		audit.WithGenesisHash(""),
		audit.WithIndexedProperties("subject_id", "credential_id", "actor_id", "role", "source"),
		audit.WithManagerClock(frameworkClock),
	)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: audit manager: %w", err))
	}

	// 6. RateLimit Engine & 3-Dimensional LoginThrottler
	rlEngine, err := ratelimit.NewEngine(cacheBundle.RateLimitStore, nil, ratelimit.WithClock(frameworkClock))
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: ratelimit engine: %w", err))
	}
	loginThrottler, err := ratelimit.NewLoginThrottler(
		cacheBundle.LoginThrottleStore,
		ratelimit.DefaultLoginThrottlePolicy(),
		ratelimit.WithLoginClock(frameworkClock),
	)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: login throttler: %w", err))
	}

	stack := &Stack{
		Config:         opts.Config,
		Resolved:       resolved,
		Clock:          clock,
		DB:             dbHandle,
		UOW:            uowMgr,
		Tenant:         singleTenant,
		KeyRing:        krMgr,
		Encryptor:      encryptor,
		PolicyRegistry: policyReg,
		PolicyStore:    policyStore,
		Authorizer:     authorizer,
		PolicyManager:  policyMgr,
		SettingsStore:  settingsStore,
		Settings:       settingsSvc,
		Audit:          auditMgr,
		Cache:          cacheBundle,
		RateLimit:      rlEngine,
		LoginThrottler: loginThrottler,
		Events:         NewEventBus(),
	}

	// Static application roles are tenant data. Seed inside the host UOW so
	// PostgreSQL's runtime role remains subject to FORCE ROW LEVEL SECURITY.
	seedCtx, err := stack.BindSystem(ctx)
	if err != nil {
		return closeAllOnErr(err)
	}
	if err := uowMgr.Within(seedCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return SeedBuiltinRoles(work, policyStore, HostScopeRef)
	}); err != nil {
		return closeAllOnErr(err)
	}

	// 7. Identity Store & Service (AllowOptionalEmail, dynamic TTL, IdleTimeout, UOW)
	idStore, err := identitydb.NewStore(dbHandle.SQL, dbHandle.Dialect)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: identity store: %w", err))
	}
	accessTTL := opts.Config.Console.AccessTokenTTL
	if accessTTL <= 0 {
		accessTTL = config.DefaultConsoleAccessTTL
	}
	sessionTTL := opts.Config.Console.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = config.DefaultConsoleSessionTTL
	}
	idleTimeout := opts.Config.Console.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = config.DefaultConsoleIdleTimeout
	}
	idCfg := modid.Config{
		Store:              idStore,
		KeyRing:            krMgr,
		Encryptor:          encryptor,
		Issuer:             "qalum",
		Audience:           "qalum-console",
		Uniqueness:         modid.UniquenessPerTenant,
		AllowOptionalEmail: true,
		RequireApproval:    false,
		AccessTTL:          accessTTL,
		RefreshTTL:         sessionTTL,
		SessionTTL:         sessionTTL,
		IdleTimeout:        idleTimeout,
		Permissions: &modid.PermissionCodes{
			AccountsRead:   PermUsersRead,
			AccountsManage: PermUsersWrite,
		},
		Clock: frameworkClock,
		TTLResolver: func(c context.Context, tenantID string) modid.TTLPolicy {
			stack.hookMu.RLock()
			fn := stack.ttlResolver
			stack.hookMu.RUnlock()
			if fn != nil {
				return fn(c, tenantID)
			}
			return modid.TTLPolicy{}
		},
		OnSessionRevoked: func(c context.Context, tenantID, accountID, sessionID string) {
			stack.hookMu.RLock()
			hooks := slices.Clone(stack.onSessionRevoked)
			stack.hookMu.RUnlock()
			for _, fn := range hooks {
				fn(c, tenantID, accountID, sessionID)
			}
		},
		OnAccountDeleted: func(c context.Context, tenantID, accountID string) error {
			stack.hookMu.RLock()
			hooks := slices.Clone(stack.onAccountDeleted)
			stack.hookMu.RUnlock()
			for _, fn := range hooks {
				if err := fn(c, tenantID, accountID); err != nil {
					return err
				}
			}
			return nil
		},
	}
	if opts.PasswordParams != nil {
		idCfg.PasswordParams = *opts.PasswordParams
	}
	idSvc, err := modid.NewService(idCfg)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: identity service: %w", err))
	}

	// 8. OIDC Store & Service (enterprise private networks, per-provider CA, ephemeral StateStore)
	oidcStore, err := oidc.NewDBStore(dbHandle.SQL, dbHandle.Dialect)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: oidc store: %w", err))
	}
	allowLoopback := opts.AllowLoopbackOIDC || IsLoopbackControlHost(opts.Config.Control.Host)
	oidcSvc, err := oidc.NewService(oidc.Config{
		Store:                           oidcStore,
		Identity:                        idSvc,
		Encryptor:                       encryptor,
		RoleStore:                       nil, // Managed by modules/access to preserve claim vs manual grant source.
		StateStore:                      cacheBundle.OIDCStateStore,
		AllowPrivateNetworks:            true,
		AllowLoopback:                   allowLoopback,
		AllowInsecureLoopbackForTesting: opts.AllowInsecureLoopbackOIDCForDev,
		Clock:                           frameworkClock,
	})
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: oidc service: %w", err))
	}

	// 9. PubKeyAuth Store & Service (exact Qalum wire protocol + RFC 10027 confirm code)
	pkStore, err := pubkeyauthdb.NewStore(dbHandle.SQL, dbHandle.Dialect)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: pubkeyauth store: %w", err))
	}
	audience := protocol.Audience(opts.Config.Control.Host)
	if audience == "" {
		audience = "localhost"
	}
	baseURL := ControlBaseURL(opts.Config.Control.Host)
	pkSvc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store: pkStore,
		Protocol: pubkeyauth.Protocol{
			Audience:          audience,
			ChallengeDomain:   "qalum-device-key-challenge-v2",
			RequestDomain:     "qalum-device-key-request-v1",
			RotationDomain:    "qalum-device-key-rotate-v1",
			Headers:           pubkeyauth.HeaderNames{KeyID: protocol.HeaderDeviceKeyID, Challenge: protocol.HeaderChallenge, Signature: protocol.HeaderSignature},
			ChallengeEncoding: base64.RawURLEncoding,
			SignatureEncoding: base64.RawURLEncoding,
			AllowPaddedBase64: true,
		},
		ApprovalURLBuilder: func(handle, _ string) (string, error) {
			return baseURL + "/console/devices/approve?handle=" + url.QueryEscape(handle), nil
		},
		AllowEmptyDeviceLabel: true,
		PermissionManage:      PermDeviceKeysRevokeAny,
		Clock:                 frameworkClock,
		OnRevoked: func(c context.Context, tenantID, keyID string) {
			stack.hookMu.RLock()
			hooks := slices.Clone(stack.onPubKeyRevoked)
			stack.hookMu.RUnlock()
			for _, fn := range hooks {
				fn(c, tenantID, keyID)
			}
		},
	})
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: pubkeyauth service: %w", err))
	}

	// 10. APIKey Store & Service (Qalum pthk_ prefix, creator ceiling, revoke reason)
	akStore, err := apikeydb.NewStore(dbHandle.SQL, dbHandle.Dialect)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: apikey store: %w", err))
	}
	creatorAuthority, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness: apikey.PrincipalLivenessFunc(func(c context.Context, tenantID string, principal scope.PrincipalRef) error {
			if principal.Kind != secid.PrincipalUser {
				return scope.ErrDenied
			}
			return idSvc.CheckAccountActive(c, tenantID, principal.ID)
		}),
		Membership: singleTenant.Registry(), Permissions: authorizer,
	})
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: API key creator authority: %w", err))
	}
	akSvc, err := apikey.NewService(apikey.Config{
		Store:            akStore,
		Clock:            frameworkClock,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound, apikey.AuthorityModeIndependentService},
		CreatorAuthority: creatorAuthority,
		DefaultPrefix:    "pthk_",
		AllowEmptyName:   true,
		Permissions: &apikey.PermissionCodes{
			Read:   PermAPIKeysReadAny,
			Manage: PermAPIKeysCreate,
		},
		OnRevoked: func(c context.Context, target scope.ScopeRef, keyID string) {
			stack.hookMu.RLock()
			hooks := slices.Clone(stack.onAPIKeyRevoked)
			stack.hookMu.RUnlock()
			for _, fn := range hooks {
				fn(c, target, keyID)
			}
		},
	})
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: apikey service: %w", err))
	}

	// 11. Unified security/identity.Pipeline
	pipe, err := secid.NewPipeline(
		idSvc.AccessTokenVerifier(),
		idSvc.SessionVerifier(),
		akSvc,
		pkSvc,
	)
	if err != nil {
		return closeAllOnErr(fmt.Errorf("foundation: identity pipeline: %w", err))
	}

	stack.IdentityStore = idStore
	stack.Identity = idSvc
	stack.OIDCStore = oidcStore
	stack.OIDC = oidcSvc
	stack.PubKeyStore = pkStore
	stack.PubKey = pkSvc
	stack.APIKeyStore = akStore
	stack.APIKey = akSvc
	stack.Pipeline = pipe
	stack.AllowLoopbackOIDC = allowLoopback
	stack.AllowInsecureLoopbackOIDC = opts.AllowInsecureLoopbackOIDCForDev

	return stack, nil
}

// Close releases cache and database handles owned by Stack.
func (s *Stack) Close() error {
	if s == nil {
		return nil
	}
	var errs []error
	if s.Cache != nil && s.Cache.Close != nil {
		if err := s.Cache.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.DB != nil && s.DB.Close != nil {
		if err := s.DB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// BindSystem binds Qalum's single-tenant host scope for internal system
// operations (seeding, retention, pre-auth audit events).
func (s *Stack) BindSystem(ctx context.Context) (context.Context, error) {
	return s.BindPrincipal(ctx, scope.PrincipalRef{
		Kind: secid.PrincipalService,
		ID:   SystemPrincipalID,
	})
}

// BindUser binds Qalum's single-tenant host scope for an already-verified human
// user principal.
func (s *Stack) BindUser(ctx context.Context, userID string) (context.Context, error) {
	return s.BindPrincipal(ctx, scope.PrincipalRef{
		Kind: secid.PrincipalUser,
		ID:   strings.TrimSpace(userID),
	})
}

// BindPrincipal binds Qalum's single-tenant host scope for principal through
// panGOlin's tenancy.SingleTenant authority and scope.Registry.
func (s *Stack) BindPrincipal(ctx context.Context, principal scope.PrincipalRef) (context.Context, error) {
	if s == nil || s.Tenant == nil {
		return nil, scope.ErrDenied
	}
	withPrincipal := context.WithValue(ctx, internalPrincipalKey{}, principal)
	return s.Tenant.ResolveAndBind(withPrincipal)
}

// SetTTLResolver installs a dynamic session/token TTL resolver (typically wired
// by modules/access from runtime settings).
func (s *Stack) SetTTLResolver(fn func(context.Context, string) modid.TTLPolicy) {
	s.hookMu.Lock()
	s.ttlResolver = fn
	s.hookMu.Unlock()
}

// RegisterSessionRevokedHook appends a callback fired when a browser session is revoked.
func (s *Stack) RegisterSessionRevokedHook(fn func(ctx context.Context, tenantID, accountID, sessionID string)) {
	if fn == nil {
		return
	}
	s.hookMu.Lock()
	s.onSessionRevoked = append(s.onSessionRevoked, fn)
	s.hookMu.Unlock()
}

// RegisterAccountDeletedHook appends a same-UOW cleanup callback invoked before account deletion.
func (s *Stack) RegisterAccountDeletedHook(fn func(ctx context.Context, tenantID, accountID string) error) {
	if fn == nil {
		return
	}
	s.hookMu.Lock()
	s.onAccountDeleted = append(s.onAccountDeleted, fn)
	s.hookMu.Unlock()
}

// RegisterPubKeyRevokedHook appends a callback invoked when a device public key is revoked.
func (s *Stack) RegisterPubKeyRevokedHook(fn func(ctx context.Context, tenantID, keyID string)) {
	if fn == nil {
		return
	}
	s.hookMu.Lock()
	s.onPubKeyRevoked = append(s.onPubKeyRevoked, fn)
	s.hookMu.Unlock()
}

// RegisterAPIKeyRevokedHook appends a callback invoked when an API key is revoked.
func (s *Stack) RegisterAPIKeyRevokedHook(fn func(ctx context.Context, target scope.ScopeRef, keyID string)) {
	if fn == nil {
		return
	}
	s.hookMu.Lock()
	s.onAPIKeyRevoked = append(s.onAPIKeyRevoked, fn)
	s.hookMu.Unlock()
}

// ControlBaseURL derives the external console base URL from control.host:
// loopback hosts default to http://, non-loopback hosts default to https://.
func ControlBaseURL(controlHost string) string {
	h := strings.TrimSpace(controlHost)
	if h == "" {
		return "http://localhost"
	}
	if strings.HasPrefix(h, "http://") || strings.HasPrefix(h, "https://") {
		return strings.TrimRight(h, "/")
	}
	scheme := "https"
	if IsLoopbackControlHost(h) {
		scheme = "http"
	}
	return scheme + "://" + strings.TrimRight(h, "/")
}

// IsLoopbackControlHost reports whether controlHost points to a loopback
// address (localhost, *.localhost, 127.0.0.1, ::1).
func IsLoopbackControlHost(raw string) bool {
	h := strings.TrimSpace(raw)
	if h == "" {
		return true
	}
	if i := strings.Index(h, "://"); i >= 0 {
		h = h[i+3:]
	}
	if i := strings.IndexAny(h, "/?#"); i >= 0 {
		h = h[:i]
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}
