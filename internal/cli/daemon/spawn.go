package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Spawn starts a daemon by re-executing the current binary as a hidden
// `__daemon` subcommand (CD-010, §5.3). Re-exec means the daemon it starts is
// the version of the CLI that started it -- no discovery on PATH and no second
// artefact to package. A daemon that outlived an upgrade is another matter,
// which is what the API version (CD-113) is for.
//
// Only a command that is an explicit instruction to run a daemon may call
// this: `connect`, `daemon restart`. CD-015 keeps read-only commands from
// starting one: answering "is anything running" by starting something is
// surprising, and it would make `ps` a way to accumulate daemons.
func Spawn(ctx context.Context, socketPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}
	if err := guardAgainstRecursiveSpawn(exe); err != nil {
		return err
	}
	// The daemon listens on its config home's endpoint and nowhere else
	// (CD-012): nothing tells it another one. Waiting on any other path would
	// wait for a daemon that is not coming.
	if want, err := DefaultSocketPath(); err != nil {
		return err
	} else if socketPath != want {
		return fmt.Errorf("spawn daemon: it listens on %s, not %s", want, socketPath)
	}
	// Not CommandContext: ctx bounds how long we wait for readiness, not how
	// long the daemon lives. C-1/invariant 4 require it to outlive the
	// invoking shell, and CommandContext would kill a healthy daemon the
	// moment the CLI's context was cancelled.
	cmd := exec.Command(exe, "__daemon")
	cmd.SysProcAttr = detachedSysProcAttr()
	cmd.Env = childEnv()
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn daemon: %w", err)
	}
	if err := waitReady(ctx, socketPath, spawnReadyTimeout); err != nil {
		// A daemon that never bound its socket is unreachable but still
		// running. Left alone it stays on the machine forever, and every retry
		// adds another, so the user accumulates one orphan per failed connect
		// while CD-036 reports exit 7 as though nothing had started.
		terminate(cmd)
		return err
	}
	// It is ready and it is meant to outlive this process, so let go of the
	// handle rather than holding a child we will never reap.
	_ = cmd.Process.Release()
	return nil
}

// spawnReadyTimeout is §5.1's 5s readiness budget.
const spawnReadyTimeout = 5 * time.Second

// terminate kills a spawned daemon and reaps it, so it leaves neither a live
// orphan nor a zombie behind.
func terminate(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
}

func waitReady(ctx context.Context, socketPath string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		probe, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		conn, err := dialIPC(probe, socketPath)
		cancel()
		if err == nil {
			_ = conn.Close()
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.New("daemon did not become ready within " + timeout.String())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Re-exec is a loaded gun: Spawn restarts os.Executable(), and if the process
// it starts does not answer `__daemon` by running the daemon, it runs whatever
// that binary normally does — which, for a `go test` binary, is the test suite
// that called Spawn. Each copy spawns another, and the machine is saturated in
// seconds. This happened.
//
// Two guards, because the first one alone relies on every future caller
// remembering something.

// envGeneration bounds the depth of re-exec. Spawn stamps the child with the
// next generation and refuses to run at all above generation 0, so even a
// binary that completely misunderstands `__daemon` can produce one extra
// process, never a tree.
const envGeneration = "QALUM_DAEMON_GENERATION"

// EnvAllowTestSpawn opts a test binary into being re-exec'd. Set it ONLY from a
// TestMain that answers `__daemon` by calling RunHidden — it is an assertion
// that the guard exists, not a way to silence this error.
const EnvAllowTestSpawn = "QALUM_ALLOW_TEST_SPAWN"

func guardAgainstRecursiveSpawn(exe string) error {
	if gen := os.Getenv(envGeneration); gen != "" && gen != "0" {
		return fmt.Errorf(
			"refusing to spawn a daemon from a daemon (%s=%s): "+
				"this process was itself started by Spawn, so re-execing would recurse",
			envGeneration, gen)
	}
	if looksLikeTestBinary(exe) && os.Getenv(EnvAllowTestSpawn) == "" {
		return fmt.Errorf(
			"refusing to re-exec the test binary %s: add a TestMain that runs "+
				"daemon.RunHidden() when os.Args contains \"__daemon\", and set %s",
			filepath.Base(exe), EnvAllowTestSpawn)
	}
	return nil
}

// looksLikeTestBinary reports whether this executable is one `go test` built.
// The name is the only signal available, and it is a reliable one: the toolchain
// names them <pkg>.test[.exe].
func looksLikeTestBinary(exe string) bool {
	base := strings.ToLower(filepath.Base(exe))
	base = strings.TrimSuffix(base, ".exe")
	return strings.HasSuffix(base, ".test")
}

// childEnv is the environment a spawned daemon inherits, with the generation
// advanced so it cannot spawn in turn. Its endpoint is not passed: the daemon
// derives it from the same config home the CLI used (CD-012).
func childEnv() []string {
	out := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, envGeneration+"=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, envGeneration+"=1")
}
