package commands

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/developers-homelab/qalum/internal/cli/login"
	"github.com/spf13/cobra"
)

// newLoginCmd builds the `login <server>` command (AUTH-010..AUTH-015).
//
// The flow is: make a key pair, offer the public half, print a URL and open a
// browser at it, then poll until somebody with an account approves it. There
// is no user code -- the URL names this one pending key, which is what makes
// it correct to open on another machine (AUTH-012). The one thing ever typed
// runs the other way: an account that asks for it is shown a confirmation code
// when it approves, and that code is typed here (AUTH-026).
//
// At the end it says which account the machine now acts for (AUTH-016): the
// browser that approved may have been signed in as somebody else, and from
// here that was invisible.
//
// A machine whose key the server still accepts is not registered again: login
// says which account the key acts for and makes the server the current one.
// --new-key registers a new key anyway -- to act as another account, or to
// replace the key -- and the key it replaces is revoked.
//
// The flow itself is internal/cli/login, which the daemon's `/logins` runs too
// (M5); what is here is the terminal: the flags, and the person typing.
func newLoginCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "login <server>",
		Short: "Register this machine with a server",
		RunE:  runLogin,
	}
	c.Flags().String("label", "", "Label shown next to this device in the console")
	c.Flags().Bool("no-browser", false, "Print the login URL without opening a browser")
	c.Flags().Bool("qrcode", false, "Also show the login URL as a QR code, and do not open a browser")
	c.Flags().Duration("timeout", 15*time.Minute, "Maximum time to wait for approval")
	c.Flags().Bool("new-key", false, "Register a new key even if this machine's key still works; the key it replaces is revoked")
	c.Flags().String("name", "", "name to save the server under; only for a server that is not saved yet")
	return askingArgs(c, chooseServer)
}

// openBrowser is a seam for tests, like executablePath.
var openBrowser = interactive.OpenBrowser

// runLogin registers this machine with a server (AUTH-011).
//
// The argument is a saved server -- by its name, or by its address written any
// way that normalizes to the same one -- or the address of one that is not saved
// yet. A new one is saved once the login has succeeded, under a name the user
// is asked for (the address is offered), so a server is never saved for a login
// that did not finish.
func runLogin(cmd *cobra.Command, args []string) error {
	timeout, _ := cmd.Flags().GetDuration("timeout")
	label, _ := cmd.Flags().GetString("label")
	noBrowser, _ := cmd.Flags().GetBool("no-browser")
	qr, _ := cmd.Flags().GetBool("qrcode")
	newKey, _ := cmd.Flags().GetBool("new-key")
	nameFlag, _ := cmd.Flags().GetString("name")

	o := login.Options{
		Server: args[0],
		// CD-092: a server the working directory's local config names.
		FindLocalServer: func(arg string) (config.ServerEntry, bool, error) {
			eff, err := loadEffective()
			if err != nil {
				return config.ServerEntry{}, false, err
			}
			if e, ok := eff.FindServer(arg); ok && eff.ServerFromLocal(e.Name) {
				return e, true, nil
			}
			return config.ServerEntry{}, false, nil
		},
		Name: nameFlag, NameSet: cmd.Flags().Changed("name"),
		Label: label, NewKey: newKey, QR: qr,
		KeyDir:          deviceKeyDir(),
		T:               tr,
		SaveServerError: serverSaveErr,
	}
	// --qrcode is for a screen seen from elsewhere: the login is approved on
	// the phone that reads the code, so no browser is opened here (CD-110).
	if !noBrowser && !qr {
		o.Open = openBrowser
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
	defer cancel()
	ui := &terminalLogin{cmd: cmd, ctx: ctx}
	defer ui.stop()
	_, err := login.Run(ctx, o, ui)
	return err
}

// terminalLogin is login.UI on a terminal, or on whatever standard input is.
type terminalLogin struct {
	cmd *cobra.Command
	ctx context.Context
	// One reader of standard input for the whole login: the confirmation code
	// and the server's name both come from it, and two readers would each take
	// lines meant for the other.
	stdin <-chan string
	// Without a terminal the code prompt is printed once, and a ticker keeps
	// an eye on the login between lines.
	promptShown bool
	watch       *time.Ticker
}

func (t *terminalLogin) stop() {
	if t.watch != nil {
		t.watch.Stop()
	}
}

func (t *terminalLogin) Out() io.Writer                   { return t.cmd.OutOrStdout() }
func (t *terminalLogin) Err() io.Writer                   { return t.cmd.ErrOrStderr() }
func (t *terminalLogin) Approval(*devicekey.Registration) {}

func (t *terminalLogin) lines() <-chan string {
	if t.stdin == nil {
		t.stdin = startLineReader(t.ctx, t.cmd.InOrStdin())
	}
	return t.stdin
}

// Code reads the confirmation code the approver was shown (AUTH-026). It reads
// standard input whether or not it is a terminal, so the code can be piped in;
// with nothing to read, it stops.
func (t *terminalLogin) Code(ctx context.Context, watch func(context.Context) error, interval time.Duration) (string, error) {
	if p := prompterFor(t.cmd); p.IsTerminal() {
		return askCodeWhileWatching(ctx, p, watch, interval)
	}
	if !t.promptShown {
		fmt.Fprintln(t.Err(), "\n"+tr("login.confirm.prompt"))
		t.promptShown = true
		t.watch = time.NewTicker(interval)
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-t.watch.C:
		return "", watch(ctx)
	case line, ok := <-t.lines():
		if !ok {
			return "", login.NoInput(tr)
		}
		return strings.TrimSpace(line), nil
	}
}

// askCodeWhileWatching asks for the code as a terminal prompt while a goroutine
// keeps an eye on the login, as the line reader's select does: if the approver
// calls it off or the window closes, the prompt is ended and that error is the
// result. A prompt the person cancels is "no code entered".
func askCodeWhileWatching(ctx context.Context, p *interactive.Prompter, watch func(context.Context) error, interval time.Duration) (string, error) {
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var watchErr error
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-pctx.Done():
				return
			case <-tick.C:
				if err := watch(pctx); err != nil && pctx.Err() == nil {
					watchErr = err
					cancel()
					return
				}
			}
		}
	}()
	code, err := p.AskContext(pctx, tr("login.confirm.prompt"), "", func(string) error { return nil })
	cancel()
	<-watched
	switch {
	case watchErr != nil:
		return "", watchErr
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, interactive.ErrNoAnswer):
		return "", login.NoInput(tr)
	case err != nil:
		return "", err
	}
	return code, nil
}

// ServerName names a server that has just been logged in to for the first
// time: the user is asked, with the address as the answer an empty line gives.
// Where nobody can be asked, or input ends, the address is used: the login has
// already succeeded, and losing it over a prompt that went unanswered would be
// the worse outcome.
func (t *terminalLogin) ServerName(ctx context.Context, def string, check func(string) error) (string, error) {
	if !canAsk(t.cmd) {
		return def, nil
	}
	if p := prompterFor(t.cmd); p.IsTerminal() {
		// A cancel answers with the default too: the login has succeeded.
		return p.AskContext(ctx, tr("login.nameQuestion"), def, check)
	}
	for {
		fmt.Fprintf(t.Err(), "\n%s ", tr("login.namePrompt", "Default", def))
		var answer string
		select {
		case <-ctx.Done():
			return def, nil
		case line, ok := <-t.lines():
			if !ok {
				fmt.Fprintln(t.Err())
				return def, nil
			}
			answer = strings.TrimSpace(line)
		}
		if answer == "" {
			answer = def
		}
		if err := check(answer); err != nil {
			fmt.Fprintln(t.Err(), err.Error())
			continue
		}
		return answer, nil
	}
}

// startLineReader reads r a line at a time on its own goroutine, so a prompt can
// keep an eye on the login while it waits for somebody to type.
func startLineReader(ctx context.Context, r io.Reader) <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	return lines
}

// keyRefused reports whether a signed request failed because the server would
// not issue a challenge for the key (login.KeyRefused).
func keyRefused(err error) bool { return login.KeyRefused(err) }

// deviceKeyDir is where private keys live: alongside the rest of the CLI
// state, so one config home is the whole footprint.
func deviceKeyDir() string { return credential.KeyDir() }
