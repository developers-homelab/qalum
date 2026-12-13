package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/keyring"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/metrics"
	"github.com/developers-homelab/qalum/internal/server/modules"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/transport/console"
	"github.com/developers-homelab/qalum/internal/server/transport/edge"
	"github.com/developers-homelab/qalum/internal/server/trust"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// App is the top-level panGOlin-composed Qalum server application. It owns the
// foundation Stack, the 5-module runtime.Host DAG, the pure-I/O edge Server,
// and the console BFF/SPA transports.
type App struct {
	stack    *foundation.Stack
	host     runtime.Host
	root     *modules.UserRoot
	edge     *edge.Server
	cancelBg context.CancelFunc
	logger   *slog.Logger
}

// MigrateDatabase is the deployment-only entry point. The caller supplies the
// administrator URL through the regular configuration. No API or cache starts.
func MigrateDatabase(ctx context.Context, cfg *config.Config, runtimeURL string) error {
	db, err := foundation.OpenDatabase(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	if runtimeURL != "" && db.Dialect.Effective().Engine != database.EnginePostgres {
		return errors.New("server: runtime login provisioning requires PostgreSQL")
	}
	if err := foundation.ApplyMigrations(ctx, db.SQL, db.Dialect, modules.AllMigrations(db.Dialect.Effective().Engine)...); err != nil {
		return err
	}
	return foundation.ProvisionPostgresRuntime(ctx, db.SQL, cfg.Database.URL, runtimeURL)
}

// NewApp boots the panGOlin foundation stack, starts the 5-module bounded
// context DAG via kernel/runtime.StartRoot, runs startup reconciliation, audit
// retention, and seed administration, and wires the edge and console transports.
func NewApp(ctx context.Context, resolved *config.Resolved, version string, logger *slog.Logger) (*App, error) {
	if resolved == nil || resolved.Config == nil {
		return nil, errors.New("server: resolved config is required")
	}
	cfg := resolved.Config
	if logger == nil {
		logger = slog.Default()
	}

	engine, err := foundation.DetectEngine(cfg)
	if err != nil {
		return nil, fmt.Errorf("foundation: %w", err)
	}
	allowLoopback := foundation.IsLoopbackControlHost(cfg.Control.Host)
	stack, err := foundation.Open(ctx, foundation.Options{
		Config:                          cfg,
		Resolved:                        resolved,
		ExtraMigrations:                 modules.AllMigrations(engine),
		AllowLoopbackOIDC:               allowLoopback,
		AllowInsecureLoopbackOIDCForDev: allowLoopback,
	})
	if err != nil {
		return nil, fmt.Errorf("foundation: %w", err)
	}
	closeStack := func(cause error) (*App, error) {
		_ = stack.Close()
		return nil, cause
	}

	if rawDB := strings.TrimSpace(cfg.Database.URL); rawDB != "" {
		logger.Info("database", "backend", string(engine), "url", config.RedactedDatabaseURL(rawDB))
	} else {
		logger.Info("database", "backend", "sqlite", "data_dir", cfg.Server.DataDir)
	}
	if rawCache := strings.TrimSpace(cfg.Cache.URL); rawCache != "" {
		logger.Info("login state cache", "backend", "redis", "url", config.RedactedCacheURL(rawCache))
	} else {
		logger.Info("login state cache", "backend", "memory")
	}

	// SEC-004: rate-limit unknown tunnel prefix misses per client IP (60/min).
	if err := stack.RateLimit.BindEndpoint(edge.UnknownPrefixRateLimitEndpoint, ratelimit.Rule{
		Name:      "unknown_prefix_per_ip",
		Dimension: ratelimit.DimensionIP,
		Algorithm: ratelimit.SlidingWindow,
		Limit:     60,
		Window:    time.Minute,
	}); err != nil {
		return closeStack(fmt.Errorf("ratelimit unknown prefix: %w", err))
	}

	drainTO := cfg.Server.DrainTimeout
	if drainTO <= 0 {
		drainTO = config.DefaultDrainTimeout
	}
	host, err := runtime.New(runtime.Options{
		DrainTimeout:   drainTO,
		CleanupTimeout: 5 * time.Second,
	}, nil)
	if err != nil {
		return closeStack(fmt.Errorf("runtime init: %w", err))
	}

	root := modules.NewUserRoot()
	if err := runtime.StartRoot(ctx, host, foundation.NewModule(stack), root); err != nil {
		return closeStack(fmt.Errorf("runtime start: %w", err))
	}
	stopAll := func(cause error) (*App, error) {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = host.Stop(stopCtx)
		_ = stack.Close()
		return nil, cause
	}

	c := root.Contracts

	// AUD-002: reconcile any tunnel sessions left open by a previous crash.
	if err := c.Telemetry.ReconcileOpenSessions(ctx, "server_restart"); err != nil {
		return stopAll(fmt.Errorf("telemetry reconcile open sessions: %w", err))
	}

	// AUD-013 / ID-064: startup audit retention (non-fatal on archive I/O failure, ID-065).
	applyStartupAuditRetention(ctx, c.Access, c.Settings, cfg.Audit.Archive.Dir, stack.Clock, logger)

	// AUTH-080..AUTH-084: seed administrator from config when no active admin exists.
	seedRes, err := c.Access.ApplySeed(ctx)
	if err != nil {
		return stopAll(fmt.Errorf("seed administrator: %w", err))
	}
	if seedRes.Applied {
		logger.Warn("seed administrator applied from configuration",
			"username", strings.TrimSpace(cfg.Seed.Username),
			"reset", cfg.Seed.ResetAdmin,
			"note", "change this password after the first login")
	} else if seedRes.Reason == "no seed configured" {
		if accounts, lerr := c.Access.ListAccounts(ctx, accesscontracts.StatusActive); lerr == nil && !hasActiveAdmin(ctx, c.Access, accounts) {
			logger.Warn("this deployment has no administrator and no seed configured",
				"set", "seed.username and seed.password",
				"or", "QALUM__SEED__USERNAME and QALUM__SEED__PASSWORD",
				"note", "nobody can administer this server until one of those is set")
		}
	}

	// Persistent HMAC cookie key for transient OIDC state & link cookies.
	sysCtx, err := stack.BindSystem(ctx)
	if err != nil {
		return stopAll(fmt.Errorf("bind system for cookie key: %w", err))
	}
	ck, err := stack.KeyRing.EnsureActive(sysCtx, foundation.PurposeCookieSigning, keyring.AlgHS256)
	if err != nil {
		return stopAll(fmt.Errorf("cookie signing key: %w", err))
	}
	cookieKey, err := ck.SymmetricKey()
	if err != nil {
		return stopAll(fmt.Errorf("cookie signing key bytes: %w", err))
	}

	trustCfg := trust.Config{Logger: logger}
	if cfg.Proxy.ForwardedHeaders {
		trustCfg.TrustedProxies = cfg.Proxy.TrustedProxies
		trustCfg.TrustedHopCount = cfg.Proxy.TrustedHopCount
	}
	trustResolver := trust.NewResolver(trustCfg)
	srvMetrics := metrics.New()
	edgeSrv, err := edge.New(cfg, logger)
	if err != nil {
		return stopAll(fmt.Errorf("edge server: %w", err))
	}
	edgeSrv.SetTrustResolver(trustResolver)
	edgeSrv.SetMetrics(srvMetrics)

	channels := edge.NewChannelMux()
	channels.MaxStreamsPerTunnel = cfg.Limits.MaxStreamsPerTunnel
	channels.MaxStreams = func() int {
		return c.Settings.Int(context.Background(), "limits.maxStreamsPerTunnel")
	}

	dp := &edge.DataPlane{
		Live:              c.LiveTunnels,
		Channels:          channels,
		RateLimit:         stack.RateLimit,
		MaxRequestBody:    uint64(cfg.Limits.MaxRequestBody),
		MaxResponseBody:   uint64(cfg.Limits.MaxResponseBody),
		RespHeaderTO:      cfg.Limits.ResponseHeaderTO,
		RequestBodyIdleTO: cfg.Limits.RequestBodyIdleTO,
		Logger:            logger,
		ClientKey: func(r *http.Request) string {
			if info := trustResolver.Resolve(r); info.ClientIP != "" {
				return info.ClientIP
			}
			return r.RemoteAddr
		},
		Limits: func() edge.Limits {
			bg := context.Background()
			return edge.Limits{
				MaxRequestBody:    uint64(c.Settings.ByteSize(bg, "limits.maxRequestBody")),
				MaxResponseBody:   uint64(c.Settings.ByteSize(bg, "limits.maxResponseBody")),
				RespHeaderTO:      c.Settings.Duration(bg, "limits.responseHeaderTimeout"),
				RequestBodyIdleTO: c.Settings.Duration(bg, "limits.requestBodyIdleTimeout"),
			}
		},
	}
	edgeSrv.SetDataPlane(dp)

	edgeSrv.SetControlChannel(edge.ControlChannelOptions{
		Verifier:       c.Verifier,
		Access:         c.Access,
		Exposure:       c.Exposure,
		Channels:       channels,
		Trust:          trustResolver,
		Metrics:        srvMetrics,
		AllowedOrigins: cfg.Control.AllowedOrigins,
		KeepaliveEvery: cfg.Control.KeepaliveInterval,
		PongTimeout:    cfg.Control.PongTimeout,
		MissedPongsMax: 3,
		Logger:         logger,
	})

	edgeSrv.SetRemoteHandler(edge.NewRemoteChannelHandler(edge.RemoteChannelOptions{
		Auth:     c.RemoteAuth,
		Commands: c.RemoteHub,
		Access:   c.Access,
		Trust:    trustResolver,
		Logger:   logger,
	}).Handler())

	baseURL := foundation.ControlBaseURL(cfg.Control.Host)
	authEndpoints := &console.AuthEndpoints{
		Access:  c.Access,
		Trust:   trustResolver,
		BaseURL: baseURL,
		Logger:  logger,
	}
	edgeSrv.SetAuthHandler(authEndpoints.Handler())

	if cfg.Console.ConsoleEnabled() {
		consoleHandler := &console.Handler{
			Access:          c.Access,
			Verifier:        c.Verifier,
			Settings:        c.Settings,
			Exposure:        c.Exposure,
			Live:            c.LiveTunnels,
			Telemetry:       c.Telemetry,
			Remote:          c.Remote,
			RemoteAuth:      c.RemoteAuth,
			RemoteCmd:       c.RemoteHub,
			Events:          stack.Events,
			Trust:           trustResolver,
			Logger:          logger,
			SecureCookies:   !allowLoopback,
			BaseURL:         baseURL,
			NodeID:          resolveNodeID(cfg),
			Version:         version,
			AuditArchiveDir: cfg.Audit.Archive.Dir,
			CookieKey:       cookieKey,
			Clock:           stack.Clock,
		}
		consoleHandler.StartRemoteAuditSubscriber()
		edgeSrv.SetConsoleAPI(consoleHandler.Routes())
		edgeSrv.RegisterOnShutdown(consoleHandler.CloseStreams)

		page := console.NewSPAHandler()
		edgeSrv.SetConsolePage(page)

		logger.Info("console enabled",
			"accessTokenTTL", cfg.Console.AccessTokenTTL,
			"sessionTTL", cfg.Console.SessionTTL,
			"idleTimeout", cfg.Console.IdleTimeout,
			"secureCookies", consoleHandler.SecureCookies,
			"frontend", page.Built())
		if !page.Built() {
			logger.Warn("console frontend is not built into this binary; the API works and the page explains how to build it",
				"build", "cd web/console && npm ci && npm run build")
		}
	}

	edgeSrv.RegisterOnShutdown(c.RemoteHub.Shutdown)
	edgeSrv.RegisterOnShutdown(func() {
		c.Exposure.CloseAllChannels(protocol.CloseReasonShutdown)
	})

	bgCtx, cancelBg := context.WithCancel(context.Background())
	c.Exposure.StartCleanup(bgCtx, time.Minute)
	c.RemoteHub.StartSweep(bgCtx)

	return &App{
		stack:    stack,
		host:     host,
		root:     root,
		edge:     edgeSrv,
		cancelBg: cancelBg,
		logger:   logger,
	}, nil
}

// Run starts the HTTP listeners and blocks until ctx is cancelled and drain finishes.
func (a *App) Run(ctx context.Context) error {
	if a == nil || a.edge == nil {
		return errors.New("server: app is not initialized")
	}
	return a.edge.Run(ctx)
}

// Close cancels background workers, stops the panGOlin runtime host, and closes
// cache and database handles.
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	if a.cancelBg != nil {
		a.cancelBg()
	}
	var errs []error
	if a.host != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := a.host.Stop(stopCtx); err != nil {
			errs = append(errs, err)
		}
		cancel()
	}
	if a.stack != nil {
		if err := a.stack.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func hasActiveAdmin(ctx context.Context, access accesscontracts.AccessService, accounts []accesscontracts.Account) bool {
	for _, acc := range accounts {
		for _, p := range acc.Permissions {
			if p == foundation.PermRolesAssign {
				return true
			}
		}
		if len(acc.Permissions) == 0 && access != nil {
			if perms, err := access.EffectivePermissions(ctx, acc.ID); err == nil && perms[foundation.PermRolesAssign] {
				return true
			}
		}
	}
	return false
}

func resolveNodeID(cfg *config.Config) string {
	if cfg != nil && strings.TrimSpace(cfg.Server.NodeID) != "" {
		return strings.TrimSpace(cfg.Server.NodeID)
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "unknown"
}

func applyStartupAuditRetention(
	ctx context.Context,
	access accesscontracts.AccessService,
	settings accesscontracts.SettingsService,
	archiveDir string,
	clock func() time.Time,
	logger *slog.Logger,
) {
	retention := settings.Duration(ctx, "audit.retention")
	if retention <= 0 {
		return
	}
	dir := strings.TrimSpace(archiveDir)
	if dir == "" {
		logger.Warn("audit.retention is set without audit.archive.dir; skipping startup deletion so audit records are preserved",
			"retention", retention)
		return
	}
	now := time.Now().UTC()
	if clock != nil {
		now = clock().UTC()
	}
	res, err := access.ArchiveAuditBefore(ctx, foundation.SystemPrincipalID, now.Add(-retention), false)
	switch {
	case err != nil:
		logger.Error("audit retention not applied; nothing was deleted",
			"error", err, "retention", retention, "archive_dir", dir)
	case res.ArchivedCount > 0:
		logger.Info("audit records past the retention window archived and deleted",
			"count", res.ArchivedCount, "first_seq", res.FirstSeq, "last_seq", res.LastSeq,
			"file", filepath.Join(dir, res.ArchiveID+".jsonl"), "retention", retention)
	}
}

// SeedAdminOffline opens the SQLite database at dbPath, runs all framework and
// module migrations, and creates or updates an active administrator account
// (used by cmd/seedadmin).
func SeedAdminOffline(ctx context.Context, dbPath, username, password, displayName string) (accesscontracts.Account, error) {
	cfg := config.Default()
	cfg.Server.DataDir = filepath.Dir(dbPath)
	stack, err := foundation.Open(ctx, foundation.Options{
		Config:          cfg,
		SQLitePath:      dbPath,
		ExtraMigrations: modules.AllMigrations(database.EngineSQLite),
	})
	if err != nil {
		return accesscontracts.Account{}, err
	}
	defer func() { _ = stack.Close() }()

	host, err := runtime.New(runtime.Options{
		DrainTimeout:   5 * time.Second,
		CleanupTimeout: 5 * time.Second,
	}, nil)
	if err != nil {
		return accesscontracts.Account{}, err
	}
	root := modules.NewUserRoot()
	if err := runtime.StartRoot(ctx, host, foundation.NewModule(stack), root); err != nil {
		return accesscontracts.Account{}, err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = host.Stop(stopCtx)
	}()

	return root.Contracts.Access.SeedAdminOffline(ctx, username, password, displayName)
}
