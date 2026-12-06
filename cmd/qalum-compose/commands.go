package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

// maxUpAttempts bounds the asks one `up` makes: each choice of a candidate or
// login answers one refusal, so a stack needs one ask per connection and
// server at most, and a daemon refusing the same thing again is not asked
// forever.
const maxUpAttempts = 64

// up registers the stack and opens it (ST-020 … ST-022).
func (a *app) up(ctx context.Context) int {
	st, err := a.c.addStack(ctx, a.target, false)
	if err != nil {
		return a.report(err)
	}
	req := stackUpRequest{
		Connections: a.inv.connections,
		Profiles:    a.inv.profiles,
		Server:      a.inv.server,
		Detach:      a.inv.detach,
	}
	loggedIn := map[string]bool{}
	for attempt := 0; attempt < maxUpAttempts; attempt++ {
		resp, err := a.c.up(ctx, st.Name, req)
		if err != nil {
			var e *apiError
			if !errors.As(err, &e) {
				return a.report(err)
			}
			switch e.Code {
			case codeAutoPortAmbiguous:
				if e.Connection == "" || len(e.Candidates) == 0 {
					return a.report(err)
				}
				if _, asked := req.Pids[e.Connection]; asked {
					return a.report(err)
				}
				pid, code := a.chooseCandidate(e)
				if code != exitOK {
					return code
				}
				if req.Pids == nil {
					req.Pids = map[string]int{}
				}
				req.Pids[e.Connection] = pid
				continue
			case codeNotLoggedIn:
				target := loginTargetOf(e, req, st)
				if !a.interactive || target.Server == "" || loggedIn[target.Server] {
					return a.notLoggedIn(e, target)
				}
				loggedIn[target.Server] = true
				if code := a.login(ctx, target); code != exitOK {
					return code
				}
				continue
			}
			return a.report(err)
		}
		if req.Detach {
			defer resp.Body.Close()
			var up stackInfo
			if err := json.NewDecoder(resp.Body).Decode(&up); err != nil {
				return a.report(&transportError{err})
			}
			fmt.Fprintln(a.env.stdout, a.t.T("up.done", "Name", up.Name))
			a.printStack(up)
			return exitOK
		}
		return a.attached(ctx, resp.Body, st)
	}
	a.fail(a.t.T("up.tooManyAttempts"))
	return exitFailure
}

// loginTargetOf is the login a not_logged_in refusal asks for. The refusal's
// `server` names it by address and name (ST-006): the address logs in and the
// name is what the server is saved under, so a server only the stack file has
// can be logged in to. Without it (an older daemon), a saved server's name:
// the tunnel's, else the one asked for, else the file's currentServer.
func loginTargetOf(e *apiError, req stackUpRequest, st stackInfo) loginRequest {
	if e.Server != nil && e.Server.Host != "" {
		return loginRequest{Server: e.Server.Host, Name: e.Server.Name}
	}
	switch {
	case e.Tunnel != nil && e.Tunnel.Server != "":
		return loginRequest{Server: e.Tunnel.Server}
	case req.Server != "":
		return loginRequest{Server: req.Server}
	}
	return loginRequest{Server: st.CurrentServer}
}

// serverLabel is how a login's server is named to the user: its name, else
// its address.
func serverLabel(target loginRequest) string {
	if target.Name != "" {
		return target.Name
	}
	return target.Server
}

// notLoggedIn reports a server without a key where the plugin cannot log in,
// with the `qalum login` that would.
func (a *app) notLoggedIn(e *apiError, target loginRequest) int {
	a.fail(a.apiMessage(e))
	if target.Server != "" {
		cmd := "qalum login " + quoteArg(target.Server)
		if target.Name != "" {
			cmd += " --name " + quoteArg(target.Name)
		}
		fmt.Fprintf(a.env.stderr, "\n  %s\n\n  %s\n", a.t.T("up.loginFirst", "Server", serverLabel(target)), cmd)
	}
	return e.ExitCode
}

// chooseCandidate lists the servers an automatic port found and, when it can
// ask, lets the user pick one for this run (CD-095). It returns the PID chosen,
// or the exit code to end with.
func (a *app) chooseCandidate(e *apiError) (int, int) {
	w := a.env.stderr
	fmt.Fprintf(w, "%s %s\n", markWarn, a.t.T("up.ambiguous", "Connection", e.Connection))
	for i, c := range e.Candidates {
		host := c.Host
		if host == "" {
			host = "*"
		}
		line := fmt.Sprintf("  %d. %s:%d  PID %d", i+1, host, c.Port, c.PID)
		if c.Process != "" {
			line += " " + c.Process
		}
		if c.Cwd != "" {
			line += "  " + c.Cwd
		}
		fmt.Fprintln(w, line)
	}
	code := e.ExitCode
	if code == 0 || code == exitFailure {
		code = exitUsage
	}
	if !a.interactive {
		fmt.Fprintf(w, "\n%s %s\n", markFail, a.t.T("up.ambiguousCannotAsk"))
		return 0, code
	}
	for {
		fmt.Fprint(w, a.t.T("up.ambiguousPrompt", "Max", len(e.Candidates)))
		answer, ok := a.readLine()
		if !ok {
			fmt.Fprintln(w)
			a.fail(a.t.T("input.ended"))
			return 0, exitUsage
		}
		n, err := strconv.Atoi(answer)
		if err == nil && n >= 1 && n <= len(e.Candidates) {
			return e.Candidates[n-1].PID, exitOK
		}
		fmt.Fprintln(w, a.t.T("up.ambiguousNotAChoice", "Answer", answer, "Max", len(e.Candidates)))
	}
}

// attached follows an attached `up` until the daemon ends it or the user
// presses Ctrl-C. Leaving closes the stream, and that is what closes the
// tunnels this run opened (ST-022): nothing else has to be sent.
func (a *app) attached(ctx context.Context, body io.ReadCloser, st stackInfo) int {
	defer body.Close()
	stopWatch := closeOnDone(ctx, body)
	defer stopWatch()
	done := make(chan struct{})
	defer close(done)
	msgs, errc := decodeStream[stackMessage](body, done)

	width := 0
	for _, c := range st.Connections {
		width = max(width, displayWidth(c.Name))
	}
	last := map[string]string{}
	for {
		select {
		case <-ctx.Done():
			fmt.Fprintf(a.env.stderr, "\n  %s %s\n", markDot, a.t.T("up.closing", "Name", st.Name))
			return exitInterrupted
		case err := <-errc:
			if ctx.Err() != nil {
				fmt.Fprintf(a.env.stderr, "\n  %s %s\n", markDot, a.t.T("up.closing", "Name", st.Name))
				return exitInterrupted
			}
			if errors.Is(err, io.EOF) {
				a.fail(a.t.T("up.streamEnded"))
			} else {
				a.fail(a.t.T("up.streamLost", "Err", err.Error()))
			}
			return exitFailure
		case m := <-msgs:
			conn := m.Connection
			switch {
			case m.End != nil:
				return a.endOfRun(*m.End)
			case m.Tunnel != nil:
				if conn == "" {
					conn = m.Tunnel.StackConnection
				}
				line := a.tunnelLine(conn, width, *m.Tunnel)
				if last[conn] != line {
					last[conn] = line
					fmt.Fprintln(a.env.stdout, line)
				}
			case m.Log != nil:
				fmt.Fprintf(a.env.stdout, "%s | %s\n", padRight(conn, width), m.Log.Text)
			}
		}
	}
}

// endOfRun reports why the daemon ended an attached `up`.
func (a *app) endOfRun(end stackEnd) int {
	if end.Shutdown {
		fmt.Fprintf(a.env.stderr, "\n  %s %s\n", markDot, a.t.T("up.daemonStopped"))
		return exitOK
	}
	msg := end.Error
	if msg == "" {
		msg = a.t.T("up.ended")
	}
	if end.Connection != "" {
		msg = end.Connection + ": " + msg
	}
	fmt.Fprintln(a.env.stderr)
	a.fail(msg)
	if end.ExitCode != 0 {
		return end.ExitCode
	}
	return exitTunnelFailed
}

// tunnelLine is one line about a tunnel of the stack: its state, and where it
// is reachable once connected.
func (a *app) tunnelLine(conn string, width int, ti tunnelInfo) string {
	line := padRight(conn, width) + " | " + a.stateLabel(ti.State)
	switch ti.State {
	case "connected":
		host := ti.LocalHost
		if host == "" {
			host = "127.0.0.1" // the daemon's default service host (CD-024)
		}
		if ti.Public != "" {
			line += "  " + ti.Public
		}
		if ti.Local != 0 {
			line += " → " + host + ":" + strconv.Itoa(ti.Local)
		}
	case "reconnecting":
		if ti.Reason != "" {
			line += "  " + ti.Reason
		}
		if ti.Attempt > 0 {
			line += "  " + a.t.T("up.attempt", "Attempt", ti.Attempt)
		}
	default:
		if ti.Reason != "" {
			line += "  " + ti.Reason
		}
	}
	return line
}

// stateLabel words a StackConnection or TunnelInfo state.
func (a *app) stateLabel(state string) string {
	switch state {
	case "closed", "connecting", "connected", "reconnecting", "failed", "stopped":
		return a.t.T("state." + state)
	}
	return state
}

// stackName is the stack's name. A file the daemon can read names it (a dry
// run, which records nothing); one that is gone or no longer valid is still a
// stack (ST-011), found among the daemon's stacks by its file or directory.
// The dry run's answer is returned too, when there is one.
func (a *app) stackName(ctx context.Context) (string, *stackInfo, error) {
	st, err := a.c.addStack(ctx, a.target, true)
	if err == nil {
		return st.Name, &st, nil
	}
	var e *apiError
	if errors.As(err, &e) && (e.Code == codeStackInvalid || e.Code == codeStackFileNotFound) {
		if list, lerr := a.c.stacks(ctx); lerr == nil {
			if s, ok := matchStack(list, a.target); ok {
				return s.Name, nil, nil
			}
		}
	}
	return "", nil, err
}

// matchStack finds the stack of a file, or the nearest one at or above a
// directory, as the walk up would (ST-002).
func matchStack(list []stackInfo, target stackRequest) (stackInfo, bool) {
	if target.File != "" {
		for _, s := range list {
			if sameFile(s.File, target.File) {
				return s, true
			}
		}
		return stackInfo{}, false
	}
	var best stackInfo
	found := false
	for _, s := range list {
		if s.Dir == "" || !within(s.Dir, target.Dir) {
			continue
		}
		if !found || len(s.Dir) > len(best.Dir) {
			best, found = s, true
		}
	}
	return best, found
}

// down closes the stack's tunnels (ST-023).
func (a *app) down(ctx context.Context) int {
	name, _, err := a.stackName(ctx)
	if err != nil {
		return a.report(err)
	}
	st, err := a.c.down(ctx, name, stackDownRequest{RemoveOrphans: a.inv.removeOrphans})
	if err != nil {
		var e *apiError
		if errors.As(err, &e) && e.Code == codeStackNotFound {
			fmt.Fprintln(a.env.stderr, a.t.T("down.notAdded", "Name", name))
			return exitOK
		}
		return a.report(err)
	}
	fmt.Fprintln(a.env.stdout, a.t.T("down.done", "Name", st.Name))
	if len(st.Orphans) > 0 && !a.inv.removeOrphans {
		fmt.Fprintf(a.env.stderr, "%s %s\n", markWarn, a.t.N("down.orphansLeft", len(st.Orphans)))
	}
	return exitOK
}

// ps prints each connection of the stack and its state.
func (a *app) ps(ctx context.Context) int {
	name, dry, err := a.stackName(ctx)
	if err != nil {
		return a.report(err)
	}
	st, err := a.c.stack(ctx, name)
	if err != nil {
		var e *apiError
		if !errors.As(err, &e) || e.Code != codeStackNotFound || dry == nil {
			return a.report(err)
		}
		// Never brought up: the file's connections, none open.
		fmt.Fprintln(a.env.stderr, a.t.T("ps.notAdded", "Name", name))
		st = *dry
	}
	if st.Error != "" {
		fmt.Fprintf(a.env.stderr, "%s %s\n", markWarn, a.t.T("ps.fileError", "Err", st.Error))
	}
	a.printStack(st)
	return exitOK
}

// printStack prints the stack as a table: connection, tunnel, state, public
// address; orphans last.
func (a *app) printStack(st stackInfo) {
	rows := [][]string{{
		a.t.T("ps.header.connection"), a.t.T("ps.header.tunnel"), a.t.T("ps.header.state"), a.t.T("ps.header.public"),
	}}
	for _, c := range st.Connections {
		public := ""
		if c.Tunnel != nil {
			public = c.Tunnel.Public
		}
		rows = append(rows, []string{c.Name, c.TunnelName, a.stateLabel(c.State), public})
	}
	for _, o := range st.Orphans {
		rows = append(rows, []string{o.StackConnection + " " + a.t.T("ps.orphan"), o.Name, a.stateLabel(o.State), o.Public})
	}
	writeTable(a.env.stdout, rows)
}

// logs prints the logs of the stack's tunnels, each line after its
// connection's name (ST-032).
func (a *app) logs(ctx context.Context) int {
	name, _, err := a.stackName(ctx)
	if err != nil {
		return a.report(err)
	}
	st, err := a.c.stack(ctx, name)
	if err != nil {
		var e *apiError
		if errors.As(err, &e) && e.Code == codeStackNotFound {
			fmt.Fprintln(a.env.stderr, a.t.T("logs.none", "Name", name))
			return exitOK
		}
		return a.report(err)
	}
	selected := st.Connections
	if len(a.inv.connections) > 0 {
		byName := map[string]stackConnection{}
		for _, c := range st.Connections {
			byName[c.Name] = c
		}
		selected = nil
		for _, n := range a.inv.connections {
			c, ok := byName[n]
			if !ok {
				a.fail(a.t.T("logs.unknownConnection", "Connection", n, "Name", st.Name))
				return exitUsage
			}
			selected = append(selected, c)
		}
	}
	var open []stackConnection
	width := 0
	for _, c := range selected {
		if c.State == "closed" || c.TunnelName == "" {
			continue
		}
		open = append(open, c)
		width = max(width, displayWidth(c.Name))
	}
	if len(open) == 0 {
		fmt.Fprintln(a.env.stderr, a.t.T("logs.none", "Name", st.Name))
		return exitOK
	}
	if a.inv.follow {
		return a.followLogs(ctx, open, width)
	}
	return a.dumpLogs(ctx, open, width)
}

type taggedLine struct {
	conn string
	line logLine
}

// dumpLogs prints the lines each tunnel kept, merged in time order.
func (a *app) dumpLogs(ctx context.Context, open []stackConnection, width int) int {
	var all []taggedLine
	for _, c := range open {
		resp, err := a.c.logs(ctx, c.TunnelName, false)
		if err != nil {
			if a.tunnelGone(err, c.Name) {
				continue
			}
			return a.report(err)
		}
		dec := json.NewDecoder(resp.Body)
		for {
			var l logLine
			if err := dec.Decode(&l); err != nil {
				_ = resp.Body.Close()
				if errors.Is(err, io.EOF) {
					break
				}
				if ctx.Err() != nil {
					return exitInterrupted
				}
				return a.report(&transportError{err})
			}
			all = append(all, taggedLine{c.Name, l})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return lineTime(all[i].line).Before(lineTime(all[j].line)) })
	for _, l := range all {
		fmt.Fprintf(a.env.stdout, "%s | %s\n", padRight(l.conn, width), l.line.Text)
	}
	return exitOK
}

// lineTime is a line's time; a line without a readable one sorts first and
// keeps its place among such lines.
func lineTime(l logLine) time.Time {
	t, err := time.Parse(time.RFC3339Nano, l.Ts)
	if err != nil {
		return time.Time{}
	}
	return t
}

// followLogs prints each tunnel's lines as they come, until every stream ends
// or the user presses Ctrl-C.
func (a *app) followLogs(ctx context.Context, open []stackConnection, width int) int {
	done := make(chan struct{})
	defer close(done)
	lines := make(chan taggedLine)
	ended := make(chan error, len(open))
	for _, c := range open {
		resp, err := a.c.logs(ctx, c.TunnelName, true)
		if err != nil {
			if a.tunnelGone(err, c.Name) {
				ended <- nil
				continue
			}
			return a.report(err)
		}
		stop := closeOnDone(ctx, resp.Body)
		go func(conn string, body io.ReadCloser) {
			defer body.Close()
			defer stop()
			dec := json.NewDecoder(body)
			for {
				var l logLine
				if err := dec.Decode(&l); err != nil {
					if errors.Is(err, io.EOF) {
						err = nil
					}
					ended <- err
					return
				}
				select {
				case lines <- taggedLine{conn, l}:
				case <-done:
					return
				}
			}
		}(c.Name, resp.Body)
	}
	remaining := len(open)
	for remaining > 0 {
		select {
		case <-ctx.Done():
			return exitInterrupted
		case l := <-lines:
			fmt.Fprintf(a.env.stdout, "%s | %s\n", padRight(l.conn, width), l.line.Text)
		case err := <-ended:
			remaining--
			if err != nil && ctx.Err() == nil {
				a.fail(a.t.T("up.streamLost", "Err", err.Error()))
			}
		}
	}
	if ctx.Err() != nil {
		return exitInterrupted
	}
	return exitOK
}

// tunnelGone reports, and says, that a connection's tunnel closed between
// listing the stack and asking for its log.
func (a *app) tunnelGone(err error, conn string) bool {
	var e *apiError
	if errors.As(err, &e) && (e.Code == codeNoSuchTunnel || e.Status == 404) {
		fmt.Fprintf(a.env.stderr, "%s %s\n", markWarn, a.t.T("logs.gone", "Connection", conn))
		return true
	}
	return false
}

// config prints the stack as the daemon reads and checks it, recording and
// opening nothing (`POST /stacks?dry_run=true`).
func (a *app) config(ctx context.Context) int {
	raw, err := a.c.dryRunRaw(ctx, a.target)
	if err != nil {
		return a.report(err)
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return a.report(&transportError{err})
	}
	buf.WriteByte('\n')
	_, _ = a.env.stdout.Write(buf.Bytes())
	return exitOK
}

// quoteArg quotes a name for a command line when it needs it.
func quoteArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'`$&|;<>()*?[]{}\\") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}
