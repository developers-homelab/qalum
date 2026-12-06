package interactive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
)

// prompt.go asks for what a command was not given, once FromFlagEnvConfigTTY
// has resolved to enabled. Deciding whether to ask is the caller's job; these
// only ask.
//
// Questions go to stderr, so stdout stays the command's own output. Answers
// are read a line at a time whether or not stdin is a terminal -- the rule
// ReadPassword follows too -- so `--interactive` can be driven through a pipe.

// ErrNoAnswer reports that input ended before an acceptable answer arrived.
var ErrNoAnswer = errors.New("interactive: no answer")

// Prompter asks questions over one input. It never reads past the end of the
// answer it is waiting for -- see readLine -- so any number of them can share
// an input, one per question.
type Prompter struct {
	in  io.Reader
	out io.Writer
	// term is set when in and out are both a terminal: questions are then
	// clack-style prompts (prompt_tty.go) instead of lines.
	term *ttyIO
}

// NewPrompter reads answers from in and writes questions to out.
func NewPrompter(in io.Reader, out io.Writer) *Prompter {
	return &Prompter{in: in, out: out, term: terminalIO(in, out)}
}

// Ask prints question and returns the first non-empty answer that accept
// takes. A rejected answer prints accept's error and asks again; an empty
// line asks again without a word. The end of input is ErrNoAnswer.
func (p *Prompter) Ask(question string, accept func(answer string) error) (string, error) {
	return p.AskContext(context.Background(), question, "", accept)
}

// IsTerminal reports whether questions are asked as terminal prompts: a caller
// that does other work while it waits can then stop the question from outside
// (AskContext) instead of reading lines on a goroutine of its own.
func (p *Prompter) IsTerminal() bool { return p.term != nil }

// AskContext is Ask for a caller that can end the question from outside and
// that has an answer for when nobody gives one. At a terminal, ctx ending
// cancels the prompt, and def is what Enter on nothing, or a cancel, answers.
// Over lines both are ignored: a blocking read cannot be cancelled, and an
// empty line is not an answer (see Ask).
func (p *Prompter) AskContext(ctx context.Context, question, def string, accept func(answer string) error) (string, error) {
	if p.term != nil {
		return p.term.text(ctx, question, def, accept)
	}
	for {
		answer, eof := p.readLine(question + " ")
		if answer != "" {
			err := accept(answer)
			if err == nil {
				return answer, nil
			}
			fmt.Fprintln(p.out, err.Error())
		}
		if eof {
			return "", ErrNoAnswer
		}
	}
}

// Choose lists options, numbered, and returns the one picked by its number or
// by its name. Anything else is said and asked again; the end of input is
// ErrNoAnswer. options must not be empty: with nothing to pick, the caller has
// something better to say than a question.
func (p *Prompter) Choose(question string, options []string) (string, error) {
	if p.term != nil {
		return p.term.choose(question, options)
	}
	for i, o := range options {
		fmt.Fprintf(p.out, "  %d) %s\n", i+1, o)
	}
	answer, err := p.Ask(question, func(a string) error {
		if _, ok := listed(options, a); !ok {
			return errors.New(i18n.T("prompt.notListed", "Value", fmt.Sprintf("%q", a)))
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	picked, _ := listed(options, answer)
	return picked, nil
}

// listed resolves an answer to one of the options: its number in the list, or
// the option itself.
func listed(options []string, answer string) (string, bool) {
	if i, err := strconv.Atoi(answer); err == nil && i >= 1 && i <= len(options) {
		return options[i-1], true
	}
	for _, o := range options {
		if o == answer {
			return o, true
		}
	}
	return "", false
}

// Confirm asks a yes/no question whose default is no. Only y or yes consents:
// an empty line, any other answer and the end of input all decline, because
// the absence of an answer is not consent (CD-032).
func (p *Prompter) Confirm(question string) bool {
	if p.term != nil {
		return p.term.confirm(question)
	}
	answer, _ := p.readLine(question + " [y/N] ")
	switch strings.ToLower(answer) {
	case "y", "yes":
		return true
	}
	return false
}

// readLine prints prompt and reads one trimmed line, reporting whether input
// ended. At the end of input it finishes the prompt's line, so whatever is
// printed next does not run onto it.
//
// It reads a byte at a time, on purpose. The first version buffered, and a
// command that asked twice -- `config server add`, a name then a host -- lost
// its second answer inside the first question's buffer: piped answers are all
// there at once, and the buffer took every one of them.
func (p *Prompter) readLine(prompt string) (string, bool) {
	fmt.Fprint(p.out, prompt)
	var line []byte
	b := make([]byte, 1)
	for {
		n, err := p.in.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				return strings.TrimSpace(string(line)), false
			}
			line = append(line, b[0])
		}
		if err != nil {
			fmt.Fprintln(p.out)
			return strings.TrimSpace(string(line)), true
		}
	}
}
