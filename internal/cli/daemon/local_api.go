package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// local_api.go is the daemon API's directories (API 1.2, CD-090 … CD-093): a
// client names a directory with `dir`, and the daemon reads and writes as the
// CLI does when run there -- through the same config package: the local
// config found by walking up from it (config.FindLocal), laid over the user
// config (config.LoadEffectiveAt, CD-091, CD-092), and written where `config`
// commands write (config.OpenTarget, CD-093). The daemon never uses a working
// directory of its own and never guesses one: without `dir`, every endpoint
// reads and writes the user config only, as in 1.1.

// Error codes for directories.
const (
	// ErrorLocalConfigNotFound: `scope=local`, or GET /local-config, where
	// no local config is found from `dir` up.
	ErrorLocalConfigNotFound = "local_config_not_found"
	// ErrorLocalConfigExists: POST /local-config where there is one already.
	ErrorLocalConfigExists = "local_config_exists"
	// ErrorAutoPortAmbiguous: an automatic port found more than one server
	// (CD-095); Candidates lists them.
	ErrorAutoPortAmbiguous = "auto_port_ambiguous"
)

// LocalConfigInfo answers GET and POST /local-config.
type LocalConfigInfo struct {
	// Root is the directory holding `.qalum`, and File the local config.
	Root string `json:"root"`
	File string `json:"file"`
}

// LocalConfigInitRequest is the body of POST /local-config: `config init`
// run in Dir.
type LocalConfigInitRequest struct {
	Dir string `json:"dir"`
	// Server, when given, is recorded in the file and made its current
	// server; one named without a host is the user's saved server of that
	// name or address, copied whole as `config init --server` copies it.
	Server *ServerRequest `json:"server,omitempty"`
	// Connection, when given, is the connection the file starts with.
	Connection *ConnectionRequest `json:"connection,omitempty"`
}

// where is the directory and scope a request names.
type where struct {
	dir   string
	scope config.Scope
}

// readWhere reads `dir` and `scope`. dir must be absolute and name an
// existing directory, and is cleaned; scope=local needs a dir.
func readWhere(r *http.Request) (where, *APIError) {
	q := r.URL.Query()
	var at where
	if raw := q.Get("dir"); raw != "" {
		dir, e := checkDir(raw)
		if e != nil {
			return at, e
		}
		at.dir = dir
	}
	switch s := q.Get("scope"); s {
	case "":
	case ScopeGlobal:
		at.scope = config.ScopeGlobal
	case ScopeLocal:
		if at.dir == "" {
			return at, badRequest("scope=local needs dir: the directory whose local config is meant")
		}
		at.scope = config.ScopeLocal
	default:
		return at, badRequest(fmt.Sprintf("scope must be local or global, not %q", s))
	}
	return at, nil
}

// checkDir is a `dir` the daemon can use: absolute, cleaned, an existing
// directory. A relative one would be relative to the daemon's working
// directory, which is nobody's.
func checkDir(raw string) (string, *APIError) {
	if !filepath.IsAbs(raw) {
		return "", badRequest(fmt.Sprintf("dir must be an absolute path, not %q", raw))
	}
	dir := filepath.Clean(raw)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", badRequest(fmt.Sprintf("dir %q is not an existing directory", dir))
	}
	return dir, nil
}

// server and connection are a listed entry, with its source when the
// request named a directory (CD-091).
func (at where) server(eff *config.Effective, name string) ServerInfo {
	info := serverInfo(eff.State, name)
	if at.dir != "" {
		info.Source = eff.SourceOf(eff.ServerFromLocal(name))
	}
	return info
}

func (at where) connection(eff *config.Effective, name string) Connection {
	c := connectionOf(name, eff.Connections[name])
	if at.dir != "" {
		c.Source = eff.SourceOf(eff.ConnectionFromLocal(name))
	}
	return c
}

// listView is what a read shows: `config … list` run in dir, with --global
// or --local as scope says (config.LoadForList).
func listView(r *http.Request) (*config.Effective, where, *APIError) {
	at, e := readWhere(r)
	if e != nil {
		return nil, at, e
	}
	eff, err := config.LoadForList(at.dir, at.scope)
	if err != nil {
		return nil, at, localConfigError(err, at.dir)
	}
	return eff, at, nil
}

// openWrite is the config a write changes: what a `config` command run in
// dir writes, with --global or --local as scope says (config.OpenTarget).
func openWrite(r *http.Request) (*config.Target, where, *APIError) {
	at, e := readWhere(r)
	if e != nil {
		return nil, at, e
	}
	t, err := config.OpenTarget(at.dir, at.scope)
	var se *config.StoreError
	switch {
	case errors.As(err, &se):
		return nil, at, configError(se.Err)
	case err != nil:
		return nil, at, localConfigError(err, at.dir)
	}
	return t, at, nil
}

// localConfigError says why a directory's config cannot be used: none there
// (404), or one that is there and cannot be read or used (CD-090, CD-092).
func localConfigError(err error, dir string) *APIError {
	var lfe *config.LocalFileError
	var conflict *config.ServerConflictError
	switch {
	case errors.Is(err, config.ErrNoLocal):
		return &APIError{StatusCode: http.StatusNotFound,
			Message: fmt.Sprintf("no local config (.qalum/config) in %s or above it; POST /local-config creates one", dir),
			Code:    ErrorLocalConfigNotFound, ExitCode: exitcode.UsageConfigError}
	case errors.As(err, &lfe):
		return &APIError{StatusCode: http.StatusInternalServerError,
			Message: "the local config " + lfe.File + " cannot be read: " + lfe.Err.Error(),
			Code:    ErrorConfig, ExitCode: exitcode.UsageConfigError}
	case errors.As(err, &conflict):
		return &APIError{StatusCode: http.StatusInternalServerError, Message: conflictMessage(conflict),
			Code: ErrorConfig, ExitCode: exitcode.UsageConfigError}
	}
	return configError(err)
}

func conflictMessage(c *config.ServerConflictError) string {
	return fmt.Sprintf("%s names server %q at %s, but your saved %q is at %s (CD-092); "+
		"rename one of them", c.File, c.Name, c.LocalConfigHost, c.Name, c.UserHost)
}

// written tells /events subscribers what a write changed: the user config
// through the change watch, a local config -- which the watch does not read
// -- directly.
func (d *Daemon) written(t *config.Target, resource string) {
	if t == nil || t.Local == nil {
		d.watch.check()
		return
	}
	d.events.publish(Event{Type: EventTypeConfig, Action: EventChanged, Resource: resource})
}

// notInTarget is a write asked to change an entry the file it writes does
// not have. When the other file has it, the answer says where it is and how
// to reach it (as `config … modify|remove` does), not merely "no such".
func notInTarget(t *config.Target, kind, name string) *APIError {
	code, what := ErrorConnectionNotFound, "connection"
	if kind == "server" {
		code, what = ErrorServerNotFound, "server"
	}
	msg := fmt.Sprintf("no %s named %q in your qalum config", what, name)
	if t != nil && t.Local != nil {
		msg = fmt.Sprintf("no %s named %q in %s", what, name, t.Local.File)
		if t.InUserOnly(kind, name) {
			msg += "; it is in your user config: send scope=global to change it there"
		}
	}
	return &APIError{StatusCode: http.StatusNotFound, Message: msg, Code: code, ExitCode: exitcode.UsageConfigError}
}

// --- GET|POST /local-config ------------------------------------------------------

// handleFindLocalConfig is the local config a directory falls under (CD-090).
func (d *Daemon) handleFindLocalConfig(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("dir")
	if raw == "" {
		writeError(w, badRequest("dir is required: the absolute directory to look up from"))
		return
	}
	dir, e := checkDir(raw)
	if e != nil {
		writeError(w, e)
		return
	}
	file, root, err := config.FindLocal(dir)
	if err == nil && file == "" {
		err = config.ErrNoLocal
	}
	if err == nil {
		// One that is there and cannot be parsed is an error now, not when
		// it is first used.
		_, err = config.OpenLocalAt(dir)
	}
	if err != nil {
		writeError(w, localConfigError(err, dir))
		return
	}
	respond(w, http.StatusOK, LocalConfigInfo{Root: root, File: file})
}

// handleInitLocalConfig is `qalum config init` run in the body's dir
// (CD-093): dir becomes the root, the file is created with O_EXCL and never
// overwritten, and it is written readable by others -- it holds names and
// addresses, never a credential (CD-019).
func (d *Daemon) handleInitLocalConfig(w http.ResponseWriter, r *http.Request) {
	var req LocalConfigInitRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if req.Dir == "" {
		writeError(w, badRequest(`the body must name the directory: {"dir": "..."}`))
		return
	}
	dir, e := checkDir(req.Dir)
	if e != nil {
		writeError(w, e)
		return
	}
	user, err := config.Load()
	if err != nil {
		writeError(w, configError(err))
		return
	}
	var in config.LocalInit
	if req.Server != nil {
		srv, e := initServer(user, *req.Server)
		if e != nil {
			writeError(w, e)
			return
		}
		in.Server = &srv
	}
	if req.Connection != nil {
		if err := config.ValidateConnectionName(req.Connection.Name); err != nil {
			writeError(w, badRequest("a connection needs a name"))
			return
		}
		c := req.Connection.entry(req.Connection.Name)
		// The rules of POST /connections with scope=local: what `connect`
		// would refuse is refused now (CD-094, CD-096, CD-121).
		if err := config.CheckConnection(c, dir); err != nil {
			writeError(w, writeConfigError(err, "connection", c.Name))
			return
		}
		in.Connection = &c
	}
	path, err := config.InitLocal(dir, in)
	switch {
	case errors.Is(err, config.ErrLocalExists):
		writeError(w, &APIError{StatusCode: http.StatusConflict,
			Message: path + " already exists; a local config is never overwritten",
			Code:    ErrorLocalConfigExists, ExitCode: exitcode.UsageConfigError})
		return
	case errors.Is(err, config.ErrLocalIsUserConfig):
		writeError(w, badRequest(fmt.Sprintf("%s is where your user config lives; a local config cannot be created there", dir)))
		return
	case err != nil:
		writeError(w, &APIError{StatusCode: http.StatusInternalServerError,
			Message: "the local config could not be written: " + err.Error(),
			Code:    ErrorConfigWrite, ExitCode: exitcode.UsageConfigError})
		return
	}
	d.events.publish(Event{Type: EventTypeConfig, Action: EventChanged, Resource: ResourceServers})
	d.events.publish(Event{Type: EventTypeConfig, Action: EventChanged, Resource: ResourceConnections})
	respond(w, http.StatusCreated, LocalConfigInfo{Root: dir, File: path})
}

// initServer is the server a new local config records. Named alone, it is
// the user's saved server of that name or address, copied whole. With a host
// it is written as given, normalized -- unless the user has the name at
// another address, which every command there would refuse (CD-092).
func initServer(user *config.State, req ServerRequest) (config.ServerEntry, *APIError) {
	if req.Host == "" {
		e, ok := user.FindServer(req.Name)
		if !ok {
			return e, writeConfigError(config.ErrNotFound, "server", req.Name)
		}
		return e, nil
	}
	if err := config.ValidateServerName(req.Name); err != nil {
		return config.ServerEntry{}, writeConfigError(err, "server", req.Name)
	}
	host, err := config.NormalizeServerURL(req.Host)
	if err != nil {
		return config.ServerEntry{}, writeConfigError(err, "server", req.Name)
	}
	if us, ok := user.Servers[req.Name]; ok && us.Host != host {
		return config.ServerEntry{}, &APIError{StatusCode: http.StatusConflict,
			Message: fmt.Sprintf("your saved server %q is at %s, not %s (CD-092); name this one differently", req.Name, us.Host, host),
			Code:    ErrorServerExists, ExitCode: exitcode.UsageConfigError}
	}
	return config.ServerEntry{Name: req.Name, Host: host}, nil
}
