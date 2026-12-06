// Package config defines the vendor-neutral configuration schema (CFG-001,
// CFG-002) and startup validation (CFG-003, CFG-004).
//
// Keys MUST remain proxy-neutral (CFG-001). Proxy-specific keys, if any, MAY
// only appear under an explicitly optional integration namespace and the
// server MUST start and operate correctly with that namespace absent
// (CFG-002).
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Default values; keep here so both validation and tests agree.
const (
	DefaultKeepaliveInterval = 30 * time.Second
	DefaultPongTimeout       = 10 * time.Second
	DefaultMaxRequestBody    = 32 << 20 // 32 MiB
	DefaultMaxHeaderBytes    = 64 << 10 // 64 KiB
	DefaultResponseHeaderTO  = 30 * time.Second
	// DefaultRequestBodyIdleTO is how long a caller may send nothing of its
	// request body. 60s is the read timeout a proxy in front gives by default
	// (Traefik's readTimeout, nginx's client_body_timeout), which a deployment
	// that allows long uploads has to switch off.
	DefaultRequestBodyIdleTO = 60 * time.Second
	DefaultMaxStreamsPerTun  = 128
	DefaultIDLE              = 5 * time.Minute
	// DefaultMaxResponseBody bounds a tunnelled application's response
	// (LIM-001). Generous enough for file downloads, bounded enough that one
	// tunnel cannot exhaust the server.
	DefaultMaxResponseBody = 1 << 30 // 1 GiB
	// DefaultMaxTunnelsPerID caps concurrent prefixes per principal (LIM-001).
	DefaultMaxTunnelsPerID = 10
	// DefaultGracePeriod is HM-015's stated default.
	DefaultGracePeriod = 60 * time.Second
	// DefaultAuditRetention is AUD-013's stated default.
	DefaultAuditRetention = 365 * 24 * time.Hour
	// DefaultDrainTimeout is the SC-005 graceful shutdown window.
	DefaultDrainTimeout = 30 * time.Second
	// DefaultDataDir keeps the database beside the working directory by
	// default but names it explicitly, so a deployment can move it.
	DefaultDataDir = "."
	// DefaultDebugListen is OBS-008's loopback default for the debug listener.
	DefaultDebugListen = "127.0.0.1:8082"
	// Console session defaults (CN-010, console design §9.1).
	DefaultConsoleAccessTTL   = 5 * time.Minute
	DefaultConsoleSessionTTL  = 30 * 24 * time.Hour
	DefaultConsoleIdleTimeout = 72 * time.Hour
	DefaultConsolePoll        = 5 * time.Second
	// MaxConsoleAccessTTL is the ceiling CN-010 sets on the access token
	// lifetime. Above it, the window in which a revoked session could still be
	// accepted by a cached token stops being a rounding error.
	MaxConsoleAccessTTL = 15 * time.Minute
	// MinConsolePoll bounds the live-view interval (CN-075) so a configured
	// value cannot turn the console into a load generator.
	MinConsolePoll = time.Second
)

// Config is the top-level schema. Field names are vendor-neutral per CFG-001.
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Proxy    ProxyConfig    `yaml:"proxy"`
	Control  ControlConfig  `yaml:"control"`
	Limits   LimitsConfig   `yaml:"limits"`
	Domains  []DomainConfig `yaml:"domains"`
	Identity IdentityConfig `yaml:"identity"`
	Tunnels  TunnelsConfig  `yaml:"tunnels"`
	Audit    AuditConfig    `yaml:"audit"`
	Console  ConsoleConfig  `yaml:"console"`
	Seed     SeedConfig     `yaml:"seed"`
	Cache    CacheConfig    `yaml:"cache"`
	Database DatabaseConfig `yaml:"database"`

	// Example optional integration namespace holder (CFG-002). Kept empty by
	// default; populated only when a deployment chooses to record
	// deployment-specific notes. The server starts correctly with it absent.
	Integrations map[string]any `yaml:"integrations,omitempty"`
}

// SeedConfig is the first administrator (AUTH-080..AUTH-084).
//
// It lives in the configuration rather than behind a bare environment variable
// because CFG-006 asks the three configuration sources to share one key
// namespace: every key here is automatically available as
// QALUM__SEED__<KEY>, which is what a container platform supplies.
//
// It is applied only when there is no active administrator (AUTH-082), so it
// cannot overwrite a password somebody has changed, and there is no built-in
// default password (AUTH-084).
type SeedConfig struct {
	Username string `yaml:"username,omitempty"`
	Password string `yaml:"password,omitempty"`
	// Name is the display name for the seeded account. Empty uses the
	// username, so a minimal seed block is two keys.
	Name string `yaml:"name,omitempty"`
	// ResetAdmin forces the seed for this start even when an administrator
	// exists (AUTH-083). It is the way back in after a forgotten password, and
	// it is audited.
	ResetAdmin bool `yaml:"resetAdmin,omitempty"`
}

// DisplayName is the name to record, defaulting to the username.
func (s SeedConfig) DisplayName() string {
	if s.Name != "" {
		return s.Name
	}
	return s.Username
}

// IdentityConfig holds OIDC provider configuration and JIT provisioning
// settings (Identity design §5.1, ID-040..ID-047).
type IdentityConfig struct {
	Providers     []OIDCProviderConfig `yaml:"providers"`
	AutoProvision bool                 `yaml:"autoProvision"`
	// Registration is what happens when an OIDC sign-in resolves to no user:
	// auto, approval or disabled (AUTH-052, ID-041). Empty takes the default,
	// which is approval -- `auto` hands a tunnel to anybody holding an account
	// at the provider, and `disabled` leaves a genuinely new colleague with no
	// way through at all.
	//
	// It replaces autoProvision, which could only express two of the three.
	// That field stays for one release so an existing file keeps working:
	// autoProvision: true with no registration set means auto.
	Registration string `yaml:"registration,omitempty"`
	// LocalAccounts enables username/password authentication (ID-020), so a
	// fresh deployment is usable before an external IdP is configured.
	LocalAccounts *bool             `yaml:"localAccounts,omitempty"`
	AllowedClaims map[string]string `yaml:"allowedClaims,omitempty"`
	AdminClaim    []string          `yaml:"adminClaim,omitempty"` // [key, value] that auto-promotes new principals to admin (ID-043)
}

// OIDCProviderConfig is one external identity provider (vendor-neutral per
// CFG-001). Discovery is automatic from <issuer>/.well-known/openid-configuration
// (ID-044); no endpoint is configured by hand.
type OIDCProviderConfig struct {
	ID           string `yaml:"id"`
	Issuer       string `yaml:"issuer"`
	ClientID     string `yaml:"clientID"`
	ClientSecret string `yaml:"clientSecret,omitempty"`
	// RedirectURL is no longer read: the console sends <control.host>/v1/console/
	// auth/oidc/callback, built from the request. It stays in the schema so a
	// file that still sets it loads (KnownFields), and Warnings says to drop it.
	RedirectURL string            `yaml:"redirectURL,omitempty"`
	Scopes      []string          `yaml:"scopes,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"` // shown on the login page's provider button (AUTH-021)
	// GroupsClaim names the ID-token claim listing the account's groups (default
	// "groups"). AllowedGroups restricts sign-in to those groups; AdminGroups
	// grants the admin role to their members.
	GroupsClaim   string   `yaml:"groupsClaim,omitempty"`
	AllowedGroups []string `yaml:"allowedGroups,omitempty"`
	AdminGroups   []string `yaml:"adminGroups,omitempty"`
	// Registration overrides identity.registration for sign-ins through this
	// provider (AUTH-052): `auto` trusts the provider and lets a new sign-in
	// straight in, `approval` holds it for an administrator, `disabled` refuses
	// it. Empty means identity.registration applies.
	Registration string `yaml:"registration,omitempty"`
}

type ServerConfig struct {
	Listen      string `yaml:"listen"`      // public listener, e.g. ":8080"
	AdminListen string `yaml:"adminListen"` // OBS-003 separate admin listener
	// DebugListen serves Go's runtime profiles on a listener of its own
	// (OBS-008). Loopback by default, so a profile can be taken where a
	// problem is happening without a restart; empty turns it off.
	DebugListen string `yaml:"debugListen"`
	// DataDir is where the database lives (AUD-004). A path relative to the
	// working directory makes durability depend on where the process happened
	// to be started from.
	DataDir string `yaml:"dataDir"`
	// DrainTimeout is how long in-flight requests get during a graceful
	// shutdown before listeners close (SC-005).
	DrainTimeout time.Duration `yaml:"drainTimeout"`
	// NodeID names this process in the console's live view (CN-052). The live
	// registry is per-node by construction, so the response says which node it
	// came from rather than implying it covers the deployment. Empty takes the
	// hostname, which in a container is the container id.
	NodeID string `yaml:"nodeID,omitempty"`
}

// TunnelsConfig is prefix allocation policy (HM-011, HM-015).
type TunnelsConfig struct {
	// GracePeriod is how long a released ephemeral prefix stays reserved for
	// its owner after the client disconnects (HM-015). It is also the
	// Retry-After the data plane reports while the prefix is down.
	GracePeriod time.Duration `yaml:"gracePeriod"`
	// RandomFallback allows the server to allocate a random prefix when the
	// requested one is unavailable (HM-011). Off by default: a client that
	// asked for a specific prefix should be told no, not quietly given
	// another (CD-009).
	RandomFallback bool `yaml:"randomFallback"`
}

// ConsoleConfig is the v0.2 web console policy (console design §9.1).
type ConsoleConfig struct {
	// Enabled serves the console API and page. A pointer so an explicit
	// `false` is distinguishable from an absent section, the same way
	// identity.localAccounts is.
	Enabled *bool `yaml:"enabled,omitempty"`
	// AccessTokenTTL is the console access token lifetime (CN-010). Validation
	// refuses anything above MaxConsoleAccessTTL: the token is only refused at
	// expiry by a client that never reaches the server, and a long one widens
	// that window for no benefit.
	AccessTokenTTL time.Duration `yaml:"accessTokenTTL"`
	// SessionTTL is the absolute lifetime of a browser session.
	SessionTTL time.Duration `yaml:"sessionTTL"`
	// IdleTimeout ends a session that has not been used for this long.
	IdleTimeout time.Duration `yaml:"idleTimeout"`
	// PollInterval is the live-view refresh interval handed to the frontend
	// (CN-075), so the cadence is an operator decision rather than a constant
	// compiled into the page.
	PollInterval time.Duration `yaml:"pollInterval"`
}

// ConsoleEnabled reports the CN-070 setting, which defaults to on.
func (c *ConsoleConfig) ConsoleEnabled() bool {
	if c == nil || c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

// AuditConfig is audit trail policy (AUD-013).
type AuditConfig struct {
	// Retention is how long audit records are kept: DefaultAuditRetention
	// (365 days, AUD-013's recommendation) unless set. Zero keeps them
	// forever.
	Retention time.Duration `yaml:"retention"`
	// Archive is where records past the window go before they are deleted
	// (ID-064).
	Archive AuditArchiveConfig `yaml:"archive"`
}

// AuditArchiveConfig is audit.archive.
type AuditArchiveConfig struct {
	// Dir is the directory the retention job writes each archive to: a JSON
	// Lines file of the records and a manifest beside it. Empty deletes
	// expired records without archiving them, as before the archive existed.
	Dir string `yaml:"dir"`
}

// CacheConfig says where the short-lived login state lives: the challenges a
// device key signs, the registrations waiting for approval, and the password
// throttle (DESIGN.qalum-identity.md §2.3).
type CacheConfig struct {
	// URL is a Redis connection URL (redis://, rediss:// or unix://). Empty
	// keeps that state in this process's memory. It usually carries a
	// password, so it is never logged or echoed in an error as written.
	URL string `yaml:"url,omitempty"`
}

// DatabaseConfig says which database holds the server's records.
type DatabaseConfig struct {
	// URL is a PostgreSQL (postgres:// or postgresql://) or MySQL (mysql://)
	// connection URL. Empty keeps the records in the embedded SQLite file under
	// server.dataDir. It
	// carries the password, so it is never logged or echoed in an error as
	// written; use RedactedDatabaseURL to say where it points.
	URL string `yaml:"url,omitempty"`
}

// databaseSchemes are the URL forms the database layer accepts.
var databaseSchemes = map[string]bool{"postgres": true, "postgresql": true, "mysql": true}

// RedactedDatabaseURL renders where the database is, for error messages and
// logs: scheme, host and database name, and never the user information or the
// query (a password can sit in either, and so can sslkey paths). Anything that
// does not look like a database address is not echoed at all.
func RedactedDatabaseURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || !databaseSchemes[u.Scheme] || u.Host == "" {
		return "(not a database URL)"
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

// cacheSchemes are the URL forms the Redis client accepts.
var cacheSchemes = map[string]bool{"redis": true, "rediss": true, "unix": true}

// RedactedCacheURL renders where the cache is, for error messages and logs:
// scheme, host and database, and never the user information -- a password can
// sit in either half of it (redis://secret@host). Anything that does not look
// like a cache address is not echoed at all: it may be a password pasted into
// the wrong place.
func RedactedCacheURL(raw string) string {
	u, err := url.Parse(raw)
	switch {
	case err != nil || !cacheSchemes[u.Scheme]:
		return "(not a cache URL)"
	case u.Scheme == "unix":
		return "unix://" + u.Path
	case u.Host == "":
		return "(not a cache URL)"
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

type ProxyConfig struct {
	ForwardedHeaders bool     `yaml:"forwardedHeaders"`
	TrustedProxies   []string `yaml:"trustedProxies,omitempty"`
	TrustedHopCount  *int     `yaml:"trustedHopCount,omitempty"`
	ProxyProtocol    bool     `yaml:"proxyProtocol"`
}

type ControlConfig struct {
	Host              string        `yaml:"host"`
	KeepaliveInterval time.Duration `yaml:"keepaliveInterval"`
	PongTimeout       time.Duration `yaml:"pongTimeout"`
	AllowedOrigins    []string      `yaml:"allowedOrigins,omitempty"`
}

type LimitsConfig struct {
	MaxRequestBody   ByteSize      `yaml:"maxRequestBody"`
	MaxResponseBody  ByteSize      `yaml:"maxResponseBody"` // LIM-001
	MaxHeaderBytes   ByteSize      `yaml:"maxHeaderBytes"`
	ResponseHeaderTO time.Duration `yaml:"responseHeaderTimeout"`
	// RequestBodyIdleTO gives up on a caller that sends nothing of its body
	// for this long. LIM-004's timer starts once the body is in, so it cannot
	// bound a caller that stops halfway, and such a caller holds one of the
	// tunnel's stream slots for as long as it keeps the connection open. It
	// bounds the other direction too (CD-125): a caller that takes nothing of
	// the response for this long has its response ended.
	RequestBodyIdleTO   time.Duration `yaml:"requestBodyIdleTimeout"`
	MaxStreamsPerTunnel int           `yaml:"maxStreamsPerTunnel"`
	// MaxTunnelsPerIdentity caps how many prefixes one principal can hold at
	// once (LIM-001). Zero means unlimited.
	MaxTunnelsPerIdentity int `yaml:"maxTunnelsPerIdentity"`
}

type DomainConfig struct {
	ID             string   `yaml:"id"`
	Host           string   `yaml:"host"`
	Default        bool     `yaml:"default"`
	ReservedLabels []string `yaml:"reservedLabels,omitempty"`
}

// Load reads the configuration file at path. The file is not strictly
// required to exist for S0 wiring; callers that need a file should pass an
// explicit path. Returns an error if the file exists but cannot be parsed.
func Load(path string) (*Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}
	data, err := readFile(path)
	if err != nil {
		if errors.Is(err, errNotExist) {
			return cfg, nil
		}
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := parseYAML(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.applyDefaults()
	return cfg, nil
}

// applyDefaults fills zero values with the spec defaults so a minimal config
// works. Explicit zero-duration is not meaningful in QALUM, so we treat it
// as unset.
func (c *Config) applyDefaults() {
	if c.Control.KeepaliveInterval == 0 {
		c.Control.KeepaliveInterval = DefaultKeepaliveInterval
	}
	if c.Control.PongTimeout == 0 {
		c.Control.PongTimeout = DefaultPongTimeout
	}
	if c.Limits.MaxRequestBody == 0 {
		c.Limits.MaxRequestBody = DefaultMaxRequestBody
	}
	if c.Limits.MaxHeaderBytes == 0 {
		c.Limits.MaxHeaderBytes = DefaultMaxHeaderBytes
	}
	if c.Limits.ResponseHeaderTO == 0 {
		c.Limits.ResponseHeaderTO = DefaultResponseHeaderTO
	}
	if c.Limits.RequestBodyIdleTO == 0 {
		c.Limits.RequestBodyIdleTO = DefaultRequestBodyIdleTO
	}
	if c.Limits.MaxStreamsPerTunnel == 0 {
		c.Limits.MaxStreamsPerTunnel = DefaultMaxStreamsPerTun
	}
	if c.Console.AccessTokenTTL == 0 {
		c.Console.AccessTokenTTL = DefaultConsoleAccessTTL
	}
	if c.Console.SessionTTL == 0 {
		c.Console.SessionTTL = DefaultConsoleSessionTTL
	}
	if c.Console.IdleTimeout == 0 {
		c.Console.IdleTimeout = DefaultConsoleIdleTimeout
	}
	if c.Console.PollInterval == 0 {
		c.Console.PollInterval = DefaultConsolePoll
	}
}

// Default returns a minimal working configuration. Per Gate G-1 the public
// listener defaults to loopback until S3 lands the trust boundary.
func Default() *Config {
	return &Config{
		Server: ServerConfig{
			Listen:       "127.0.0.1:8080", // G-1: loopback default
			AdminListen:  "127.0.0.1:8081",
			DebugListen:  DefaultDebugListen,
			DataDir:      DefaultDataDir,
			DrainTimeout: DefaultDrainTimeout,
		},
		Proxy: ProxyConfig{
			// SRV-002: the server must run correctly with no edge proxy in
			// front of it, and CFG-003 rejects forwardedHeaders without
			// trustedProxies -- so leaving this on made Default() fail its own
			// Validate() and zero-config startup impossible. A deployment
			// behind a proxy turns it on together with trustedProxies.
			ForwardedHeaders: false,
			TrustedProxies:   nil,
		},
		Control: ControlConfig{
			Host:              "control.example.com",
			KeepaliveInterval: DefaultKeepaliveInterval,
			PongTimeout:       DefaultPongTimeout,
		},
		Limits: LimitsConfig{
			MaxRequestBody:        DefaultMaxRequestBody,
			MaxResponseBody:       DefaultMaxResponseBody,
			MaxHeaderBytes:        DefaultMaxHeaderBytes,
			ResponseHeaderTO:      DefaultResponseHeaderTO,
			RequestBodyIdleTO:     DefaultRequestBodyIdleTO,
			MaxStreamsPerTunnel:   DefaultMaxStreamsPerTun,
			MaxTunnelsPerIdentity: DefaultMaxTunnelsPerID,
		},
		Tunnels: TunnelsConfig{
			GracePeriod:    DefaultGracePeriod,
			RandomFallback: false, // HM-011/CD-009: refuse rather than substitute
		},
		Audit: AuditConfig{
			Retention: DefaultAuditRetention,
		},
		Console: ConsoleConfig{
			AccessTokenTTL: DefaultConsoleAccessTTL,
			SessionTTL:     DefaultConsoleSessionTTL,
			IdleTimeout:    DefaultConsoleIdleTimeout,
			PollInterval:   DefaultConsolePoll,
		},
	}
}

// Validate enforces the CFG-003 rejection rules and returns a specific,
// actionable error. It MUST NOT start a server in a degraded state.
func (c *Config) Validate() error {
	var errs []string

	// CFG-003: forwardedHeaders: true with empty trustedProxies (TP-003).
	if c.Proxy.ForwardedHeaders && len(c.Proxy.TrustedProxies) == 0 && c.Proxy.TrustedHopCount == nil {
		errs = append(errs, "proxy.forwardedHeaders is true but proxy.trustedProxies is empty (TP-003): set trustedProxies or disable forwardedHeaders")
	}

	// CFG-003: trustedProxies combined with trustedHopCount (mutually exclusive).
	if len(c.Proxy.TrustedProxies) > 0 && c.Proxy.TrustedHopCount != nil {
		errs = append(errs, "proxy.trustedProxies and proxy.trustedHopCount are mutually exclusive (TP-007): specify one")
	}

	// Every entry has to be a CIDR or an address. The check above only asked
	// whether the list was non-empty, so `["not-a-cidr"]` satisfied it: the
	// operator had configured trust, the validator agreed, and nothing was
	// trusted. A trust list that quietly trusts nobody is the worst kind of
	// security setting -- it fails in the direction that looks like it worked.
	for _, entry := range c.Proxy.TrustedProxies {
		if _, _, err := net.ParseCIDR(entry); err == nil {
			continue
		}
		if net.ParseIP(entry) != nil {
			continue
		}
		errs = append(errs, fmt.Sprintf(
			"proxy.trustedProxies: %q is neither a CIDR block nor an address (want 10.0.0.0/8 or 192.0.2.1)", entry))
	}

	// A listen address that cannot be parsed used to get all the way to bind
	// time: the database was opened and migrated, the console was enabled, and
	// the failure arrived as an unspecified error rather than as the
	// configuration error it is.
	for _, l := range []struct{ what, addr string }{
		{"server.listen", c.Server.Listen},
		{"server.adminListen", c.Server.AdminListen},
		{"server.debugListen", c.Server.DebugListen},
	} {
		if l.addr == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(l.addr); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %q is not a host:port address (%v)", l.what, l.addr, err))
		}
	}

	errs = append(errs, CheckDomains(c.Domains, c.Control.Host)...)

	// CFG-003: Identity provider validation (ID-044).
	seenProv := make(map[string]bool)
	for _, p := range c.Identity.Providers {
		if p.ID == "" {
			errs = append(errs, "identity.providers: provider with empty id")
		}
		if seenProv[p.ID] {
			errs = append(errs, fmt.Sprintf("identity.providers: duplicate provider id %q", p.ID))
		}
		seenProv[p.ID] = true
		if p.Issuer == "" {
			errs = append(errs, fmt.Sprintf("identity.providers: provider %q has empty issuer", p.ID))
		}
		if p.ClientID == "" {
			errs = append(errs, fmt.Sprintf("identity.providers: provider %q has empty clientID", p.ID))
		}
		// AUTH-052: a typo here would fall back to the deployment's mode, which
		// can be more open than the operator meant, so it stops the server.
		switch strings.ToLower(strings.TrimSpace(p.Registration)) {
		case "", "auto", "approval", "disabled":
		default:
			errs = append(errs, fmt.Sprintf("identity.providers: provider %q registration %q is not one of auto, approval, disabled",
				p.ID, p.Registration))
		}
	}
	// ID-043: adminClaim must be [key, value] if set.
	// AUTH-052: three modes and no others. Caught here so a typo stops the
	// server rather than surfacing as a refused login weeks later.
	switch strings.ToLower(strings.TrimSpace(c.Identity.Registration)) {
	case "", "auto", "approval", "disabled":
	default:
		return fmt.Errorf("identity.registration: %q is not one of auto, approval, disabled",
			c.Identity.Registration)
	}
	// AUTH-084: half a seed cannot be applied, and ignoring it would leave an
	// operator waiting for an account that is never going to appear.
	if (c.Seed.Username == "") != (c.Seed.Password == "") {
		return fmt.Errorf("seed: username and password must be set together")
	}
	if len(c.Identity.AdminClaim) != 0 && len(c.Identity.AdminClaim) != 2 {
		errs = append(errs, "identity.adminClaim must be a [key, value] pair or empty")
	}

	// CFG-003 applied to the console (CN-010, CN-075). A value out of range is
	// refused at startup rather than clamped: a deployment that asked for a
	// one-hour access token and silently got five minutes has been told
	// nothing, and the operator finds out from behaviour.
	if c.Console.AccessTokenTTL < 0 {
		errs = append(errs, fmt.Sprintf("console.accessTokenTTL is %s: must not be negative", c.Console.AccessTokenTTL))
	}
	// A negative timeout fires at once, failing every request or every
	// upload; zero is "absent" and has already become the default.
	if c.Limits.ResponseHeaderTO < 0 {
		errs = append(errs, fmt.Sprintf("limits.responseHeaderTimeout is %s: must not be negative", c.Limits.ResponseHeaderTO))
	}
	if c.Limits.RequestBodyIdleTO < 0 {
		errs = append(errs, fmt.Sprintf("limits.requestBodyIdleTimeout is %s: must not be negative", c.Limits.RequestBodyIdleTO))
	}
	if c.Console.AccessTokenTTL > MaxConsoleAccessTTL {
		errs = append(errs, fmt.Sprintf("console.accessTokenTTL is %s: the maximum is %s (CN-010), because a longer token widens the window in which a revoked session is still accepted",
			c.Console.AccessTokenTTL, MaxConsoleAccessTTL))
	}
	if c.Console.SessionTTL < 0 {
		errs = append(errs, fmt.Sprintf("console.sessionTTL is %s: must not be negative", c.Console.SessionTTL))
	}
	if c.Console.IdleTimeout < 0 {
		errs = append(errs, fmt.Sprintf("console.idleTimeout is %s: must not be negative", c.Console.IdleTimeout))
	}
	if c.Console.SessionTTL > 0 && c.Console.AccessTokenTTL > c.Console.SessionTTL {
		errs = append(errs, fmt.Sprintf("console.accessTokenTTL (%s) exceeds console.sessionTTL (%s): the access token would outlive the session that issued it",
			c.Console.AccessTokenTTL, c.Console.SessionTTL))
	}
	if c.Console.PollInterval != 0 && c.Console.PollInterval < MinConsolePoll {
		errs = append(errs, fmt.Sprintf("console.pollInterval is %s: the minimum is %s (CN-075)",
			c.Console.PollInterval, MinConsolePoll))
	}

	// The scheme is checked here so a typo stops the server before it opens
	// the database; whether the address answers is checked when the cache is
	// opened, also before the server serves anything.
	if raw := strings.TrimSpace(c.Cache.URL); raw != "" {
		u, err := url.Parse(raw)
		switch {
		case err != nil:
			errs = append(errs, "cache.url is not a URL (want redis://host:6379/0, rediss://… or unix://…)")
		case !cacheSchemes[u.Scheme]:
			errs = append(errs, "cache.url: the scheme is not one of redis, rediss, unix")
		}
	}

	// The message never quotes the value: it holds the database password.
	if raw := strings.TrimSpace(c.Database.URL); raw != "" {
		u, err := url.Parse(raw)
		switch {
		case err != nil:
			errs = append(errs, "database.url is not a URL (want postgres://user:password@host:5432/dbname or mysql://user:password@host:3306/dbname)")
		case !databaseSchemes[u.Scheme]:
			errs = append(errs, "database.url: the scheme is not one of postgres, postgresql, mysql")
		case u.Host == "":
			errs = append(errs, "database.url: no host")
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("configuration invalid: %s", strings.Join(errs, "; "))
	}
	return nil
}

// Warnings returns non-fatal startup warnings (CFG-004).
func (c *Config) Warnings() []string {
	var ws []string
	for _, p := range c.Proxy.TrustedProxies {
		if isBroadPublic(p) {
			ws = append(ws, fmt.Sprintf("trustedProxies includes broad public range %q; this defeats forwarded-metadata trust (§7) — adjust before production", p))
		}
	}
	for _, p := range c.Identity.Providers {
		if p.RedirectURL != "" {
			ws = append(ws, fmt.Sprintf("identity.providers: provider %q sets redirectURL, which is ignored — the console sends <control.host>/v1/console/auth/oidc/callback; remove the key", p.ID))
		}
	}
	return ws
}

// isBroadPublic reports whether a CIDR is 0.0.0.0/0, ::/0, or a /8 or wider
// public prefix. Private ranges (RFC 1918, ULA) are not flagged.
func isBroadPublic(cidr string) bool {
	pfx, err := netip.ParsePrefix(cidr)
	if err != nil {
		return false
	}
	addr := pfx.Addr()
	bits := pfx.Bits()
	if addr.IsUnspecified() {
		return true // 0.0.0.0/0 or ::/0
	}
	// Public and /8-or-wider (IPv4) or /16-or-wider (IPv6 rough heuristic).
	if !addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast() {
		if addr.Is4() && bits <= 8 {
			return true
		}
		if addr.Is6() && bits <= 16 {
			return true
		}
	}
	return false
}

// normalizeDomain mirrors HM-002 ordering (minus port and trailing dot; the
// full punycode step is applied at routing time in S2). For config-time
// collision detection ASCII lowercase + port/dot stripping is sufficient.
func normalizeDomain(host string) string {
	h := strings.TrimSpace(host)
	// A bracketed IPv6 literal keeps its brackets; the port, if any, is what
	// follows the closing one. Scanning for the last ':' instead cut
	// "[2001:db8::1]" down to "[2001:db8:", because the colons inside the
	// literal look exactly like a port separator.
	if strings.HasPrefix(h, "[") {
		if end := strings.IndexByte(h, ']'); end >= 0 {
			h = h[:end+1]
			return strings.ToLower(h)
		}
	}
	if i := strings.LastIndexByte(h, ':'); i >= 0 {
		// Strip a trailing :port only when it looks like a port, not part of
		// a bare IPv6 literal. Config domains are hostnames here.
		if strings.IndexByte(h[i+1:], ':') < 0 {
			h = h[:i]
		}
	}
	h = strings.TrimSuffix(h, ".")
	return strings.ToLower(h)
}

// CheckDomains is CFG-003's domain rule, shared with the setting system that
// lets an administrator add tunnel domains at run time: no two domains may
// normalise to the same host, and none may be the control host (HM-005).
func CheckDomains(domains []DomainConfig, controlHost string) []string {
	var errs []string
	seen := make(map[string]string)
	for _, d := range domains {
		key := normalizeDomain(d.Host)
		if prev, ok := seen[key]; ok {
			errs = append(errs, fmt.Sprintf("domains overlap: %q and %q both normalise to %q", d.ID, prev, key))
		}
		seen[key] = d.ID
	}
	ch := normalizeDomain(controlHost)
	for _, d := range domains {
		if normalizeDomain(d.Host) == ch {
			errs = append(errs, fmt.Sprintf("tunnel domain %q (%s) collides with control host %q (HM-005)", d.Host, d.ID, controlHost))
		}
	}
	return errs
}
