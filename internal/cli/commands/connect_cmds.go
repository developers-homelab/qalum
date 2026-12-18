package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/connect"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/failure"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
	"github.com/spf13/cobra"
)

// flagNoCheck opens a connection without first refusing a service port
// nothing listens on (daemon.ChecksServicePort).
const flagNoCheck = "no-check"

// newConnectCmd implements `qalum connect <name>`.
//
// Both modes hand the tunnel to the daemon; only the CLI's own lifetime
// differs. Attached (the default) stays on the line and the tunnel ends with
// it; `-d` reports the outcome and exits, leaving the tunnel running. The
// daemon owning both is what lets `ps` list either, and what makes it
// impossible for two terminals to open the same connection at once.
//
// Whether a connection detaches is a property of the connection
// (`config connection ... --detach`), not of how it was invoked: a connection
// that exists to stay up should not depend on the caller remembering a flag.
// `-d` adds detaching for one run; it cannot take it away.
func newConnectCmd() *cobra.Command {
	var jsonOut bool
	var detach bool
	var randomFallback string
	var acceptRandom, refuseRandom bool
	var inspectOn bool
	var noCheck bool
	c := &cobra.Command{
		Use:   "connect [name]",
		Short: "Open a tunnel",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return usageError("connect <name>")
			}
			// Invariant 1: given nothing, connect is the interactive form and
			// asks which saved connection to open.
			args, err := argsOrAsk(cmd, args, usageError("connect <name>"), chooseConnectionToOpen)
			if err != nil {
				return err
			}
			name := args[0]
			// CD-090: names are read through the working directory's local config
			// config as well as the user's own.
			eff, err := loadEffective()
			if err != nil {
				return err
			}
			s := eff.State
			conn, quick, err := resolveConnect(cmd, s, name)
			if err != nil {
				return err
			}
			// CD-094, CD-096: an automatic port's settings are checked before
			// anything else is done with the connection.
			autoAt, isAuto, err := conn.AutoFor()
			if err != nil {
				return autoConfigErr(err, conn)
			}
			// A connection names no server; this run chooses one (CD-091).
			serverArg, _ := cmd.Flags().GetString("server")
			serverName, err := runServerName(cmd, eff, serverArg)
			if err != nil {
				return err
			}
			srv, ok := s.FindServer(serverName)
			if !ok {
				return errors.New(tr("connect.serverNotConfigured", "Name", quoted(serverName)))
			}
			// AUTH-001: one of the two tunnel credentials. Resolved here in
			// the CLI and not in the daemon, because QALUM_TOKEN belongs to
			// this invocation's environment, and the daemon may have been
			// started by an earlier one.
			cred, cerr := resolveCredential(s, srv.Name)
			if cerr != nil {
				// CD-036: 3 is "authentication failed", and having nothing to
				// authenticate with is that. `admin` already exited 3 for this
				// state while `connect` exited the unspecified 1 -- two
				// answers to the same question, from the same machine, a
				// second apart.
				return exitErr{msg: cerr.Error(), code: exitcode.AuthFailed}
			}
			tok := cred.Token
			// CD-009 documents a pair. --random accepts a substituted
			// `<requested>-<random>` prefix; --no-random refuses and fails.
			// They contradict each other, so giving both is a usage error
			// rather than a silent last-one-wins.
			if acceptRandom && refuseRandom {
				return usageError(tr("connect.randomExclusive"))
			}
			// What a quick start would keep is the connection as the flags
			// described it -- not the server this run chose, which is the
			// run's, nor its --random choice or -d.
			toSave := conn
			switch {
			case refuseRandom:
				conn.RandomFallback = "reject"
			case acceptRandom:
				conn.RandomFallback = "accept"
			case randomFallback != "":
				conn.RandomFallback = randomFallback
			}

			// The connection's own setting and the flag are additive. There is
			// deliberately no way to attach to a connection configured to
			// detach: the setting says this tunnel is meant to outlive a
			// terminal, and a flag that quietly made it mortal again would
			// undo the reason for having the setting.
			// --inspect adds recording for this run, like -d adds detaching
			// (CD-100); the connection's own setting cannot be turned off
			// here, and does not need to be: it is off unless set.
			inspectView := ""
			switch {
			case inspectOn:
				conn.Inspect, inspectView = true, connect.InspectOn
			case conn.Inspect && eff.ConnectionFromLocal(name):
				// CD-104: a cloned repository can turn recording on; the
				// block says so, so it is never on unseen.
				inspectView = connect.InspectFromLocal
			case conn.Inspect:
				inspectView = connect.InspectOn
			}
			// Whether a closed service port is refused before the tunnel
			// opens: yes for a connection of the local config and for one
			// given by flags here, unless --no-check; never for one of the
			// user config, which answers once its service starts.
			checkPort := daemon.ChecksServicePort(quick || eff.ConnectionFromLocal(name), noCheck)
			afterUp := func() {
				if quick {
					offerSave(cmd, toSave, jsonOut)
				}
			}
			// CD-095: the port of the server started under the root, found now. From
			// here on the connection is an ordinary one to that port, and the
			// daemon keeps it true (CD-098).
			var auto *daemon.AutoSpec
			if isAuto {
				spec, found, err := resolveAutoPort(cmd, conn, autoAt, eff.LocalFile, jsonOut)
				if err != nil {
					return autoFailed(jsonOut, conn.Name, err)
				}
				conn.ServicePort, conn.ServiceHost, auto = found.Port, found.Host, spec
			}
			// A saved connection opened with the stored credential is opened
			// by name, from this directory: the daemon resolves it with this
			// code (the local config, the overrides, the automatic port the
			// pid names) and is what opens it. A quick start is described in
			// full by the flags, and an API key from this environment is
			// this command's to send (CD-118); both go as POST /tunnels.
			var named *namedOpen
			if !quick && tok == "" {
				named = namedOpenFor(cmd, conn, eff, auto, jsonOut, conn.Detach || detach, noCheck,
					randomOverride(refuseRandom, acceptRandom, randomFallback), inspectOn)
			}
			os.Exit(runConnect(cmd.Context(), conn, srv, tok, jsonOut, conn.Detach || detach, checkPort, auto, inspectView, afterUp, named))
			return nil
		},
	}
	c.Flags().BoolVar(&jsonOut, "json", false, "emit NDJSON events")
	c.Flags().BoolVarP(&detach, "detach", "d", false,
		"run in the background; the tunnel outlives this command")
	c.Flags().StringVar(&randomFallback, "random-fallback", "", "override config.randomFallback (accept|reject)")
	c.Flags().BoolVar(&acceptRandom, "random", false, "accept a substituted <requested>-<random> prefix (CD-009)")
	c.Flags().BoolVar(&refuseRandom, "no-random", false, "fail rather than accept a substituted prefix (CD-009)")
	c.Flags().BoolVar(&inspectOn, "inspect", false, "record this tunnel's requests for qalum inspect")
	c.Flags().BoolVar(&noCheck, flagNoCheck, false,
		"open even if nothing listens on the service port yet (a connection of the user config always does)")
	addConnectOverrideFlags(c)
	return c
}

// warnProtocolMismatch implements CD-042's second half: the FIRST connect
// attempt must name a protocol mismatch and the corrective command, exactly as
// doctor does.
//
// Only doctor did. connect went straight to the daemon and printed the
// ordinary established block, so the user got a tunnel whose every request
// fails on a TLS handshake or on HTTP parsing binary -- the raw symptom the
// requirement exists to translate. The probe is doctor's own, so both say the
// same sentence rather than two descriptions of one fault.
//
// It warns and continues: CD-042 requires the mismatch to be named, not the
// connection to be refused, and the probe can only see a port that is
// listening right now.
func warnProtocolMismatch(w io.Writer, conn config.ConnectionEntry) {
	r, ok := doctorProtocolCheck("connection:"+conn.Name, conn)
	if !ok || r.Status != "fail" {
		return
	}
	fmt.Fprintf(w, "✗  %s\n\n", r.Message)
}

// runConnect performs the §5.1 sequence: reach the daemon, starting one if
// needed, send the request, wait for the first outcome, and report it. With
// detach it then exits; without, it stays on the line until the user ends it.
//
// afterUp runs once the tunnel is established, before the command detaches or
// settles in to stream. It is where a quick start offers to be saved.
func runConnect(ctx context.Context, conn config.ConnectionEntry, srv config.ServerEntry, tok string, jsonOut, detach, checkPort bool, auto *daemon.AutoSpec, inspectView string, afterUp func(), named *namedOpen) int {
	// An explicit token from the caller means the environment named it, and
	// that wins over the stored key (AUTH-095). Otherwise the daemon uses the
	// key stored for this server, which it looks up itself (CD-118): the key
	// never crosses the socket, and the lookup has one implementation, which
	// every client of the daemon shares.
	cred := &daemon.CredentialSpec{Kind: daemon.CredentialStored}
	credKind := daemon.CredentialDeviceKey
	if tok != "" {
		cred = &daemon.CredentialSpec{Kind: daemon.CredentialToken, Token: tok, ServerHost: srv.Host}
		credKind = daemon.CredentialToken
	}
	if ctx == nil {
		ctx = context.Background()
	}
	emit := newEventEmitter(jsonOut)

	// CD-041: the local port is a probe, no server contact needed. CD-036
	// reserves exit 6 for it.
	//
	// Nothing returned that code. `connect` went straight to the daemon, and a
	// tunnel to a port with nothing behind it printed the ordinary established
	// block -- "connected", a public URL, and the warning that the upstream is
	// now publicly reachable -- then exited 0. Every request through it
	// answered 502, and a script gating on the exit code saw success.
	//
	// Only when checkPort says so: a connection of the user config, or one
	// run with --no-check, opens before its service is up and answers once
	// it is.
	if checkPort {
		if err := checkUpstreamListening(conn); err != nil {
			return failConnect(emit, jsonOut, conn.Name, err, exitcode.LocalPortNotListen, "")
		}
	}

	if !jsonOut {
		warnProtocolMismatch(os.Stderr, conn)
		warnUpstreamExposure(ctx, os.Stderr, conn)
	}

	emit(connect.Event{Event: "state", Name: conn.Name, State: connect.StateConnecting})

	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		return failConnect(emit, jsonOut, conn.Name, err, exitcode.DaemonStartFailed, "")
	}
	c, err := daemon.ConnectOrSpawn(ctx, sock)
	if err != nil {
		var ve *daemon.VersionError
		if errors.Is(err, daemon.ErrLegacyDaemon) || errors.As(err, &ve) {
			// A daemon from another release holds this config home. It is
			// running, so nothing failed to start: it has to be replaced,
			// and that closes its tunnels, which is the user's call. One from
			// 0.6.0 or earlier cannot be stopped by this CLI at all.
			hint := tr("hint.restartDaemon")
			if errors.Is(err, daemon.ErrLegacyDaemon) {
				hint = tr("hint.endLegacyDaemon")
			}
			if !jsonOut {
				err = errors.New(tr("daemon.legacy"))
			}
			return failConnect(emit, jsonOut, conn.Name, err, exitcode.Unspecified, hint)
		}
		if !jsonOut && errors.Is(err, daemon.ErrDaemonBusy) {
			// A daemon holds the socket and kept not answering; the wording is
			// the user's language. --json keeps the daemon package's reason.
			err = errors.New(tr("daemon.busy", "Sock", sock))
		}
		return failConnect(emit, jsonOut, conn.Name, err, exitcode.DaemonStartFailed,
			tr("hint.checkDaemon"))
	}
	// A cancelled foreground command closes the HTTP request that holds
	// its tunnel, including any replacement after a daemon restart.
	if !detach {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
	}

	spec := &daemon.TunnelSpec{
		Name:             conn.Name,
		Server:           srv.Name,
		Credential:       cred,
		App:              conn.App,
		AcceptRandom:     conn.RandomFallback == "accept",
		ServiceHost:      conn.ServiceHost,
		ServicePort:      conn.ServicePort,
		ServiceProtocol:  conn.ServiceProtocol,
		ServiceSNI:       conn.ServiceSNI,
		ServiceTLSVerify: conn.ServiceTLSVerify,
		Detach:           detach,
		Auto:             auto,
		Inspect: &daemon.InspectSpec{
			Enabled:    conn.Inspect,
			MaxEntries: conn.InspectMaxEntries,
			MaxBytes:   int64(conn.InspectMaxMB) << 20,
		},
	}
	interrupted := func() int {
		if !jsonOut {
			fmt.Fprintf(os.Stderr, "\n  %s %s\n", markDot, tr("connect.closing", "Name", conn.Name))
		}
		emit(connect.Event{Event: "state", Name: conn.Name, State: connect.StateStopped})
		return exitcode.SIGINT
	}
	openFailed := func(err error) int {
		if !detach && ctx.Err() != nil {
			return interrupted()
		}
		var refused *daemon.APIError
		var choice exitErr
		if errors.As(err, &choice) {
			// An automatic port's candidates changed since this command
			// looked, and nobody chose among them (CD-095).
			return failConnect(emit, jsonOut, conn.Name, choice, choice.code, "")
		}
		if !errors.As(err, &refused) {
			return failConnect(emit, jsonOut, conn.Name, err, exitcode.DaemonStartFailed, "")
		}
		// The credential is the one this command handed over, not the one the
		// daemon's row reports: a daemon from an older build leaves that
		// field empty, and this command knows regardless.
		return reportNotConnected(emit, jsonOut, conn, srv, credKind, refused)
	}
	// Only the foreground client keeps an API key across restarts. Open
	// each generation with the same options and release its stream and
	// client before waiting for the next daemon.
	for {
		t, att, err := openConnectTunnel(ctx, c, *spec, named)
		if err != nil {
			_ = c.Close()
			return openFailed(err)
		}
		emit(connect.Event{
			Event: "tunnel_established", Name: t.Name,
			Requested: t.Requested, Allocated: t.Allocated,
			Public: t.Public, Local: t.Local,
			State: connect.StateConnected,
		})
		if !jsonOut {
			connect.PrintEstablished(os.Stderr, connect.EstablishedView{
				ServerName: srv.Name,
				ServerHost: srv.Host,
				Requested:  t.Requested,
				Allocated:  t.Allocated,
				Public:     t.Public,
				Protocol:   conn.ServiceProtocol,
				Local:      t.Local,
				Detached:   detach,
				Auto:       autoView(auto, conn.ServiceHost),
				Name:       conn.Name,
				Inspect:    inspectView,
			})
		}
		if afterUp != nil {
			afterUp()
			afterUp = nil
		}
		if detach {
			_ = c.Close()
			return exitcode.Success
		}
		end, err := holdAttached(att, emit, jsonOut, conn.Name)
		_ = att.Close()
		_ = c.Close()
		if ctx.Err() != nil {
			return interrupted()
		}
		if err != nil {
			if !jsonOut {
				fmt.Fprintf(os.Stderr, "%s %s\n", markFail, tr("connect.daemonClosed"))
			}
			return exitcode.Unspecified
		}
		if !end.Shutdown || !end.Restarting {
			return finalAttachedOutcome(emit, jsonOut, conn.Name, end)
		}
		emit(connect.Event{Event: "state", Name: conn.Name, State: connect.StateReconnecting})
		if !jsonOut {
			fmt.Fprintf(os.Stderr, "\n  %s %s\n", markDot, tr("connect.daemonRestarting", "Name", conn.Name))
		}
		// The old listener closed before the restart signal. Waiting to
		// observe a gap here could miss a fast replacement entirely.
		c, err = awaitNewDaemon(ctx, sock, 5*time.Second)
		if err != nil {
			return openFailed(err)
		}
	}
}

// awaitNewDaemon reaches the daemon a `daemon restart` is starting, and
// starts one only when none has come within timeout (a restart asked for
// over the API, by a client that starts nothing). It waits first because a
// daemon started from here is a child of this attached command, and whatever
// ends this command's process tree -- a terminal closing it, a job object,
// a supervisor -- would end the daemon and every tunnel in it with it.
// CD-010 keeps it one daemon either way.
func awaitNewDaemon(ctx context.Context, sock string, timeout time.Duration) (*daemon.Client, error) {
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c, err := daemon.Connect(ctx, sock)
		if err == nil {
			return c, nil
		}
		if !errors.Is(err, daemon.ErrNoDaemon) && !errors.Is(err, daemon.ErrDaemonBusy) {
			return nil, err
		}
		if !time.Now().Before(deadline) {
			return daemon.ConnectOrSpawn(ctx, sock)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// holdAttached reads one daemon's stream. The request context ends the
// read on Ctrl-C. Only an explicit restart message authorizes reopening.
func holdAttached(att *daemon.Attachment, emit func(connect.Event), jsonOut bool, name string) (daemon.ConnectEnd, error) {
	for {
		msg, err := att.Next()
		if err != nil {
			return daemon.ConnectEnd{}, err
		}
		if msg.End != nil {
			return *msg.End, nil
		}
		if msg.Log != nil {
			if jsonOut {
				emit(connect.Event{Event: "log", Name: name, Reason: msg.Log.Text})
			} else {
				fmt.Fprintf(os.Stderr, "%s  %s\n", msg.Log.Ts, msg.Log.Text)
			}
		}
	}
}

// finalAttachedOutcome reports a tunnel that ended underneath an attached
// client — a terminal failure, or the daemon shutting down.
func finalAttachedOutcome(emit func(connect.Event), jsonOut bool, name string, end daemon.ConnectEnd) int {
	if end.Shutdown {
		emit(connect.Event{Event: "state", Name: name, State: connect.StateStopped})
		if !jsonOut {
			fmt.Fprintf(os.Stderr, "\n  %s %s\n", markDot, tr("connect.daemonStopped", "Name", name))
		}
		return exitcode.Success
	}
	code := end.ExitCode
	if code == 0 {
		code = exitcode.TunnelFailed
	}
	reason := end.Error
	if reason == "" {
		reason = tr("connect.tunnelEnded")
	}
	emit(connect.Event{
		Event: "failed", Name: name, Reason: reason, State: connect.StateFailed,
		Retryable: code == exitcode.ServerUnreachable,
	})
	if !jsonOut {
		fmt.Fprintf(os.Stderr, "\n%s %s\n", markFail, reason)
	}
	return code
}

// reportNotConnected renders an outcome that is not a live tunnel. CD-021: a
// tunnel the daemon is still retrying is a different kind of thing from one
// that is dead, and has to read differently — saying only "failed" would send
// the user to fix a credential when the daemon is seconds from reconnecting.
func reportNotConnected(emit func(connect.Event), jsonOut bool, conn config.ConnectionEntry, srv config.ServerEntry, credential string, refused *daemon.APIError) int {
	code := refused.ExitCode
	if code == 0 {
		code = exitcode.TunnelFailed
	}
	t := refused.Tunnel
	reason := refused.Message
	switch refused.Code {
	case daemon.ErrorNotConnected:
		if t != nil {
			// The tunnel's own reason, which may be empty; the daemon's
			// sentence for an empty one is English, and this command has its
			// own.
			reason = t.Reason
		}
	// The stored credential, as the daemon found it. This command checked
	// first and would have said so itself; these come from the state changing
	// in between -- a logout in another terminal -- and say the same thing.
	case daemon.ErrorNotLoggedIn:
		reason = tr("connect.noApprovedKey", "Server", quoted(srv.Name))
	case daemon.ErrorNoCredential:
		reason = tr("connect.noCredential", "Server", quoted(srv.Name)) + " (" + tr("connect.noCredentialHint") + ")"
	case daemon.ErrorServerNotFound:
		reason = tr("connect.serverNotConfigured", "Name", quoted(srv.Name))
	// Opened by name, the daemon looks again (POST
	// /connections/{name}/connect): what this command checked first may have
	// changed since, and is said in the words it would have used.
	case daemon.ErrorLocalPortNotListening:
		reason = tr("doctor.port.none", "Addr", upstreamAddr(conn))
	case daemon.ErrorConnectionNotFound:
		reason = tr("connect.connectionNotConfigured", "Name", quoted(conn.Name))
	}
	if reason == "" {
		reason = tr("connect.notUp")
	}
	if !jsonOut && refused.Code == daemon.ErrorAlreadyRunning && t != nil {
		// Q-1: refused, because this name already has a live tunnel. Tunnel
		// is THAT tunnel, so its state is checked first: one that happened to
		// be reconnecting used to fall into the branch below and be reported
		// as this command's own tunnel retrying. --json keeps its events as
		// they were.
		return failConnect(emit, jsonOut, conn.Name, errors.New(alreadyRunning(*t)), code, "")
	}
	if t != nil && string(t.State) == string(connect.StateReconnecting) {
		emit(connect.Event{
			Event: "state", Name: t.Name, State: connect.StateReconnecting,
			Reason: reason, Retryable: true, Attempt: t.Attempt, NextInMs: t.NextInMs,
		})
		if !jsonOut {
			fmt.Fprintf(os.Stderr, "\n  %s %s\n", markWarn, reason)
			fmt.Fprintf(os.Stderr, "\n  %s\n\n", tr("connect.retrying",
				"Dot", markDot, "Attempt", t.Attempt))
		}
		return code
	}
	rc := failure.CodeUnknown
	noSubstitute := false
	if t != nil {
		rc = failure.Code(t.ReasonCode)
		noSubstitute = t.NoSubstitute
	}
	return failConnect(emit, jsonOut, conn.Name, fmt.Errorf("%s", reason), code,
		connectHint(rc, code, srv.Name, credential, conn, noSubstitute))
}

// alreadyRunning words the Q-1 refusal in the user's language, with the state
// the existing tunnel is actually in. The daemon's sentence said "already
// connected" for a tunnel that may be connecting or reconnecting, and it was
// English beside a catalogue that is not.
func alreadyRunning(t daemon.TunnelInfo) string {
	return tr("connect.alreadyRunning", "Name", quoted(t.Name),
		"State", psStatus(t)+" "+markDot+" "+psMode(t), "Bare", t.Name)
}

// failConnect reports a failure in both renderings.
func failConnect(emit func(connect.Event), jsonOut bool, name string, err error, code int, hint string) int {
	emit(connect.Event{
		Event: "failed", Name: name, Reason: err.Error(),
		State: connect.StateFailed,
		// CD-035: retryable is on every failure event, and it has to be the
		// truth rather than a default.
		Retryable: code == exitcode.ServerUnreachable,
	})
	if !jsonOut {
		// A localized headline names the KIND of failure; the detail from the
		// server and the corrective command stay verbatim, because a hint is a
		// command to type and translating it would make it untypeable.
		if head := failureHeadline(code); head != "" {
			fmt.Fprintf(os.Stderr, "%s %s\n", markFail, head)
			fmt.Fprintf(os.Stderr, "  %s\n", err.Error())
		} else {
			fmt.Fprintf(os.Stderr, "%s %s\n", markFail, err.Error())
		}
		if hint != "" {
			fmt.Fprintf(os.Stderr, "\n  %s\n", hint)
		}
	}
	return code
}

// failureHeadline is the localized one-line summary of a failure kind, or empty
// where the catalogue has nothing for it and the raw error stands alone.
//
// These two messages sat in all three catalogues from the start with nothing
// emitting them, so `--lang ja` printed English on the path a user is most
// likely to be reading carefully.
func failureHeadline(code int) string {
	var key string
	switch code {
	case exitcode.AuthFailed:
		key = "connect.failed.auth"
	case exitcode.ServerUnreachable:
		key = "connect.failed.unreachable"
	default:
		return ""
	}
	if msg := i18n.Localize(displayLang(), key, nil); msg != key {
		return msg
	}
	return ""
}

// connectHint names the command that addresses this failure, or nothing when
// the CLI cannot tell which one would. Advice that does not fit the failure is
// worse than none: it sends the user to change something that was never wrong.
//
// It reads the daemon's classification rather than the exit code alone,
// because the exit code cannot tell a refused prefix from a tunnel somebody
// closed from the console -- both are 5, and only one of them is about the
// name. credential is what the tunnel presented (daemon.CredentialDeviceKey or
// daemon.CredentialToken): a refused API key is not fixed by `login`.
// noSubstitute is the server's statement, on a refused prefix, that it makes
// no substitute (HM-011).
func connectHint(rc failure.Code, code int, serverName, credential string, conn config.ConnectionEntry, noSubstitute bool) string {
	switch rc {
	case failure.CodeClosedByOwner:
		// CN-054: somebody closed this on purpose, and the credential and the
		// name are both fine.
		return tr("hint.closedFromConsole")
	case failure.CodeRevoked:
		if credential == daemon.CredentialToken {
			return tr("hint.revokedApiKey")
		}
		return tr("hint.revoked", "Server", serverName)
	case failure.CodeProtocolMismatch:
		// Neither the name nor the credential is wrong: the two binaries
		// are different releases across a wire protocol change.
		return tr("hint.protocolMismatch")
	}
	switch code {
	case exitcode.AuthFailed:
		// An API key is replaced in the console, never by `login` (psCredentialFix).
		if credential == daemon.CredentialToken {
			return tr("hint.apiKeyRejected")
		}
		return "qalum login " + serverName
	case exitcode.TunnelFailed:
		// CD-017: the server does not distinguish taken from reserved from
		// refused, and the client must not invent a distinction.
		//
		// A request that already accepted a substitute (CD-009) was refused
		// with --random in effect, so suggesting --random again sends the user
		// to a command that fails the same way. Where the server said why --
		// it makes no substitute (HM-011), a setting rather than a fact about
		// the prefix -- the hint relays that; a server that predates the
		// statement leaves only the rename.
		switch {
		case noSubstitute:
			return tr("hint.noSubstitute")
		case conn.RandomFallback == "accept":
			return tr("hint.tryAnotherNameOnly")
		}
		return tr("hint.tryAnotherName")
	case exitcode.ServerUnreachable:
		return "qalum doctor"
	case exitcode.LocalPortNotListen:
		return tr("hint.nothingListening", "Port", conn.ServicePort)
	case exitcode.DaemonStartFailed:
		return "qalum doctor"
	}
	return ""
}

// newEventEmitter returns the CD-034 NDJSON emitter, or a no-op when the human
// rendering is in use.
func newEventEmitter(jsonOut bool) func(connect.Event) {
	if !jsonOut {
		return func(connect.Event) {}
	}
	enc := json.NewEncoder(os.Stdout)
	return func(e connect.Event) {
		e.Ts = nowStamp()
		_ = enc.Encode(e)
	}
}

// nowStamp is the CD-034 event timestamp format.
func nowStamp() string { return time.Now().UTC().Format(time.RFC3339) }

// Output marks, matching the connect package's rendering.
const (
	markFail = "✗"
	markWarn = "⚠"
	markDot  = "·"
)

// warnUpstreamExposure states what is about to be exposed (CD-025, CD-027).
//
// Two facts, stated separately: the tunnel is publicly reachable, and the
// upstream is a machine other than this one. Blurring them into a single
// sentence loses the second, which is the one a user is least likely to have
// thought about -- and the link-local case gets a line of its own, because the
// consequence there is different in kind rather than in degree.
//
// CD-026: the judgement is on the address actually resolved, never on the
// string that was typed. `--service-host metadata.google.internal` resolves to
// 169.254.169.254, and a filter comparing strings would be bypassed by one
// line of configuration.
func warnUpstreamExposure(ctx context.Context, w io.Writer, conn config.ConnectionEntry) {
	if ctx == nil {
		ctx = context.Background()
	}
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	f := upstream.Classify(lookup, conn.ServiceHost)
	if !f.Warned() {
		return
	}
	fmt.Fprintf(w, "\n  %s\n", tr("upstream.reachability"))
	fmt.Fprintf(w, "  %s\n\n", f.Warning)
}

// Credential is what a connect will present (AUTH-001). Exactly one of the two
// fields is set.
type Credential struct {
	// DeviceKeyID names the stored key. Its private half never leaves this
	// machine; the daemon reads the key file itself.
	DeviceKeyID string
	// Token is the API key in QALUM_TOKEN (AUTH-004).
	Token string
	// KeyDir is where the key file lives, so the daemon looks where the CLI
	// wrote rather than re-deriving a config home a test may have moved.
	KeyDir string
}

// resolveCredential picks which of the two this connect will use.
//
// An explicitly exported credential wins over the key file. Both are this
// machine's, but one the user set on this invocation and the other is ambient
// state from some earlier `login` -- and AUTH-095 already makes the
// environment override what is stored. Without this rule, a machine whose
// device key had been revoked could not connect at all, however good the API
// key in QALUM_TOKEN was.
//
// Otherwise the device key wins, because its secret never crosses the wire.
func resolveCredential(state *config.State, server string) (Credential, error) {
	out := Credential{KeyDir: deviceKeyDir()}

	tok, terr := envToken(state).Get(server)
	if terr == nil {
		out.Token = tok
		return out, nil
	}

	keyID, kerr := credential.StoredKey(out.KeyDir, server)
	if kerr == nil {
		out.DeviceKeyID = keyID
		return out, nil
	}
	// A key that exists but has not been approved is not "no credential",
	// and telling the user to set QALUM_TOKEN sends them past the thing
	// that is actually wrong. `admin` already said this correctly; this path
	// said something else, with a different exit code, about the same state.
	if errors.Is(kerr, credential.ErrUnapprovedKey) {
		return out, errors.New(tr("connect.noApprovedKey", "Server", quoted(server)))
	}
	return out, fmt.Errorf("%s: %w (%s)", tr("connect.noCredential", "Server", quoted(server)),
		terr, tr("connect.noCredentialHint"))
}

// checkUpstreamListening reports whether anything accepts a connection on the
// connection's upstream address.
//
// It answers nil for a connection with no port to check, and for a service
// host this machine cannot resolve or reach for reasons other than a closed
// port: the check exists to catch "you forgot to start it", and refusing to
// connect because a LAN host is momentarily unreachable would be a worse
// failure than the one it prevents.
func checkUpstreamListening(conn config.ConnectionEntry) error {
	if conn.ServicePort == 0 {
		return nil
	}
	host := conn.ServiceHost
	if host == "" {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(conn.ServicePort))
	// Only a refusal is "closed". A name that does not resolve goes on, and
	// the exposure check that follows says so (upstream.unresolved).
	if state, _ := upstream.ProbePort(addr, 1500*time.Millisecond); state != upstream.PortClosed {
		return nil
	}
	return errors.New(tr("doctor.port.none", "Addr", addr))
}
