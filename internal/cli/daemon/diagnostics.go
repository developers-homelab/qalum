package daemon

import (
	"net/http"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/diagnose"
	"github.com/developers-homelab/qalum/internal/cli/localport"
)

// DiagnosticResult is one check of `GET /diagnostics`, the shape `qalum
// doctor --json` prints.
type DiagnosticResult = diagnose.Result

// handleDiagnostics is `qalum doctor` less QALUM_TOKEN in a CLI's own
// environment, through the same checks (package diagnose), worded in English
// as the daemon's own sentences are. The daemon itself is the `daemon` check,
// and it answers.
//
// Without `dir`, the user config's servers and the connections on a fixed
// port. With it, `doctor` run in that directory: its local config is the
// `project_file` check (the name `doctor` has released), the checks below use
// the merged config (CD-091), and an automatic port is looked for as
// `connect` would look for it, without opening anything (CD-095).
func (d *Daemon) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	at, e := readWhere(r)
	if e != nil {
		writeError(w, e)
		return
	}
	tr := diagnose.In("en")
	out := []DiagnosticResult{diagnose.ConfigHome(tr)}
	state, err := config.Load()
	out = append(out, diagnose.StateFile(tr, state, err))
	if state != nil && at.dir != "" && at.scope != config.ScopeGlobal {
		eff, err := config.LoadForList(at.dir, at.scope)
		switch {
		case err != nil:
			out = append(out, DiagnosticResult{Check: "project_file", Status: diagnose.Fail,
				Message: localConfigError(err, at.dir).Message})
		case eff.LocalFile != "":
			out = append(out, DiagnosticResult{Check: "project_file", Status: diagnose.OK, Message: eff.LocalFile})
			state = eff.State
		}
	}
	if state != nil {
		out = append(out, diagnose.Servers(tr, state)...)
		out = append(out, diagnose.DeviceKeys(tr, state, credential.KeyDir())...)
	}
	out = append(out, DiagnosticResult{Check: "daemon", Status: diagnose.OK,
		Message: tr("doctor.daemon.running", "Sock", d.socketPath)})
	if state != nil {
		if at.dir == "" {
			out = append(out, diagnose.Connections(tr, state)...)
		} else {
			out = append(out, diagnose.ConnectionsAt(tr, state, d.listListeners)...)
		}
	}
	respond(w, http.StatusOK, out)
}

// listListeners lists this machine's listening sockets as the daemon's
// automatic ports see them (Config.Local).
func (d *Daemon) listListeners() ([]localport.Listener, error) {
	if d.local.List == nil {
		return localport.List()
	}
	return d.local.List()
}
