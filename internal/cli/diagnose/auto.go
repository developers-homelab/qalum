package diagnose

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/localport"
)

// auto.go is doctor's look at a directory's connections: a fixed port is
// probed (Connection), an automatic one is looked for the way `connect` would
// look for it (CD-095), without asking anybody and without opening anything.
// `qalum doctor` runs it from its working directory and `GET
// /diagnostics?dir=` from the directory a client names, through this one
// implementation.

// Lister lists this machine's listening sockets: localport.List, or a
// description of a machine in a test.
type Lister func() ([]localport.Listener, error)

// AutoConfigMessage words what is wrong with an automatic port's settings
// (CD-094, CD-096), err being AutoFor's *config.AutoError; any other error is
// its own text.
func AutoConfigMessage(tr Translate, err error, conn config.ConnectionEntry) string {
	var ae *config.AutoError
	if !errors.As(err, &ae) {
		return err.Error()
	}
	switch ae.Kind {
	case config.AutoOutsideLocal:
		return tr("auto.outsideLocal", "Name", fmt.Sprintf("%q", conn.Name))
	case config.AutoBadDir:
		return tr("auto.badDir", "Value", fmt.Sprintf("%q", ae.Value))
	case config.AutoBadRange:
		return tr("auto.badRange", "Value", fmt.Sprintf("%q", ae.Value))
	case config.AutoRemoteHost:
		return tr("auto.remoteHost", "Value", fmt.Sprintf("%q", ae.Value))
	case config.AutoOnlyField:
		return tr("auto.onlyField", "Value", ae.Value)
	}
	return err.Error()
}

// AutoConnection looks for conn's automatic port. isAuto is false for a
// connection with a fixed port, and r is then empty; found.Port is 0 unless
// exactly one server was found.
func AutoConnection(tr Translate, checkName string, conn config.ConnectionEntry, list Lister) (r Result, found localport.Candidate, isAuto bool) {
	a, isAuto, err := conn.AutoFor()
	if err != nil {
		return Result{checkName, Fail, AutoConfigMessage(tr, err, conn)}, found, true
	}
	if !isAuto {
		return r, found, false
	}
	ls, err := list()
	if err != nil {
		msg := tr("auto.listFailed", "Err", err.Error())
		if errors.Is(err, localport.ErrUnsupported) {
			msg = tr("auto.unsupported")
		}
		return Result{checkName, Fail, msg}, found, true
	}
	sel := localport.Select(ls, a.Dir, a.Min, a.Max)
	switch len(sel.Candidates) {
	case 0:
		msg := tr("auto.none", "Dir", a.Dir)
		if sel.Uninspected > 0 {
			msg += " " + tr("auto.uninspected", "Count", sel.Uninspected)
		}
		return Result{checkName, Fail, msg}, found, true
	case 1:
		c := sel.Candidates[0]
		return Result{checkName, OK, tr("doctor.auto.found", "Port", c.Port,
			"PID", c.PID, "Process", c.Name, "Dir", a.Dir)}, c, true
	}
	ports := make([]string, len(sel.Candidates))
	for i, c := range sel.Candidates {
		ports[i] = strconv.Itoa(c.Port)
	}
	return Result{checkName, Warn, tr("doctor.auto.many", "Dir", a.Dir, "Ports", strings.Join(ports, ", "))}, found, true
}

// ConnectionsAt is doctor's check of every connection of state, in name
// order: Connection for a fixed port; for an automatic one, AutoConnection
// and then the protocol check on the port it found.
func ConnectionsAt(tr Translate, state *config.State, list Lister) []Result {
	out := []Result{}
	for _, name := range sortedNames(state.Connections) {
		conn := state.Connections[name]
		checkName := fmt.Sprintf("connection:%s", name)
		r, found, isAuto := AutoConnection(tr, checkName, conn, list)
		if !isAuto {
			out = append(out, Connection(tr, name, conn)...)
			continue
		}
		if conn.ServiceProtocol == "https" && !conn.ServiceTLSVerify {
			out = append(out, Result{checkName, Warn, tr("doctor.conn.httpsNoVerify")})
		}
		out = append(out, r)
		conn.ServicePort, conn.ServiceHost = found.Port, found.Host
		if found.Port == 0 {
			continue
		}
		if r, ok := ProtocolCheck(tr, checkName, conn); ok {
			out = append(out, r)
		}
	}
	return out
}
