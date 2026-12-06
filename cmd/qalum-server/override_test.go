//go:build integration

package main

import (
	"strings"
	"testing"
)

// baseConfig is a configuration that starts cleanly, so a test can change one
// key and attribute the outcome to that key.
const baseConfig = `server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
control:
  host: control.example.com
domains:
  - id: default
    host: tunnel.example.com
    default: true
`

// CFG-005: an environment override reaches the running server, and the startup
// log names the key it changed.
func TestEnvironmentOverridesAFileKey(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgsEnv(t, []string{"-config", cfg},
		"QALUM__CONTROL__HOST=control.overridden.test")

	if !res.stillRunning {
		t.Fatalf("server did not start: code=%d stderr=%s", res.code, res.stderr)
	}
	out := res.stdout + res.stderr
	if !strings.Contains(out, "control.host set from environment") {
		t.Errorf("startup log did not report the override (CFG-014):\n%s", out)
	}
}

// CFG-005: the command line outranks the environment for the same key.
func TestCommandLineOutranksTheEnvironment(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgsEnv(t,
		[]string{"-config", cfg, "--control.host=control.from-cli.test"},
		"QALUM__CONTROL__HOST=control.from-env.test")

	if !res.stillRunning {
		t.Fatalf("server did not start: code=%d stderr=%s", res.code, res.stderr)
	}
	out := res.stdout + res.stderr
	if !strings.Contains(out, "control.host set from command line") {
		t.Errorf("want the command line to win:\n%s", out)
	}
	if strings.Contains(out, "control.host set from environment") {
		t.Errorf("the losing source should not be reported for the same key:\n%s", out)
	}
}

// CFG-013: validation runs on the merged result. forwardedHeaders arriving from
// the environment with no trustedProxies in the file is exactly the state
// CFG-003 rejects, and it can only be created by the merge.
func TestForwardedHeadersFromTheEnvironmentIsValidated(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgsEnv(t, []string{"-config", cfg},
		"QALUM__PROXY__FORWARDED_HEADERS=true")

	if res.stillRunning {
		t.Fatal("server started with forwardedHeaders and no trustedProxies (CFG-013)")
	}
	if res.code != 2 {
		t.Errorf("exit = %d, want 2", res.code)
	}
	if !strings.Contains(res.stderr, "trustedProxies") {
		t.Errorf("stderr should name the missing key:\n%s", res.stderr)
	}
}

// CFG-013 again, from the other side: supplying trustedProxies alongside it in
// the same merge satisfies the rule, so the server starts.
func TestForwardedHeadersWithTrustedProxiesFromTheEnvironmentStarts(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgsEnv(t, []string{"-config", cfg},
		"QALUM__PROXY__FORWARDED_HEADERS=true",
		"QALUM__PROXY__TRUSTED_PROXIES=172.21.0.0/16")

	if !res.stillRunning {
		t.Fatalf("server did not start: code=%d stderr=%s", res.code, res.stderr)
	}
}

// CFG-012: a misspelled key stops the server rather than being ignored. Being
// ignored is what produces a server that reports success and does something
// other than what the operator asked.
func TestMisspelledEnvironmentKeyFailsStartup(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgsEnv(t, []string{"-config", cfg},
		"QALUM__CONTROL__HSOT=control.typo.test")

	if res.stillRunning {
		t.Fatal("server started despite an unrecognised override (CFG-012)")
	}
	if res.code != 2 {
		t.Errorf("exit = %d, want 2", res.code)
	}
	if !strings.Contains(res.stderr, "QALUM__CONTROL__HSOT") {
		t.Errorf("stderr should name the offending variable:\n%s", res.stderr)
	}
}

// The same rule on the command line.
func TestMisspelledCommandLineKeyFailsStartup(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgs(t, "-config", cfg, "--server.lisen=127.0.0.1:0")

	if res.stillRunning {
		t.Fatal("server started despite an unrecognised override (CFG-012)")
	}
	if res.code != 2 {
		t.Errorf("exit = %d, want 2", res.code)
	}
	if !strings.Contains(res.stderr, "server.lisen") {
		t.Errorf("stderr should name the offending flag:\n%s", res.stderr)
	}
}

// CFG-012: variables outside the key namespace are not overrides. The config
// path variable in particular has to keep working, and the CLI's own
// QALUM_TOKEN is routinely present in the same environment.
func TestNonKeyVariablesAreNotTreatedAsOverrides(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgsEnv(t, []string{"-config", cfg},
		"QALUM_TOKEN=some-ci-token",
		"QALUM_LANG=zh-TW")

	if !res.stillRunning {
		t.Fatalf("server rejected unrelated QALUM_ variables: code=%d stderr=%s", res.code, res.stderr)
	}
}

// CFG-014: the provenance log must not carry values. clientSecret is the key
// an operator has most reason to move into the environment.
func TestOverrideValuesNeverReachTheLog(t *testing.T) {
	cfg := writeConfig(t, baseConfig+`identity:
  providers:
    - id: keycloak
      issuer: https://idp.example.com
      clientID: qalum
      redirectURL: https://control.example.com/v1/console/auth/oidc/callback
`)
	const secret = "s3cr3t-must-not-appear"
	res := runServerArgsEnv(t, []string{"-config", cfg},
		"QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET="+secret)

	out := res.stdout + res.stderr
	if strings.Contains(out, secret) {
		t.Fatalf("the secret reached the output (CFG-014):\n%s", out)
	}
	if !strings.Contains(out, "identity.providers.0.clientSecret set from environment") {
		t.Errorf("the key should still be reported:\n%s", out)
	}
}

// A configuration written for an older server still sets redirectURL. The
// server starts with it and says at start-up that the key is ignored.
func TestAnIgnoredRedirectURLStartsTheServerWithAWarning(t *testing.T) {
	cfg := writeConfig(t, baseConfig+`identity:
  providers:
    - id: keycloak
      issuer: https://idp.example.com
      clientID: qalum
      redirectURL: https://control.example.com/v1/console/auth/oidc/callback
`)
	res := runServerArgs(t, "-config", cfg)
	if !res.stillRunning {
		t.Fatalf("server refused a provider that still sets redirectURL: code=%d stderr=%s", res.code, res.stderr)
	}
	out := res.stdout + res.stderr
	if !strings.Contains(out, "sets redirectURL, which is ignored") || !strings.Contains(out, "keycloak") {
		t.Errorf("no start-up warning about the ignored redirectURL:\n%s", out)
	}
}

// CFG-009: the size grammar works through the real entry point, which is what
// the §15 example promises.
func TestSizeGrammarThroughTheEntryPoint(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgs(t, "-config", cfg, "--limits.maxRequestBody=64MiB")
	if !res.stillRunning {
		t.Fatalf("server did not start: code=%d stderr=%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stdout+res.stderr, "limits.maxRequestBody set from command line") {
		t.Errorf("override not reported:\n%s", res.stdout+res.stderr)
	}
}

// CFG-008: an override flag must not be mistaken for an operational flag, and
// an unknown operational flag must still be rejected.
func TestOverrideFlagsDoNotDisturbFlagParsing(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgs(t, "-config", cfg, "--control.host=ok.test", "-nonsense")
	if res.stillRunning {
		t.Fatal("an unknown operational flag should still fail")
	}
	if res.code != 2 {
		t.Errorf("exit = %d, want 2", res.code)
	}
}

// CFG-012: one underscore short of a real key is outside the namespace, so it
// changes nothing — but the server says so instead of starting in silence.
func TestSingleUnderscoreNameIsWarnedAbout(t *testing.T) {
	cfg := writeConfig(t, baseConfig)
	res := runServerArgsEnv(t, []string{"-config", cfg},
		"QALUM_CONTROL_HOST=control.wrong-spelling.test")

	if !res.stillRunning {
		t.Fatalf("a variable outside the namespace should not stop startup: %s", res.stderr)
	}
	out := res.stdout + res.stderr
	if !strings.Contains(out, "QALUM_CONTROL_HOST") || !strings.Contains(out, "QALUM__CONTROL__HOST") {
		t.Errorf("want the ignored name and the working one both reported:\n%s", out)
	}
}
