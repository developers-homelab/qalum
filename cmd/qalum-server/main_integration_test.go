//go:build integration

package main

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func netListen() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

type runResult struct {
	stdout string
	stderr string
	code   int
	// stillRunning reports that the process was still up when the deadline
	// passed, i.e. it started rather than failing fast.
	stillRunning bool
}

// runServer re-executes this test binary with the trampoline env var set, so
// main() runs instrumented and its coverage is attributed to this package. A
// configuration that starts cleanly serves forever, so the process is killed
// at the deadline and reported as still running.
func runServer(t *testing.T, env ...string) runResult {
	t.Helper()
	return runServerIn(t, "", env...)
}

func runServerIn(t *testing.T, dir string, env ...string) runResult {
	t.Helper()
	return runServerFull(t, dir, nil, env)
}

// runServerArgs drives main() with an argv rather than an environment, which
// is how every documented invocation of the server actually looks.
func runServerArgs(t *testing.T, args ...string) runResult {
	t.Helper()
	return runServerFull(t, "", args, nil)
}

func runServerArgsIn(t *testing.T, dir string, args ...string) runResult {
	t.Helper()
	return runServerFull(t, dir, args, nil)
}

func runServerArgsEnv(t *testing.T, args []string, env ...string) runResult {
	t.Helper()
	return runServerFull(t, "", args, env)
}

func runServerFull(t *testing.T, dir string, args []string, env []string) runResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// A server that starts opens its database in server.dataDir, "." unless
	// the configuration says otherwise. Run in the package directory, every
	// such test left a qalum.db there, and the next run opened that one.
	if dir == "" {
		dir = t.TempDir()
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestMain")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), runMainEnv+"=1")
	if len(args) > 0 {
		cmd.Env = append(cmd.Env, runArgsEnv+"="+strings.Join(args, argsSep))
	}
	cmd.Env = append(cmd.Env, env...)

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	res := runResult{stdout: stdout.String(), stderr: stderr.String()}
	if err == nil {
		return res
	}
	if ctx.Err() != nil {
		res.stillRunning = true
		res.code = -1
		return res
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		res.code = ee.ExitCode()
		return res
	}
	t.Fatalf("run: %v", err)
	return res
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "qalum.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestUnparsableConfigExitsTwo(t *testing.T) {
	// CFG-003: a configuration the server cannot read is a startup failure,
	// not something to paper over with defaults.
	path := writeConfig(t, "server: [this is not a mapping")
	got := runServer(t, "QALUM_SERVER_CONFIG="+path)

	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "config load failed") {
		t.Fatalf("stderr = %q, want a config-load message", got.stderr)
	}
}

func TestInvalidConfigExitsTwoWithASpecificMessage(t *testing.T) {
	// CFG-003 names the rejections explicitly: a tunnel domain colliding with
	// the control host (HM-005) is one of them, and the message must say so
	// rather than reporting a generic failure.
	path := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
proxy:
  forwardedHeaders: false
control:
  host: control.example.com
domains:
  - id: collides
    host: control.example.com
`)
	got := runServer(t, "QALUM_SERVER_CONFIG="+path)

	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "invalid configuration") {
		t.Fatalf("stderr = %q, want an invalid-configuration message", got.stderr)
	}
	if !strings.Contains(got.stderr, "collides with control host") {
		t.Fatalf("stderr = %q, want the specific collision named (CFG-003)", got.stderr)
	}
}

func TestForwardedHeadersWithoutTrustedProxiesIsRejected(t *testing.T) {
	// CFG-003 / TP-003: forwardedHeaders:true with an empty trustedProxies is
	// a refusal, because the alternative is trusting attacker-supplied
	// addresses.
	path := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
proxy:
  forwardedHeaders: true
  trustedProxies: []
control:
  host: control.example.com
`)
	got := runServer(t, "QALUM_SERVER_CONFIG="+path)

	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "trustedProxies") {
		t.Fatalf("stderr = %q, want trustedProxies named", got.stderr)
	}
}

func TestMutuallyExclusiveTrustSettingsAreRejected(t *testing.T) {
	// CFG-003: trustedProxies combined with trustedHopCount.
	path := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
proxy:
  forwardedHeaders: true
  trustedProxies: ["10.0.0.0/8"]
  trustedHopCount: 1
control:
  host: control.example.com
`)
	got := runServer(t, "QALUM_SERVER_CONFIG="+path)

	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "mutually exclusive") {
		t.Fatalf("stderr = %q, want a mutual-exclusion message", got.stderr)
	}
}

func TestBroadTrustedRangeWarnsButStarts(t *testing.T) {
	// CFG-004 is a warning, not a refusal: the server still starts, but the
	// operator is told the trust boundary is defeated.
	path := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
proxy:
  forwardedHeaders: true
  trustedProxies: ["0.0.0.0/0"]
control:
  host: control.example.com
`)
	got := runServer(t, "QALUM_SERVER_CONFIG="+path)

	if got.code == 2 {
		t.Fatalf("a broad range was rejected outright; CFG-004 is a warning\nstderr: %s", got.stderr)
	}
	if !strings.Contains(got.stderr, "0.0.0.0/0") {
		t.Fatalf("stderr = %q, want the broad range named (CFG-004)", got.stderr)
	}
}

func TestListenerConflictExitsNonZero(t *testing.T) {
	// A port already in use must surface as a startup failure rather than a
	// server that appears up but serves nothing.
	ln := mustListen(t)
	defer ln.close()

	path := writeConfig(t, `
server:
  listen: "`+ln.addr+`"
  adminListen: "127.0.0.1:0"
proxy:
  forwardedHeaders: false
control:
  host: control.example.com
`)
	got := runServer(t, "QALUM_SERVER_CONFIG="+path)

	if got.code == 0 {
		t.Fatalf("exit code = 0 with the listen address already bound\nstderr: %s", got.stderr)
	}
}

// --- helpers ---

type heldListener struct {
	addr  string
	close func()
}

func mustListen(t *testing.T) heldListener {
	t.Helper()
	l, err := netListen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return heldListener{addr: l.Addr().String(), close: func() { _ = l.Close() }}
}

func TestBootstrapFailureExitsNonZero(t *testing.T) {
	// The audit and identity stores are opened during bootstrap. If that fails
	// the server must not continue: running without an audit store would mean
	// serving tunnels that leave no record (AUD-001).
	dir := t.TempDir()
	// dbPath is a fixed relative name; making it a directory makes the open fail.
	if err := os.Mkdir(filepath.Join(dir, "qalum.db"), 0o700); err != nil {
		t.Fatalf("seed: %v", err)
	}
	path := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
proxy:
  forwardedHeaders: false
control:
  host: control.example.com
`)
	got := runServerIn(t, dir, "QALUM_SERVER_CONFIG="+path)

	if got.stillRunning {
		t.Fatalf("server kept running after bootstrap failed; stderr: %s", got.stderr)
	}
	if got.code == 0 {
		t.Fatalf("exit code = 0 after bootstrap failed; stderr: %s", got.stderr)
	}
	// Operational logs go to stdout; only the pre-logger config errors use
	// stderr. Check both so the assertion does not depend on that split.
	if !strings.Contains(got.stdout+got.stderr, "bootstrap") {
		t.Fatalf("output = %q / %q, want the bootstrap failure named", got.stdout, got.stderr)
	}
}

func TestValidMinimalConfigStarts(t *testing.T) {
	// A configuration that satisfies CFG-003 must actually bring the server up
	// rather than exiting quietly.
	path := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
proxy:
  forwardedHeaders: false
control:
  host: control.example.com
domains:
  - id: default
    host: tunnel.example.com
    default: true
`)
	got := runServerIn(t, t.TempDir(), "QALUM_SERVER_CONFIG="+path)

	if !got.stillRunning {
		t.Fatalf("server exited with code %d on a valid configuration; stderr: %s", got.code, got.stderr)
	}
}

// --- -config flag (the documented invocation) ---

func TestConfigFlagIsHonoured(t *testing.T) {
	// Every documented invocation passes -config <path>. argv was not parsed
	// at all, so the flag was accepted and ignored and the server came up on
	// built-in defaults. The collision below is only detectable if the file
	// was actually read.
	path := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
control:
  host: control.example.com
domains:
  - id: collides
    host: control.example.com
`)
	got := runServerArgs(t, "-config", path)

	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2; -config was ignored\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "collides with control host") {
		t.Fatalf("stderr = %q, want the config's own collision reported", got.stderr)
	}
}

func TestConfigFlagBeatsTheEnvironment(t *testing.T) {
	// Both are supported; the explicit argument wins so a stale environment
	// variable cannot quietly override what the operator typed.
	envPath := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
control:
  host: env.example.com
domains:
  - id: default
    host: tunnel.example.com
    default: true
`)
	flagPath := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
control:
  host: control.example.com
domains:
  - id: collides
    host: control.example.com
`)
	got := runServerArgs(t, "-config", flagPath)
	got2 := runServerArgsEnv(t, []string{"-config", flagPath}, "QALUM_SERVER_CONFIG="+envPath)

	if got.code != 2 || got2.code != 2 {
		t.Fatalf("exit codes = %d / %d, want 2 for both; the flag must win\nstderr: %s / %s",
			got.code, got2.code, got.stderr, got2.stderr)
	}
}

func TestNamedConfigThatDoesNotExistIsAnError(t *testing.T) {
	// Falling back to defaults for a path the operator named is what made a
	// typo indistinguishable from a correct deployment.
	missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	got := runServerArgs(t, "-config", missing)

	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2 for a named-but-absent config\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "does-not-exist.yaml") {
		t.Fatalf("stderr = %q, want the missing path named", got.stderr)
	}
}

func TestUnknownFlagIsRejected(t *testing.T) {
	// An unrecognised argument must not start a server on defaults.
	got := runServerArgs(t, "-confgi", "/tmp/x.yaml")

	if got.stillRunning {
		t.Fatalf("server started despite an unknown flag; stderr: %s", got.stderr)
	}
	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
}

func TestStrayPositionalArgumentIsRejected(t *testing.T) {
	got := runServerArgs(t, "serve")

	if got.stillRunning {
		t.Fatalf("server started with a stray argument; stderr: %s", got.stderr)
	}
	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
}

func TestStartupNamesTheConfigurationItRead(t *testing.T) {
	// The silence was half the defect: with no line naming the file, an
	// ignored -config looks exactly like an honoured one.
	path := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
control:
  host: control.example.com
domains:
  - id: default
    host: tunnel.example.com
    default: true
`)
	got := runServerArgsIn(t, t.TempDir(), "-config", path)

	if !got.stillRunning {
		t.Fatalf("server exited with %d on a valid config; stderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stdout+got.stderr, "configuration loaded") {
		t.Fatalf("output = %q / %q, want the loaded configuration announced", got.stdout, got.stderr)
	}
}

// --- version ---

func TestVersionFlagPrintsTheVersionAndReadsNoConfiguration(t *testing.T) {
	// The image names a configuration file by default (QALUM_SERVER_CONFIG),
	// and `docker run <image> -version` has none mounted: the version must not
	// depend on one. Both spellings, since the flag package takes either.
	missing := "QALUM_SERVER_CONFIG=" + filepath.Join(t.TempDir(), "absent.yaml")
	for _, arg := range []string{"-version", "--version"} {
		got := runServerArgsEnv(t, []string{arg}, missing)

		if got.stillRunning || got.code != 0 {
			t.Fatalf("%s: exit code = %d (still running: %v), want 0\nstderr: %s", arg, got.code, got.stillRunning, got.stderr)
		}
		if want := "qalum-server " + version + "\n"; got.stdout != want {
			t.Fatalf("%s: stdout = %q, want %q", arg, got.stdout, want)
		}
		if got.stderr != "" {
			t.Fatalf("%s: stderr = %q, want nothing", arg, got.stderr)
		}
	}
}

func TestVersionFlagIsListedInUsage(t *testing.T) {
	got := runServerArgs(t, "-h")

	if !strings.Contains(got.stderr, "qalum-server -version") || !strings.Contains(got.stderr, "-version\n") {
		t.Fatalf("usage = %q, want -version in the synopsis and the flag list", got.stderr)
	}
}

func TestStartupLogNamesTheVersion(t *testing.T) {
	// A log attached to a bug report has to say which build wrote it.
	path := writeConfig(t, `
server:
  listen: "127.0.0.1:0"
  adminListen: "127.0.0.1:0"
control:
  host: control.example.com
domains:
  - id: default
    host: tunnel.example.com
    default: true
`)
	got := runServerArgsIn(t, t.TempDir(), "-config", path)

	if !got.stillRunning {
		t.Fatalf("server exited with %d on a valid config; stderr: %s", got.code, got.stderr)
	}
	first, _, _ := strings.Cut(got.stdout, "\n")
	if !strings.Contains(first, `msg="qalum-server starting"`) || !strings.Contains(first, "version="+version) {
		t.Fatalf("first log line = %q, want qalum-server starting with version=%s", first, version)
	}
}
