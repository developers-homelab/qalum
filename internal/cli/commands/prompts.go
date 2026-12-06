package commands

import (
	"errors"
	"strconv"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/spf13/cobra"
)

// prompts.go is what the commands do once CD-030 resolves to enabled.
//
// Resolving the mode used to be the end of it: the mode was consulted only to
// fail, and no command asked anything, so `--interactive` changed nothing. A
// missing name, host or port was still an error, `connect` with no name still a
// usage line, and `remove` -- documented as asking first -- deleted without a
// word.
//
// The rule now: with somebody to ask, a missing required input is a question.
// Without, or when the question goes unanswered, the command fails exactly as
// it did before it could ask -- same words, same exit code -- because a script
// reading those must not notice that a terminal user is now asked (CD-031).

// prompterFor asks on this invocation's own streams, so a test answers through
// SetIn and reads the question back from SetErr.
func prompterFor(cmd *cobra.Command) *interactive.Prompter {
	return interactive.NewPrompter(cmd.InOrStdin(), cmd.ErrOrStderr())
}

// canAsk reports whether this invocation may ask.
func canAsk(cmd *cobra.Command) bool {
	s, _ := config.Load()
	return interactivityFor(cmd, s) == interactive.ModeEnabled
}

// asker obtains one missing positional argument.
type asker func(cmd *cobra.Command) (string, error)

// argsOrAsk returns args with the missing positional arguments asked for, in
// order. Without somebody to ask, or when a question goes unanswered, it
// returns missing: the error the command gave before it could ask. Too many
// arguments are the caller's to refuse.
func argsOrAsk(cmd *cobra.Command, args []string, missing error, ask ...asker) ([]string, error) {
	if len(args) >= len(ask) {
		return args, nil
	}
	if !canAsk(cmd) {
		return nil, missing
	}
	out := append([]string(nil), args...)
	for _, a := range ask[len(args):] {
		v, err := a(cmd)
		if errors.Is(err, interactive.ErrNoAnswer) {
			return nil, missing
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// askingArgs gives c cobra.ExactArgs(len(ask)) with one difference: when
// somebody can be asked, fewer arguments are let through and the missing ones
// are asked for before c runs. Every refusal is still cobra's own, word for
// word.
func askingArgs(c *cobra.Command, ask ...asker) *cobra.Command {
	exact := cobra.ExactArgs(len(ask))
	run := c.RunE
	c.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) < len(ask) && canAsk(cmd) {
			return nil
		}
		return exact(cmd, args)
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		args, err := argsOrAsk(cmd, args, exact(cmd, args), ask...)
		if err != nil {
			return err
		}
		return run(cmd, args)
	}
	return c
}

// typed asks for a value the CLI has no list of; question is a catalogue key.
func typed(question string) asker {
	return func(cmd *cobra.Command) (string, error) {
		return prompterFor(cmd).Ask(tr(question), func(string) error { return nil })
	}
}

// chooseFrom asks which of names. With nothing to pick from it says so, and
// what would fix that, as a usage error: the input is still missing.
func chooseFrom(cmd *cobra.Command, question string, names []string, none string) (string, error) {
	if len(names) == 0 {
		return "", usageError(tr(none))
	}
	return prompterFor(cmd).Choose(tr(question, "Count", len(names)), names)
}

// runServerName is the server a run uses (CD-091): --server, else the
// effective default -- the local config's currentServer before the user's --
// else, where somebody can be asked, one picked from the saved servers.
// Without anybody to ask it is a usage error saying how to choose one.
func runServerName(cmd *cobra.Command, eff *config.Effective, arg string) (string, error) {
	switch {
	case arg != "":
		return arg, nil
	case eff.CurrentServer != "":
		return eff.CurrentServer, nil
	case !canAsk(cmd):
		return "", usageError(tr("error.noServerChosen"))
	}
	return chooseFrom(cmd, "prompt.chooseServer", sortedKeys(eff.Servers), "prompt.noServers")
}

func chooseServer(cmd *cobra.Command) (string, error) {
	s, _ := config.Load()
	return chooseFrom(cmd, "prompt.chooseServer", sortedKeys(s.Servers), "prompt.noServers")
}

// chooseConnectionToOpen asks which connection `connect` should open, the
// local config's included (CD-090).
func chooseConnectionToOpen(cmd *cobra.Command) (string, error) {
	eff, err := loadEffective()
	if err != nil {
		return "", err
	}
	return chooseFrom(cmd, "prompt.chooseConnection", sortedKeys(eff.Connections), "prompt.noConnections")
}

// chooseTunnel asks which running tunnel; the daemon is the only one who
// knows, and no daemon means none.
func chooseTunnel(cmd *cobra.Command) (string, error) {
	rows, _, err := psRows(cmd.Context())
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(rows))
	for _, t := range rows {
		names = append(names, t.Name)
	}
	return chooseFrom(cmd, "prompt.chooseTunnel", names, "prompt.noTunnels")
}

// askPort asks for the upstream port a connection was added without. Only a
// real port is taken; anything else is said and asked again.
func askPort(cmd *cobra.Command) (int, error) {
	answer, err := prompterFor(cmd).Ask(tr("connection.add.promptPort"), func(a string) error {
		if n, err := strconv.Atoi(a); err != nil || n < 1 || n > 65535 {
			return errors.New(tr("connection.add.invalidPort", "Value", quoted(a)))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(answer)
}

// confirmRemove asks before a remove that was not given --force. It is asked
// only about an entry that exists, because a yes that ends in "no such
// server" was a question for nothing. Anything but yes leaves the entry where
// it is, and the command says so rather than exiting 0 as if it had removed it.
func confirmRemove(cmd *cobra.Command, question string) error {
	if prompterFor(cmd).Confirm(question) {
		return nil
	}
	return exitErr{msg: tr("config.remove.cancelled"), code: exitcode.Unspecified}
}
