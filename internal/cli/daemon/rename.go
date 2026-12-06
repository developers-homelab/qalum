package daemon

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/remote"
)

// rename.go renames a saved connection: `qalum config connection rename`
// and the daemon API's `POST /connections/{name}/rename` both call
// RenameConnection. A connection is known by its name in three files, and a
// rename that moved only the config would leave the other two describing a
// connection that no longer exists -- and the new name with none of it:
//
//   - the config (user or local), under the config lock (config.Update);
//   - remote.json, under its lock (remote.Update): the servers a connection of
//     the user config is excluded from, and a local config connection's
//     approval. An exclusion left behind is a connection a server's Remote may
//     suddenly operate (RM-050), so failing to move it fails the rename;
//   - daemon-state.json, under its lock (updateState): whether a connection of
//     the user config was stopped on purpose and the server it last ran on
//     (CD-121). Only the user config's: the daemon reads no other.
//
// Every precondition is checked before anything is written. Then remote.json
// first takes permission away (remote.BeginRename), the config renames, and
// remote.json and the state file follow; a failure says which of them
// changed (RenameError).

// ErrorTunnelRunning: a rename of a connection a tunnel is running under.
const ErrorTunnelRunning = "tunnel_running"

// ErrTunnelRunning is a rename refused because a tunnel runs under the
// connection's name: it would go on under the old name, which no saved
// connection has any more.
var ErrTunnelRunning = errors.New("a tunnel is running under the connection's name")

// ConnectionRenameRequest is the body of `POST /connections/{name}/rename`.
type ConnectionRenameRequest struct {
	// Name is the connection's new name.
	Name string `json:"name"`
}

// RenameOptions is one rename.
type RenameOptions struct {
	Old, New string
	// Local is the local config the connection is in; nil for the user
	// config.
	Local *config.Local
	// User is the user config a local config is checked against when it is
	// saved (CD-092); only with Local.
	User *config.State
	// Running reports whether a tunnel is running under name. nil: none is.
	Running func(name string) (bool, error)
}

// Steps of a rename that can fail after the preconditions held.
const (
	// RenameStepPrepare: remote.json could not take permission away first.
	// Nothing was renamed.
	RenameStepPrepare = "prepare"
	// RenameStepRemote: the config has the new name, and the new name is
	// excluded wherever the old one was; the old name's records in
	// remote.json stay, and a local config connection's approval did not move
	// (it is not allowed under the new name until `remote allow`).
	RenameStepRemote = "remote"
	// RenameStepState: the config and remote.json have the new name;
	// daemon-state.json still keeps the old one's restart record.
	RenameStepState = "state"
)

// RenameError is a rename whose writing failed at Step.
type RenameError struct {
	Step string
	Err  error
}

func (e *RenameError) Error() string {
	switch e.Step {
	case RenameStepPrepare:
		return "remote.json could not be updated, so nothing was renamed: " + e.Err.Error()
	case RenameStepRemote:
		return "the connection was renamed in the config, but remote.json could not be updated (" + e.Err.Error() +
			"): the new name is excluded wherever the old one was, the old name's records were not removed, " +
			"and a local config connection's approval did not move to the new name"
	}
	return "the connection was renamed in the config and in remote.json, but daemon-state.json could not be updated (" +
		e.Err.Error() + "): its restart record (stopped, last server) stays under the old name"
}

func (e *RenameError) Unwrap() error { return e.Err }

// Renamed reports whether the config has the new name.
func (e *RenameError) Renamed() bool { return e.Step != RenameStepPrepare }

// RenameConnection renames o.Old to o.New and moves what remote.json and
// daemon-state.json keep by the name, and returns the connection as saved.
//
// Refusals, before anything is written: config.ErrInvalidConnectionName,
// config.ErrNotFound (no o.Old), config.ErrAlreadyExists (o.New taken,
// o.Old itself included), ErrTunnelRunning, or what o.Running returns. A
// config that cannot be read is a *config.StoreError for the user config.
// A write that fails is the config's own error (nothing renamed) or a
// *RenameError.
func RenameConnection(o RenameOptions) (config.ConnectionEntry, error) {
	if err := config.ValidateConnectionName(o.New); err != nil {
		return config.ConnectionEntry{}, err
	}
	var st *config.State
	if o.Local != nil {
		st = o.Local.State
	} else {
		s, err := config.Load()
		if err != nil {
			return config.ConnectionEntry{}, &config.StoreError{Op: "load", Err: err}
		}
		st = s
	}
	if _, ok := st.Connections[o.Old]; !ok {
		return config.ConnectionEntry{}, config.ErrNotFound
	}
	if _, ok := st.Connections[o.New]; ok {
		return config.ConnectionEntry{}, config.ErrAlreadyExists
	}
	if o.Running != nil {
		running, err := o.Running(o.Old)
		if err != nil {
			return config.ConnectionEntry{}, err
		}
		if running {
			return config.ConnectionEntry{}, ErrTunnelRunning
		}
	}
	dir := ""
	if o.Local != nil {
		dir = o.Local.Root
	}

	undo, err := remote.BeginRename(o.Old, o.New, dir)
	if err != nil {
		return config.ConnectionEntry{}, &RenameError{Step: RenameStepPrepare, Err: err}
	}
	var renamed config.ConnectionEntry
	rename := func(s *config.State) error {
		if err := s.RenameConnection(o.Old, o.New); err != nil {
			return err
		}
		renamed = s.Connections[o.New]
		return nil
	}
	if o.Local != nil {
		err = rename(o.Local.State)
		if err == nil {
			err = o.Local.Save(o.User)
		}
	} else {
		err = config.Update(rename)
	}
	if err != nil {
		// Best effort: the exclusions copied to the new name were for a
		// rename that did not happen. Left there, they only ever exclude.
		_ = undo()
		return config.ConnectionEntry{}, err
	}
	if err := remote.FinishRename(o.Old, o.New, dir); err != nil {
		return renamed, &RenameError{Step: RenameStepRemote, Err: err}
	}
	if o.Local == nil {
		if err := renameState(o.Old, o.New); err != nil {
			return renamed, &RenameError{Step: RenameStepState, Err: err}
		}
	}
	return renamed, nil
}

// renameState moves the user config's connection old's restart record to
// newName: whether it was stopped on purpose, and the server it last ran on.
// A record the new name had (from a connection of that name removed since)
// goes: the record is the renamed connection's now, as it was the old one's.
func renameState(old, newName string) error {
	return updateState(func(st *daemonState) bool {
		_, stopped := st.Stopped[old]
		_, staleStopped := st.Stopped[newName]
		last, hasLast := st.LastServer[old]
		_, staleLast := st.LastServer[newName]
		if !stopped && !staleStopped && !hasLast && !staleLast {
			return false
		}
		if e, ok := st.Stopped[old]; ok {
			st.Stopped[newName] = e
			delete(st.Stopped, old)
		} else {
			delete(st.Stopped, newName)
		}
		if hasLast {
			st.LastServer[newName] = last
			delete(st.LastServer, old)
		} else {
			delete(st.LastServer, newName)
		}
		return true
	})
}

// --- the daemon API ------------------------------------------------------------

// tunnelLive reports whether a tunnel is running under name: connecting,
// connected or reconnecting -- what `already_running` refuses opening again.
func (d *Daemon) tunnelLive(name string) bool {
	d.mu.Lock()
	t, ok := d.tunnels[name]
	d.mu.Unlock()
	return ok && t.live()
}

// handleRenameConnection is `config connection rename <name> <new>`, in the
// file CD-093 says (`dir`, `scope`).
func (d *Daemon) handleRenameConnection(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req ConnectionRenameRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	t, at, ae := openWrite(r)
	if ae != nil {
		writeError(w, ae)
		return
	}
	opts := RenameOptions{Old: name, New: req.Name,
		Running: func(n string) (bool, error) { return d.tunnelLive(n), nil }}
	if t.Local != nil {
		opts.Local, opts.User = t.Local, t.User
	}
	e, err := RenameConnection(opts)
	var re *RenameError
	if err == nil || (errors.As(err, &re) && re.Renamed()) {
		d.written(t, ResourceConnections)
	}
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			writeError(w, notInTarget(t, "connection", name))
			return
		}
		writeError(w, renameError(err, name, req.Name))
		return
	}
	out := connectionOf(req.Name, e)
	out.Source = sourceOf(t, at)
	respond(w, http.StatusOK, out)
}

// renameError says why a rename was refused or failed.
func renameError(err error, old, newName string) *APIError {
	var re *RenameError
	switch {
	case errors.Is(err, config.ErrInvalidConnectionName):
		return badRequest(`the body must give the new name: {"name": "..."}`)
	case errors.Is(err, ErrTunnelRunning):
		return &APIError{StatusCode: http.StatusConflict,
			Message: fmt.Sprintf("a tunnel is running under %q; run qalum disconnect %s first", old, old),
			Code:    ErrorTunnelRunning, ExitCode: exitcode.UsageConfigError}
	case errors.As(err, &re):
		return &APIError{StatusCode: http.StatusInternalServerError, Message: re.Error(),
			Code: ErrorConfigWrite, ExitCode: exitcode.UsageConfigError}
	case errors.Is(err, config.ErrAlreadyExists):
		return writeConfigError(err, "connection", newName)
	}
	return writeConfigError(err, "connection", old)
}
