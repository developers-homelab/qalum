package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/term"
)

// Exit codes (CD-036), as the CLI uses them. An answer from the daemon carries
// its own (APIError.exit_code), which is passed on as it is.
const (
	exitOK           = 0
	exitFailure      = 1
	exitUsage        = 2
	exitTunnelFailed = 5
	exitInterrupted  = 130
)

const (
	markFail = "✗"
	markWarn = "⚠"
	markDot  = "·"
)

// environment is what the plugin uses of the process; tests give their own.
type environment struct {
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
	getenv   func(string) string
	getwd    func() (string, error)
	stdinTTY bool
	// connect returns a client of this user's daemon and the endpoint it
	// reaches it at.
	connect func() (*client, string, error)
}

func systemEnvironment() *environment {
	return &environment{
		stdin:    os.Stdin,
		stdout:   os.Stdout,
		stderr:   os.Stderr,
		getenv:   os.Getenv,
		getwd:    os.Getwd,
		stdinTTY: term.IsTerminal(int(os.Stdin.Fd())),
		connect: func() (*client, string, error) {
			home, err := configHome(os.Getenv, os.UserHomeDir)
			if err != nil {
				return nil, "", err
			}
			endpoint, err := endpointFor(runtime.GOOS, home)
			if err != nil {
				return nil, "", err
			}
			return newIPCClient(endpoint), endpoint, nil
		},
	}
}

// app is one run of the plugin.
type app struct {
	env         *environment
	inv         *invocation
	t           *translator
	c           *client
	endpoint    string
	interactive bool
	in          *bufio.Reader
	target      stackRequest
}

// execute runs the plugin with args and returns its exit code.
func execute(ctx context.Context, args []string, env *environment) int {
	inv, err := parseArgs(args)
	if inv.metadata {
		fmt.Fprintln(env.stdout, metadataJSON())
		return exitOK
	}
	a := &app{env: env, inv: inv, t: newTranslator(resolveLang(inv.lang, env.getenv, "")), in: bufio.NewReader(env.stdin)}
	if err != nil {
		if u, ok := errorsAsUsage(err); ok {
			printUsageError(env.stderr, a.t, u, inv.command)
			return exitUsage
		}
		return a.report(err)
	}
	if inv.help {
		fmt.Fprintln(env.stdout, usageText(a.t, inv.command))
		return exitOK
	}
	if a.target, err = stackTarget(inv.file, env.getwd); err != nil {
		a.fail(a.t.T("cwd.unreadable", "Err", err.Error()))
		return exitFailure
	}

	a.c, a.endpoint, err = env.connect()
	if err != nil {
		a.fail(a.t.T("daemon.noEndpoint", "Err", err.Error()))
		return exitFailure
	}
	if err := a.c.ping(ctx); err != nil {
		return a.report(err)
	}
	st, err := a.c.info(ctx)
	if err != nil {
		return a.report(err)
	}
	// ST-033: the plugin cannot read the user config; the daemon says what
	// it holds, and the command line comes first.
	a.t = newTranslator(resolveLang(inv.lang, env.getenv, st.Language))
	a.interactive = resolveInteractive(inv.interactive, env.getenv, st.Interactive, env.stdinTTY)

	switch inv.command {
	case cmdUp:
		return a.up(ctx)
	case cmdDown:
		return a.down(ctx)
	case cmdPs:
		return a.ps(ctx)
	case cmdLogs:
		return a.logs(ctx)
	case cmdConfig:
		return a.config(ctx)
	}
	return exitUsage
}

// resolveInteractive is CD-030 for a plugin: the flags, QALUM_NO_INTERACTIVE,
// the user config's `interactive` as `GET /info` reports it, then whether
// stdin is a terminal.
func resolveInteractive(flag string, getenv func(string) string, saved string, stdinTTY bool) bool {
	switch flag {
	case "false":
		return false
	case "true":
		return true
	}
	if v := getenv("QALUM_NO_INTERACTIVE"); v == "1" || v == "true" {
		return false
	}
	if saved == "false" {
		return false
	}
	return stdinTTY
}

// stackTarget names the stack for `POST /stacks`: the file given with -f,
// absolute, or the working directory to walk up from (ST-002).
func stackTarget(file string, getwd func() (string, error)) (stackRequest, error) {
	if file != "" && filepath.IsAbs(file) {
		return stackRequest{File: filepath.Clean(file)}, nil
	}
	wd, err := getwd()
	if err != nil {
		return stackRequest{}, err
	}
	if file != "" {
		return stackRequest{File: filepath.Join(wd, file)}, nil
	}
	return stackRequest{Dir: filepath.Clean(wd)}, nil
}

// fail writes one failure line to stderr.
func (a *app) fail(msg string) {
	fmt.Fprintf(a.env.stderr, "%s %s\n", markFail, msg)
}

// report writes err as the user should read it and returns the exit code.
func (a *app) report(err error) int {
	var (
		api *apiError
		ver *versionError
		tr  *transportError
	)
	switch {
	case errors.Is(err, context.Canceled):
		return exitInterrupted
	case errors.Is(err, errNoDaemon):
		// ST-034: the plugin does not start the daemon (that is the CLI's).
		a.fail(a.t.T("daemon.notRunning"))
		fmt.Fprintf(a.env.stderr, "\n  qalum daemon start\n")
		return exitFailure
	case errors.As(err, &ver):
		if ver.TooOld {
			a.fail(a.t.T("daemon.tooOld", "Min", ver.Min, "Max", ver.Max, "Want", apiVersion))
			fmt.Fprintf(a.env.stderr, "\n  qalum daemon restart\n")
		} else {
			a.fail(a.t.T("daemon.tooNew", "Min", ver.Min, "Max", ver.Max, "Want", apiVersion))
		}
		return exitFailure
	case errors.As(err, &api):
		a.fail(a.apiMessage(api))
		return api.ExitCode
	case errors.As(err, &tr):
		a.fail(a.t.T("daemon.failed", "Endpoint", a.endpoint, "Err", tr.Error()))
		return exitFailure
	}
	a.fail(err.Error())
	return exitFailure
}

// apiMessage words a refusal: the codes a client words for itself, then the
// daemon's own sentence (the API's Errors section).
func (a *app) apiMessage(e *apiError) string {
	var msg string
	switch e.Code {
	case codeStackFileNotFound:
		if a.target.File != "" {
			msg = a.t.T("stack.fileNotFound", "File", a.target.File)
		} else {
			msg = a.t.T("stack.noFileFound", "Dir", a.target.Dir)
		}
	case codeStackInvalid:
		msg = a.t.T("stack.invalid", "Err", e.Message)
	case codeStackExists:
		msg = a.t.T("stack.exists", "Err", e.Message)
	case codeStackNameChanged:
		msg = a.t.T("stack.nameChanged", "Err", e.Message)
	case codeStackNotFound:
		msg = a.t.T("stack.notFound", "Err", e.Message)
	case codeAlreadyRunning:
		msg = a.t.T("up.alreadyRunning", "Err", e.Message)
	case codeServerNotFound:
		msg = a.t.T("up.serverNotFound", "Err", e.Message)
	case codeNoCredential, codeNotLoggedIn:
		msg = a.t.T("up.noKey", "Err", e.Message)
	default:
		msg = e.Message
	}
	if e.Connection != "" {
		msg = e.Connection + ": " + msg
	}
	return msg
}

// readLine reads one answer from stdin; false when the input ended.
func (a *app) readLine() (string, bool) {
	line, err := a.in.ReadString('\n')
	if err != nil && line == "" {
		return "", false
	}
	return strings.TrimSpace(line), true
}

// sameFile reports whether two absolute paths name one file, as the platform
// compares them.
func sameFile(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// within reports whether path is dir or under it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// decodeStream reads an NDJSON stream into a channel of values until it ends;
// the error channel carries why it ended (io.EOF at its end). Both stop when
// done is closed.
func decodeStream[T any](r io.Reader, done <-chan struct{}) (<-chan T, <-chan error) {
	out := make(chan T)
	errc := make(chan error, 1)
	go func() {
		dec := json.NewDecoder(r)
		for {
			var v T
			if err := dec.Decode(&v); err != nil {
				errc <- err
				return
			}
			select {
			case out <- v:
			case <-done:
				return
			}
		}
	}()
	return out, errc
}
