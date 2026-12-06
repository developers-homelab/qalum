package main

import (
	"context"
	"errors"
	"fmt"
	"io"
)

// login logs in through the daemon (`POST /logins`) to target's server, by
// its address and the name to save it under when the daemon gave both, as
// `qalum login` would, printing what the login says and answering its questions from
// stdin. It returns exitOK once the key is stored.
//
// The URL is printed, not opened: opening a browser means running a program,
// and this plugin runs none (ST-034).
func (a *app) login(ctx context.Context, target loginRequest) int {
	server := serverLabel(target)
	fmt.Fprintf(a.env.stderr, "%s %s\n", markDot, a.t.T("login.start", "Server", server))
	target.Lang = a.t.lang
	resp, err := a.c.login(ctx, target)
	if err != nil {
		return a.report(err)
	}
	// Leaving closes the stream, which abandons a login not yet done.
	defer resp.Body.Close()
	stopWatch := closeOnDone(ctx, resp.Body)
	defer stopWatch()
	done := make(chan struct{})
	defer close(done)
	events, errc := decodeStream[loginEvent](resp.Body, done)

	answers := make(chan string, 1)
	inputEnded := make(chan struct{}, 1)
	var id string
	for {
		select {
		case <-ctx.Done():
			return exitInterrupted
		case err := <-errc:
			if ctx.Err() != nil {
				return exitInterrupted
			}
			if errors.Is(err, io.EOF) {
				a.fail(a.t.T("login.streamEnded"))
			} else {
				a.fail(a.t.T("up.streamLost", "Err", err.Error()))
			}
			return exitFailure
		case <-inputEnded:
			fmt.Fprintln(a.env.stderr)
			a.fail(a.t.T("input.ended"))
			return exitUsage
		case answer := <-answers:
			if err := a.c.answerLogin(ctx, id, answer); err != nil {
				return a.report(err)
			}
		case e := <-events:
			switch e.Type {
			case "started":
				id = e.ID
			case "message":
				w := a.env.stderr
				if e.Stream == "out" {
					w = a.env.stdout
				}
				fmt.Fprintln(w, e.Text)
			case "approve":
				fmt.Fprintf(a.env.stderr, "\n  %s\n\n    %s\n\n", a.t.T("login.approve"), e.URL)
				if e.Fingerprint != "" {
					fmt.Fprintf(a.env.stderr, "  %s\n", a.t.T("login.fingerprint", "Fingerprint", e.Fingerprint))
				}
			case "question":
				switch e.Question {
				case "code":
					fmt.Fprint(a.env.stderr, a.t.T("login.askCode"))
				case "name":
					fmt.Fprint(a.env.stderr, a.t.T("login.askName", "Default", e.Default))
				default:
					fmt.Fprintf(a.env.stderr, "%s: ", e.Question)
				}
				go func() {
					line, ok := a.readLine()
					if !ok {
						inputEnded <- struct{}{}
						return
					}
					answers <- line
				}()
			case "done":
				name := e.Server
				if name == "" {
					name = server
				}
				fmt.Fprintf(a.env.stderr, "%s %s\n", markDot, a.t.T("login.done", "Server", name))
				return exitOK
			case "error":
				msg := e.Error
				if msg == "" {
					msg = e.ErrorCode
				}
				a.fail(a.t.T("login.failed", "Server", server, "Err", msg))
				if e.ExitCode != 0 {
					return e.ExitCode
				}
				return exitFailure
			}
		}
	}
}
