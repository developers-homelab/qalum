package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"sort"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// operable.go is what one server's Remote may open and close on this machine
// (RM-050), as the daemon reports it (RM-030) and checks every command against
// (RM-041):
//
//   - every connection of the user config, unless the owner excluded it for
//     that server (`remote disallow --global`). Remote is for convenience:
//     turning it on is the one step, and a connection added, changed, renamed
//     or removed in the user config is reported as it is now, never asked
//     about again;
//   - every local config connection the owner allowed (`remote allow`), for
//     any server, while its target host and port are still the ones allowed.
//
// A connection with an automatic port is never operable (RM-052).

// Operable is one connection a server's Remote may operate.
type Operable struct {
	// ID addresses it on the server and in the console (RM-031): derived from
	// the name for a connection of the user config, so it stays the same as
	// the connection's settings change; the approval's for a local config's.
	ID    string
	Name  string
	Scope string
	// Dir is the local config's root; empty for the user config.
	Dir string
	// Resolved is the connection as its config says it is now, with the
	// server's settings.
	*Resolved
	// Approval is the local config connection's approval; nil for the user
	// config.
	Approval *Approval
}

// DirLabel is what the server is told about the local config: the
// directory's name, never its path (RM-031).
func (o Operable) DirLabel() string {
	if o.Dir == "" {
		return ""
	}
	return filepath.Base(o.Dir)
}

// Version is the connection's settings now, which a command carries back.
func (o Operable) Version() string { return o.Settings.Version() }

// Target is host:port, as the snapshot names it.
func (o Operable) Target() string {
	return TargetOf(TargetHost(o.Connection), o.Connection.ServicePort)
}

// GlobalID is the id of the user config's connection name: the same for the
// same name on every run, so the console keeps addressing it as its settings
// change, and saying nothing about the machine.
func GlobalID(name string) string {
	sum := sha256.Sum256([]byte("qalum-remote-global\x00" + name))
	return "rc_" + hex.EncodeToString(sum[:12])
}

// OperableFor lists what server's Remote may operate now: the user config's
// connections by name, then the local config connections by name and
// directory. A user config that cannot be read lists none of its own.
func (f *File) OperableFor(server string) []Operable {
	var out []Operable
	if st, err := config.Load(); err == nil {
		names := make([]string, 0, len(st.Connections))
		for name := range st.Connections {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if f.IsExcluded(name, server) {
				continue
			}
			r, err := resolveIn(name, protocol.RemoteScopeGlobal, "", server, st)
			if err != nil || r.Connection.ServiceAuto {
				continue
			}
			out = append(out, Operable{ID: GlobalID(name), Name: name, Scope: protocol.RemoteScopeGlobal, Resolved: r})
		}
	}
	for i := range f.Approvals {
		a := f.Approvals[i]
		r, ok := a.Current(server)
		if !ok || r.Connection.ServiceAuto {
			continue
		}
		out = append(out, Operable{ID: a.ID, Name: a.Name, Scope: a.Scope, Dir: a.Dir, Resolved: r, Approval: &a})
	}
	return out
}

// OperableByID is the connection id names among OperableFor(server).
func (f *File) OperableByID(server, id string) (Operable, bool) {
	for _, o := range f.OperableFor(server) {
		if o.ID == id {
			return o, true
		}
	}
	return Operable{}, false
}

// ErrTargetChanged is a local config connection whose host or port is no
// longer the one allowed.
var ErrTargetChanged = errors.New("remote: the connection's target changed since it was allowed")

// Current resolves a's connection for server and reports whether it is still
// what was allowed: there, and forwarding to the host and port the owner saw.
func (a Approval) Current(server string) (*Resolved, bool) {
	r, err := a.Resolve(server)
	return r, err == nil
}

// Resolve is Current with the reason it is not: ErrConnectionGone,
// ErrNoServer, ErrTargetChanged, or the config's own error.
func (a Approval) Resolve(server string) (*Resolved, error) {
	r, err := ResolveConnection(a.Name, protocol.RemoteScopeLocal, a.Dir, server)
	if err != nil {
		return nil, err
	}
	if TargetHost(r.Connection) != a.Host || r.Connection.ServicePort != a.Port {
		return r, ErrTargetChanged
	}
	return r, nil
}
