package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/diagnose"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/upstream"
)

// config_api.go writes the config for an API client (D2): the servers, which
// one is current, and the saved connections -- what `qalum config
// server|connection add|modify|remove|use` writes, through the same
// config.State methods and checks.
//
// Which file is written is CD-093's rule, decided by config.OpenTarget from
// the request's `dir` and `scope` (local_api.go): without `dir` the user
// config, as `--global`; with it, the local config found from it when there is
// one. A change to the user config is made with config.Update, so the CLI and
// the daemon writing at once lose nothing (D3); a local config is written
// back after the same CD-091/CD-092 check the CLI makes.

// Error codes for writing the config.
const (
	// ErrorServerExists: POST /servers with a name already saved.
	ErrorServerExists = "server_exists"
	// ErrorServerHostTaken: an address another saved server already has.
	ErrorServerHostTaken = "server_host_taken"
	// ErrorConnectionExists: POST /connections with a name already saved.
	ErrorConnectionExists = "connection_exists"
	// ErrorConfigWrite: the config could not be written.
	ErrorConfigWrite = "config_unwritable"
)

// ServerRequest is the body of `POST /servers` (name and host) and `PATCH
// /servers/{name}` (host).
type ServerRequest struct {
	Name string `json:"name,omitempty"`
	Host string `json:"host"`
}

// CurrentServerRequest is the body of `PUT /current-server`.
type CurrentServerRequest struct {
	// Server is a saved server, by name or address.
	Server string `json:"server"`
}

// ConnectionRequest is the body of `POST /connections` and `PUT
// /connections/{name}`: a saved connection as `config connection add` takes
// it. An empty field takes the default that command's flag has.
type ConnectionRequest struct {
	Name string `json:"name"`
	App  string `json:"app,omitempty"`
	// ServiceHost defaults to 127.0.0.1.
	ServiceHost string `json:"service_host,omitempty"`
	// ServicePort is 1-65535, or 0 with ServiceAuto.
	ServicePort int `json:"service_port"`
	// ServiceAuto is an automatic port (CD-094): only in a local config.
	// ServiceDir and ServicePortRange narrow it (CD-096).
	ServiceAuto      bool   `json:"service_auto,omitempty"`
	ServiceDir       string `json:"service_dir,omitempty"`
	ServicePortRange string `json:"service_port_range,omitempty"`
	// ServiceProtocol is http (the default) or https.
	ServiceProtocol string `json:"service_protocol,omitempty"`
	// ServiceSNI defaults to localhost.
	ServiceSNI        string `json:"service_sni,omitempty"`
	ServiceTLSVerify  bool   `json:"service_tls_verify,omitempty"`
	Detach            bool   `json:"detach,omitempty"`
	Inspect           bool   `json:"inspect,omitempty"`
	InspectMaxEntries int    `json:"inspect_max_entries,omitempty"`
	InspectMaxMB      int    `json:"inspect_max_mb,omitempty"`
	// Restart is no (or empty), always or unless-stopped (CD-121).
	Restart string `json:"restart,omitempty"`
}

// entry is the saved connection the request describes, with the defaults
// `config connection add` gives what its flags were not given.
func (r ConnectionRequest) entry(name string) config.ConnectionEntry {
	e := config.ConnectionEntry{
		Name: name, App: r.App,
		ServiceHost: r.ServiceHost, ServicePort: r.ServicePort,
		ServiceAuto: r.ServiceAuto, ServiceDir: r.ServiceDir, ServicePortRange: r.ServicePortRange,
		ServiceProtocol: r.ServiceProtocol, ServiceSNI: r.ServiceSNI, ServiceTLSVerify: r.ServiceTLSVerify,
		Detach: r.Detach, Inspect: r.Inspect,
		InspectMaxEntries: r.InspectMaxEntries, InspectMaxMB: r.InspectMaxMB,
		Restart: r.Restart,
	}
	if e.ServiceAuto {
		// An automatic port has no number of its own (CD-094).
		e.ServicePort = 0
	}
	if strings.TrimSpace(e.ServiceHost) == "" {
		e.ServiceHost = upstream.DefaultHost
	}
	if e.ServiceProtocol == "" {
		e.ServiceProtocol = config.DefaultServiceProtocol
	}
	if e.ServiceSNI == "" {
		e.ServiceSNI = config.DefaultServiceSNI
	}
	return e
}

// writeConfigError says why a config write was refused. kind is "server" or
// "connection", for the not-found and already-exists codes.
func writeConfigError(err error, kind, name string) *APIError {
	usage := func(status int, code, msg string) *APIError {
		return &APIError{StatusCode: status, Message: msg, Code: code, ExitCode: exitcode.UsageConfigError}
	}
	var se *config.StoreError
	var dup *config.DuplicateHostError
	var ce *config.ConnectionError
	var ae *config.AutoError
	var conflict *config.ServerConflictError
	switch {
	case errors.As(err, &se) && se.Op == "load":
		return configError(se.Err)
	case errors.As(err, &se):
		return &APIError{StatusCode: http.StatusInternalServerError,
			Message: "the qalum config could not be written: " + se.Err.Error(),
			Code:    ErrorConfigWrite, ExitCode: exitcode.UsageConfigError}
	case errors.As(err, &conflict):
		// A local config written so that every command there would refuse
		// it (CD-092): refused, and nothing written (CD-093).
		return usage(http.StatusConflict, ErrorServerExists, conflictMessage(conflict))
	case errors.Is(err, config.ErrNotFound) && kind == "server":
		return usage(http.StatusNotFound, ErrorServerNotFound, fmt.Sprintf("no server named %q in your qalum config", name))
	case errors.Is(err, config.ErrNotFound):
		return usage(http.StatusNotFound, ErrorConnectionNotFound, fmt.Sprintf("no connection named %q in your qalum config", name))
	case errors.Is(err, config.ErrAlreadyExists) && kind == "server":
		return usage(http.StatusConflict, ErrorServerExists, fmt.Sprintf("a server named %q is already saved", name))
	case errors.Is(err, config.ErrAlreadyExists):
		return usage(http.StatusConflict, ErrorConnectionExists, fmt.Sprintf("a connection named %q is already saved", name))
	case errors.As(err, &dup):
		return usage(http.StatusConflict, ErrorServerHostTaken, fmt.Sprintf("that address is already saved as server %q", dup.Existing))
	case errors.Is(err, config.ErrInvalidServerName):
		return badRequest(fmt.Sprintf("%q cannot be a server name", name))
	case errors.Is(err, config.ErrInvalidServerURL):
		return badRequest("host is not a server address: an http:// or https:// URL, or a host name")
	case errors.As(err, &ae):
		// The sentence `connect` and `config connection add` say it in.
		return badRequest(diagnose.AutoConfigMessage(diagnose.In("en"), err, config.ConnectionEntry{Name: name}))
	case errors.As(err, &ce):
		return badRequest(err.Error())
	}
	return &APIError{StatusCode: http.StatusInternalServerError, Message: err.Error(),
		Code: ErrorConfig, ExitCode: exitcode.UsageConfigError}
}

// updateIn makes change to t's file; nil is the user config.
func updateIn(t *config.Target, change func(*config.State) error) error {
	if t == nil {
		return config.Update(change)
	}
	return t.Update(change)
}

// rootOf is the root an automatic port of t's file is looked for under:
// empty for the user config (nil), where there is none.
func rootOf(t *config.Target) string {
	if t == nil {
		return ""
	}
	return t.Root()
}

// sourceOf is where an entry written to t is now, with `dir`.
func sourceOf(t *config.Target, at where) string {
	if at.dir == "" {
		return ""
	}
	if t.Local != nil {
		return t.Local.File
	}
	return config.SourceUser
}

// --- servers -------------------------------------------------------------------

func (d *Daemon) handleGetServer(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	eff, at, e := listView(r)
	if e != nil {
		writeError(w, e)
		return
	}
	if _, ok := eff.Servers[name]; !ok {
		writeError(w, writeConfigError(config.ErrNotFound, "server", name))
		return
	}
	respond(w, http.StatusOK, at.server(eff, name))
}

// handleAddServer is `config server add <name> --host <host>`.
func (d *Daemon) handleAddServer(w http.ResponseWriter, r *http.Request) {
	var req ServerRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if req.Name == "" || req.Host == "" {
		writeError(w, badRequest(`the body must name the server and its address: {"name": "...", "host": "..."}`))
		return
	}
	t, at, e := openWrite(r)
	if e != nil {
		writeError(w, e)
		return
	}
	if err := t.Update(func(s *config.State) error {
		return s.AddServer(config.ServerEntry{Name: req.Name, Host: req.Host})
	}); err != nil {
		writeError(w, writeConfigError(err, "server", req.Name))
		return
	}
	d.written(t, ResourceServers)
	info := serverInfo(t.State, req.Name)
	info.Source = sourceOf(t, at)
	respond(w, http.StatusCreated, info)
}

// handleModifyServer is `config server modify <name> --host <host>`.
func (d *Daemon) handleModifyServer(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req ServerRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if req.Host == "" {
		writeError(w, badRequest(`the body must give the new address: {"host": "..."}`))
		return
	}
	if req.Name != "" && req.Name != name {
		writeError(w, badRequest("a server cannot be renamed; remove it and add it under the new name"))
		return
	}
	t, at, e := openWrite(r)
	if e != nil {
		writeError(w, e)
		return
	}
	err := t.Update(func(s *config.State) error { return s.SetServerHost(name, req.Host) })
	switch {
	case errors.Is(err, config.ErrNotFound):
		writeError(w, notInTarget(t, "server", name))
		return
	case err != nil:
		writeError(w, writeConfigError(err, "server", name))
		return
	}
	d.written(t, ResourceServers)
	info := serverInfo(t.State, name)
	info.Source = sourceOf(t, at)
	respond(w, http.StatusOK, info)
}

// handleRemoveServer is `config server remove <name>`. As there, the device
// key stays: `logout` is what removes it.
func (d *Daemon) handleRemoveServer(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	t, _, e := openWrite(r)
	if e != nil {
		writeError(w, e)
		return
	}
	err := t.Update(func(s *config.State) error { return s.RemoveServer(name) })
	switch {
	case errors.Is(err, config.ErrNotFound):
		writeError(w, notInTarget(t, "server", name))
		return
	case err != nil:
		writeError(w, writeConfigError(err, "server", name))
		return
	}
	d.written(t, ResourceServers)
	w.WriteHeader(http.StatusNoContent)
}

// handleUseServer is `config server use <name>`. In a local config, a server
// only the user has is recorded in it whole first, as `config init --server`
// records it (config.Target.ServerRef).
func (d *Daemon) handleUseServer(w http.ResponseWriter, r *http.Request) {
	var req CurrentServerRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if req.Server == "" {
		writeError(w, badRequest(`the body must name a saved server: {"server": "..."}`))
		return
	}
	t, at, e := openWrite(r)
	if e != nil {
		writeError(w, e)
		return
	}
	name := req.Server
	if t.Local != nil {
		ref, err := t.ServerRef(name)
		var copyErr *config.ServerCopyError
		switch {
		case errors.As(err, &copyErr):
			writeError(w, writeConfigError(copyErr.Err, "server", copyErr.Server.Name))
			return
		case err != nil:
			writeError(w, writeConfigError(err, "server", req.Server))
			return
		}
		name = ref
	}
	err := t.Update(func(s *config.State) error {
		if e, ok := s.FindServer(name); ok {
			name = e.Name
		}
		return s.UseServer(name)
	})
	if err != nil {
		writeError(w, writeConfigError(err, "server", req.Server))
		return
	}
	d.written(t, ResourceServers)
	info := serverInfo(t.State, name)
	info.Source = sourceOf(t, at)
	respond(w, http.StatusOK, info)
}

// --- connections -----------------------------------------------------------------

func (d *Daemon) handleGetConnection(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	eff, at, e := listView(r)
	if e != nil {
		writeError(w, e)
		return
	}
	if _, ok := eff.Connections[name]; !ok {
		writeError(w, writeConfigError(config.ErrNotFound, "connection", name))
		return
	}
	respond(w, http.StatusOK, at.connection(eff, name))
}

// handleAddConnection is `config connection add <name> ...`.
func (d *Daemon) handleAddConnection(w http.ResponseWriter, r *http.Request) {
	var req ConnectionRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, badRequest("a connection needs a name"))
		return
	}
	t, at, e := openWrite(r)
	if e != nil {
		writeError(w, e)
		return
	}
	c, err := addConnectionIn(t, req)
	if err != nil {
		writeError(w, writeConfigError(err, "connection", req.Name))
		return
	}
	d.written(t, ResourceConnections)
	out := connectionOf(req.Name, c)
	out.Source = sourceOf(t, at)
	respond(w, http.StatusCreated, out)
}

// addConnection saves req as a new connection of the user config. A server's
// Remote (RM-081) adds connections through it, and only to the user config.
func addConnection(req ConnectionRequest) (config.ConnectionEntry, error) {
	return addConnectionIn(nil, req)
}

// addConnectionIn saves req as a new connection of t's file (nil: the user
// config): checked as `config connection add` checks it
// (config.CheckConnection, with the root an automatic port needs), with the
// file's own randomFallback, and written under the config lock for the user
// config (config.Update).
func addConnectionIn(t *config.Target, req ConnectionRequest) (config.ConnectionEntry, error) {
	e := req.entry(req.Name)
	if err := config.CheckConnection(e, rootOf(t)); err != nil {
		return e, err
	}
	err := updateIn(t, func(s *config.State) error {
		// The file's randomFallback, as `config connection add` gives.
		e.RandomFallback = s.RandomFallback
		return s.AddConnection(e)
	})
	return e, err
}

// replaceConnection replaces every setting of the user config's connection
// name that ConnectionRequest covers, and keeps what it does not
// (randomFallback). check, when given, runs under the lock on the connection
// as saved, before anything changes: a Remote update refuses there a
// connection changed since the console read it (RM-081).
func replaceConnection(name string, req ConnectionRequest, check func(*config.State, config.ConnectionEntry) error) (config.ConnectionEntry, error) {
	return replaceConnectionIn(nil, name, req, check)
}

// replaceConnectionIn is replaceConnection in t's file (nil: the user config).
func replaceConnectionIn(t *config.Target, name string, req ConnectionRequest, check func(*config.State, config.ConnectionEntry) error) (config.ConnectionEntry, error) {
	e := req.entry(name)
	if err := config.CheckConnection(e, rootOf(t)); err != nil {
		return e, err
	}
	err := updateIn(t, func(s *config.State) error {
		old, ok := s.Connections[name]
		if !ok {
			return config.ErrNotFound
		}
		if check != nil {
			if err := check(s, old); err != nil {
				return err
			}
		}
		e.RandomFallback = old.RandomFallback
		s.Connections[name] = e
		return nil
	})
	return e, err
}

// removeConnection removes the user config's connection name, after check
// as replaceConnection runs it.
func removeConnection(name string, check func(*config.State, config.ConnectionEntry) error) error {
	return removeConnectionIn(nil, name, check)
}

// removeConnectionIn is removeConnection in t's file (nil: the user config).
func removeConnectionIn(t *config.Target, name string, check func(*config.State, config.ConnectionEntry) error) error {
	return updateIn(t, func(s *config.State) error {
		old, ok := s.Connections[name]
		if !ok {
			return config.ErrNotFound
		}
		if check != nil {
			if err := check(s, old); err != nil {
				return err
			}
		}
		return s.RemoveConnection(name)
	})
}

// handleReplaceConnection replaces every setting the API covers; what it does
// not (randomFallback) is kept. Renaming is POST /connections/{name}/rename.
func (d *Daemon) handleReplaceConnection(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req ConnectionRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if req.Name != "" && req.Name != name {
		writeError(w, badRequest("a connection is not renamed here; POST /connections/{name}/rename renames it"))
		return
	}
	t, at, e := openWrite(r)
	if e != nil {
		writeError(w, e)
		return
	}
	c, err := replaceConnectionIn(t, name, req, nil)
	switch {
	case errors.Is(err, config.ErrNotFound):
		writeError(w, notInTarget(t, "connection", name))
		return
	case err != nil:
		writeError(w, writeConfigError(err, "connection", name))
		return
	}
	d.written(t, ResourceConnections)
	out := connectionOf(name, c)
	out.Source = sourceOf(t, at)
	respond(w, http.StatusOK, out)
}

// handleRemoveConnection is `config connection remove <name>`. A tunnel
// running under the name stays; removing a connection never releases a
// hostname either (invariant 11).
func (d *Daemon) handleRemoveConnection(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	t, _, e := openWrite(r)
	if e != nil {
		writeError(w, e)
		return
	}
	err := removeConnectionIn(t, name, nil)
	switch {
	case errors.Is(err, config.ErrNotFound):
		writeError(w, notInTarget(t, "connection", name))
		return
	case err != nil:
		writeError(w, writeConfigError(err, "connection", name))
		return
	}
	d.written(t, ResourceConnections)
	w.WriteHeader(http.StatusNoContent)
}
