package commands

import (
	"encoding/json"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"runtime"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// connect_cmds_test.go covers the connect/ps/disconnect/doctor surface: the
// flags CD-009 documents, the state model CD-020 fixes, and doctor's static
// checks (CD-040..043).

// --- CD-009: --random / --no-random ---

func TestConnectAcceptsBothRandomFlags(t *testing.T) {
	// CD-009 documents a flag pair: --random accepts `<requested>-<random>`,
	// --no-random fails rather than accept a substitute. A user reading the
	// design and typing --no-random gets an unknown-flag error if only one
	// half exists.
	c := find(t, "connect")
	for _, name := range []string{"random", "no-random"} {
		if c.Flags().Lookup(name) == nil {
			t.Errorf("connect has no --%s flag (CD-009)", name)
		}
	}
}

func TestConnectHasTheDocumentedFlags(t *testing.T) {
	// §4 as amended for v0.2: connect <name> [-d] [--json]
	// [--random | --no-random]. Foreground is the default now, so the flag
	// that used to name it is gone and -d is what changes the mode.
	c := find(t, "connect")
	for _, name := range []string{"detach", "json"} {
		if c.Flags().Lookup(name) == nil {
			t.Errorf("connect has no --%s flag", name)
		}
	}
	if c.Flags().Lookup("foreground") != nil {
		t.Error("connect still carries --foreground; foreground is the default")
	}
}

func TestConnectRequiresAConnectionName(t *testing.T) {
	isolatedHome(t)
	_, err := runCmd(t, "connect")
	if err == nil {
		t.Fatal("connect succeeded with no name")
	}
	assertExitCode(t, err, exitcode.UsageConfigError)
}

func TestConnectRejectsAnUnknownConnection(t *testing.T) {
	isolatedHome(t)
	_, err := runCmd(t, "connect", "never-configured")
	if err == nil {
		t.Fatal("connect succeeded for an unconfigured connection")
	}
	if !strings.Contains(err.Error(), "never-configured") {
		t.Fatalf("error = %q, want the connection named", err)
	}
}

func TestConnectRejectsAConnectionWithNoServer(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	if err := st.AddConnection(config.ConnectionEntry{Name: "demo", App: "demo", ServicePort: 3000}); err != nil {
		t.Fatalf("AddConnection: %v", err)
	}
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}

	_, err := runCmd(t, "connect", "demo")
	if err == nil {
		t.Fatal("connect succeeded with no server configured")
	}
	if !strings.Contains(err.Error(), "server") {
		t.Fatalf("error = %q, want the missing server named", err)
	}
}

func TestConnectReportsAMissingCredential(t *testing.T) {
	// Without a token the command must say so and point at `login`, not fail
	// with a bare transport error (CD-040: per-operation diagnosis belongs to
	// the operation).
	isolatedHome(t)
	t.Setenv("QALUM_TOKEN", "")
	const serverName = "qalum-test-server-with-no-credential"

	st := config.DefaultState()
	_ = st.AddServer(config.ServerEntry{Name: serverName, Host: "control.example.com"})
	st.CurrentServer = serverName
	_ = st.AddConnection(config.ConnectionEntry{Name: "demo", App: "demo", ServicePort: 3000})
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}

	_, err := runCmd(t, "connect", "demo")
	if err == nil {
		t.Fatal("connect proceeded with no credential")
	}
	if !strings.Contains(err.Error(), "login") {
		t.Fatalf("error = %q, want the corrective command named", err)
	}
}

// --- ps (CD-020, §6.1) ---

func TestPsShowsRequestedAndPublicSeparately(t *testing.T) {
	// Invariant 7 / §6.1: separate REQUESTED and PUBLIC columns are required.
	// Collapsing them would hide that `demo` became `demo-2`.
	isolatedHome(t)
	out := captureStdout(t, func() {
		if _, err := runCmd(t, "ps"); err != nil {
			t.Fatalf("ps: %v", err)
		}
	})
	upper := strings.ToUpper(out)
	if !strings.Contains(upper, "REQUESTED") {
		t.Errorf("ps output = %q, want a REQUESTED column (§6.1)", out)
	}
	if !strings.Contains(upper, "PUBLIC") {
		t.Errorf("ps output = %q, want a PUBLIC column (§6.1)", out)
	}
}

func TestPsSupportsJSON(t *testing.T) {
	// CD-033: --json on a query command emits a single JSON document.
	c := find(t, "ps")
	if c.Flags().Lookup("json") == nil {
		t.Fatal("ps has no --json flag (CD-033)")
	}
}

func TestPsAgainstAStoppedDaemonDoesNotStartOne(t *testing.T) {
	// CD-015: `ps`, `logs`, and `daemon status` against a stopped daemon
	// report "not running" and exit 0. Starting a daemon to answer a read-only
	// query is surprising.
	isolatedHome(t)
	if _, err := runCmd(t, "ps"); err != nil {
		t.Fatalf("ps against a stopped daemon = %v, want a clean exit (CD-015)", err)
	}
}

// --- disconnect ---

func TestDisconnectSupportsAll(t *testing.T) {
	// §4: disconnect <name> | --all.
	c := find(t, "disconnect")
	if c.Flags().Lookup("all") == nil {
		t.Fatal("disconnect has no --all flag (§4)")
	}
}

func TestDisconnectRequiresANameOrAll(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "disconnect"); err == nil {
		t.Fatal("disconnect succeeded with neither a name nor --all")
	}
}

func TestDisconnectAllOnAnEmptyDaemon(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "disconnect", "--all"); err != nil {
		t.Fatalf("disconnect --all with nothing running: %v", err)
	}
}

// --- doctor (CD-040..043) ---

func TestDoctorSupportsJSON(t *testing.T) {
	// CD-043: doctor supports --json and exits non-zero when any check fails,
	// so it can serve as a CI pre-flight.
	c := find(t, "doctor")
	if c.Flags().Lookup("json") == nil {
		t.Fatal("doctor has no --json flag (CD-043)")
	}
}

func TestDoctorChecksTheRuntimeEnvironment(t *testing.T) {
	// CD-040: doctor answers "is this environment sound" — the config home,
	// the secret backend, and the daemon socket.
	isolatedHome(t)
	out := captureStdout(t, func() {
		_, _ = runCmd(t, "doctor", "--json")
	})
	for _, want := range []string{"config_home", "state_file"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output = %q, want a %q check (CD-040)", out, want)
		}
	}
}

func TestDoctorChecksTheDaemon(t *testing.T) {
	// CD-040 puts the daemon in scope: can it start, are the socket
	// permissions right, is a stale socket present. Without it `doctor` cannot
	// answer "is this environment sound" for the component that owns tunnels.
	if !doctorHasCheck(t, "daemon") {
		t.Fatal("doctor reports no daemon check (CD-040)")
	}
}

// doctorHasCheck reports whether doctor emits a check whose name contains sub.
func doctorHasCheck(t *testing.T, sub string) bool {
	t.Helper()
	isolatedHome(t)
	out := captureStdout(t, func() { _, _ = runCmd(t, "doctor", "--json") })
	var checks []struct {
		Check string `json:"check"`
	}
	if err := json.Unmarshal([]byte(out), &checks); err != nil {
		t.Fatalf("doctor output is not JSON: %v (%s)", err, out)
	}
	for _, c := range checks {
		if strings.Contains(strings.ToLower(c.Check), sub) {
			return true
		}
	}
	return false
}

func TestIndexOfHelper(t *testing.T) {
	for _, tc := range []struct {
		s, substr string
		want      int
	}{
		{"abcdef", "cd", 2},
		{"abcdef", "zz", -1},
		{"", "a", -1},
		{"abc", "abc", 0},
	} {
		if got := indexOf(tc.s, tc.substr); got != tc.want {
			t.Errorf("indexOf(%q,%q) = %d, want %d", tc.s, tc.substr, got, tc.want)
		}
	}
}

// --- doctor helpers ---

func TestDoctorSecretCheckNamesTheEnvironmentAPIKey(t *testing.T) {
	// A user whose token silently came from the environment cannot otherwise
	// tell why `login` appeared to have no effect.
	isolatedHome(t)
	t.Setenv("QALUM_TOKEN", "pth_k1_FROMENV")
	// AUTH-092: the environment credential names the server it belongs to.
	t.Setenv("QALUM_HOST", "control.example.com")

	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: "control.example.com"}); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	results := doctorSecretChecks(st)

	var sawServer bool
	for _, r := range results {
		if r.Check == "secret:work" {
			sawServer = true
			if r.Status != "ok" || !strings.Contains(r.Message, "QALUM_TOKEN") {
				t.Errorf("secret:work = %+v, want the API key in QALUM_TOKEN named", r)
			}
		}
		// The OS keyring is not a credential store any more; doctor has
		// nothing to say about it.
		if r.Check == "secret_backend" {
			t.Errorf("doctor still reports a secret backend: %+v", r)
		}
	}
	if !sawServer {
		t.Error("no per-server secret check was emitted")
	}
}

func TestDoctorSecretCheckReportsAMissingCredential(t *testing.T) {
	isolatedHome(t)
	t.Setenv("QALUM_TOKEN", "")

	st := config.DefaultState()
	_ = st.AddServer(config.ServerEntry{Name: "never-logged-in-xyz", Host: "control.example.com"})
	for _, r := range doctorSecretChecks(st) {
		if r.Check == "secret:never-logged-in-xyz" {
			if r.Status != "warn" || !strings.Contains(r.Message, "login") {
				t.Fatalf("check = %+v, want a warning naming the corrective command", r)
			}
			return
		}
	}
	t.Fatal("no check for a server with no stored credential")
}

func TestDoctorSecretChecksToleratesNoState(t *testing.T) {
	// No configuration means no server to name a credential for, and nothing
	// else to report: the keyring check that used to answer here is gone.
	isolatedHome(t)
	if got := doctorSecretChecks(nil); len(got) != 0 {
		t.Fatalf("doctorSecretChecks(nil) = %+v, want nothing", got)
	}
}

func TestDoctorDaemonCheckReportsANonRunningDaemon(t *testing.T) {
	// Not running is not a fault: it starts on the next connect.
	if runtime.GOOS == "windows" {
		t.Skip("the Windows daemon path is a named pipe with a fixed name")
	}
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	got := doctorDaemonCheck()
	if got.Status != "ok" {
		t.Fatalf("check = %+v, want ok for a daemon that simply is not running", got)
	}
}

func TestDoctorProtocolCheckSkipsAnUnconfiguredPort(t *testing.T) {
	if _, ok := doctorProtocolCheck("connection:demo", config.ConnectionEntry{Name: "demo"}); ok {
		t.Fatal("a connection with no port produced a protocol check")
	}
}

// TestAnExportedCredentialWinsOverTheStoredKey pins a defect the acceptance
// run found: `connect` preferred the stored device key even after it had been
// revoked, and never fell back to QALUM_TOKEN. A machine whose key had been
// revoked could not connect at all, however good the API key was.
//
// AUTH-095 already makes the environment override stored state; this is the
// same rule applied to the credential rather than to the server choice.
func TestAnExportedCredentialWinsOverTheStoredKey(t *testing.T) {
	isolatedHome(t)
	t.Setenv("QALUM_HOST", "https://work.example.com")
	t.Setenv("QALUM_TOKEN", "pthk_"+strings.Repeat("a", 43))

	st := storedKeyAndServer(t)

	cred, err := resolveCredential(st, "work")
	if err != nil {
		t.Fatalf("resolveCredential: %v", err)
	}
	if cred.DeviceKeyID != "" {
		t.Errorf("the stored key won over the exported credential: %+v", cred)
	}
	if cred.Token == "" {
		t.Error("the exported credential was not used")
	}
}

// With nothing exported, the device key wins: its secret never crosses the
// wire, which makes it the better of the two.
func TestTheStoredKeyWinsWhenNothingIsExported(t *testing.T) {
	isolatedHome(t)
	t.Setenv("QALUM_HOST", "")
	t.Setenv("QALUM_TOKEN", "")

	st := storedKeyAndServer(t)

	cred, err := resolveCredential(st, "work")
	if err != nil {
		t.Fatalf("resolveCredential: %v", err)
	}
	if cred.DeviceKeyID != "stored-key" {
		t.Errorf("the stored key was not used: %+v", cred)
	}
	if cred.Token != "" {
		t.Error("a token was carried alongside the device key; only one is presented")
	}
}

// And with neither, the refusal names both ways to fix it.
func TestNoCredentialAtAllSaysBothWaysToFixIt(t *testing.T) {
	isolatedHome(t)
	t.Setenv("QALUM_HOST", "")
	t.Setenv("QALUM_TOKEN", "")

	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: "https://work.example.com"}); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	if _, err := resolveCredential(st, "work"); err == nil {
		t.Fatal("a connect with no credential at all reported success")
	} else {
		for _, want := range []string{"qalum login", "QALUM_HOST", "QALUM_TOKEN"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal does not mention %q: %v", want, err)
			}
		}
	}
}

// storedKeyAndServer writes an approved device key for a configured server.
func storedKeyAndServer(t *testing.T) *config.State {
	t.Helper()
	keys := devicekey.NewStore(deviceKeyDir())
	key, err := keys.Generate("work")
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	key.KeyID = "stored-key"
	if err := keys.Save(key); err != nil {
		t.Fatalf("Save: %v", err)
	}
	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: "https://work.example.com"}); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return st
}
