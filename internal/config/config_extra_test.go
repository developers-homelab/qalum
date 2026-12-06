package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// config_extra_test.go covers CFG-001..004: the vendor-neutral schema, the
// defaults the spec fixes, the startup rejections, and the broad-range
// warning. It also records the schema keys the design documents call for.

// --- loading ---

func TestLoadWithNoPathReturnsDefaults(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Control.KeepaliveInterval != DefaultKeepaliveInterval {
		t.Fatalf("keepalive = %v, want %v", cfg.Control.KeepaliveInterval, DefaultKeepaliveInterval)
	}
}

func TestLoadMissingFileReturnsDefaultsInExtra(t *testing.T) {
	// A deployment with no config file is a valid starting point; a missing
	// file is not an error.
	cfg, err := Load(filepath.Join(t.TempDir(), "absent.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg == nil {
		t.Fatal("Load returned no config")
	}
}

func TestLoadReadsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.yaml")
	if err := os.WriteFile(path, []byte(`
server:
  listen: "0.0.0.0:9090"
  adminListen: "127.0.0.1:9091"
control:
  host: control.example.com
  keepaliveInterval: 45s
domains:
  - id: default
    host: tunnel.example.com
    default: true
    reservedLabels: [www, api]
`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Listen != "0.0.0.0:9090" {
		t.Errorf("listen = %q", cfg.Server.Listen)
	}
	if cfg.Control.KeepaliveInterval != 45*time.Second {
		t.Errorf("keepalive = %v, want 45s", cfg.Control.KeepaliveInterval)
	}
	if len(cfg.Domains) != 1 || cfg.Domains[0].Host != "tunnel.example.com" {
		t.Errorf("domains = %+v", cfg.Domains)
	}
	if len(cfg.Domains[0].ReservedLabels) != 2 {
		t.Errorf("reservedLabels = %v", cfg.Domains[0].ReservedLabels)
	}
}

func TestLoadReportsMalformedYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.yaml")
	if err := os.WriteFile(path, []byte("server: [unterminated"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load accepted malformed YAML")
	}
}

func TestLoadReportsAReadFailure(t *testing.T) {
	restore := SetReadFile(func(string) ([]byte, error) { return nil, errors.New("permission denied") })
	defer restore()

	if _, err := Load("anything"); err == nil {
		t.Fatal("Load ignored a read failure")
	}
}

func TestLoadAppliesDefaultsToAPartialFile(t *testing.T) {
	// §10.1 pins the recommended defaults; a file that sets one of them must
	// not zero out the rest.
	path := filepath.Join(t.TempDir(), "qalum.yaml")
	if err := os.WriteFile(path, []byte("control:\n  host: control.example.com\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for name, got := range map[string]any{
		"keepaliveInterval":     cfg.Control.KeepaliveInterval,
		"pongTimeout":           cfg.Control.PongTimeout,
		"maxRequestBody":        cfg.Limits.MaxRequestBody,
		"maxHeaderBytes":        cfg.Limits.MaxHeaderBytes,
		"responseHeaderTimeout": cfg.Limits.ResponseHeaderTO,
		"maxStreamsPerTunnel":   cfg.Limits.MaxStreamsPerTunnel,
	} {
		if got == nil || got == 0 || got == time.Duration(0) {
			t.Errorf("%s left at zero after applyDefaults", name)
		}
	}
}

func TestDefaultPathReadsTheDocumentedEnvVar(t *testing.T) {
	t.Setenv("QALUM_SERVER_CONFIG", "")
	if got := DefaultPath(); got != "" {
		t.Fatalf("DefaultPath = %q with the env var unset, want empty", got)
	}
	t.Setenv("QALUM_SERVER_CONFIG", "/etc/qalum/config.yaml")
	if got := DefaultPath(); got != "/etc/qalum/config.yaml" {
		t.Fatalf("DefaultPath = %q", got)
	}
}

func TestParseYAMLRejectsAScalarDocument(t *testing.T) {
	var cfg Config
	if err := parseYAML([]byte("just a string"), &cfg); err == nil {
		t.Fatal("parseYAML accepted a scalar document")
	}
}

// --- §10.1 recommended defaults ---

func TestDefaultsMatchTheRecommendedTable(t *testing.T) {
	cfg := Default()
	for name, tc := range map[string]struct{ got, want any }{
		"keepalive ping interval": {cfg.Control.KeepaliveInterval, 30 * time.Second},
		"pong timeout":            {cfg.Control.PongTimeout, 10 * time.Second},
		"response header timeout": {cfg.Limits.ResponseHeaderTO, 30 * time.Second},
		"max request body":        {cfg.Limits.MaxRequestBody, ByteSize(32 << 20)},
		"max header bytes":        {cfg.Limits.MaxHeaderBytes, ByteSize(64 << 10)},
		"max streams per tunnel":  {cfg.Limits.MaxStreamsPerTunnel, 128},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v (§10.1)", name, tc.got, tc.want)
		}
	}
}

func TestAutoProvisionDefaultsToFalse(t *testing.T) {
	// ID-041: defaulting to open would let anyone with a Google account obtain
	// a tunnel on a personal deployment.
	if Default().Identity.AutoProvision {
		t.Fatal("autoProvision defaults to true")
	}
}

func TestTrustedProxiesDefaultsToEmpty(t *testing.T) {
	// TP-003: a secure default is worth an explicit configuration step.
	if len(Default().Proxy.TrustedProxies) != 0 {
		t.Fatal("trustedProxies is non-empty by default")
	}
}

func TestProxyProtocolDefaultsToOff(t *testing.T) {
	// TP-012: PROXY protocol MUST be enabled per listener, never inferred.
	if Default().Proxy.ProxyProtocol {
		t.Fatal("proxyProtocol defaults to true; TP-012 requires it be explicit")
	}
}

func TestDefaultConfigurationPassesItsOwnValidation(t *testing.T) {
	// Load("") returns Default(), and the server validates before starting.
	// A default that cannot validate makes the zero-config path unstartable.
	if err := Default().Validate(); err != nil {
		t.Fatalf("Default() fails Validate(): %v", err)
	}
}

// --- CFG-003 rejections ---

func TestValidateRejectsForwardedHeadersWithoutTrust(t *testing.T) {
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = true
	cfg.Proxy.TrustedProxies = nil
	cfg.Proxy.TrustedHopCount = nil

	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted forwardedHeaders with no trust configuration")
	}
	if !strings.Contains(err.Error(), "TP-003") {
		t.Errorf("err = %v, want TP-003 cited", err)
	}
}

func TestValidateAcceptsForwardedHeadersWithHopCount(t *testing.T) {
	// TP-007's hop-count strategy is the documented alternative to a CIDR list.
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = true
	cfg.Proxy.TrustedProxies = nil
	one := 1
	cfg.Proxy.TrustedHopCount = &one

	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidateRejectsBothTrustStrategies(t *testing.T) {
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = true
	cfg.Proxy.TrustedProxies = []string{"10.0.0.0/8"}
	one := 1
	cfg.Proxy.TrustedHopCount = &one

	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted both trustedProxies and trustedHopCount")
	}
	if !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("err = %v, want a mutual-exclusion message", err)
	}
}

func TestValidateRejectsOverlappingDomainsInExtra(t *testing.T) {
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = false
	cfg.Domains = []DomainConfig{
		{ID: "a", Host: "tunnel.example.com"},
		{ID: "b", Host: "TUNNEL.example.com."}, // normalises identically
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted two domains that normalise identically")
	}
	if !strings.Contains(err.Error(), "overlap") {
		t.Errorf("err = %v, want an overlap message", err)
	}
}

func TestValidateRejectsTunnelDomainCollidingWithControlHost(t *testing.T) {
	// HM-005: the Control Host is reserved. A page that authenticates users
	// must never be servable from a hostname a user can allocate.
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = false
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []DomainConfig{{ID: "collides", Host: "Control.Example.COM."}}

	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted a tunnel domain equal to the control host")
	}
	if !strings.Contains(err.Error(), "HM-005") {
		t.Errorf("err = %v, want HM-005 cited", err)
	}
}

func TestValidateReportsEveryProblemAtOnce(t *testing.T) {
	// CFG-003 asks for a specific, actionable message; fixing one problem only
	// to be told about the next is a poor use of a restart.
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = true
	cfg.Proxy.TrustedProxies = nil
	cfg.Control.Host = "control.example.com"
	cfg.Domains = []DomainConfig{
		{ID: "a", Host: "control.example.com"},
		{ID: "b", Host: "control.example.com"},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted a configuration with several problems")
	}
	for _, want := range []string{"TP-003", "overlap", "HM-005"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q reported too", err, want)
		}
	}
}

// --- CFG-003: identity provider validation (ID-044) ---

func TestValidateRejectsIncompleteProviders(t *testing.T) {
	base := func() *Config {
		c := Default()
		c.Proxy.ForwardedHeaders = false
		return c
	}
	for name, tc := range map[string]struct {
		provider OIDCProviderConfig
		want     string
	}{
		"empty id":       {OIDCProviderConfig{Issuer: "https://i", ClientID: "c"}, "empty id"},
		"empty issuer":   {OIDCProviderConfig{ID: "p", ClientID: "c"}, "empty issuer"},
		"empty clientID": {OIDCProviderConfig{ID: "p", Issuer: "https://i"}, "empty clientID"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := base()
			cfg.Identity.Providers = []OIDCProviderConfig{tc.provider}
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("Validate accepted a provider with %s", name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestValidateRejectsDuplicateProviderIDs(t *testing.T) {
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = false
	cfg.Identity.Providers = []OIDCProviderConfig{
		{ID: "google", Issuer: "https://a", ClientID: "c"},
		{ID: "google", Issuer: "https://b", ClientID: "c"},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted duplicate provider ids")
	}
	if !strings.Contains(err.Error(), "duplicate provider id") {
		t.Errorf("err = %v", err)
	}
}

// No redirectURL: the console builds the callback from the request, so the
// key is not needed, and nothing warns about a provider that leaves it out.
func TestValidateAcceptsAWellFormedProvider(t *testing.T) {
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = false
	cfg.Identity.Providers = []OIDCProviderConfig{{
		ID: "keycloak", Issuer: "https://kc.example.com/realms/main", ClientID: "qalum",
	}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if ws := cfg.Warnings(); len(ws) != 0 {
		t.Fatalf("warnings for a provider without redirectURL: %v", ws)
	}
}

// A file written for an older server still sets redirectURL. It loads -- the
// key is ignored, not refused -- and the start-up warning names the provider
// and says the key can go.
func TestARedirectURLStillLoadsAndIsWarnedAbout(t *testing.T) {
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = false
	cfg.Identity.Providers = []OIDCProviderConfig{{
		ID: "keycloak", Issuer: "https://kc.example.com/realms/main", ClientID: "qalum",
		RedirectURL: "https://control.example.com/v1/console/auth/oidc/callback",
	}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate refused a provider that still sets redirectURL: %v", err)
	}
	ws := cfg.Warnings()
	if len(ws) != 1 || !strings.Contains(ws[0], `"keycloak"`) || !strings.Contains(ws[0], "redirectURL") {
		t.Fatalf("warnings = %v, want one naming the provider and redirectURL", ws)
	}
}

func TestValidateChecksAProvidersRegistration(t *testing.T) {
	// AUTH-052: a provider may override identity.registration. A typo stops the
	// server rather than falling back to a default that may be more open.
	for value, ok := range map[string]bool{
		"": true, "auto": true, "approval": true, "disabled": true, " Auto ": true,
		"yes": false, "trust": false,
	} {
		cfg := Default()
		cfg.Proxy.ForwardedHeaders = false
		cfg.Identity.Providers = []OIDCProviderConfig{{
			ID: "corp", Issuer: "https://sso.example.com", ClientID: "qalum", Registration: value,
		}}
		err := cfg.Validate()
		if ok && err != nil {
			t.Errorf("registration %q refused: %v", value, err)
		}
		if !ok && (err == nil || !strings.Contains(err.Error(), `"corp"`) || !strings.Contains(err.Error(), "registration")) {
			t.Errorf("registration %q: err = %v, want one naming the provider and registration", value, err)
		}
	}
}

func TestValidateRejectsAMalformedAdminClaim(t *testing.T) {
	// ID-043: adminClaim is a [key, value] pair; a one-element list would
	// half-configure auto-promotion.
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = false
	cfg.Identity.AdminClaim = []string{"qalum_admin"}

	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted a one-element adminClaim")
	}
	if !strings.Contains(err.Error(), "adminClaim") {
		t.Errorf("err = %v", err)
	}
}

func TestValidateAcceptsAnAdminClaimPair(t *testing.T) {
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = false
	cfg.Identity.AdminClaim = []string{"qalum_admin", "true"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

// --- CFG-004 warnings ---

func TestWarningsFlagBroadPublicRanges(t *testing.T) {
	for _, cidr := range []string{"0.0.0.0/0", "::/0", "8.0.0.0/8", "2000::/16"} {
		cfg := Default()
		cfg.Proxy.TrustedProxies = []string{cidr}
		ws := cfg.Warnings()
		if len(ws) == 0 {
			t.Errorf("no warning for %q; CFG-004 asks for one", cidr)
			continue
		}
		if !strings.Contains(ws[0], cidr) {
			t.Errorf("warning for %q = %q, want the range named", cidr, ws[0])
		}
	}
}

func TestWarningsStaySilentForPrivateRanges(t *testing.T) {
	// A deployment behind a private-network proxy is the normal case and must
	// not be warned at every start.
	for _, cidr := range []string{"10.0.0.0/8", "172.18.0.0/16", "192.168.1.0/24", "127.0.0.0/8", "fd00::/8"} {
		cfg := Default()
		cfg.Proxy.TrustedProxies = []string{cidr}
		if ws := cfg.Warnings(); len(ws) != 0 {
			t.Errorf("private range %q warned: %v", cidr, ws)
		}
	}
}

func TestWarningsIgnoreMalformedCIDRs(t *testing.T) {
	// A malformed entry is a validation concern, not a broad-range warning.
	cfg := Default()
	cfg.Proxy.TrustedProxies = []string{"not-a-cidr", "10.0.0.1"}
	if ws := cfg.Warnings(); len(ws) != 0 {
		t.Fatalf("malformed entries warned: %v", ws)
	}
}

func TestWarningsOnNoTrustedProxies(t *testing.T) {
	if ws := Default().Warnings(); len(ws) != 0 {
		t.Fatalf("warnings with an empty trust list: %v", ws)
	}
}

// --- CFG-001 / CFG-002: vendor neutrality ---

func TestSchemaCarriesNoProxyProductNames(t *testing.T) {
	// CFG-001: naming the reference proxy in the core schema reintroduces the
	// coupling the specification removes.
	path := filepath.Join(t.TempDir(), "qalum.yaml")
	if err := os.WriteFile(path, []byte(`
server:
  listen: "127.0.0.1:8080"
proxy:
  forwardedHeaders: false
control:
  host: control.example.com
`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	// The struct tags are the schema; assert none of them name a product.
	for _, product := range []string{"traefik", "nginx", "caddy", "haproxy", "envoy", "cloudflare"} {
		if strings.Contains(strings.ToLower(schemaKeys()), product) {
			t.Errorf("core schema names %q (CFG-001)", product)
		}
	}
}

func TestServerStartsWithTheIntegrationNamespaceAbsent(t *testing.T) {
	// CFG-002: proxy-specific keys may only appear under an explicitly
	// optional namespace, and the server must operate with it absent.
	cfg := Default()
	cfg.Proxy.ForwardedHeaders = false
	cfg.Integrations = nil
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate with no integrations namespace: %v", err)
	}
}

func TestIntegrationNamespaceIsIgnoredByValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.yaml")
	if err := os.WriteFile(path, []byte(`
server:
  listen: "127.0.0.1:8080"
proxy:
  forwardedHeaders: false
control:
  host: control.example.com
integrations:
  someProxy:
    note: "deployment-specific"
`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(cfg.Integrations) == 0 {
		t.Fatal("the integrations namespace was dropped")
	}
}

// --- schema keys the design documents specify ---

func TestSchemaCarriesTheKeysTheDesignsRequire(t *testing.T) {
	// Each of these is named as configurable by a normative requirement. A key
	// that is absent means the value is fixed in code and a deployment cannot
	// set it.
	keys := schemaKeys()
	for _, tc := range []struct{ key, req string }{
		{"listen", "CFG-001"},
		{"adminListen", "OBS-003"},
		{"forwardedHeaders", "CFG-001"},
		{"trustedProxies", "TP-002"},
		{"trustedHopCount", "TP-007"},
		{"proxyProtocol", "TP-012"},
		{"keepaliveInterval", "WS-003"},
		{"pongTimeout", "CLI-001"},
		{"allowedOrigins", "WS-006"},
		{"maxRequestBody", "LIM-001"},
		{"maxHeaderBytes", "LIM-001"},
		{"responseHeaderTimeout", "LIM-004"},
		{"maxStreamsPerTunnel", "LIM-001"},
		{"reservedLabels", "HM-006"},
	} {
		if !strings.Contains(keys, tc.key) {
			t.Errorf("schema has no %q key (%s)", tc.key, tc.req)
		}
	}
}

func TestSchemaCarriesTheRemainingConfigurableValues(t *testing.T) {
	// These are named configurable by normative requirements but have no key,
	// so the value is whatever the code chose.
	keys := schemaKeys()
	for _, tc := range []struct{ key, req, what string }{
		{"gracePeriod", "HM-015", "prefix grace period, default 60s"},
		{"randomFallback", "HM-011", "random prefix fallback, disabled by default"},
		{"localAccounts", "ID-020", "local username/password accounts, enabled by default"},
		{"maxResponseBody", "LIM-001", "response body size limit"},
		{"maxTunnelsPerIdentity", "LIM-001", "total tunnels per identity"},
		{"retention", "AUD-013", "audit retention, default 365 days"},
		{"drainTimeout", "SC-005", "graceful shutdown drain period"},
	} {
		if !strings.Contains(keys, tc.key) {
			t.Errorf("schema has no %q key: %s is not configurable (%s)", tc.key, tc.what, tc.req)
		}
	}
}

// --- normalizeDomain ---

func TestNormalizeDomain(t *testing.T) {
	for in, want := range map[string]string{
		"tunnel.example.com":      "tunnel.example.com",
		"TUNNEL.EXAMPLE.COM":      "tunnel.example.com",
		"tunnel.example.com.":     "tunnel.example.com",
		"tunnel.example.com:8080": "tunnel.example.com",
		"TUNNEL.Example.COM.:443": "tunnel.example.com",
		"":                        "",
		"[2001:db8::1]":           "[2001:db8::1]",
	} {
		if got := normalizeDomain(in); got != want {
			t.Errorf("normalizeDomain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsBroadPublic(t *testing.T) {
	for cidr, want := range map[string]bool{
		"0.0.0.0/0":      true,
		"::/0":           true,
		"8.0.0.0/8":      true,
		"2000::/16":      true,
		"10.0.0.0/8":     false,
		"192.168.0.0/16": false,
		"127.0.0.0/8":    false,
		"169.254.0.0/16": false,
		"203.0.113.0/24": false,
		"fd00::/8":       false,
		"garbage":        false,
	} {
		if got := isBroadPublic(cidr); got != want {
			t.Errorf("isBroadPublic(%q) = %v, want %v", cidr, got, want)
		}
	}
}

// schemaKeys renders every YAML key in the schema so tests can assert on the
// surface without hand-maintaining a list.
func schemaKeys() string {
	return strings.Join([]string{
		yamlTags(Config{}),
		yamlTags(ServerConfig{}),
		yamlTags(ProxyConfig{}),
		yamlTags(ControlConfig{}),
		yamlTags(LimitsConfig{}),
		yamlTags(TunnelsConfig{}),
		yamlTags(AuditConfig{}),
		yamlTags(DomainConfig{}),
		yamlTags(IdentityConfig{}),
		yamlTags(OIDCProviderConfig{}),
	}, " ")
}

// yamlTags returns the yaml key names declared on a struct.
func yamlTags(v any) string {
	rt := reflect.TypeOf(v)
	var keys []string
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("yaml")
		if tag == "" || tag == "-" {
			continue
		}
		keys = append(keys, strings.SplitN(tag, ",", 2)[0])
	}
	return strings.Join(keys, " ")
}

func TestAnUnknownKeyIsRefused(t *testing.T) {
	// A key the schema does not have was accepted and ignored. So was a
	// section whose name was a typo, which quietly reverted everything in it
	// to defaults -- the mechanism behind a whole class of "I set it and
	// nothing happened", invisible unless you test the behaviour.
	for _, tc := range []struct {
		name, yaml string
	}{
		{"a stray top-level key", "server:\n  listen: 127.0.0.1:1\nthisKeyDoesNotExist: 12345\n"},
		{"a misspelled section", "serverr:\n  listen: 127.0.0.1:1\n"},
		{"a key in the wrong section", "proxy:\n  gracePeriod: 20s\n"},
		{"a misspelled key", "server:\n  lissten: 127.0.0.1:1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := SetReadFile(func(string) ([]byte, error) { return []byte(tc.yaml), nil })
			defer restore()

			_, err := Load("config.yaml")
			if err == nil {
				t.Fatalf("Load accepted %q; the setting would silently do nothing", tc.yaml)
			}
		})
	}
}

func TestAValidConfigStillLoads(t *testing.T) {
	// The strictness must not turn a correct file into an error -- including
	// the sections whose keys really do live where they look like they might.
	body := "server:\n  listen: 127.0.0.1:18080\n" +
		"tunnels:\n  gracePeriod: 20s\n  randomFallback: true\n" +
		"proxy:\n  proxyProtocol: true\n" +
		"limits:\n  maxStreamsPerTunnel: 4\n"
	restore := SetReadFile(func(string) ([]byte, error) { return []byte(body), nil })
	defer restore()

	cfg, err := Load("config.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Tunnels.GracePeriod != 20*time.Second {
		t.Errorf("gracePeriod = %v, want 20s", cfg.Tunnels.GracePeriod)
	}
	if !cfg.Tunnels.RandomFallback {
		t.Error("randomFallback = false")
	}
	if !cfg.Proxy.ProxyProtocol {
		t.Error("proxyProtocol = false")
	}
}

func TestAnEmptyConfigFileIsAllDefaults(t *testing.T) {
	restore := SetReadFile(func(string) ([]byte, error) { return []byte(""), nil })
	defer restore()

	cfg, err := Load("config.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Tunnels.GracePeriod != DefaultGracePeriod {
		t.Errorf("gracePeriod = %v, want the default", cfg.Tunnels.GracePeriod)
	}
}

func TestATrustListThatTrustsNobodyIsRefused(t *testing.T) {
	// The check only asked whether the list was non-empty, so entries that are
	// not addresses satisfied it: the operator had configured trust, the
	// validator agreed, and nothing was trusted. A security setting that fails
	// in the direction that looks like it worked is the worst kind.
	for _, tc := range []struct {
		name    string
		entries []string
		wantErr bool
	}{
		{"a CIDR block", []string{"10.0.0.0/8"}, false},
		{"a bare address", []string{"192.0.2.1"}, false},
		{"an IPv6 CIDR", []string{"2001:db8::/32"}, false},
		{"not an address at all", []string{"not-a-cidr"}, true},
		{"an impossible address", []string{"999.999.999.999/99"}, true},
		{"one good and one bad", []string{"10.0.0.0/8", "nonsense"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			c.Proxy.ForwardedHeaders = true
			c.Proxy.TrustedProxies = tc.entries
			err := c.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("Validate accepted %v", tc.entries)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Validate refused %v: %v", tc.entries, err)
			}
		})
	}
}

func TestAListenAddressIsCheckedBeforeAnythingIsOpened(t *testing.T) {
	// It used to reach bind time: the database was opened and migrated and the
	// console enabled first, and the failure then arrived as an unspecified
	// error rather than as the configuration error it is.
	c := Default()
	c.Server.Listen = "not an address"
	if err := c.Validate(); err == nil {
		t.Fatal("Validate accepted a listen address with no port")
	}

	c = Default()
	c.Server.AdminListen = "127.0.0.1"
	if err := c.Validate(); err == nil {
		t.Fatal("Validate accepted an admin listen address with no port")
	}

	c = Default()
	c.Server.Listen = "127.0.0.1:18080"
	c.Server.AdminListen = ":9090"
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate refused a valid pair: %v", err)
	}
}
