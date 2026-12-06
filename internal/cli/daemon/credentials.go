package daemon

import (
	"net/http"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// credentials.go is what `whoami` and `logout` do, for an API client
// (`GET /credentials`, `DELETE /credentials/{server}`): the same code as the
// CLI's (credential.Describe, credential.Logout), less what only the CLI's
// own environment holds. QALUM_TOKEN is never read here (CD-118).

// CredentialInfo is public metadata about one server's saved device key:
// credential.Info.
type CredentialInfo = credential.Info

// CredentialLogoutResult answers `DELETE /credentials/{server}`.
type CredentialLogoutResult struct {
	Server      string `json:"server"`
	Removed     bool   `json:"removed"`
	Revoked     bool   `json:"revoked"`
	ServerClear bool   `json:"server_clear"`
	Warning     string `json:"warning,omitempty"`
}

// ErrorCredentialBusy: a login or Remote pairing the daemon runs is using the
// credential, and logging out now would race it.
const ErrorCredentialBusy = "credential_busy"

func (d *Daemon) handleCredentials(w http.ResponseWriter, _ *http.Request) {
	cfg, err := config.Load()
	if err != nil {
		writeError(w, configError(err))
		return
	}
	respond(w, http.StatusOK, credential.List(cfg, credential.KeyDir()))
}

// handleCredentialLogout is `qalum logout <server>`: revoke the key on the
// server while it can still sign, then remove it here even if the server
// cannot be reached. A result that cannot prove the server revoked it says so.
func (d *Daemon) handleCredentialLogout(w http.ResponseWriter, r *http.Request) {
	if !d.credentialMu.TryLock() {
		writeError(w, &APIError{StatusCode: http.StatusConflict, Code: ErrorCredentialBusy,
			Message: "finish or cancel the active login or Remote pairing before logging out", ExitCode: exitcode.UsageConfigError})
		return
	}
	defer d.credentialMu.Unlock()
	_, srv, e := remoteSavedServer(r.PathValue("server"))
	if e != nil {
		writeError(w, e)
		return
	}
	res, err := credential.Logout(r.Context(), credential.KeyDir(), srv)
	d.watch.check()
	if err != nil {
		writeError(w, &APIError{StatusCode: http.StatusInternalServerError, Code: ErrorConfig,
			Message: "the local device credential could not be removed", ExitCode: exitcode.UsageConfigError})
		return
	}
	out := CredentialLogoutResult{Server: srv.Name, Removed: res.Removed, Revoked: res.Revoked, ServerClear: res.ServerClear}
	switch {
	case res.Attempted && !res.ServerClear:
		out.Warning = "The server could not confirm revocation. The local credential was removed; revoke this device in the server console when it is reachable."
	case res.Unreadable:
		out.Warning = "The saved credential could not revoke a server key. The local credential was removed; check the device in the server console."
	}
	respond(w, http.StatusOK, out)
}
