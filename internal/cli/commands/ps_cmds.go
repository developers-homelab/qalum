package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/diagnose"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/failure"
	"github.com/spf13/cobra"
	"golang.org/x/text/width"
)

// ps_cmds.go implements the C4 client UX commands: ps, disconnect, doctor.
//
// CD-016: ps shows REQUESTED and PUBLIC columns (what the user asked for vs
// what the server allocated).
// CD-034: --json supported by ps for CI.
// CD-040..043: doctor checks environment, daemon, per-server, static
// per-connection — non-zero on any failure, --json supported.

func newPsCmdImpl() *cobra.Command {
	var jsonOut, noHeader bool
	c := &cobra.Command{
		Use:   "ps",
		Short: "List running tunnels",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPs(cmd.Context(), jsonOut, noHeader)
		},
	}
	c.Flags().BoolVar(&jsonOut, "json", false, "emit JSON output")
	addNoHeaderFlag(c, &noHeader)
	return c
}

// runPs lists the tunnels the daemon is supervising. Invariant 1 keeps the two
// listings apart: `ps` shows running tunnels, `config connection list` shows
// configured ones. This used to print the configured connections under the
// `ps` header with an empty PUBLIC column, which answered a question nobody
// asked and hid the fact that nothing was running.
func runPs(ctx context.Context, jsonOut, noHeader bool) error {
	rows, running, err := psRows(ctx)
	if err != nil {
		return err
	}

	if jsonOut {
		// CD-033: a single JSON document, and an empty list is a document.
		b, mErr := json.MarshalIndent(rows, "", "  ")
		if mErr != nil {
			return mErr
		}
		fmt.Println(string(b))
		return nil
	}

	// The header goes out even with nothing to list: §6.1 fixes the columns,
	// and a caller piping ps into a script should see the same shape whether
	// or not a tunnel happens to be up.
	//
	// Widths come from the content. They used to be constants, so a connection
	// name one character longer than its column pushed every later column on
	// that row to the right -- in a table whose whole purpose is to be scanned
	// down a column.
	table := [][]string{}
	for _, r := range rows {
		public := r.Public
		if public == "" || r.State == daemon.StateFailed {
			// An em dash, as in §6.1: a tunnel that never allocated a prefix
			// has no public address, and a blank cell reads as a rendering
			// bug rather than as an answer. A failed one has none either --
			// the URL it used to serve leads nowhere now, and printing it made
			// a dead row look like a live tunnel. --json keeps the field, so a
			// script can still tell which address went away.
			public = "—"
		}
		table = append(table, []string{
			r.Name, r.Server, r.Requested, public, psLocal(r), psMode(r), psStatus(r),
		})
	}
	printTable(os.Stdout, tableHeader("table.name", "table.server", "table.requested",
		"table.public", "table.local", "table.mode", "table.status"), table, noHeader)
	switch {
	case !running:
		// CD-015: "not running", said as such, and for which config home. It
		// used to read exactly like a daemon with nothing open, so a shell
		// whose QALUM_CONFIG_HOME pointed elsewhere -- a different daemon
		// -- looked like a daemon that had lost its tunnels.
		fmt.Fprintln(os.Stderr, "\n"+tr("ps.noDaemon", "Home", psConfigHome()))
	case len(rows) == 0:
		fmt.Fprintln(os.Stderr, "\n"+tr("ps.empty"))
	}
	return nil
}

// psConfigHome is the config home this `ps` asked about, absolute: the daemon
// is found by a hash of exactly this path (SocketScope).
func psConfigHome() string {
	home, err := config.Home()
	if err != nil {
		return "?"
	}
	if abs, err := filepath.Abs(home); err == nil {
		return abs
	}
	return home
}

// psRows asks the daemon for its tunnels, and reports whether there was a
// daemon to ask. CD-015: `ps` never starts a daemon — answering a read-only
// question by starting a process is surprising, and it would make repeated
// `ps` a way to accumulate daemons.
func psRows(ctx context.Context) (rows []daemon.TunnelInfo, running bool, err error) {
	c, err := dialDaemon(ctx)
	if errors.Is(err, daemon.ErrNoDaemon) {
		// CD-015: not running is reported, and the exit code stays 0. It is
		// not an error for nothing to be running.
		return []daemon.TunnelInfo{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer c.Close()

	rows, err = c.Tunnels(ctx)
	if err != nil {
		return nil, true, daemonError(err)
	}
	return rows, true, nil
}

// psMode renders the MODE column: whether anything is holding this tunnel
// open. It is a column of its own rather than a word inside STATUS because it
// answers a different question -- STATUS says whether the tunnel is working,
// MODE says whether it will still be here when you close this terminal. An
// attached tunnel disappears with the command that opened it, and a reader
// scanning for "is my tunnel up" must not have to parse that out of a status
// string.
func psMode(r daemon.TunnelInfo) string {
	if r.Detached {
		return tr("ps.mode.detached")
	}
	return tr("ps.mode.attached")
}

// psStatus renders the STATUS column (§6.1). CD-021 is the whole point of this
// function: `reconnecting` shows an attempt count and a countdown, `failed`
// shows a failure marker and neither. They must not differ only in wording, or
// a dead tunnel reads as one still working on the problem.
func psStatus(r daemon.TunnelInfo) string {
	switch r.State {
	case daemon.StateConnected:
		if r.Waiting {
			// CD-098: up, and answering 503 until the service is back.
			return tr("ps.status.waitingService", "Dot", markDot)
		}
		if r.Requests > 0 {
			return tr("ps.status.connectedReqs", "Dot", markDot, "Count", r.Requests)
		}
		return tr("ps.status.connected")
	case daemon.StateConnecting:
		return tr("ps.status.connecting")
	case daemon.StateReconnecting:
		next := time.Duration(r.NextInMs) * time.Millisecond
		return tr("ps.status.reconnecting", "Dot", markDot, "Attempt", r.Attempt,
			"Next", next.Round(time.Second).String())
	case daemon.StateFailed:
		return markFail + " " + psFailure(r) + " " + markDot + " " + psFix(r)
	case daemon.StateStopped:
		return tr("ps.status.stopped")
	}
	return string(r.State)
}

// psFailure names what killed the tunnel, from the daemon's classification.
// The daemon's own reason is a sentence written for the log, and cut to fit
// one cell it lost its second half -- which is where the advice was.
func psFailure(r daemon.TunnelInfo) string {
	switch failure.Code(r.ReasonCode) {
	case failure.CodeAuth:
		return tr("ps.failed.auth")
	case failure.CodeRevoked:
		return tr("ps.failed.revoked")
	case failure.CodeClosedByOwner:
		return tr("ps.failed.closedByOwner")
	case failure.CodePrefixRefused:
		return tr("ps.failed.prefixRefused")
	case failure.CodeUnreachable:
		return tr("ps.failed.unreachable")
	case failure.CodeUnavailable:
		return tr("ps.failed.unavailable")
	case failure.CodeProtocolMismatch:
		return tr("ps.failed.protocolMismatch")
	}
	return shortReason(r.Reason)
}

// psFix is CD-021's corrective command for a failed row. It gives the advice
// connectHint gives, as a command rather than a sentence: a table cell has
// room for something to type and nothing more. Where no command addresses
// the failure, it points at the log, which holds the reason in full.
func psFix(r daemon.TunnelInfo) string {
	switch failure.Code(r.ReasonCode) {
	case failure.CodeClosedByOwner:
		// CN-054: closed on purpose; the name and the credential are fine.
		return "qalum connect " + r.Name
	case failure.CodeRevoked:
		return psCredentialFix(r)
	case failure.CodeProtocolMismatch:
		// No command fixes it from here; one of the two binaries is upgraded.
		return tr("ps.fix.protocolMismatch")
	}
	switch r.ExitCode {
	case exitcode.AuthFailed:
		return psCredentialFix(r)
	case exitcode.TunnelFailed:
		// The tunnel asked with --random already in effect: running that
		// again fails the same way, and no single command names the fix.
		// Where the server said it makes no substitute (HM-011), the cell
		// says so. A daemon that predates the fields does not say, and keeps
		// the old advice.
		switch {
		case r.NoSubstitute:
			return tr("ps.fix.noSubstitute")
		case r.AcceptRandom != nil && *r.AcceptRandom:
			return tr("hint.tryAnotherNameOnly")
		}
		return "qalum connect " + r.Name + " --random"
	case exitcode.ServerUnreachable, exitcode.LocalPortNotListen, exitcode.DaemonStartFailed:
		return "qalum doctor"
	}
	return "qalum logs " + r.Name
}

// psCredentialFix is the fix for a credential the server refused or revoked.
// `login` replaces a device key. An API key is created in the console
// (AUTH-004), and `login` does nothing for a tunnel that presents one: a
// connect with QALUM_TOKEN set uses the token over any key file (AUTH-095).
// No command makes an API key, so the cell says where the new one goes.
func psCredentialFix(r daemon.TunnelInfo) string {
	if r.Credential == daemon.CredentialToken {
		return tr("ps.fix.replaceApiKey")
	}
	return "qalum login " + r.Server
}

// shortReason keeps the STATUS column to one line. The full text is in
// `qalum logs <name>`, which the failure line points at.
func shortReason(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	const max = 40
	if len(s) <= max {
		return s
	}
	return s[:max-1] + "…"
}

func newDisconnectCmdImpl() *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "disconnect <name> | --all",
		Short: "Close a tunnel",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all {
				return disconnectAll(cmd.Context())
			}
			// CD-031: a missing name is exit 2. It was a plain error, so it
			// exited the unspecified 1 that no other missing input does.
			args, err := argsOrAsk(cmd, args, usageError(tr("disconnect.required")), chooseTunnel)
			if err != nil {
				return err
			}
			return disconnectOne(cmd.Context(), args[0])
		},
	}
	c.Flags().BoolVar(&all, "all", false, "disconnect all tunnels")
	return c
}

// disconnectOne closes a running tunnel. Invariant 11 keeps this apart from
// configuration: `disconnect` closes a tunnel, `config connection remove`
// deletes the local shortcut, and neither does the other's job. An earlier
// build deleted the connection from local state here and reported success,
// which destroyed the user's configuration while the tunnel kept serving.
func disconnectOne(ctx context.Context, name string) error {
	c, err := dialDaemon(ctx)
	if errors.Is(err, daemon.ErrNoDaemon) {
		return reportNoDaemon(name)
	}
	if err != nil {
		return err
	}
	defer c.Close()

	t, err := c.CloseTunnel(ctx, name)
	if err != nil {
		return daemonRefusal(err, tr("disconnect.noSuchTunnel", "Name", quoted(name)))
	}
	fmt.Fprintln(os.Stderr, tr("disconnect.closed", "Name", t.Name))
	return nil
}

// daemonRefusal turns a refusal from the daemon into the command's error.
// notFound is this command's own wording, in the user's language, for a name
// the daemon does not hold; the daemon's sentence is English, and printing it
// verbatim put an English line beside Chinese ones. A daemon from an older
// build names no refusal, and its sentence stands. Anything that is not a
// refusal -- the daemon went away -- goes through daemonError.
//
// The exit code is the daemon's: it already decided what kind of failure this
// is -- an unknown name is a usage error (exit 2) -- and dropping it turned
// every refusal into the unspecified 1, which is exactly the distinction
// CD-036 exists to preserve.
func daemonRefusal(err error, notFound string) error {
	var ae *daemon.APIError
	if !errors.As(err, &ae) {
		return daemonError(err)
	}
	msg := ae.Message
	if ae.Code == daemon.ErrorNoSuchTunnel && notFound != "" {
		msg = notFound
	}
	if ae.ExitCode != 0 {
		return exitErr{msg: msg, code: ae.ExitCode}
	}
	return errors.New(msg)
}

// daemonError words what can go wrong talking to the daemon besides a
// refusal of the request itself: it went away mid-answer.
func daemonError(err error) error {
	var ae *daemon.APIError
	if errors.As(err, &ae) {
		return daemonRefusal(err, "")
	}
	if errors.Is(err, daemon.ErrDaemonGone) {
		return exitErr{msg: tr("daemon.gone"), code: exitcode.Unspecified}
	}
	return err
}

// reportNoDaemon states what is true when nothing is running: the named
// connection may well be configured, but no tunnel is open for it, and
// deleting the configuration is a different command.
func reportNoDaemon(name string) error {
	fmt.Fprintln(os.Stderr, tr("disconnect.noDaemonOne", "Name", fmt.Sprintf("%q", name)))
	fmt.Fprintln(os.Stderr, "\n  "+tr("disconnect.noDaemonHint", "Name", name))
	return nil
}

func disconnectAll(ctx context.Context) error {
	c, err := dialDaemon(ctx)
	if errors.Is(err, daemon.ErrNoDaemon) {
		fmt.Fprintln(os.Stderr, tr("disconnect.noDaemonAll"))
		return nil
	}
	if err != nil {
		return err
	}
	defer c.Close()

	closed, err := c.CloseAllTunnels(ctx)
	if err != nil {
		return daemonError(err)
	}
	if len(closed) == 0 {
		fmt.Fprintln(os.Stderr, tr("disconnect.noneRunning"))
		return nil
	}
	for _, t := range closed {
		fmt.Fprintln(os.Stderr, tr("disconnect.closed", "Name", t.Name))
	}
	return nil
}

// dialDaemon connects to a running daemon without starting one (CD-015).
func dialDaemon(ctx context.Context) (*daemon.Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		return nil, err
	}
	c, err := daemon.Connect(ctx, sock)
	return c, daemonBusyError(err, sock)
}

// daemonBusyError words a daemon that is there but cannot be used, in the
// user's language, with what to do about it. Each is an error (exit 1), not
// CD-015's "not running": the daemon is there with its tunnels.
//
//   - It holds the socket and did not answer. Reporting it absent is how `ps`
//     came to list nothing while `connect` refused to reopen a live tunnel.
//   - It is from an older qalum that speaks the line protocol, or speaks
//     no API version this CLI does. `qalum daemon restart` fixes both.
//
// Any other error passes through.
func daemonBusyError(err error, sock string) error {
	var ve *daemon.VersionError
	switch {
	case errors.Is(err, daemon.ErrDaemonBusy):
		return exitErr{
			msg:  tr("daemon.busy", "Sock", sock) + "\n\n  " + tr("hint.checkDaemon"),
			code: exitcode.Unspecified,
		}
	case errors.Is(err, daemon.ErrLegacyDaemon):
		return exitErr{msg: tr("daemon.legacy") + "\n\n  " + tr("hint.endLegacyDaemon"), code: exitcode.Unspecified}
	case errors.As(err, &ve):
		return exitErr{
			msg: tr("daemon.incompatible", "DaemonMin", ve.DaemonMin, "DaemonMax", ve.DaemonMax,
				"ClientMin", ve.ClientMin, "ClientMax", ve.ClientMax) + "\n\n  " + tr("hint.restartDaemon"),
			code: exitcode.Unspecified,
		}
	}
	return err
}

func newDoctorCmdImpl() *cobra.Command {
	var jsonOut bool
	c := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose the local environment",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDoctor(jsonOut)
		},
	}
	c.Flags().BoolVar(&jsonOut, "json", false, "emit JSON output")
	return c
}

// doctorResult is one check (diagnose.Result): the checks the daemon can make
// too are in package diagnose, shared with `GET /diagnostics`.
type doctorResult diagnose.Result

// fromDiagnose converts what package diagnose reports.
func fromDiagnose(rs ...diagnose.Result) []doctorResult {
	out := make([]doctorResult, len(rs))
	for i, r := range rs {
		out[i] = doctorResult(r)
	}
	return out
}

func runDoctor(jsonOut bool) error {
	results := []doctorResult{}

	// CD-040: environment check.
	results = append(results, fromDiagnose(diagnose.ConfigHome(tr))...)

	// CD-040: state file check.
	state, err := config.Load()
	results = append(results, fromDiagnose(diagnose.StateFile(tr, state, err))...)

	// CD-090: the working directory's local config, when there is one. The
	// checks below then cover what `connect` here would use. The check keeps
	// its released name, project_file, which scripts may match on: renaming it
	// is a breaking change that waits for a decision (GLOSSARY.md §6).
	if state != nil {
		eff, perr := config.LoadEffective()
		switch {
		case perr != nil:
			results = append(results, doctorResult{"project_file", "fail", effectiveErr(perr).Error()})
		case eff.LocalFile != "":
			results = append(results, doctorResult{"project_file", "ok", eff.LocalFile})
			state = eff.State
		}
	}

	// CD-040: per-server reachability check.
	if state != nil {
		results = append(results, fromDiagnose(diagnose.Servers(tr, state)...)...)
	}

	// Which credential each server would be offered: the user cannot reason
	// about an auth failure without knowing which one applies.
	results = append(results, doctorSecretChecks(state)...)

	// CD-040: the daemon owns tunnels, so "is this environment sound" is not
	// answered without it.
	results = append(results, doctorDaemonCheck())

	// CD-040: per-connection static checks (CD-042: protocol mismatch).
	// CD-095: an automatic port is checked by looking for it, the way connect
	// would; the protocol check then uses what was found. The daemon's `GET
	// /diagnostics?dir=` makes the same checks (diagnose.ConnectionsAt).
	if state != nil {
		results = append(results, fromDiagnose(diagnose.ConnectionsAt(tr, state, diagnose.Lister(listListeners))...)...)
	}

	if jsonOut {
		b, _ := json.MarshalIndent(results, "", "  ")
		fmt.Println(string(b))
	} else {
		for _, r := range results {
			icon := "✓"
			if r.Status == "warn" {
				icon = "!"
			} else if r.Status == "fail" {
				icon = "✗"
			}
			fmt.Fprintf(os.Stderr, "%s %s: %s\n", icon, r.Check, r.Message)
		}
	}

	// CD-043: non-zero on any failure.
	hasFail := false
	for _, r := range results {
		if r.Status == diagnose.Fail {
			hasFail = true
		}
	}
	if hasFail {
		return exitErr{msg: tr("doctor.failed"), code: exitcode.Unspecified}
	}
	return nil
}

func indexOf(s, substr string) int {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

// doctorSecretChecks reports which credential answers for each configured
// server: the device key, or the API key in QALUM_TOKEN. A user whose token
// silently came from the environment cannot otherwise tell why `login`
// appeared to have no effect.
func doctorSecretChecks(state *config.State) []doctorResult {
	env := envToken(state)

	out := []doctorResult{}
	if state == nil {
		return out
	}
	for name := range state.Servers {
		check := fmt.Sprintf("secret:%s", name)
		// Both kinds, because both open tunnels. doctor used to consult only
		// the token store of the time, so it reported "no credential stored"
		// on a machine whose device key was serving traffic at that moment --
		// and told the operator to run the command they had just run.
		st := describeCredential(env, name)
		switch st.Kind {
		case credDeviceKey:
			out = append(out, doctorResult{check, "ok", tr("doctor.secret.from", "Source", deviceKeyDescription(st.KeyID, nil))})
		case credToken:
			out = append(out, doctorResult{check, "ok", tr("doctor.secret.from", "Source", tr("cred.envToken"))})
		default:
			// A credential that exists but cannot be used has a reason the
			// operator can act on; one that is simply absent has `login`.
			msg := tr("doctor.secret.none")
			if st.Problem != "" {
				msg = st.Problem
			}
			out = append(out, doctorResult{check, "warn", msg})
		}
	}
	return out
}

// doctorDaemonCheck reports whether the daemon socket is reachable, absent, or
// stale. CD-040 puts "stale socket present" in doctor's scope, and §3.5 has
// doctor report it with the corrective command rather than remove it.
func doctorDaemonCheck() doctorResult {
	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		return doctorResult{"daemon", "warn", tr("doctor.daemon.noSocket", "Err", err.Error())}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Probe, not Connect. CD-015: doctor must not start a daemon to find out
	// whether one is running. §3.5: nor may it clean up -- Connect removes a
	// stale socket (CD-011), which would erase the very thing this check
	// exists to report.
	err = daemon.Probe(ctx, sock)
	switch {
	case err == nil:
		// Something answers; whether this CLI can talk to it is a second
		// question. Connect cleans nothing up once a dial has succeeded.
		c, cerr := daemon.Connect(ctx, sock)
		if cerr != nil {
			if errors.Is(cerr, daemon.ErrLegacyDaemon) {
				return doctorResult{"daemon", "warn", tr("doctor.daemon.legacy", "Sock", sock)}
			}
			if errors.Is(cerr, daemon.ErrIncompatibleDaemon) {
				return doctorResult{"daemon", "warn", tr("doctor.daemon.incompatible", "Sock", sock)}
			}
			return doctorResult{"daemon", "warn", tr("doctor.daemon.unresponsive", "Sock", sock, "Err", cerr.Error())}
		}
		_ = c.Close()
		return doctorResult{"daemon", "ok", tr("doctor.daemon.running", "Sock", sock)}
	case errors.Is(err, daemon.ErrNoDaemon):
		return doctorResult{"daemon", "ok", tr("doctor.daemon.notRunning")}
	case errors.Is(err, daemon.ErrStaleSocket):
		// A warning, not a failure: CD-011 has the next connect clear it, so
		// nothing is broken yet.
		return doctorResult{"daemon", "warn", tr("doctor.daemon.stale", "Sock", sock)}
	}
	return doctorResult{"daemon", "warn", tr("doctor.daemon.unresponsive", "Sock", sock, "Err", err.Error())}
}

// doctorPortCheck, doctorProtocolCheck, portSpeaksTLS and upstreamAddr are
// the probes in package diagnose, in the user's language.
func doctorPortCheck(checkName string, conn config.ConnectionEntry) doctorResult {
	return doctorResult(diagnose.PortCheck(tr, checkName, conn))
}

func doctorProtocolCheck(checkName string, conn config.ConnectionEntry) (doctorResult, bool) {
	r, ok := diagnose.ProtocolCheck(tr, checkName, conn)
	return doctorResult(r), ok
}

func portSpeaksTLS(addr string, verify bool) bool { return diagnose.PortSpeaksTLS(addr, verify) }

func upstreamAddr(conn config.ConnectionEntry) string { return diagnose.UpstreamAddr(conn) }

// psLocal renders the upstream. A loopback tunnel shows the bare port, as it
// always has; one forwarding to another machine shows the host too (CD-024).
//
// `connect` warns about it once, at the moment of connecting. `ps` is the view
// somebody comes back to an hour later, and a row that says only "3000" gives
// no hint that the thing on the other end is not this machine.
func psLocal(r daemon.TunnelInfo) string {
	// CD-099: an automatic port says so, and while it waits for the local config's
	// server there is no port to show. ::1 is this machine too, and shows as
	// a bare port like 127.0.0.1 does.
	if r.LocalAuto {
		if r.Waiting || r.Local == 0 {
			return config.AutoPort
		}
		return strconv.Itoa(r.Local) + " " + config.AutoPort
	}
	if r.LocalHost == "" || r.LocalHost == upstream.DefaultHost {
		return strconv.Itoa(r.Local)
	}
	return net.JoinHostPort(r.LocalHost, strconv.Itoa(r.Local))
}

// printTable is the one shape every human-readable listing takes: a header, a
// rule under it, then the rows. noHeader drops both lines, so a script can pipe
// the rows without skipping two lines first (the way `ps --no-headers` does).
func printTable(w io.Writer, header []string, rows [][]string, noHeader bool) {
	table := make([][]string, 0, len(rows)+2)
	if !noHeader {
		rule := make([]string, len(header))
		for i, h := range header {
			rule[i] = strings.Repeat("-", cellWidth(h))
		}
		table = append(table, header, rule)
	}
	printColumns(w, append(table, rows...))
}

// addNoHeaderFlag registers --no-header on a listing command.
func addNoHeaderFlag(c *cobra.Command, dst *bool) {
	c.Flags().BoolVar(dst, "no-header", false, "omit the column header")
}

// printColumns renders rows left-aligned, each column as wide as its widest
// cell. The last column is not padded, so a long status does not trail spaces.
//
// Width is measured in runes, not bytes: the em dash in the PUBLIC column and
// any non-ASCII status would otherwise count several times over and pull the
// row out of line -- which is the same defect in a different disguise.
func printColumns(w io.Writer, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	widths := make([]int, len(rows[0]))
	for _, row := range rows {
		for i, cell := range row {
			if i < len(widths) {
				if n := cellWidth(cell); n > widths[i] {
					widths[i] = n
				}
			}
		}
	}
	for _, row := range rows {
		var b strings.Builder
		for i, cell := range row {
			b.WriteString(cell)
			if i == len(row)-1 {
				break
			}
			pad := widths[i] - cellWidth(cell) + 1
			for ; pad > 0; pad-- {
				b.WriteByte(' ')
			}
		}
		fmt.Fprintln(w, b.String())
	}
}

// cellWidth is how many terminal columns a cell occupies. Counting runes is
// right for the Latin text and the em dash, and wrong for zh-TW and ja, whose
// characters take two columns each: a header of "名稱" is four columns wide,
// not two, and a table sized by rune count drifts out of line the moment the
// language is not English.
func cellWidth(s string) int {
	n := 0
	for _, r := range s {
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth:
			n += 2
		default:
			n++
		}
	}
	return n
}

// tableHeader renders column titles from their catalogue keys.
func tableHeader(keys ...string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = tr(k)
	}
	return out
}
