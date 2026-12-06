// Package interactive resolves whether prompts are allowed, in the order
// specified by CD-030:
//
//	--no-interactive / --interactive=false     per invocation
//	QALUM_NO_INTERACTIVE                    environment
//	config.interactive: false                  persistent
//	stdin is not a TTY                         automatic
//	otherwise                                  enabled
//
// It also encodes the CD-031/CD-032 failure behaviour: missing required input
// or destructive ops without --force MUST fail with exit code 2 when
// non-interactive, never silently substituting defaults (invariant 10).
package interactive

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"golang.org/x/term"
)

// Mode is the resolved interactivity mode.
type Mode int

const (
	ModeUnknown  Mode = iota
	ModeEnabled       // prompts allowed
	ModeDisabled      // prompts suppressed; automation is safe by default
)

// FromFlagEnvConfigTTY resolves interactivity in the CD-030 order. flagValue
// is the resolved --interactive / --no-interactive value (true=enabled,
// false=disabled, "" unset). state is the CLI state (for config.interactive).
func FromFlagEnvConfigTTY(flagValue string, state *config.State, stdinIsTTY bool) Mode {
	// 1. --no-interactive / --interactive=false (per invocation)
	if flagValue == "false" {
		return ModeDisabled
	}
	if flagValue == "true" {
		return ModeEnabled
	}
	// 2. QALUM_NO_INTERACTIVE (environment)
	if v := os.Getenv("QALUM_NO_INTERACTIVE"); v == "1" || v == "true" {
		return ModeDisabled
	}
	// 3. config.interactive: false (persistent)
	if state != nil && state.Interactive != nil && !*state.Interactive {
		return ModeDisabled
	}
	// 4. stdin is not a TTY (automatic)
	if !stdinIsTTY {
		return ModeDisabled
	}
	// 5. otherwise enabled
	return ModeEnabled
}

// IsStdinTTY reports whether stdin is a TTY.
func IsStdinTTY() bool { return isTerminal(int(os.Stdin.Fd())) }

// isTerminal is behind a variable so the tty-dependent branches can be
// exercised without one.
var isTerminal = term.IsTerminal

// MissingInputFatalError is returned when a required input is missing in
// non-interactive mode (CD-031). The caller maps it to exit code 2.
type MissingInputFatalError struct {
	What string
	Hint string
	// Message, when set, is the localized sentence shown instead of the
	// built-in English one. CD-031 requires the error to name what is
	// missing; it does not require that naming to be in English.
	Message string
}

func (e *MissingInputFatalError) Error() string {
	head := e.Message
	if head == "" {
		head = i18n.T("error.missingInput", "What", e.What)
	}
	if e.Hint == "" {
		return head
	}
	return fmt.Sprintf("%s\n\n  %s", head, e.Hint)
}

// Code reports the CD-036 exit code for this error (2 = usage/configuration).
func (e *MissingInputFatalError) Code() int { return 2 }

// DestructiveWithoutForceError is returned when a destructive op lacks
// --force in non-interactive mode (CD-032). Exit code 2.
type DestructiveWithoutForceError struct{ What string }

func (e *DestructiveWithoutForceError) Error() string {
	return i18n.T("error.destructiveWithoutForce", "What", e.What)
}

// Code reports the CD-036 exit code for this error (2 = usage/configuration).
func (e *DestructiveWithoutForceError) Code() int { return 2 }

// ReadPassword prompts on stderr and reads a secret from the terminal without
// echoing it. A secret passed as a command-line argument is visible in the
// process table to every other user on the machine and is written to shell
// history, so it is read here instead.
//
// When stdin is not a terminal the secret is read as a line, which is what a
// CI runner piping a password in needs; the prompt is skipped so it cannot end
// up in the captured output.
func ReadPassword(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !isTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("read password: %w", err)
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	secret, err := readTerminalPassword(prompt)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	return secret, nil
}

// readTerminalPassword asks for the secret as a clack password prompt: masked,
// drawn on stderr. It is behind a variable so the error handling around it is
// testable without a real tty.
var readTerminalPassword = func(prompt string) (string, error) {
	t := &ttyIO{out: stderrWriter{w: os.Stderr}}
	return t.password(prompt)
}
