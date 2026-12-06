package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// HiddenOptions are the __daemon flags.
type HiddenOptions struct {
	// NoIdleShutdown is --no-idle-shutdown (D5): the boot entry's daemon
	// stays up however long it is idle.
	NoIdleShutdown bool
}

// RunHidden is the __daemon subcommand body (CD-010, §5.3) with no flags.
func RunHidden() int { return RunHiddenWith(HiddenOptions{}) }

// RunHiddenWith is the __daemon subcommand body. However it was started --
// spawned by the CLI, at boot, or by hand -- it listens on the config home's
// endpoint (CD-012); no environment variable moves it.
func RunHiddenWith(o HiddenOptions) int {
	d, err := New(Config{IdleAfter: configuredIdle(), RestartSaved: true, RestoreRemote: true,
		NoIdleShutdown: o.NoIdleShutdown})
	if err != nil {
		fmt.Fprintf(os.Stderr, "daemon init: %v\n", err)
		return exitcode.DaemonStartFailed
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := d.Run(ctx); err != nil {
		if errors.Is(err, ErrAlreadyRunning) {
			// Two `connect` invocations raced to spawn (CD-010). The loser has
			// nothing to report: a daemon is running, which is all either
			// caller wanted. Exiting non-zero here would surface a spurious
			// "daemon could not be started" for a connect that then worked.
			return exitcode.Success
		}
		fmt.Fprintf(os.Stderr, "daemon run: %v\n", err)
		return exitcode.DaemonStartFailed
	}
	return exitcode.Success
}

// configuredIdle resolves the CD-013 idle period. It is described as
// configurable, so it has to be reachable from outside the binary: the
// environment wins for a one-off (a test, a CI run that cannot afford a
// five-minute wait), then the config home's daemonIdle, then the default.
//
// An unparseable value falls back to the default rather than failing to start.
// A daemon that refuses to run because of a malformed duration would take
// every tunnel with it, and the setting is not important enough for that.
func configuredIdle() time.Duration {
	if v := os.Getenv("QALUM_DAEMON_IDLE"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
		fmt.Fprintf(os.Stderr, "daemon: ignoring unparseable QALUM_DAEMON_IDLE %q\n", v)
	}
	st, err := config.Load()
	if err != nil || st == nil || st.DaemonIdle == "" {
		return DefaultIdleShutdown
	}
	d, err := time.ParseDuration(st.DaemonIdle)
	if err != nil || d <= 0 {
		fmt.Fprintf(os.Stderr, "daemon: ignoring unparseable daemonIdle %q\n", st.DaemonIdle)
		return DefaultIdleShutdown
	}
	return d
}
