package commands

import (
	"context"
	"errors"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/developers-homelab/qalum/internal/cli/localport"
	"github.com/spf13/cobra"
)

// connect_named.go is `connect <name>` for a saved connection: the daemon
// opens it by name from this directory (`POST /connections/{name}/connect
// ?dir=`, API 1.2) and resolves it with the code this command uses -- the
// local config over the user's (CD-091, CD-092), this run's flags as
// overrides, the automatic port the pid names (CD-095), the closed-port
// check (ChecksServicePort). This command has already resolved the same
// things to word its own refusals, ask its own questions and print its own
// block; the daemon looks again, and what it finds is what opens.

// namedOpen is a saved connection opened by name.
type namedOpen struct {
	// dir is where this command runs; empty when it cannot say.
	dir string
	req daemon.ConnectRequest
	// choose is asked when the daemon found the automatic port's servers
	// changed since this command looked (ErrorAutoPortAmbiguous): the pid
	// chosen, or an exitErr saying they are several and nobody chose.
	choose func([]daemon.AutoCandidate) (int, error)
}

// namedOpenFor is the request `connect` sends for conn: the overrides its
// flags gave, the server it chose, the pid of the automatic port it found.
func namedOpenFor(cmd *cobra.Command, conn config.ConnectionEntry, eff *config.Effective, auto *daemon.AutoSpec,
	jsonOut, detach, noCheck bool, random *string, inspectOn bool) *namedOpen {
	o, _ := connectOverrides(cmd) // checked by resolveConnect already
	o.RandomFallback = random
	o.Inspect = inspectOn
	dir, err := config.LocalSearchDir()
	if err != nil {
		dir = ""
	}
	req := daemon.ConnectRequest{Detach: &detach, NoCheck: noCheck, Overrides: daemon.OverridesOf(o)}
	if auto != nil {
		req.PID = auto.PID
	}
	n := &namedOpen{dir: dir, req: req}
	n.choose = func(cands []daemon.AutoCandidate) (int, error) {
		return chooseCandidate(cmd, conn, eff.LocalFile, cands, jsonOut)
	}
	return n
}

// randomOverride is --no-random, --random or --random-fallback as the run's
// randomFallback; nil when none was given. A fallback is "accept" or it is
// not: anything else refuses a substitute, as it always has (CD-009).
func randomOverride(refuse, accept bool, fallback string) *string {
	v := ""
	switch {
	case refuse:
		v = "reject"
	case accept:
		v = "accept"
	case fallback == "accept":
		v = "accept"
	case fallback != "":
		v = "reject"
	default:
		return nil
	}
	return &v
}

// openConnectTunnel opens spec: by name when named is set and the daemon speaks API
// 1.2, else as POST /tunnels describes it in full.
func openConnectTunnel(ctx context.Context, c *daemon.Client, spec daemon.TunnelSpec, named *namedOpen) (daemon.TunnelInfo, *daemon.Attachment, error) {
	if named == nil || !c.Speaks("1.2") {
		return c.OpenTunnel(ctx, spec)
	}
	req := named.req
	req.Server = spec.Server
	for {
		t, att, err := c.ConnectConnection(ctx, spec.Name, named.dir, req)
		var refused *daemon.APIError
		if !errors.As(err, &refused) || refused.Code != daemon.ErrorAutoPortAmbiguous || len(refused.Candidates) == 0 {
			return t, att, err
		}
		pid, err := named.choose(refused.Candidates)
		if err != nil {
			return t, att, err
		}
		req.PID = pid
	}
}

// chooseCandidate is CD-095's question, for servers the daemon found: asked
// when somebody can answer it (interactive, not --json), and otherwise exit 2
// listing them, in the words resolveAutoPort uses.
func chooseCandidate(cmd *cobra.Command, conn config.ConnectionEntry, localFile string, cands []daemon.AutoCandidate, jsonOut bool) (int, error) {
	a, _, _ := conn.AutoFor()
	labels := make([]string, len(cands))
	for i, c := range cands {
		labels[i] = candidateLabel(localport.Candidate{Port: c.Port, Host: c.Host, PID: c.PID, Name: c.Process, Cwd: c.Cwd})
	}
	if !jsonOut && canAsk(cmd) {
		answer, err := prompterFor(cmd).Choose(tr("auto.choose", "Dir", a.Dir, "Count", len(labels)), labels)
		if err == nil {
			for i, l := range labels {
				if l == answer {
					return cands[i].PID, nil
				}
			}
		}
		if err != nil && !errors.Is(err, interactive.ErrNoAnswer) {
			return 0, err
		}
	}
	var b strings.Builder
	b.WriteString(tr("auto.many", "Dir", a.Dir))
	for _, l := range labels {
		b.WriteString("\n    " + l)
	}
	b.WriteString("\n\n  " + tr("auto.manyHint", "File", localFile))
	return 0, usageError(b.String()).(exitErr)
}
