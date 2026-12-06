package server

import (
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/trust"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_hub.go is this node's half of Qalum Remote
// (DESIGN.qalum-remote.md §4–§6): the paired devices whose Remote channel is
// open here, the connection list each last reported, and the commands sent to
// them. remote_channel.go is the wire it runs on.
//
// All of it is memory (RM-032). A snapshot is what one channel said and dies
// with it; an operation is remembered for RemoteOpMemory and no longer. A
// server restart starts empty and the devices report again when they
// reconnect.
//
// One mutex guards the registry, and nothing holds it across network I/O
// (RM-023): a command is recorded under it and written after it is released,
// so a device whose socket is backed up slows its own commands and nobody
// else's.

// RemoteAuthenticator is what the Remote channel asks of the identity layer
// (identity.RemoteService).
type RemoteAuthenticator interface {
	IssueRemoteChallenge(ctx context.Context, deviceID string) ([]byte, time.Duration, error)
	AuthenticateRemote(ctx context.Context, deviceID string, nonce []byte, sig string) (*identity.RemoteDevice, error)
	ValidateRemote(ctx context.Context, deviceID string, pairingVersion int) error
	TouchRemote(ctx context.Context, deviceID string, at time.Time) error
}

// RemoteHubOptions configures the hub. Zero durations take the protocol's.
type RemoteHubOptions struct {
	Auth RemoteAuthenticator
	// SigningKey signs every command (RM-040) for Audience, the Control Host
	// as protocol.Audience gives it.
	SigningKey ed25519.PrivateKey
	Audience   string
	Logger     *slog.Logger
	// Audit records the channel's authentication outcomes, as the Control
	// Channel's are (AUD-006). Nil records nothing.
	Audit AuditRecorder
	// Trust resolves the address a channel came from behind a proxy, for the
	// audit record. Nil uses the transport peer.
	Trust *trust.Resolver

	PingInterval time.Duration // RM-022: protocol.RemotePingInterval
	IdleTimeout  time.Duration // RM-022: protocol.RemoteIdleTimeout
	CommandTTL   time.Duration // RM-040: protocol.RemoteCommandTTL
	// ResultGrace is how long past its expiry a command still waits for a
	// result before it is marked unknown: a device that ran it at the last
	// moment needs the round trip to say so.
	ResultGrace time.Duration
	OpMemory    time.Duration // RM-043: protocol.RemoteOpMemory
	MaxPending  int           // RM-023: protocol.RemoteMaxPendingOps
	// WriteTimeout bounds one message written to a device.
	WriteTimeout time.Duration
	// TouchEvery is how often an online device's last_seen_at is written. Its
	// only reader shows a time to the minute.
	TouchEvery time.Duration

	// OnFinish is told each operation that reached a state other than
	// pending: the device's result, or unknown. It runs after the registry is
	// unlocked, on the goroutine that settled the operation. The console
	// writes the remote_command audit record from it (RM-070).
	OnFinish func(identity.RemoteOp)
}

// RemoteHub is the registry of this node's Remote channels.
type RemoteHub struct {
	opts RemoteHubOptions
	// gen numbers accepted channels across the node. Strictly increasing, so
	// a later channel always carries a larger generation than the one it
	// replaced (RM-021).
	gen atomic.Int64

	mu      sync.Mutex
	devices map[string]*remoteEntry
	// finish is OnFinish, settable after construction (SetOnFinish).
	finish func(identity.RemoteOp)
}

// remoteEntry is one device: its open channel, if any, what that channel
// reported, and its recent operations.
type remoteEntry struct {
	conn     *remoteConn
	synced   bool
	seq      int64
	snapshot []protocol.RemoteConnection
	// manage is the snapshot's manage_connections: the owner lets this
	// server create, update and delete connections (RM-080).
	manage bool
	ops    map[string]*remoteOp
}

// remoteOp is an operation and the channel generation its command went out
// on, which is the only generation whose result it takes (RM-042).
type remoteOp struct {
	op        identity.RemoteOp
	gen       int64
	expiresAt time.Time
	done      chan struct{}
	closed    bool
}

// settle records a state other than pending and wakes whoever awaits it.
func (o *remoteOp) settle(state identity.RemoteOpState, code, message string, at time.Time) {
	o.op.State, o.op.Code, o.op.Message, o.op.FinishedAt = state, code, message, at
	if !o.closed {
		o.closed = true
		close(o.done)
	}
}

// NewRemoteHub builds a hub. It serves nothing until Handler is mounted.
func NewRemoteHub(opts RemoteHubOptions) *RemoteHub {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&opts.PingInterval, protocol.RemotePingInterval)
	def(&opts.IdleTimeout, protocol.RemoteIdleTimeout)
	def(&opts.CommandTTL, protocol.RemoteCommandTTL)
	def(&opts.ResultGrace, 5*time.Second)
	def(&opts.OpMemory, protocol.RemoteOpMemory)
	def(&opts.WriteTimeout, 10*time.Second)
	def(&opts.TouchEvery, time.Minute)
	if opts.MaxPending <= 0 {
		opts.MaxPending = protocol.RemoteMaxPendingOps
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &RemoteHub{opts: opts, devices: map[string]*remoteEntry{}, finish: opts.OnFinish}
}

// SetOnFinish replaces OnFinish. The console is built after the hub, and it
// is the console that records operations.
func (h *RemoteHub) SetOnFinish(f func(identity.RemoteOp)) {
	h.mu.Lock()
	h.finish = f
	h.mu.Unlock()
}

// notify hands settled operations to OnFinish. Never called with h.mu held.
func (h *RemoteHub) notify(ops []identity.RemoteOp) {
	h.mu.Lock()
	f := h.finish
	h.mu.Unlock()
	if f == nil {
		return
	}
	for _, op := range ops {
		f(op)
	}
}

func (h *RemoteHub) entryLocked(deviceID string) *remoteEntry {
	e := h.devices[deviceID]
	if e == nil {
		e = &remoteEntry{ops: map[string]*remoteOp{}}
		h.devices[deviceID] = e
	}
	return e
}

// --- channels coming and going ---

// attach makes c the device's channel. The channel it replaces is returned for
// the caller to close with 4001 (RM-021), and what that channel had pending
// becomes unknown: its result can no longer arrive.
func (h *RemoteHub) attach(c *remoteConn) (old *remoteConn, settled []identity.RemoteOp) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.entryLocked(c.deviceID)
	old = e.conn
	if old != nil {
		settled = h.dropLocked(e, old)
	}
	e.conn = c
	return old, settled
}

// detach forgets c if it is still the device's channel: its snapshot goes
// (RM-032) and what it had pending becomes unknown (RM-043). A channel already
// replaced or revoked is no longer the device's, and was dropped then.
func (h *RemoteHub) detach(c *remoteConn) []identity.RemoteOp {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.devices[c.deviceID]
	if e == nil || e.conn != c {
		return nil
	}
	return h.dropLocked(e, c)
}

// dropLocked takes c off its entry: nothing it reported stands, and nothing it
// was sent will be answered.
func (h *RemoteHub) dropLocked(e *remoteEntry, c *remoteConn) []identity.RemoteOp {
	if e.conn == c {
		e.conn, e.synced, e.seq, e.snapshot, e.manage = nil, false, 0, nil, false
	}
	now := time.Now().UTC()
	var settled []identity.RemoteOp
	for _, o := range e.ops {
		if o.gen == c.gen && o.op.State == identity.RemoteOpPending {
			o.settle(identity.RemoteOpUnknown, identity.RemoteOpCodeDisconnected,
				"the device's Remote channel closed before it reported a result", now)
			settled = append(settled, o.op)
		}
	}
	return settled
}

// Revoke tells the device online here that its pairing has ended, and closes
// its channel with 4003 (RM-002). The registry forgets the channel before
// anything is written, so no command can follow the revocation out.
func (h *RemoteHub) Revoke(deviceID, reason string) {
	h.mu.Lock()
	e := h.devices[deviceID]
	var c *remoteConn
	var settled []identity.RemoteOp
	if e != nil && e.conn != nil {
		c = e.conn
		settled = h.dropLocked(e, c)
	}
	h.mu.Unlock()
	h.notify(settled)
	if c != nil {
		c.revoke(reason)
	}
}

// revokeConn is Revoke for one particular channel, which may have been
// replaced in the meantime -- then it is closed and the device's newer
// channel is left to its own checks.
func (h *RemoteHub) revokeConn(c *remoteConn, reason string) {
	h.mu.Lock()
	var settled []identity.RemoteOp
	if e := h.devices[c.deviceID]; e != nil {
		settled = h.dropLocked(e, c)
	}
	h.mu.Unlock()
	h.notify(settled)
	c.revoke(reason)
}

// refuseConn closes a channel its pairing may no longer hold: revoked when the
// refusal ends the pairing, closed with 4004 when the pairing stands (a
// missing remote:enable, RM-002).
func (h *RemoteHub) refuseConn(c *remoteConn, refusal *identity.RemoteRefusal) {
	if !refusal.PairingKept {
		h.revokeConn(c, refusal.Reason)
		return
	}
	h.mu.Lock()
	var settled []identity.RemoteOp
	if e := h.devices[c.deviceID]; e != nil {
		settled = h.dropLocked(e, c)
	}
	h.mu.Unlock()
	h.notify(settled)
	c.refuse(refusal.Reason)
}

// Shutdown closes every channel as going away, so the devices reconnect to
// whichever node answers next.
func (h *RemoteHub) Shutdown() {
	h.mu.Lock()
	var conns []*remoteConn
	for _, e := range h.devices {
		if e.conn != nil {
			conns = append(conns, e.conn)
		}
	}
	h.mu.Unlock()
	for _, c := range conns {
		c.closeWith(remoteStatusGoingAway, "server shutting down")
	}
}

// --- what a channel reports ---

// snapshotOutcome is what became of one snapshot.
type snapshotOutcome int

const (
	snapshotStale snapshotOutcome = iota
	snapshotTaken
	snapshotInvalid
)

// snapshot applies RM-030. Only the device's current channel, at its own
// generation, with a sequence number past the last one, is heard; a snapshot
// that is heard replaces the list whole, and an invalid one leaves the device
// unsynced until the next valid one. valid is false when the message itself
// could not be read as a snapshot.
func (h *RemoteHub) snapshot(c *remoteConn, m protocol.RemoteMessage, valid bool) snapshotOutcome {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.devices[c.deviceID]
	if e == nil || e.conn != c || m.Generation != c.gen || m.Seq <= e.seq {
		return snapshotStale
	}
	e.seq = m.Seq
	if !valid || protocol.ValidateRemoteSnapshot(m.Connections) != nil {
		e.synced, e.snapshot, e.manage = false, nil, false
		return snapshotInvalid
	}
	e.synced, e.manage = true, m.ManageConnections
	e.snapshot = append([]protocol.RemoteConnection(nil), m.Connections...)
	return snapshotTaken
}

// result applies RM-042: a result counts only from the channel the command
// went out on, for an operation of this device that has no result yet. An
// operation marked unknown because its command expired still takes a late
// result from that same channel -- unknown means "not reported", not
// "failed".
func (h *RemoteHub) result(c *remoteConn, m protocol.RemoteMessage) (identity.RemoteOp, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.devices[c.deviceID]
	if e == nil || e.conn != c {
		return identity.RemoteOp{}, false
	}
	o := e.ops[m.OpID]
	if o == nil || o.gen != c.gen {
		return identity.RemoteOp{}, false
	}
	if o.op.State != identity.RemoteOpPending && o.op.State != identity.RemoteOpUnknown {
		return identity.RemoteOp{}, false
	}
	if len(m.Code) > protocol.RemoteMaxIDLen || len(m.InstanceID) > protocol.RemoteMaxIDLen ||
		len(m.PublicURL) > protocol.RemoteMaxFieldLen || len(m.Message) > protocol.RemoteMaxFieldLen {
		return identity.RemoteOp{}, false
	}
	state := identity.RemoteOpFailed
	if m.OK {
		state = identity.RemoteOpDone
	}
	o.op.InstanceID, o.op.PublicURL = m.InstanceID, m.PublicURL
	o.settle(state, m.Code, m.Message, time.Now().UTC())
	return o.op, true
}

// expire marks a command that outlived its expiry, unanswered, as unknown.
func (h *RemoteHub) expire(deviceID string, o *remoteOp) {
	h.mu.Lock()
	e := h.devices[deviceID]
	var settled []identity.RemoteOp
	if e != nil && e.ops[o.op.OpID] == o && o.op.State == identity.RemoteOpPending {
		o.settle(identity.RemoteOpUnknown, identity.RemoteOpCodeTimeout,
			"the device did not report a result before the command expired", time.Now().UTC())
		settled = append(settled, o.op)
	}
	h.mu.Unlock()
	h.notify(settled)
}

// --- what the console reads and asks ---

// State is one device as this node sees it.
func (h *RemoteHub) State(deviceID string) identity.RemoteLiveState {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.devices[deviceID]
	if e == nil || e.conn == nil {
		return identity.RemoteLiveState{}
	}
	st := identity.RemoteLiveState{
		Online: true, Synced: e.synced,
		Generation: e.conn.gen, ConnectedAt: e.conn.connectedAt,
	}
	if e.synced {
		st.Connections = append([]protocol.RemoteConnection(nil), e.snapshot...)
		st.ManageConnections = e.manage
	}
	return st
}

// Command sends one operation to a device (RM-040, RM-061) and returns it
// pending. The same op id again is the same operation, not a second command
// (RM-043).
//
// Everything that decides whether to send is checked under the lock against
// the channel that will carry the command: the device is online here and
// owned by c.OwnerID, its list is synced, the connection is in it at the
// version or instance the console showed, and fewer than MaxPending commands
// wait. The write happens after.
func (h *RemoteHub) Command(ctx context.Context, c identity.RemoteCommand) (*identity.RemoteOp, error) {
	configures := protocol.RemoteChangesConfig(c.Action)
	if !protocol.IsRemoteAction(c.Action) {
		return nil, errors.New("server: a Remote command is open, close, create, update or delete")
	}
	if (c.Action == protocol.RemoteCreate || c.Action == protocol.RemoteUpdate) &&
		(c.Settings == nil || protocol.ValidateRemoteSettings(*c.Settings) != nil) {
		return nil, errors.New("server: a create or update carries valid settings")
	}
	name := ""
	if c.Settings != nil {
		name = c.Settings.Name
	}
	now := time.Now().UTC()
	h.mu.Lock()
	e := h.devices[c.DeviceID]
	if e == nil || e.conn == nil || e.conn.principalID != c.OwnerID {
		h.mu.Unlock()
		return nil, identity.ErrRemoteOffline
	}
	h.pruneLocked(e, now)
	if o, ok := e.ops[c.OpID]; ok {
		op := o.op
		h.mu.Unlock()
		if op.Action != c.Action || op.ConnectionID != c.ConnectionID || op.OwnerID != c.OwnerID ||
			(c.Action == protocol.RemoteCreate && op.ConnectionName != name) {
			return nil, identity.ErrRemoteOpConflict
		}
		return &op, nil
	}
	if !e.synced {
		h.mu.Unlock()
		return nil, identity.ErrRemoteNotSynced
	}
	// The owner's switch, as the device last reported it (RM-080). The device
	// checks its own switch again; this saves sending what it would refuse.
	if configures && !e.manage {
		h.mu.Unlock()
		return nil, identity.ErrRemoteManageDisabled
	}
	var target *protocol.RemoteConnection
	for i := range e.snapshot {
		switch {
		case c.Action == protocol.RemoteCreate:
			if e.snapshot[i].Scope == protocol.RemoteScopeGlobal && e.snapshot[i].Name == name {
				h.mu.Unlock()
				return nil, identity.ErrRemoteConnectionExists
			}
		case e.snapshot[i].ID == c.ConnectionID:
			target = &e.snapshot[i]
		}
	}
	changed := target == nil && c.Action != protocol.RemoteCreate
	if target != nil {
		switch c.Action {
		case protocol.RemoteOpen:
			changed = target.Version != c.ConfigVersion
		case protocol.RemoteClose:
			// The instance the console showed is the one to close (RM-041):
			// a tunnel reopened since is not the one the person asked about.
			changed = target.State == protocol.RemoteStateClosed ||
				target.InstanceID == "" || target.InstanceID != c.InstanceID
		case protocol.RemoteUpdate, protocol.RemoteDelete:
			if target.Scope != protocol.RemoteScopeGlobal {
				h.mu.Unlock()
				return nil, identity.ErrRemoteNotEditable
			}
			// A rename is the device's to refuse (invalid), as the CLI's
			// and the daemon API's are.
			changed = target.Version != c.ConfigVersion
			name = target.Name
		}
	}
	if changed {
		h.mu.Unlock()
		return nil, identity.ErrRemoteConnectionChanged
	}
	pending := 0
	for _, o := range e.ops {
		if o.op.State == identity.RemoteOpPending {
			pending++
		}
	}
	if pending >= h.opts.MaxPending {
		h.mu.Unlock()
		return nil, identity.ErrRemoteBusy
	}
	conn := e.conn
	expires := now.Add(h.opts.CommandTTL)
	msg := protocol.RemoteMessage{
		T: protocol.RemoteCmd, OpID: c.OpID, Action: c.Action,
		DeviceID: c.DeviceID, PairingVersion: conn.pairingVersion,
		ConnectionID: c.ConnectionID,
		ExpiresAt:    expires.Format(time.RFC3339),
	}
	if target != nil {
		msg.ConfigVersion = target.Version
	}
	switch c.Action {
	case protocol.RemoteClose:
		msg.InstanceID = target.InstanceID
	case protocol.RemoteCreate, protocol.RemoteUpdate:
		s := *c.Settings
		msg.Settings = &s
	}
	o := &remoteOp{
		op: identity.RemoteOp{
			OpID: c.OpID, DeviceID: c.DeviceID, ConnectionID: c.ConnectionID, ConnectionName: name, Action: c.Action,
			OwnerID: c.OwnerID, OperatorID: c.OperatorID,
			State: identity.RemoteOpPending, InstanceID: msg.InstanceID, CreatedAt: now,
		},
		gen: conn.gen, expiresAt: expires, done: make(chan struct{}),
	}
	e.ops[c.OpID] = o
	op := o.op
	h.mu.Unlock()

	protocol.SignCommand(h.opts.SigningKey, h.opts.Audience, &msg)
	time.AfterFunc(h.opts.CommandTTL+h.opts.ResultGrace, func() { h.expire(c.DeviceID, o) })
	if err := conn.send(msg); err != nil {
		h.opts.Logger.Info("remote command not written", "device_id", c.DeviceID, "op_id", c.OpID, "error", err)
		h.mu.Lock()
		var settled []identity.RemoteOp
		if o.op.State == identity.RemoteOpPending {
			o.settle(identity.RemoteOpUnknown, identity.RemoteOpCodeSendFailed,
				"the command could not be written to the device's Remote channel", time.Now().UTC())
			settled = append(settled, o.op)
		}
		op = o.op
		h.mu.Unlock()
		h.notify(settled)
	}
	return &op, nil
}

// Op returns an operation of a device, or false when this node does not
// remember it (RM-043: ten minutes).
func (h *RemoteHub) Op(deviceID, opID string) (*identity.RemoteOp, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.devices[deviceID]
	if e == nil {
		return nil, false
	}
	h.pruneLocked(e, time.Now().UTC())
	o := e.ops[opID]
	if o == nil {
		return nil, false
	}
	op := o.op
	return &op, true
}

// Await waits until an operation is no longer pending, or ctx ends, and
// returns it as it then stands.
func (h *RemoteHub) Await(ctx context.Context, deviceID, opID string) (*identity.RemoteOp, bool) {
	h.mu.Lock()
	var done chan struct{}
	if e := h.devices[deviceID]; e != nil {
		if o := e.ops[opID]; o != nil {
			done = o.done
		}
	}
	h.mu.Unlock()
	if done == nil {
		return nil, false
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	return h.Op(deviceID, opID)
}

// pruneLocked forgets the operations older than OpMemory. A pending one is
// kept whatever its age; its expiry settles it first.
func (h *RemoteHub) pruneLocked(e *remoteEntry, now time.Time) {
	for id, o := range e.ops {
		if o.op.State != identity.RemoteOpPending && now.Sub(o.op.CreatedAt) > h.opts.OpMemory {
			delete(e.ops, id)
		}
	}
}

// Run sweeps the registry until ctx ends: operations past their memory, and
// devices with no channel and nothing left to remember. Without it the
// registry would hold every device that ever connected.
func (h *RemoteHub) Run(ctx context.Context) {
	every := h.opts.OpMemory / 10
	if every > time.Minute {
		every = time.Minute
	}
	if every < time.Second {
		every = time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.sweep(time.Now().UTC())
		}
	}
}

func (h *RemoteHub) sweep(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, e := range h.devices {
		h.pruneLocked(e, now)
		if e.conn == nil && len(e.ops) == 0 {
			delete(h.devices, id)
		}
	}
}
