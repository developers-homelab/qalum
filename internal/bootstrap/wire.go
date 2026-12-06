// Package bootstrap wires the server's identity + control channel at startup.
// It is a separate internal package so the server binary does not grow a
// dependency on identity until S1; it also keeps the main package thin.
package bootstrap

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	oidcpkg "github.com/coreos/go-oidc/v3/oidc"
	"github.com/developers-homelab/qalum/internal/audit"
	"github.com/developers-homelab/qalum/internal/cache"
	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/console"
	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/migrations"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/oidc"
	"github.com/developers-homelab/qalum/internal/identity/redisstore"
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore"
	"github.com/developers-homelab/qalum/internal/server"
	"github.com/developers-homelab/qalum/internal/server/devicekey"
	"github.com/developers-homelab/qalum/internal/server/metrics"
	"github.com/developers-homelab/qalum/internal/server/oidcauth"
	"github.com/developers-homelab/qalum/internal/server/ratelimit"
	"github.com/developers-homelab/qalum/internal/server/routing"
	"github.com/developers-homelab/qalum/internal/server/trust"
	"github.com/developers-homelab/qalum/internal/setting"
	"github.com/developers-homelab/qalum/pkg/protocol"
	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"
)

// Deps holds the constructed identity services used by the server.
type Deps struct {
	DB         *db.Store
	ChannelMap identity.ChannelMap
	Tunnels    *server.TunnelRegistry
	Channels   *routing.ChannelMux // S2: prefix → live wire.Mux
	Prefixes   *routing.PrefixAllocator
	// Settings is the setting system (DESIGN.qalum-settings.md): the
	// values an administrator changes while the server runs, over the
	// deployment's configuration.
	Settings *setting.Settings
	// Confirmations is the device-login confirmation setting (AUTH-026).
	Confirmations setting.DeviceLoginConfirmations
	// Resolver maps hosts to tunnel domains; the domains change when an
	// administrator adds or removes one.
	Resolver *routing.Resolver
	// TunnelHost is the domain tunnels are allocated under, handed to the
	// client in the alloc frame so CD-003 rewriting has a target.
	TunnelHost string
	// I2: OIDC providers, used by the console sign-in (CN-018)
	OIDCManager *oidc.Manager
	// OIDCProviders joins the providers from configuration (read-only) with
	// the ones administrators create in the console.
	OIDCProviders *oidc.Registry
	Provisioning  *identity.ProvisioningService
	OIDCAuth      *identity.OIDCAuth
	Audit         *audit.Service
	// LocalAccounts is nil when the deployment disabled ID-020 local accounts.
	LocalAccounts *identity.LocalAccountService
	// Principals is the principal store. Held on Deps because the console
	// reads it directly; it was previously a local in Wire, which meant every
	// later caller had to construct a second store over the same handle.
	Principals *sqlitestore.PrincipalStore
	// Keys holds the two tunnel credentials of AUTH-001 and the pending
	// device-key registrations of AUTH-011.
	Keys *sqlitestore.KeyStore
	// Roles records who holds which role (AUTH-070, AUTH-071).
	Roles *sqlitestore.RoleStore
	// Permissions resolves what a caller may do (AUTH-070..AUTH-074): the
	// grants of every key the caller's providers give it.
	Permissions *identity.Permissions
	// Identities holds the (issuer, subject) pairs bound to users (ID-010).
	Identities *sqlitestore.IdentityStore
	// PasswordStore is the Argon2id password table (ID-021).
	PasswordStore *sqlitestore.PasswordStore
	// Users runs the account lifecycle: OIDC create-or-bind, the approval
	// queue, suspension and deletion (AUTH-040..AUTH-062).
	Users *identity.UserService
	// TunnelAuth authenticates a control channel and closes what it opened
	// when a credential is revoked (AUTH-030, AUTH-032).
	TunnelAuth *identity.TunnelAuthService
	// DeviceLogin runs the register/approve/poll flow of AUTH-010..AUTH-015.
	DeviceLogin *identity.DeviceLoginService
	// Sessions and SessionTracker make a live tunnel answerable after the
	// fact (AUD-001..004). Both were built but never attached to anything.
	Sessions       routing.SessionStore
	SessionTracker *server.SessionTracker
	Metrics        *metrics.Metrics
	// Live is the "who is connected right now" registry (CN-050): the tunnels
	// this node is currently serving, which is also the only set it can act
	// on.
	Live *server.LiveRegistry
	// DataPlane is the public request path. Held here so a caller can see what
	// the configuration actually produced -- the LIM-001 defect was a value
	// that parsed, validated and reached nothing, which is invisible from
	// outside unless the wiring itself can be asserted on.
	DataPlane *routing.DataPlane
	// ConsoleSessions owns browser sessions for the v0.2 console (CN-010). It
	// is nil when console.enabled is false. Suspension and deletion will call
	// RevokeByPrincipal on it in W3, so a suspended user is out of the console
	// as well as off the Control Channel (ID-057).
	ConsoleSessions *console.Service
	// Cache is the Redis connection the short-lived login state lives in, or
	// nil when cache.url is unset and that state is in this process's memory.
	Cache *redis.Client
	// Remote is Qalum Remote's eligibility, pairing and revocation
	// (RM-001..RM-013), and RemoteHub this node's Remote channels
	// (RM-020..RM-043).
	Remote    *identity.RemoteService
	RemoteHub *server.RemoteHub
}

// localAccountsEnabled reports the ID-020 setting, which defaults to on: a
// deployment with no IdP configured yet still needs a way in.
func localAccountsEnabled(cfg *config.Config) bool {
	if cfg == nil || cfg.Identity.LocalAccounts == nil {
		return true
	}
	return *cfg.Identity.LocalAccounts
}

// Wire opens the database, builds the identity stores and services, and
// installs the Control Channel handler on srv. It is called from
// cmd/qalum-server after configuration validation. version is the server
// build, which the console shows.
func Wire(ctx context.Context, cfg *config.Config, srv *server.Server, version string) (*Deps, error) {
	return WireResolved(ctx, config.ResolvedOf(cfg), srv, version)
}

// settingRefresh is how often the setting system rereads the stored global
// values, so that a change made on another node arrives here.
const settingRefresh = 10 * time.Second

// WireResolved is Wire for a configuration that knows which keys its sources
// set, so the setting system can tell the deployment's values from the
// built-in defaults.
func WireResolved(ctx context.Context, resolved *config.Resolved, srv *server.Server, version string) (*Deps, error) {
	cfg := resolved.Config
	schema, err := migrations.Schema()
	if err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	store, err := openDatabase(ctx, cfg, schema)
	if err != nil {
		return nil, err
	}
	d := &Deps{
		DB:         store,
		ChannelMap: identity.NewMemoryChannelMap(),
		Tunnels:    server.NewTunnelRegistry(),
		Channels:   channelMuxFor(cfg),
		Live:       server.NewLiveRegistry(),
	}
	// The audit trail needs only the database, and the device-key endpoints
	// below write to it.
	d.Audit = audit.New(store.Ent)
	settingKey, err := store.SecretKey(ctx, db.SecretSettingKey)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("settings: encryption key: %w", err)
	}
	d.Settings, err = setting.New(ctx, setting.NewEntStore(store.Ent), resolved, settingKey)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	d.Settings.Logger = slog.Default()
	d.Channels.MaxStreams = func() int { return d.Settings.Int("limits.maxStreamsPerTunnel") } // LIM-003
	login, err := openLoginState(ctx, cfg)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	d.Cache = login.cache
	ps := sqlitestore.NewPrincipalStore(store.Ent)
	ks := sqlitestore.NewKeyStore(store.Ent)
	d.Principals = ps
	d.Keys = ks
	d.Roles = sqlitestore.NewRoleStore(store.Ent)
	d.Permissions = sqlitestore.NewPermissions(store.Ent)
	d.TunnelAuth = &identity.TunnelAuthService{
		Keys:       ks,
		APIKeys:    ks,
		Principals: ps,
		Challenges: login.challenges,
		Channels:   d.ChannelMap,
		// A device-key signature names the server it was made for; this one
		// answers to its Control Host, as the routing layer does.
		Audience: protocol.Audience(cfg.Control.Host),
	}
	d.Confirmations = setting.DeviceLoginConfirmations{Settings: d.Settings, Exists: principalExists(ps)}
	d.DeviceLogin = &identity.DeviceLoginService{
		Regs: login.registrations, Keys: ks,
		// AUTH-026: each account says whether its approvals ask for a code.
		Confirmation: d.Confirmations,
	}
	d.Identities = sqlitestore.NewIdentityStore(store.Ent)
	d.PasswordStore = sqlitestore.NewPasswordStore(store.Ent)

	// AUTH-052: the registration mode is one of three, and the default is
	// approval. Validation happened at config load; an invalid value never
	// reaches here.
	registration, err := identity.ParseRegistrationMode(cfg.Identity.Registration)
	if err != nil {
		return nil, err
	}
	// The compatibility case: a file written before the setting existed says
	// autoProvision: true and means auto. Only when registration is unset --
	// an explicit registration always wins over the field it replaces.
	if cfg.Identity.Registration == "" && cfg.Identity.AutoProvision {
		registration = identity.RegistrationAuto
	}
	d.Users = &identity.UserService{
		Principals: ps,
		Identities: d.Identities,
		Roles:      d.Roles,
		Tunnels:    d.TunnelAuth,
		Mode:       registration,
		// The registration mode is an administrator's setting, read at
		// each sign-in.
		ModeFunc: func() identity.RegistrationMode {
			m, err := identity.ParseRegistrationMode(d.Settings.String("identity.registration"))
			if err != nil {
				return ""
			}
			return m
		},
	}

	// Authentication endpoints share one mux: the device-key login
	// (AUTH-010..AUTH-015), the local account path (ID-020) unless
	// the deployment turned it off, and method discovery (CD-004) always. The
	// server routes the whole /v1/auth/ prefix here.
	authMux := http.NewServeMux()

	// ID-020: local accounts let a fresh deployment be used before an external
	// IdP is configured. Resolved up front because discovery has to report it
	// whether or not any provider is configured.
	localAccounts := localAccountsEnabled(cfg)

	// CD-004: discovery answers on every deployment. It used to be registered
	// inside the providers branch, so a server with `providers: []` -- the
	// value both reference deployments ship -- 404'd the client's mandatory
	// first step and had no login path at all.
	discovery := &oidcauth.MethodsHandler{
		LocalAccounts: localAccounts,
	}
	authMux.HandleFunc("/v1/auth/device/methods", discovery.ServeMethods)

	// AUTH-010..AUTH-015: register a public key, poll for approval, and get a
	// challenge to sign. These are reachable without a credential because the
	// caller does not have one yet -- which is why the first stores nothing
	// but a public key and grants nothing until a person approves it.
	(&devicekey.Handler{
		Service: d.DeviceLogin,
		Tunnel:  d.TunnelAuth,
		// Where a registration came from is shown to whoever approves it
		// (AUTH-025), resolved by the same rules as every other address.
		Client:  clientResolverFor(cfg),
		Audit:   d.Audit,
		BaseURL: controlBaseURL(cfg),
		Logger:  slog.Default(),
	}).Register(authMux)

	// I2: OIDC providers + JIT provisioning.
	//
	// Always built, even with no provider in the configuration: an administrator
	// can add one in the console while the server runs, and it has to work
	// without a restart. With none configured the manager is simply empty and
	// the login page offers only the password form.
	var configured []oidc.ProviderConfig
	for _, p := range cfg.Identity.Providers {
		configured = append(configured, oidc.ProviderConfig{
			ID:           p.ID,
			Issuer:       p.Issuer,
			ClientID:     p.ClientID,
			ClientSecret: p.ClientSecret,
			Labels:       p.Labels,
			Scopes:       p.Scopes,
			GroupsClaim:  p.GroupsClaim, AllowedGroups: p.AllowedGroups, AdminGroups: p.AdminGroups,
			Registration: strings.ToLower(strings.TrimSpace(p.Registration)),
		})
	}
	d.OIDCManager = oidc.NewManager(nil)
	// AUTH-052: each provider may say what a new sign-in through it becomes;
	// d.Users.Mode is what applies to one that says nothing.
	d.Users.Providers = providerRegistration{manager: d.OIDCManager}
	// The providers an administrator added are identity.providers items in
	// the setting system; a database from before version 17 still has them
	// in oidc_provider, and they move now, where the configuration's own
	// providers are known.
	if moved, err := setting.MoveLegacyOIDCProviders(ctx, store, d.Settings); err != nil {
		return nil, fmt.Errorf("oidc: move providers into the setting system: %w", err)
	} else if moved > 0 {
		slog.Default().Info("console sign-in providers moved into the setting system", "count", moved)
	}
	oidcStore := setting.OIDCStore{Settings: d.Settings}
	d.OIDCProviders = oidc.NewRegistry(d.OIDCManager, configured, oidcStore, localAccounts)
	if err := d.OIDCProviders.Reload(ctx); err != nil {
		return nil, err
	}

	d.Provisioning = identity.NewProvisioningService(identity.ProvisioningConfig{
		ClaimMapping: cfg.Identity.AllowedClaims, // ID-042 conditions evaluated on every auth
	})

	// AdminClaim [2]string from config's []string pair (ID-043).
	var adminClaim [2]string
	if len(cfg.Identity.AdminClaim) == 2 {
		adminClaim = [2]string{cfg.Identity.AdminClaim[0], cfg.Identity.AdminClaim[1]}
	}
	d.OIDCAuth = &identity.OIDCAuth{
		Provisioning: d.Provisioning,
		AdminClaim:   adminClaim,
	}

	discovery.ProviderList = d.OIDCManager

	// A provider is used for the console sign-in, whose routes live with the
	// console handler; nothing under /v1/auth/ talks to a provider.
	slog.Default().Info("identity providers loaded",
		"active", len(d.OIDCManager.List()), "fromConfig", len(configured), "registration", cfg.Identity.Registration)

	// S2 routing + data plane. Resolver maps the configured domains; the
	// Control Host is reserved (HM-005). PrefixAllocator owns prefixes with
	// the grace period from config (defaults are applied in config.Default).
	//
	// The domains are the configuration's plus the ones an administrator
	// added (DESIGN.qalum-settings.md); the resolver takes a new set when
	// they change.
	resolver := routing.NewResolver(routing.ControlHost{Host: cfg.Control.Host}, tunnelDomains(d.Settings))
	d.Resolver = resolver
	d.TunnelHost = resolver.DefaultTunnelHost()
	d.Prefixes = routing.NewPrefixAllocator(
		// HM-006: a prefix is reserved if it is in the domain's reserved list
		// or matches the reserved categories. Resolver keys reserved by host
		// because reserved labels differ per domain; here we use the default
		// flat list + the category rules.
		func(prefix string) bool { return routing.IsReserved(prefix, routing.DefaultReservedLabels()) },
		d.Settings.Duration("tunnels.gracePeriod"), // HM-015
		d.Settings.Bool("tunnels.randomFallback"),  // HM-011/CD-009
	)
	d.Prefixes.SetMaxPerPrincipal(d.Settings.Int("limits.maxTunnelsPerIdentity")) // LIM-001
	d.Settings.Validators = map[string]setting.ListValidator{
		setting.ListDomains: domainListValidator(cfg.Control.Host),
	}
	d.Settings.CanRemove = func(_ context.Context, list string, _ setting.Item) error {
		// A tunnel answers under every domain, so a domain goes only while
		// none is open: removing it would cut addresses somebody is using.
		if list == setting.ListDomains && d.Live.Count() > 0 {
			return &setting.InvalidError{Name: setting.ListDomains,
				Reason: "a tunnel domain cannot be removed while tunnels are open"}
		}
		return nil
	}
	d.Settings.Watch(func() {
		resolver.Replace(tunnelDomains(d.Settings))
		d.Prefixes.SetGracePeriod(d.Settings.Duration("tunnels.gracePeriod"))
		d.Prefixes.SetRandomFallback(d.Settings.Bool("tunnels.randomFallback"))
		d.Prefixes.SetMaxPerPrincipal(d.Settings.Int("limits.maxTunnelsPerIdentity"))
	})
	go d.Settings.Run(ctx, settingRefresh)
	// CN-055: a revoked credential is not coming back to reclaim its names, so
	// they are freed outright rather than held for the grace window. The
	// allocator is built after the auth service, so the wiring happens here.
	d.TunnelAuth.Prefixes = d.Prefixes
	// HM-015 housekeeping: sweep allocations whose grace has run out, so the
	// table does not grow for the life of the process.
	d.Prefixes.StartCleanup(ctx, time.Minute)
	dpTrust := trust.NewResolver(trust.Config{
		TrustedProxies:  cfg.Proxy.TrustedProxies,
		TrustedHopCount: cfg.Proxy.TrustedHopCount,
	})
	dp := &routing.DataPlane{
		Resolver:     resolver,
		Prefixes:     d.Prefixes,
		MuxFor:       d.Channels.MuxFor,
		RespHeaderTO: cfg.Limits.ResponseHeaderTO,
		// LIM-001/LIM-004 as an administrator sets them, read per request.
		Limits: func() routing.Limits {
			return routing.Limits{
				MaxRequestBody:    uint64(d.Settings.Size("limits.maxRequestBody")),
				MaxResponseBody:   uint64(d.Settings.Size("limits.maxResponseBody")),
				RespHeaderTO:      d.Settings.Duration("limits.responseHeaderTimeout"),
				RequestBodyIdleTO: d.Settings.Duration("limits.requestBodyIdleTimeout"),
			}
		},
		// The caller's side of the same wait: a body that stops arriving.
		RequestBodyIdleTO: cfg.Limits.RequestBodyIdleTO,
		MaxResponseBody:   uint64(cfg.Limits.MaxResponseBody),
		MaxRequestBody:    uint64(cfg.Limits.MaxRequestBody), // LIM-001
		// SEC-004: an unthrottled 404 on an unknown prefix is a free oracle
		// for enumerating the prefix space. The limiter existed and had no
		// caller; 60 misses a minute per source leaves normal browsing alone
		// and makes a walk of the space impractical.
		UnknownPrefixLimit: ratelimit.New(60, time.Minute),
		// TP-014: the key comes from the trust resolver, so a client cannot
		// choose which bucket it lands in by setting a header.
		ClientKey: func(r *http.Request) string {
			if info := dpTrust.Resolve(r); info.ClientIP != "" {
				return info.ClientIP
			}
			return r.RemoteAddr
		},
	}
	d.DataPlane = dp
	srv.SetDataPlane(dp)

	// I3: audit service, built before the control channel so authentication
	// outcomes can be recorded from the first upgrade (AUD-006).
	d.Sessions = routing.NewSessionStore(store.Ent)
	d.SessionTracker = server.NewSessionTracker()

	// AUD-002: a server killed mid-session leaves rows with no ended_at.
	// Reconcile them at startup so an open row means a live tunnel and
	// nothing else.
	if err := d.Sessions.ReconcileOpenSessions(ctx, "server_restart"); err != nil {
		return nil, fmt.Errorf("audit: reconcile open sessions: %w", err)
	}

	channelTrust := trust.NewResolver(trust.Config{
		TrustedProxies:  cfg.Proxy.TrustedProxies,
		TrustedHopCount: cfg.Proxy.TrustedHopCount,
	})

	d.Metrics = metrics.New()
	srv.SetMetrics(d.Metrics)

	srv.SetControlChannel(server.ControlChannelOptions{
		// AUTH-001: a device key or an API key opens a channel, and nothing
		// else.
		Auth:           &devicekey.ChannelAuthenticator{Tunnel: d.TunnelAuth},
		Audit:          d.Audit,
		Trust:          channelTrust,
		Metrics:        d.Metrics,
		AllowedOrigins: cfg.Control.AllowedOrigins,
		KeepaliveEvery: cfg.Control.KeepaliveInterval,
		PongTimeout:    cfg.Control.PongTimeout,
		MissedPongsMax: 3,
		TunnelRegistry: d.Tunnels,
		ChannelMap:     d.ChannelMap,
		WireHandler:    &connectWireHandlerFactory{dispatcher: d},
	})
	if err := wireRemote(ctx, cfg, srv, store, login, channelTrust, d); err != nil {
		return nil, err
	}
	// S3: trusted-proxy resolver for forwarded metadata (TP-001~016, HM-001
	// trusted-hop branch). Empty by default (TP-003); only configured CIDRs
	// or trustedHopCount enable forwarded-header trust.
	srv.SetTrustResolver(trust.NewResolver(trust.Config{
		TrustedProxies:  cfg.Proxy.TrustedProxies,
		TrustedHopCount: cfg.Proxy.TrustedHopCount,
	}))
	// AUD-013: apply the retention window at startup -- 365 days unless
	// audit.retention says otherwise; zero keeps everything. With
	// audit.archive.dir set, what expires is archived and checked first
	// (ID-064).
	applyAuditRetention(ctx, d.Audit, config.AuditConfig{
		Retention: d.Settings.Duration("audit.retention"), Archive: cfg.Audit.Archive,
	})
	if localAccounts {
		d.LocalAccounts = identity.NewLocalAccountService(ps, d.PasswordStore)
		d.LocalAccounts.UseThrottle(login.throttle)
		// AUTH-051: binding a sign-in to an existing account proves ownership
		// with that account's password, through the same rate-limited service
		// the login form uses (ID-022) rather than a second password path.
		// A password signs in to the console and nothing else: there is no
		// endpoint exchanging one for a tunnel credential (AUTH-001).
		d.Users.Passwords = d.LocalAccounts
	}
	srv.SetAuthHandler(authMux)

	// v0.2 console (CN-001..CN-024). Wired after local accounts because the
	// browser login path is the same ID-020 service, rate limits included
	// (CN-019), rather than a second password path to secure and audit.
	if cfg.Console.ConsoleEnabled() {
		if err := wireConsole(ctx, cfg, srv, store, ps, d, version); err != nil {
			return nil, err
		}
	}

	// AUTH-080..AUTH-084: the first administrator, from the deployment's own
	// configuration. Last, because it needs the local account service and the
	// role store, and because an audit record of it belongs after the audit
	// service exists.
	if _, err := applySeed(ctx, cfg, d, slog.Default()); err != nil {
		return nil, err
	}
	return d, nil
}

// wireRemote builds Qalum Remote: the pairing service, the signing key it
// and the hub share, and the hub, mounted on the Control Host
// (DESIGN.qalum-remote.md).
func wireRemote(ctx context.Context, cfg *config.Config, srv *server.Server, store *db.Store,
	login *loginState, channelTrust *trust.Resolver, d *Deps) error {
	// RM-040: every command is signed with this key, and a paired device holds
	// the public half. It is persisted (CN-017's reason, sharper here): a key
	// minted per process would strand every pairing at the next restart.
	seed, err := store.SecretKey(ctx, db.SecretRemoteSigningSeed)
	if err != nil {
		return fmt.Errorf("remote signing key: %w", err)
	}
	if len(seed) != ed25519.SeedSize {
		return fmt.Errorf("remote signing key: the stored seed is %d bytes, want %d", len(seed), ed25519.SeedSize)
	}
	key := ed25519.NewKeyFromSeed(seed)
	// The audience is the Control Host as a device names it, the same name
	// device-key signatures are held to.
	audience := protocol.Audience(cfg.Control.Host)
	remoteStore := sqlitestore.NewRemoteStore(store.Ent)
	// The Remote setting is remote.access in setting_value; a change made
	// through Remote's own endpoints is reread at once.
	remoteStore.Changed = func(ctx context.Context) { _ = d.Settings.Refresh(ctx) }
	d.Remote = &identity.RemoteService{
		Store:       remoteStore,
		Permissions: d.Permissions,
		Principals:  d.Principals,
		Keys:        d.Keys,
		// The device-key challenge store, under "remote:<device id>": a nonce
		// issued for one can never be spent as the other's.
		Challenges: login.challenges,
		Audience:   audience,
		SigningKey: key,
	}
	d.RemoteHub = server.NewRemoteHub(server.RemoteHubOptions{
		Auth:       d.Remote,
		SigningKey: key,
		Audience:   audience,
		Logger:     slog.Default(),
		Audit:      d.Audit,
		Trust:      channelTrust,
	})
	// RM-002: a revocation made here closes the device's channel at once,
	// rather than at its next re-validation.
	d.Remote.Link = d.RemoteHub
	srv.SetRemote(d.RemoteHub.Handler())
	srv.RegisterOnShutdown(d.RemoteHub.Shutdown)
	go d.RemoteHub.Run(ctx)
	return nil
}

// wireConsole builds the console session service and mounts the management API
// on the Control Host.
func wireConsole(ctx context.Context, cfg *config.Config, srv *server.Server, store *db.Store, ps *sqlitestore.PrincipalStore, d *Deps, version string) error {
	key, err := store.SecretKey(ctx, db.SecretConsoleJWTKey)
	if err != nil {
		return fmt.Errorf("console signing key: %w", err)
	}
	issuer, err := console.NewTokenIssuer(key, controlBaseURL(cfg), cfg.Console.AccessTokenTTL, nil)
	if err != nil {
		return fmt.Errorf("console token issuer: %w", err)
	}
	issuer.SetTTLSource(func() time.Duration { return d.Settings.Duration("console.accessTokenTTL") })
	sessions, err := console.NewService(
		console.NewEntStore(store.Ent),
		ps,
		issuer,
		d.Audit,
		slog.Default(),
		console.Options{
			SessionTTL:      cfg.Console.SessionTTL,
			IdleTimeout:     cfg.Console.IdleTimeout,
			SessionTTLFunc:  func() time.Duration { return d.Settings.Duration("console.sessionTTL") },
			IdleTimeoutFunc: func() time.Duration { return d.Settings.Duration("console.idleTimeout") },
		},
		nil,
	)
	if err != nil {
		return fmt.Errorf("console sessions: %w", err)
	}
	d.ConsoleSessions = sessions

	handler := &console.Handler{
		Sessions:      sessions,
		Client:        clientResolverFor(cfg),
		Logger:        slog.Default(),
		SecureCookies: consoleCookiesSecure(cfg),
		PollInterval:  cfg.Console.PollInterval,
		PollIntervalFunc: func() time.Duration {
			return d.Settings.Duration("console.pollInterval")
		},
		NodeID:  nodeID(cfg),
		Version: version,
		// W2 read sources.
		Live:      liveTunnelView{registry: d.Live},
		Changes:   d.Live,
		Directory: ps,
		History:   d.Sessions,
		// W3 mutation sources.
		Admin:    ps,
		Channels: channelControl{registry: d.Live, channels: d.ChannelMap},
		Prefixes: d.Prefixes,
		Console:  sessions,
		// Authorisation (AUTH-070..AUTH-074). Every admin endpoint is behind a
		// permission resolved on each request.
		Roles:       d.Roles,
		Permissions: d.Permissions,
		// The 2026-09-06 authentication surface: the two tunnel credentials,
		// the sign-ins bound to an account, device-key approval and
		// the account lifecycle.
		Keys:        d.Keys,
		TunnelKeys:  d.Keys,
		TunnelAuth:  d.TunnelAuth,
		DeviceLogin: d.DeviceLogin,
		Identities:  d.Identities,
		Users:       d.Users,
		Passwords:   d.PasswordStore,
		// AUTH-100: `qalum admin` presents the device key the machine
		// already holds, rather than a third credential invented for the
		// administrative path.
		DeviceAuth: d.TunnelAuth,
		// §13: the export, the audit page, the chain verification and
		// archiving on demand.
		Audit:           d.Audit,
		AuditArchiveDir: cfg.Audit.Archive.Dir,
		AuditRetention:  cfg.Audit.Retention,
		AuditRetentionFunc: func() time.Duration {
			return d.Settings.Duration("audit.retention")
		},
		// Qalum Remote (RM-060). The expected address of a connection is
		// its name under the domain tunnels are allocated in.
		Remote:         d.Remote,
		TunnelHost:     d.TunnelHost,
		TunnelHostFunc: d.Resolver.DefaultTunnelHost,
		Settings:       d.Settings,
	}
	// Assigned only when it exists, for the reason Local is below.
	if d.RemoteHub != nil {
		handler.RemoteHub = d.RemoteHub
		// RM-070: each operation's outcome is a remote_command record, written
		// by the console so it reads like every other console action.
		d.RemoteHub.SetOnFinish(handler.RecordRemoteOp)
	}
	// Assigned only when local accounts exist, for the same reason Local is:
	// a nil concrete pointer in an interface is a non-nil interface.
	if d.LocalAccounts != nil {
		handler.Accounts = d.LocalAccounts
	}
	// CN-018: the browser login path, present only when a provider is
	// configured. The login page asks /auth/methods what it may offer, so a
	// deployment with no IdP shows only the password form.
	if d.OIDCManager != nil && d.OIDCAuth != nil {
		handler.OIDC = consoleOIDC{manager: d.OIDCManager, auth: d.OIDCAuth}
		handler.AdminClaimConfigured = len(cfg.Identity.AdminClaim) == 2
		handler.BaseURL = controlBaseURL(cfg)
		handler.OIDCAdmin = consoleOIDCAdmin{registry: d.OIDCProviders,
			defaultRegistration: func() string { return string(d.Users.RegistrationMode()) }}
	}
	// Assigned only when the service exists: a nil *LocalAccountService stored
	// in the interface would be a non-nil interface holding nothing, and the
	// handler would call through it.
	if d.LocalAccounts != nil {
		handler.Local = d.LocalAccounts
	}
	srv.SetConsoleAPI(handler.Routes())
	srv.RegisterOnShutdown(handler.CloseStreams)

	// The page (CN-070). An unbuilt binary still serves the API and says so on
	// the page, rather than 404ing and looking like a broken deployment.
	page := console.NewSPAHandler()
	srv.SetConsolePage(page)

	slog.Default().Info("console enabled",
		"accessTokenTTL", cfg.Console.AccessTokenTTL,
		"sessionTTL", cfg.Console.SessionTTL,
		"idleTimeout", cfg.Console.IdleTimeout,
		"secureCookies", handler.SecureCookies,
		"frontend", page.Built())
	if !page.Built() {
		// CN-072: said out loud at startup, because the cheapest build
		// produces exactly this and nothing else would report it.
		slog.Default().Warn("console frontend is not built into this binary; the API works and the page explains how to build it",
			"build", "cd web/console && npm ci && npm run build")
	}
	return nil
}

// Close releases resources.
func (d *Deps) Close() error {
	if d.Cache != nil {
		_ = d.Cache.Close()
	}
	if d.DB != nil {
		return d.DB.Close()
	}
	return nil
}

// loginState is where the short-lived login state lives: Redis when cache.url
// is set, this process's memory otherwise.
type loginState struct {
	cache         *redis.Client
	challenges    identity.ChallengeStore
	registrations identity.DeviceRegistrationStore
	throttle      identity.LoginThrottle
}

// openLoginState connects the cache, if one is configured. A configured cache
// that does not answer stops the server: coming up with login state in memory
// instead would quietly turn a deployment that shares it across instances into
// one that does not.
func openLoginState(ctx context.Context, cfg *config.Config) (*loginState, error) {
	raw := strings.TrimSpace(cfg.Cache.URL)
	if raw == "" {
		slog.Default().Info("login state cache", "backend", "memory")
		regs := identity.NewMemoryRegistrationStore()
		regs.StartCleanup(ctx, time.Minute)
		return &loginState{
			challenges:    identity.NewMemoryChallengeStore(),
			registrations: regs,
			throttle:      identity.NewMemoryThrottle(),
		}, nil
	}
	rdb, err := cache.Open(ctx, raw)
	if err != nil {
		return nil, err
	}
	slog.Default().Info("login state cache", "backend", "redis", "url", config.RedactedCacheURL(raw))
	// Redis forgets a registration on its own: each is written with an expiry
	// RegistrationRetention past its window.
	return &loginState{
		cache:         rdb,
		challenges:    redisstore.NewChallengeStore(rdb),
		registrations: redisstore.NewRegistrationStore(rdb),
		// ID-022 across instances: they share the count, so N of them are
		// not N times the guesses.
		throttle: redisstore.NewThrottle(rdb),
	}, nil
}

// applyAuditRetention runs the retention job once.
//
// A failure is logged and the server starts anyway: nothing was deleted
// (ID-065), so the cost of not applying the window is records kept longer,
// and the next start tries again. Refusing to start over a full archive disk
// would take the tunnels down to protect records that are still there.
func applyAuditRetention(ctx context.Context, svc *audit.Service, cfg config.AuditConfig) {
	if cfg.Retention <= 0 {
		return
	}
	res, err := svc.ApplyRetention(ctx, audit.RetentionOptions{
		Cutoff: time.Now().Add(-cfg.Retention), ArchiveDir: cfg.Archive.Dir, Trigger: "startup",
	})
	log := slog.Default()
	switch {
	case err != nil:
		log.Error("audit retention not applied; nothing was deleted", "error", err,
			"retention", cfg.Retention, "archive_dir", cfg.Archive.Dir)
	case res.Deleted > 0 && res.File != "":
		log.Info("audit records past the retention window archived and deleted",
			"count", res.Deleted, "first_seq", res.FirstSeq, "last_seq", res.LastSeq,
			"file", filepath.Join(cfg.Archive.Dir, res.File), "retention", cfg.Retention)
	case res.Deleted > 0:
		// Said at WARN: these records are gone, and audit.archive.dir would
		// have kept them.
		log.Warn("audit records past the retention window deleted without an archive (audit.archive.dir is not set)",
			"count", res.Deleted, "first_seq", res.FirstSeq, "last_seq", res.LastSeq, "retention", cfg.Retention)
	}
}

// openDatabase opens the PostgreSQL or MySQL database database.url names, or the
// embedded SQLite file under server.dataDir when it is unset. A failure names
// the database by its redacted address: the URL holds the password.
func openDatabase(ctx context.Context, cfg *config.Config, legacy *db.Schema) (*db.Store, error) {
	if raw := strings.TrimSpace(cfg.Database.URL); raw != "" {
		store, err := db.OpenURL(ctx, raw)
		if err != nil {
			return nil, fmt.Errorf("db: database.url %s: %w", config.RedactedDatabaseURL(raw), err)
		}
		slog.Default().Info("database", "backend", store.Dialect(), "url", config.RedactedDatabaseURL(raw))
		return store, nil
	}
	path := dbPath(cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("db: data directory: %w", err)
	}
	store, err := db.Open(ctx, path, legacy)
	if err != nil {
		return nil, fmt.Errorf("db: %w", err)
	}
	return store, nil
}

// dbPath derives the SQLite path. S0 config does not carry one; we use a
// sensible default under the working directory. D1 deployments will override.
// dbPath is where the store lives. AUD-004 requires session records to
// survive a restart, and a bare relative name ties that to whatever directory
// the process happened to start in.
func dbPath(cfg *config.Config) string {
	dir := ""
	if cfg != nil {
		dir = strings.TrimSpace(cfg.Server.DataDir)
	}
	// Resolved to an absolute location once, at startup. Left relative, the
	// store would follow the process's working directory, so a restart from
	// elsewhere would silently come up against an empty database rather than
	// the session and audit history AUD-004 requires it to keep.
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Join(dir, "qalum.db")
	}
	return filepath.Join(abs, "qalum.db")
}

// controlBaseURL derives the external URL of the control host: the token
// issuer, the device-key approval link and the console's OIDC callback all
// hang off it, and all of them live on the Control Host only (ID-070). The
// scheme is https in production
// (TLS-001); http for local development.
func controlBaseURL(cfg *config.Config) string {
	scheme := "https"
	if cfg.Server.Listen != "" {
		// Development: if the listener is on localhost, use http.
		host := cfg.Control.Host
		if isLocalhost(host) {
			scheme = "http"
		}
	}
	return scheme + "://" + cfg.Control.Host
}

// isLocalhost reports whether a control host is loopback.
//
// The port matters: `127.0.0.1:18080` is as much loopback as `127.0.0.1`, and
// treating it as public produced an `https://` login URL for a server
// listening on plain HTTP -- so the URL AUTH-012 requires the user to be able
// to open failed with a TLS error when they opened it.
func isLocalhost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// consoleClientResolver adapts the trust resolver to what the console records
// about a session (CN-015 meta, TP-014). The address written to a session row
// is the resolved one, so a client cannot choose what its own audit trail says
// by setting a header.
type consoleClientResolver struct{ r *trust.Resolver }

// clientResolverFor builds the resolver the console and the device-key
// endpoints share, so the address a registration was made from and the
// address of the person approving it are resolved the same way and can be
// compared (AUTH-025).
func clientResolverFor(cfg *config.Config) consoleClientResolver {
	return consoleClientResolver{r: trust.NewResolver(trust.Config{
		TrustedProxies:  cfg.Proxy.TrustedProxies,
		TrustedHopCount: cfg.Proxy.TrustedHopCount,
	})}
}

func (c consoleClientResolver) ClientInfo(req *http.Request) (string, bool) {
	if c.r == nil {
		return req.RemoteAddr, false
	}
	// The resolver also answers whether the address is trusted, so this and
	// the control channel's session rows cannot disagree about one client.
	info := c.r.Resolve(req)
	return info.ClientIP, info.ClientIPTrusted
}

// liveTunnelView adapts the server's live registry to the console's view of
// it. The console defines its own Connection type so it does not depend on the
// package that owns the listeners; this is the twenty lines that keeps that
// direction of dependency from reversing.
type liveTunnelView struct{ registry *server.LiveRegistry }

func (v liveTunnelView) List() []console.Connection {
	return toConnections(v.registry.List())
}

func (v liveTunnelView) ByPrincipal(principalID string) []console.Connection {
	return toConnections(v.registry.ByPrincipal(principalID))
}

func (v liveTunnelView) CountByPrincipal(principalID string) int {
	return v.registry.CountByPrincipal(principalID)
}

func (v liveTunnelView) HasChannelFor(credentialID string) bool {
	return v.registry.HasChannelFor(credentialID)
}

// channelControl is the console's handle on live Control Channels. Closing one
// session goes through the live registry, which holds a per-session handle
// (CN-053); closing a credential goes through the channel map, which catches a
// channel that has authenticated but not yet allocated a prefix and so is not
// in the registry at all.
type channelControl struct {
	registry *server.LiveRegistry
	channels identity.ChannelMap
}

func (c channelControl) CloseSession(sessionID, reason string) bool {
	ch, ok := c.registry.ChannelFor(sessionID)
	if !ok {
		return false
	}
	// Recorded before the close, so the session row says the tunnel was closed
	// rather than that the client disappeared (AUD-002).
	c.registry.MarkClosing(sessionID, reason)
	ch.Close(identity.CloseReason(reason))
	return true
}

func (c channelControl) CloseCredential(credentialID, reason string) {
	if c.channels == nil {
		return
	}
	c.registry.MarkClosingByCredential(credentialID, reason)
	c.channels.CloseByCredential(credentialID, identity.CloseReason(reason))
}

func (c channelControl) MarkClosing(credentialID, reason string) {
	c.registry.MarkClosingByCredential(credentialID, reason)
}

func (c channelControl) Lookup(sessionID string) (console.LiveConnectionRef, bool) {
	t, ok := c.registry.Get(sessionID)
	if !ok {
		return console.LiveConnectionRef{}, false
	}
	return console.LiveConnectionRef{
		PrincipalID:  t.PrincipalID,
		CredentialID: t.CredentialID,
		Prefix:       t.Prefix,
	}, true
}

func toConnections(in []server.LiveTunnel) []console.Connection {
	out := make([]console.Connection, 0, len(in))
	for _, t := range in {
		out = append(out, console.Connection{
			SessionID:            t.SessionID,
			PrincipalID:          t.PrincipalID,
			CredentialID:         t.CredentialID,
			CredentialLabel:      t.CredentialLabel,
			Prefix:               t.Prefix,
			PublicHost:           t.PublicHost,
			ClientAddress:        t.ClientAddress,
			ClientAddressTrusted: t.ClientAddressTrusted,
			StartedAt:            t.StartedAt,
			BytesIn:              t.BytesIn,
			BytesOut:             t.BytesOut,
			Requests:             t.Requests,
		})
	}
	return out
}

// consoleOIDC is the console's side of the browser authorization code flow
// (CN-018). It is the seam that keeps the OAuth work out of the console: the
// console handles state, nonce and the redirect; this hands the code to the
// identity layer and returns a principal or a refusal.
//
// Provisioning goes through the same OIDCAuth step every sign-in uses,
// so the two paths cannot disagree about who a set of claims is -- including
// whether it earns the admin flag (ID-043).
type consoleOIDC struct {
	manager *oidc.Manager
	auth    *identity.OIDCAuth
}

func (c consoleOIDC) Providers() []console.OIDCProviderInfo {
	if c.manager == nil {
		return nil
	}
	out := []console.OIDCProviderInfo{}
	for _, id := range c.manager.List() {
		label := id
		if info, ok := c.manager.Info(id); ok && info.Label != "" {
			label = info.Label
		}
		out = append(out, console.OIDCProviderInfo{ID: id, Label: label})
	}
	return out
}

func (c consoleOIDC) AuthCodeURL(ctx context.Context, providerID, redirectURL, state, nonce, verifier string) (string, error) {
	cfg, err := c.manager.OAuthConfig(ctx, providerID, redirectURL)
	if err != nil {
		return "", err
	}
	// PKCE on a confidential client is belt and braces, and costs one hash:
	// it binds the code to this transaction even if the redirect leaks.
	return cfg.AuthCodeURL(state,
		oidcpkg.Nonce(nonce),
		oauth2.S256ChallengeOption(verifier),
	), nil
}

func (c consoleOIDC) Exchange(ctx context.Context, providerID, redirectURL, code, nonce, verifier string) (*console.VerifiedIdentity, error) {
	ctx = c.manager.ClientContext(ctx, providerID)
	cfg, err := c.manager.OAuthConfig(ctx, providerID, redirectURL)
	if err != nil {
		return nil, err
	}
	tok, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("oidc: exchange: %w", err)
	}
	rawID, ok := tok.Extra("id_token").(string)
	if !ok || rawID == "" {
		// ID-046: no ID token means nothing was proven about who this is, and
		// an access token is not a substitute.
		return nil, errors.New("oidc: provider returned no id_token")
	}
	claims, err := c.manager.Verify(ctx, providerID, nonce, rawID)
	if err != nil {
		return nil, err
	}
	// CD-007 applies here too: the IdP tokens are not retained. Only what the
	// provider proved survives this function -- and that is an identity, not a
	// user (AUTH-040): who this is on this deployment is resolved afterwards,
	// against qalum's own tables.
	if err := c.conditions(claims); err != nil {
		return nil, err
	}
	// The provider's own group settings, on every sign-in like the claim
	// conditions: leaving the group ends access at the next login.
	pcfg, _ := c.manager.Get(providerID)
	groups := oidc.EvaluateGroups(pcfg, claims.Raw)
	if !groups.Allowed {
		return nil, errors.New("oidc: the account is in none of the groups this provider allows")
	}
	return &console.VerifiedIdentity{
		Issuer:        claims.Issuer,
		Subject:       claims.Subject,
		Email:         claims.Email,
		EmailVerified: claims.EmailVerified,
		DisplayName:   claims.Name,
		GrantsAdmin:   (c.auth != nil && c.auth.ClaimGrantsAdmin(claims)) || groups.Admin,
		AdminManaged:  groups.AdminManaged,
	}, nil
}

// conditions applies the claim conditions of ID-042 on every authentication,
// not only the first (ID-043): somebody who leaves the domain loses access
// without an administrator having to notice.
func (c consoleOIDC) conditions(claims *oidcauth.Claims) error {
	if c.auth == nil {
		return nil
	}
	return c.auth.EvaluateConditions(claims)
}

// nodeID names the process the live view came from (CN-052). The configured
// value wins; otherwise the hostname, which in a container is the container id
// and is still an identifier an operator can match to a log stream. Never
// empty: a response that identifies no node is the thing CN-052 forbids.
func nodeID(cfg *config.Config) string {
	if cfg != nil && strings.TrimSpace(cfg.Server.NodeID) != "" {
		return strings.TrimSpace(cfg.Server.NodeID)
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "unknown"
}

// consoleCookiesSecure decides whether the refresh cookie is marked Secure
// (CN-015). It is on everywhere except a loopback Control Host, which is the
// documented development exception: browsers will not store a Secure cookie
// delivered over plain http from a non-localhost origin, so leaving it on for
// a LAN development server would silently break login instead of hardening it.
func consoleCookiesSecure(cfg *config.Config) bool {
	return !isLocalhost(cfg.Control.Host)
}

var _ = sql.Open

// channelMuxFor builds the mux registry with the LIM-003 ceiling applied.
//
// The setting parsed, validated and defaulted, and then reached nothing: no
// code outside internal/config ever read maxStreamsPerTunnel. A configured
// ceiling with no effect is worse than none, because an operator who sets it
// believes the tunnel is bounded.
func channelMuxFor(cfg *config.Config) *routing.ChannelMux {
	m := routing.NewChannelMux()
	if cfg != nil {
		m.MaxStreamsPerTunnel = cfg.Limits.MaxStreamsPerTunnel
	}
	return m
}

// principalExists answers whether an account exists, for the settings that
// belong to one.
func principalExists(ps *sqlitestore.PrincipalStore) setting.PrincipalExists {
	return func(ctx context.Context, id string) (bool, error) {
		_, err := ps.PrincipalByID(ctx, id)
		if errors.Is(err, identity.ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	}
}

// tunnelDomains is the tunnel domains as the router takes them: the
// configuration's and the ones an administrator added, each with the HM-006
// reserved labels.
func tunnelDomains(s *setting.Settings) []routing.Domain {
	var out []routing.Domain
	for _, it := range s.Items(setting.ListDomains) {
		var labels []string
		for _, l := range strings.Split(it.Fields["reservedLabels"], ",") {
			if l = strings.TrimSpace(l); l != "" {
				labels = append(labels, l)
			}
		}
		out = append(out, routing.Domain{
			ID: it.Fields["id"], Host: it.Fields["host"], Default: it.Fields["default"] == "true",
			ReservedLabels: append(labels, routing.DefaultReservedLabels()...),
		})
	}
	return out
}

// domainListValidator is CFG-003's domain rule for the list as an
// administrator changes it: every domain has an id and a host, ids are
// unique, no two hosts overlap, none is the control host, and at most one is
// the default -- the configuration's, when it names one.
func domainListValidator(controlHost string) setting.ListValidator {
	return func(items []setting.Item) error {
		var doms []config.DomainConfig
		ids := map[string]bool{}
		defaults := 0
		configDefault := false
		for _, it := range items {
			id, host := strings.TrimSpace(it.Fields["id"]), strings.TrimSpace(it.Fields["host"])
			if id == "" || host == "" {
				return &setting.InvalidError{Name: setting.ListDomains, Reason: "every tunnel domain needs an id and a host"}
			}
			if ids[id] {
				return &setting.InvalidError{Name: setting.ListDomains, Reason: "two tunnel domains have the id " + id}
			}
			ids[id] = true
			if it.Fields["default"] == "true" {
				defaults++
				if it.Provider == setting.ProviderConfig {
					configDefault = true
				}
			}
			doms = append(doms, config.DomainConfig{ID: id, Host: host})
		}
		if defaults > 1 {
			reason := "only one tunnel domain can be the default"
			if configDefault {
				reason = "the deployment's configuration names the default tunnel domain"
			}
			return &setting.InvalidError{Name: setting.ListDomains, Reason: reason}
		}
		if errs := config.CheckDomains(doms, controlHost); len(errs) > 0 {
			return &setting.InvalidError{Name: setting.ListDomains, Reason: strings.Join(errs, "; ")}
		}
		return nil
	}
}
