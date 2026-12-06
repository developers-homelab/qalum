package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/stack"
)

// stacks.go is the daemon's stacks (API 1.2, ST-010 … ST-031): a stack file
// (`qalum-compose.yaml`, read and checked by internal/cli/stack) recorded
// by name in `stacks.json`, and its connections opened in dependency order,
// each by the path `POST /connections/{name}/connect` takes (resolveEntry).
// The file is read again on every use, so a change to it takes effect.

// Error codes for stacks.
const (
	// ErrorStackNotFound: no stack of that name is recorded.
	ErrorStackNotFound = "stack_not_found"
	// ErrorStackExists: another file is recorded under the name (ST-010).
	ErrorStackExists = "stack_exists"
	// ErrorStackInvalid: the file is not a valid stack; the sentence says
	// what and where.
	ErrorStackInvalid = "stack_invalid"
	// ErrorStackFileNotFound: no stack file where the request says, or the
	// recorded one is gone.
	ErrorStackFileNotFound = "stack_file_not_found"
	// ErrorStackNameChanged: the file names the stack other than it is
	// recorded (ST-011).
	ErrorStackNameChanged = "stack_name_changed"
)

// StackClosed is StackConnection.State with no tunnel of the stack for it.
const StackClosed = "closed"

// StackRequest is the body of `POST /stacks`: the file, or a directory to
// walk up from to the nearest one (ST-002).
type StackRequest struct {
	File string `json:"file,omitempty"`
	Dir  string `json:"dir,omitempty"`
}

// StackInfo is a stack and the state of its connections.
type StackInfo struct {
	Name string `json:"name"`
	File string `json:"file"`
	Dir  string `json:"dir"`
	// CurrentServer is the file's currentServer.
	CurrentServer string `json:"current_server,omitempty"`
	// Error is why the file cannot be used now (ST-011).
	Error string `json:"error,omitempty"`
	// Connections are in dependency order (ST-004).
	Connections []StackConnection `json:"connections"`
	// Orphans are the stack's tunnels whose connection is not in the file
	// (ST-023); every tunnel of the stack while the file cannot be read.
	Orphans []TunnelInfo `json:"orphans,omitempty"`
}

// StackConnection is one connection of a stack file and its tunnel.
type StackConnection struct {
	Name string `json:"name"`
	// TunnelName is `<stack>-<name>` (ST-030).
	TunnelName       string      `json:"tunnel_name"`
	App              string      `json:"app,omitempty"`
	ServiceHost      string      `json:"service_host,omitempty"`
	ServicePort      int         `json:"service_port,omitempty"`
	ServiceAuto      bool        `json:"service_auto,omitempty"`
	ServiceDir       string      `json:"service_dir,omitempty"`
	ServicePortRange string      `json:"service_port_range,omitempty"`
	ServiceProtocol  string      `json:"service_protocol,omitempty"`
	Inspect          bool        `json:"inspect,omitempty"`
	DependsOn        []string    `json:"depends_on,omitempty"`
	Profiles         []string    `json:"profiles,omitempty"`
	State            string      `json:"state"`
	Tunnel           *TunnelInfo `json:"tunnel,omitempty"`
}

// StackUpRequest is the body of `POST /stacks/{stack}/up`.
type StackUpRequest struct {
	// Connections, when given, are the only ones opened, with what they
	// depend on (ST-005).
	Connections []string `json:"connections,omitempty"`
	Profiles    []string `json:"profiles,omitempty"`
	// Server is the server every connection opens on (ST-006).
	Server string `json:"server,omitempty"`
	// Detach defaults to true: the answer comes once all are connected.
	Detach *bool `json:"detach,omitempty"`
	// Pids chooses, by connection, the automatic-port candidate after
	// ErrorAutoPortAmbiguous.
	Pids map[string]int `json:"pids,omitempty"`
}

// StackDownRequest is the body of `POST /stacks/{stack}/down`.
type StackDownRequest struct {
	RemoveOrphans bool `json:"remove_orphans,omitempty"`
}

// StackMessage is one line of an attached up: Tunnel or Log about
// Connection, or End.
type StackMessage struct {
	Connection string      `json:"connection,omitempty"`
	Tunnel     *TunnelInfo `json:"tunnel,omitempty"`
	Log        *LogLine    `json:"log,omitempty"`
	End        *StackEnd   `json:"end,omitempty"`
}

// StackEnd is why the daemon ended an attached up; the tunnels it opened
// are closed.
type StackEnd struct {
	Shutdown   bool   `json:"shutdown,omitempty"`
	Connection string `json:"connection,omitempty"`
	Error      string `json:"error,omitempty"`
	ExitCode   int    `json:"exit_code,omitempty"`
}

// --- reading -------------------------------------------------------------------

// stackRegistry is the recorded stacks and where they are recorded.
func stackRegistry() ([]stack.Entry, string, *APIError) {
	path, err := stack.RegistryPath()
	if err != nil {
		return nil, "", configError(err)
	}
	entries, err := stack.LoadRegistry(path)
	if err != nil {
		return nil, path, &APIError{StatusCode: http.StatusInternalServerError,
			Message: "the stacks (" + path + ") cannot be read: " + err.Error(),
			Code:    ErrorConfig, ExitCode: exitcode.UsageConfigError}
	}
	return entries, path, nil
}

// findStack is the recorded stack name.
func findStack(name string) (stack.Entry, *APIError) {
	entries, _, e := stackRegistry()
	if e != nil {
		return stack.Entry{}, e
	}
	entry, ok := stack.Lookup(entries, name)
	if !ok {
		return entry, &APIError{StatusCode: http.StatusNotFound,
			Message: fmt.Sprintf("no stack named %q; POST /stacks adds one from its file", name),
			Code:    ErrorStackNotFound, ExitCode: exitcode.UsageConfigError}
	}
	return entry, nil
}

// readStack reads and checks a stack file.
func readStack(path string) (*stack.File, *APIError) {
	f, err := stack.Read(path)
	var se *stack.Error
	switch {
	case err == nil:
		return f, nil
	case errors.Is(err, os.ErrNotExist):
		return nil, &APIError{StatusCode: http.StatusNotFound,
			Message: "the stack file " + path + " is not there",
			Code:    ErrorStackFileNotFound, ExitCode: exitcode.UsageConfigError}
	case errors.As(err, &se):
		return nil, stackInvalid(se.Error())
	}
	return nil, stackInvalid("the stack file " + path + " cannot be read: " + err.Error())
}

func stackInvalid(msg string) *APIError {
	return &APIError{StatusCode: http.StatusBadRequest, Message: msg,
		Code: ErrorStackInvalid, ExitCode: exitcode.UsageConfigError}
}

// stackFileOf is the file a `POST /stacks` names: `file`, or the nearest
// one from `dir` up (ST-002).
func stackFileOf(req StackRequest) (string, *APIError) {
	switch {
	case req.File != "" && req.Dir != "":
		return "", badRequest("send file or dir, not both")
	case req.File != "":
		if !filepath.IsAbs(req.File) {
			return "", badRequest(fmt.Sprintf("file must be an absolute path, not %q", req.File))
		}
		path := filepath.Clean(req.File)
		info, err := os.Stat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return "", &APIError{StatusCode: http.StatusNotFound, Message: "there is no stack file " + path,
				Code: ErrorStackFileNotFound, ExitCode: exitcode.UsageConfigError}
		case err != nil:
			return "", stackInvalid("the stack file " + path + " cannot be read: " + err.Error())
		case info.IsDir():
			return "", badRequest(path + " is a directory; send it as dir")
		}
		return path, nil
	case req.Dir != "":
		dir, e := checkDir(req.Dir)
		if e != nil {
			return "", e
		}
		path, err := stack.Find(dir)
		switch {
		case errors.Is(err, stack.ErrNotFound):
			return "", &APIError{StatusCode: http.StatusNotFound,
				Message: fmt.Sprintf("no %s in %s or above it", stack.FileName, dir),
				Code:    ErrorStackFileNotFound, ExitCode: exitcode.UsageConfigError}
		case err != nil:
			return "", stackInvalid("looking for " + stack.FileName + " from " + dir + ": " + err.Error())
		}
		return path, nil
	}
	return "", badRequest("send file (a stack file) or dir (a directory to look up from)")
}

// stackConfig is the config a stack's connections open with: the user
// config, the local config of the stack's directory (CD-090) over it, and
// the stack file over both, its servers checked as a local config's are
// (ST-006, CD-092).
func stackConfig(f *stack.File) (*config.Effective, *APIError) {
	base, err := config.LoadEffectiveAt(f.Dir)
	if err != nil {
		return nil, localConfigError(err, f.Dir)
	}
	eff, err := base.With(config.Layer{File: f.Path, Root: f.Dir, Servers: f.Servers,
		CurrentServer: f.CurrentServer, RandomFallback: f.RandomFallback})
	var conflict *config.ServerConflictError
	if errors.As(err, &conflict) {
		return nil, stackInvalid(fmt.Sprintf("%s names server %q at %s, but the %q in effect there is %s (CD-092); "+
			"rename one of them", conflict.File, conflict.Name, conflict.LocalConfigHost, conflict.Name, conflict.UserHost))
	}
	if err != nil {
		return nil, configError(err)
	}
	return eff, nil
}

// stackTunnels are the tunnels of the stack name, by connection.
func (d *Daemon) stackTunnels(name string) map[string]*tunnel {
	out := map[string]*tunnel{}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, t := range d.tunnels {
		if t.spec.Stack == name {
			out[t.spec.StackConnection] = t
		}
	}
	return out
}

// stackInfo is the recorded stack e as its file says now (ST-011).
func (d *Daemon) stackInfo(e stack.Entry) StackInfo {
	f, ae := readStack(e.File)
	if ae != nil {
		return d.describeStack(e, nil, ae.Message)
	}
	msg := ""
	if f.Name != e.Name {
		msg = nameChanged(e, f).Message
	}
	return d.describeStack(e, f, msg)
}

// describeStack is e with f's connections (none when f is nil) and the
// state of the stack's tunnels.
func (d *Daemon) describeStack(e stack.Entry, f *stack.File, errMsg string) StackInfo {
	info := StackInfo{Name: e.Name, File: e.File, Dir: e.Dir, Error: errMsg, Connections: []StackConnection{}}
	running := d.stackTunnels(e.Name)
	if f != nil {
		info.CurrentServer = f.CurrentServer
		for _, c := range f.Order() {
			sc := stackConnectionOf(e.Name, c)
			if t, ok := running[c.Name]; ok {
				ti := t.info()
				sc.State, sc.Tunnel = string(ti.State), &ti
				delete(running, c.Name)
			}
			info.Connections = append(info.Connections, sc)
		}
	}
	for _, t := range running {
		info.Orphans = append(info.Orphans, t.info())
	}
	sort.Slice(info.Orphans, func(i, j int) bool { return info.Orphans[i].Name < info.Orphans[j].Name })
	return info
}

func stackConnectionOf(stackName string, c stack.Connection) StackConnection {
	e := c.Entry
	return StackConnection{
		Name: c.Name, TunnelName: stack.TunnelName(stackName, c.Name),
		App: e.App, ServiceHost: e.ServiceHost, ServicePort: e.ServicePort, ServiceAuto: e.ServiceAuto,
		ServiceDir: e.ServiceDir, ServicePortRange: e.ServicePortRange, ServiceProtocol: e.ServiceProtocol,
		Inspect: e.Inspect, DependsOn: c.DependsOn, Profiles: c.Profiles, State: StackClosed,
	}
}

func nameChanged(e stack.Entry, f *stack.File) *APIError {
	return &APIError{StatusCode: http.StatusConflict,
		Message: fmt.Sprintf("%s now names the stack %q, and it is recorded as %q; remove the stack (DELETE /stacks/%s) "+
			"and add the file again", e.File, f.Name, e.Name, e.Name),
		Code: ErrorStackNameChanged, ExitCode: exitcode.UsageConfigError}
}

func (d *Daemon) stacksChanged() {
	d.events.publish(Event{Type: EventTypeConfig, Action: EventChanged, Resource: ResourceStacks})
}

// --- GET|POST /stacks, GET|DELETE /stacks/{stack} ------------------------------

func (d *Daemon) handleListStacks(w http.ResponseWriter, _ *http.Request) {
	entries, _, e := stackRegistry()
	if e != nil {
		writeError(w, e)
		return
	}
	out := make([]StackInfo, 0, len(entries))
	for _, entry := range entries {
		out = append(out, d.stackInfo(entry))
	}
	respond(w, http.StatusOK, out)
}

// handleAddStack reads and checks a stack file and records it (ST-010);
// with dry_run it only answers what the file describes.
func (d *Daemon) handleAddStack(w http.ResponseWriter, r *http.Request) {
	dry, e := boolParam(r, "dry_run")
	if e != nil {
		writeError(w, e)
		return
	}
	var req StackRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	path, e := stackFileOf(req)
	if e != nil {
		writeError(w, e)
		return
	}
	f, e := readStack(path)
	if e != nil {
		writeError(w, e)
		return
	}
	if _, e := stackConfig(f); e != nil {
		writeError(w, e)
		return
	}
	entry := stack.Entry{Name: f.Name, File: f.Path, Dir: f.Dir}
	if dry {
		respond(w, http.StatusOK, d.describeStack(entry, f, ""))
		return
	}

	d.stacksMu.Lock()
	defer d.stacksMu.Unlock()
	entries, regPath, e := stackRegistry()
	if e != nil {
		writeError(w, e)
		return
	}
	out, got, added, err := stack.Add(entries, entry)
	var exists *stack.ExistsError
	if errors.As(err, &exists) {
		writeError(w, &APIError{StatusCode: http.StatusConflict,
			Message: fmt.Sprintf("the stack name %q is taken by %s; write a different name in %s", exists.Name, exists.File, f.Path),
			Code:    ErrorStackExists, ExitCode: exitcode.UsageConfigError})
		return
	}
	if !added {
		respond(w, http.StatusOK, d.stackInfo(got))
		return
	}
	if err := stack.SaveRegistry(regPath, out); err != nil {
		writeError(w, stacksUnwritable(regPath, err))
		return
	}
	d.stacksChanged()
	respond(w, http.StatusCreated, d.describeStack(entry, f, ""))
}

func stacksUnwritable(path string, err error) *APIError {
	return &APIError{StatusCode: http.StatusInternalServerError,
		Message: "the stacks (" + path + ") cannot be written: " + err.Error(),
		Code:    ErrorConfigWrite, ExitCode: exitcode.UsageConfigError}
}

func (d *Daemon) handleGetStack(w http.ResponseWriter, r *http.Request) {
	entry, e := findStack(r.PathValue("stack"))
	if e != nil {
		writeError(w, e)
		return
	}
	respond(w, http.StatusOK, d.stackInfo(entry))
}

// handleRemoveStack takes the stack down, orphans too, and forgets it; the
// file is left as it is (ST-012).
func (d *Daemon) handleRemoveStack(w http.ResponseWriter, r *http.Request) {
	d.stacksMu.Lock()
	defer d.stacksMu.Unlock()
	entries, regPath, e := stackRegistry()
	if e != nil {
		writeError(w, e)
		return
	}
	name := r.PathValue("stack")
	entry, ok := stack.Lookup(entries, name)
	if !ok {
		_, e := findStack(name)
		writeError(w, e)
		return
	}
	d.stackDown(entry, true)
	info := d.stackInfo(entry)
	if err := stack.SaveRegistry(regPath, stack.Remove(entries, name)); err != nil {
		writeError(w, stacksUnwritable(regPath, err))
		return
	}
	d.stacksChanged()
	respond(w, http.StatusOK, info)
}

// --- down -----------------------------------------------------------------------

func (d *Daemon) handleStackDown(w http.ResponseWriter, r *http.Request) {
	var req StackDownRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	entry, e := findStack(r.PathValue("stack"))
	if e != nil {
		writeError(w, e)
		return
	}
	d.stackDown(entry, req.RemoveOrphans)
	respond(w, http.StatusOK, d.stackInfo(entry))
}

// stackDown closes the stack's tunnels, whoever opened them (ST-023): the
// orphans first when removeOrphans, then the file's connections in reverse
// dependency order. A file that cannot be read has no order: every tunnel
// of the stack is closed.
func (d *Daemon) stackDown(e stack.Entry, removeOrphans bool) {
	running := d.stackTunnels(e.Name)
	closeIt := func(t *tunnel) {
		d.closeTunnelIf(t.spec.Name, func(x *tunnel) bool { return x == t })
	}
	f, ae := readStack(e.File)
	if ae != nil {
		for _, conn := range sortedKeys(running) {
			closeIt(running[conn])
		}
		return
	}
	order := f.Order()
	inFile := map[string]bool{}
	for _, c := range order {
		inFile[c.Name] = true
	}
	if removeOrphans {
		for _, conn := range sortedKeys(running) {
			if !inFile[conn] {
				closeIt(running[conn])
			}
		}
	}
	for i := len(order) - 1; i >= 0; i-- {
		if t, ok := running[order[i].Name]; ok {
			closeIt(t)
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// --- up -------------------------------------------------------------------------

// stackStep is one connection of an up: the tunnel to open, or the one
// already running as the stack's, which is left alone (ST-020).
type stackStep struct {
	conn    string
	spec    TunnelSpec
	running *tunnel
}

// handleStackUp opens the stack's connections one after another in
// dependency order (ST-020 … ST-022). Everything that can refuse before a
// tunnel opens -- the file, the server and its key, each connection's
// settings, automatic ports, closed ports, a name taken -- is checked
// first, so such a refusal opens nothing.
func (d *Daemon) handleStackUp(w http.ResponseWriter, r *http.Request) {
	var req StackUpRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	entry, e := findStack(r.PathValue("stack"))
	if e != nil {
		writeError(w, e)
		return
	}
	steps, e := d.planStackUp(r.Context(), entry, req)
	if e != nil {
		writeError(w, e)
		return
	}
	if req.Detach == nil || *req.Detach {
		d.upDetached(w, r, entry, steps)
		return
	}
	d.upAttached(w, r, steps)
}

// planStackUp is what an up of e opens, resolved.
func (d *Daemon) planStackUp(ctx context.Context, e stack.Entry, req StackUpRequest) ([]stackStep, *APIError) {
	f, ae := readStack(e.File)
	if ae != nil {
		return nil, ae
	}
	if f.Name != e.Name {
		return nil, nameChanged(e, f)
	}
	sel, err := f.Select(req.Connections, req.Profiles)
	var unknown *stack.UnknownConnectionError
	if errors.As(err, &unknown) {
		return nil, &APIError{StatusCode: http.StatusNotFound, Message: unknown.Error() + " (" + f.Path + ")",
			Code: ErrorConnectionNotFound, ExitCode: exitcode.UsageConfigError, Connection: unknown.Name}
	}
	eff, ae := stackConfig(f)
	if ae != nil {
		return nil, ae
	}

	steps := make([]stackStep, 0, len(sel))
	toOpen := false
	for _, c := range sel {
		name := stack.TunnelName(e.Name, c.Name)
		d.mu.Lock()
		t := d.tunnels[name]
		d.mu.Unlock()
		if t != nil && t.live() {
			if t.spec.Stack != e.Name {
				return nil, nameTaken(e.Name, c.Name, t)
			}
			steps = append(steps, stackStep{conn: c.Name, running: t})
			continue
		}
		steps = append(steps, stackStep{conn: c.Name})
		toOpen = true
	}
	if !toOpen {
		return steps, nil
	}

	server, ae := stackServer(eff, f, req.Server)
	if ae != nil {
		return nil, ae
	}
	detach := req.Detach == nil || *req.Detach
	byName := map[string]stack.Connection{}
	for _, c := range sel {
		byName[c.Name] = c
	}
	for i := range steps {
		if steps[i].running != nil {
			continue
		}
		c := byName[steps[i].conn]
		spec, ae := d.resolveEntry(ctx, entryOpen{
			name: stack.TunnelName(e.Name, c.Name), conn: c.Entry, eff: eff, fromLocal: true,
			req: ConnectRequest{Server: server, PID: req.Pids[c.Name], Detach: &detach},
		})
		if ae != nil {
			ae.Connection = c.Name
			return nil, ae
		}
		// A stack's tunnel is no saved connection: it has no scope, and its
		// dir is the stack's (TunnelInfo.Dir).
		spec.Scope, spec.Dir = "", f.Dir
		spec.Stack, spec.StackConnection = e.Name, c.Name
		spec.Credential = &CredentialSpec{Kind: CredentialStored}
		steps[i].spec = spec
	}
	return steps, nil
}

// nameTaken is a stack tunnel's name held by a tunnel that is not this
// stack's (ST-030): it says whose.
func nameTaken(stackName, conn string, t *tunnel) *APIError {
	name := stack.TunnelName(stackName, conn)
	whose := "a tunnel that belongs to no stack"
	if t.spec.Stack != "" {
		whose = fmt.Sprintf("connection %q of the stack %q", t.spec.StackConnection, t.spec.Stack)
	}
	info := t.info()
	return &APIError{StatusCode: http.StatusConflict,
		Message: fmt.Sprintf("%q, the tunnel of %s's %q, is already running as %s; run qalum disconnect %s first",
			name, stackName, conn, whose, name),
		Code: ErrorAlreadyRunning, ExitCode: exitcode.UsageConfigError, Tunnel: &info, Connection: conn}
}

// stackServer is the one server an up opens on (ST-006): the one asked
// for, else the file's currentServer, else its directory's default
// (CD-091). One this machine holds no approved key for is ErrorNotLoggedIn
// with the name and address to log in with.
func stackServer(eff *config.Effective, f *stack.File, asked string) (string, *APIError) {
	server := asked
	if server == "" {
		server = eff.CurrentServer
	}
	if server == "" {
		return "", &APIError{StatusCode: http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("no server was given, %s has no currentServer, and none is current where it is; "+
				"send one, or write currentServer in the file", f.Path),
			Code: ErrorServerNotFound, ExitCode: exitcode.UsageConfigError}
	}
	srv, ok := eff.FindServer(server)
	if !ok {
		return "", &APIError{StatusCode: http.StatusNotFound,
			Message: fmt.Sprintf("no server named %q in %s, the local config of %s, or your qalum config", server, f.Path, f.Dir),
			Code:    ErrorServerNotFound, ExitCode: exitcode.UsageConfigError}
	}
	user, err := config.Load()
	if err != nil {
		return "", configError(err)
	}
	if _, saved := user.Servers[srv.Name]; saved {
		if _, err := credential.StoredKey(credential.KeyDir(), srv.Name); err == nil {
			return srv.Name, nil
		}
	}
	// CD-092: a server reaches the user config, with its key, when a login
	// to it succeeds.
	return "", &APIError{StatusCode: http.StatusUnauthorized,
		Message: fmt.Sprintf("this machine has no approved device key for server %q (%s); log in to it first", srv.Name, srv.Host),
		Code:    ErrorNotLoggedIn, ExitCode: exitcode.AuthFailed,
		Server: &ServerRequest{Name: srv.Name, Host: srv.Host}}
}

// openStackTunnel starts one tunnel of an up.
func (d *Daemon) openStackTunnel(spec TunnelSpec) (*tunnel, *APIError) {
	if d.stackOpen != nil {
		return d.stackOpen(spec)
	}
	return d.register(spec)
}

// upDetached opens each in turn and answers with the stack once all are
// connected (ST-020). One that fails or starts retrying stops the run:
// what is open stays open, and the answer is its error (ST-021).
func (d *Daemon) upDetached(w http.ResponseWriter, r *http.Request, e stack.Entry, steps []stackStep) {
	for _, s := range steps {
		if s.running != nil {
			continue
		}
		t, ae := d.openStackTunnel(s.spec)
		if ae != nil {
			ae.Connection = s.conn
			writeError(w, ae)
			return
		}
		select {
		case <-t.settled:
		case <-d.stopped:
		case <-r.Context().Done():
			// The client left; what is open is the daemon's, detached.
			return
		}
		if info := t.info(); info.State != StateConnected {
			ae := notConnected(info)
			ae.Connection = s.conn
			writeError(w, ae)
			return
		}
	}
	respond(w, http.StatusOK, d.stackInfo(e))
}

// streamedState is what an attached up's tunnel line says: the state, and
// while reconnecting the attempt, which changes without the state changing.
func streamedState(info TunnelInfo) string {
	return string(info.State) + "/" + strconv.Itoa(info.Attempt)
}

// upAttached streams the run (ST-022): each connection's tunnel as it
// connects and as its state changes, and their logs. The client closing the
// stream closes the tunnels this run opened, not those it found running;
// so does the daemon ending the run, with an End line saying why.
func (d *Daemon) upAttached(w http.ResponseWriter, r *http.Request, steps []stackStep) {
	ctx := r.Context()
	s := startStream(w, http.StatusOK)
	type watched struct {
		conn string
		t    *tunnel
		mine bool
	}
	var watch []watched
	// sent is the state last streamed for each tunnel: a state event repeats
	// nothing the stream already said.
	sent := map[*tunnel]string{}
	closeMine := func() {
		for i := len(watch) - 1; i >= 0; i-- {
			if x := watch[i]; x.mine {
				d.closeTunnelIf(x.t.spec.Name, func(y *tunnel) bool { return y == x.t })
			}
		}
	}
	end := func(e StackEnd) {
		_ = s.send(StackMessage{End: &e})
		closeMine()
	}

	for _, st := range steps {
		if st.running != nil {
			info := st.running.info()
			watch = append(watch, watched{st.conn, st.running, false})
			sent[st.running] = streamedState(info)
			if s.send(StackMessage{Connection: st.conn, Tunnel: &info}) != nil {
				closeMine()
				return
			}
			continue
		}
		t, ae := d.openStackTunnel(st.spec)
		if ae != nil {
			end(StackEnd{Connection: st.conn, Error: ae.Message, ExitCode: ae.ExitCode})
			return
		}
		watch = append(watch, watched{st.conn, t, true})
		select {
		case <-t.settled:
		case <-d.stopped:
			_ = s.send(StackMessage{End: &StackEnd{Shutdown: true}})
			return
		case <-ctx.Done():
			closeMine()
			return
		}
		info := t.info()
		if info.State != StateConnected {
			ae := notConnected(info)
			end(StackEnd{Connection: st.conn, Error: ae.Message, ExitCode: ae.ExitCode})
			return
		}
		sent[t] = streamedState(info)
		if s.send(StackMessage{Connection: st.conn, Tunnel: &info}) != nil {
			closeMine()
			return
		}
	}

	// Follow: logs and state changes, until one end goes away. Events are
	// followed from here, not from the start: the transitions of the opening
	// were said by the lines above, and replaying them would say "connecting"
	// after "connected". A change between those lines and this subscription
	// is caught by comparing each tunnel's state now.
	events := d.stackEvents.subscribe()
	defer d.stackEvents.unsubscribe(events)
	for _, x := range watch {
		if info := x.t.info(); streamedState(info) != sent[x.t] {
			sent[x.t] = streamedState(info)
			if s.send(StackMessage{Connection: x.conn, Tunnel: &info}) != nil {
				closeMine()
				return
			}
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type logged struct {
		conn string
		line LogLine
	}
	logs := make(chan logged, 64)
	ended := make(chan watched, len(watch))
	byTunnel := map[*tunnel]string{}
	for _, x := range watch {
		x := x
		byTunnel[x.t] = x.conn
		sub := x.t.subscribeNew()
		defer x.t.unsubscribe(sub)
		go func() {
			for {
				select {
				case l := <-sub:
					select {
					case logs <- logged{x.conn, l}:
					case <-runCtx.Done():
						return
					}
				case <-runCtx.Done():
					return
				}
			}
		}()
		if x.mine {
			go func() {
				select {
				case <-x.t.done:
					ended <- x
				case <-runCtx.Done():
				}
			}()
		}
	}
	evs := events.ch
	for {
		select {
		case <-ctx.Done():
			closeMine()
			return
		case <-d.stopped:
			_ = s.send(StackMessage{End: &StackEnd{Shutdown: true}})
			return
		case x := <-ended:
			if d.stopping.Load() {
				_ = s.send(StackMessage{End: &StackEnd{Shutdown: true}})
				return
			}
			info := x.t.info()
			msg := info.Reason
			d.mu.Lock()
			still := d.tunnels[info.Name] == x.t
			d.mu.Unlock()
			switch {
			case !still:
				// Closed by someone else: `qalum disconnect`, a down.
				msg = fmt.Sprintf("tunnel %q was closed", info.Name)
			case msg == "":
				msg = fmt.Sprintf("tunnel %q is %s", info.Name, info.State)
			}
			end(StackEnd{Connection: x.conn, Error: msg, ExitCode: info.ExitCode})
			return
		case l := <-logs:
			line := l.line
			if s.send(StackMessage{Connection: l.conn, Log: &line}) != nil {
				closeMine()
				return
			}
		case ev, ok := <-evs:
			if !ok {
				// Fell behind: logs and the end still come; states do not.
				evs = nil
				continue
			}
			if ev.Action != EventState || ev.Tunnel == nil {
				continue
			}
			d.mu.Lock()
			t := d.tunnels[ev.Name]
			d.mu.Unlock()
			conn, ours := byTunnel[t]
			if t == nil || !ours || sent[t] == streamedState(*ev.Tunnel) {
				continue
			}
			sent[t] = streamedState(*ev.Tunnel)
			if s.send(StackMessage{Connection: conn, Tunnel: ev.Tunnel}) != nil {
				closeMine()
				return
			}
		}
	}
}
