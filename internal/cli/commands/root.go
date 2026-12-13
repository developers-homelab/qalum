// Package commands builds the static Cobra command tree (invariant 3: no
// runtime alias is ever registered as a command).
package commands

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/spf13/cobra"
)

// New returns the root qalum command. The tree is static; --help and shell
// completion never depend on configuration.
func New() *cobra.Command {
	// A new tree starts with no resolved language, so one run's --lang cannot
	// leak into the next in a process that builds more than one (tests).
	setResolvedLang("")
	root := &cobra.Command{
		Use:           "qalum",
		Short:         "QALUM client — persistent outbound tunnels",
		SilenceUsage:  true,
		SilenceErrors: true,
		// Resolve the display language once, on the root, so every command
		// body can reach it without threading a parameter through. Code that
		// asked langFor(nil) could not see --lang at all, which is why
		// messages that WERE in the catalogues still printed in English.
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			setResolvedLang(langFor(cmd))
		},
	}
	root.AddCommand(
		newConfigCmd(),
		newConnectCmd(),
		newDisconnectCmd(),
		newPsCmd(),
		newLogsCmd(),
		newInspectCmd(),
		newReplayCmd(),
		newAppCmd(),
		newDomainCmd(),
		newDaemonCmd(),
		newDoctorCmd(),
		newVersionCmd(),
		newLoginCmd(),
		newAdminCmd(),
		newRemoteCmd(),
		newLogoutCmd(),
		newWhoamiCmd(),
		newHiddenDaemonCmd(), // CD-010: re-exec target; absent from help
	)
	// cobra adds `completion` itself, but only when Execute runs; install has to
	// hang off it, so create it now. Execute then finds it already there.
	root.InitDefaultCompletionCmd()
	for _, c := range root.Commands() {
		if c.Name() == "completion" {
			c.AddCommand(newCompletionInstallCmd())
		}
	}
	registerGlobalFlags(root)
	registerHelp(root)
	return root
}

// Execute runs the root command. On error it prints and returns the mapped
// exit code (CD-036). Errors exposing a Code() method (e.g.
// MissingInputFatalError, DestructiveWithoutForceError, exitErr) map to that
// code; otherwise Unspecified.
func Execute() int {
	return execute(os.Args[1:])
}

// execute is Execute with the arguments given. A name no built-in command has
// goes to the plugin of that name first, when there is a valid one (CD-129).
func execute(args []string) int {
	if code, ran := runPlugin(args, pluginStdio{in: os.Stdin, out: os.Stdout, err: os.Stderr}); ran {
		return code
	}
	root := New()
	if args == nil {
		args = []string{} // nil would make cobra read os.Args itself
	}
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		type coded interface{ Code() int }
		if ce, ok := err.(coded); ok {
			return ce.Code()
		}
		// CD-036 reserves 2 for "usage or configuration error, retrying will
		// not help". An unrecognised flag is exactly that, and it used to fall
		// through to the unspecified 1, which tells a caller nothing.
		if isUsageError(err) {
			return exitcode.UsageConfigError
		}
		return exitcode.Unspecified
	}
	return exitcode.Success
}

// isUsageError reports whether the parser rejected the command line, as
// opposed to the command failing while running.
func isUsageError(err error) bool {
	msg := err.Error()
	for _, prefix := range []string{
		"unknown flag",
		"unknown shorthand flag",
		"unknown command",
		"flag needs an argument",
		"invalid argument",
		"bad flag syntax",
		"required flag",
		"accepts ",
		"unknown --",
	} {
		if strings.Contains(msg, prefix) {
			return true
		}
	}
	return false
}

// --- stub commands; concrete behaviour lands in subsequent milestones ---

func newConfigCmd() *cobra.Command {
	c := &cobra.Command{Use: "config", Short: "Manage local state"}
	c.AddCommand(newConfigInitCmd(), newConfigServerCmd(), newConfigConnectionCmd(), newConfigLangCmd())
	return c
}

func newConfigServerCmd() *cobra.Command {
	c := &cobra.Command{Use: "server", Short: "Manage configured servers"}
	c.AddCommand(serverAdd(), serverList(), serverUse(), serverModify(), serverRemove())
	return c
}

func newConfigConnectionCmd() *cobra.Command {
	c := &cobra.Command{Use: "connection", Short: "Manage configured connections"}
	c.AddCommand(connectionAdd(), connectionList(), connectionModify(), connectionRename(), connectionRemove())
	return c
}

// newConfigLangCmd persists the display language (CD-060 tier 3).
//
// It used to print "lang set: <tag>" and write nothing, so the setting never
// reached the resolution order and the CLI stayed in English no matter what
// the user chose. With no argument it reports what is currently in effect.
func newConfigLangCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "lang [en|zh-TW|ja]",
		Short: "Set the display language",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				fmt.Println(tr("lang.current", "Lang", langFor(cmd)))
				return nil
			}
			tag := args[0]
			if !i18n.Supported(tag) {
				return usageError(tr("lang.unsupported", "Tag", quoted(tag),
					"Supported", strings.Join(i18n.SupportedTags(), ", ")))
			}
			if err := config.Update(func(s *config.State) error {
				s.Language = tag
				return nil
			}); err != nil {
				var se *config.StoreError
				if errors.As(err, &se) && se.Op == "load" {
					return wrap("error.loadConfig", se.Err)
				}
				if errors.As(err, &se) {
					return wrap("error.saveConfig", se.Err)
				}
				return err
			}
			// Said in the language just chosen, not the one that was in force a
			// moment ago: the first line a user reads after `config lang ja` should
			// be proof that it worked.
			fmt.Println(i18n.Localize(tag, "lang.set", map[string]any{"Tag": tag}))
			return nil
		},
	}
}

// Top-level nouns are server-state queries; full implementations land later.
func newAppCmd() *cobra.Command { return &cobra.Command{Use: "app", Short: "Server app registry"} }
func newDomainCmd() *cobra.Command {
	return &cobra.Command{Use: "domain", Short: "Server domain registry"}
}
func newDaemonCmd() *cobra.Command { return newDaemonCmdImpl() }
func newDoctorCmd() *cobra.Command {
	return newDoctorCmdImpl()
}
func newVersionCmd() *cobra.Command {
	return &cobra.Command{Use: "version", Short: "Show the version", Run: stubVersion}
}

// newLoginCmd is implemented in login_cmds.go (I2).
func newLogoutCmd() *cobra.Command { return newLogoutCmdImpl() }
func newWhoamiCmd() *cobra.Command { return newWhoamiCmdImpl() }

func newDisconnectCmd() *cobra.Command {
	return newDisconnectCmdImpl()
}
func newPsCmd() *cobra.Command {
	return newPsCmdImpl()
}
func newLogsCmd() *cobra.Command { return newLogsCmdImpl() }

func stub(cmd *cobra.Command, args []string) { fmt.Fprintln(os.Stderr, "not yet wired") }

func stubVersion(cmd *cobra.Command, args []string) {
	// One place holds the number, and it is the one the CHANGELOG is written
	// against. It said v0.1.0-dev on a v0.2 tree, which makes the first thing
	// a bug report quotes the wrong thing.
	fmt.Println("qalum " + version)
}

// newHiddenDaemonCmd is the re-exec target that runs the real daemon (CD-010,
// §5.3). It is hidden from --help and shell completion so it never appears as
// a user-facing command (invariant 3: runtime alias is data, not a command).
func newHiddenDaemonCmd() *cobra.Command {
	var configHome string
	var noIdle bool
	c := &cobra.Command{
		Use:    "__daemon",
		Short:  "",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			// A daemon started at boot (CD-122) has no shell that set
			// QALUM_CONFIG_HOME, and possibly no home directory in its
			// environment either; the boot entry names the config home.
			if configHome != "" {
				if err := os.Setenv("QALUM_CONFIG_HOME", configHome); err != nil {
					return err
				}
			}
			if code := daemon.RunHiddenWith(daemon.HiddenOptions{NoIdleShutdown: noIdle}); code != 0 {
				return fmt.Errorf("daemon exited with code %d", code)
			}
			return nil
		},
	}
	c.Flags().StringVar(&configHome, "config-home", "", "")
	// D5: the boot entry's daemon stays up when idle (autostart.NoIdleShutdownFlag).
	c.Flags().BoolVar(&noIdle, "no-idle-shutdown", false, "")
	return c
}

// version is what `qalum version` prints. A release build overrides it with
// -ldflags "-X …commands.version=v0.2.0"; a build from a working tree says so.
// It is the binary's only version: init hands it to the daemon package, so
// `qalum version`, `daemon status` and the daemon API's GET /version cannot
// disagree, whatever the build did or did not set.
var version = "v0.10.0-dev"

func init() { daemon.Version = version }
