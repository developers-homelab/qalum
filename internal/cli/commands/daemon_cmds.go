package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/spf13/cobra"
)

// daemon_cmds.go implements the commands that query and control the daemon:
// `daemon status | stop | restart` and `logs`.
//
// CD-015 governs the read-only ones -- `ps`, `logs`, `daemon status`: they never
// start a daemon, and against a stopped one they report "not running" and exit
// 0. Producing a process to answer a question about processes is surprising,
// and it would turn a habit of running `ps` into a way to accumulate daemons.
//
// `daemon restart` is not one of those. It is an explicit instruction to
// replace the daemon, so it starts one.

func newDaemonCmdImpl() *cobra.Command {
	c := &cobra.Command{Use: "daemon", Short: "Manage the qalum daemon"}
	c.AddCommand(daemonStatusCmd(), daemonStartCmd(), daemonStopCmd(), daemonRestartCmd(), daemonAutostartCmd())
	return c
}

func daemonStartCmd() *cobra.Command {
	var jsonOut bool
	c := &cobra.Command{
		Use:   "start",
		Short: "Start the daemon if it is not running",
		RunE: func(cmd *cobra.Command, args []string) error {
			return daemonStart(cmd.Context(), jsonOut)
		},
	}
	c.Flags().BoolVar(&jsonOut, "json", false, "emit JSON output")
	return c
}

// daemonStart starts a daemon unless one is running. It is an explicit
// instruction to run one, as `connect` and `daemon restart` are, so CD-015
// does not forbid it; and a daemon that is already running is what was asked
// for, so it exits 0 then too. A client in another language -- the desktop
// app -- calls this rather than re-implementing the re-exec.
func daemonStart(ctx context.Context, jsonOut bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		return err
	}
	started, err := daemon.Start(ctx, sock)
	if err != nil {
		if errors.Is(err, daemon.ErrDaemonBusy) || errors.Is(err, daemon.ErrLegacyDaemon) ||
			errors.Is(err, daemon.ErrIncompatibleDaemon) {
			return daemonBusyError(err, sock)
		}
		return wrap("daemon.start.failed", err)
	}
	if jsonOut {
		out := map[string]any{"running": true, "started": started, "socket": sock}
		if home, herr := daemon.ConfigHomePath(); herr == nil {
			out["config_home"] = home
		}
		return emitJSON(out)
	}
	if started {
		fmt.Fprintln(os.Stderr, tr("daemon.start.started", "Sock", sock))
	} else {
		fmt.Fprintln(os.Stderr, tr("daemon.start.already", "Sock", sock))
	}
	return nil
}

func daemonStatusCmd() *cobra.Command {
	var jsonOut bool
	c := &cobra.Command{
		Use:   "status",
		Short: "Show the daemon's state",
		RunE: func(cmd *cobra.Command, args []string) error {
			return daemonStatus(cmd.Context(), jsonOut)
		},
	}
	c.Flags().BoolVar(&jsonOut, "json", false, "emit JSON output")
	return c
}

// daemonStatus renders CD-014: when an idle countdown is running it must be
// visible. A daemon that disappears on its own without having said it was
// about to reads as a bug, and the user goes looking for a crash.
func daemonStatus(ctx context.Context, jsonOut bool) error {
	c, err := dialDaemon(ctx)
	if errors.Is(err, daemon.ErrNoDaemon) {
		if jsonOut {
			// CD-033: a single JSON document either way, so a script does not
			// have to parse two shapes. The socket is there even with nothing
			// listening on it, so a client in another language finds the
			// daemon without re-deriving SocketScope (CD-116).
			out := map[string]any{"running": false}
			if sock, serr := daemon.DefaultSocketPath(); serr == nil {
				out["socket"] = sock
			}
			if home, herr := daemon.ConfigHomePath(); herr == nil {
				out["config_home"] = home
			}
			return emitJSON(out)
		}
		fmt.Println(tr("daemon.status.notRunning"))
		return nil
	}
	if err != nil {
		return err
	}
	defer c.Close()

	st, err := c.Info(ctx)
	if err != nil {
		return daemonError(err)
	}
	if jsonOut {
		return emitJSON(map[string]any{
			"running":       true,
			"pid":           st.Pid,
			"socket":        st.Socket,
			"config_home":   st.ConfigHome,
			"tunnels":       st.Tunnels,
			"idle_in_ms":    st.IdleInMs,
			"idle_paused":   st.IdlePaused,
			"subscribers":   st.Subscribers,
			"version":       st.Version,
			"running_since": st.Since,
		})
	}
	fmt.Println(tr("daemon.status.running", "Pid", st.Pid))
	fmt.Println(tr("daemon.status.socket", "Socket", st.Socket))
	fmt.Println(tr("daemon.status.version", "Version", st.Version))
	fmt.Println(tr("daemon.status.tunnels", "Count", st.Tunnels))
	switch {
	case st.IdlePaused == daemon.IdlePausedDisabled:
		// D5: started at boot, to stay up.
		fmt.Println(tr("daemon.status.idleDisabled"))
	case st.IdlePaused == daemon.IdlePausedSubscribers:
		// CD-014: no countdown, and why -- nothing is open, but a client
		// such as the desktop app is following the daemon (CD-013).
		fmt.Println(tr("daemon.status.idleSubscribers", "Count", st.Subscribers))
	case st.IdlePaused == daemon.IdlePausedRemote:
		// RM-051: standing by for a server's Remote is the daemon's job
		// even with nothing open.
		fmt.Println(tr("daemon.status.idleRemote"))
	case st.IdleInMs < 0:
		fmt.Println(tr("daemon.status.idleNone"))
	default:
		// CD-013's countdown, stated as the thing that is about to happen
		// rather than as a number the user has to interpret.
		fmt.Println(tr("daemon.status.idleCountdown", "In",
			(time.Duration(st.IdleInMs) * time.Millisecond).Round(time.Second).String()))
	}
	return nil
}

func daemonStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Close every tunnel and stop the daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			return daemonStop(cmd.Context())
		},
	}
}

func daemonStop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		return err
	}
	c, err := daemon.Connect(ctx, sock)
	switch {
	case errors.Is(err, daemon.ErrNoDaemon):
		fmt.Fprintln(os.Stderr, tr("daemon.stop.notRunning"))
		return nil
	case err != nil:
		// A daemon from 0.6.0 or earlier lands here too: nothing is said to
		// it in its own protocol any more, so the user ends it by hand.
		return daemonBusyError(err, sock)
	}
	defer c.Close()

	if err := c.Shutdown(ctx); err != nil && !errors.Is(err, daemon.ErrDaemonGone) {
		return daemonRefusal(err, "")
	}
	fmt.Fprintln(os.Stderr, tr("daemon.stop.stopped"))
	return nil
}

func daemonRestartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: "Stop the daemon and start a fresh one",
		RunE: func(cmd *cobra.Command, args []string) error {
			return daemonRestart(cmd.Context())
		},
	}
}

// daemonRestart stops the running daemon and starts a fresh one.
//
// CD-015's prohibition is on starting a daemon *implicitly* — its rationale
// names the read-only queries, where producing a process to answer a question
// about processes is surprising. `restart` is an explicit instruction from the
// user to do exactly this; reading CD-015 as forbidding it would leave a
// command that stops and calls itself restart.
//
// The tunnels come back (CD-130): the daemon writes down what it holds before
// it stops, and the new one opens it again; an attached `connect` reopens its
// own. What does not come back is named with why, and reopening one is a
// `connect` away.
func daemonRestart(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		return err
	}

	var handed daemon.ShutdownResult
	// closed is what a daemon from before CD-130 closes for good: it ignores
	// the restart and stops as `daemon stop` does.
	var closed []string
	c, err := daemon.Connect(ctx, sock)
	switch {
	case errors.Is(err, daemon.ErrNoDaemon):
		fmt.Fprintln(os.Stderr, tr("daemon.restart.nothing"))
	case err != nil:
		// A daemon from 0.6.0 or earlier lands here too: nothing is said to
		// it in its own protocol any more, so the user ends it by hand.
		return daemonBusyError(err, sock)
	default:
		// Ask what it is holding BEFORE stopping it, for a daemon that turns
		// out not to hand anything over: afterwards there is nothing to ask.
		var before []string
		if ts, psErr := c.Tunnels(ctx); psErr == nil {
			for _, t := range ts {
				before = append(before, t.Name)
			}
		}
		res, ok, stopErr := c.ShutdownForRestart(ctx)
		_ = c.Close()
		if ok {
			handed = res
		} else {
			closed = before
		}
		if stopErr != nil && !errors.Is(stopErr, daemon.ErrDaemonGone) {
			return daemonRefusal(stopErr, "")
		}
		// The daemon replies before it exits, so the socket is briefly still
		// there. Starting into it would either fail to bind or, worse, find
		// the dying daemon and report success without having restarted
		// anything.
		if err := waitGone(ctx, sock, 5*time.Second); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, tr("daemon.restart.stopped"))
	}

	// Start, not Spawn: an attached `connect` coming back may have started
	// the new daemon already, and then that one is it (CD-010).
	if _, err := daemon.Start(ctx, sock); err != nil {
		return wrap("daemon.restart.startFailed", err)
	}
	fmt.Fprintln(os.Stderr, tr("daemon.restart.started"))
	printHandoff(os.Stderr, handed)
	if len(closed) > 0 {
		fmt.Fprintln(os.Stderr, "\n  "+tr("daemon.restart.closedTunnels", "Names", strings.Join(closed, ", ")))
		fmt.Fprintln(os.Stderr, "  "+tr("daemon.restart.reopen"))
	}
	return nil
}

// printHandoff says what the restart brought back, what the attached clients
// reopen, and what nobody does, with why.
func printHandoff(w io.Writer, r daemon.ShutdownResult) {
	if len(r.Restored) > 0 {
		fmt.Fprintln(w, "\n  "+tr("daemon.restart.restored", "Names", strings.Join(r.Restored, ", ")))
	}
	if len(r.Reattach) > 0 {
		fmt.Fprintln(w, "  "+tr("daemon.restart.reattach", "Names", strings.Join(r.Reattach, ", ")))
	}
	if len(r.NotRestored) == 0 {
		return
	}
	fmt.Fprintln(w, "\n  "+tr("daemon.restart.notRestored"))
	for _, n := range r.NotRestored {
		fmt.Fprintln(w, "    "+notRestoredReason(n))
	}
	fmt.Fprintln(w, "  "+tr("daemon.restart.reopen"))
}

func notRestoredReason(n daemon.ShutdownNotRestored) string {
	switch n.ReasonCode {
	case daemon.NotRestoredToken:
		return tr("daemon.restart.notRestored.token_not_kept", "Name", n.Name)
	case daemon.NotRestoredRemote:
		return tr("daemon.restart.notRestored.remote_lease", "Name", n.Name)
	case daemon.NotRestoredAttachedStack:
		return tr("daemon.restart.notRestored.attached_stack", "Name", n.Name)
	}
	// A newer daemon's reason this build has no words for.
	return tr("daemon.restart.notRestored.other", "Name", n.Name, "Code", n.ReasonCode)
}

// waitGone blocks until nothing answers on the socket, so a restart does not
// race the daemon it just stopped. It dials rather than pings: a daemon from
// an older release answers a dial too, and it is the dial a new daemon's bind
// would collide with.
func waitGone(ctx context.Context, sock string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		probe, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		err := daemon.Probe(probe, sock)
		cancel()
		if err != nil && !errors.Is(err, daemon.ErrDaemonBusy) {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.New(tr("daemon.restart.stillAnswering", "Timeout", timeout.String()))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func newLogsCmdImpl() *cobra.Command {
	var follow bool
	c := &cobra.Command{
		Use:   "logs <name>",
		Short: "Show a tunnel's log",
		RunE: func(cmd *cobra.Command, args []string) error {
			return tunnelLogs(cmd.Context(), args[0], follow)
		},
	}
	c.Flags().BoolVarP(&follow, "follow", "f", false, "stream new lines as they arrive")
	return askingArgs(c, chooseTunnel)
}

// tunnelLogs prints a tunnel's retained log, optionally following it.
//
// Q-5: the log is served from daemon memory, so it starts where the daemon
// did and is lost on idle shutdown (CD-013). A file would keep history and
// need rotation; that trade is recorded rather than hidden, because a user who
// expects `logs` to reach back further deserves to know why it does not.
func tunnelLogs(ctx context.Context, name string, follow bool) error {
	c, err := dialDaemon(ctx)
	if errors.Is(err, daemon.ErrNoDaemon) {
		// CD-015: not running, exit 0.
		fmt.Fprintln(os.Stderr, tr("daemon.logs.notRunning"))
		return nil
	}
	if err != nil {
		return err
	}
	defer c.Close()

	lines, err := c.Logs(ctx, name, follow)
	if err != nil {
		return daemonRefusal(err, tr("daemon.logs.noSuchTunnel", "Name", quoted(name)))
	}
	defer lines.Close()
	for {
		l, err := lines.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return daemonError(err)
		}
		fmt.Printf("%s  %s\n", l.Ts, l.Text)
	}
}

// emitJSON writes one JSON document (CD-033).
func emitJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
