package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/spf13/cobra"
)

// connection_rename.go is `config connection rename <name> <new-name>`. It is
// a command of its own rather than a `modify --name`: a rename is not one
// more setting. What remote.json and daemon-state.json keep by the
// connection's name has to move with it -- above all the servers it is
// excluded from, or it becomes operable there (RM-050) -- and a tunnel running
// under the old name has to be closed first. daemon.RenameConnection does all
// of it, for this command and for the daemon API alike.

func connectionRename() *cobra.Command {
	c := &cobra.Command{
		Use:   "rename <name> <new-name>",
		Short: "Rename a saved connection",
		RunE: func(cmd *cobra.Command, args []string) error {
			usage := usageError("config connection rename <name> <new-name>")
			if len(args) > 2 {
				return usage
			}
			t, err := openTarget(cmd)
			if err != nil {
				return err
			}
			args, err = argsOrAsk(cmd, args, usage, chooseConnectionIn(t))
			if err != nil {
				return err
			}
			args, err = argsOrAsk(cmd, args, usage, chooseConnectionIn(t), askNewConnectionName(args[0]))
			if err != nil {
				return err
			}
			old, newName := args[0], args[1]
			if config.ValidateConnectionName(newName) != nil {
				return usageError(tr("connection.rename.invalidName", "Name", quoted(newName)))
			}
			if _, ok := t.Connections[old]; !ok {
				if err := t.notHereErr("connection", old); err != nil {
					return err
				}
				return usageError(tr("error.noSuchConnection", "Name", quoted(old)))
			}
			opts := daemon.RenameOptions{Old: old, New: newName, Running: runningTunnel(cmd.Context())}
			if t.Local != nil {
				opts.Local, opts.User = t.Local, t.User
			}
			_, err = daemon.RenameConnection(opts)
			if err != nil {
				return renameErr(err, old, newName)
			}
			fmt.Println(tr("connection.rename.done", "Old", quoted(old), "New", quoted(newName)))
			warnRenameShadow(cmd, t, newName)
			return nil
		},
	}
	addScopeFlags(c)
	return c
}

// askNewConnectionName asks for the name connection old is to take.
func askNewConnectionName(old string) asker {
	return func(cmd *cobra.Command) (string, error) {
		return prompterFor(cmd).Ask(tr("prompt.renameConnection", "Name", quoted(old)), func(s string) error {
			if config.ValidateConnectionName(s) != nil {
				return errors.New(tr("connection.rename.invalidName", "Name", quoted(s)))
			}
			return nil
		})
	}
}

// runningTunnel reports whether the daemon has a tunnel running under a name.
// It asks only a daemon that is already running and never starts one
// (CD-015): with no daemon there is no tunnel. A daemon that is there and
// cannot be asked is an error -- whether a tunnel runs is then not known.
func runningTunnel(ctx context.Context) func(string) (bool, error) {
	return func(name string) (bool, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		c, err := dialDaemon(ctx)
		if errors.Is(err, daemon.ErrNoDaemon) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		defer c.Close()
		tunnels, err := c.Tunnels(ctx)
		if err != nil {
			return false, err
		}
		for _, tn := range tunnels {
			if tn.Name != name {
				continue
			}
			switch tn.State {
			case daemon.StateConnecting, daemon.StateConnected, daemon.StateReconnecting:
				return true, nil
			}
		}
		return false, nil
	}
}

// renameErr words what daemon.RenameConnection refused or could not finish.
func renameErr(err error, old, newName string) error {
	var re *daemon.RenameError
	switch {
	case errors.Is(err, config.ErrInvalidConnectionName):
		return usageError(tr("connection.rename.invalidName", "Name", quoted(newName)))
	case errors.Is(err, daemon.ErrTunnelRunning):
		return usageError(tr("connection.rename.tunnelRunning", "Name", quoted(old), "Command", "qalum disconnect "+old))
	case errors.As(err, &re):
		key := map[string]string{
			daemon.RenameStepPrepare: "connection.rename.prepareFailed",
			daemon.RenameStepRemote:  "connection.rename.remoteFailed",
			daemon.RenameStepState:   "connection.rename.stateFailed",
		}[re.Step]
		return exitErr{msg: tr(key, "Old", quoted(old), "New", quoted(newName), "Err", re.Err.Error()),
			code: exitcode.Unspecified}
	case errors.Is(err, config.ErrAlreadyExists):
		return usageError(tr("error.connectionExists", "Name", quoted(newName)))
	case errors.Is(err, config.ErrNotFound):
		return usageError(tr("error.noSuchConnection", "Name", quoted(old)))
	}
	var se *config.StoreError
	if errors.As(err, &se) {
		if se.Op == "load" {
			return wrap("error.loadConfig", se.Err)
		}
		return wrap("error.saveConfig", se.Err)
	}
	var conflict *config.ServerConflictError
	if errors.As(err, &conflict) {
		return effectiveErr(err)
	}
	return err
}

// warnRenameShadow says when the new name is also a connection of the other
// config: under the local config, the local config's connection of a name
// takes the place of the user config's (CD-091).
func warnRenameShadow(cmd *cobra.Command, t *writeTarget, newName string) {
	if t.Local != nil {
		if _, ok := t.User.Connections[newName]; ok {
			fmt.Fprintln(cmd.ErrOrStderr(), tr("connection.rename.shadowsUser", "Name", quoted(newName), "File", t.Local.File))
		}
		return
	}
	p, err := config.OpenLocal()
	if err != nil {
		return
	}
	if _, ok := p.Connections[newName]; ok {
		fmt.Fprintln(cmd.ErrOrStderr(), tr("connection.rename.shadowedByLocal", "Name", quoted(newName), "File", p.File))
	}
}
