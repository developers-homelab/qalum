package commands

import (
	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// global_flags.go carries the two per-invocation controls CD-030 and CD-060
// put at the top of their resolution orders.
//
// Both orders were half-implemented: QALUM_LANG and QALUM_NO_INTERACTIVE
// worked, and the flags that outrank them did not exist -- so a caller who
// read the design and reached for --lang or --no-interactive got "unknown
// flag". `config lang` was worse than missing: it printed "lang set: zh-TW"
// and wrote nothing, so the persistent tier never took effect either.

const (
	flagLang          = "lang"
	flagInteractive   = "interactive"
	flagNoInteractive = "no-interactive"
)

// registerGlobalFlags adds the persistent flags to the root command.
func registerGlobalFlags(root *cobra.Command) {
	addGlobalFlags(root.PersistentFlags())
}

// addGlobalFlags defines the global flags on fs. A plugin's name is found
// after them (CD-129), with a flag set of its own so the tree is not touched.
func addGlobalFlags(fs *pflag.FlagSet) {
	fs.String(flagLang, "", "display language (en|zh-TW|ja); overrides QALUM_LANG and the saved setting")
	fs.Bool(flagInteractive, true, "allow interactive prompts")
	fs.Bool(flagNoInteractive, false, "never prompt; missing input is an error (CD-031)")
}

// interactiveFlagValue renders the two interactivity flags as the tri-state
// FromFlagEnvConfigTTY expects: "true", "false", or "" for unset.
//
// Only an explicitly given flag counts. --interactive defaults to true, so
// reading it unconditionally would pin the mode to enabled and defeat both the
// environment variable and the TTY check beneath it.
func interactiveFlagValue(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	if f := cmd.Flags().Lookup(flagNoInteractive); f != nil && f.Changed {
		if v, _ := cmd.Flags().GetBool(flagNoInteractive); v {
			return "false"
		}
		return "true"
	}
	if f := cmd.Flags().Lookup(flagInteractive); f != nil && f.Changed {
		if v, _ := cmd.Flags().GetBool(flagInteractive); v {
			return "true"
		}
		return "false"
	}
	return ""
}

// interactivityFor resolves CD-030 for this invocation.
func interactivityFor(cmd *cobra.Command, state *config.State) interactive.Mode {
	return interactive.FromFlagEnvConfigTTY(interactiveFlagValue(cmd), state, interactive.IsStdinTTY())
}

// langFor resolves CD-060 in full: --lang, then QALUM_LANG, then the saved
// setting, then the system locale, then en.
func langFor(cmd *cobra.Command) string {
	flagValue := ""
	if cmd != nil {
		flagValue, _ = cmd.Flags().GetString(flagLang)
	}
	saved := ""
	if s, err := config.Load(); err == nil && s != nil {
		saved = s.Language
	}
	return i18n.Resolve(flagValue, saved)
}

// resolvedLang holds the language resolved once on the root command, for code
// that is too far from a *cobra.Command to ask. It is written before any
// command body runs and only read afterwards, so the CLI's single-shot,
// single-goroutine lifetime makes a lock unnecessary here.
var resolvedLang string

func setResolvedLang(l string) {
	resolvedLang = l
	i18n.SetDisplay(l)
}

// displayLang returns the resolved language, falling back to a fresh
// resolution for callers that run outside a command (tests, mainly).
func displayLang() string {
	if resolvedLang != "" {
		return resolvedLang
	}
	return langFor(nil)
}
