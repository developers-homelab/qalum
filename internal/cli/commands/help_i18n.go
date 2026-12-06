package commands

import (
	"fmt"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// help_i18n.go localizes --help.
//
// The English text stays in the command definitions, where a reader of the
// command finds it, and en.toml carries the same sentence under a key derived
// from the command path (CD-062): `help.config.server.add` for a command,
// `help.flag.json` for a flag. A test holds the two equal, so the code cannot
// drift from the catalogue.
//
// The tree is localized when help is about to be shown, not when it is built:
// the language depends on --lang, which is only parsed after the tree exists.
// Nothing here changes which commands exist (invariant 3).

const (
	helpKeyPrefix  = "help."
	helpFlagPrefix = "help.flag."
)

// usageTemplate is cobra's default with its fixed words routed through the
// catalogue. Keep it in step with cobra's defaultUsageTemplate. The command
// list is commandRows: cobra's list, plus on the root the plugins marked * and
// a line saying what * means, then the invalid plugins (CD-129).
const usageTemplate = `{{T "help.tpl.usage"}}{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

{{T "help.tpl.aliases"}}
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

{{T "help.tpl.examples"}}
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}

{{T "help.tpl.availableCommands"}}{{range commandRows .}}
  {{rpad .Name .Width}}{{.Short}}{{end}}{{if and (not .HasParent) PluginsListed}}

{{T "help.tpl.pluginMark"}}{{end}}{{end}}{{if not .HasParent}}{{InvalidPlugins}}{{end}}{{if .HasAvailableLocalFlags}}

{{T "help.tpl.flags"}}
{{FU .LocalFlags | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

{{T "help.tpl.globalFlags"}}
{{FU .InheritedFlags | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableSubCommands}}

{{T "help.tpl.more" .CommandPath}}{{end}}
`

func init() {
	// pflag appends "(default X)" to a flag's text itself, in English. The word
	// is the only part of it that is prose, so swap just that.
	cobra.AddTemplateFunc("FU", func(fs *pflag.FlagSet) string {
		return strings.ReplaceAll(fs.FlagUsages(), "(default ",
			"("+i18n.Localize(displayLang(), "help.tpl.default", nil)+" ")
	})
	cobra.AddTemplateFunc("T", func(key string, arg ...string) string {
		data := map[string]any{}
		if len(arg) > 0 {
			data["Path"] = arg[0]
		}
		return i18n.Localize(displayLang(), key, data)
	})
	// The root's plugins (CD-129), worked out by the help function before the
	// template runs: a template is no place to run plugins.
	cobra.AddTemplateFunc("commandRows", commandRows)
	cobra.AddTemplateFunc("PluginsListed", func() bool { return len(helpPlugins.valid) > 0 })
	cobra.AddTemplateFunc("InvalidPlugins", func() string { return helpPlugins.invalid })
}

// registerHelp makes help render in the resolved language.
func registerHelp(root *cobra.Command) {
	root.SetUsageTemplate(usageTemplate)
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		setResolvedLang(langFor(cmd))
		localizeTree(cmd.Root(), displayLang())
		localizeHelpFlag(cmd, displayLang())

		w := cmd.OutOrStdout()
		text := cmd.Long
		if text == "" {
			text = cmd.Short
		}
		if text = strings.TrimRight(text, " \t\r\n"); text != "" {
			fmt.Fprintf(w, "%s\n\n", text)
		}
		if !cmd.HasParent() {
			helpPlugins = pluginHelp(cmd)
			defer func() { helpPlugins = pluginView{} }()
		}
		if cmd.Runnable() || cmd.HasSubCommands() {
			fmt.Fprint(w, cmd.UsageString())
		}
	})
}

// helpKey is the catalogue key for a command's one-line description.
func helpKey(c *cobra.Command) string {
	path := strings.TrimSpace(strings.TrimPrefix(c.CommandPath(), c.Root().Name()))
	if path == "" {
		return helpKeyPrefix + "root"
	}
	return helpKeyPrefix + strings.ReplaceAll(path, " ", ".")
}

// helpText returns the catalogue entry for key, or false when the catalogue
// has none (Localize echoes an unknown key back).
func helpText(lang, key string, data map[string]any) (string, bool) {
	s := i18n.Localize(lang, key, data)
	return s, s != key
}

// localizeTree rewrites the descriptions of c and everything under it.
func localizeTree(c *cobra.Command, lang string) {
	if s, ok := helpText(lang, helpKey(c), nil); ok {
		c.Short = s
	}
	c.LocalFlags().VisitAll(func(f *pflag.Flag) { localizeFlag(c, f, lang) })
	for _, sub := range c.Commands() {
		localizeTree(sub, lang)
	}
}

// localizeFlag prefers a description specific to this command and falls back to
// the one shared by every command that carries a flag of that name.
func localizeFlag(c *cobra.Command, f *pflag.Flag, lang string) {
	own := helpKey(c) + ".flag." + f.Name
	if s, ok := helpText(lang, own, nil); ok {
		f.Usage = s
		return
	}
	if s, ok := helpText(lang, helpFlagPrefix+f.Name, nil); ok {
		f.Usage = s
	}
}

// localizeHelpFlag handles the -h flag cobra adds itself, whose text is built
// from the command name.
func localizeHelpFlag(c *cobra.Command, lang string) {
	c.InitDefaultHelpFlag()
	f := c.Flags().Lookup("help")
	if f == nil {
		return
	}
	if s, ok := helpText(lang, "help.tpl.helpFor", map[string]any{"Path": c.Name()}); ok {
		f.Usage = s
	}
}
