package daemon

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
)

// connections.go is what the daemon resolves for itself (plan §3.7, §3.11):
// the stored credential behind `POST /tunnels`, the user's saved servers and
// connections, and opening one of those by name.
//
// Without `dir` only the user config is read (`~/.qalum/config`, CD-018).
// With `dir` the local config found from it (CD-090) is laid over it, by the
// code the CLI uses (local_api.go); the daemon never uses a working
// directory of its own.

// Error codes for what the daemon resolves itself.
const (
	// ErrorServerNotFound: a stored credential for a server the user's own
	// config does not have.
	ErrorServerNotFound = "server_not_found"
	// ErrorConnectionNotFound: no saved connection of that name.
	ErrorConnectionNotFound = "connection_not_found"
	// ErrorNotLoggedIn: a device key is stored for the server and was never
	// approved -- the login was not finished.
	ErrorNotLoggedIn = "not_logged_in"
	// ErrorNoCredential: nothing is stored for the server.
	ErrorNoCredential = "no_credential"
	// ErrorConfig: the user's config could not be read.
	ErrorConfig = "config_unreadable"
	// ErrorLocalPortNotListening: nothing accepts connections where a
	// connection forwards (CD-036 exit 6).
	ErrorLocalPortNotListening = "local_port_not_listening"
	// ErrorAutoPort: an automatic port needs a local config's root to look in.
	ErrorAutoPort = "auto_port_needs_local_config"
)

// ServerInfo is one server of the user config (`GET /servers`).
type ServerInfo struct {
	Name string `json:"name"`
	Host string `json:"host"`
	// Source, with `dir`, is where the server comes from (CD-091):
	// config.SourceUser, or the local config file's path.
	Source string `json:"source,omitempty"`
	// Current is the server `connect` uses when a connection names none.
	Current bool `json:"current,omitempty"`
	// DeviceKey is what this machine holds for it: DeviceKeyApproved,
	// DeviceKeyPending (a login not finished) or DeviceKeyNone. Never the key.
	DeviceKey string `json:"device_key"`
}

// Values of ServerInfo.DeviceKey.
const (
	DeviceKeyApproved = "approved"
	DeviceKeyPending  = "pending"
	DeviceKeyNone     = "none"
)

// Connection is one saved connection of the user config
// (`GET /connections`).
//
// A connection names no server: the server is chosen when it is opened.
type Connection struct {
	Name string `json:"name"`
	// Source, with `dir`, is where the connection comes from (CD-091):
	// config.SourceUser, or the local config file's path.
	Source string `json:"source,omitempty"`
	App    string `json:"app,omitempty"`
	// ServiceHost is empty for this machine's loopback.
	ServiceHost string `json:"service_host,omitempty"`
	// ServicePort is 0 for an automatic port (ServiceAuto, CD-094), which
	// ServiceDir and ServicePortRange narrow (CD-096).
	ServicePort      int    `json:"service_port"`
	ServiceAuto      bool   `json:"service_auto,omitempty"`
	ServiceDir       string `json:"service_dir,omitempty"`
	ServicePortRange string `json:"service_port_range,omitempty"`
	ServiceProtocol  string `json:"service_protocol,omitempty"`
	ServiceSNI       string `json:"service_sni,omitempty"`
	ServiceTLSVerify bool   `json:"service_tls_verify,omitempty"`
	AcceptRandom     bool   `json:"accept_random,omitempty"`
	Detach           bool   `json:"detach,omitempty"`
	Inspect          bool   `json:"inspect,omitempty"`
	// InspectMaxEntries and InspectMaxMB bound what is recorded (CD-102); 0
	// is the default of 100 requests and 32 MB.
	InspectMaxEntries int `json:"inspect_max_entries,omitempty"`
	InspectMaxMB      int `json:"inspect_max_mb,omitempty"`
	// Restart is what the daemon does with it when it starts (CD-121):
	// "no" (or empty), "always" or "unless-stopped".
	Restart string `json:"restart,omitempty"`
}

// ConnectRequest is the optional body of `POST /connections/{name}/connect`.
type ConnectRequest struct {
	// Detach keeps the tunnel after the request ends. It defaults to true:
	// a client opening a connection by name is not a terminal holding it.
	Detach *bool `json:"detach,omitempty"`
	// Server is the saved server to open it on, as `connect --server` does.
	// Empty is the current server (with `dir`, the merged one, CD-091).
	Server string `json:"server,omitempty"`
	// PID is the automatic-port candidate the client chose after
	// ErrorAutoPortAmbiguous (CD-095); it must still be a candidate.
	PID int `json:"pid,omitempty"`
	// NoCheck opens even while a fixed service port is closed, as `connect
	// --no-check` (ChecksServicePort).
	NoCheck bool `json:"no_check,omitempty"`
	// Overrides change this run only, as `connect <name> --app …` does.
	Overrides *ConnectionOverrides `json:"overrides,omitempty"`
}

// ConnectionOverrides is what `connect <name> --app … --service-port …`
// changes for one run (config.Overrides). An absent field changes nothing.
type ConnectionOverrides struct {
	App              *string `json:"app,omitempty"`
	ServiceHost      *string `json:"service_host,omitempty"`
	ServicePort      *int    `json:"service_port,omitempty"`
	ServiceProtocol  *string `json:"service_protocol,omitempty"`
	ServiceSNI       *string `json:"service_sni,omitempty"`
	ServiceTLSVerify *bool   `json:"service_tls_verify,omitempty"`
	RandomFallback   *string `json:"random_fallback,omitempty"`
	// Inspect true records this run (CD-100); false changes nothing.
	Inspect bool `json:"inspect,omitempty"`
}

// config is o as config.Overrides.
func (o *ConnectionOverrides) config() config.Overrides {
	if o == nil {
		return config.Overrides{}
	}
	return config.Overrides{App: o.App, ServiceHost: o.ServiceHost, ServicePort: o.ServicePort,
		ServiceProtocol: o.ServiceProtocol, ServiceSNI: o.ServiceSNI, ServiceTLSVerify: o.ServiceTLSVerify,
		RandomFallback: o.RandomFallback, Inspect: o.Inspect}
}

// OverridesOf is o as the API sends it.
func OverridesOf(o config.Overrides) *ConnectionOverrides {
	out := &ConnectionOverrides{App: o.App, ServiceHost: o.ServiceHost, ServicePort: o.ServicePort,
		ServiceProtocol: o.ServiceProtocol, ServiceSNI: o.ServiceSNI, ServiceTLSVerify: o.ServiceTLSVerify,
		RandomFallback: o.RandomFallback, Inspect: o.Inspect}
	if *out == (ConnectionOverrides{}) {
		return nil
	}
	return out
}

// AutoCandidate is one server an automatic port found listening under the
// root (CD-095), as ErrorAutoPortAmbiguous lists it.
type AutoCandidate struct {
	Port    int    `json:"port"`
	Host    string `json:"host,omitempty"`
	PID     int    `json:"pid"`
	Process string `json:"process,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
}

// ChecksServicePort reports whether opening a connection first refuses a
// service port nothing listens on. A connection of a local config is checked
// unless noCheck (`connect --no-check`) says not to. One of the user config
// is never checked: it is opened from anywhere, often before its service
// starts, and its tunnel answers once the service does.
func ChecksServicePort(fromLocal, noCheck bool) bool {
	return fromLocal && !noCheck
}

func configError(err error) *APIError {
	return &APIError{StatusCode: http.StatusInternalServerError,
		Message: "the qalum config could not be read: " + err.Error(),
		Code:    ErrorConfig, ExitCode: exitcode.UsageConfigError}
}

// resolveCredential turns spec.Credential into what the tunnel presents.
func (d *Daemon) resolveCredential(spec *TunnelSpec) *APIError {
	c := spec.Credential
	kind := CredentialStored
	if c != nil && c.Kind != "" {
		kind = c.Kind
	}
	spec.ServerHost, spec.Token, spec.DeviceKeyID, spec.KeyDir = "", "", "", ""
	switch kind {
	case CredentialToken:
		if c.Token == "" || c.ServerHost == "" {
			return badRequest("a token credential needs both token and server_host")
		}
		spec.Token, spec.ServerHost = c.Token, c.ServerHost
		return nil
	case CredentialStored:
		return d.resolveStored(spec)
	}
	return badRequest(fmt.Sprintf("credential kind %q is neither %q nor %q", kind, CredentialStored, CredentialToken))
}

// resolveStored finds spec.Server in the user config and the approved
// device key this machine holds for it.
func (d *Daemon) resolveStored(spec *TunnelSpec) *APIError {
	state, err := config.Load()
	if err != nil {
		return configError(err)
	}
	srv, ok := state.Servers[spec.Server]
	if !ok {
		names := make([]string, 0, len(state.Servers))
		for n := range state.Servers {
			names = append(names, n)
		}
		sort.Strings(names)
		known := "none"
		if len(names) > 0 {
			known = strings.Join(names, ", ")
		}
		// CD-092: a server reaches the user config when its login
		// succeeds, and that is where a stored credential comes from.
		return &APIError{StatusCode: http.StatusNotFound,
			Message: fmt.Sprintf("no server named %q in your qalum config (servers: %s); run qalum login %s first",
				spec.Server, known, spec.Server),
			Code: ErrorServerNotFound, ExitCode: exitcode.UsageConfigError}
	}
	keyDir := credential.KeyDir()
	keyID, err := credential.StoredKey(keyDir, spec.Server)
	switch {
	case errors.Is(err, credential.ErrUnapprovedKey):
		return &APIError{StatusCode: http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("the login to %q was not finished: its device key was never approved; run qalum login %s",
				spec.Server, spec.Server),
			Code: ErrorNotLoggedIn, ExitCode: exitcode.AuthFailed}
	case err != nil:
		return &APIError{StatusCode: http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("no credential is stored for %q; run qalum login %s, or send an API key as a token credential",
				spec.Server, spec.Server),
			Code: ErrorNoCredential, ExitCode: exitcode.AuthFailed}
	}
	spec.ServerHost, spec.DeviceKeyID, spec.KeyDir = srv.Host, keyID, keyDir
	return nil
}

// handleServers is `config server list` run where `dir` says, or without it
// the user config's servers.
func (d *Daemon) handleServers(w http.ResponseWriter, r *http.Request) {
	eff, at, e := listView(r)
	if e != nil {
		writeError(w, e)
		return
	}
	out := make([]ServerInfo, 0, len(eff.Servers))
	for name := range eff.Servers {
		out = append(out, at.server(eff, name))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	respond(w, http.StatusOK, out)
}

// serverInfo is one saved server of state, with what this machine holds for
// it.
func serverInfo(state *config.State, name string) ServerInfo {
	s := state.Servers[name]
	info := ServerInfo{Name: name, Host: s.Host, Current: name == state.CurrentServer, DeviceKey: DeviceKeyApproved}
	switch _, err := credential.StoredKey(credential.KeyDir(), name); {
	case errors.Is(err, credential.ErrUnapprovedKey):
		info.DeviceKey = DeviceKeyPending
	case err != nil:
		info.DeviceKey = DeviceKeyNone
	}
	return info
}

// handleConnections is `config connection list` run where `dir` says, or
// without it the user config's connections.
func (d *Daemon) handleConnections(w http.ResponseWriter, r *http.Request) {
	eff, at, e := listView(r)
	if e != nil {
		writeError(w, e)
		return
	}
	out := make([]Connection, 0, len(eff.Connections))
	for name := range eff.Connections {
		out = append(out, at.connection(eff, name))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	respond(w, http.StatusOK, out)
}

func connectionOf(name string, c config.ConnectionEntry) Connection {
	return Connection{
		Name: name, App: c.App,
		ServiceHost: c.ServiceHost, ServicePort: c.ServicePort,
		ServiceAuto: c.ServiceAuto, ServiceDir: c.ServiceDir, ServicePortRange: c.ServicePortRange,
		ServiceProtocol: c.ServiceProtocol, ServiceSNI: c.ServiceSNI, ServiceTLSVerify: c.ServiceTLSVerify,
		AcceptRandom: c.RandomFallback == "accept",
		Detach:       c.Detach, Inspect: c.Inspect,
		InspectMaxEntries: c.InspectMaxEntries, InspectMaxMB: c.InspectMaxMB,
		Restart: c.Restart,
	}
}

// connectionSpec is the tunnel a saved connection describes, opened on
// server with the stored credential: what `connect <name> --server` hands
// over for it.
func connectionSpec(name string, c config.ConnectionEntry, state *config.State, server string, detach bool) TunnelSpec {
	conn := connectionOf(name, c)
	return TunnelSpec{
		Name: name, Server: server,
		App: c.App, AcceptRandom: conn.AcceptRandom,
		ServiceHost: c.ServiceHost, ServicePort: c.ServicePort,
		ServiceProtocol: c.ServiceProtocol, ServiceSNI: c.ServiceSNI, ServiceTLSVerify: c.ServiceTLSVerify,
		Detach: detach || c.Detach,
		Inspect: &InspectSpec{
			Enabled:    c.Inspect,
			MaxEntries: c.InspectMaxEntries,
			MaxBytes:   int64(c.InspectMaxMB) << 20,
		},
	}
}

// checkListening refuses a connection whose upstream port is demonstrably
// closed: a tunnel to nothing answers 502 to every request, and exiting 0 for
// it tells a script the service is reachable when it is not. A host that
// cannot be resolved or reached in time passes -- the check is for "you
// forgot to start it", not for a LAN host that is briefly away.
func checkListening(spec TunnelSpec) *APIError {
	if spec.ServicePort == 0 {
		return nil
	}
	host := spec.ServiceHost
	if host == "" {
		host = upstream.DefaultHost
	}
	addr := net.JoinHostPort(host, strconv.Itoa(spec.ServicePort))
	// Only a refusal is "closed"; a name that does not resolve opens, and
	// the reachability event that follows says so.
	if state, _ := probePort(addr, 1500*time.Millisecond); state != upstream.PortClosed {
		return nil
	}
	return &APIError{StatusCode: http.StatusUnprocessableEntity,
		Message: "nothing is listening on " + addr + "; start the local service first",
		Code:    ErrorLocalPortNotListening, ExitCode: exitcode.LocalPortNotListen}
}

// probePort is upstream.ProbePort, replaceable so a unit test can describe a
// closed or open port without dialling one.
var probePort = func(addr string, timeout time.Duration) (upstream.PortState, error) {
	return upstream.ProbePort(addr, timeout)
}
