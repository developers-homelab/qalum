package commands

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/developers-homelab/qalum/internal/cli/plugin"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// plugins.go runs CLI plugins and lists them in `qalum --help` (CD-129).
// A built-in command always wins: only a name no built-in command or alias has
// reaches a plugin, and an invalid or missing plugin is the unknown command it
// was before.

// The boundaries, swapped by unit tests so no process is started.
var (
	pluginMetadata   plugin.Fetcher = plugin.ExecMetadata
	pluginRun                       = plugin.Run
	pluginExecutable                = os.Executable
)

type pluginStdio struct {
	in       io.Reader
	out, err io.Writer
}

// runPlugin runs `qalum <name> …` as qalum-<name>, with the arguments
// exactly as given (the name first), and returns its exit code. ran is false
// when it is not a plugin's to answer: cobra then runs the built-in command or
// reports the unknown one, as without plugins.
func runPlugin(args []string, stdio pluginStdio) (code int, ran bool) {
	name, ok := pluginName(args)
	if !ok {
		return 0, false
	}
	builtins := builtinNames(New())
	if builtins[name] {
		return 0, false
	}
	dirs, _, err := pluginDirs()
	if err != nil {
		// Without the user config the search order is unknown, and guessing it
		// could run a different file of the same name.
		fmt.Fprintln(stdio.err, wrap("error.loadConfig", err))
		return exitcode.UsageConfigError, true
	}
	p, found := plugin.Find(context.Background(), dirs, name, builtins, pluginMetadata)
	if !found || p.Err != nil {
		return 0, false
	}
	code, err = pluginRun(p.Path, args, stdio.in, stdio.out, stdio.err)
	if err != nil {
		fmt.Fprintln(stdio.err, tr("plugin.runFailed", "Name", name, "Path", p.Path, "Err", err))
		return exitcode.Unspecified, true
	}
	return code, true
}

// pluginName is the first argument after the global flags, when it can name a
// plugin. Anything the global flags cannot parse — -h, a command's own flag,
// an argument after `--` — is left to cobra.
func pluginName(args []string) (string, bool) {
	fs := pflag.NewFlagSet("qalum", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.SetInterspersed(false)
	addGlobalFlags(fs)
	if err := fs.Parse(args); err != nil {
		return "", false
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return "", false
	}
	if i := len(args) - len(rest); i > 0 && args[i-1] == "--" {
		return "", false
	}
	if !plugin.ValidName(rest[0]) {
		return "", false
	}
	return rest[0], true
}

// builtinNames are the root's commands and their aliases, cobra's help and
// completion commands included.
func builtinNames(root *cobra.Command) map[string]bool {
	names := map[string]bool{"help": true, "completion": true}
	for _, c := range root.Commands() {
		names[c.Name()] = true
		for _, a := range c.Aliases {
			names[a] = true
		}
	}
	return names
}

// pluginDirs reads cliPluginsExtraDirs from the user config only: a local
// config is a stranger's file, and a directory it named would be code that
// qalum runs (CD-091).
func pluginDirs() ([]string, []plugin.Problem, error) {
	st, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	home, err := config.Home()
	if err != nil {
		return nil, nil, err
	}
	dirs, problems := plugin.Dirs(st.CliPluginsExtraDirs, home, pluginExecutable)
	return dirs, problems, nil
}

// helpRow is one line of a help's command list: a built-in command, or a
// plugin marked with *.
type helpRow struct {
	Name   string // the name and its mark: a space, or * for a plugin
	Width  int    // the column the description starts at
	Short  string
	plugin bool
}

// pluginView is what the root's help shows for plugins, worked out by the help
// function before the template runs: a template is no place to run plugins.
type pluginView struct {
	valid   []helpRow // valid and not Hidden, by name: Name and Short only
	invalid string    // the invalid-plugins section, or empty
}

// helpPlugins is the root help's pluginView while it renders.
var helpPlugins pluginView

// commandRows is the command list of cmd's help. As docker/cli's
// decoratedName does, every name carries one more character — a space, or *
// for a plugin — and on the root the plugins join the commands in name order.
// With no plugin to show, the list is cobra's to the byte.
func commandRows(cmd *cobra.Command) []helpRow {
	var rows []helpRow
	pad := 0
	for _, c := range cmd.Commands() {
		if c.IsAvailableCommand() || c.Name() == "help" {
			rows = append(rows, helpRow{Name: c.Name(), Short: c.Short})
			pad = c.NamePadding()
		}
	}
	if !cmd.HasParent() && len(helpPlugins.valid) > 0 {
		for _, p := range helpPlugins.valid {
			rows = append(rows, helpRow{Name: p.Name, Short: p.Short, plugin: true})
			pad = max(pad, pluginPad(p.Name))
		}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	}
	for i := range rows {
		mark := " "
		if rows[i].plugin {
			mark = "*"
		}
		rows[i].Name += mark
		rows[i].Width = pad + 1
	}
	return rows
}

// pluginPad is the padding a plugin's name needs in the command list: room
// for the name, its *, and the space before the description. (A command's
// own name needs only NamePadding: its mark is that space.)
func pluginPad(name string) int { return len(name) + 1 }

// pluginHelp works out the root help's plugins: the valid ones with their
// description in the display language (Hidden ones left out), and the section
// of invalid ones and of directories that could not be searched, each with
// why.
func pluginHelp(root *cobra.Command) pluginView {
	type row struct{ name, text string }
	var view pluginView
	var invalid []row
	dirs, problems, err := pluginDirs()
	if err != nil {
		invalid = append(invalid, row{"config", wrap("error.loadConfig", err).Error()})
	} else {
		catalogue := i18n.Catalogue(displayLang())
		plugins, more := plugin.Discover(context.Background(), dirs, builtinNames(root), pluginMetadata)
		for _, p := range plugins {
			switch {
			case p.Err != nil:
				invalid = append(invalid, row{p.Name, pluginReason(p.Err) + " (" + p.Path + ")"})
			case !p.Metadata.Hidden:
				view.valid = append(view.valid, helpRow{Name: p.Name, Short: p.Metadata.Description(catalogue)})
			}
		}
		for _, pr := range append(problems, more...) {
			invalid = append(invalid, row{pr.Dir, pluginReason(pr.Err)})
		}
	}
	if len(invalid) == 0 {
		return view
	}
	// The section lines up with the command list, or with its own longest
	// name when that is longer; a directory path that long goes unpadded.
	pad := 0
	for _, c := range root.Commands() {
		pad = c.NamePadding()
		break
	}
	for _, p := range view.valid {
		pad = max(pad, pluginPad(p.Name)) // the command list is that wide too
	}
	for _, r := range invalid {
		if len(r.name) > pad && len(r.name) <= 24 {
			pad = len(r.name)
		}
	}
	var b strings.Builder
	b.WriteString("\n\n" + tr("help.tpl.invalidPlugins"))
	for _, r := range invalid {
		fmt.Fprintf(&b, "\n  %-*s %s", pad, r.name, r.text)
	}
	view.invalid = b.String()
	return view
}

// pluginReason words why a plugin or a directory is not used.
func pluginReason(e *plugin.Error) string {
	switch e.Reason {
	case plugin.BadName:
		return tr("plugin.invalid.name")
	case plugin.Builtin:
		return tr("plugin.invalid.builtin")
	case plugin.MetadataFailed:
		return tr("plugin.invalid.metadataFailed", "Command", plugin.MetadataCommand, "Err", e.Detail)
	case plugin.MetadataInvalid:
		return tr("plugin.invalid.metadataInvalid", "Err", e.Detail)
	case plugin.SchemaVersion:
		return tr("plugin.invalid.schemaVersion", "Version", quoted(e.Detail))
	case plugin.RelativeDir:
		return tr("plugin.dir.relative")
	case plugin.UnreadableDir:
		return tr("plugin.dir.unreadable", "Err", e.Detail)
	case plugin.NoExecutableDir:
		return tr("plugin.dir.executable", "Err", e.Detail)
	}
	return e.Error()
}
