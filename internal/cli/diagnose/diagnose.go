// Package diagnose holds the checks `qalum doctor` makes, for the CLI and
// the daemon API's `GET /diagnostics` alike (D2): one implementation, so the
// desktop app and the terminal report the same thing about the same machine.
//
// A check is worded through the caller's Translate: the CLI's in the user's
// language, the daemon's in English (its own sentences are English, as its
// error messages are). A directory's connections, automatic ports included,
// are checked by ConnectionsAt from the CLI's working directory or the
// daemon's `dir` alike (auto.go). What only the CLI can check --
// QALUM_TOKEN in its own environment, whether a daemon answers -- stays in
// the CLI.
package diagnose

import (
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
)

// Result is one check, as `doctor --json` prints it.
type Result struct {
	Check   string `json:"check"`
	Status  string `json:"status"` // ok|warn|fail
	Message string `json:"message,omitempty"`
}

// Statuses of a Result.
const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
)

// Translate words a catalogue message: key, then name/value pairs.
type Translate func(key string, pairs ...any) string

// In is Translate in one language of the catalogue.
func In(lang string) Translate {
	return func(key string, pairs ...any) string {
		data := map[string]any{}
		for i := 0; i+1 < len(pairs); i += 2 {
			if name, ok := pairs[i].(string); ok {
				data[name] = pairs[i+1]
			}
		}
		return i18n.Localize(lang, key, data)
	}
}

// ConfigHome checks the config home exists (CD-040).
func ConfigHome(tr Translate) Result {
	home, err := config.Home()
	switch {
	case err != nil:
		return Result{"config_home", Fail, err.Error()}
	case statErr(home) != nil:
		return Result{"config_home", Warn, tr("doctor.configHome.missing", "Path", home)}
	}
	return Result{"config_home", OK, home}
}

func statErr(path string) error {
	_, err := os.Stat(path)
	return err
}

// StateFile reports reading the user config (CD-040): loadErr is what
// config.Load returned.
func StateFile(tr Translate, state *config.State, loadErr error) Result {
	if loadErr != nil {
		return Result{"state_file", Fail, loadErr.Error()}
	}
	return Result{"state_file", OK, tr("doctor.state.counts", "Servers", len(state.Servers), "Connections", len(state.Connections))}
}

// Servers probes each server of state (CD-040), in name order. CD-041: no
// tunnel, only a lightweight request for the login methods.
func Servers(tr Translate, state *config.State) []Result {
	client := &http.Client{Timeout: 5 * time.Second}
	out := []Result{}
	for _, name := range sortedNames(state.Servers) {
		out = append(out, server(tr, client, name, state.Servers[name].Host))
	}
	return out
}

func server(tr Translate, client *http.Client, name, address string) Result {
	checkName := fmt.Sprintf("server:%s", name)
	// The configured scheme is the one to probe. It used to be parsed and
	// then discarded, with https hardcoded below, so every server registered
	// over http failed a check that should have passed -- and the message
	// blamed the server for "giving an HTTP response to an HTTPS client".
	var scheme, host string
	if i := strings.Index(address, "://"); i >= 0 {
		scheme = address[:i]
		host = address[i+3:]
	} else {
		scheme = "https" // a bare host is a public deployment: TLS
		host = address
	}
	methodsURL := fmt.Sprintf("%s://%s/v1/auth/device/methods", scheme, host)
	resp, err := client.Get(methodsURL)
	if err != nil {
		return Result{checkName, Fail, err.Error()}
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		return Result{checkName, OK, tr("doctor.server.reachable")}
	}
	return Result{checkName, Warn, tr("doctor.server.status", "Code", resp.StatusCode)}
}

// DeviceKeyDescription names a device key for whoami and doctor: what it is,
// and enough of which one to match against the console.
func DeviceKeyDescription(tr Translate, keyID string, account *devicekey.Account) string {
	if keyID == "" {
		return tr("cred.deviceKey.pending")
	}
	if len(keyID) > 12 {
		keyID = keyID[:12]
	}
	if account != nil {
		return tr("cred.deviceKey.thisFor", "Id", keyID, "Account", account.String())
	}
	return tr("cred.deviceKey.this", "Id", keyID)
}

// DeviceKeys reports the device key stored for each server of state, in name
// order: the `secret:<server>` checks less QALUM_TOKEN, which only the
// command whose environment holds it can see.
func DeviceKeys(tr Translate, state *config.State, keyDir string) []Result {
	out := []Result{}
	for _, info := range credential.List(state, keyDir) {
		check := "secret:" + info.Server
		switch info.State {
		case credential.StateApproved:
			out = append(out, Result{check, OK, tr("doctor.secret.from", "Source", DeviceKeyDescription(tr, info.KeyID, nil))})
		case credential.StatePending:
			out = append(out, Result{check, Warn, credential.PendingProblem})
		case credential.StateInvalid:
			out = append(out, Result{check, Warn, info.Problem})
		default:
			out = append(out, Result{check, Warn, tr("doctor.secret.none")})
		}
	}
	return out
}

// Connection checks one saved connection on a fixed port (CD-040, CD-042):
// whether an https upstream is verified, whether anything listens, and
// whether it speaks the protocol configured.
func Connection(tr Translate, name string, conn config.ConnectionEntry) []Result {
	checkName := fmt.Sprintf("connection:%s", name)
	out := []Result{}
	if conn.ServiceProtocol == "https" && !conn.ServiceTLSVerify {
		out = append(out, Result{checkName, Warn, tr("doctor.conn.httpsNoVerify")})
	}
	if conn.ServicePort == 0 {
		return append(out, Result{checkName, Fail, tr("doctor.conn.noPort")})
	}
	// §8 puts "local port listening" in scope, and this check only asserted
	// the port number was non-zero -- so a connection pointing at a dead port
	// passed, connect then established a tunnel anyway, and every request
	// through it 502'd.
	out = append(out, PortCheck(tr, checkName, conn))
	if r, ok := ProtocolCheck(tr, checkName, conn); ok {
		out = append(out, r)
	}
	return out
}

// Connections is Connection for every connection of state, in name order. A
// connection with an automatic port is looked for under a local config's
// root, which a listing of the user config alone does not have; it is
// skipped here, and ConnectionsAt looks for it.
func Connections(tr Translate, state *config.State) []Result {
	out := []Result{}
	for _, name := range sortedNames(state.Connections) {
		conn := state.Connections[name]
		if conn.ServiceAuto {
			continue
		}
		out = append(out, Connection(tr, name, conn)...)
	}
	return out
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
