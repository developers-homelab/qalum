package application

import (
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// HubOptions tunes the in-memory Remote command hub (RM-021..RM-082).
type HubOptions struct {
	SigningKey  ed25519.PrivateKey
	Audience    string
	CommandTTL  time.Duration
	ResultGrace time.Duration
	OpMemory    time.Duration
	MaxPending  int
	Clock       func() time.Time
	Events      *foundation.EventBus
	Access      accesscontracts.AccessService
	Logger      *slog.Logger
}

type liveConn struct {
	deviceID       string
	principalID    string
	pairingVersion int
	gen            int64
	connectedAt    time.Time
	handle         contracts.RemoteChannelHandle
}

type remoteEntry struct {
	conn     *liveConn
	synced   bool
	seq      int64
	snapshot []protocol.RemoteConnection
	manage   bool
	ops      map[string]*remoteOp
}

type remoteOp struct {
	op        contracts.RemoteOp
	gen       int64
	expiresAt time.Time
	done      chan struct{}
	closed    bool
}

func (o *remoteOp) settle(state contracts.RemoteOpState, code, message string, at time.Time) {
	o.op.State = state
	o.op.Code = code
	o.op.Message = message
	o.op.FinishedAt = at
	if !o.closed {
		o.closed = true
		close(o.done)
	}
}

// Hub is the pure in-memory registry of live Remote channels, snapshots, and
// signed command operations (RM-032: all ephemeral, rebuilt on reconnect).
type Hub struct {
	opts   HubOptions
	now    func() time.Time
	genSeq atomic.Int64

	mu      sync.Mutex
	devices map[string]*remoteEntry
}

// NewHub constructs an in-memory Remote Hub.
func NewHub(opts HubOptions) *Hub {
	if opts.CommandTTL <= 0 {
		opts.CommandTTL = protocol.RemoteCommandTTL
	}
	if opts.ResultGrace <= 0 {
		opts.ResultGrace = 5 * time.Second
	}
	if opts.OpMemory <= 0 {
		opts.OpMemory = protocol.RemoteOpMemory
	}
	if opts.MaxPending <= 0 {
		opts.MaxPending = protocol.RemoteMaxPendingOps
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &Hub{
		opts:    opts,
		now:     clock,
		devices: map[string]*remoteEntry{},
	}
}

func (h *Hub) entryLocked(deviceID string) *remoteEntry {
	e := h.devices[deviceID]
	if e == nil {
		e = &remoteEntry{ops: map[string]*remoteOp{}}
		h.devices[deviceID] = e
	}
	return e
}

func (h *Hub) dropLocked(e *remoteEntry, c *liveConn) []contracts.RemoteOp {
	if e.conn == c {
		e.conn = nil
		e.synced = false
		e.seq = 0
		e.snapshot = nil
		e.manage = false
	}
	now := h.now()
	var settled []contracts.RemoteOp
	for _, o := range e.ops {
		if o.gen == c.gen && o.op.State == contracts.RemoteOpPending {
			o.settle(contracts.RemoteOpUnknown, contracts.RemoteOpCodeDisconnected,
				"the device's Remote channel closed before it reported a result", now)
			settled = append(settled, o.op)
		}
	}
	return settled
}

func (h *Hub) notifyFinished(ops []contracts.RemoteOp) {
	for _, op := range ops {
		if h.opts.Events != nil {
			foundation.Publish(h.opts.Events, context.Background(), contracts.RemoteCommandFinishedEvent{Op: op})
		}
		if h.opts.Access != nil {
			auditCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			detail := map[string]any{
				"actor_id":      op.OperatorID,
				"owner_id":      op.OwnerID,
				"device_id":     op.DeviceID,
				"op_id":         op.OpID,
				"action":        op.Action,
				"connection_id": op.ConnectionID,
				"state":         string(op.State),
			}
			if op.ConnectionName != "" {
				detail["connection_name"] = op.ConnectionName
			}
			if op.Code != "" {
				detail["code"] = op.Code
			}
			if op.PublicURL != "" {
				detail["public_url"] = op.PublicURL
			}
			_ = h.opts.Access.RecordAudit(auditCtx, op.OwnerID, op.DeviceID, "remote_command", detail)
			cancel()
		}
	}
}

// Attach registers handle as the device's active Remote channel, returning its
// strictly increasing generation (RM-021) and replacing any prior channel with 4001.
func (h *Hub) Attach(deviceID, principalID string, pairingVersion int, handle contracts.RemoteChannelHandle) int64 {
	gen := h.genSeq.Add(1)
	c := &liveConn{
		deviceID:       deviceID,
		principalID:    principalID,
		pairingVersion: pairingVersion,
		gen:            gen,
		connectedAt:    h.now(),
		handle:         handle,
	}
	h.mu.Lock()
	e := h.entryLocked(deviceID)
	old := e.conn
	var settled []contracts.RemoteOp
	if old != nil {
		settled = h.dropLocked(e, old)
	}
	e.conn = c
	h.mu.Unlock()

	h.notifyFinished(settled)
	if old != nil && old.handle != nil {
		old.handle.Replace()
	}
	return gen
}

// Detach forgets a channel when its wire loop exits (if not already replaced).
func (h *Hub) Detach(deviceID string, gen int64) {
	h.mu.Lock()
	var settled []contracts.RemoteOp
	if e := h.devices[deviceID]; e != nil && e.conn != nil && e.conn.gen == gen {
		settled = h.dropLocked(e, e.conn)
	}
	h.mu.Unlock()
	h.notifyFinished(settled)
}

// ApplySnapshot applies RM-030: checks active connection, exact Generation echo,
// strictly increasing Seq, and protocol snapshot validation.
func (h *Hub) ApplySnapshot(deviceID string, gen int64, msg protocol.RemoteMessage, valid bool) contracts.SnapshotOutcome {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.devices[deviceID]
	if e == nil || e.conn == nil || e.conn.gen != gen || msg.Generation != gen || msg.Seq <= e.seq {
		return contracts.SnapshotStale
	}
	e.seq = msg.Seq
	if !valid || protocol.ValidateRemoteSnapshot(msg.Connections) != nil {
		e.synced = false
		e.snapshot = nil
		e.manage = false
		return contracts.SnapshotInvalid
	}
	e.synced = true
	e.manage = msg.ManageConnections
	e.snapshot = append([]protocol.RemoteConnection(nil), msg.Connections...)
	return contracts.SnapshotTaken
}

// ApplyResult settles a command from the same channel generation (RM-042).
func (h *Hub) ApplyResult(deviceID string, gen int64, msg protocol.RemoteMessage) (contracts.RemoteOp, bool) {
	h.mu.Lock()
	e := h.devices[deviceID]
	if e == nil || e.conn == nil || e.conn.gen != gen {
		h.mu.Unlock()
		return contracts.RemoteOp{}, false
	}
	o := e.ops[msg.OpID]
	if o == nil || o.gen != gen {
		h.mu.Unlock()
		return contracts.RemoteOp{}, false
	}
	if o.op.State != contracts.RemoteOpPending && o.op.State != contracts.RemoteOpUnknown {
		h.mu.Unlock()
		return contracts.RemoteOp{}, false
	}
	if len(msg.Code) > protocol.RemoteMaxIDLen || len(msg.InstanceID) > protocol.RemoteMaxIDLen ||
		len(msg.PublicURL) > protocol.RemoteMaxFieldLen || len(msg.Message) > protocol.RemoteMaxFieldLen {
		h.mu.Unlock()
		return contracts.RemoteOp{}, false
	}
	state := contracts.RemoteOpFailed
	if msg.OK {
		state = contracts.RemoteOpDone
	}
	o.op.InstanceID = msg.InstanceID
	o.op.PublicURL = msg.PublicURL
	o.settle(state, msg.Code, msg.Message, h.now())
	op := o.op
	h.mu.Unlock()

	h.notifyFinished([]contracts.RemoteOp{op})
	return op, true
}

// RevokeChannel sends revoke + closes the device's current Remote channel (RM-002).
func (h *Hub) RevokeChannel(deviceID, reason string) {
	h.mu.Lock()
	e := h.devices[deviceID]
	var c *liveConn
	var settled []contracts.RemoteOp
	if e != nil && e.conn != nil {
		c = e.conn
		settled = h.dropLocked(e, c)
	}
	h.mu.Unlock()
	h.notifyFinished(settled)
	if c != nil && c.handle != nil {
		c.handle.Revoke(reason)
	}
}

// RevokeConn revokes a specific generation channel.
func (h *Hub) RevokeConn(deviceID string, gen int64, reason string) {
	h.mu.Lock()
	var c *liveConn
	var settled []contracts.RemoteOp
	if e := h.devices[deviceID]; e != nil && e.conn != nil && e.conn.gen == gen {
		c = e.conn
		settled = h.dropLocked(e, c)
	}
	h.mu.Unlock()
	h.notifyFinished(settled)
	if c != nil && c.handle != nil {
		c.handle.Revoke(reason)
	}
}

// RefuseConn handles a live validation refusal (4003 revoke vs 4004 pairing kept).
func (h *Hub) RefuseConn(deviceID string, gen int64, refusal *contracts.RemoteRefusal) {
	if refusal == nil {
		return
	}
	if !refusal.PairingKept {
		h.RevokeConn(deviceID, gen, refusal.Reason)
		return
	}
	h.mu.Lock()
	var c *liveConn
	var settled []contracts.RemoteOp
	if e := h.devices[deviceID]; e != nil && e.conn != nil && e.conn.gen == gen {
		c = e.conn
		settled = h.dropLocked(e, c)
	}
	h.mu.Unlock()
	h.notifyFinished(settled)
	if c != nil && c.handle != nil {
		c.handle.Refuse(refusal.Reason)
	}
}

// Shutdown closes every online Remote channel with Going Away so devices reconnect.
func (h *Hub) Shutdown() {
	h.mu.Lock()
	var conns []*liveConn
	for _, e := range h.devices {
		if e.conn != nil {
			conns = append(conns, e.conn)
		}
	}
	h.mu.Unlock()
	for _, c := range conns {
		if c.handle != nil {
			c.handle.CloseGoingAway("server shutting down")
		}
	}
}

// State returns one device's live state on this node.
func (h *Hub) State(deviceID string) contracts.RemoteLiveState {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.devices[deviceID]
	if e == nil || e.conn == nil {
		return contracts.RemoteLiveState{}
	}
	st := contracts.RemoteLiveState{
		Online:      true,
		Synced:      e.synced,
		Generation:  e.conn.gen,
		ConnectedAt: e.conn.connectedAt,
	}
	if e.synced {
		st.Connections = append([]protocol.RemoteConnection(nil), e.snapshot...)
		st.ManageConnections = e.manage
	}
	return st
}

// Command validates, signs (RM-040), and dispatches one Remote command.
func (h *Hub) Command(_ context.Context, c contracts.RemoteCommand) (*contracts.RemoteOp, error) {
	configures := protocol.RemoteChangesConfig(c.Action)
	if !protocol.IsRemoteAction(c.Action) {
		return nil, errors.New("remote: command action must be open, close, create, update or delete")
	}
	if (c.Action == protocol.RemoteCreate || c.Action == protocol.RemoteUpdate) &&
		(c.Settings == nil || protocol.ValidateRemoteSettings(*c.Settings) != nil) {
		return nil, errors.New("remote: create or update requires valid settings")
	}
	name := ""
	if c.Settings != nil {
		name = c.Settings.Name
	}
	now := h.now()

	h.mu.Lock()
	e := h.devices[c.DeviceID]
	if e == nil || e.conn == nil || e.conn.principalID != c.OwnerID {
		h.mu.Unlock()
		return nil, contracts.ErrRemoteOffline
	}
	h.pruneLocked(e, now)
	if o, ok := e.ops[c.OpID]; ok {
		op := o.op
		h.mu.Unlock()
		if op.Action != c.Action || op.ConnectionID != c.ConnectionID || op.OwnerID != c.OwnerID ||
			(c.Action == protocol.RemoteCreate && op.ConnectionName != name) {
			return nil, contracts.ErrRemoteOpConflict
		}
		return &op, nil
	}
	if !e.synced {
		h.mu.Unlock()
		return nil, contracts.ErrRemoteNotSynced
	}
	if configures && !e.manage {
		h.mu.Unlock()
		return nil, contracts.ErrRemoteManageDisabled
	}

	var target *protocol.RemoteConnection
	for i := range e.snapshot {
		switch {
		case c.Action == protocol.RemoteCreate:
			if e.snapshot[i].Scope == protocol.RemoteScopeGlobal && e.snapshot[i].Name == name {
				h.mu.Unlock()
				return nil, contracts.ErrRemoteConnectionExists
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
			changed = target.State == protocol.RemoteStateClosed ||
				target.InstanceID == "" || target.InstanceID != c.InstanceID
		case protocol.RemoteUpdate, protocol.RemoteDelete:
			if target.Scope != protocol.RemoteScopeGlobal {
				h.mu.Unlock()
				return nil, contracts.ErrRemoteNotEditable
			}
			changed = target.Version != c.ConfigVersion
			name = target.Name
		}
	}
	if changed {
		h.mu.Unlock()
		return nil, contracts.ErrRemoteConnectionChanged
	}

	pending := 0
	for _, o := range e.ops {
		if o.op.State == contracts.RemoteOpPending {
			pending++
		}
	}
	if pending >= h.opts.MaxPending {
		h.mu.Unlock()
		return nil, contracts.ErrRemoteBusy
	}

	conn := e.conn
	expires := now.Add(h.opts.CommandTTL)
	msg := protocol.RemoteMessage{
		T:              protocol.RemoteCmd,
		OpID:           c.OpID,
		Action:         c.Action,
		DeviceID:       c.DeviceID,
		PairingVersion: conn.pairingVersion,
		ConnectionID:   c.ConnectionID,
		ExpiresAt:      expires.Format(time.RFC3339),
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
		op: contracts.RemoteOp{
			OpID:           c.OpID,
			DeviceID:       c.DeviceID,
			ConnectionID:   c.ConnectionID,
			ConnectionName: name,
			Action:         c.Action,
			OwnerID:        c.OwnerID,
			OperatorID:     c.OperatorID,
			State:          contracts.RemoteOpPending,
			InstanceID:     msg.InstanceID,
			CreatedAt:      now,
		},
		gen:       conn.gen,
		expiresAt: expires,
		done:      make(chan struct{}),
	}
	e.ops[c.OpID] = o
	op := o.op
	h.mu.Unlock()

	protocol.SignCommand(h.opts.SigningKey, h.opts.Audience, &msg)
	time.AfterFunc(h.opts.CommandTTL+h.opts.ResultGrace, func() { h.expire(c.DeviceID, o) })

	if err := conn.handle.Send(msg); err != nil {
		h.opts.Logger.Info("remote command not written", "device_id", c.DeviceID, "op_id", c.OpID, "error", err)
		h.mu.Lock()
		var settled []contracts.RemoteOp
		if o.op.State == contracts.RemoteOpPending {
			o.settle(contracts.RemoteOpUnknown, contracts.RemoteOpCodeSendFailed,
				"the command could not be written to the device's Remote channel", h.now())
			settled = append(settled, o.op)
		}
		op = o.op
		h.mu.Unlock()
		h.notifyFinished(settled)
	}
	return &op, nil
}

func (h *Hub) expire(deviceID string, o *remoteOp) {
	h.mu.Lock()
	e := h.devices[deviceID]
	var settled []contracts.RemoteOp
	if e != nil && e.ops[o.op.OpID] == o && o.op.State == contracts.RemoteOpPending {
		o.settle(contracts.RemoteOpUnknown, contracts.RemoteOpCodeTimeout,
			"the device did not report a result before the command expired", h.now())
		settled = append(settled, o.op)
	}
	h.mu.Unlock()
	h.notifyFinished(settled)
}

// Op retrieves a remembered operation for deviceID (RM-043).
func (h *Hub) Op(deviceID, opID string) (*contracts.RemoteOp, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.devices[deviceID]
	if e == nil {
		return nil, false
	}
	h.pruneLocked(e, h.now())
	o := e.ops[opID]
	if o == nil {
		return nil, false
	}
	op := o.op
	return &op, true
}

// Await blocks until opID settles or ctx cancels.
func (h *Hub) Await(ctx context.Context, deviceID, opID string) (*contracts.RemoteOp, bool) {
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

func (h *Hub) pruneLocked(e *remoteEntry, now time.Time) {
	for id, o := range e.ops {
		if o.op.State != contracts.RemoteOpPending && now.Sub(o.op.CreatedAt) > h.opts.OpMemory {
			delete(e.ops, id)
		}
	}
}

// StartSweep runs periodic memory cleanup until ctx cancels.
func (h *Hub) StartSweep(ctx context.Context) {
	every := h.opts.OpMemory / 10
	if every > time.Minute {
		every = time.Minute
	}
	if every < time.Second {
		every = time.Second
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.Sweep(h.now())
			}
		}
	}()
}

// Sweep prunes expired ops and idle device entries.
func (h *Hub) Sweep(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, e := range h.devices {
		h.pruneLocked(e, now)
		if e.conn == nil && len(e.ops) == 0 {
			delete(h.devices, id)
		}
	}
}

var _ contracts.RemoteCommandPort = (*Hub)(nil)
