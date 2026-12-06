package commands

import (
	"fmt"
	"strconv"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
	"github.com/spf13/cobra"
)

// connect_quick.go is how `connect <name>` takes the connection's settings on
// the command line.
//
// A saved connection is the unit users name and script, but having to save one
// before the first tunnel was a chore for a person who only wants to expose a
// port. So the settings can be given here, and the name decides what they mean:
//
//   - name saved:      the flags override it for this run and are not written
//     back. `config connection modify` is where a saved connection changes.
//   - name not saved:  with --service-port it is a quick start -- the tunnel
//     opens from the flags, and once it is up the user is asked whether to keep
//     it (DESIGN §3.2: offering to save afterwards, never saving silently).
//   - name not saved, no --service-port: still "not configured", exit 2. A typo
//     in a name must not turn into a tunnel.
//
// The name is not optional on the quick start: the daemon keys every tunnel by
// name, so `ps` and `disconnect` have nothing to point at without one.

// addConnectOverrideFlags registers the connection settings `connect` accepts.
// The texts equal the ones `config connection add` uses, so the catalogue's
// help.flag.* entries serve both.
//
// Their defaults are only what a quick start begins from. Whether a flag
// overrides anything is decided by Changed, never by its value: a default of
// "http" read as an override would quietly turn a saved https connection into
// http.
func addConnectOverrideFlags(c *cobra.Command) {
	f := c.Flags()
	f.String("app", "", "requested public prefix")
	f.String("service-host", upstream.DefaultHost,
		"host to forward to; a non-loopback address is allowed and is warned about (CD-024)")
	f.Int("service-port", 0, "local upstream port")
	f.String("server", "", "server name (defaults to the current one)")
	f.String("service-protocol", "http", "http|https")
	f.String("service-sni", "localhost", "TLS server name")
	f.Bool("service-tls-verify", false, "verify the upstream cert")
	f.Bool("save", false, "save the connection without asking (only for a name that is not saved yet)")
	f.Bool("no-save", false, "do not offer to save the connection")
	f.Bool(flagGlobal, false, "save a new connection to the user config (~/.qalum/config)")
	f.Bool(flagLocal, false, "save a new connection to the local config (the nearest .qalum/config); the default under one")
}

// resolveConnect turns the name and the flags into the connection this run
// opens. quick reports that the name was not saved and the connection came from
// the flags alone.
func resolveConnect(cmd *cobra.Command, s *config.State, name string) (conn config.ConnectionEntry, quick bool, err error) {
	f := cmd.Flags()
	save, _ := f.GetBool("save")
	noSave, _ := f.GetBool("no-save")
	if save && noSave {
		return conn, false, usageError(tr("connect.saveExclusive"))
	}

	conn, saved := s.Connections[name]
	// --global and --local say where a quick start is kept (CD-093). Where
	// nothing will be kept they would do nothing, which is said rather than
	// ignored; and --local with no local config is settled -- refused, or
	// created on a yes -- before a tunnel opens, not after.
	scope, err := scopeOf(cmd)
	if err != nil {
		return conn, false, err
	}
	if scope != scopeDefault && (saved || noSave) {
		return conn, false, usageError(tr("connect.scopeWithoutSave", "Name", quoted(name)))
	}
	if scope == scopeLocal {
		if _, err := localForWrite(cmd); err != nil {
			return conn, false, err
		}
	}
	switch {
	case saved && save:
		return conn, false, usageError(tr("connect.saveExisting", "Name", quoted(name)))
	case !saved && !f.Changed("service-port"):
		// CD-036: a name that is not in the configuration is a usage error, code
		// 2, not the unspecified 1 -- what tells a script "you asked for
		// something that is not there" apart from "something went wrong".
		return conn, false, usageError(tr("connect.connectionNotConfigured", "Name", quoted(name)))
	case !saved:
		conn = config.ConnectionEntry{
			Name:            name,
			ServiceHost:     upstream.DefaultHost,
			ServiceProtocol: "http",
			ServiceSNI:      "localhost",
			RandomFallback:  s.RandomFallback,
		}
		quick = true
	}

	o, err := connectOverrides(cmd)
	if err != nil {
		return conn, false, err
	}
	// CD-094: a port given here is this run's port. An automatic one in the
	// local config is not looked for, and what only narrows an automatic
	// port no longer applies (config.ConnectionEntry.Override).
	return conn.Override(o), quick, nil
}

// connectOverrides is the connection settings given on the command line, as
// the run's config.Overrides: only the flags given, decided by Changed. The
// daemon applies the same Overrides to the saved connection when `connect`
// opens it by name (`POST /connections/{name}/connect`).
func connectOverrides(cmd *cobra.Command) (config.Overrides, error) {
	f := cmd.Flags()
	var o config.Overrides
	if f.Changed("app") {
		v, _ := f.GetString("app")
		o.App = &v
	}
	if f.Changed("service-host") {
		v, _ := f.GetString("service-host")
		o.ServiceHost = &v
	}
	if f.Changed("service-port") {
		port, _ := f.GetInt("service-port")
		if port < 1 || port > 65535 {
			return o, usageError(tr("connection.add.invalidPort", "Value", quoted(strconv.Itoa(port))))
		}
		o.ServicePort = &port
	}
	if f.Changed("service-protocol") {
		v, _ := f.GetString("service-protocol")
		o.ServiceProtocol = &v
	}
	if f.Changed("service-sni") {
		v, _ := f.GetString("service-sni")
		o.ServiceSNI = &v
	}
	if f.Changed("service-tls-verify") {
		v, _ := f.GetBool("service-tls-verify")
		o.ServiceTLSVerify = &v
	}
	return o, nil
}

// offerSave keeps a quick-started connection when the user says so. It runs
// once the tunnel is up, so a connection that never opened is not left behind
// in the configuration.
//
// Nobody is asked when there is nobody to ask: a script, or --json, whose
// stdout is a stream of events. They keep the connection only with --save.
// Failing to save never fails the tunnel, which is already open.
func offerSave(cmd *cobra.Command, conn config.ConnectionEntry, jsonOut bool) {
	save, _ := cmd.Flags().GetBool("save")
	noSave, _ := cmd.Flags().GetBool("no-save")
	if noSave {
		return
	}
	if !save {
		if jsonOut || !canAsk(cmd) {
			return
		}
		if !prompterFor(cmd).Confirm(tr("connect.save.prompt", "Name", quoted(conn.Name))) {
			return
		}
	}
	// Kept where `config connection add` would write it (CD-093).
	t, err := openTarget(cmd)
	if err == nil && t.Local != nil {
		// In a local config the connection takes the local config's
		// randomFallback rather than this user's own.
		conn.RandomFallback = t.RandomFallback
	}
	if err == nil {
		err = t.update(func(s *config.State) error { return s.AddConnection(conn) })
	}
	if err != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), tr("connect.save.failed", "Name", quoted(conn.Name), "Err", err.Error()))
		return
	}
	fmt.Fprintln(cmd.ErrOrStderr(), tr("connection.add.saved", "Name", conn.Name))
}
