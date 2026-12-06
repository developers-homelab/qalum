package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
	"github.com/spf13/cobra"
)

// --- server subcommands (local state) ---

func serverAdd() *cobra.Command {
	var host string
	c := &cobra.Command{
		Use:   "add <name>",
		Short: "Save a server",
		RunE: func(cmd *cobra.Command, args []string) error {
			// --host was MarkFlagRequired, which cobra enforces before any of
			// this runs, so it could never be asked for. The check is here
			// now, in cobra's words and ahead of the name check as before, so
			// a caller that cannot be asked sees no difference.
			hostMissing := fmt.Errorf("required flag(s) %q not set", "host")
			if !cmd.Flags().Changed("host") && !canAsk(cmd) {
				return hostMissing
			}
			if len(args) > 1 {
				return usageError("config server add <name> --host <host>")
			}
			t, err := openTarget(cmd)
			if err != nil {
				return err
			}
			args, err = argsOrAsk(cmd, args, usageError("config server add <name> --host <host>"), typed("prompt.serverName"))
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("host") {
				if host, err = typed("prompt.host")(cmd); err != nil {
					return hostMissing
				}
			}
			if err := t.update(func(s *config.State) error {
				return s.AddServer(config.ServerEntry{Name: args[0], Host: host})
			}); err != nil {
				return serverSaveErr(err, args[0], host)
			}
			fmt.Println(i18n.Localize(currentLang(cmd), "server.add.saved", map[string]any{"Name": args[0]}))
			return nil
		},
	}
	c.Flags().StringVar(&host, "host", "", "control host (e.g. control.example.com)")
	addScopeFlags(c)
	return c
}

func serverList() *cobra.Command {
	var jsonOut, noHeader bool
	c := alias("list", "ls", func(c *cobra.Command) {
		c.Short = "List saved servers"
		c.RunE = func(cmd *cobra.Command, args []string) error {
			// CD-090: the listing is what commands here would use, and says
			// where each entry came from; --global or --local lists that one
			// file (CD-093).
			eff, err := loadForList(cmd)
			if err != nil {
				return err
			}
			s := eff.State
			if jsonOut {
				// CD-033 puts --json on every query command. It was on ps and
				// doctor and missing here, so the two listings a script is
				// most likely to read could only be scraped.
				type row struct {
					Name    string `json:"name"`
					Host    string `json:"host"`
					Current bool   `json:"current"`
					Source  string `json:"source"`
				}
				out := make([]row, 0, len(s.Servers))
				for _, name := range sortedKeys(s.Servers) {
					out = append(out, row{name, s.Servers[name].Host, name == s.CurrentServer,
						sourceOf(eff, eff.ServerFromLocal(name))})
				}
				b, _ := json.MarshalIndent(out, "", "  ")
				fmt.Println(string(b))
				return nil
			}
			rows := [][]string{}
			for _, name := range sortedKeys(s.Servers) {
				current := ""
				if name == s.CurrentServer {
					current = "*"
				}
				rows = append(rows, []string{name, s.Servers[name].Host, current,
					sourceOf(eff, eff.ServerFromLocal(name))})
			}
			header, rows := sourceColumn(eff, tableHeader("table.name", "table.host", "table.current", "table.source"), rows)
			printTable(cmd.OutOrStdout(), header, rows, noHeader)
			return nil
		}
	})
	c.Flags().BoolVar(&jsonOut, "json", false, "emit JSON output")
	addNoHeaderFlag(c, &noHeader)
	addScopeFlags(c)
	return c
}

// sortedKeys gives a listing a stable order. Ranging the map put the rows in a
// different order on every run, which makes the output useless to diff.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func serverUse() *cobra.Command {
	c := &cobra.Command{Use: "use <name>", Short: "Choose the default server", RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) > 1 {
			return usageError("config server use <name>")
		}
		t, err := openTarget(cmd)
		if err != nil {
			return err
		}
		choose := chooseServerIn(t)
		if t.Local != nil {
			// A local config may choose one of the user's servers; serverRef then
			// records it in the file, so the choice offers those too.
			choose = func(cmd *cobra.Command) (string, error) {
				names := map[string]bool{}
				for n := range t.Servers {
					names[n] = true
				}
				for n := range t.User.Servers {
					names[n] = true
				}
				return chooseFrom(cmd, "prompt.chooseServer", sortedKeys(names), "prompt.noServers")
			}
		}
		args, err = argsOrAsk(cmd, args, usageError("config server use <name>"), choose)
		if err != nil {
			return err
		}
		name := args[0]
		if t.Local != nil {
			// The local config's choice goes into its file with the server itself,
			// as `config init --server` records it.
			if name, err = t.serverRef(name); err != nil {
				return err
			}
		}
		if err := t.update(func(s *config.State) error {
			if e, ok := s.FindServer(name); ok {
				name = e.Name
			}
			return s.UseServer(name)
		}); err != nil {
			if perr := t.notHereErr("server", name); errors.Is(err, config.ErrNotFound) && perr != nil {
				return perr
			}
			return localizedConfigErr(err, "server", args[0])
		}
		// CD-091: the user's choice is saved, and in a directory whose local config
		// config chooses a server, that one is still the one used here.
		if t.Local == nil {
			if eff, err := config.LoadEffective(); err == nil && eff.CurrentFromLocal() && eff.CurrentServer != name {
				fmt.Fprintln(cmd.ErrOrStderr(), tr("config.useShadowed", "File", eff.LocalFile, "Name", quoted(eff.CurrentServer)))
			}
		}
		return nil
	}}
	addScopeFlags(c)
	return c
}

// serverModify changes a saved server. §4.1 documents it and it carried no
// flags at all, so there was nothing it could change.
func serverModify() *cobra.Command {
	var host string
	c := &cobra.Command{
		Use:   "modify <name>",
		Short: "Change a saved server",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return usageError("config server modify <name> --host <host>")
			}
			st, err := openTarget(cmd)
			if err != nil {
				return err
			}
			args, err = argsOrAsk(cmd, args, usageError("config server modify <name> --host <host>"), chooseServerIn(st))
			if err != nil {
				return err
			}
			e, ok := st.FindServer(args[0])
			if !ok {
				if err := st.notHereErr("server", args[0]); err != nil {
					return err
				}
				return usageError(tr("error.noSuchServer", "Name", quoted(args[0])))
			}
			if !cmd.Flags().Changed("host") {
				// --host is the one thing modify can change, so a modify
				// without it is missing its input like any other.
				missing := usageError("config server modify <name> --host <host>")
				if !canAsk(cmd) {
					return missing
				}
				if host, err = typed("prompt.host")(cmd); err != nil {
					return missing
				}
			}
			if err := st.update(func(s *config.State) error {
				return s.SetServerHost(e.Name, host)
			}); err != nil {
				if errors.Is(err, config.ErrNotFound) {
					// Removed by somebody else since it was read.
					return usageError(tr("error.noSuchServer", "Name", quoted(e.Name)))
				}
				return serverSaveErr(err, e.Name, host)
			}
			fmt.Println(i18n.Localize(currentLang(cmd), "server.add.saved", map[string]any{"Name": e.Name}))
			return nil
		},
	}
	c.Flags().StringVar(&host, "host", "", "control host (e.g. control.example.com)")
	addScopeFlags(c)
	return c
}

func serverRemove() *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:     "remove <name>",
		Short:   "Delete a saved server",
		Aliases: []string{"rm"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return usageError("config server remove <name>")
			}
			s, err := openTarget(cmd)
			if err != nil {
				return err
			}
			args, err = argsOrAsk(cmd, args, usageError("config server remove <name>"), chooseServerIn(s))
			if err != nil {
				return err
			}
			mode := interactivityFor(cmd, s.User)
			if mode == interactive.ModeDisabled && !force {
				return &interactive.DestructiveWithoutForceError{What: "server remove"}
			}
			name := args[0]
			if e, ok := s.FindServer(name); ok {
				name = e.Name
			}
			if _, ok := s.Servers[name]; ok && !force {
				if err := confirmRemove(cmd, tr("server.remove.prompt", "Name", quoted(name))); err != nil {
					return err
				}
			}
			if err := s.update(func(st *config.State) error { return st.RemoveServer(name) }); err != nil {
				if perr := s.notHereErr("server", name); errors.Is(err, config.ErrNotFound) && perr != nil {
					return perr
				}
				return localizedConfigErr(err, "server", args[0])
			}
			return nil
		},
	}
	c.Flags().BoolVar(&force, "force", false, "skip confirmation")
	addScopeFlags(c)
	return c
}

// --- connection subcommands (local state) ---

func connectionAdd() *cobra.Command {
	var app string
	var host string
	var port servicePortValue
	var proto, sni string
	var tlsVerify, detach bool
	var insp inspectFlags
	var auto autoFlags
	var restart string
	c := &cobra.Command{
		Use:   "add <name>",
		Short: "Save a connection",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return usageError("config connection add <name> --app <prefix> --service-port <port>")
			}
			s, err := openTarget(cmd)
			if err != nil {
				return err
			}
			args, err = argsOrAsk(cmd, args, usageError("config connection add <name> --app <prefix> --service-port <port>"),
				typed("prompt.connectionName"))
			if err != nil {
				return err
			}
			mode := interactivityFor(cmd, s.User)
			if port.port == 0 && !port.auto {
				// The catalogue has carried connection.add.missingPort in all
				// three languages since the start; nothing emitted it, so the
				// user saw English whatever --lang said.
				msg := i18n.Localize(currentLang(cmd), "connection.add.missingPort", nil)
				if mode == interactive.ModeDisabled {
					return &interactive.MissingInputFatalError{What: "--service-port", Message: msg}
				}
				asked, err := askPort(cmd)
				if err != nil {
					return &interactive.MissingInputFatalError{What: "--service-port", Message: msg}
				}
				port.port = asked
			}
			// The rule the daemon API applies (config.CheckServicePort), in the
			// words connect and the port prompt already use. auto is not a
			// port and is checked by checkAuto below.
			if !port.auto && config.CheckServicePort(port.port) != nil {
				return usageError(tr("connection.add.invalidPort", "Value", quoted(strconv.Itoa(port.port))))
			}
			// A connection names no server: each run chooses one (CD-091).
			e := config.ConnectionEntry{
				Name: args[0], App: app,
				ServiceHost: host, ServicePort: port.port, ServiceAuto: port.auto,
				ServiceDir: auto.dir, ServicePortRange: auto.portRange,
				ServiceProtocol: proto, ServiceSNI: sni, ServiceTLSVerify: tlsVerify,
				RandomFallback: s.RandomFallback, Detach: detach,
			}
			if err := checkRestart(restart, s); err != nil {
				return err
			}
			e.Restart = restart
			if err := insp.check(); err != nil {
				return err
			}
			insp.applyAll(&e)
			// What `connect` would refuse is refused now (CD-094, CD-096): an
			// automatic port outside a local config, or what only narrows
			// one on a fixed port.
			if err := checkAuto(e, s.root()); err != nil {
				return err
			}
			if err := s.update(func(st *config.State) error {
				// The fallback the file says, as it says it now.
				e.RandomFallback = st.RandomFallback
				return st.AddConnection(e)
			}); err != nil {
				return localizedConfigErr(err, "connection", args[0])
			}
			fmt.Println(i18n.Localize(currentLang(cmd), "connection.add.saved", map[string]any{"Name": args[0]}))
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "requested public prefix")
	c.Flags().StringVar(&host, "service-host", upstream.DefaultHost,
		"host to forward to; a non-loopback address is allowed and is warned about (CD-024)")
	c.Flags().Var(&port, "service-port", "local upstream port, or auto in a local config")
	c.Flags().StringVar(&proto, "service-protocol", config.DefaultServiceProtocol, "http|https")
	c.Flags().StringVar(&sni, "service-sni", config.DefaultServiceSNI, "TLS server name")
	c.Flags().BoolVar(&tlsVerify, "service-tls-verify", false, "verify the upstream cert")
	c.Flags().BoolVar(&detach, "detach", false, "run this connection in the background without needing -d")
	c.Flags().StringVar(&restart, "restart", "", "what the daemon does with this connection when it starts: no|always|unless-stopped")
	insp.register(c)
	auto.register(c)
	addScopeFlags(c)
	return c
}

// checkRestart refuses a restart policy that is not one, and one for a
// local config: the daemon reads only the user config (CD-121), and a
// policy it never sees would be a setting that does nothing.
func checkRestart(restart string, t *writeTarget) error {
	var ce *config.ConnectionError
	if !errors.As(config.CheckRestart(restart, t.Local != nil), &ce) {
		return nil
	}
	if ce.Kind == config.ConnBadRestart {
		return usageError(tr("connection.restart.invalid", "Value", quoted(restart)))
	}
	return usageError(tr("connection.restart.localConfig"))
}

func connectionList() *cobra.Command {
	var jsonOut, noHeader bool
	c := alias("list", "ls", func(c *cobra.Command) {
		c.Short = "List saved connections"
		c.RunE = func(cmd *cobra.Command, args []string) error {
			eff, err := loadForList(cmd)
			if err != nil {
				return err
			}
			s := eff.State
			if jsonOut {
				// The stored shape, plus where it came from. servicePort is
				// "auto" for an automatic port, as in the file. The source is
				// spliced in rather than added by embedding: an embedded
				// ConnectionEntry would lend the row its MarshalJSON, and the
				// extra field would never be written.
				out := make([]json.RawMessage, 0, len(s.Connections))
				for _, name := range sortedKeys(s.Connections) {
					entry, _ := json.Marshal(s.Connections[name])
					src, _ := json.Marshal(sourceOf(eff, eff.ConnectionFromLocal(name)))
					row := append(entry[:len(entry)-1:len(entry)-1], `,"source":`...)
					out = append(out, append(append(row, src...), '}'))
				}
				b, _ := json.MarshalIndent(out, "", "  ")
				fmt.Println(string(b))
				return nil
			}
			rows := [][]string{}
			for _, name := range sortedKeys(s.Connections) {
				e := s.Connections[name]
				port := strconv.Itoa(e.ServicePort)
				if e.ServiceAuto {
					port = config.AutoPort
				}
				rows = append(rows, []string{name, e.App, port,
					sourceOf(eff, eff.ConnectionFromLocal(name))})
			}
			header, rows := sourceColumn(eff, tableHeader("table.name", "table.app", "table.port", "table.source"), rows)
			printTable(cmd.OutOrStdout(), header, rows, noHeader)
			return nil
		}
	})
	c.Flags().BoolVar(&jsonOut, "json", false, "emit JSON output")
	addNoHeaderFlag(c, &noHeader)
	addScopeFlags(c)
	return c
}

// connectionModify changes a saved connection. It carried no flags, which
// also broke doctor: CD-042 prints
// "qalum config connection modify <name> --service-protocol https"
// as the corrective command for a protocol mismatch, and that command failed
// with "unknown flag".
func connectionModify() *cobra.Command {
	var app, proto, sni, host, restart string
	var port servicePortValue
	var tlsVerify, detach bool
	var insp inspectFlags
	var auto autoFlags
	c := &cobra.Command{
		Use:   "modify <name>",
		Short: "Change a saved connection",
		RunE: func(cmd *cobra.Command, args []string) error {
			usage := usageError("config connection modify <name> [--app|--service-host|--service-port|--service-dir|--service-port-range|--service-protocol|--service-sni|--service-tls-verify|--detach|--inspect|--inspect-max-entries|--inspect-max-mb|--restart]")
			if err := insp.check(); err != nil {
				return err
			}
			if len(args) > 1 {
				return usage
			}
			st, err := openTarget(cmd)
			if err != nil {
				return err
			}
			args, err = argsOrAsk(cmd, args, usage, chooseConnectionIn(st))
			if err != nil {
				return err
			}
			e, ok := st.Connections[args[0]]
			if !ok {
				if err := st.notHereErr("connection", args[0]); err != nil {
					return err
				}
				return usageError(tr("error.noSuchConnection", "Name", quoted(args[0])))
			}
			if cmd.Flags().Changed("service-port") && !port.auto && config.CheckServicePort(port.port) != nil {
				return usageError(tr("connection.add.invalidPort", "Value", quoted(strconv.Itoa(port.port))))
			}
			var restartErr error
			changed := false
			// What the flags change, applied to the entry read here to check
			// it, and again to the entry as it is when it is written.
			var applied []func()
			for flag, apply := range map[string]func(){
				"app":          func() { e.App = app },
				"service-host": func() { e.ServiceHost = host },
				"service-port": func() {
					e.ServicePort, e.ServiceAuto = port.port, port.auto
					// A fixed port takes the place of an automatic one, and what
					// only narrowed the automatic one goes with it, as on
					// `connect` -- unless this same command sets it again, which
					// is then refused below rather than dropped.
					if !port.auto {
						if !cmd.Flags().Changed("service-dir") {
							e.ServiceDir = ""
						}
						if !cmd.Flags().Changed("service-port-range") {
							e.ServicePortRange = ""
						}
					}
				},
				"service-dir":         func() { e.ServiceDir = auto.dir },
				"service-port-range":  func() { e.ServicePortRange = auto.portRange },
				"service-protocol":    func() { e.ServiceProtocol = proto },
				"service-sni":         func() { e.ServiceSNI = sni },
				"service-tls-verify":  func() { e.ServiceTLSVerify = tlsVerify },
				"detach":              func() { e.Detach = detach },
				"inspect":             func() { e.Inspect = insp.on },
				"inspect-max-entries": func() { e.InspectMaxEntries = insp.maxEntries },
				"inspect-max-mb":      func() { e.InspectMaxMB = insp.maxMB },
				"restart": func() {
					if restartErr = checkRestart(restart, st); restartErr == nil {
						e.Restart = restart
					}
				},
			} {
				if cmd.Flags().Changed(flag) {
					apply()
					applied = append(applied, apply)
					changed = true
				}
			}
			if restartErr != nil {
				return restartErr
			}
			if !changed {
				// CD-031 in spirit: silently doing nothing and reporting
				// success is worse than saying what is missing.
				return usageError(tr("error.nothingToChange"))
			}
			if err := checkAuto(e, st.root()); err != nil {
				return err
			}
			name := args[0]
			if err := st.update(func(s *config.State) error {
				var ok bool
				if e, ok = s.Connections[name]; !ok {
					return config.ErrNotFound
				}
				for _, apply := range applied {
					apply()
				}
				check := e
				check.LocalRoot = st.root()
				if _, _, err := check.AutoFor(); err != nil {
					return err
				}
				s.Connections[name] = e
				return nil
			}); err != nil {
				var ae *config.AutoError
				if errors.As(err, &ae) {
					return autoConfigErr(err, e)
				}
				return localizedConfigErr(err, "connection", name)
			}
			fmt.Println(i18n.Localize(currentLang(cmd), "connection.add.saved", map[string]any{"Name": args[0]}))
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "requested public prefix")
	c.Flags().StringVar(&host, "service-host", upstream.DefaultHost,
		"host to forward to; a non-loopback address is allowed and is warned about (CD-024)")
	c.Flags().Var(&port, "service-port", "local upstream port, or auto in a local config")
	c.Flags().StringVar(&proto, "service-protocol", config.DefaultServiceProtocol, "http|https")
	c.Flags().StringVar(&sni, "service-sni", config.DefaultServiceSNI, "TLS server name")
	c.Flags().BoolVar(&tlsVerify, "service-tls-verify", false, "verify the upstream cert")
	c.Flags().BoolVar(&detach, "detach", false, "run this connection in the background without needing -d")
	c.Flags().StringVar(&restart, "restart", "", "what the daemon does with this connection when it starts: no|always|unless-stopped")
	insp.register(c)
	auto.register(c)
	addScopeFlags(c)
	return c
}

// inspectFlags are the CD-100/CD-102 settings `config connection add` and
// `modify` take. A documented setting needs a way to set it (CD-085).
type inspectFlags struct {
	on                bool
	maxEntries, maxMB int
}

func (f *inspectFlags) register(c *cobra.Command) {
	c.Flags().BoolVar(&f.on, "inspect", false, "record this connection's requests for qalum inspect")
	c.Flags().IntVar(&f.maxEntries, "inspect-max-entries", 0, "how many recorded requests to keep (0 = 100)")
	c.Flags().IntVar(&f.maxMB, "inspect-max-mb", 0, "how many megabytes of recorded requests to keep (0 = 32)")
}

func (f *inspectFlags) check() error {
	if config.CheckInspectLimits(f.maxEntries, f.maxMB) != nil {
		return usageError(tr("inspect.limitsNegative"))
	}
	return nil
}

func (f *inspectFlags) applyAll(e *config.ConnectionEntry) {
	e.Inspect, e.InspectMaxEntries, e.InspectMaxMB = f.on, f.maxEntries, f.maxMB
}

// servicePortValue is --service-port on the commands that save a connection:
// a port, or "auto" for the port a server started under the local config's root listens on (CD-094),
// which only a local config may hold -- checkAuto refuses it elsewhere.
//
// Anything else is refused by cobra in the words it used when the flag was an
// int, so a script that passed a bad port sees the same error as before.
type servicePortValue struct {
	port int
	auto bool
}

func (v *servicePortValue) String() string {
	if v.auto {
		return config.AutoPort
	}
	return strconv.Itoa(v.port)
}

func (v *servicePortValue) Set(s string) error {
	if s == config.AutoPort {
		v.port, v.auto = 0, true
		return nil
	}
	n, err := strconv.ParseInt(s, 0, 64)
	if err != nil {
		return err
	}
	v.port, v.auto = int(n), false
	return nil
}

func (v *servicePortValue) Type() string { return "port" }

// autoFlags are the settings that narrow an automatic port (CD-096), as
// `config init` takes them.
type autoFlags struct {
	dir, portRange string
}

func (f *autoFlags) register(c *cobra.Command) {
	c.Flags().StringVar(&f.dir, "service-dir", "", "with auto: the subdirectory of the local config's root the server is started in")
	c.Flags().StringVar(&f.portRange, "service-port-range", "", "with auto: the ports to look in, as lo-hi")
}

// checkAuto refuses what `connect` would refuse about a connection's
// automatic port, while the person who typed it is here: "auto" outside a
// local config, a serviceDir leaving the local config, a bad range, or either of
// those on a fixed port. root is the local config's root, empty for the user's own
// config.
func checkAuto(e config.ConnectionEntry, root string) error {
	e.LocalRoot = root
	if _, _, err := e.AutoFor(); err != nil {
		return autoConfigErr(err, e)
	}
	return nil
}

func connectionRemove() *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:     "remove <name>",
		Short:   "Delete a saved connection",
		Aliases: []string{"rm"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return usageError("config connection remove <name>")
			}
			s, err := openTarget(cmd)
			if err != nil {
				return err
			}
			args, err = argsOrAsk(cmd, args, usageError("config connection remove <name>"), chooseConnectionIn(s))
			if err != nil {
				return err
			}
			mode := interactivityFor(cmd, s.User)
			if mode == interactive.ModeDisabled && !force {
				return &interactive.DestructiveWithoutForceError{What: "connection remove"}
			}
			if _, ok := s.Connections[args[0]]; ok && !force {
				if err := confirmRemove(cmd, tr("connection.remove.prompt", "Name", quoted(args[0]))); err != nil {
					return err
				}
			}
			// Invariant 11: removing a connection never releases a hostname.
			// Said once it is true: a local config refused on saving (CD-092)
			// still has the connection.
			if err := s.update(func(st *config.State) error { return st.RemoveConnection(args[0]) }); err != nil {
				if perr := s.notHereErr("connection", args[0]); errors.Is(err, config.ErrNotFound) && perr != nil {
					return perr
				}
				return localizedConfigErr(err, "connection", args[0])
			}
			fmt.Println(i18n.Localize(currentLang(cmd), "connection.remove.confirmation", map[string]any{"Name": args[0]}))
			return nil
		},
	}
	c.Flags().BoolVar(&force, "force", false, "skip confirmation")
	addScopeFlags(c)
	return c
}

// --- helpers ---

// alias builds a command reachable under both its canonical name and the
// documented short form (§4). cobra dispatches on Aliases directly; the
// earlier version accepted `short` and discarded it, so `ls` and `rm` were
// documented but unrecognised.
func alias(canonical, short string, configure func(*cobra.Command)) *cobra.Command {
	c := &cobra.Command{Use: canonical, Aliases: []string{short}}
	configure(c)
	return c
}

func usageError(msg string) error {
	return exitErr{msg: msg, code: exitcode.UsageConfigError}
}

type exitErr struct {
	msg  string
	code int
}

func (e exitErr) Error() string { return e.msg }
func (e exitErr) Code() int     { return e.code }

// currentLang resolves CD-060 in full: --lang, QALUM_LANG, the saved
// setting, the system locale, then en. It used to pass an empty configLang, so
// the tier `config lang` writes to was never consulted.
func currentLang(cmd *cobra.Command) string { return langFor(cmd) }

// serverSaveErr says why a server could not be saved, in the display language.
// An address or a name that is not usable is a usage error (exit 2): retrying
// the same input will not change the answer.
func serverSaveErr(err error, name, host string) error {
	var dup *config.DuplicateHostError
	switch {
	case errors.Is(err, config.ErrInvalidServerURL):
		return usageError(tr("error.invalidServerURL", "Value", quoted(host)))
	case errors.Is(err, config.ErrInvalidServerName):
		return usageError(tr("error.invalidServerName", "Name", quoted(name)))
	case errors.As(err, &dup):
		return usageError(tr("error.serverHostTaken", "Host", quoted(host), "Name", quoted(dup.Existing)))
	}
	return localizedConfigErr(err, "server", name)
}

// localizedConfigErr says what the store's sentinel errors mean in the display
// language. The sentinels read "config: already exists" and "config: not found",
// which name neither the thing nor what to do about it, and are English whatever
// --lang says. Any other error passes through untouched.
func localizedConfigErr(err error, kind, name string) error {
	server := kind == "server"
	switch {
	case errors.Is(err, config.ErrAlreadyExists) && server:
		return errors.New(tr("error.serverExists", "Name", quoted(name)))
	case errors.Is(err, config.ErrAlreadyExists):
		return errors.New(tr("error.connectionExists", "Name", quoted(name)))
	case errors.Is(err, config.ErrNotFound) && server:
		return errors.New(tr("error.noSuchServer", "Name", quoted(name)))
	case errors.Is(err, config.ErrNotFound):
		return errors.New(tr("error.noSuchConnection", "Name", quoted(name)))
	}
	return err
}
