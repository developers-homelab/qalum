package commands

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/diagnose"
	"github.com/spf13/cobra"
)

// local_cmds.go is the commands' side of the local config layer (CD-090 …
// CD-093): reading names through it, saying what is wrong with a local config
// config in the user's language, and `config init`, which creates one. Which
// config a write goes to is write_target.go.

// loadEffective reads the configuration a command resolves names through: the
// user's own with the working directory's local config laid over it. A
// local config that cannot be used is a configuration error, named with the
// file it is in, rather than a reason to quietly fall back to the user's
// config alone: that would open a different tunnel from the one the local config
// describes.
func loadEffective() (*config.Effective, error) {
	eff, err := config.LoadEffective()
	if err != nil {
		return nil, effectiveErr(err)
	}
	return eff, nil
}

func effectiveErr(err error) error {
	var conflict *config.ServerConflictError
	var pfe *config.LocalFileError
	switch {
	case errors.As(err, &conflict):
		return usageError(tr("local.serverConflict", "File", conflict.File, "Name", quoted(conflict.Name),
			"Local", conflict.LocalConfigHost, "User", conflict.UserHost))
	case errors.As(err, &pfe):
		return usageError(tr("local.unreadable", "File", pfe.File, "Err", pfe.Err.Error()))
	}
	return wrap("error.loadConfig", err)
}

// autoConfigErr says what is wrong with an automatic port's settings
// (CD-094, CD-096). Every one is a usage error: the file has to change.
func autoConfigErr(err error, conn config.ConnectionEntry) error {
	var ae *config.AutoError
	if !errors.As(err, &ae) {
		return err
	}
	// The wording is the daemon's too (diagnose.AutoConfigMessage).
	return usageError(diagnose.AutoConfigMessage(tr, err, conn))
}

// sourceOf is where a listed entry came from: "user", or the local config's
// path.
func sourceOf(eff *config.Effective, fromLocal bool) string {
	return eff.SourceOf(fromLocal)
}

// sourceColumn drops a listing's last column, SOURCE, where no local config
// was found: every entry is then the user's, and the table stays exactly what
// it was before local configs existed, for whoever reads it by column. --json
// carries source either way, as an added field.
func sourceColumn(eff *config.Effective, header []string, rows [][]string) ([]string, [][]string) {
	if eff.LocalFile != "" {
		return header, rows
	}
	for i, r := range rows {
		rows[i] = r[:len(r)-1]
	}
	return header[:len(header)-1], rows
}

// localOnlyErr is a write command given --global asked to change an entry
// only the local config has. It writes the user's config (CD-093), where
// the entry is not, and saying "no such connection" about a name `config
// connection list` just showed would be wrong in a different way.
func localOnlyErr(kind, name string) error {
	eff, err := config.LoadEffective()
	if err != nil {
		return nil
	}
	in := eff.ConnectionFromLocal(name)
	if kind == "server" {
		in = eff.ServerFromLocal(name)
	}
	if !in {
		return nil
	}
	return usageError(tr("config.localOnly", "Name", quoted(name), "File", eff.LocalFile))
}

// initErr says why a local config could not be created.
func initErr(path string, err error) error {
	switch {
	case errors.Is(err, config.ErrLocalExists):
		return usageError(tr("init.exists", "File", path))
	case errors.Is(err, config.ErrLocalIsUserConfig):
		return usageError(tr("init.userConfig", "File", path))
	}
	return wrap("error.saveConfig", err)
}

// newConfigInitCmd is `config init` (CD-093): it creates the local config in
// the working directory, as `git init` creates a repository's. From then on
// the write commands run inside the local config write it.
func newConfigInitCmd() *cobra.Command {
	var app, server, port, dir, portRange string
	c := &cobra.Command{
		Use:   "init [name]",
		Short: "Create a local config in this directory",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			wd, err := config.LocalSearchDir()
			if err != nil {
				return err
			}
			user, err := config.Load()
			if err != nil {
				return wrap("error.loadConfig", err)
			}
			var in config.LocalInit
			if cmd.Flags().Changed("server") {
				// The server goes into the file whole, so whoever clones the
				// local config learns where it is; the key stays theirs to get.
				found, ok := user.FindServer(server)
				if !ok {
					return usageError(tr("error.noSuchServer", "Name", quoted(server)))
				}
				in.Server = &found
			}
			if len(args) == 1 {
				// serviceDir and servicePortRange are set whatever the port, so
				// the check below refuses them on a fixed one rather than this
				// command dropping them without a word.
				conn := config.ConnectionEntry{Name: args[0], App: app, ServiceDir: dir, ServicePortRange: portRange}
				if conn.App == "" {
					conn.App = args[0]
				}
				// The connection names no server: --server becomes the
				// local config's currentServer, which every run here uses.
				switch port {
				case config.AutoPort:
					conn.ServiceAuto = true
				default:
					n, err := strconv.Atoi(port)
					if err != nil || n < 1 || n > 65535 {
						return usageError(tr("init.invalidPort", "Value", quoted(port)))
					}
					conn.ServicePort = n
				}
				// What `connect` would refuse is refused now, while the
				// person who typed it is here.
				check := conn
				check.LocalRoot = wd
				if _, _, err := check.AutoFor(); err != nil {
					return autoConfigErr(err, conn)
				}
				in.Connection = &conn
			} else if cmd.Flags().Changed("app") || cmd.Flags().Changed("service-port") ||
				cmd.Flags().Changed("service-dir") || cmd.Flags().Changed("service-port-range") {
				return usageError(tr("init.flagsNeedName"))
			}

			// A local config further up is shadowed from here down; say so, since the
			// file being created changes what every command here reads.
			_, parent, _ := config.FindLocal(wd)

			path, err := config.InitLocal(wd, in)
			if err != nil {
				return initErr(path, err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, tr("init.created", "File", path))
			if parent != "" && !config.SamePath(parent, wd) {
				fmt.Fprintln(cmd.ErrOrStderr(), tr("init.shadows", "Root", parent))
			}
			if in.Connection != nil {
				fmt.Fprintln(out, tr("init.next", "Name", in.Connection.Name))
			}
			if in.Server == nil && user.CurrentServer == "" {
				fmt.Fprintln(cmd.ErrOrStderr(), tr("init.noServer"))
			}
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&app, "app", "", "requested public prefix")
	f.StringVar(&server, "server", "", "a saved server to record in the local config")
	f.StringVar(&port, "service-port", config.AutoPort,
		"local upstream port, or auto for the port a server started in this directory listens on")
	f.StringVar(&dir, "service-dir", "", "with auto: the subdirectory of the local config's root the server is started in")
	f.StringVar(&portRange, "service-port-range", "", "with auto: the ports to look in, as lo-hi")
	return c
}
