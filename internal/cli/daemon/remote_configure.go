package daemon

import (
	"errors"
	"fmt"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_configure.go carries out a server's create, update and delete
// (RM-080..RM-082): a connection of the user config added, changed or removed
// from the console. remote_commands.go has already checked the signature, the
// device, the expiry, the op_id and that Remote is on; what is left is what
// only this machine decides -- the owner's switch for the server, that the
// connection is one this server's Remote may operate, and that the settings
// are ones the CLI would save too, written the way the CLI and the daemon API
// write them (addConnection, replaceConnection, removeConnection).

// errRemoteConfigChanged ends an update or a delete whose connection changed
// between the console reading it and the config lock being taken.
var errRemoteConfigChanged = errors.New("remote: the connection changed")

// connectionRequestOf is s as the daemon API's ConnectionRequest: the same
// fields under the same names, so a console's form saves what a Desktop's does.
func connectionRequestOf(s protocol.RemoteSettings) ConnectionRequest {
	return ConnectionRequest{
		Name: s.Name, App: s.App,
		ServiceHost: s.ServiceHost, ServicePort: s.ServicePort,
		ServiceProtocol: s.ServiceProtocol, ServiceSNI: s.ServiceSNI, ServiceTLSVerify: s.ServiceTLSVerify,
		Detach: s.Detach, Inspect: s.Inspect,
		InspectMaxEntries: s.InspectMaxEntries, InspectMaxMB: s.InspectMaxMB,
		Restart: s.Restart,
	}
}

// remoteSettingsOf is a saved connection as a snapshot carries it for the
// console's edit form.
func remoteSettingsOf(name string, c config.ConnectionEntry) *protocol.RemoteSettings {
	return &protocol.RemoteSettings{
		Name: name, App: c.App,
		ServiceHost: c.ServiceHost, ServicePort: c.ServicePort,
		ServiceProtocol: c.ServiceProtocol, ServiceSNI: c.ServiceSNI, ServiceTLSVerify: c.ServiceTLSVerify,
		Detach: c.Detach, Inspect: c.Inspect,
		InspectMaxEntries: c.InspectMaxEntries, InspectMaxMB: c.InspectMaxMB,
		Restart: c.Restart,
	}
}

// configure is create, update or delete, checked in RM-081's order.
func (s *remoteSession) configure(f *remote.File, m, res protocol.RemoteMessage) protocol.RemoteMessage {
	refuse := func(code, msg string) protocol.RemoteMessage {
		res.Code, res.Message = code, msg
		return res
	}
	server := s.l.server
	if !f.Manages(server) {
		return refuse(protocol.RemoteErrManageDisabled,
			"this device does not let this server's console change its connections (qalum remote manage on)")
	}
	var req ConnectionRequest
	if m.Action != protocol.RemoteDelete {
		if m.Settings == nil || protocol.ValidateRemoteSettings(*m.Settings) != nil {
			return refuse(protocol.RemoteErrInvalid, "the command carries no usable connection settings")
		}
		req = connectionRequestOf(*m.Settings)
		if !remote.IsLoopbackHost(req.ServiceHost) {
			return refuse(protocol.RemoteErrNotLoopback,
				fmt.Sprintf("%s is not this machine's loopback; a console may point a connection only at this machine", req.ServiceHost))
		}
	}

	var err error
	name := ""
	if m.Action == protocol.RemoteCreate {
		name = req.Name
		_, err = addConnection(req)
	} else {
		o, ok := f.OperableByID(server, m.ConnectionID)
		if !ok || o.Scope != protocol.RemoteScopeGlobal {
			// Excluded, removed, or a local config's: none is the console's
			// to change, and the list it shows is out of date.
			s.l.kick(true)
			return refuse(protocol.RemoteErrNotAllowed, "the connection cannot be changed remotely on this device")
		}
		name = o.Name
		if m.ConfigVersion != o.Version() {
			s.l.kick(true)
			return refuse(protocol.RemoteErrConnectionChanged, "the connection changed; refresh the list")
		}
		// The version again, under the config lock: a change saved between
		// the check above and the write is not overwritten.
		check := func(st *config.State, old config.ConnectionEntry) error {
			set, _, err := remote.SettingsFor(name, protocol.RemoteScopeGlobal, "", old, st, server)
			if err != nil || set.Version() != m.ConfigVersion {
				return errRemoteConfigChanged
			}
			return nil
		}
		if m.Action == protocol.RemoteUpdate {
			if req.Name != name {
				return refuse(protocol.RemoteErrInvalid, "a connection cannot be renamed; add it under the new name and remove this one")
			}
			_, err = replaceConnection(name, req, check)
		} else {
			err = removeConnection(name, check)
		}
	}

	var ce *config.ConnectionError
	var ae *config.AutoError
	var se *config.StoreError
	switch {
	case err == nil:
	case errors.Is(err, errRemoteConfigChanged), errors.Is(err, config.ErrNotFound):
		s.l.kick(true)
		return refuse(protocol.RemoteErrConnectionChanged, "the connection changed; refresh the list")
	case errors.Is(err, config.ErrAlreadyExists):
		return refuse(protocol.RemoteErrConnectionExists,
			fmt.Sprintf("a connection named %q is already saved on this device", name))
	case errors.As(err, &ce), errors.As(err, &ae):
		return refuse(protocol.RemoteErrInvalid, err.Error())
	case errors.As(err, &se):
		return refuse(protocol.RemoteErrFailed, "the qalum config could not be read or written: "+se.Err.Error())
	default:
		return refuse(protocol.RemoteErrFailed, err.Error())
	}
	// The config changed: the daemon's own clients hear of it, and this
	// server sees the list as it is now rather than at the next poll.
	s.l.m.d.watch.check()
	s.l.kick(true)
	res.OK = true
	return res
}
