package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// Settings is everything about a connection that decides what a remote open
// exposes and where: which connection it is, the server and public name it
// opens on, and the service behind it. Its Version is what the snapshot
// reports and every command carries back (RM-031, RM-041): a command for a
// connection that has changed since the console read the list is refused as
// connection_changed, and the console reads it again. It is not an approval:
// a change is synced, never re-approved (RM-050).
//
// The field order is the encoding order and so part of the version.
type Settings struct {
	Name  string `json:"name"`
	Scope string `json:"scope"`
	Dir   string `json:"dir"`

	Server     string `json:"server"`
	ServerHost string `json:"server_host"`
	App        string `json:"app"`
	// RandomFallback decides whether a refused name is replaced by another,
	// which changes the public address.
	RandomFallback string `json:"random_fallback"`

	ServiceHost      string `json:"service_host"`
	ServicePort      int    `json:"service_port"`
	ServiceAuto      bool   `json:"service_auto"`
	ServiceProtocol  string `json:"service_protocol"`
	ServiceSNI       string `json:"service_sni"`
	ServiceTLSVerify bool   `json:"service_tls_verify"`
}

// Version is the settings' hash: hex, 32 characters, within the snapshot's
// bound for it (RM-030).
func (s Settings) Version() string {
	b, err := json.Marshal(s)
	if err != nil {
		// A struct of strings, ints and bools always encodes.
		panic("remote: settings do not encode: " + err.Error())
	}
	sum := sha256.Sum256(append([]byte("qalum-remote-settings-v1\x00"), b...))
	return hex.EncodeToString(sum[:16])
}

// Errors resolving an approval's connection.
var (
	// ErrConnectionGone: the config no longer has the connection where the
	// approval found it.
	ErrConnectionGone = errors.New("remote: the connection is no longer in its config")
	// ErrNoServer: the approval's server is not in the connection's config.
	ErrNoServer = errors.New("remote: the approval's server is not configured")
)

// Resolved is a connection as its config says it is now.
type Resolved struct {
	Connection config.ConnectionEntry
	// State is the config the connection was read from -- the user's own, or
	// a local config's laid over it -- for the defaults a tunnel spec takes from it.
	State    *config.State
	Server   config.ServerEntry
	Settings Settings
}

// SettingsFor resolves a connection read from state into Settings for the
// server an approval is for. A connection names no server of its own: the
// approval's server is where that server's Remote opens it (RM-050), so it is
// part of what was approved, and its address is read from the same config.
//
// An empty server is the connection on its own, for what does not depend on
// a server: whether it is there, and where it forwards.
func SettingsFor(name, scope, dir string, c config.ConnectionEntry, state *config.State, server string) (Settings, config.ServerEntry, error) {
	var srv config.ServerEntry
	if server != "" {
		var ok bool
		if srv, ok = state.Servers[server]; !ok {
			return Settings{}, config.ServerEntry{}, fmt.Errorf("%w: %q", ErrNoServer, server)
		}
		srv.Name = server
	}
	return Settings{
		Name: name, Scope: scope, Dir: dir,
		Server: server, ServerHost: srv.Host, App: c.App, RandomFallback: c.RandomFallback,
		ServiceHost: strings.TrimSpace(c.ServiceHost), ServicePort: c.ServicePort, ServiceAuto: c.ServiceAuto,
		ServiceProtocol: c.ServiceProtocol, ServiceSNI: c.ServiceSNI, ServiceTLSVerify: c.ServiceTLSVerify,
	}, srv, nil
}

// ResolveConnection reads a connection from the config it lives in -- the
// user config for a global one, the local config at dir (over the user's) for
// a local one -- with server's settings: the server a Remote opens it on.
func ResolveConnection(name, scope, dir, server string) (*Resolved, error) {
	switch scope {
	case protocol.RemoteScopeGlobal:
		st, err := config.Load()
		if err != nil {
			return nil, err
		}
		return resolveIn(name, scope, "", server, st)
	case protocol.RemoteScopeLocal:
		if dir == "" {
			return nil, ErrConnectionGone
		}
		eff, err := config.LoadEffectiveAt(dir)
		if err != nil {
			return nil, err
		}
		// The local config must still be the one allowed, and the connection
		// still the local config's own: the same name in the user's config is
		// another connection.
		if eff.LocalRoot == "" || !config.SamePath(eff.LocalRoot, dir) || !eff.ConnectionFromLocal(name) {
			return nil, ErrConnectionGone
		}
		return resolveIn(name, scope, dir, server, eff.State)
	}
	return nil, fmt.Errorf("remote: unknown scope %q", scope)
}

func resolveIn(name, scope, dir, server string, st *config.State) (*Resolved, error) {
	c, ok := st.Connections[name]
	if !ok {
		return nil, ErrConnectionGone
	}
	s, srv, err := SettingsFor(name, scope, dir, c, st, server)
	if err != nil {
		return nil, err
	}
	return &Resolved{Connection: c, State: st, Server: srv, Settings: s}, nil
}
