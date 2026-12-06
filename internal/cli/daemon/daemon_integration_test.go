//go:build integration

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// --- CD-010: exactly one daemon per config home -----------------------------

func TestASecondDaemonCannotTakeTheSameSocket(t *testing.T) {
	// CD-010: mutual exclusion comes from exclusive creation of the listening
	// socket. A PID-file check followed by a bind has a window between the two
	// in which both daemons decide they are the one.
	_, sock := startDaemon(t, Config{})

	second, err := New(Config{SocketPath: sock, IdleAfter: time.Hour})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = second.Run(ctx)
	if !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second daemon Run = %v, want ErrAlreadyRunning", err)
	}
}

// --- CD-011: a stale socket is cleared without user action ------------------

func TestAStaleSocketIsRemovedAndRebound(t *testing.T) {
	// CD-011: a crash or a reboot leaves a socket with nothing behind it, and
	// neither should require the user to go and delete a file before the next
	// connect works.
	if runtime.GOOS == "windows" {
		t.Skip("a named pipe cannot go stale: it exists only while its server holds it")
	}
	sock := testSocketPath(t)
	if err := os.MkdirAll(dirOf(sock), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(sock, []byte("stale"), 0o600); err != nil {
		t.Fatalf("write stale socket: %v", err)
	}
	// startDaemon fails the test if the daemon never answers, which is exactly
	// the assertion: bind got past the stale file.
	startDaemon(t, Config{SocketPath: sock})
}

func TestALiveSocketIsNotMistakenForAStaleOne(t *testing.T) {
	// The dangerous half of CD-011: if "the path exists" alone triggered
	// removal, a second daemon would unlink a healthy daemon's socket out from
	// under it and take over, silently orphaning every tunnel the first one
	// held.
	d, sock := startDaemon(t, Config{})

	second, err := New(Config{SocketPath: sock, IdleAfter: time.Hour})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := second.Run(ctx); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second daemon Run = %v, want ErrAlreadyRunning", err)
	}
	// The first daemon still answers.
	c := dialTest(t, sock)
	if st, err := c.Info(testCtx(t)); err != nil {
		t.Fatalf("the original daemon stopped answering: status=%+v err=%v", st, err)
	}
	if d.SocketPath() != sock {
		t.Fatalf("SocketPath = %q, want %q", d.SocketPath(), sock)
	}
}

func TestConnectClearsAStaleSocket(t *testing.T) {
	// CD-011's client half: ECONNREFUSED against an existing socket path means
	// nothing is behind it, so Connect removes it rather than leaving it for
	// the user.
	if runtime.GOOS == "windows" {
		t.Skip("a named pipe cannot go stale: it exists only while its server holds it")
	}
	sock := testSocketPath(t)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ln.SetUnlinkOnClose(false)
	_ = ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := Connect(ctx, sock); !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("Connect on a stale socket = %v, want ErrNoDaemon", err)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("Connect left the stale socket behind (stat: %v)", err)
	}
}

func TestConnectLeavesALiveDaemonsSocketAlone(t *testing.T) {
	// The dangerous half on the client side. A dial can fail against a daemon
	// that is alive -- the caller's deadline runs out while it is busy, or a
	// full backlog answers EAGAIN on Linux -- and CD-011 names only
	// ECONNREFUSED. Removing the socket on any other failure orphans the
	// daemon: it keeps running and holding its tunnels, and no client can
	// reach it again. An expired deadline is that failure, made repeatable.
	_, sock := startDaemon(t, Config{})

	expired, cancel := context.WithDeadline(context.Background(), time.Now())
	defer cancel()
	if c, err := Connect(expired, sock); err == nil {
		_ = c.Close()
		t.Fatal("Connect succeeded past its deadline, so the test reproduces nothing")
	}
	if !socketExists(sock) {
		t.Fatal("Connect removed a live daemon's socket after a dial that ran out of time")
	}
	c := dialTest(t, sock)
	if st, err := c.Info(testCtx(t)); err != nil {
		t.Fatalf("the daemon stopped answering after a timed-out Connect: status=%+v err=%v", st, err)
	}
}

func TestProbeTellsAStaleSocketFromAnAbsentOneAndRemovesNeither(t *testing.T) {
	// doctor reports a stale socket instead of cleaning it up (§3.5), so the
	// probe it uses has to see one, and leave it where it is.
	if runtime.GOOS == "windows" {
		t.Skip("a named pipe cannot go stale: it exists only while its server holds it")
	}
	sock := testSocketPath(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := Probe(ctx, sock); !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("Probe with no socket = %v, want ErrNoDaemon", err)
	}

	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ln.SetUnlinkOnClose(false)
	_ = ln.Close()

	if err := Probe(ctx, sock); !errors.Is(err, ErrStaleSocket) {
		t.Fatalf("Probe on a stale socket = %v, want ErrStaleSocket", err)
	}
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("Probe removed the stale socket (stat: %v)", err)
	}
}

func TestProbeFindsALiveDaemon(t *testing.T) {
	_, sock := startDaemon(t, Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := Probe(ctx, sock); err != nil {
		t.Fatalf("Probe on a live daemon = %v, want nil", err)
	}
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[:i]
		}
	}
	return "."
}

// --- CD-012: the socket carries authenticated tunnel control ----------------

func TestTheSocketIsPrivateToTheUser(t *testing.T) {
	// CD-012: mode 0600 on Unix. The socket accepts commands that open and
	// close tunnels, so a group- or world-accessible one would let any local
	// account drive them.
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses a named pipe with an owner-only DACL; see TestThePipeIsOwnerOnly")
	}
	_, sock := startDaemon(t, Config{})
	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %#o, want 0600 (CD-012)", perm)
	}
}

func TestThePipeIsOwnerOnly(t *testing.T) {
	// CD-012's Windows half. The security descriptor is applied at creation;
	// this asserts the descriptor we build is well formed and that the pipe
	// listens with it, which is what a bad SDDL would break.
	if runtime.GOOS != "windows" {
		t.Skip("named pipes are Windows-only")
	}
	_, sock := startDaemon(t, Config{})
	c := dialTest(t, sock)
	if st, err := c.Info(testCtx(t)); err != nil {
		t.Fatalf("pipe did not answer: status=%+v err=%v", st, err)
	}
}

// --- CD-013 / CD-014: idle shutdown and its countdown -----------------------

func TestTheDaemonShutsDownAfterTheIdlePeriod(t *testing.T) {
	// CD-013: the daemon must not outlive its usefulness. Left running with no
	// tunnels it is a process the user did not ask for and cannot see.
	d, _ := startDaemon(t, Config{IdleAfter: 300 * time.Millisecond})
	select {
	case <-d.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not shut down after the idle period (CD-013)")
	}
}

func TestALiveTunnelCancelsTheIdleCountdown(t *testing.T) {
	// CD-013: a new connection during the countdown cancels it. Without this
	// the daemon would shut down mid-session on a tunnel opened at the wrong
	// moment.
	d, sock := startDaemon(t, Config{
		IdleAfter: 300 * time.Millisecond,
		Dial:      dialConnects("demo", "demo.tunnel.example.com"),
	})
	c := dialTest(t, sock)
	mustOpen(t, c, testSpec("demo"))

	select {
	case <-d.stopped:
		t.Fatal("daemon shut down while a tunnel was live (CD-013)")
	case <-time.After(1 * time.Second):
	}
	if got := d.IdleCountdown(); got != -1 {
		t.Fatalf("IdleCountdown = %v, want -1 while a tunnel is live (CD-014)", got)
	}
}

func TestTheIdleCountdownIsVisibleWhileItRuns(t *testing.T) {
	// CD-014: `daemon status` must show the remaining countdown. A daemon that
	// disappears without warning reads as a bug, and the user goes looking for
	// a crash that never happened.
	_, sock := startDaemon(t, Config{IdleAfter: 30 * time.Second})
	c := dialTest(t, sock)
	st, err := c.Info(testCtx(t))
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.IdleInMs <= 0 {
		t.Fatalf("status.IdleInMs = %d, want a positive countdown (CD-014)", st.IdleInMs)
	}
	if st.Pid != os.Getpid() {
		t.Fatalf("status.Pid = %d, want %d", st.Pid, os.Getpid())
	}
	if st.Socket != sock {
		t.Fatalf("status.Socket = %q, want %q", st.Socket, sock)
	}
}

func TestTheCountdownIsNegativeRatherThanZeroWhileTunnelsAreLive(t *testing.T) {
	// -1 and 0 mean opposite things here: no countdown at all versus a
	// countdown that has just elapsed. Collapsing them would have `daemon
	// status` announce an imminent shutdown for a busy daemon.
	_, sock := startDaemon(t, Config{
		IdleAfter: time.Hour,
		Dial:      dialConnects("demo", "demo.tunnel.example.com"),
	})
	c := dialTest(t, sock)
	mustOpen(t, c, testSpec("demo"))
	st, err := c.Info(testCtx(t))
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.IdleInMs != -1 {
		t.Fatalf("status.IdleInMs = %d, want -1 while tunnels are live", st.IdleInMs)
	}
}

func TestAFailedTunnelDoesNotHoldTheDaemonOpen(t *testing.T) {
	// CD-013 counts tunnels that have been closed, and a terminal failure is
	// closed in every sense that matters. Counting it as live would pin a
	// daemon on the machine forever after one bad credential.
	d, sock := startDaemon(t, Config{
		IdleAfter: 300 * time.Millisecond,
		Dial:      dialFails(errAuth),
	})
	c := dialTest(t, sock)
	if _, refused := openTunnel(t, c, testSpec("demo")); refused == nil {
		t.Fatal("connect reported success for a credential the server rejected")
	}
	select {
	case <-d.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("a failed tunnel kept the daemon alive (CD-013)")
	}
}

// --- CD-015: read-only commands never start a daemon ------------------------

func TestConnectDoesNotStartADaemon(t *testing.T) {
	// CD-015: `ps`, `logs` and `daemon status` all reach the daemon through
	// Connect, which must never spawn. Answering "is anything running" by
	// starting something is surprising, and it would turn a habit of running
	// `ps` into a way to accumulate daemons.
	sock := testSocketPath(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := Connect(ctx, sock)
	if !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("Connect with no daemon = %v, want ErrNoDaemon", err)
	}
	if socketExists(sock) {
		t.Fatal("Connect created a socket; it must not start a daemon (CD-015)")
	}
}

// --- re-exec safety ---------------------------------------------------------

func TestADaemonRefusesToSpawnADaemon(t *testing.T) {
	// Spawn re-execs os.Executable(). If the child does not answer `__daemon`
	// by running the daemon, it runs whatever that binary normally does — and
	// for a test binary that is the suite that called Spawn, each copy spawning
	// another. The generation stamp bounds this at one extra process no matter
	// how badly the child misbehaves.
	t.Setenv(envGeneration, "1")
	err := Spawn(context.Background(), testSocketPath(t))
	if err == nil {
		t.Fatal("a process started by Spawn was allowed to spawn again")
	}
	if !strings.Contains(err.Error(), envGeneration) {
		t.Fatalf("error = %q, want it to name %s so the cause is findable", err, envGeneration)
	}
}

func TestSpawnRefusesAnUnguardedTestBinary(t *testing.T) {
	// The second guard: a package that calls Spawn without a TestMain that
	// answers `__daemon` gets an error naming the fix, rather than a fork bomb.
	if !looksLikeTestBinary(mustExecutable(t)) {
		t.Skip("not running as a test binary")
	}
	t.Setenv(envGeneration, "")
	t.Setenv(EnvAllowTestSpawn, "")
	err := Spawn(context.Background(), testSocketPath(t))
	if err == nil {
		t.Fatal("Spawn re-execed a test binary with no guard in place")
	}
	if !strings.Contains(err.Error(), EnvAllowTestSpawn) {
		t.Fatalf("error = %q, want it to name the opt-in and the fix", err)
	}
}

// CD-012: the daemon listens on its config home's endpoint and nothing passes
// it another, so Spawn refuses to wait anywhere else rather than wait for a
// daemon that is not coming.
func TestSpawnRefusesAnEndpointTheDaemonDoesNotListenOn(t *testing.T) {
	t.Setenv(envGeneration, "")
	t.Setenv(EnvAllowTestSpawn, "1")
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	err := Spawn(context.Background(), testSocketPath(t))
	if err == nil || !strings.Contains(err.Error(), "listens on") {
		t.Fatalf("Spawn on another endpoint = %v, want a refusal naming where the daemon listens", err)
	}
}

func mustExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable: %v", err)
	}
	return exe
}
