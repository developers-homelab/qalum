package commands

import (
	"errors"
	"fmt"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/spf13/cobra"
)

// write_target.go decides which config a command writes or lists (CD-093),
// the way `git config` does: under a local config the local config (`config
// init` made it, as `git init` makes .git/config), --global the user's own
// ~/.qalum/config, --local the local config's explicitly. Where there is no local config the
// user's own is the only one there is, unless --local asked for a local config's:
// then it is an error that says to run config init, or, when somebody can be
// asked, the question whether to run it here.
//
// The decision itself is config.OpenTarget and config.LoadForList, which the
// daemon API makes from the directory a client names; this file adds what
// only a command has: the flags, the question, and the user's language.

const (
	flagGlobal = "global"
	flagLocal  = "local"
)

// configScope is which config a command was told to use.
type configScope = config.Scope

const (
	scopeDefault = config.ScopeDefault
	scopeGlobal  = config.ScopeGlobal
	scopeLocal   = config.ScopeLocal
)

// addScopeFlags gives a config command --global and --local.
func addScopeFlags(c *cobra.Command) {
	c.Flags().Bool(flagGlobal, false, "the user config (~/.qalum/config) only, as git config --global")
	c.Flags().Bool(flagLocal, false, "the local config (the nearest .qalum/config) only; under a local config, writes go there anyway")
}

func scopeOf(cmd *cobra.Command) (configScope, error) {
	global, _ := cmd.Flags().GetBool(flagGlobal)
	local, _ := cmd.Flags().GetBool(flagLocal)
	switch {
	case global && local:
		return scopeDefault, usageError(tr("config.scopeExclusive"))
	case global:
		return scopeGlobal, nil
	case local:
		return scopeLocal, nil
	}
	return scopeDefault, nil
}

// noLocalErr is --local where there is no local config. It names where
// the search started and says to run config init; it is never a quiet write
// to the user config.
func noLocalErr() error {
	dir, _ := config.LocalSearchDir()
	return usageError(tr("local.none", "Dir", dir))
}

// localForWrite is the local config a write given --local goes to. Where
// there is none, somebody who can be asked is asked whether to create one in
// the working directory, as `config init` would; without anybody to ask, or
// on any answer but yes, it is noLocalErr.
func localForWrite(cmd *cobra.Command) (*config.Local, error) {
	p, err := config.OpenLocal()
	switch {
	case err == nil:
		return p, nil
	case !errors.Is(err, config.ErrNoLocal):
		return nil, effectiveErr(err)
	}
	// --json keeps stdout for its events, and is not asked anything there
	// either (as on `connect`).
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON || !canAsk(cmd) {
		return nil, noLocalErr()
	}
	dir, err := config.LocalSearchDir()
	if err != nil {
		return nil, err
	}
	if !prompterFor(cmd).Confirm(tr("local.askInit", "Dir", dir)) {
		return nil, noLocalErr()
	}
	path, err := config.InitLocal(dir, config.LocalInit{})
	if err != nil {
		return nil, initErr(path, err)
	}
	fmt.Fprintln(cmd.ErrOrStderr(), tr("init.created", "File", path))
	p, err = config.OpenLocal()
	if err != nil {
		return nil, effectiveErr(err)
	}
	return p, nil
}

// writeTarget is the config a write command changes: config.Target, with
// its errors worded in the user's language.
type writeTarget struct {
	*config.Target
}

// openTarget opens the config this invocation writes.
func openTarget(cmd *cobra.Command) (*writeTarget, error) {
	scope, err := scopeOf(cmd)
	if err != nil {
		return nil, err
	}
	if scope == scopeLocal {
		user, err := config.Load()
		if err != nil {
			return nil, wrap("error.loadConfig", err)
		}
		p, err := localForWrite(cmd)
		if err != nil {
			return nil, err
		}
		return &writeTarget{config.LocalTarget(p, user)}, nil
	}
	dir := ""
	if scope == scopeDefault {
		if dir, err = config.LocalSearchDir(); err != nil {
			// The local config cannot be looked for, which is not the same
			// as there being none (CD-090).
			return nil, effectiveErr(err)
		}
	}
	t, err := config.OpenTarget(dir, scope)
	var se *config.StoreError
	switch {
	case errors.As(err, &se):
		return nil, wrap("error.loadConfig", se.Err)
	case err != nil:
		// A local config that is there and cannot be used is an error,
		// not a reason to write the user's instead (CD-090).
		return nil, effectiveErr(err)
	}
	return &writeTarget{t}, nil
}

// update makes change to the file this command writes and saves it
// (config.Target.Update: the user config under its lock, D3). change runs
// under the lock, so it must not word an error (tr reads the saved language,
// and with it the config): it returns the store's own error, worded
// afterwards.
func (t *writeTarget) update(change func(*config.State) error) error {
	err := t.Update(change)
	var se *config.StoreError
	var conflict *config.ServerConflictError
	switch {
	case errors.As(err, &conflict):
		return effectiveErr(err)
	case errors.As(err, &se) && se.Op == "load":
		return wrap("error.loadConfig", se.Err)
	case errors.As(err, &se) && t.Local != nil:
		return wrap("error.saveConfig", se.Err)
	case errors.As(err, &se):
		// What saving the user config returned, unwrapped as it was.
		return se.Err
	}
	return err
}

// root is the local config's root an automatic port is looked for under, and empty
// for the user config, where there is none (CD-094).
func (t *writeTarget) root() string { return t.Root() }

// serverRef resolves the server a current-server choice names, by name or
// address, to its name in the file being written (config.Target.ServerRef:
// in a local config, one only the user has is copied in whole).
func (t *writeTarget) serverRef(arg string) (string, error) {
	name, err := t.ServerRef(arg)
	var copyErr *config.ServerCopyError
	switch {
	case errors.As(err, &copyErr):
		return "", serverSaveErr(copyErr.Err, copyErr.Server.Name, copyErr.Server.Host)
	case err != nil:
		return "", usageError(tr("error.noSuchServer", "Name", quoted(arg)))
	}
	return name, nil
}

// notHereErr is a write command asked to change an entry the other config has
// and this one does not. Saying "no such server" about a name `config server
// list` just showed would be wrong; this says where it is and how to reach it.
// nil when neither has it.
func (t *writeTarget) notHereErr(kind, name string) error {
	if t.Local == nil {
		return localOnlyErr(kind, name)
	}
	if !t.InUserOnly(kind, name) {
		return nil
	}
	return usageError(tr("config.userOnly", "Name", quoted(name), "File", t.Local.File))
}

// chooseServerIn and chooseConnectionIn ask which entry of the file being
// written: a name from the other file would only be refused afterwards.
func chooseServerIn(t *writeTarget) asker {
	return func(cmd *cobra.Command) (string, error) {
		return chooseFrom(cmd, "prompt.chooseServer", sortedKeys(t.Servers), "prompt.noServers")
	}
}

func chooseConnectionIn(t *writeTarget) asker {
	return func(cmd *cobra.Command) (string, error) {
		return chooseFrom(cmd, "prompt.chooseConnection", sortedKeys(t.Connections), "prompt.noConnections")
	}
}

// loadForList is what `config … list` shows: the merged view by default
// (CD-091), or with --global or --local that one file alone, as
// `git config --list --global|--local` (config.LoadForList).
func loadForList(cmd *cobra.Command) (*config.Effective, error) {
	scope, err := scopeOf(cmd)
	if err != nil {
		return nil, err
	}
	switch scope {
	case scopeGlobal:
		eff, err := config.LoadForList("", scopeGlobal)
		if err != nil {
			return nil, wrap("error.loadConfig", err)
		}
		return eff, nil
	case scopeLocal:
		dir, err := config.LocalSearchDir()
		if err != nil {
			return nil, effectiveErr(err)
		}
		eff, err := config.LoadForList(dir, scopeLocal)
		switch {
		case errors.Is(err, config.ErrNoLocal):
			return nil, noLocalErr()
		case err != nil:
			return nil, effectiveErr(err)
		}
		return eff, nil
	}
	return loadEffective()
}
