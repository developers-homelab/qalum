package daemon

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_channel.go is the Remote channel to one server (RM-020..RM-023,
// RM-030, RM-044): opened by the daemon, kept open, reopened with backoff and
// jitter when it drops, and separate from every tunnel -- its own WebSocket,
// its own read loop -- so a tunnel moving a large file never stands between
// the owner and a close.

// remoteHandshakeTimeout bounds the challenge, the WebSocket handshake and
// the wait for hello. A server that takes longer is treated as down.
const remoteHandshakeTimeout = 30 * time.Second

// errRemoteRevoked ends a link for good: the server said the pairing is no
// longer accepted, and remoteManager.revoked has dealt with it.
var errRemoteRevoked = errors.New("remote: the pairing was revoked")

// remoteLink is Remote for one server, for as long as it is on.
type remoteLink struct {
	m      *remoteManager
	server string

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	// poke asks the snapshot to be looked at now; force (set before a poke)
	// asks for it to be sent even if nothing changed, after a command found
	// the console working from an old one (RM-041).
	poke  chan struct{}
	force atomic.Bool
	// cmds counts commands running in the background; slots bounds them
	// (RM-023): the server keeps at most RemoteMaxPendingOps for a device, so
	// more than that at once is a server misbehaving.
	cmds  sync.WaitGroup
	slots chan struct{}

	mu         sync.Mutex
	state      string
	since      time.Time
	lastErr    string
	generation int64
	lease      *time.Timer
	// ops is the op_ids carried out or refused after the signature checked,
	// with when they were first seen (RM-041: remembered 10 minutes).
	ops map[string]time.Time
}

func newRemoteLink(m *remoteManager, server string) *remoteLink {
	ctx, cancel := context.WithCancel(context.Background())
	return &remoteLink{
		m: m, server: server, ctx: ctx, cancel: cancel,
		done:  make(chan struct{}),
		poke:  make(chan struct{}, 1),
		slots: make(chan struct{}, protocol.RemoteMaxPendingOps),
		state: RemoteStateConnecting, since: time.Now(),
		ops: map[string]time.Time{},
	}
}

// kick asks for the snapshot to be looked at; force sends it even unchanged.
func (l *remoteLink) kick(force bool) {
	if force {
		l.force.Store(true)
	}
	select {
	case l.poke <- struct{}{}:
	default:
	}
}

func (l *remoteLink) status() (state, since, lastErr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state, l.since.UTC().Format(time.RFC3339), l.lastErr
}

func (l *remoteLink) setState(state, lastErr string) {
	l.mu.Lock()
	if l.state != state {
		l.state, l.since = state, time.Now()
	}
	l.lastErr = lastErr
	l.mu.Unlock()
}

// stop ends the link and waits for it, and for the commands it was running,
// so that whatever they opened is open by the time the caller closes it.
func (l *remoteLink) stop() {
	l.cancel()
	l.stopLease()
	select {
	case <-l.done:
	case <-time.After(10 * time.Second):
	}
	waited := make(chan struct{})
	go func() { l.cmds.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
	}
}

// startLease starts RM-044's clock when the channel goes down: if it is not
// back within the lease, the tunnels this server's Remote opened are closed.
// A failed reconnect does not restart the clock -- it runs from when the
// channel was lost.
func (l *remoteLink) startLease() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lease != nil {
		return
	}
	l.lease = time.AfterFunc(l.m.lease, func() {
		if l.ctx.Err() != nil {
			return
		}
		l.m.closeRemoteTunnels(l.server, nil)
	})
}

func (l *remoteLink) stopLease() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lease != nil {
		l.lease.Stop()
		l.lease = nil
	}
}

// remember records op as carried out and reports whether it was new. Entries
// older than RemoteOpMemory are forgotten; a command that old has expired
// and is refused for that before its op_id is looked at.
func (l *remoteLink) remember(op string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, at := range l.ops {
		if now.Sub(at) > protocol.RemoteOpMemory {
			delete(l.ops, id)
		}
	}
	if _, seen := l.ops[op]; seen {
		return false
	}
	l.ops[op] = now
	return true
}

// run keeps the channel open until the link is stopped or revoked.
func (l *remoteLink) run() {
	defer close(l.done)
	attempt := 0
	for {
		connected, err := l.session()
		if errors.Is(err, errRemoteRevoked) || l.ctx.Err() != nil {
			return
		}
		msg := "the Remote channel closed"
		if err != nil {
			msg = err.Error()
		}
		l.setState(RemoteStateRetrying, msg)
		l.startLease()
		if connected {
			// A new outage: CLI-002's backoff starts over.
			attempt = 0
		}
		wait := l.m.backoff(attempt)
		attempt++
		select {
		case <-l.ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// remoteRefusal is the server refusing the challenge or the handshake, in the
// words of RM-020.
type remoteRefusal struct {
	Status  int
	Code    string
	Message string
	// Challenge is a refusal of the challenge request rather than of the
	// handshake.
	Challenge bool
}

func (e *remoteRefusal) Error() string {
	switch {
	case e.Message != "":
		return fmt.Sprintf("the server refused the Remote channel (%d %s): %s", e.Status, e.Code, e.Message)
	case e.Code != "":
		return fmt.Sprintf("the server refused the Remote channel (%d %s)", e.Status, e.Code)
	}
	return fmt.Sprintf("the server refused the Remote channel (%d %s)", e.Status, http.StatusText(e.Status))
}

// revokes reports whether the refusal means the pairing will never be
// accepted again: revoked, or the device key it was made with revoked
// (RM-013). Anything else -- eligibility, a stale nonce -- is tried again.
//
// The server answers the challenge for an active pairing only, and the same
// 404 for every other id (RM-020) -- so a pairing revoked while this device
// was away is first heard of there, never at the handshake. A qalum 404
// (its JSON envelope, not a proxy's page) is that answer.
func (e *remoteRefusal) revokes() bool {
	return e.Code == "pairing_revoked" || e.Code == "device_key_revoked" ||
		(e.Challenge && e.Status == http.StatusNotFound && e.Code == "not_found")
}

func refusalFrom(status int, body io.Reader) *remoteRefusal {
	b, _ := io.ReadAll(io.LimitReader(body, 64<<10))
	var env struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(b, &env)
	return &remoteRefusal{Status: status, Code: env.Error, Message: env.Message}
}

// remoteSession is one accepted Remote connection: one generation (RM-021).
type remoteSession struct {
	l          *remoteLink
	conn       *websocket.Conn
	pairing    *remote.Pairing
	serverKey  ed25519.PublicKey
	audience   string
	generation int64
}

// session opens the channel and serves it until it ends. connected says it
// got as far as hello.
func (l *remoteLink) session() (connected bool, err error) {
	l.setState(RemoteStateConnecting, l.currentErr())
	cfg, err := config.Load()
	if err != nil {
		return false, err
	}
	srv, ok := cfg.Servers[l.server]
	if !ok {
		return false, fmt.Errorf("no server named %q in your qalum config", l.server)
	}
	p, err := remote.LoadPairing(credential.KeyDir(), srv.Host)
	if err != nil {
		return false, err
	}
	priv, serverKey, err := p.Keys()
	if err != nil {
		return false, err
	}
	audience := protocol.Audience(srv.Host)

	hctx, hcancel := context.WithTimeout(l.ctx, remoteHandshakeTimeout)
	defer hcancel()
	nonce, err := remoteChallenge(hctx, srv.Host, p.DeviceID)
	if err != nil {
		return false, l.refused(err)
	}
	raw, err := protocol.DecodeKey(nonce)
	if err != nil {
		return false, fmt.Errorf("the Remote challenge is not base64url: %w", err)
	}
	h := http.Header{}
	h.Set(protocol.HeaderRemoteDevice, p.DeviceID)
	h.Set(protocol.HeaderChallenge, nonce)
	h.Set(protocol.HeaderSignature, protocol.SignRemoteChallenge(priv, audience, p.DeviceID, raw))
	conn, resp, err := websocket.Dial(hctx, remoteURL(srv.Host, protocol.RemoteConnectPath, true),
		&websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return false, l.refused(refusalFrom(resp.StatusCode, resp.Body))
		}
		return false, err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(protocol.RemoteMaxMessageBytes)

	hello, err := readRemote(hctx, conn)
	if err != nil {
		return false, err
	}
	if hello.T != protocol.RemoteHello {
		return false, fmt.Errorf("the server opened the Remote channel with %q, not hello", hello.T)
	}
	// A hello for another device or pairing is a server confused about who
	// this is; nothing it sends after can be trusted to mean this machine.
	if hello.DeviceID != p.DeviceID || (hello.PairingVersion != 0 && hello.PairingVersion != p.PairingVersion) {
		_ = conn.Close(websocket.StatusPolicyViolation, "wrong device")
		return false, fmt.Errorf("the server greeted device %s (pairing %d); this machine is %s (pairing %d)",
			hello.DeviceID, hello.PairingVersion, p.DeviceID, p.PairingVersion)
	}
	hcancel()

	l.mu.Lock()
	l.generation = hello.Generation
	l.mu.Unlock()
	l.setState(RemoteStateConnected, "")
	l.stopLease()
	s := &remoteSession{l: l, conn: conn, pairing: p, serverKey: serverKey, audience: audience, generation: hello.Generation}
	return true, s.serve()
}

func (l *remoteLink) currentErr() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastErr
}

// refused turns a refusal that revokes the pairing into the end of the link.
func (l *remoteLink) refused(err error) error {
	var r *remoteRefusal
	if errors.As(err, &r) && r.revokes() {
		l.m.revoked(l, r.Code)
		return errRemoteRevoked
	}
	return err
}

// remoteChallenge asks the server for a nonce to sign (RM-020).
func remoteChallenge(ctx context.Context, host, deviceID string) (string, error) {
	body, _ := json.Marshal(map[string]string{"device_id": deviceID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, remoteURL(host, protocol.RemoteChallengePath, false), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		r := refusalFrom(resp.StatusCode, resp.Body)
		r.Challenge = true
		return "", r
	}
	var out struct {
		Nonce string `json:"nonce"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || out.Nonce == "" {
		return "", fmt.Errorf("the Remote challenge answer carries no nonce")
	}
	return out.Nonce, nil
}

// remoteURL is path on the server at host; ws makes it the WebSocket form.
func remoteURL(host, path string, ws bool) string {
	base := strings.TrimRight(strings.TrimSpace(host), "/")
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	if ws {
		base = strings.Replace(base, "https://", "wss://", 1)
		base = strings.Replace(base, "http://", "ws://", 1)
	}
	return base + path
}

func readRemote(ctx context.Context, conn *websocket.Conn) (protocol.RemoteMessage, error) {
	var m protocol.RemoteMessage
	typ, b, err := conn.Read(ctx)
	if err != nil {
		return m, err
	}
	if typ != websocket.MessageText {
		return m, errors.New("the server sent a binary Remote message")
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("the server sent a Remote message that is not JSON: %w", err)
	}
	return m, nil
}

func (s *remoteSession) write(m protocol.RemoteMessage) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.l.ctx, 10*time.Second)
	defer cancel()
	return s.conn.Write(ctx, websocket.MessageText, b)
}

// serve runs the session: a snapshot now and on every change, pings, and the
// commands the server sends, until the connection ends.
func (s *remoteSession) serve() error {
	sctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Remote off closes the channel with a proper close frame (RM-053): the
	// server clears the device's list at once rather than at its timeout.
	go func() {
		select {
		case <-s.l.ctx.Done():
			_ = s.conn.Close(websocket.StatusNormalClosure, "remote off")
		case <-sctx.Done():
		}
	}()
	go s.ping(sctx)
	go s.sync(sctx)

	for {
		m, err := readRemote(sctx, s.conn)
		if err != nil {
			if websocket.CloseStatus(err) == protocol.RemoteCloseRevoked {
				reason := "closed as revoked"
				var ce websocket.CloseError
				if errors.As(err, &ce) && strings.TrimSpace(ce.Reason) != "" {
					reason = strings.TrimSpace(ce.Reason)
				}
				s.l.m.revoked(s.l, reason)
				return errRemoteRevoked
			}
			return err
		}
		switch m.T {
		case protocol.RemoteCmd:
			s.dispatch(m)
		case protocol.RemoteRevoke:
			reason := m.Reason
			if reason == "" {
				reason = "revoked"
			}
			s.l.m.revoked(s.l, reason)
			_ = s.conn.Close(websocket.StatusNormalClosure, "revoked")
			return errRemoteRevoked
		}
		// Anything else is a message a newer server sends that this daemon
		// does not know; it is not a reason to drop the channel.
	}
}

// ping sends RM-022's ping every RemotePingInterval. A server that does not
// answer within RemoteIdleTimeout is gone, and the channel is dropped so it
// can be reopened.
func (s *remoteSession) ping(ctx context.Context) {
	tk := time.NewTicker(protocol.RemotePingInterval)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			pctx, cancel := context.WithTimeout(ctx, protocol.RemoteIdleTimeout)
			err := s.conn.Ping(pctx)
			cancel()
			if err != nil && ctx.Err() == nil {
				_ = s.conn.CloseNow()
				return
			}
		}
	}
}

// sync reports the snapshot: whole, at once, and again whenever it changes
// (RM-030). It is looked at on every tunnel change and on a timer, the timer
// being what notices a config file edited by hand.
func (s *remoteSession) sync(ctx context.Context) {
	tk := time.NewTicker(s.l.m.poll)
	defer tk.Stop()
	var seq int64
	var last []byte
	send := func(force bool) bool {
		conns, manage := s.l.snapshot()
		b, _ := json.Marshal(struct {
			C []protocol.RemoteConnection
			M bool
		}{conns, manage})
		if !force && bytes.Equal(b, last) {
			return true
		}
		seq++
		if err := s.write(protocol.RemoteMessage{T: protocol.RemoteSnapshot,
			Generation: s.generation, Seq: seq, Connections: conns, ManageConnections: manage}); err != nil {
			_ = s.conn.CloseNow()
			return false
		}
		last = b
		return true
	}
	s.l.force.Store(false)
	if !send(true) {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			s.l.reap()
		case <-s.l.poke:
		}
		if !send(s.l.force.Swap(false)) {
			return
		}
	}
}

// reap closes the tunnels this server's Remote opened for a connection it may
// no longer operate -- excluded (`remote disallow`), removed from its config,
// or a local config connection whose target changed: what may no longer be
// operated remotely is not left open on the strength of having been.
func (l *remoteLink) reap() {
	f, err := remote.Load()
	if err != nil {
		return
	}
	still := map[string]bool{}
	for _, o := range f.OperableFor(l.server) {
		still[o.ID] = true
	}
	l.m.closeRemoteTunnels(l.server, func(id string) bool { return still[id] })
}

// snapshot is the list RM-030 reports: every connection this server's Remote
// may operate (remote.OperableFor), as its config says it is now, with its
// tunnel's state. One the snapshot's bounds refuse is left out. A connection
// of the user config carries its settings, for the console's edit form, and
// manage is the owner's switch for this server (RM-080, RM-082).
func (l *remoteLink) snapshot() (conns []protocol.RemoteConnection, manage bool) {
	out := []protocol.RemoteConnection{}
	f, err := remote.Load()
	if err != nil {
		return out, false
	}
	seen := map[string]bool{}
	for _, o := range f.OperableFor(l.server) {
		if len(out) == protocol.RemoteMaxConnections {
			break
		}
		if seen[o.ID] {
			continue
		}
		c := protocol.RemoteConnection{
			ID: o.ID, Name: o.Name, Scope: o.Scope, Dir: o.DirLabel(), Version: o.Version(),
			Target: o.Target(), Prefix: o.Connection.App, State: protocol.RemoteStateClosed,
		}
		if o.Scope == protocol.RemoteScopeGlobal {
			c.Settings = remoteSettingsOf(o.Name, o.Connection)
		}
		if t := l.m.d.tunnelFor(o); t != nil {
			info := t.info()
			switch info.State {
			case StateConnected:
				c.State, c.PublicURL = protocol.RemoteStateRunning, info.Public
			case StateConnecting, StateReconnecting:
				c.State = protocol.RemoteStateStarting
			}
			if c.State != protocol.RemoteStateClosed {
				c.Origin, c.InstanceID = info.Origin, info.InstanceID
			}
		}
		if protocol.ValidateRemoteSnapshot([]protocol.RemoteConnection{c}) != nil {
			continue
		}
		seen[o.ID] = true
		out = append(out, c)
	}
	return out, f.Manages(l.server)
}

// tunnelFor is the tunnel that is o's connection running, if one is. A
// remote-opened one belongs to the connection it was opened for. One opened
// on this machine belongs to o when it opens what o's connection describes:
// two local configs' `web` share a tunnel name (the daemon keys tunnels by name),
// and the one running is the one whose settings it carries.
func (d *Daemon) tunnelFor(o remote.Operable) *tunnel {
	d.mu.Lock()
	t := d.tunnels[o.Name]
	d.mu.Unlock()
	// A stack's tunnel is no connection Remote may operate (ST-031): it is
	// left out of the snapshot, and no Remote close reaches it.
	if t == nil || t.spec.Stack != "" {
		return nil
	}
	if t.origin == OriginRemote {
		if t.spec.RemoteID == o.ID {
			return t
		}
		return nil
	}
	r, c := o.Resolved, o.Connection
	if t.spec.Server == r.Settings.Server && t.spec.App == c.App && t.spec.ServicePort == c.ServicePort &&
		remote.TargetHost(config.ConnectionEntry{ServiceHost: t.spec.ServiceHost}) == remote.TargetHost(c) &&
		orDefault(t.spec.ServiceProtocol, "http") == orDefault(c.ServiceProtocol, "http") {
		return t
	}
	return nil
}
