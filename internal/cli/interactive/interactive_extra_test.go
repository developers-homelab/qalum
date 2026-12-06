package interactive

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

// interactive_extra_test.go covers CD-030..032: how interactivity is resolved,
// and the rule that the absence of a confirmation channel is not consent.

func boolPtr(b bool) *bool { return &b }

// --- CD-030: resolution order ---

func TestFlagWinsOverEverything(t *testing.T) {
	t.Setenv("QALUM_NO_INTERACTIVE", "1")
	st := &config.State{Interactive: boolPtr(false)}

	if got := FromFlagEnvConfigTTY("true", st, false); got != ModeEnabled {
		t.Fatalf("mode = %v, want enabled; --interactive must win", got)
	}
	if got := FromFlagEnvConfigTTY("false", nil, true); got != ModeDisabled {
		t.Fatalf("mode = %v, want disabled; --no-interactive must win", got)
	}
}

func TestEnvironmentBeatsConfigAndTTY(t *testing.T) {
	t.Setenv("QALUM_NO_INTERACTIVE", "1")
	st := &config.State{Interactive: boolPtr(true)}
	if got := FromFlagEnvConfigTTY("", st, true); got != ModeDisabled {
		t.Fatalf("mode = %v, want disabled", got)
	}
}

func TestEnvironmentAcceptsTrueAsWellAsOne(t *testing.T) {
	for _, v := range []string{"1", "true"} {
		t.Setenv("QALUM_NO_INTERACTIVE", v)
		if got := FromFlagEnvConfigTTY("", nil, true); got != ModeDisabled {
			t.Errorf("QALUM_NO_INTERACTIVE=%q gave %v, want disabled", v, got)
		}
	}
}

func TestUnsetEnvironmentDoesNotDisable(t *testing.T) {
	for _, v := range []string{"", "0", "false", "no"} {
		t.Setenv("QALUM_NO_INTERACTIVE", v)
		if got := FromFlagEnvConfigTTY("", nil, true); got != ModeEnabled {
			t.Errorf("QALUM_NO_INTERACTIVE=%q gave %v, want enabled", v, got)
		}
	}
}

func TestConfigBeatsTTY(t *testing.T) {
	t.Setenv("QALUM_NO_INTERACTIVE", "")
	st := &config.State{Interactive: boolPtr(false)}
	if got := FromFlagEnvConfigTTY("", st, true); got != ModeDisabled {
		t.Fatalf("mode = %v, want disabled", got)
	}
}

func TestConfigTrueDoesNotOverrideANonTTY(t *testing.T) {
	// The TTY check is the last gate: a config saying "interactive" cannot
	// conjure a terminal that is not there.
	t.Setenv("QALUM_NO_INTERACTIVE", "")
	st := &config.State{Interactive: boolPtr(true)}
	if got := FromFlagEnvConfigTTY("", st, false); got != ModeDisabled {
		t.Fatalf("mode = %v, want disabled with no TTY", got)
	}
}

func TestNonTTYDisablesAutomatically(t *testing.T) {
	// CD-030: CI, pipes, and cron are covered without the script author
	// knowing the option exists.
	t.Setenv("QALUM_NO_INTERACTIVE", "")
	if got := FromFlagEnvConfigTTY("", nil, false); got != ModeDisabled {
		t.Fatalf("mode = %v, want disabled off a TTY", got)
	}
}

func TestTTYWithNoOtherSignalIsInteractive(t *testing.T) {
	t.Setenv("QALUM_NO_INTERACTIVE", "")
	if got := FromFlagEnvConfigTTY("", nil, true); got != ModeEnabled {
		t.Fatalf("mode = %v, want enabled", got)
	}
}

func TestNilStateIsHandled(t *testing.T) {
	t.Setenv("QALUM_NO_INTERACTIVE", "")
	if got := FromFlagEnvConfigTTY("", nil, true); got != ModeEnabled {
		t.Fatalf("mode = %v, want enabled", got)
	}
	if got := FromFlagEnvConfigTTY("", &config.State{}, true); got != ModeEnabled {
		t.Fatalf("mode = %v with an unset Interactive field, want enabled", got)
	}
}

func TestIsStdinTTYDoesNotPanic(t *testing.T) {
	// Under `go test` stdin is not a terminal; the call must simply answer.
	_ = IsStdinTTY()
}

// --- CD-031: missing input ---

func TestMissingInputNamesWhatIsMissing(t *testing.T) {
	// CD-031: fail with exit code 2 and name what is missing. It MUST NOT
	// substitute defaults — a script that "succeeds" while doing the wrong
	// thing is worse than one that fails.
	err := &MissingInputFatalError{What: "--service-port"}
	if !strings.Contains(err.Error(), "--service-port") {
		t.Fatalf("error = %q, want the missing flag named", err)
	}
	if err.Code() != 2 {
		t.Fatalf("exit code = %d, want 2 (CD-036)", err.Code())
	}
}

func TestMissingInputCarriesTheCorrectiveCommand(t *testing.T) {
	// The hint is what turns an error into something the user can act on.
	err := &MissingInputFatalError{
		What: "--service-port",
		Hint: "qalum config connection add demo --app demo --service-port <port>",
	}
	msg := err.Error()
	if !strings.Contains(msg, "--service-port") {
		t.Error("the missing option is not named")
	}
	if !strings.Contains(msg, "qalum config connection add") {
		t.Error("the corrective command is not shown")
	}
}

func TestMissingInputWithoutAHint(t *testing.T) {
	err := &MissingInputFatalError{What: "--app"}
	if strings.Contains(err.Error(), "\n\n") {
		t.Fatalf("error = %q, want no dangling hint block", err)
	}
}

// --- CD-032: destructive operations ---

func TestDestructiveWithoutForceIsRefused(t *testing.T) {
	// CD-032: with interactivity disabled, a destructive operation without
	// --force MUST fail rather than proceed.
	err := &DestructiveWithoutForceError{What: "removing connection \"demo\""}
	if !strings.Contains(err.Error(), "--force") {
		t.Fatalf("error = %q, want --force named", err)
	}
	if !strings.Contains(err.Error(), "demo") {
		t.Fatalf("error = %q, want the target named", err)
	}
	if err.Code() != 2 {
		t.Fatalf("exit code = %d, want 2 (CD-036)", err.Code())
	}
}

func TestBothFatalErrorsShareTheUsageExitCode(t *testing.T) {
	// CD-036: exit code 2 is "usage or configuration error", and retrying does
	// not help for either of these.
	var coded []interface{ Code() int } = []interface{ Code() int }{
		&MissingInputFatalError{What: "x"},
		&DestructiveWithoutForceError{What: "y"},
	}
	for _, e := range coded {
		if e.Code() != 2 {
			t.Errorf("%T exit code = %d, want 2", e, e.Code())
		}
	}
}

func TestModeConstantsAreDistinct(t *testing.T) {
	if ModeEnabled == ModeDisabled || ModeEnabled == ModeUnknown || ModeDisabled == ModeUnknown {
		t.Fatal("interactivity modes are not distinct")
	}
}

// --- ReadPassword ---

func TestReadPasswordReadsAPipedSecret(t *testing.T) {
	// A CI runner pipes the password in. stdin is not a terminal there, so the
	// no-echo path does not apply and the value is read as a line.
	withStdin(t, "hunter2\n")
	got, err := ReadPassword("Password: ")
	if err != nil {
		t.Fatalf("ReadPassword: %v", err)
	}
	if got != "hunter2" {
		t.Fatalf("ReadPassword = %q, want hunter2", got)
	}
}

func TestReadPasswordStripsTheLineEnding(t *testing.T) {
	// A CRLF from a Windows pipe must not become part of the password.
	withStdin(t, "hunter2\r\n")
	got, _ := ReadPassword("Password: ")
	if got != "hunter2" {
		t.Fatalf("ReadPassword = %q, want the line ending stripped", got)
	}
}

func TestReadPasswordAcceptsAFinalLineWithoutANewline(t *testing.T) {
	withStdin(t, "hunter2")
	got, err := ReadPassword("Password: ")
	if err != nil {
		t.Fatalf("ReadPassword: %v", err)
	}
	if got != "hunter2" {
		t.Fatalf("ReadPassword = %q, want hunter2", got)
	}
}

func TestReadPasswordReportsAnEmptyStdin(t *testing.T) {
	withStdin(t, "")
	if _, err := ReadPassword("Password: "); err == nil {
		t.Fatal("ReadPassword succeeded with nothing to read")
	}
}

func TestReadPasswordDoesNotEchoThePromptToStdout(t *testing.T) {
	// The prompt goes to stderr so it cannot land in a caller's pipe.
	withStdin(t, "secret\n")
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	_, _ = ReadPassword("Password for alice: ")
	_ = w.Close()
	os.Stdout = orig

	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	if buf.Len() != 0 {
		t.Fatalf("stdout = %q, want the prompt on stderr only", buf.String())
	}
}

// withStdin replaces os.Stdin with a pipe carrying content for one test.
func withStdin(t *testing.T, content string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	go func() {
		_, _ = io.WriteString(w, content)
		_ = w.Close()
	}()
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = orig; _ = r.Close() })
}

func TestReadPasswordOnATerminalAsksTheQuestionAndReturnsTheSecret(t *testing.T) {
	// Drawing the question and masking the answer belong to the terminal prompt
	// (prompt_tty_test.go); what this covers is that ReadPassword hands it the
	// question, returns the secret intact, and prints nothing of its own.
	restore := stubTerminalPassword(t, []byte("s3cret"), nil)
	defer restore()
	var asked string
	stub := readTerminalPassword
	readTerminalPassword = func(q string) (string, error) { asked = q; return stub(q) }

	stderr := captureStderr(t, func() {
		got, err := ReadPassword("Password for alice: ")
		if err != nil {
			t.Fatalf("ReadPassword: %v", err)
		}
		if got != "s3cret" {
			t.Fatalf("ReadPassword = %q, want s3cret", got)
		}
	})
	if asked != "Password for alice: " {
		t.Errorf("asked %q, want the question", asked)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, ReadPassword wrote beside the prompt", stderr)
	}
}

func TestReadPasswordReportsATerminalReadFailure(t *testing.T) {
	restore := stubTerminalPassword(t, nil, errors.New("tty closed"))
	defer restore()
	_ = captureStderr(t, func() {
		if _, err := ReadPassword("Password: "); err == nil {
			t.Fatal("ReadPassword hid a terminal read failure")
		}
	})
}

// stubTerminalPassword makes ReadPassword take its terminal branch and return
// a scripted result, so the prompt and error handling around the no-echo read
// are covered without a real tty.
func stubTerminalPassword(t *testing.T, out []byte, err error) func() {
	t.Helper()
	origTTY := isTerminal
	origRead := readTerminalPassword
	isTerminal = func(int) bool { return true }
	readTerminalPassword = func(string) (string, error) { return string(out), err }
	restore := func() { isTerminal = origTTY; readTerminalPassword = origRead }
	t.Cleanup(restore)
	return restore
}

// captureStderr collects what fn writes to stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	orig := os.Stderr
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()
	fn()
	_ = w.Close()
	os.Stderr = orig
	return <-done
}
