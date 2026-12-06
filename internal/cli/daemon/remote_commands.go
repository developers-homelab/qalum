package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_commands.go carries out what a server's Remote channel asks (RM-040,
// RM-041). The server has already checked who is asking; the daemon checks
// again, against what only this machine knows -- the pairing, the owner's own
// approvals, the connection as configured now, and where its target resolves
// -- because a server that is wrong, or a path that is not the server, must
// not be able to open anything the owner did not approve here.

// remoteClockSkew is how far this machine's clock may disagree with the
// server's before a fresh command reads as expired. The op_id memory covers
// a command's whole life with it added, so the allowance opens no replay.
const remoteClockSkew = 30 * time.Second

// remoteOpenTimeout bounds how long an open waits for its tunnel's first
// outcome before reporting it failed.
const remoteOpenTimeout = 60 * time.Second

// dispatch runs a command in the background, so the read loop goes on with
// pings, other commands and a revoke while a tunnel comes up (RM-023).
func (s *remoteSession) dispatch(m protocol.RemoteMessage) {
	select {
	case s.l.slots <- struct{}{}:
	default:
		_ = s.write(protocol.RemoteMessage{T: protocol.RemoteResult, OpID: m.OpID,
			Code: protocol.RemoteErrFailed, Message: "the device is running as many commands as it takes at once"})
		return
	}
	s.l.cmds.Add(1)
	go func() {
		defer s.l.cmds.Done()
		defer func() { <-s.l.slots }()
		res := s.execute(m, time.Now())
		_ = s.write(res)
		s.l.kick(false)
	}()
}

// execute checks a command as RM-041 requires, in its order, and carries it
// out. Every refusal is reported with its code.
func (s *remoteSession) execute(m protocol.RemoteMessage, now time.Time) protocol.RemoteMessage {
	res := protocol.RemoteMessage{T: protocol.RemoteResult, OpID: m.OpID}
	refuse := func(code, msg string) protocol.RemoteMessage {
		res.Code, res.Message = code, msg
		return res
	}
	// The signature first: nothing in an unsigned command -- not even its
	// op_id -- is acted on, or remembered.
	if !protocol.VerifyCommand(s.serverKey, s.audience, m) {
		return refuse(protocol.RemoteErrBadSignature, "the command is not signed with the key this device paired with")
	}
	if m.DeviceID != s.pairing.DeviceID || m.PairingVersion != s.pairing.PairingVersion {
		return refuse(protocol.RemoteErrWrongDevice,
			fmt.Sprintf("the command is for device %s (pairing %d); this is %s (pairing %d)",
				m.DeviceID, m.PairingVersion, s.pairing.DeviceID, s.pairing.PairingVersion))
	}
	exp, err := time.Parse(time.RFC3339, m.ExpiresAt)
	switch {
	case err != nil:
		return refuse(protocol.RemoteErrExpired, "the command's expiry cannot be read")
	case now.After(exp.Add(remoteClockSkew)):
		return refuse(protocol.RemoteErrExpired, "the command expired at "+m.ExpiresAt)
	case exp.After(now.Add(protocol.RemoteOpMemory - remoteClockSkew)):
		// A command valid for longer than its op_id is remembered could be
		// replayed once it was forgotten.
		return refuse(protocol.RemoteErrExpired, "the command expires further ahead than this device accepts")
	}
	if m.OpID == "" || !s.l.remember(m.OpID, now) {
		return refuse(protocol.RemoteErrDuplicate, "this operation was already received")
	}
	if s.l.ctx.Err() != nil || !s.l.m.enabled(s.l.server, s.l) {
		return refuse(protocol.RemoteErrRemoteOff, "Remote is off on this device")
	}
	if !protocol.IsRemoteAction(m.Action) {
		return refuse(protocol.RemoteErrFailed, fmt.Sprintf("unknown action %q", m.Action))
	}
	f, err := remote.Load()
	if err != nil {
		return refuse(protocol.RemoteErrNotAllowed, "the device's Remote settings cannot be read: "+err.Error())
	}
	if protocol.RemoteChangesConfig(m.Action) {
		return s.configure(f, m, res)
	}
	o, ok := f.OperableByID(s.l.server, m.ConnectionID)
	if !ok {
		// Excluded, disallowed, gone, or a local config connection whose
		// target changed: the list the console shows is no longer true either.
		s.l.kick(true)
		return refuse(protocol.RemoteErrNotAllowed, "the connection cannot be operated remotely on this device")
	}
	if m.ConfigVersion != o.Version() {
		// The console is working from a list that is no longer true: send
		// the one that is (RM-041).
		s.l.kick(true)
		return refuse(protocol.RemoteErrConnectionChanged, "the connection changed; refresh the list")
	}
	if m.Action == protocol.RemoteOpen {
		return s.open(o, res)
	}
	return s.close(o, m, res)
}

// open checks the target and opens the tunnel, as `connect -d` would, marked
// as remote-opened.
func (s *remoteSession) open(o remote.Operable, res protocol.RemoteMessage) protocol.RemoteMessage {
	refuse := func(code, msg string) protocol.RemoteMessage {
		res.Code, res.Message = code, msg
		return res
	}
	c := o.Connection
	if c.ServiceAuto {
		return refuse(protocol.RemoteErrForbiddenTarget, "a connection to an automatic port cannot be opened remotely")
	}
	host := remote.TargetHost(c)
	rctx, cancel := context.WithTimeout(s.l.ctx, 10*time.Second)
	ips, err := remote.Resolve(rctx, host)
	cancel()
	if err != nil {
		return refuse(protocol.RemoteErrTargetChanged, fmt.Sprintf("%s cannot be resolved now: %v", host, err))
	}
	// RM-052 on what the name resolves to now, and RM-055: the tunnel this
	// opens connects only to these addresses, so a DNS change while it is
	// open is not followed. The next open resolves again.
	if err := remote.CheckForbidden(host, ips); err != nil {
		return refuse(protocol.RemoteErrForbiddenTarget, err.Error())
	}
	d := s.l.m.d
	if t := d.tunnelFor(o); t != nil && t.live() {
		res.Code, res.Message, res.InstanceID = protocol.RemoteErrAlreadyRunning, "the connection is already open", t.instanceID
		return res
	}

	// On the server whose Remote sent the command -- never this machine's
	// default (RM-041).
	spec := connectionSpec(o.Name, c, o.State, s.l.server, true)
	spec.Credential = &CredentialSpec{Kind: CredentialStored}
	spec.Origin, spec.RemoteServer, spec.RemoteID = OriginRemote, s.l.server, o.ID
	spec.Addresses = remote.Strings(ips)
	spec.Scope, spec.Dir = o.Scope, o.Dir
	// As `connect` would for this connection: one of a local config is
	// refused while nothing listens on its service port; one of the user
	// config opens and answers once its service starts.
	if ChecksServicePort(o.Scope == protocol.RemoteScopeLocal, false) {
		if e := checkListening(spec); e != nil {
			return refuse(protocol.RemoteErrLocalPortNotListening, e.Message)
		}
	}
	t, e := d.register(spec)
	if e != nil {
		code := protocol.RemoteErrFailed
		if e.Code == ErrorAlreadyRunning {
			code = protocol.RemoteErrAlreadyRunning
		}
		return refuse(code, e.Message)
	}
	mine := func(x *tunnel) bool { return x == t }
	select {
	case <-t.settled:
	case <-s.l.ctx.Done():
	case <-d.stopped:
	case <-time.After(remoteOpenTimeout):
	}
	// Remote went off, or was revoked, while the tunnel came up: what it
	// opened does not outlive it (RM-044).
	if s.l.ctx.Err() != nil || !s.l.m.enabled(s.l.server, s.l) {
		d.closeTunnelIf(o.Name, mine)
		return refuse(protocol.RemoteErrRemoteOff, "Remote was turned off while the tunnel opened")
	}
	info := t.info()
	if info.State != StateConnected {
		// All or nothing: a remote open that did not come up is closed
		// rather than left retrying where nobody asked it to.
		d.closeTunnelIf(o.Name, mine)
		msg := info.Reason
		if msg == "" {
			msg = fmt.Sprintf("the tunnel did not come up (%s)", info.State)
		}
		return refuse(protocol.RemoteErrFailed, msg)
	}
	res.OK, res.InstanceID, res.PublicURL = true, info.InstanceID, info.Public
	return res
}

// close closes the run of the connection the command names, and no other
// (RM-041): a close sent for a run that has since been replaced is refused.
// It closes a tunnel opened on this machine too -- the console confirms that
// with the owner first (RM-062).
func (s *remoteSession) close(o remote.Operable, m, res protocol.RemoteMessage) protocol.RemoteMessage {
	d := s.l.m.d
	t := d.tunnelFor(o)
	if t == nil || m.InstanceID == "" || t.instanceID != m.InstanceID {
		res.Code, res.Message = protocol.RemoteErrInstanceMismatch, "that run of the connection is not the one open now"
		return res
	}
	if _, ok := d.closeTunnelIf(o.Name, func(x *tunnel) bool { return x == t }); !ok {
		res.Code, res.Message = protocol.RemoteErrInstanceMismatch, "that run of the connection is not the one open now"
		return res
	}
	// Closed on purpose from the console: unless-stopped leaves it closed
	// (CD-121), as it does after a close from the console's tunnel list.
	d.markStopped(o.Name, StoppedByServer)
	res.OK, res.InstanceID = true, m.InstanceID
	return res
}
