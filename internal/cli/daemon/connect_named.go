package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/diagnose"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/localport"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
)

// connect_named.go opens a saved connection by name (`POST
// /connections/{name}/connect`): the tunnel `qalum connect <name>` opens
// when run in the request's `dir` -- the connection looked up through the
// local config there (CD-091, CD-092), this run's overrides applied (§3.2),
// an automatic port looked for under the root (CD-095), and a closed fixed
// port refused for a connection of the local config (ChecksServicePort). The
// CLI's `connect <name>` sends its working directory here, so the two open
// the same tunnel from the same config by the same code.

// NamedOpen is one open of a saved connection by name.
type NamedOpen struct {
	Name string
	// Dir is where `connect` runs (CD-090); empty reads the user config only.
	Dir   string
	Scope config.Scope
	// Req is the request's body.
	Req ConnectRequest
}

// ResolveNamed is the tunnel o opens: the TunnelSpec `connect` would send,
// with Scope and Dir saying where the connection came from. Nothing is
// opened. Warnings `connect` would print are published as events.
func (d *Daemon) ResolveNamed(ctx context.Context, o NamedOpen) (TunnelSpec, *APIError) {
	eff, e := namedConfig(o)
	if e != nil {
		return TunnelSpec{}, e
	}
	c, ok := eff.Connections[o.Name]
	if !ok {
		where := "your qalum config"
		if eff.LocalFile != "" {
			where = "your qalum config or " + eff.LocalFile
		}
		return TunnelSpec{}, &APIError{StatusCode: http.StatusNotFound,
			Message: fmt.Sprintf("no connection named %q in %s", o.Name, where),
			Code:    ErrorConnectionNotFound, ExitCode: exitcode.UsageConfigError}
	}
	return d.resolveEntry(ctx, entryOpen{name: o.Name, conn: c, eff: eff, fromLocal: eff.ConnectionFromLocal(o.Name), req: o.Req})
}

// entryOpen is one connection to resolve into a TunnelSpec: a saved one
// found by name (ResolveNamed), or one of a stack file (stacks.go).
type entryOpen struct {
	// name is the tunnel's name, which events and refusals use.
	name string
	conn config.ConnectionEntry
	// eff is the config in effect where it is opened, and fromLocal whether
	// the connection is foreign input (CD-024, CD-104, ChecksServicePort): a
	// local config's, or a stack file's, whose file is eff.LocalFile.
	eff       *config.Effective
	fromLocal bool
	req       ConnectRequest
}

// resolveEntry is the tunnel o opens, by the rules of `connect <name>`:
// this run's overrides (§3.2), an automatic port's settings (CD-094,
// CD-096), the server (CD-091), the automatic port found (CD-095) or a
// closed fixed port refused, and the warnings `connect` prints, as events.
func (d *Daemon) resolveEntry(ctx context.Context, o entryOpen) (TunnelSpec, *APIError) {
	c, eff, fromLocal := o.conn, o.eff, o.fromLocal
	ov := o.req.Overrides.config()
	if err := ov.Check(); err != nil {
		return TunnelSpec{}, badRequest("overrides: " + err.Error())
	}
	c = c.Override(ov)

	// CD-094, CD-096: an automatic port's settings are checked before
	// anything else is done with the connection.
	a, isAuto, err := c.AutoFor()
	if err != nil {
		var ae *config.AutoError
		if errors.As(err, &ae) && ae.Kind == config.AutoOutsideLocal {
			return TunnelSpec{}, &APIError{StatusCode: http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("%q forwards to an automatic port, which is looked for in a local config's root; "+
					"open it with dir naming a directory of that local config", o.name),
				Code: ErrorAutoPort, ExitCode: exitcode.UsageConfigError}
		}
		return TunnelSpec{}, &APIError{StatusCode: http.StatusUnprocessableEntity,
			Message: diagnose.AutoConfigMessage(diagnose.In("en"), err, c),
			Code:    ErrorConfig, ExitCode: exitcode.UsageConfigError}
	}

	// A connection names no server; this run chooses one (CD-091).
	server := o.req.Server
	if server == "" {
		server = eff.CurrentServer
	}
	if server == "" {
		return TunnelSpec{}, &APIError{StatusCode: http.StatusUnprocessableEntity,
			Message: "no server was given and your qalum config has no current server; " +
				"send one, or run qalum config server use <name>",
			Code: ErrorServerNotFound, ExitCode: exitcode.UsageConfigError}
	}
	if s, ok := eff.FindServer(server); ok {
		server = s.Name
	}

	detach := true
	if o.req.Detach != nil {
		detach = *o.req.Detach
	}
	spec := connectionSpec(o.name, c, eff.State, server, detach)
	spec.Scope = ScopeGlobal
	if fromLocal {
		spec.Scope, spec.Dir = ScopeLocal, eff.LocalRoot
	}

	if isAuto {
		auto, found, e := d.findAuto(a, c, o.req.PID)
		if e != nil {
			return TunnelSpec{}, e
		}
		spec.ServicePort, spec.ServiceHost, spec.Auto = found.Port, found.Host, auto
	} else if ChecksServicePort(fromLocal, o.req.NoCheck) {
		if e := checkListening(spec); e != nil {
			return TunnelSpec{}, e
		}
	}

	// What `connect` warns about in the terminal, the daemon says here as
	// events (plan §3.7): a client opening by name may have no terminal.
	if f := upstream.Classify(ctx, spec.ServiceHost); f.Warned() {
		d.events.publish(Event{Type: EventTypeTunnel, Action: EventWarning, Name: o.name,
			Warning: upstream.ReachabilityWarning + "; " + f.Warning})
	}
	if c.Inspect && fromLocal && !ov.Inspect {
		// CD-104: a cloned repository can turn recording on; it is said, so
		// it is never on unseen.
		d.events.publish(Event{Type: EventTypeTunnel, Action: EventWarning, Name: o.name,
			Warning: "recording is on because " + eff.LocalFile + " turns it on (CD-104); qalum inspect " + o.name + " shows what it records"})
	}
	return spec, nil
}

// namedConfig is the config a connect of o reads: the user config without a
// directory or with scope=global, the merged one with dir (CD-091), and with
// scope=local the local config's connection only.
func namedConfig(o NamedOpen) (*config.Effective, *APIError) {
	if o.Dir == "" || o.Scope == config.ScopeGlobal {
		st, err := config.Load()
		if err != nil {
			return nil, configError(err)
		}
		return &config.Effective{State: st}, nil
	}
	eff, err := config.LoadEffectiveAt(o.Dir)
	if err != nil {
		return nil, localConfigError(err, o.Dir)
	}
	if o.Scope == config.ScopeLocal {
		if eff.LocalFile == "" {
			return nil, localConfigError(config.ErrNoLocal, o.Dir)
		}
		if !eff.ConnectionFromLocal(o.Name) {
			return nil, &APIError{StatusCode: http.StatusNotFound,
				Message: fmt.Sprintf("no connection named %q in %s", o.Name, eff.LocalFile),
				Code:    ErrorConnectionNotFound, ExitCode: exitcode.UsageConfigError}
		}
	}
	return eff, nil
}

// findAuto looks for an automatic port (CD-095): exactly one candidate is
// the answer; none is ErrorLocalPortNotListening; several are
// ErrorAutoPortAmbiguous with the candidates, unless pid names one of them.
// A pid that is no longer a candidate is refused the same way, with the
// candidates there are now.
func (d *Daemon) findAuto(a config.Auto, c config.ConnectionEntry, pid int) (*AutoSpec, localport.Candidate, *APIError) {
	var found localport.Candidate
	ls, err := d.listListeners()
	switch {
	case errors.Is(err, localport.ErrUnsupported):
		return nil, found, &APIError{StatusCode: http.StatusUnprocessableEntity,
			Message: "automatic ports are not supported on this system",
			Code:    ErrorConfig, ExitCode: exitcode.UsageConfigError}
	case err != nil:
		return nil, found, &APIError{StatusCode: http.StatusInternalServerError,
			Message: "the listening ports could not be listed: " + err.Error(), ExitCode: exitcode.Unspecified}
	}
	sel := localport.Select(ls, a.Dir, a.Min, a.Max)
	if len(sel.Candidates) == 0 {
		msg := "nothing started under " + a.Dir + " is listening"
		if a.Max != 0 {
			msg += " on a port in " + c.ServicePortRange
		}
		if sel.Uninspected > 0 {
			msg += fmt.Sprintf(" (%d listening processes could not be inspected)", sel.Uninspected)
		}
		return nil, found, &APIError{StatusCode: http.StatusUnprocessableEntity,
			Message: msg + "; start the local service first",
			Code:    ErrorLocalPortNotListening, ExitCode: exitcode.LocalPortNotListen}
	}
	switch {
	case pid != 0:
		ok := false
		for _, cand := range sel.Candidates {
			if cand.PID == pid {
				found, ok = cand, true
				break
			}
		}
		if !ok {
			return nil, found, ambiguous(a, sel.Candidates,
				fmt.Sprintf("the server chosen (pid %d) is no longer listening under %s", pid, a.Dir))
		}
	case len(sel.Candidates) == 1:
		found = sel.Candidates[0]
	default:
		return nil, found, ambiguous(a, sel.Candidates,
			fmt.Sprintf("%d servers started under %s are listening", len(sel.Candidates), a.Dir))
	}
	return &AutoSpec{Dir: a.Dir, PortMin: a.Min, PortMax: a.Max, PID: found.PID, Process: found.Name, Cwd: found.Cwd}, found, nil
}

// ambiguous is ErrorAutoPortAmbiguous: which server to make public is the
// user's choice (CD-095), never a guess.
func ambiguous(a config.Auto, cands []localport.Candidate, why string) *APIError {
	out := make([]AutoCandidate, len(cands))
	ports := make([]string, len(cands))
	for i, c := range cands {
		out[i] = AutoCandidate{Port: c.Port, Host: c.Host, PID: c.PID, Process: c.Name, Cwd: c.Cwd}
		ports[i] = strconv.Itoa(c.Port)
	}
	return &APIError{StatusCode: http.StatusConflict,
		Message: why + " (ports " + strings.Join(ports, ", ") + "); choose one and ask again with its pid, " +
			"or narrow the connection with serviceDir or servicePortRange",
		Code: ErrorAutoPortAmbiguous, ExitCode: exitcode.UsageConfigError, Candidates: out}
}

// handleConnectConnection opens a saved connection by name, with the stored
// credential: the same tunnel `qalum connect <name>` opens in `dir`,
// through the same path as `POST /tunnels`.
func (d *Daemon) handleConnectConnection(w http.ResponseWriter, r *http.Request) {
	var req ConnectRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	at, e := readWhere(r)
	if e != nil {
		writeError(w, e)
		return
	}
	spec, e := d.ResolveNamed(r.Context(), NamedOpen{Name: r.PathValue("name"), Dir: at.dir, Scope: at.scope, Req: req})
	if e != nil {
		writeError(w, e)
		return
	}
	d.createTunnel(w, r, spec)
}
