package config

import (
	"strings"
	"testing"
	"time"
)

// mustApply merges overrides and fails the test on error.
func mustApply(t *testing.T, cfg *Config, ovs ...Override) []Applied {
	t.Helper()
	applied, err := Apply(cfg, ovs)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return applied
}

func env(name, value string) Override {
	return FromEnv([]string{name + "=" + value})[0]
}

func cli(arg string) Override {
	ovs, _ := FromArgs([]string{arg})
	if len(ovs) == 0 {
		panic("not an override: " + arg)
	}
	return ovs[0]
}

// CFG-007: the environment name for a key path is mechanically derived. The
// table is the specification's, so a change to the rule fails here rather than
// silently making documented names wrong.
func TestEnvNamesMatchTheSpecTable(t *testing.T) {
	for path, want := range map[string]string{
		"server.listen":                     "QALUM__SERVER__LISTEN",
		"server.adminListen":                "QALUM__SERVER__ADMIN_LISTEN",
		"limits.maxRequestBody":             "QALUM__LIMITS__MAX_REQUEST_BODY",
		"proxy.trustedProxies":              "QALUM__PROXY__TRUSTED_PROXIES",
		"domains.0.host":                    "QALUM__DOMAINS__0__HOST",
		"identity.providers.0.redirectURL":  "QALUM__IDENTITY__PROVIDERS__0__REDIRECT_URL",
		"identity.providers.0.clientSecret": "QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET",
		"identity.providers.0.clientID":     "QALUM__IDENTITY__PROVIDERS__0__CLIENT_ID",
	} {
		if got := EnvName(path); got != want {
			t.Errorf("EnvName(%q) = %q, want %q", path, got, want)
		}
	}
}

// CFG-005: precedence is command line over environment over file, and it is
// applied per key rather than per source.
func TestCommandLineBeatsEnvironmentBeatsFile(t *testing.T) {
	cfg := Default()
	cfg.Server.Listen = "from-file:1"
	cfg.Server.AdminListen = "from-file:2"

	mustApply(t, cfg,
		env("QALUM__SERVER__LISTEN", "from-env:1"),
		env("QALUM__SERVER__ADMIN_LISTEN", "from-env:2"),
		cli("--server.listen=from-cli:1"),
	)

	if cfg.Server.Listen != "from-cli:1" {
		t.Errorf("listen = %q, want the command line to win", cfg.Server.Listen)
	}
	if cfg.Server.AdminListen != "from-env:2" {
		t.Errorf("adminListen = %q, want the environment to win where the command line is silent", cfg.Server.AdminListen)
	}
}

// CFG-005: overriding one key must not disturb its siblings. A whole-section
// merge would drop them, which is the failure the per-key rule exists for.
func TestOverridingOneKeyLeavesItsSiblingsAlone(t *testing.T) {
	cfg := Default()
	cfg.Control.Host = "control.example.com"
	cfg.Control.PongTimeout = 7 * time.Second

	mustApply(t, cfg, env("QALUM__CONTROL__HOST", "control.other.test"))

	if cfg.Control.PongTimeout != 7*time.Second {
		t.Errorf("pongTimeout = %v, want the file value to survive a sibling override", cfg.Control.PongTimeout)
	}
}

// CFG-009: one value grammar across sources.
func TestValueGrammar(t *testing.T) {
	cfg := Default()
	mustApply(t, cfg,
		env("QALUM__CONTROL__KEEPALIVE_INTERVAL", "90s"),
		env("QALUM__LIMITS__MAX_REQUEST_BODY", "64MiB"),
		env("QALUM__LIMITS__MAX_HEADER_BYTES", "8192"),
		env("QALUM__LIMITS__MAX_STREAMS_PER_TUNNEL", "42"),
		env("QALUM__PROXY__FORWARDED_HEADERS", "true"),
		env("QALUM__PROXY__TRUSTED_PROXIES", "10.0.0.0/8, 172.21.0.0/16"),
	)

	if cfg.Control.KeepaliveInterval != 90*time.Second {
		t.Errorf("keepaliveInterval = %v, want 90s", cfg.Control.KeepaliveInterval)
	}
	if cfg.Limits.MaxRequestBody != 64<<20 {
		t.Errorf("maxRequestBody = %d, want 64MiB", cfg.Limits.MaxRequestBody)
	}
	if cfg.Limits.MaxHeaderBytes != 8192 {
		t.Errorf("maxHeaderBytes = %d, want 8192", cfg.Limits.MaxHeaderBytes)
	}
	if cfg.Limits.MaxStreamsPerTunnel != 42 {
		t.Errorf("maxStreamsPerTunnel = %d, want 42", cfg.Limits.MaxStreamsPerTunnel)
	}
	if !cfg.Proxy.ForwardedHeaders {
		t.Error("forwardedHeaders did not take")
	}
	want := []string{"10.0.0.0/8", "172.21.0.0/16"}
	if len(cfg.Proxy.TrustedProxies) != 2 || cfg.Proxy.TrustedProxies[0] != want[0] || cfg.Proxy.TrustedProxies[1] != want[1] {
		t.Errorf("trustedProxies = %v, want %v with surrounding space trimmed", cfg.Proxy.TrustedProxies, want)
	}
}

// CFG-009: a list override replaces rather than appends. Appending would leave
// an operator unable to remove an entry the file set.
func TestListOverrideReplacesRatherThanAppends(t *testing.T) {
	cfg := Default()
	cfg.Proxy.TrustedProxies = []string{"192.168.0.0/16", "10.0.0.0/8"}

	mustApply(t, cfg, env("QALUM__PROXY__TRUSTED_PROXIES", "172.21.0.0/16"))

	if len(cfg.Proxy.TrustedProxies) != 1 || cfg.Proxy.TrustedProxies[0] != "172.21.0.0/16" {
		t.Errorf("trustedProxies = %v, want the file list replaced", cfg.Proxy.TrustedProxies)
	}
}

// Pointer-valued keys distinguish "unset" from "set to the zero value"; an
// override has to allocate rather than skip.
func TestPointerValuedKeysAreAllocated(t *testing.T) {
	cfg := Default()
	if cfg.Identity.LocalAccounts != nil {
		t.Fatal("precondition: localAccounts should start unset")
	}

	mustApply(t, cfg,
		env("QALUM__IDENTITY__LOCAL_ACCOUNTS", "false"),
		env("QALUM__PROXY__TRUSTED_HOP_COUNT", "2"),
	)

	if cfg.Identity.LocalAccounts == nil || *cfg.Identity.LocalAccounts {
		t.Errorf("localAccounts = %v, want an allocated false", cfg.Identity.LocalAccounts)
	}
	if cfg.Proxy.TrustedHopCount == nil || *cfg.Proxy.TrustedHopCount != 2 {
		t.Errorf("trustedHopCount = %v, want an allocated 2", cfg.Proxy.TrustedHopCount)
	}
}

// CFG-010: an index at or beyond the current length appends.
func TestArrayIndexBeyondTheEndAppends(t *testing.T) {
	cfg := Default()
	cfg.Domains = []DomainConfig{{ID: "default", Host: "tunnel.example.com", Default: true}}

	mustApply(t, cfg,
		env("QALUM__DOMAINS__0__HOST", "tunnel.changed.test"),
		env("QALUM__DOMAINS__1__ID", "second"),
		env("QALUM__DOMAINS__1__HOST", "dev.example.com"),
	)

	if len(cfg.Domains) != 2 {
		t.Fatalf("len(domains) = %d, want the array grown to 2", len(cfg.Domains))
	}
	if cfg.Domains[0].Host != "tunnel.changed.test" {
		t.Errorf("domains[0].host = %q", cfg.Domains[0].Host)
	}
	if !cfg.Domains[0].Default {
		t.Error("domains[0].default was lost; growing the array must copy what was there")
	}
	if cfg.Domains[1].ID != "second" || cfg.Domains[1].Host != "dev.example.com" {
		t.Errorf("domains[1] = %+v", cfg.Domains[1])
	}
}

// CFG-011: map keys are operator-chosen text the CFG-007 transformation cannot
// round-trip, so they are file-only and an override must say so.
func TestMapValuedKeysAreRejectedWithTheReason(t *testing.T) {
	cfg := Default()
	_, err := Apply(cfg, []Override{env("QALUM__IDENTITY__ALLOWED_CLAIMS__DOMAIN", "example.com")})
	if err == nil {
		t.Fatal("want an error for a map-valued key")
	}
	if !strings.Contains(err.Error(), "CFG-011") {
		t.Errorf("error = %v, want it to cite the rule", err)
	}
}

// CFG-012: an unrecognised key fails startup rather than being ignored. A
// silent no-op is the failure the whole section exists to prevent.
func TestUnknownKeyIsRejectedAndSuggestsTheRealOne(t *testing.T) {
	cfg := Default()
	_, err := Apply(cfg, []Override{env("QALUM__SERVER__LISTNE", "0.0.0.0:1")})
	if err == nil {
		t.Fatal("want an error for a misspelled key")
	}
	if !strings.Contains(err.Error(), "QALUM__SERVER__LISTNE") {
		t.Errorf("error = %v, want the offending name", err)
	}

	_, err = Apply(cfg, []Override{env("QALUM__SERVER__ADMINLISTEN", "0.0.0.0:1")})
	if err == nil {
		t.Fatal("want an error for a wrong separator")
	}
	if !strings.Contains(err.Error(), "QALUM__SERVER__ADMIN_LISTEN") {
		t.Errorf("error = %v, want the correct name suggested", err)
	}
}

// The suggestion is worth most for an outright typo, so a transposition has to
// be within range — and an unrelated name must NOT be offered a suggestion, or
// the hint becomes noise that sends operators the wrong way.
func TestSuggestionsCoverTyposButNotUnrelatedNames(t *testing.T) {
	cfg := Default()
	for name, want := range map[string]string{
		"QALUM__CONTROL__HSOT":            "control.host",          // transposed
		"QALUM__SERVER__LISTNE":           "server.listen",         // transposed
		"QALUM__SERVER__ADMINLISTEN":      "server.adminListen",    // wrong separator
		"QALUM__SERVER__DATADIR":          "server.dataDir",        // wrong separator
		"QALUM__LIMITS__MAX_REQEUST_BODY": "limits.maxRequestBody", // transposed mid-word
	} {
		_, err := Apply(cfg, []Override{env(name, "x")})
		if err == nil {
			t.Errorf("%s: want an error", name)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want it to suggest %q", name, err, want)
		}
	}

	_, err := Apply(cfg, []Override{env("QALUM__TOTALLY__UNRELATED", "x")})
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), "did you mean") {
		t.Errorf("error = %v, want no suggestion for an unrelated name", err)
	}
}

// CFG-012: only the Server's own namespace counts. The config-path variable and
// the CLI's own variables must not be mistaken for key overrides.
func TestOnlyNamespacedVariablesWithASeparatorAreOverrides(t *testing.T) {
	got := FromEnv([]string{
		"QALUM_SERVER_CONFIG=/etc/qalum/config.yaml",
		"QALUM_TOKEN=secret",
		"QALUM_LANG=zh-TW",
		"PATH=/usr/bin",
		"QALUM__SERVER__LISTEN=0.0.0.0:18080",
	})
	if len(got) != 1 || got[0].Name != "QALUM__SERVER__LISTEN" {
		t.Fatalf("FromEnv picked up %+v, want only the separator-bearing name", got)
	}
}

// CFG-012: the prefix carries the separator, so the namespace is disjoint by
// prefix alone. A name one underscore short of a real key is outside it, and
// has to be reported rather than ignored — being ignored in silence is what
// the separator-in-the-prefix rule exists to prevent.
func TestNearMissNamesOutsideTheNamespaceAreReported(t *testing.T) {
	environ := []string{
		"QALUM_SERVER_LISTEN=0.0.0.0:1",
		"QALUM_CONTROL_HOST=x",
		"QALUM_SERVER_CONFIG=/etc/qalum/config.yaml",
		"QALUM_TOKEN=ci-token",
		"QALUM_LANG=zh-TW",
		"QALUM_TEST_RUN_MAIN=1",
		"PATH=/usr/bin",
	}
	if got := FromEnv(environ); len(got) != 0 {
		t.Fatalf("FromEnv = %+v, want none: nothing here is in the namespace", got)
	}

	warns := strings.Join(SuspectEnvNames(environ), "\n")
	for _, want := range []string{
		"QALUM_SERVER_LISTEN", "QALUM__SERVER__LISTEN", "server.listen",
		"QALUM_CONTROL_HOST", "QALUM__CONTROL__HOST",
	} {
		if !strings.Contains(warns, want) {
			t.Errorf("warnings = %q, want %q named", warns, want)
		}
	}
	// The documented non-key variables share this environment routinely and
	// must not be flagged.
	for _, quiet := range []string{"QALUM_SERVER_CONFIG", "QALUM_TOKEN", "QALUM_LANG", "QALUM_TEST_RUN_MAIN"} {
		if strings.Contains(warns, quiet) {
			t.Errorf("warnings = %q, should not flag %q", warns, quiet)
		}
	}
}

// A name already inside the namespace is handled by Apply, which fails on it;
// it must not also be reported as a near miss.
func TestNamespacedNamesAreNotReportedAsNearMisses(t *testing.T) {
	if got := SuspectEnvNames([]string{"QALUM__SERVER__LISTEN=0.0.0.0:1"}); len(got) != 0 {
		t.Errorf("SuspectEnvNames = %v, want none for a name in the namespace", got)
	}
}

// CFG-008: the dot is what separates the two namespaces, so operational flags
// pass through untouched.
func TestArgsSplitConfigOverridesFromOperationalFlags(t *testing.T) {
	ovs, rest := FromArgs([]string{
		"-config", "/etc/qalum/config.yaml",
		"--server.listen=0.0.0.0:18080",
		"--domains.0.host=tunnel.example.com",
		"-v",
	})
	if len(ovs) != 2 {
		t.Fatalf("overrides = %+v, want 2", ovs)
	}
	wantRest := []string{"-config", "/etc/qalum/config.yaml", "-v"}
	if strings.Join(rest, " ") != strings.Join(wantRest, " ") {
		t.Errorf("rest = %v, want %v", rest, wantRest)
	}
}

// A flag without "=" is not an override; it stays with the operational flags
// so the flag set reports it, rather than being silently swallowed here.
func TestValuelessDottedFlagIsNotTreatedAsAnOverride(t *testing.T) {
	ovs, rest := FromArgs([]string{"--server.listen", "0.0.0.0:1"})
	if len(ovs) != 0 {
		t.Fatalf("overrides = %+v, want none without '='", ovs)
	}
	if len(rest) != 2 {
		t.Errorf("rest = %v, want the argument left for the flag set", rest)
	}
}

// CFG-014: provenance names the key and the source and withholds the value.
func TestProvenanceLogNamesKeysAndSourcesButNotValues(t *testing.T) {
	cfg := Default()
	cfg.Identity.Providers = []OIDCProviderConfig{{ID: "keycloak"}}
	applied := mustApply(t, cfg,
		env("QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET", "hunter2-do-not-log"),
		cli("--server.listen=0.0.0.0:18080"),
	)
	r := &Resolved{Config: cfg, Applied: applied}

	joined := strings.Join(r.ProvenanceLog(), "\n")
	if !strings.Contains(joined, "identity.providers.0.clientSecret") {
		t.Errorf("log = %q, want the key path", joined)
	}
	if !strings.Contains(joined, "environment") || !strings.Contains(joined, "command line") {
		t.Errorf("log = %q, want both sources named", joined)
	}
	if strings.Contains(joined, "hunter2") {
		t.Fatalf("log leaked a secret value: %q", joined)
	}
}

// A key set by two sources is reported once, for the source that won — that is
// the question an operator reading the log is asking.
func TestProvenanceReportsTheWinningSourceOnce(t *testing.T) {
	cfg := Default()
	applied := mustApply(t, cfg,
		env("QALUM__SERVER__LISTEN", "from-env:1"),
		cli("--server.listen=from-cli:1"),
	)
	lines := (&Resolved{Config: cfg, Applied: applied}).ProvenanceLog()
	if len(lines) != 1 {
		t.Fatalf("lines = %v, want one line for one key", lines)
	}
	if !strings.Contains(lines[0], "command line") {
		t.Errorf("line = %q, want the winning source", lines[0])
	}
}

// A section is not a value; naming one has to be an error rather than a
// silently ignored assignment.
func TestNamingASectionIsAnError(t *testing.T) {
	cfg := Default()
	if _, err := Apply(cfg, []Override{env("QALUM__SERVER__", "x")}); err == nil {
		t.Fatal("want an error when no key is named")
	}
	// A list of objects has no single value either; it has to be indexed.
	if _, err := Apply(cfg, []Override{cli("--identity.providers=x")}); err == nil {
		t.Fatal("want an error for a list of objects addressed as a value")
	}
}

// Without a dot there is no key path, so the argument belongs to the flag set
// and must not be silently consumed here (CFG-008).
func TestASectionNameWithoutADotIsNotAnOverride(t *testing.T) {
	ovs, rest := FromArgs([]string{"--server=x"})
	if len(ovs) != 0 {
		t.Fatalf("overrides = %+v, want none: no dot means no key path", ovs)
	}
	if len(rest) != 1 {
		t.Errorf("rest = %v, want the argument left for the flag set", rest)
	}
}

// CFG-009: the size grammar the specification's own §15 example uses.
func TestByteSizeGrammar(t *testing.T) {
	for in, want := range map[string]ByteSize{
		"0":        0,
		"1024":     1024,
		"64KiB":    64 << 10,
		"32MiB":    32 << 20,
		"1GiB":     1 << 30,
		"512B":     512,
		" 8MiB   ": 8 << 20,
	} {
		got, err := ParseByteSize(in)
		if err != nil {
			t.Errorf("ParseByteSize(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseByteSize(%q) = %d, want %d", in, got, want)
		}
	}
	for _, bad := range []string{"", "32MB", "MiB", "-1", "1.5MiB", "32 mib"} {
		if _, err := ParseByteSize(bad); err == nil {
			t.Errorf("ParseByteSize(%q) succeeded, want an error", bad)
		}
	}
}

// The specification's §15 example writes maxRequestBody: 32MiB. Before the
// ByteSize type that example did not load.
func TestFileAcceptsTheSizeGrammarFromTheSpecExample(t *testing.T) {
	cfg := Default()
	src := "limits:\n  maxRequestBody: 32MiB\n  maxHeaderBytes: 64KiB\n"
	if err := parseYAML([]byte(src), cfg); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.Limits.MaxRequestBody != 32<<20 {
		t.Errorf("maxRequestBody = %d, want 32MiB", cfg.Limits.MaxRequestBody)
	}
	if cfg.Limits.MaxHeaderBytes != 64<<10 {
		t.Errorf("maxHeaderBytes = %d, want 64KiB", cfg.Limits.MaxHeaderBytes)
	}
}

// Keys() is what the usage output and the documentation tables are generated
// from, so it has to cover the schema rather than a subset of it.
func TestKeysCoversEverySection(t *testing.T) {
	keys := Keys()
	index := map[string]bool{}
	for _, k := range keys {
		index[k] = true
	}
	for _, want := range []string{
		"server.listen", "server.adminListen", "server.dataDir", "server.drainTimeout",
		"proxy.forwardedHeaders", "proxy.trustedProxies", "proxy.trustedHopCount", "proxy.proxyProtocol",
		"control.host", "control.keepaliveInterval", "control.pongTimeout", "control.allowedOrigins",
		"limits.maxRequestBody", "limits.maxResponseBody", "limits.maxHeaderBytes",
		"limits.responseHeaderTimeout", "limits.maxStreamsPerTunnel", "limits.maxTunnelsPerIdentity",
		"domains.<n>.id", "domains.<n>.host", "domains.<n>.default", "domains.<n>.reservedLabels",
		"identity.autoProvision", "identity.localAccounts",
		"identity.providers.<n>.issuer", "identity.providers.<n>.clientSecret",
		"tunnels.gracePeriod", "tunnels.randomFallback", "audit.retention",
	} {
		if !index[want] {
			t.Errorf("Keys() is missing %q", want)
		}
	}
	// CFG-011: map-valued keys are not settable, so they must not be listed
	// as if they were.
	for _, k := range keys {
		if strings.Contains(k, "allowedClaims") || strings.Contains(k, "labels") || strings.Contains(k, "integrations") {
			t.Errorf("Keys() lists the map-valued key %q, which CFG-011 makes file-only", k)
		}
	}
}

// An OIDC group is often a directory DN with commas in it, so the two group
// lists take one item per line -- from an override, in the flat value and in
// the schema's kinds. Every other list stays comma-separated.
func TestTheOIDCGroupListsTakeOneItemPerLine(t *testing.T) {
	cfg := Default()
	mustApply(t, cfg,
		env("QALUM__IDENTITY__PROVIDERS__0__ALLOWED_GROUPS", "CN=staff,OU=Groups,DC=corp\nops team"),
		env("QALUM__IDENTITY__PROVIDERS__0__ADMIN_GROUPS", "CN=admins,OU=Groups,DC=corp"),
		env("QALUM__IDENTITY__PROVIDERS__0__SCOPES", "openid,groups"),
	)
	p := cfg.Identity.Providers[0]
	if got := strings.Join(p.AllowedGroups, "|"); got != "CN=staff,OU=Groups,DC=corp|ops team" {
		t.Errorf("allowedGroups = %q", got)
	}
	if got := strings.Join(p.AdminGroups, "|"); got != "CN=admins,OU=Groups,DC=corp" {
		t.Errorf("adminGroups = %q", got)
	}
	if got := strings.Join(p.Scopes, "|"); got != "openid|groups" {
		t.Errorf("scopes = %q, want the comma to separate them still", got)
	}

	flat := Flatten(cfg)
	if got := flat["identity.providers.0.allowedGroups"]; got != "CN=staff,OU=Groups,DC=corp\nops team" {
		t.Errorf("flat allowedGroups = %q", got)
	}
	if got := flat["identity.providers.0.scopes"]; got != "openid,groups" {
		t.Errorf("flat scopes = %q", got)
	}
	kinds := KeyKinds()
	for key, want := range map[string]string{
		"identity.providers.<n>.allowedGroups": "lines",
		"identity.providers.<n>.adminGroups":   "lines",
		"identity.providers.<n>.scopes":        "list",
		"proxy.trustedProxies":                 "list",
	} {
		if kinds[key] != want {
			t.Errorf("kind of %s = %q, want %q", key, kinds[key], want)
		}
	}
}
