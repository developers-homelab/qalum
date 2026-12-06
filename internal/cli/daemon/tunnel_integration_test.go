//go:build integration

package daemon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/failure"
)

// --- invariant 4 / C-1: the CLI never holds the tunnel ----------------------

func TestATunnelOutlivesTheConnectionThatCreatedIt(t *testing.T) {
	// This is the requirement the whole daemon exists for. C-1: a connection is
	// long-lived and must survive the invoking shell. Invariant 4: killing the
	// CLI must not close a tunnel.
	//
	// An earlier build ran the tunnel inside the `connect` process, so closing
	// the terminal closed the tunnel — and `ps` could only list configuration,
	// because there was no daemon holding anything to list.
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	c, err := Connect(ctx, sock)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	mustOpen(t, c, testSpec("demo"))
	// Drop the connection the way a CLI exiting would.
	_ = c.Close()
	cancel()

	// A second, unrelated client still sees the tunnel.
	after := dialTest(t, sock)
	ps := tunnels(t, after)
	if len(ps) != 1 {
		t.Fatalf("ps returned %d tunnels after the creating client exited, want 1", len(ps))
	}
	if got := ps[0].State; got != StateConnected {
		t.Fatalf("tunnel state = %q, want %q", got, StateConnected)
	}
}

// --- CD-020 / CD-021: the five states, and failed vs reconnecting -----------

func TestAnAuthenticationFailureIsTerminal(t *testing.T) {
	// CLI-003: an authentication failure MUST NOT be retried with the same
	// credentials — retrying invites lockout and floods the logs. CD-020 gives
	// that a state of its own.
	_, sock := startDaemon(t, Config{Dial: dialFails(errAuth)})
	c := dialTest(t, sock)

	_, refused := openTunnel(t, c, testSpec("demo"))
	if refused == nil {
		t.Fatal("connect reported success on a rejected credential")
	}
	if refused.Tunnel == nil || refused.Tunnel.State != StateFailed {
		t.Fatalf("state = %v, want %q", refused.Tunnel, StateFailed)
	}
	if refused.ExitCode != exitcode.AuthFailed {
		t.Fatalf("exit code = %d, want %d (CD-036)", refused.ExitCode, exitcode.AuthFailed)
	}
	if refused.Tunnel.Retryable {
		t.Fatal("a rejected credential was reported as retryable (CLI-003, CD-035)")
	}
}

func TestAFailedTunnelShowsNeitherAnAttemptCountNorACountdown(t *testing.T) {
	// CD-021: `failed` must differ in kind from `reconnecting`, not merely in
	// wording. Carrying an attempt count on a dead tunnel is exactly how a
	// renderer ends up showing a row that looks like it is working on the
	// problem while the tunnel is silently dead.
	_, sock := startDaemon(t, Config{Dial: dialFails(errAuth)})
	c := dialTest(t, sock)
	tun, _ := connectReply(t, c, testSpec("demo"))
	if tun == nil {
		t.Fatal("the connect reply carries no tunnel")
	}
	if tun.Attempt != 0 {
		t.Fatalf("failed tunnel carries Attempt = %d, want 0 (CD-021)", tun.Attempt)
	}
	if tun.NextInMs != 0 {
		t.Fatalf("failed tunnel carries NextInMs = %d, want 0 (CD-021)", tun.NextInMs)
	}
	if tun.Reason == "" {
		t.Fatal("failed tunnel carries no reason; CD-021 requires it to state the failure")
	}
}

func TestATransportFailureReconnectsWithAnAttemptCountAndCountdown(t *testing.T) {
	// CLI-002: the client MUST reconnect automatically. CD-021: while it does,
	// the row shows an attempt count and a countdown — the two things that
	// distinguish it from a terminal failure.
	_, sock := startDaemon(t, Config{Dial: dialFails(errTransport)})
	c := dialTest(t, sock)

	_, refused := openTunnel(t, c, testSpec("demo"))
	if refused == nil {
		t.Fatal("connect reported success while the server was unreachable")
	}
	if refused.Tunnel == nil || refused.Tunnel.State != StateReconnecting {
		t.Fatalf("state = %v, want %q", refused.Tunnel, StateReconnecting)
	}
	if refused.Tunnel.Attempt < 1 {
		t.Fatalf("reconnecting tunnel carries Attempt = %d, want >= 1 (CD-021)", refused.Tunnel.Attempt)
	}
	if !refused.Tunnel.Retryable {
		t.Fatal("an unreachable server was reported as not retryable (CD-035)")
	}
	if refused.ExitCode != exitcode.ServerUnreachable {
		t.Fatalf("exit code = %d, want %d so CI can retry only this case (CD-036)",
			refused.ExitCode, exitcode.ServerUnreachable)
	}
}

func TestAnUnreachableServerDoesNotBlockConnectForever(t *testing.T) {
	// §5.1 has `connect` wait for "connected | terminal failure", but a
	// retryable failure is neither, and backoff is capped at 60s — so waiting
	// for one of the two would hang the CLI for as long as the server stayed
	// down. Entering `reconnecting` has to release it.
	_, sock := startDaemon(t, Config{Dial: dialFails(errTransport)})
	c := dialTest(t, sock)

	ctx := testCtx(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = c.OpenTunnel(ctx, *testSpec("demo"))
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("connect never returned against an unreachable server")
	}
}

func TestAnUnclassifiedFailureIsNotRetried(t *testing.T) {
	// A daemon that retries what it does not understand reconnects forever
	// against a condition no backoff will fix — the log flooding CLI-003
	// names. The tunnel entering `failed` puts the reason in front of the user
	// instead.
	_, sock := startDaemon(t, Config{Dial: dialFails(errors.New("something nobody has classified"))})
	c := dialTest(t, sock)
	_, refused := openTunnel(t, c, testSpec("demo"))
	if refused == nil {
		t.Fatal("connect reported success for an error the client cannot classify")
	}
	if refused.Tunnel == nil || refused.Tunnel.State != StateFailed {
		t.Fatalf("state = %v, want %q for an error the client cannot classify", refused.Tunnel, StateFailed)
	}
	if refused.ExitCode != exitcode.Unspecified {
		t.Fatalf("exit code = %d, want %d (CD-036)", refused.ExitCode, exitcode.Unspecified)
	}
}

func TestATransientFailureEventuallyConnects(t *testing.T) {
	// CLI-002 exists so that a transient fault does not require human
	// intervention. The first attempt fails, the second succeeds, and the
	// tunnel ends up connected without anyone touching it.
	var mu sync.Mutex
	calls := 0
	dial := func(ctx context.Context, opts client.ConnectOptions) error {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			return errTransport
		}
		if opts.OnEstablished != nil {
			opts.OnEstablished(client.Established{
				Requested: opts.RequestedPrefix, Allocated: "demo",
				PublicHost: "demo.tunnel.example.com",
			})
		}
		<-ctx.Done()
		return ctx.Err()
	}
	_, sock := startDaemon(t, Config{Dial: dial})
	c := dialTest(t, sock)
	// The first attempt fails, so the connect itself answers `reconnecting`;
	// what matters is where the tunnel ends up.
	openTunnel(t, c, testSpec("demo"))

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		ps := tunnels(t, c)
		if len(ps) == 1 && ps[0].State == StateConnected {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("a tunnel whose second attempt succeeds never reached connected (CLI-002)")
}

// --- CLI-002: the backoff itself --------------------------------------------

func TestBackoffStartsOverAfterTheTunnelWasUp(t *testing.T) {
	// CLI-002's backoff measures one outage. A tunnel that came back up after
	// a server restart and then dropped again started its next wait where the
	// outage had left off -- up to the 60 s cap for a drop a second after
	// reconnecting -- because the count was never reset.
	var mu sync.Mutex
	calls := 0
	third := make(chan struct{})
	dial := func(ctx context.Context, opts client.ConnectOptions) error {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		switch n {
		case 1:
			return errTransport // the outage
		case 2:
			opts.OnEstablished(client.Established{Requested: opts.RequestedPrefix, Allocated: "demo", PublicHost: "demo.tunnel.example.com"})
			return errTransport // up, then dropped
		}
		close(third)
		<-ctx.Done()
		return ctx.Err()
	}
	_, sock := startDaemon(t, Config{Dial: dial})
	c := dialTest(t, sock)
	// The outage comes first, so the connect itself answers `reconnecting`.
	openTunnel(t, c, testSpec("demo"))
	select {
	case <-third:
	case <-time.After(10 * time.Second):
		t.Fatal("the tunnel never tried a third time")
	}
	ps := tunnels(t, c)
	if len(ps) != 1 {
		t.Fatalf("ps: %+v", ps)
	}
	if got := ps[0].Attempt; got != 1 {
		t.Fatalf("attempt after a drop from connected = %d, want 1: the backoff did not start over", got)
	}
}

// --- Q-1: one tunnel per connection -----------------------------------------

func TestTheSameConnectionCannotBeConnectedTwice(t *testing.T) {
	// Q-1: rejecting is simpler. Allowing it would need server support for
	// several tunnels on one prefix, and `ps` rows that can render duplicate
	// names.
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)

	mustOpen(t, c, testSpec("demo"))
	_, refused := openTunnel(t, c, testSpec("demo"))
	if refused == nil {
		t.Fatal("the same connection was connected twice (Q-1)")
	}
	if refused.ExitCode != exitcode.UsageConfigError {
		t.Fatalf("exit code = %d, want %d", refused.ExitCode, exitcode.UsageConfigError)
	}
	// The CLI words this refusal in the user's language and names the state
	// the existing tunnel is in, so the refusal has to say which it is and
	// carry that tunnel -- not a fresh one.
	if refused.Code != ErrorAlreadyRunning {
		t.Fatalf("error code = %q, want %q", refused.Code, ErrorAlreadyRunning)
	}
	if refused.Tunnel == nil || refused.Tunnel.State != StateConnected {
		t.Fatalf("tunnel = %+v, want the existing connected tunnel", refused.Tunnel)
	}
}

func TestAFailedTunnelCanBeConnectedAgain(t *testing.T) {
	// The other half of Q-1: only a LIVE tunnel blocks a reconnect. A tunnel
	// whose row survives to explain a failure must not become a permanent
	// obstacle to retrying the same name.
	var mu sync.Mutex
	fail := true
	dial := func(ctx context.Context, opts client.ConnectOptions) error {
		mu.Lock()
		f := fail
		mu.Unlock()
		if f {
			return errAuth
		}
		if opts.OnEstablished != nil {
			opts.OnEstablished(client.Established{Allocated: "demo", PublicHost: "demo.tunnel.example.com"})
		}
		<-ctx.Done()
		return ctx.Err()
	}
	_, sock := startDaemon(t, Config{Dial: dial})
	c := dialTest(t, sock)

	if _, refused := openTunnel(t, c, testSpec("demo")); refused == nil {
		t.Fatal("the first connect should have failed")
	}
	mu.Lock()
	fail = false
	mu.Unlock()

	if _, refused := openTunnel(t, c, testSpec("demo")); refused != nil {
		t.Fatalf("a failed tunnel blocked a later connect for the same name: %s", refused.Message)
	}
}

// --- §6.1 / invariant 7: what `ps` reports ----------------------------------

func TestPsKeepsRequestedAndAllocatedApart(t *testing.T) {
	// Invariant 7 and CD-008: a requested prefix is not a claim. Collapsing
	// the two columns hides that `demo` became `demo-2`, which is the one
	// substitution the user has to know about — they are about to share a URL.
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo-2", "demo-2.tunnel.example.com")})
	c := dialTest(t, sock)
	mustOpen(t, c, testSpec("demo"))

	ps := tunnels(t, c)
	if len(ps) != 1 {
		t.Fatalf("ps = %+v, want one row", ps)
	}
	row := ps[0]
	if row.Requested != "demo" {
		t.Fatalf("REQUESTED = %q, want %q", row.Requested, "demo")
	}
	if row.Allocated != "demo-2" {
		t.Fatalf("ALLOCATED = %q, want %q", row.Allocated, "demo-2")
	}
	if row.Public != "https://demo-2.tunnel.example.com" {
		t.Fatalf("PUBLIC = %q, want the allocated host", row.Public)
	}
}

func TestPsOrdersRowsByName(t *testing.T) {
	// An unordered map reshuffles the listing on every call, which makes the
	// output unreadable and undiffable.
	_, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com")})
	c := dialTest(t, sock)
	for _, n := range []string{"charlie", "alpha", "bravo"} {
		mustOpen(t, c, testSpec(n))
	}
	var names []string
	for _, r := range tunnels(t, c) {
		names = append(names, r.Name)
	}
	want := []string{"alpha", "bravo", "charlie"}
	if len(names) != len(want) {
		t.Fatalf("ps = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("ps order = %v, want %v", names, want)
		}
	}
}

func TestPsAgainstAnEmptyDaemonListsNothing(t *testing.T) {
	// Invariant 1 splits the two listings: `ps` shows running tunnels,
	// `config connection list` shows configured ones. An earlier build printed
	// the configured connections under the `ps` header, which answered a
	// question nobody asked and hid that nothing was running.
	_, sock := startDaemon(t, Config{})
	c := dialTest(t, sock)
	if ps := tunnels(t, c); len(ps) != 0 {
		t.Fatalf("ps on an empty daemon returned %d rows, want 0", len(ps))
	}
}

func TestPsCountsForwardedRequests(t *testing.T) {
	// §6.1's STATUS column carries "connected · 14 reqs", which answers "is
	// anything actually reaching this tunnel" — a different question from
	// whether the channel is up.
	var onReq func()
	ready := make(chan struct{})
	dial := func(ctx context.Context, opts client.ConnectOptions) error {
		onReq = opts.OnRequest
		if opts.OnEstablished != nil {
			opts.OnEstablished(client.Established{Allocated: "demo", PublicHost: "demo.tunnel.example.com"})
		}
		close(ready)
		<-ctx.Done()
		return ctx.Err()
	}
	_, sock := startDaemon(t, Config{Dial: dial})
	c := dialTest(t, sock)
	mustOpen(t, c, testSpec("demo"))
	<-ready
	for i := 0; i < 3; i++ {
		onReq()
	}
	ps := tunnels(t, c)
	if len(ps) != 1 {
		t.Fatalf("ps = %+v, want one row", ps)
	}
	if got := ps[0].Requests; got != 3 {
		t.Fatalf("REQS = %d, want 3", got)
	}
}

// --- disconnect --------------------------------------------------------------

func TestDisconnectClosesTheTunnelAndRemovesTheRow(t *testing.T) {
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	mustOpen(t, c, testSpec("demo"))
	closed, err := c.CloseTunnel(testCtx(t), "demo")
	if err != nil {
		t.Fatalf("disconnect: closed=%+v err=%v", closed, err)
	}
	if ps := tunnels(t, c); len(ps) != 0 {
		t.Fatalf("ps still lists %d tunnels after disconnect", len(ps))
	}
}

func TestDisconnectAllClosesEveryTunnel(t *testing.T) {
	_, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com")})
	c := dialTest(t, sock)
	for _, n := range []string{"a", "b", "c"} {
		mustOpen(t, c, testSpec(n))
	}
	closed, err := c.CloseAllTunnels(testCtx(t))
	if err != nil {
		t.Fatalf("disconnect --all: %v", err)
	}
	if len(closed) != 3 {
		t.Fatalf("disconnect --all closed %d tunnels, want 3", len(closed))
	}
}

func TestDisconnectingSomethingThatIsNotRunningIsAnError(t *testing.T) {
	// Invariant 11: `disconnect` closes a tunnel; it does not touch
	// configuration. Reporting success for a name with no tunnel behind it
	// would be indistinguishable from having closed one.
	_, sock := startDaemon(t, Config{})
	c := dialTest(t, sock)
	closed, err := c.CloseTunnel(testCtx(t), "nothing")
	if err == nil {
		t.Fatalf("disconnect reported success for a tunnel that was not running: %+v", closed)
	}
	if refused := refusal(t, err); refused.Code != ErrorNoSuchTunnel {
		t.Fatalf("error code = %q, want %q", refused.Code, ErrorNoSuchTunnel)
	}
}

// --- logs --------------------------------------------------------------------

func TestLogsReplayWhatTheTunnelDid(t *testing.T) {
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	mustOpen(t, c, testSpec("demo"))

	s, err := c.Logs(testCtx(t), "demo", false)
	if err != nil {
		t.Fatalf("logs: %v", err)
	}
	defer s.Close()
	var lines []string
	for {
		l, err := s.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("recv: %v", err)
		}
		lines = append(lines, l.Text)
	}
	if len(lines) == 0 {
		t.Fatal("logs returned nothing for a tunnel that connected")
	}
}

func TestLogsForAnUnknownTunnelSaysSo(t *testing.T) {
	_, sock := startDaemon(t, Config{})
	c := dialTest(t, sock)
	s, err := c.Logs(testCtx(t), "nothing", false)
	if err == nil {
		_ = s.Close()
		t.Fatal("logs reported success for a tunnel that does not exist")
	}
	if refused := refusal(t, err); refused.Code != ErrorNoSuchTunnel {
		t.Fatalf("error code = %q, want %q", refused.Code, ErrorNoSuchTunnel)
	}
}

// --- stop ---------------------------------------------------------------------

func TestStopClosesTheDaemon(t *testing.T) {
	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
	c := dialTest(t, sock)
	mustOpen(t, c, testSpec("demo"))
	if err := c.Shutdown(testCtx(t)); err != nil {
		t.Fatalf("stop: %v", err)
	}
	select {
	case <-d.stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the daemon did not stop")
	}
}

// --- protocol hygiene ---------------------------------------------------------
//
// The line protocol had one dispatcher, which answered an unknown op and a
// connect without a spec. The REST API has routes instead, so these are the
// same two refusals one level down: a route nobody serves, and a POST
// /tunnels with nothing to open.

func TestAnUnknownOpIsAUsageError(t *testing.T) {
	_, sock := startDaemon(t, Config{})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodGet, "/v"+APIVersion+"/nonsense", nil))
	refused := rawRefusal(t, resp, body, http.StatusNotFound)
	if refused.Code != ErrorNotFound || refused.ExitCode != exitcode.UsageConfigError {
		t.Fatalf("unknown route = %+v, want %q and a usage error", refused, ErrorNotFound)
	}
}

func TestConnectWithoutASpecIsAUsageError(t *testing.T) {
	_, sock := startDaemon(t, Config{})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v"+APIVersion+"/tunnels", nil))
	refused := rawRefusal(t, resp, body, http.StatusBadRequest)
	if refused.Code != ErrorBadRequest || refused.ExitCode != exitcode.UsageConfigError {
		t.Fatalf("connect without a spec = %+v, want %q and a usage error", refused, ErrorBadRequest)
	}
}

// --- attached vs detached lifetime ------------------------------------------

func TestAnAttachedTunnelDiesWithItsClient(t *testing.T) {
	// The whole point of the attached mode: the tunnel lives exactly as long
	// as the connection that opened it. Ctrl-C, a closed terminal window and
	// `kill -9` all reach the daemon as the same event — this connection
	// ended — so there is one teardown path rather than three that differ in
	// whichever case nobody tested.
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Connect(ctx, sock)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	spec := testSpec("demo")
	spec.Detach = false
	// openAttached fails the test if the connect came back without the stream
	// that holds the tunnel: the client has to stay on the line.
	_, att := openAttached(t, c, spec)

	// Confirm it is really there before taking the client away.
	probe := dialTest(t, sock)
	if ps := tunnels(t, probe); len(ps) != 1 {
		t.Fatalf("ps sees %d tunnels while attached, want 1", len(ps))
	}

	// Closing the stream is the only thing that ends the connection holding
	// the tunnel: the request's context stays live, and Client.Close only
	// drops idle connections.
	_ = att.Close()
	_ = c.Close()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ps, err := probe.Tunnels(testCtx(t))
		if err == nil && len(ps) == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the tunnel outlived the client that was attached to it")
}

func TestADetachedTunnelOutlivesItsClient(t *testing.T) {
	// C-1: a connection is long-lived and must survive the invoking shell.
	// This is the half that `-d` buys, and the half an attached tunnel
	// deliberately does not have.
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	c, err := Connect(ctx, sock)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	spec := testSpec("demo")
	spec.Detach = true
	info, att, err := c.OpenTunnel(ctx, *spec)
	if err != nil {
		t.Fatalf("connect: info=%+v err=%v", info, err)
	}
	if att != nil {
		_ = att.Close()
		t.Fatal("a detached connect left the exchange open; the client has nothing left to wait for")
	}
	_ = c.Close()
	cancel()

	probe := dialTest(t, sock)
	time.Sleep(500 * time.Millisecond)
	ps := tunnels(t, probe)
	if len(ps) != 1 {
		t.Fatalf("ps sees %d tunnels after the client exited, want 1", len(ps))
	}
	if !ps[0].Detached {
		t.Fatal("the surviving tunnel does not report itself as detached")
	}
}

func TestAnAttachedTunnelBlocksASecondConnect(t *testing.T) {
	// The amendment is explicit: both modes count as running instances, and
	// two terminals must never end up fighting over one connection. This holds
	// only because an attached tunnel is registered with the daemon like any
	// other -- had the CLI kept it in its own process, the daemon would have
	// had nothing to reject against.
	_, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})

	held := dialTest(t, sock)
	spec := testSpec("demo")
	spec.Detach = false
	openAttached(t, held, spec)

	second := dialTest(t, sock)
	_, refused := openTunnel(t, second, testSpec("demo"))
	if refused == nil {
		t.Fatal("a second connect took a connection that was already attached elsewhere")
	}
	if refused.ExitCode != exitcode.UsageConfigError {
		t.Fatalf("exit code = %d, want %d", refused.ExitCode, exitcode.UsageConfigError)
	}
}

func TestPsReportsWhichModeATunnelIsIn(t *testing.T) {
	// An attached tunnel disappears when its terminal does. A reader deciding
	// whether they can close a window needs that answer from `ps`, and it is
	// not derivable from the state.
	_, sock := startDaemon(t, Config{Dial: dialConnects("x", "x.tunnel.example.com")})
	c := dialTest(t, sock)

	det := testSpec("detached-one")
	det.Detach = true
	mustOpen(t, c, det)

	att := dialTest(t, sock)
	a := testSpec("attached-one")
	a.Detach = false
	openAttached(t, att, a)

	got := map[string]bool{}
	for _, r := range tunnels(t, c) {
		got[r.Name] = r.Detached
	}
	if got["detached-one"] != true {
		t.Errorf("detached-one reports Detached=%v, want true", got["detached-one"])
	}
	if got["attached-one"] != false {
		t.Errorf("attached-one reports Detached=%v, want false", got["attached-one"])
	}
}

func TestAFailedTunnelCarriesTheReasonCode(t *testing.T) {
	// CD-036's exit codes are coarser than the advice: a refused prefix and a
	// tunnel closed from the console are both 5. The CLI picks its corrective
	// hint from this code so it does not have to re-parse the error text the
	// daemon already classified (CN-054).
	_, sock := startDaemon(t, Config{Dial: dialFails(errAuth)})
	c := dialTest(t, sock)
	tun, _ := connectReply(t, c, testSpec("demo"))
	if tun == nil || tun.ReasonCode != string(failure.CodeAuth) {
		t.Fatalf("tunnel = %+v, want reason code %q", tun, failure.CodeAuth)
	}
}

func TestATunnelWhoseKeyALoginReplacedAndRevokedMovesToTheNewKey(t *testing.T) {
	// `login` revokes the key it replaces, and revocation closes the channels
	// that key holds (ID-034) with a reason the client treats as terminal.
	// The tunnel was not revoked, though -- its key was replaced -- so it
	// reconnects with the key now in the file instead of ending.
	dir := storedCredentialHome(t)
	store := devicekey.NewStore(dir)
	approvedKey(t, store, "work", "k1")

	revoke := make(chan struct{})
	var mu sync.Mutex
	var presented []string
	dial := func(ctx context.Context, opts client.ConnectOptions) error {
		mu.Lock()
		presented = append(presented, opts.DeviceKey.KeyID)
		first := len(presented) == 1
		mu.Unlock()
		opts.OnEstablished(client.Established{Requested: opts.RequestedPrefix, Allocated: "demo", PublicHost: "demo.tunnel.example.com"})
		if first {
			select {
			case <-revoke:
				return client.ErrRevoked
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}
	_, sock := startDaemon(t, Config{Dial: dial})
	c := dialTest(t, sock)
	mustOpen(t, c, stored(testSpec("demo")))

	approvedKey(t, store, "work", "k2") // the login saves its key, then revokes k1
	close(revoke)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(presented)
		mu.Unlock()
		ps := tunnels(t, c)
		if n == 2 && len(ps) == 1 && ps[0].State == StateConnected {
			mu.Lock()
			defer mu.Unlock()
			if presented[1] != "k2" {
				t.Fatalf("keys presented = %v, want the reconnect to present k2", presented)
			}
			return
		}
		if len(ps) == 1 && ps[0].State == StateFailed {
			t.Fatalf("the tunnel ended on its replaced key's revocation: %s", ps[0].Reason)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the tunnel never reconnected with the key that replaced the revoked one")
}

func TestATunnelWhoseKeyWasRevokedAndNotReplacedFails(t *testing.T) {
	// ID-035: a revoked credential is terminal. Only a replacement in the key
	// file changes that.
	dir := storedCredentialHome(t)
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	_, sock := startDaemon(t, Config{Dial: dialFails(client.ErrRevoked)})
	c := dialTest(t, sock)

	tun, _ := connectReply(t, c, stored(testSpec("demo")))
	if tun == nil || tun.State != StateFailed || tun.ReasonCode != string(failure.CodeRevoked) {
		t.Fatalf("tunnel = %+v, want failed with reason code %q", tun, failure.CodeRevoked)
	}
}

func TestATunnelReportsWhichCredentialItPresents(t *testing.T) {
	// A refused credential has a different fix for each kind: `login`
	// replaces a device key, and does nothing for the API key in
	// QALUM_TOKEN (AUTH-004, AUTH-095). The `ps` rendering the row is not
	// the command that opened the tunnel, so the daemon has to say which.
	dir := storedCredentialHome(t)
	approvedKey(t, devicekey.NewStore(dir), "work", "k1")
	_, sock := startDaemon(t, Config{Dial: dialFails(client.ErrRevoked)})
	c := dialTest(t, sock)

	apiKey := testSpec("ci")
	device := stored(testSpec("demo"))
	want := map[string]string{"ci": CredentialToken, "demo": CredentialDeviceKey}

	for _, spec := range []*TunnelSpec{apiKey, device} {
		tun, _ := connectReply(t, c, spec)
		if tun == nil || tun.Credential != want[spec.Name] {
			t.Errorf("%s: connect reply = %+v, want credential %q", spec.Name, tun, want[spec.Name])
		}
	}
	ps := tunnels(t, c)
	if len(ps) != 2 {
		t.Fatalf("ps = %+v, want two rows", ps)
	}
	for _, row := range ps {
		if row.Credential != want[row.Name] {
			t.Errorf("%s: ps credential = %q, want %q", row.Name, row.Credential, want[row.Name])
		}
	}
}

func TestATunnelReportsWhetherItAcceptedARandomPrefix(t *testing.T) {
	// CD-009: --random fixes a refused prefix only when it was not already in
	// effect. The `ps` rendering the row is not the command that opened the
	// tunnel, so the daemon has to say which it was.
	_, sock := startDaemon(t, Config{Dial: dialFails(client.ErrRevoked)})
	c := dialTest(t, sock)

	random := testSpec("random")
	random.AcceptRandom = true
	exact := testSpec("exact")
	want := map[string]bool{"random": true, "exact": false}

	for _, spec := range []*TunnelSpec{random, exact} {
		tun, _ := connectReply(t, c, spec)
		if tun == nil || tun.AcceptRandom == nil || *tun.AcceptRandom != want[spec.Name] {
			t.Errorf("%s: connect reply = %+v, want accept_random %v", spec.Name, tun, want[spec.Name])
		}
	}
	ps := tunnels(t, c)
	if len(ps) != 2 {
		t.Fatalf("ps = %+v, want two rows", ps)
	}
	for _, row := range ps {
		if row.AcceptRandom == nil || *row.AcceptRandom != want[row.Name] {
			t.Errorf("%s: ps accept_random = %v, want %v", row.Name, row.AcceptRandom, want[row.Name])
		}
	}
}

func TestATunnelReportsThatTheServerMakesNoSubstitute(t *testing.T) {
	// HM-011: the server refused the prefix and said it makes no substitute.
	// `ps` gives different advice for that, and it is not the command that
	// opened the tunnel, so the daemon has to carry the statement. A plain
	// refusal does not carry it.
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{client.ErrNoSubstitute, true},
		{errors.New("client: prefix refused by server"), false},
	} {
		_, sock := startDaemon(t, Config{Dial: dialFails(tc.err)})
		c := dialTest(t, sock)
		tun, _ := connectReply(t, c, testSpec("dup"))
		if tun == nil || tun.State != StateFailed || tun.ReasonCode != string(failure.CodePrefixRefused) {
			t.Fatalf("%v: tunnel = %+v, want failed with reason code %q", tc.err, tun, failure.CodePrefixRefused)
		}
		if tun.NoSubstitute != tc.want {
			t.Errorf("%v: connect reply no_substitute = %v, want %v", tc.err, tun.NoSubstitute, tc.want)
		}
		ps := tunnels(t, c)
		if len(ps) != 1 || ps[0].NoSubstitute != tc.want {
			t.Errorf("%v: ps = %+v, want one row with no_substitute %v", tc.err, ps, tc.want)
		}
	}
}

// approvedKey writes a key for server as a completed login would.
// storedCredentialHome is a config home the way `qalum login work` leaves
// it: the server "work" in the user config, and an empty key store the
// test fills. It returns the key directory the daemon looks in (CD-118).
func storedCredentialHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	return credential.KeyDir()
}

// stored makes spec present the stored credential for its server.
func stored(spec *TunnelSpec) *TunnelSpec {
	spec.Credential = &CredentialSpec{Kind: CredentialStored}
	return spec
}
