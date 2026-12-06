package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/pflag"
)

// The command line. The CLI runs a plugin with its own arguments, unchanged
// (CD-129): its global flags first, then the plugin's name, then the rest:
//
//	qalum --lang ja compose -f shop.yaml up -d web
//	→ qalum-compose --lang ja compose -f shop.yaml up -d web
//
// The CLI's global flags (--lang, --interactive, --no-interactive) are also
// taken after the plugin's name, as the CLI takes them after a command.

const metadataCommand = "qalum-cli-plugin-metadata"

// pluginName is the name the CLI runs this plugin by: `qalum compose`.
const pluginName = "compose"

// Commands (ST-032).
const (
	cmdUp     = "up"
	cmdDown   = "down"
	cmdPs     = "ps"
	cmdLogs   = "logs"
	cmdConfig = "config"
)

var commands = []string{cmdUp, cmdDown, cmdPs, cmdLogs, cmdConfig}

// invocation is what the command line asks for.
type invocation struct {
	metadata bool
	help     bool // print the usage of command ("" is the plugin's)

	lang        string
	interactive string // "true", "false", or "" when no flag was given (CD-030)

	command string
	file    string // -f: the stack file as given

	// up
	detach   bool
	profiles []string
	server   string
	// up, logs: connection names as the stack file names them
	connections []string
	// down
	removeOrphans bool
	// logs
	follow bool
}

// usageError is a command line that cannot be run (exit 2, CD-031).
type usageError struct {
	msgID string
	pairs []any
}

func (e *usageError) Error() string { return e.msgID }

func newUsageError(id string, pairs ...any) *usageError { return &usageError{msgID: id, pairs: pairs} }

// parseArgs reads the arguments the plugin was started with.
func parseArgs(args []string) (*invocation, error) {
	inv := &invocation{}
	if len(args) == 1 && args[0] == metadataCommand {
		inv.metadata = true
		return inv, nil
	}

	// The plugin's name follows the CLI's global flags. A direct start
	// (qalum-compose up) has no name and is taken the same way. Options of
	// `qalum compose` itself come before the command, as docker compose
	// takes them: -f is the stack file there (`logs -f` follows).
	rest, err := parseLeading(args, inv)
	if err != nil {
		return inv, err
	}
	if len(rest) > 0 && rest[0] == pluginName {
		if rest, err = parseLeading(rest[1:], inv); err != nil {
			return inv, err
		}
	}
	if len(rest) == 0 {
		// `qalum compose` alone is a request for its usage.
		inv.help = true
		return inv, nil
	}
	if rest[0] == "help" {
		inv.help = true
		if len(rest) > 1 && isCommand(rest[1]) {
			inv.command = rest[1]
		}
		return inv, nil
	}
	if inv.help {
		return inv, nil
	}
	if !isCommand(rest[0]) {
		return inv, newUsageError("usage.unknownCommand", "Name", rest[0])
	}
	inv.command = rest[0]

	fs := pflag.NewFlagSet(pluginName+" "+inv.command, pflag.ContinueOnError)
	quiet(fs)
	addGlobalFlags(fs, inv)
	fs.BoolVarP(&inv.help, "help", "h", false, "")
	switch inv.command {
	case cmdLogs:
		// docker compose: `logs -f` follows; the file is `--file`, or -f before
		// the command.
		fs.BoolVarP(&inv.follow, "follow", "f", false, "")
		fs.StringVar(&inv.file, "file", inv.file, "")
	default:
		fs.StringVarP(&inv.file, "file", "f", inv.file, "")
	}
	switch inv.command {
	case cmdUp:
		fs.BoolVarP(&inv.detach, "detach", "d", false, "")
		fs.StringArrayVar(&inv.profiles, "profile", nil, "")
		fs.StringVar(&inv.server, "server", "", "")
	case cmdDown:
		fs.BoolVar(&inv.removeOrphans, "remove-orphans", false, "")
	}
	if err := fs.Parse(rest[1:]); err != nil {
		return inv, newUsageError("usage.flag", "Err", err.Error())
	}
	interactiveFlags(fs, inv)
	if inv.help {
		return inv, nil
	}
	if f := fs.Lookup("server"); f != nil && f.Changed && strings.TrimSpace(inv.server) == "" {
		return inv, newUsageError("usage.emptyValue", "Flag", "--server")
	}
	if f := fs.Lookup("file"); f != nil && f.Changed && strings.TrimSpace(inv.file) == "" {
		return inv, newUsageError("usage.emptyValue", "Flag", "--file")
	}
	for _, p := range inv.profiles {
		if strings.TrimSpace(p) == "" {
			return inv, newUsageError("usage.emptyValue", "Flag", "--profile")
		}
	}
	names := fs.Args()
	switch inv.command {
	case cmdUp, cmdLogs:
		for _, n := range names {
			if strings.TrimSpace(n) == "" {
				return inv, newUsageError("usage.emptyConnection")
			}
		}
		if len(names) > 0 {
			inv.connections = names
		}
	default:
		if len(names) > 0 {
			return inv, newUsageError("usage.noArguments", "Command", inv.command, "Args", strings.Join(names, " "))
		}
	}
	return inv, nil
}

// parseLeading reads the flags before the first argument that is not one: the
// CLI's global flags, -f/--file and -h/--help.
func parseLeading(args []string, inv *invocation) ([]string, error) {
	fs := pflag.NewFlagSet(pluginName, pflag.ContinueOnError)
	fs.SetInterspersed(false)
	quiet(fs)
	addGlobalFlags(fs, inv)
	fs.StringVarP(&inv.file, "file", "f", inv.file, "")
	fs.BoolVarP(&inv.help, "help", "h", inv.help, "")
	if err := fs.Parse(args); err != nil {
		return nil, newUsageError("usage.flag", "Err", err.Error())
	}
	interactiveFlags(fs, inv)
	if f := fs.Lookup("file"); f.Changed && strings.TrimSpace(inv.file) == "" {
		return nil, newUsageError("usage.emptyValue", "Flag", "--file")
	}
	return fs.Args(), nil
}

func isCommand(s string) bool {
	for _, c := range commands {
		if c == s {
			return true
		}
	}
	return false
}

func quiet(fs *pflag.FlagSet) {
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
}

// addGlobalFlags defines the CLI's global flags (internal/cli/commands:
// --lang with a value, --interactive and --no-interactive booleans).
func addGlobalFlags(fs *pflag.FlagSet, inv *invocation) {
	fs.StringVar(&inv.lang, "lang", inv.lang, "")
	fs.Bool("interactive", true, "")
	fs.Bool("no-interactive", false, "")
}

// interactiveFlags records an explicitly given --interactive or
// --no-interactive as the CLI does: only a given flag counts, so the TTY check
// beneath it still decides when neither is.
func interactiveFlags(fs *pflag.FlagSet, inv *invocation) {
	if f := fs.Lookup("no-interactive"); f != nil && f.Changed {
		if v, _ := fs.GetBool("no-interactive"); v {
			inv.interactive = "false"
		} else {
			inv.interactive = "true"
		}
		return
	}
	if f := fs.Lookup("interactive"); f != nil && f.Changed {
		if v, _ := fs.GetBool("interactive"); v {
			inv.interactive = "true"
		} else {
			inv.interactive = "false"
		}
	}
}

// pluginMetadata is what the CLI reads from `qalum-cli-plugin-metadata`
// (CD-129).
type pluginMetadata struct {
	SchemaVersion     string            `json:"SchemaVersion"`
	Version           string            `json:"Version"`
	ShortDescription  string            `json:"ShortDescription"`
	ShortDescriptions map[string]string `json:"ShortDescriptions"`
}

// metadataJSON is the metadata: the description in every catalogue, for the
// CLI to pick the one it speaks.
func metadataJSON() string {
	m := pluginMetadata{
		SchemaVersion:     "0.1.0",
		Version:           strings.TrimPrefix(version, "v"),
		ShortDescription:  newTranslator("en").T("metadata.short"),
		ShortDescriptions: map[string]string{},
	}
	for _, tag := range catalogues {
		m.ShortDescriptions[tag] = newTranslator(tag).T("metadata.short")
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// usageText is the usage of command, or of the plugin when command is "".
func usageText(t *translator, command string) string {
	switch command {
	case cmdUp:
		return t.T("usage.up")
	case cmdDown:
		return t.T("usage.down")
	case cmdPs:
		return t.T("usage.ps")
	case cmdLogs:
		return t.T("usage.logs")
	case cmdConfig:
		return t.T("usage.config")
	}
	return t.T("usage.main")
}

// errorsAsUsage reports err as a *usageError.
func errorsAsUsage(err error) (*usageError, bool) {
	var u *usageError
	ok := errors.As(err, &u)
	return u, ok
}

// printUsageError writes a usage error and where to find the usage.
func printUsageError(w io.Writer, t *translator, u *usageError, command string) {
	fmt.Fprintf(w, "%s %s\n\n", markFail, t.T(u.msgID, u.pairs...))
	hint := "qalum compose --help"
	if command != "" {
		hint = "qalum compose " + command + " --help"
	}
	fmt.Fprintf(w, "  %s\n", hint)
}
