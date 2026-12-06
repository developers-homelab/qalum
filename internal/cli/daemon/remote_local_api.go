package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_local_api.go is Remote's permissions for a local config's
// connections (RM-050), with `dir` and `scope=local`: what `remote status`
// lists for the local config found from a directory, and `remote allow
// --local` / `remote disallow --local`, through the functions the CLI uses
// (package remote).

// localRemotePermissions lists the connections of the local config found from
// dir, allowed being whether an approval records their current target.
func localRemotePermissions(dir string, f *remote.File) ([]RemoteConnectionPermission, *APIError) {
	p, err := config.OpenLocalAt(dir)
	if err != nil {
		return nil, localConfigError(err, dir)
	}
	names := make([]string, 0, len(p.Connections))
	for name := range p.Connections {
		names = append(names, name)
	}
	sort.Strings(names)
	rows := make([]RemoteConnectionPermission, 0, len(names))
	for _, name := range names {
		c := p.Connections[name]
		c.LocalRoot = p.Root
		rows = append(rows, remotePermission(name, c, f.LocalAllowed(name, p.Root)))
	}
	return rows, nil
}

// setLocalRemotePermission is `remote allow --local` (allowed) or `remote
// disallow --local` for the local config connection name found from dir
// (RM-050). Allowing records the target as it resolves now, for every server
// (remote.ResolveLocalTarget, remote.AllowLocal): the client has shown it to
// the owner and asked first. Withdrawing removes that record, and the runs a
// server's Remote opened of it close.
func (d *Daemon) setLocalRemotePermission(w http.ResponseWriter, r *http.Request, dir, name string, allowed bool) {
	p, err := config.OpenLocalAt(dir)
	if err != nil {
		writeError(w, localConfigError(err, dir))
		return
	}
	c, ok := p.Connections[name]
	if !ok && allowed {
		writeError(w, localRemoteError(remote.ErrConnectionGone, name, p.File))
		return
	}
	c.LocalRoot = p.Root
	if allowed {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		target, err := remote.ResolveLocalTarget(ctx, name, p.Root)
		cancel()
		if err != nil {
			writeError(w, localRemoteError(err, name, p.File))
			return
		}
		d.remote.policyMu.Lock()
		_, err = remote.AllowLocal(target, time.Now())
		d.remote.policyMu.Unlock()
		if err != nil {
			writeError(w, localRemoteError(err, name, p.File))
			return
		}
	} else {
		f, err := remote.Load()
		if err != nil {
			writeError(w, configError(err))
			return
		}
		id := ""
		if i := f.Find(name, p.Root); i >= 0 {
			id = f.Approvals[i].ID
		}
		d.remote.policyMu.Lock()
		_, err = remote.DisallowLocal(name, p.Root)
		d.remote.policyMu.Unlock()
		if err != nil {
			writeError(w, configError(err))
			return
		}
		if id != "" {
			// RM-050: what a server's Remote opened of it closes.
			if cfg, err := config.Load(); err == nil {
				for server := range cfg.Servers {
					d.remote.closeRemoteTunnels(server, func(rid string) bool { return rid != id })
				}
			}
		}
	}
	d.watch.check()
	d.remote.changed()
	respond(w, http.StatusOK, remotePermission(name, c, allowed))
}

// localRemoteError says why a local config connection cannot be allowed.
func localRemoteError(err error, name, file string) *APIError {
	var unresolved *remote.UnresolvedError
	var forbidden *remote.ForbiddenError
	target := func(msg string) *APIError {
		return &APIError{StatusCode: http.StatusUnprocessableEntity, Message: msg,
			Code: ErrorRemoteTarget, ExitCode: exitcode.UsageConfigError}
	}
	switch {
	case errors.Is(err, remote.ErrConnectionGone):
		return &APIError{StatusCode: http.StatusNotFound,
			Message: fmt.Sprintf("no connection named %q in %s", name, file),
			Code:    ErrorConnectionNotFound, ExitCode: exitcode.UsageConfigError}
	case errors.Is(err, remote.ErrAutoPort):
		return target("automatic ports cannot be operated remotely")
	case errors.As(err, &unresolved):
		return target(fmt.Sprintf("%s does not resolve: %v", unresolved.Host, unresolved.Err))
	case errors.As(err, &forbidden):
		return target(fmt.Sprintf("%s resolves to %s, a destination remote control never reaches (RM-052)", forbidden.Host, forbidden.IP))
	case errors.Is(err, remote.ErrTooManyApprovals):
		return target(fmt.Sprintf("remote.json already allows %d connections, the most a server is told about", protocol.RemoteMaxConnections))
	}
	var se *config.StoreError
	if errors.As(err, &se) {
		return configError(se.Err)
	}
	return localConfigError(err, "")
}
