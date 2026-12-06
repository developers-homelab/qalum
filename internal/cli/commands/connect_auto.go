package commands

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/connect"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/diagnose"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/developers-homelab/qalum/internal/cli/localport"
	"github.com/spf13/cobra"
)

// connect_auto.go finds the port of a connection whose servicePort is "auto"
// (CD-095): the one port a server started in the local config is listening on.

// listListeners is localport.List, replaceable so tests can describe a
// machine instead of using this one.
var listListeners = localport.List

// resolveAutoPort finds the port for conn, an automatic one looked for in a.
//
// Exactly one candidate is the answer. None is exit 6, the code CD-036 keeps
// for "nothing is listening". Several are a question for the user when there
// is one to ask, and otherwise exit 2 listing them: guessing which of a
// local config's servers to make public is how a debugger port or an admin
// interface ends up on the internet.
func resolveAutoPort(cmd *cobra.Command, conn config.ConnectionEntry, a config.Auto, localFile string, jsonOut bool) (*daemon.AutoSpec, localport.Candidate, error) {
	ls, err := listListeners()
	if errors.Is(err, localport.ErrUnsupported) {
		return nil, localport.Candidate{}, usageError(tr("auto.unsupported"))
	}
	if err != nil {
		return nil, localport.Candidate{}, exitErr{msg: tr("auto.listFailed", "Err", err.Error()), code: exitcode.Unspecified}
	}
	r := localport.Select(ls, a.Dir, a.Min, a.Max)
	var picked localport.Candidate
	switch {
	case len(r.Candidates) == 0:
		msg := tr("auto.none", "Dir", a.Dir)
		if a.Max != 0 {
			msg = tr("auto.noneInRange", "Dir", a.Dir, "Range", conn.ServicePortRange)
		}
		if r.Uninspected > 0 {
			msg += "\n  " + tr("auto.uninspected", "Count", r.Uninspected)
		}
		return nil, picked, exitErr{msg: msg, code: exitcode.LocalPortNotListen}
	case len(r.Candidates) == 1:
		picked = r.Candidates[0]
	default:
		labels := make([]string, len(r.Candidates))
		for i, c := range r.Candidates {
			labels[i] = candidateLabel(c)
		}
		// CD-095: with somebody to ask, the choice is theirs, for this run.
		// --json is a stream for a program, not a person.
		if !jsonOut && canAsk(cmd) {
			answer, err := prompterFor(cmd).Choose(tr("auto.choose", "Dir", a.Dir, "Count", len(labels)), labels)
			if err == nil {
				for i, l := range labels {
					if l == answer {
						picked = r.Candidates[i]
					}
				}
				break
			}
			if !errors.Is(err, interactive.ErrNoAnswer) {
				return nil, picked, err
			}
		}
		var b strings.Builder
		b.WriteString(tr("auto.many", "Dir", a.Dir))
		for _, l := range labels {
			b.WriteString("\n    " + l)
		}
		b.WriteString("\n\n  " + tr("auto.manyHint", "File", localFile))
		return nil, picked, usageError(b.String())
	}
	return &daemon.AutoSpec{Dir: a.Dir, PortMin: a.Min, PortMax: a.Max, PID: picked.PID, Process: picked.Name, Cwd: picked.Cwd}, picked, nil
}

// candidateLabel is one server as the user sees it in a list: enough to tell
// the dev server from the debugger beside it.
func candidateLabel(c localport.Candidate) string {
	name := c.Name
	if name == "" {
		name = "?"
	}
	return fmt.Sprintf("%-5s  %-9s  pid %-6s %-10s %s", strconv.Itoa(c.Port), c.Host, strconv.Itoa(c.PID), name, c.Cwd)
}

// doctorAutoCheck is doctor's look at an automatic port (CD-095): what
// connect would find, without asking anybody and without opening anything.
// isAuto is false for a connection with a fixed port; found.Port is 0 unless
// exactly one server was found.
func doctorAutoCheck(checkName string, conn config.ConnectionEntry) (r doctorResult, found localport.Candidate, isAuto bool) {
	dr, found, isAuto := diagnose.AutoConnection(tr, checkName, conn, diagnose.Lister(listListeners))
	return doctorResult(dr), found, isAuto
}

// autoView is the established block's account of an automatic port.
func autoView(a *daemon.AutoSpec, host string) *connect.AutoView {
	if a == nil {
		return nil
	}
	// Where the server found was started, which says more than the directory
	// searched: in a monorepo it tells apps/web from apps/api.
	dir := a.Cwd
	if dir == "" {
		dir = a.Dir
	}
	return &connect.AutoView{Host: host, PID: a.PID, Process: a.Process, Dir: dir}
}

// autoFailed reports a failed automatic port in both renderings: the event
// CD-034 promises a --json reader, and the error itself for the person.
func autoFailed(jsonOut bool, name string, err error) error {
	if jsonOut {
		newEventEmitter(true)(connect.Event{Event: "failed", Name: name, Reason: err.Error(),
			State: connect.StateFailed, Retryable: false})
	}
	return err
}
