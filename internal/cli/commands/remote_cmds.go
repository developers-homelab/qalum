package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
	"github.com/spf13/cobra"
)

// remote_cmds.go is `qalum remote` (DESIGN.qalum-remote.md §7): what the
// owner allows a server's web console to open and close on this machine, and
// whether it may right now.
//
// Once Remote is on, every connection of the user config may be opened and
// closed from that server's console, as it is now in the config; `remote
// disallow --global` takes one out for a server, `remote allow` puts it back.
// A local config connection is allowed by hand, once, for every server. Both
// are recorded here, never on the server (RM-050): the server holds only what
// this machine reports while it is connected. Turning Remote on pairs first when the machine is not paired
// (RM-010..RM-012), then hands the channel to the daemon, which keeps it
// (RM-051). Turning it off works with no daemon running (RM-053).

func newRemoteCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "remote",
		Short: "Let a server's web console open and close connections on this machine",
	}
	c.AddCommand(remoteAllowCmd(), remoteDisallowCmd(), remoteOnCmd(), remoteOffCmd(), remoteManageCmd(), remoteStatusCmd())
	return c
}

// pairPollInterval is how often `remote on` asks whether the pairing was
// confirmed. A variable so tests need not wait it out.
var pairPollInterval = 2 * time.Second

// --- allow and disallow ------------------------------------------------------

func remoteAllowCmd() *cobra.Command {
	var server string
	var yes bool
	c := &cobra.Command{
		Use:   "allow <connection>",
		Short: "Allow a local config connection to be opened and closed remotely, or put back one of the user config",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRemoteAllow(cmd, args[0], server, yes)
		},
	}
	c.Flags().Bool(flagGlobal, false, "the connection of the user config (~/.qalum/config)")
	c.Flags().Bool(flagLocal, false, "the connection of the local config found from this directory up")
	c.Flags().StringVar(&server, "server", "", "for a connection of the user config: the server it is put back for (defaults to the current one)")
	c.Flags().BoolVar(&yes, "yes", false, "allow a local config connection without asking; needed where nobody can be asked")
	return askingArgs(c, chooseConnectionToAllow)
}

// chooseConnectionToAllow asks which connection to allow, offering only the
// ones `remote allow` accepts from where --global or --local says to look:
// a connection with an automatic port is never one (RM-052).
func chooseConnectionToAllow(cmd *cobra.Command) (string, error) {
	which, err := scopeOf(cmd)
	if err != nil {
		return "", err
	}
	conns := map[string]config.ConnectionEntry{}
	if which == scopeGlobal {
		st, err := config.Load()
		if err != nil {
			return "", err
		}
		conns = st.Connections
	} else {
		eff, err := loadEffective()
		if err != nil {
			return "", err
		}
		if which == scopeLocal && eff.LocalRoot == "" {
			return "", noLocalErr()
		}
		for name, c := range eff.Connections {
			if which == scopeLocal && !eff.ConnectionFromLocal(name) {
				continue
			}
			conns[name] = c
		}
	}
	var names []string
	for name, c := range conns {
		if !c.ServiceAuto {
			names = append(names, name)
		}
	}
	if len(conns) > 0 && len(names) == 0 {
		return "", usageError(tr("remote.allow.noneAllowable"))
	}
	sort.Strings(names)
	return chooseFrom(cmd, "prompt.chooseConnection", names, "prompt.noConnections")
}

// remoteScope says which config a connection named on the command line is
// read from, as every command that reads a name does (CD-091, CD-093):
// --global the user config, --local the local config found from the working
// directory up, and otherwise that local config when it has the connection,
// else the user config. Two local configs' connections of one name are two
// things (RM-050), so the local config's root is part of the answer.
func remoteScope(cmd *cobra.Command, name string) (scope, root string, err error) {
	which, err := scopeOf(cmd)
	if err != nil {
		return "", "", err
	}
	if which == scopeGlobal {
		return protocol.RemoteScopeGlobal, "", nil
	}
	eff, err := loadEffective()
	if err != nil {
		return "", "", err
	}
	switch {
	case which == scopeLocal && eff.LocalRoot == "":
		return "", "", noLocalErr()
	case which == scopeLocal, eff.ConnectionFromLocal(name):
		return protocol.RemoteScopeLocal, eff.LocalRoot, nil
	}
	return protocol.RemoteScopeGlobal, "", nil
}

// remoteWhere words where a connection's config is.
func remoteWhere(scope, root string) string {
	if scope == protocol.RemoteScopeLocal {
		return tr("remote.where.local", "Dir", root)
	}
	return tr("remote.where.global")
}

// runRemoteAllow is `remote allow` (RM-050). A connection of the user config
// is operable once Remote is on, so allowing one puts back what `remote
// disallow` took out for a server. A local config connection is allowed here,
// once, for every server, after the owner has seen where it forwards.
func runRemoteAllow(cmd *cobra.Command, name, serverArg string, yes bool) error {
	scope, root, err := remoteScope(cmd, name)
	if err != nil {
		return err
	}
	if scope == protocol.RemoteScopeGlobal {
		return allowGlobal(cmd, name, serverArg)
	}
	return allowLocal(cmd, name, root, yes)
}

func allowGlobal(cmd *cobra.Command, name, serverArg string) error {
	where := remoteWhere(protocol.RemoteScopeGlobal, "")
	srv, err := remoteServer(cmd, serverArg)
	if err != nil {
		return err
	}
	r, err := remote.ResolveConnection(name, protocol.RemoteScopeGlobal, "", "")
	switch {
	case errors.Is(err, remote.ErrConnectionGone):
		return usageError(tr("remote.noConnection", "Name", quoted(name), "Where", where))
	case err != nil:
		return effectiveErr(err)
	}
	if r.Connection.ServiceAuto {
		return usageError(tr("remote.allow.auto", "Name", quoted(name)))
	}
	changed, err := remote.SetGlobalAllowed(name, srv.Name, true)
	switch {
	case err != nil:
		return err
	case !changed:
		fmt.Fprintln(cmd.OutOrStdout(), tr("remote.allow.globalAlready", "Server", srv.Name, "Name", name))
	default:
		fmt.Fprintln(cmd.OutOrStdout(), tr("remote.allow.globalDone", "Server", srv.Name, "Name", name))
	}
	if !daemon.SavedRemote()[srv.Name] {
		fmt.Fprintln(cmd.ErrOrStderr(), tr("remote.allow.notOn", "Server", srv.Name))
	}
	return nil
}

func allowLocal(cmd *cobra.Command, name, root string, yes bool) error {
	where := remoteWhere(protocol.RemoteScopeLocal, root)
	// What the owner approves is where the name points now (RM-050), and
	// never a destination RM-052 refuses (remote.ResolveLocalTarget, which
	// the daemon API's allow uses too).
	ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
	target, err := remote.ResolveLocalTarget(ctx, name, root)
	cancel()
	var unresolved *remote.UnresolvedError
	var forbidden *remote.ForbiddenError
	switch {
	case errors.Is(err, remote.ErrConnectionGone):
		return usageError(tr("remote.noConnection", "Name", quoted(name), "Where", where))
	case errors.Is(err, remote.ErrAutoPort):
		// RM-052: v1 cannot approve a port that is found rather than given.
		return usageError(tr("remote.allow.auto", "Name", quoted(name)))
	case errors.As(err, &unresolved):
		return usageError(tr("remote.allow.unresolved", "Host", unresolved.Host, "Err", unresolved.Err.Error()))
	case errors.As(err, &forbidden):
		return usageError(tr("remote.allow.forbidden", "Host", forbidden.Host, "IP", forbidden.IP.String()))
	case err != nil:
		return effectiveErr(err)
	}

	w := cmd.ErrOrStderr()
	fmt.Fprintln(w, tr("remote.allow.summary", "Name", name, "Where", where))
	fmt.Fprintln(w, tr("remote.allow.target", "Host", target.Host, "Port", target.Port))
	fmt.Fprintln(w, tr("remote.allow.addresses", "Addresses", strings.Join(target.Addresses, ", ")))
	if !yes {
		if !canAsk(cmd) {
			return usageError(tr("remote.allow.needsYes", "Name", name))
		}
		if !prompterFor(cmd).Confirm(tr("remote.allow.prompt")) {
			return exitErr{msg: tr("remote.allow.cancelled"), code: exitcode.Unspecified}
		}
	}

	_, err = remote.AllowLocal(target, time.Now())
	if errors.Is(err, remote.ErrTooManyApprovals) {
		return usageError(tr("remote.allow.tooMany", "Max", protocol.RemoteMaxConnections))
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), tr("remote.allow.done", "Name", name, "Where", where))
	if len(daemon.SavedRemote()) == 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), tr("remote.allow.noneOn"))
	}
	return nil
}

func remoteDisallowCmd() *cobra.Command {
	var server string
	c := &cobra.Command{
		Use:   "disallow <connection>",
		Short: "Take a connection of the user config out of a server's Remote, or withdraw a local config connection's approval",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRemoteDisallow(cmd, args[0], server)
		},
	}
	c.Flags().Bool(flagGlobal, false, "the connection of the user config (~/.qalum/config)")
	c.Flags().Bool(flagLocal, false, "the connection allowed from the local config found from this directory up")
	c.Flags().StringVar(&server, "server", "", "for a connection of the user config: the server it is taken out of (defaults to the current one)")
	return askingArgs(c, func(cmd *cobra.Command) (string, error) {
		return chooseConnectionToDisallow(cmd, server)
	})
}

// disallowServer is the server a connection of the user config is taken out
// of: --server, else the effective default. A --server no longer in the
// config is taken as given.
func disallowServer(cmd *cobra.Command, serverArg string) (string, error) {
	eff, err := loadEffective()
	if err != nil {
		return "", err
	}
	name, err := runServerName(cmd, eff, serverArg)
	if err != nil {
		return "", err
	}
	if e, ok := eff.FindServer(name); ok {
		return e.Name, nil
	}
	return name, nil
}

// chooseConnectionToDisallow asks which connection to disallow, offering
// what --global or --local says to look at: the user config's connections
// still operable by the server, and the local config's approvals here.
func chooseConnectionToDisallow(cmd *cobra.Command, serverArg string) (string, error) {
	which, err := scopeOf(cmd)
	if err != nil {
		return "", err
	}
	eff, err := loadEffective()
	if err != nil {
		return "", err
	}
	if which == scopeLocal && eff.LocalRoot == "" {
		return "", noLocalErr()
	}
	f, err := remote.Load()
	if err != nil {
		return "", err
	}
	seen := map[string]bool{}
	var names []string
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	if which != scopeGlobal && eff.LocalRoot != "" {
		for _, a := range f.Approvals {
			if config.SamePath(a.Dir, eff.LocalRoot) {
				add(a.Name)
			}
		}
	}
	if which != scopeLocal {
		server, err := disallowServer(cmd, serverArg)
		if err != nil {
			return "", err
		}
		st, err := config.Load()
		if err != nil {
			return "", err
		}
		for n, c := range st.Connections {
			if !c.ServiceAuto && !f.IsExcluded(n, server) {
				add(n)
			}
		}
	}
	if len(names) == 0 {
		return "", usageError(tr("remote.disallow.noneHere"))
	}
	sort.Strings(names)
	return chooseFrom(cmd, "prompt.chooseConnection", names, "prompt.noConnections")
}

// runRemoteDisallow is `remote disallow` (RM-050). Which connection is meant
// is decided as for every command that reads a name (CD-091): --global the
// user config's, --local the approval of the local config here, and without
// either the local config's when it has the name, else the user config's when
// it has it, else a local config approval made elsewhere -- so an approval
// whose root has since been deleted can still be withdrawn.
func runRemoteDisallow(cmd *cobra.Command, name, serverArg string) error {
	which, err := scopeOf(cmd)
	if err != nil {
		return err
	}
	if which == scopeGlobal {
		return disallowGlobal(cmd, name, serverArg)
	}
	eff, err := loadEffective()
	if err != nil {
		return err
	}
	if which == scopeLocal && eff.LocalRoot == "" {
		return noLocalErr()
	}
	f, err := remote.Load()
	if err != nil {
		return err
	}
	var found []int
	for i, a := range f.Approvals {
		if a.Name != name {
			continue
		}
		if which == scopeLocal && !config.SamePath(a.Dir, eff.LocalRoot) {
			continue
		}
		found = append(found, i)
	}
	if which == scopeDefault {
		var here []int
		for _, i := range found {
			if eff.LocalRoot != "" && config.SamePath(f.Approvals[i].Dir, eff.LocalRoot) {
				here = append(here, i)
			}
		}
		_, inUser := userConnection(name)
		switch {
		case len(here) > 0:
			found = here
		case eff.ConnectionFromLocal(name):
			found = nil
		case inUser:
			return disallowGlobal(cmd, name, serverArg)
		}
	}
	if len(found) == 0 {
		where := remoteWhere(protocol.RemoteScopeLocal, eff.LocalRoot)
		return usageError(tr("remote.disallow.none", "Name", quoted(name), "Where", where))
	}
	pick := found[0]
	if len(found) > 1 {
		// More than one local config allows it: somebody who can be asked
		// picks from the list, as with several candidate ports (CD-095);
		// without anybody to ask, the same list and how to narrow it.
		places := make([]string, len(found))
		for n, i := range found {
			places[n] = remoteWhere(protocol.RemoteScopeLocal, f.Approvals[i].Dir)
		}
		if !canAsk(cmd) {
			return usageError(tr("remote.disallow.ambiguous", "Name", quoted(name), "List", strings.Join(places, "; ")))
		}
		picked, err := prompterFor(cmd).Choose(tr("remote.disallow.choose", "Name", quoted(name)), places)
		if err != nil {
			return usageError(tr("remote.disallow.ambiguous", "Name", quoted(name), "List", strings.Join(places, "; ")))
		}
		for n, p := range places {
			if p == picked {
				pick = found[n]
			}
		}
	}
	a := f.Approvals[pick]
	// Removed by name and directory under the lock: the list read above may
	// have changed while somebody was asked which one.
	if _, err := remote.DisallowLocal(a.Name, a.Dir); err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), tr("remote.disallow.done", "Name", name, "Where", remoteWhere(a.Scope, a.Dir)))
	return nil
}

// userConnection is the user config's connection name, if it has one.
func userConnection(name string) (config.ConnectionEntry, bool) {
	st, err := config.Load()
	if err != nil {
		return config.ConnectionEntry{}, false
	}
	c, ok := st.Connections[name]
	return c, ok
}

func disallowGlobal(cmd *cobra.Command, name, serverArg string) error {
	if _, ok := userConnection(name); !ok {
		return usageError(tr("remote.noConnection", "Name", quoted(name), "Where", remoteWhere(protocol.RemoteScopeGlobal, "")))
	}
	server, err := disallowServer(cmd, serverArg)
	if err != nil {
		return err
	}
	changed, err := remote.SetGlobalAllowed(name, server, false)
	if err != nil {
		return err
	}
	if !changed {
		fmt.Fprintln(cmd.OutOrStdout(), tr("remote.disallow.globalAlready", "Server", server, "Name", name))
		return nil
	}
	fmt.Fprintln(cmd.OutOrStdout(), tr("remote.disallow.globalDone", "Server", server, "Name", name))
	return nil
}

// --- on and off ----------------------------------------------------------------

func remoteOnCmd() *cobra.Command {
	var server string
	c := &cobra.Command{
		Use:   "on",
		Short: "Turn Remote on for a server, pairing this machine with it first if needed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRemoteOn(cmd, server)
		},
	}
	c.Flags().StringVar(&server, "server", "", "server name (defaults to the current one)")
	return c
}

// remoteServer is the saved server a `remote` command acts on: --server, or
// the effective default -- the local config's currentServer before the
// user's -- or one picked where somebody can be asked (RM-051, CD-091).
func remoteServer(cmd *cobra.Command, serverArg string) (config.ServerEntry, error) {
	eff, err := loadEffective()
	if err != nil {
		return config.ServerEntry{}, err
	}
	name, err := runServerName(cmd, eff, serverArg)
	if err != nil {
		return config.ServerEntry{}, err
	}
	e, ok := eff.FindServer(name)
	if !ok || e.Host == "" {
		return config.ServerEntry{}, usageError(tr("error.noSuchServer", "Name", quoted(name)))
	}
	return e, nil
}

func runRemoteOn(cmd *cobra.Command, serverArg string) error {
	srv, err := remoteServer(cmd, serverArg)
	if err != nil {
		return err
	}
	key, err := devicekey.NewStore(deviceKeyDir()).Load(srv.Name)
	if err != nil || key.KeyID == "" {
		return exitErr{msg: tr("remote.on.notLoggedIn", "Server", srv.Name), code: exitcode.AuthFailed}
	}
	// A pairing is made with one device key; after a new login it would be
	// refused, so it is made again rather than tried (RM-013).
	if p, err := remote.LoadPairing(deviceKeyDir(), srv.Host); err != nil || p.DeviceKeyID != key.KeyID {
		if err := pairRemote(cmd, srv, key.KeyID); err != nil {
			return err
		}
	}

	ctx := cmd.Context()
	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		return err
	}
	// An explicit instruction to keep a channel open, which is a daemon's job:
	// CD-015 lets it start one.
	c, err := daemon.ConnectOrSpawn(ctx, sock)
	if err != nil {
		if errors.Is(err, daemon.ErrDaemonBusy) || errors.Is(err, daemon.ErrLegacyDaemon) ||
			errors.Is(err, daemon.ErrIncompatibleDaemon) {
			return daemonBusyError(err, sock)
		}
		return exitErr{msg: tr("daemon.start.failed") + ": " + err.Error(), code: exitcode.DaemonStartFailed}
	}
	defer c.Close()
	if _, err := c.SetRemote(ctx, srv.Name, true); err != nil {
		return remoteDaemonError(err)
	}
	w := cmd.ErrOrStderr()
	fmt.Fprintln(w, tr("remote.on.done", "Server", srv.Name))
	fmt.Fprintln(w, "  "+tr("remote.on.hint", "Server", srv.Name))
	return nil
}

// pairRemote pairs this machine with srv (RM-010..RM-012) through remote.Pair,
// the code the daemon's POST /remote/{server}/pairings runs too: a new Remote
// key, offered with a request the device key signs; the owner confirms it in
// the console with the code printed here; then the pairing is kept beside the
// device key. Ctrl-C ends the wait and keeps nothing -- the server lets the
// pending pairing expire.
func pairRemote(cmd *cobra.Command, srv config.ServerEntry, keyID string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	w := cmd.ErrOrStderr()
	started := false
	p, err := remote.Pair(ctx, remote.PairOptions{
		ServerHost: srv.Host, DeviceKeyID: keyID, KeyDir: deviceKeyDir(),
		Request: func(ctx context.Context, method, path string, body any) ([]byte, error) {
			_, raw, err := signedConsoleRequest(ctx, srv, method, path, nil, body)
			return raw, err
		},
		// A blip in a ten-minute wait is not the end of it.
		Retryable: func(err error) bool {
			var ee exitErr
			return errors.As(err, &ee) && ee.code == exitcode.ServerUnreachable
		},
		Poll: pairPollInterval,
		// The wait ends a little after the server says the code expires, so
		// its own answer is the one reported.
		Grace: 30 * time.Second,
		Started: func(s remote.PairStart) error {
			started = true
			fmt.Fprintln(w, tr("remote.pair.start", "Server", srv.Name))
			fmt.Fprintln(w, "\n  "+s.ConfirmURL+"\n")
			fmt.Fprintln(w, tr("remote.pair.code", "Code", s.Code))
			fmt.Fprintln(w, tr("remote.pair.waiting"))
			return nil
		},
	})
	var pe *remote.PairError
	switch {
	case errors.As(err, &pe) && pe.Kind == remote.PairBadAnswer:
		return exitErr{msg: tr("remote.pair.badAnswer", "Err", pe.Detail), code: exitcode.Unspecified}
	case errors.As(err, &pe) && pe.Kind == remote.PairExpired:
		return exitErr{msg: tr("remote.pair.expired"), code: exitcode.AuthFailed}
	case errors.As(err, &pe) && pe.Kind == remote.PairRevoked:
		return exitErr{msg: tr("remote.pair.revoked"), code: exitcode.AuthFailed}
	case errors.As(err, &pe):
		return pe.Err
	case err != nil && started && ctx.Err() != nil:
		return exitErr{msg: tr("remote.pair.cancelled"), code: exitcode.SIGINT}
	case err != nil:
		return err
	}
	fmt.Fprintln(w, tr("remote.pair.done", "Server", srv.Name, "Device", p.DeviceID))
	return nil
}

// remoteDaemonError is daemonRefusal for the Remote routes, with one case of
// its own: a daemon started before this build has no /remote and answers 404,
// and the fix for that is replacing it, not anything about the server named.
func remoteDaemonError(err error) error {
	var ae *daemon.APIError
	if errors.As(err, &ae) && ae.StatusCode == http.StatusNotFound && ae.Code == daemon.ErrorNotFound {
		return exitErr{msg: tr("remote.daemonTooOld") + "\n\n  " + tr("hint.restartDaemon"), code: exitcode.Unspecified}
	}
	return daemonRefusal(err, "")
}

func remoteOffCmd() *cobra.Command {
	var server string
	c := &cobra.Command{
		Use:   "off",
		Short: "Turn Remote off for a server; the tunnels it opened close, and the pairing is kept",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRemoteOff(cmd, server)
		},
	}
	c.Flags().StringVar(&server, "server", "", "server name (defaults to the current one)")
	return c
}

func runRemoteOff(cmd *cobra.Command, serverArg string) error {
	name := serverArg
	if srv, err := remoteServer(cmd, serverArg); err == nil {
		name = srv.Name
	} else if serverArg == "" {
		return err
	}
	// Turning off is always safe, so a name no longer in the config is
	// turned off as given rather than refused.
	ctx := cmd.Context()
	c, err := dialDaemon(ctx)
	if errors.Is(err, daemon.ErrNoDaemon) {
		// RM-053: off with nothing running is written for the next daemon.
		if err := daemon.SetRemoteEnabled(name, false); err != nil {
			return err
		}
		fmt.Fprintln(cmd.ErrOrStderr(), tr("remote.off.saved", "Server", name))
		return nil
	}
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.SetRemote(ctx, name, false); err != nil {
		return remoteDaemonError(err)
	}
	fmt.Fprintln(cmd.ErrOrStderr(), tr("remote.off.done", "Server", name))
	return nil
}

// --- manage ----------------------------------------------------------------------

// remoteManageValues are what `remote manage` takes.
var remoteManageValues = []string{"on", "off"}

func remoteManageCmd() *cobra.Command {
	var server string
	c := &cobra.Command{
		Use:   "manage on|off",
		Short: "Let a server's web console add, change and remove the user config's connections on this machine, or stop it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := oneOf(args[0], remoteManageValues); err != nil {
				return err
			}
			return runRemoteManage(cmd, server, args[0] == "on")
		},
	}
	c.Flags().StringVar(&server, "server", "", "server name (defaults to the current one)")
	return c
}

// runRemoteManage turns a server's switch for managing connections on or off
// (RM-080). It is written to remote.json, which the daemon reads before every
// command and reports in its next snapshot, so no daemon needs to run. On is
// for a saved server, found as `remote on` finds it; off, like `remote off`,
// takes a name no longer in the config as given.
func runRemoteManage(cmd *cobra.Command, serverArg string, on bool) error {
	name := serverArg
	if srv, err := remoteServer(cmd, serverArg); err == nil {
		name = srv.Name
	} else if on || serverArg == "" {
		return err
	}
	changed, err := remote.SetManageConnections(name, on)
	if err != nil {
		return err
	}
	w := cmd.ErrOrStderr()
	switch {
	case on && changed:
		fmt.Fprintln(w, tr("remote.manage.on", "Server", name))
	case on:
		fmt.Fprintln(w, tr("remote.manage.alreadyOn", "Server", name))
	case changed:
		fmt.Fprintln(w, tr("remote.manage.off", "Server", name))
	default:
		fmt.Fprintln(w, tr("remote.manage.alreadyOff", "Server", name))
	}
	if on && !daemon.SavedRemote()[name] {
		fmt.Fprintln(w, "  "+tr("remote.manage.remoteOff", "Server", name))
	}
	return nil
}

// --- status ----------------------------------------------------------------------

func remoteStatusCmd() *cobra.Command {
	var server string
	var jsonOut bool
	c := &cobra.Command{
		Use:   "status",
		Short: "Show pairing, whether Remote is on, its connection and the connections it may open and close",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRemoteStatus(cmd, server, jsonOut)
		},
	}
	c.Flags().StringVar(&server, "server", "", "only this server (default: every server Remote is set up for)")
	c.Flags().BoolVar(&jsonOut, "json", false, "emit JSON output")
	return c
}

// What `remote status` says of each connection.
const (
	// remoteEntryAllowed: the server's Remote may open and close it.
	remoteEntryAllowed = "allowed"
	// remoteEntryExcluded: a connection of the user config taken out of this
	// server's Remote (`remote disallow --global`).
	remoteEntryExcluded = "excluded"
	// remoteEntryChanged: a local config connection whose target is not the
	// one allowed, or that is gone; not offered until allowed again.
	remoteEntryChanged = "changed"
)

// remoteEntryView is one connection as `remote status --json` shows it.
type remoteEntryView struct {
	Name   string `json:"name"`
	Scope  string `json:"scope"`
	Dir    string `json:"dir,omitempty"`
	Target string `json:"target"`
	Status string `json:"status"`
}

type remoteServerView struct {
	daemon.RemoteStatus
	Connections []remoteEntryView `json:"connections"`
}

// remoteEntries lists what server's Remote may operate and what the owner
// took out: every connection of the user config, then every local config
// approval.
func remoteEntries(f *remote.File, server string) []remoteEntryView {
	out := []remoteEntryView{}
	if st, err := config.Load(); err == nil {
		for _, g := range remote.GlobalEntries(st, f, server) {
			c := g.Connection
			if c.ServiceAuto {
				continue
			}
			v := remoteEntryView{Name: g.Name, Scope: protocol.RemoteScopeGlobal,
				Target: remote.TargetOf(remote.TargetHost(c), c.ServicePort), Status: remoteEntryAllowed}
			if g.Excluded {
				v.Status = remoteEntryExcluded
			}
			out = append(out, v)
		}
	}
	for _, a := range f.Approvals {
		v := remoteEntryView{Name: a.Name, Scope: a.Scope, Dir: a.Dir, Target: a.Target(), Status: remoteEntryAllowed}
		if _, err := a.Resolve(""); err != nil {
			v.Status = remoteEntryChanged
		}
		out = append(out, v)
	}
	return out
}

func runRemoteStatus(cmd *cobra.Command, serverArg string, jsonOut bool) error {
	// CD-015: a question never starts a daemon.
	ctx := cmd.Context()
	var statuses []daemon.RemoteStatus
	running := true
	c, err := dialDaemon(ctx)
	switch {
	case errors.Is(err, daemon.ErrNoDaemon):
		running = false
		statuses = daemon.StoredRemoteStatuses()
	case err != nil:
		return err
	default:
		defer c.Close()
		if statuses, err = c.Remote(ctx); err != nil {
			return remoteDaemonError(err)
		}
	}
	f, err := remote.Load()
	if err != nil {
		return err
	}

	only := ""
	if serverArg != "" {
		only = serverArg
		if srv, err := remoteServer(cmd, serverArg); err == nil {
			only = srv.Name
		}
	}
	byName := map[string]daemon.RemoteStatus{}
	for _, s := range statuses {
		byName[s.Server] = s
	}
	if only != "" {
		if _, ok := byName[only]; !ok {
			byName[only] = daemon.RemoteStatus{Server: only, State: daemon.RemoteStateOff, ManageConnections: f.Manages(only)}
		}
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		if only == "" || n == only {
			names = append(names, n)
		}
	}
	sort.Strings(names)

	views := make([]remoteServerView, 0, len(names))
	for _, n := range names {
		views = append(views, remoteServerView{RemoteStatus: byName[n], Connections: remoteEntries(f, n)})
	}

	if jsonOut {
		b, err := json.MarshalIndent(map[string]any{"daemon_running": running, "servers": views}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), string(b))
		return nil
	}
	w := cmd.OutOrStdout()
	if len(views) == 0 {
		fmt.Fprintln(w, tr("remote.status.none"))
		return nil
	}
	for i, v := range views {
		if i > 0 {
			fmt.Fprintln(w)
		}
		printRemoteStatus(w, v)
	}
	return nil
}

func printRemoteStatus(w io.Writer, v remoteServerView) {
	fmt.Fprintln(w, v.Server)
	switch v.State {
	case daemon.RemoteStateConnected:
		fmt.Fprintln(w, "  "+tr("remote.status.connected", "Since", v.Since))
	case daemon.RemoteStateConnecting:
		fmt.Fprintln(w, "  "+tr("remote.status.connecting"))
	case daemon.RemoteStateRetrying:
		fmt.Fprintln(w, "  "+tr("remote.status.retrying"))
	case daemon.RemoteStateNotRunning:
		fmt.Fprintln(w, "  "+tr("remote.status.notRunning"))
	default:
		fmt.Fprintln(w, "  "+tr("remote.status.off"))
	}
	if v.Paired {
		fmt.Fprintln(w, "  "+tr("remote.status.paired", "Device", v.DeviceID))
	} else {
		fmt.Fprintln(w, "  "+tr("remote.status.unpaired", "Server", v.Server))
	}
	if v.LastError != "" {
		fmt.Fprintln(w, "  "+tr("remote.status.lastError", "Error", v.LastError))
	}
	if v.ManageConnections {
		fmt.Fprintln(w, "  "+tr("remote.status.manageOn"))
	} else {
		fmt.Fprintln(w, "  "+tr("remote.status.manageOff"))
	}
	if len(v.Connections) == 0 {
		fmt.Fprintln(w, "  "+tr("remote.status.noConnections"))
		return
	}
	for _, e := range v.Connections {
		where := remoteWhere(e.Scope, e.Dir)
		switch e.Status {
		case remoteEntryExcluded:
			fmt.Fprintln(w, "  "+tr("remote.status.excluded", "Name", e.Name, "Where", where, "Target", e.Target, "Server", v.Server))
		case remoteEntryChanged:
			fmt.Fprintln(w, "  "+tr("remote.status.allowed", "Name", e.Name, "Where", where, "Target", e.Target))
			fmt.Fprintln(w, "    "+tr("remote.status.stale", "Name", e.Name))
		default:
			fmt.Fprintln(w, "  "+tr("remote.status.allowed", "Name", e.Name, "Where", where, "Target", e.Target))
		}
	}
}
