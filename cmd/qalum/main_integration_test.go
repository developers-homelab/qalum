//go:build integration

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type runResult struct {
	stdout string
	stderr string
	code   int
}

// runCLI re-executes this test binary with the trampoline env var set, so
// main() runs instrumented and its coverage is attributed to this package.
func runCLI(t *testing.T, args ...string) runResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestMain")
	cmd.Env = append(os.Environ(),
		runMainEnv+"=1",
		"QALUM_ARGS="+strings.Join(args, "\x1f"),
		"QALUM_CONFIG_HOME="+t.TempDir(),
		"QALUM_NO_INTERACTIVE=1",
	)

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	res := runResult{stdout: stdout.String(), stderr: stderr.String()}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.code = ee.ExitCode()
		} else {
			t.Fatalf("run %v: %v", args, err)
		}
	}
	return res
}

func TestVersionExitsZero(t *testing.T) {
	got := runCLI(t, "version")
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stdout, "qalum") {
		t.Fatalf("stdout = %q, want the binary named", got.stdout)
	}
}

func TestHelpExitsZero(t *testing.T) {
	got := runCLI(t, "--help")
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
}

func TestUnknownCommandExitsNonZero(t *testing.T) {
	got := runCLI(t, "no-such-command")
	if got.code == 0 {
		t.Fatalf("exit code = 0 for an unknown command\nstdout: %s", got.stdout)
	}
}

func TestMissingRequiredInputExitsTwo(t *testing.T) {
	// CD-031: with interactivity disabled, missing required input fails with
	// exit code 2 and names what is missing. It must not substitute a default.
	got := runCLI(t, "config", "connection", "add", "demo", "--app", "demo")
	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2 (CD-031)\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stdout+got.stderr, "service-port") {
		t.Fatalf("output = %q / %q, want the missing flag named (CD-031)", got.stdout, got.stderr)
	}
}

func TestHiddenDaemonCommandIsAbsentFromHelp(t *testing.T) {
	// Invariant 3 of the CLI design: the command tree is static and a runtime
	// re-exec target is not a user-facing command.
	got := runCLI(t, "--help")
	if strings.Contains(got.stdout, "__daemon") {
		t.Fatal("__daemon appears in --help")
	}
}
