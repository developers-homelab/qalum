package interactive

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/yarlson/tap"
)

// prompt_tty.go is how a question looks and behaves at a terminal: the
// interaction of @clack/prompts -- arrow-key menus, a Yes/No toggle, masked
// secrets, the guide bar down the left -- through yarlson/tap, a Go port of
// clack that follows its renderer and keys. Piped input never gets here:
// prompt.go reads lines then.
//
// Cancelling (Esc or Ctrl-C) makes tap return the zero value, so each prompt
// is built so that zero cannot be an answer: text must be non-empty, a menu
// choice has a name, and the default of a confirmation is no.

// ttyIO is where tap reads keys from and draws to. in nil means tap's own
// terminal reader; out is the invocation's error stream, so a question never
// lands in the command's stdout.
type ttyIO struct {
	in  tap.Reader
	out tap.Writer
}

// stderrWriter draws tap's frames on a stream of ours. tap's own writer is
// stdout. The only event tap asks a writer for is a resize, which only matters
// to a frame being redrawn at a new width; a stale frame is repainted by the
// next key.
type stderrWriter struct{ w io.Writer }

func (s stderrWriter) Write(b []byte) (int, error) { return s.w.Write(b) }
func (stderrWriter) On(string, func())             {}
func (stderrWriter) Emit(string)                   {}

// terminalIO reports the terminal I/O for a Prompter over in and out, or nil
// when either is not a terminal.
func terminalIO(in io.Reader, out io.Writer) *ttyIO {
	fi, ok := in.(*os.File)
	if !ok || !isTerminal(int(fi.Fd())) {
		return nil
	}
	fo, ok := out.(*os.File)
	if !ok || !isTerminal(int(fo.Fd())) {
		return nil
	}
	return &ttyIO{out: stderrWriter{w: fo}}
}

// hintRE is the "[1-3]" a numbered question carries for somebody typing a
// number; a menu has no use for it.
var hintRE = regexp.MustCompile(`\s*\[\d+-\d+\]`)

// message turns a line-mode question into a clack message: without the "[1-N]"
// hint and the trailing colon that invite typing.
func message(question string) string {
	q := strings.TrimSpace(hintRE.ReplaceAllString(question, ""))
	q = strings.TrimSpace(strings.TrimRight(q, ":："))
	// tap draws one line behind the step symbol; the rest of a longer question
	// goes behind the guide bar, as clack does for a wrapped message.
	return strings.ReplaceAll(q, "\n", "\n│  ")
}

// text asks for a line. With def set, Enter on nothing takes def, and a
// cancel does too: a caller with a default has said what to do when nobody
// answers. ctx ends the prompt from outside, and counts as a cancel.
func (t *ttyIO) text(ctx context.Context, question, def string, accept func(string) error) (string, error) {
	answer := strings.TrimSpace(tap.Text(ctx, tap.TextOptions{
		Message:      message(question),
		Placeholder:  def,
		DefaultValue: def,
		Input:        t.in,
		Output:       t.out,
		Validate: func(s string) error {
			s = strings.TrimSpace(s)
			if s == "" {
				s = def
			}
			if s == "" {
				return errors.New(i18n.T("prompt.required"))
			}
			return accept(s)
		},
	}))
	if answer == "" {
		answer = def
	}
	if answer == "" {
		return "", ErrNoAnswer
	}
	return answer, nil
}

func (t *ttyIO) choose(question string, options []string) (string, error) {
	opts := make([]tap.SelectOption[string], len(options))
	for i, o := range options {
		opts[i] = tap.SelectOption[string]{Value: o, Label: o}
	}
	picked := tap.Select(context.Background(), tap.SelectOptions[string]{
		Message: message(question),
		Options: opts,
		Input:   t.in,
		Output:  t.out,
	})
	if picked == "" {
		return "", ErrNoAnswer
	}
	return picked, nil
}

// confirm starts on No, and cancelling is No: the absence of an answer is not
// consent (CD-032).
func (t *ttyIO) confirm(question string) bool {
	return tap.Confirm(context.Background(), tap.ConfirmOptions{
		Message:      message(question),
		Active:       i18n.T("prompt.yes"),
		Inactive:     i18n.T("prompt.no"),
		InitialValue: false,
		Input:        t.in,
		Output:       t.out,
	})
}

// password reads a secret shown as masks. Empty cannot be submitted, so an
// empty result is a cancel.
func (t *ttyIO) password(question string) (string, error) {
	secret := tap.Password(context.Background(), tap.PasswordOptions{
		Message: message(question),
		Input:   t.in,
		Output:  t.out,
		Validate: func(s string) error {
			if s == "" {
				return errors.New(i18n.T("prompt.required"))
			}
			return nil
		},
	})
	if secret == "" {
		return "", ErrNoAnswer
	}
	return secret, nil
}
