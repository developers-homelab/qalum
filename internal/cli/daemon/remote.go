package daemon

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote.go is Qalum Remote on the daemon's side (DESIGN.qalum-remote.md
// §4-§7): which servers Remote is on for, and the API that turns it on and
// off (RM-054). The channel to each server is remote_channel.go, and what a
// command is checked against before it runs is remote_commands.go.
//
// Remote is per server and remembered across daemon runs by the server's
// saved name (RM-051). While it is on for any server, the daemon stands by
// even with no tunnel open: being reachable is the point.

// RemoteStatus is one server's Remote, as `GET /remote` reports it.
type RemoteStatus struct {
	Server string `json:"server"`
	// Enabled says Remote is on for the server in this daemon.
	Enabled bool `json:"enabled"`
	// Paired says this machine holds a pairing with the server (RM-012), and
	// DeviceID is the device it is there.
	Paired   bool   `json:"paired"`
	DeviceID string `json:"device_id,omitempty"`
	// State is RemoteStateOff, Connecting, Connected or Retrying, and Since
	// when it became that.
	State string `json:"state"`
	Since string `json:"since,omitempty"`
	// LastError is why the channel is not connected, or why Remote ended on
	// its own (the pairing was revoked).
	LastError string `json:"last_error,omitempty"`
	// ManageConnections says the server's console may add, change and remove
	// connections of the user config on this machine (`remote manage on`,
	// RM-080). Off unless the owner turned it on.
	ManageConnections bool `json:"manage_connections"`
}

// RemoteRequest is the body of `PUT /remote/{server}`: either field, or both.
// One left out keeps its value -- a client that sends only {enabled}, as the
// CLI does, never turns the owner's manage_connections off.
type RemoteRequest struct {
	Enabled           *bool `json:"enabled"`
	ManageConnections *bool `json:"manage_connections,omitempty"`
}

// Values of RemoteStatus.State.
const (
	RemoteStateOff        = "off"
	RemoteStateConnecting = "connecting"
	RemoteStateConnected  = "connected"
	RemoteStateRetrying   = "retrying"
	// RemoteStateNotRunning is never answered by a daemon: it is what a
	// client reports for a server Remote is on for while no daemon runs.
	RemoteStateNotRunning = "not_running"
)

// ErrorNotPaired: Remote cannot be turned on for a server this machine is not
// paired with; `qalum remote on` pairs first (RM-051).
const ErrorNotPaired = "not_paired"

// remoteManager holds the channel to each server Remote is on for.
type remoteManager struct {
	d        *Daemon
	lease    time.Duration
	poll     time.Duration
	backoff  func(int) time.Duration
	pairPoll time.Duration
	// policyMu serializes daemon API updates to the user-global exclusions.
	policyMu sync.Mutex

	mu    sync.Mutex
	links map[string]*remoteLink
	// ended keeps why a server's Remote ended on its own -- a revoked
	// pairing -- after its link is gone, so `remote status` can say.
	ended map[string]string
	// pairings are in-flight pairing flows, keyed by server audience so two
	// saved aliases cannot replace the same pairing concurrently.
	pairings map[string]bool
}

func newRemoteManager(d *Daemon, cfg Config) *remoteManager {
	m := &remoteManager{
		d: d, lease: cfg.RemoteLease, poll: cfg.RemotePoll, backoff: cfg.RemoteBackoff,
		links: map[string]*remoteLink{}, ended: map[string]string{}, pairings: map[string]bool{}, pairPoll: cfg.RemotePairPoll,
	}
	if m.lease <= 0 {
		m.lease = protocol.RemoteLeaseTTL
	}
	if m.poll <= 0 {
		// Often enough that a hand edit of a config file reaches the console
		// before the owner has switched windows (RM-030), seldom enough to
		// cost nothing: a few small files are read and compared.
		m.poll = 3 * time.Second
	}
	if m.backoff == nil {
		m.backoff = backoffFor
	}
	if m.pairPoll <= 0 {
		m.pairPoll = 2 * time.Second
	}
	return m
}

// anyEnabled reports whether Remote is on for any server, which keeps the
// daemon from its idle shutdown (RM-051).
func (m *remoteManager) anyEnabled() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.links) > 0
}

// enabled reports whether Remote is on for server.
func (m *remoteManager) enabled(server string, l *remoteLink) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.links[server] == l
}

// changed tells every channel that something its snapshot reports may have
// changed, so it looks now rather than at its next poll.
func (m *remoteManager) changed() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.links {
		l.kick(false)
	}
}

// restore turns Remote back on for every server the state file says it was on
// for, by the server's saved name (RM-051). One that can no longer be turned
// on -- the server was removed, the pairing deleted -- stays off and says why.
func (m *remoteManager) restore() {
	names := make([]string, 0)
	for name, on := range SavedRemote() {
		if on {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if e := m.enable(name); e != nil {
			m.mu.Lock()
			m.ended[name] = e.Message
			m.mu.Unlock()
		}
	}
}

// enable turns Remote on for server: it must be one of the user's saved
// servers, and this machine must be paired with it.
func (m *remoteManager) enable(server string) *APIError {
	cfg, err := config.Load()
	if err != nil {
		return configError(err)
	}
	srv, ok := cfg.Servers[server]
	if !ok {
		return &APIError{StatusCode: http.StatusNotFound,
			Message: fmt.Sprintf("no server named %q in your qalum config", server),
			Code:    ErrorServerNotFound, ExitCode: exitcode.UsageConfigError}
	}
	keyID, keyError := credential.StoredKey(credential.KeyDir(), server)
	_, paired := validRemotePairing(credential.KeyDir(), srv.Host, keyID)
	if keyError != nil || !paired {
		msg := fmt.Sprintf("this machine is not paired with %q; run qalum remote on --server %s", server, server)
		return &APIError{StatusCode: http.StatusUnprocessableEntity, Message: msg,
			Code: ErrorNotPaired, ExitCode: exitcode.UsageConfigError}
	}
	m.mu.Lock()
	if _, on := m.links[server]; !on {
		l := newRemoteLink(m, server)
		m.links[server] = l
		delete(m.ended, server)
		go l.run()
	}
	m.mu.Unlock()
	if err := m.d.setRemoteState(server, true); err != nil {
		return stateError(err)
	}
	m.d.armIdle()
	return nil
}

// stateError is the state file failing to be written: Remote is on or off in
// this daemon, and would not be after a restart.
func stateError(err error) *APIError {
	return &APIError{StatusCode: http.StatusInternalServerError,
		Message: "the daemon state file could not be written: " + err.Error(),
		Code:    ErrorConfig, ExitCode: exitcode.UsageConfigError}
}

// disable turns Remote off for server, there and then (RM-053): the channel is
// closed, and so is every tunnel it opened. Tunnels opened on this machine are
// left alone, and the pairing is kept.
func (m *remoteManager) disable(server string) error {
	m.mu.Lock()
	l := m.links[server]
	delete(m.links, server)
	delete(m.ended, server)
	m.mu.Unlock()
	if l != nil {
		l.stop()
	}
	m.closeRemoteTunnels(server, nil)
	err := m.d.setRemoteState(server, false)
	m.d.armIdle()
	return err
}

// shutdown closes every channel as the daemon stops. It changes nothing on
// disk: Remote stays on in the state file, and the next daemon restores it.
func (m *remoteManager) shutdown() {
	m.mu.Lock()
	links := make([]*remoteLink, 0, len(m.links))
	for _, l := range m.links {
		links = append(links, l)
	}
	m.links = map[string]*remoteLink{}
	m.mu.Unlock()
	for _, l := range links {
		l.cancel()
		l.stopLease()
	}
	for _, l := range links {
		select {
		case <-l.done:
		case <-time.After(2 * time.Second):
		}
	}
}

// revoked ends Remote for l's server because the server revoked the pairing
// (RM-002, RM-013): the tunnels it opened close, the pairing is deleted -- it
// will never be accepted again -- and Remote stays off until `remote on`
// pairs anew. It runs on l's own goroutine, so it does not wait for it.
func (m *remoteManager) revoked(l *remoteLink, reason string) {
	// The pairing and the saved state go first: whoever sees Remote off for
	// this server (the link gone, below) or its tunnels closing sees it
	// unpaired and recorded off too, never one without the other.
	if cfg, err := config.Load(); err == nil {
		if srv, ok := cfg.Servers[l.server]; ok {
			_, _ = remote.DeletePairing(credential.KeyDir(), srv.Host)
		}
	}
	_ = m.d.setRemoteState(l.server, false)
	m.mu.Lock()
	if m.links[l.server] == l {
		delete(m.links, l.server)
	}
	m.ended[l.server] = "the server revoked this pairing: " + reason
	m.mu.Unlock()
	l.cancel()
	l.stopLease()
	m.closeRemoteTunnels(l.server, nil)
	m.d.armIdle()
}

// closeRemoteTunnels closes the tunnels server's Remote opened, except those
// keep says to keep. Tunnels opened on this machine are never touched
// (RM-044), and each is closed only if it is still the run that was found.
func (m *remoteManager) closeRemoteTunnels(server string, keep func(remoteID string) bool) {
	type run struct{ name, instance string }
	var runs []run
	m.d.mu.Lock()
	for name, t := range m.d.tunnels {
		if t.origin == OriginRemote && t.spec.RemoteServer == server && (keep == nil || !keep(t.spec.RemoteID)) {
			runs = append(runs, run{name, t.instanceID})
		}
	}
	m.d.mu.Unlock()
	for _, r := range runs {
		instance := r.instance
		m.d.closeTunnelIf(r.name, func(t *tunnel) bool { return t.instanceID == instance })
	}
}

// --- status ------------------------------------------------------------------

// statuses reports Remote for every server it means anything for: on in this
// daemon or in the state file, paired, or named by an approval.
func (m *remoteManager) statuses() []RemoteStatus {
	m.mu.Lock()
	links := make(map[string]*remoteLink, len(m.links))
	for k, v := range m.links {
		links[k] = v
	}
	ended := make(map[string]string, len(m.ended))
	for k, v := range m.ended {
		ended[k] = v
	}
	m.mu.Unlock()
	names := remoteServerNames()
	for k := range links {
		names[k] = true
	}
	for k := range ended {
		names[k] = true
	}
	cfg, _ := config.Load()
	out := make([]RemoteStatus, 0, len(names))
	for _, name := range sortedSet(names) {
		out = append(out, remoteStatusOf(name, cfg, links[name], ended[name], false))
	}
	return out
}

func (m *remoteManager) status(server string) RemoteStatus {
	m.mu.Lock()
	l, ended := m.links[server], m.ended[server]
	m.mu.Unlock()
	cfg, _ := config.Load()
	return remoteStatusOf(server, cfg, l, ended, false)
}

// StoredRemoteStatuses is what `remote status` shows with no daemon running:
// the state file's on and off, and what is paired. A server Remote is on for
// is RemoteStateNotRunning: nothing holds its channel until a daemon starts.
func StoredRemoteStatuses() []RemoteStatus {
	names := remoteServerNames()
	cfg, _ := config.Load()
	saved := SavedRemote()
	out := make([]RemoteStatus, 0, len(names))
	for _, name := range sortedSet(names) {
		out = append(out, remoteStatusOf(name, cfg, nil, "", saved[name]))
	}
	return out
}

// remoteServerNames is every server the state file, a pairing or an
// exclusion names.
func remoteServerNames() map[string]bool {
	names := map[string]bool{}
	for name := range SavedRemote() {
		names[name] = true
	}
	if cfg, err := config.Load(); err == nil {
		keyDir := credential.KeyDir()
		for name, srv := range cfg.Servers {
			if _, err := remote.LoadPairing(keyDir, srv.Host); err == nil {
				names[name] = true
			}
		}
	}
	if f, err := remote.Load(); err == nil {
		for _, e := range f.Excluded {
			names[e.Server] = true
		}
		for _, s := range f.ManageConnections {
			names[s] = true
		}
	}
	return names
}

func remoteStatusOf(server string, cfg *config.State, l *remoteLink, ended string, savedOn bool) RemoteStatus {
	st := RemoteStatus{Server: server, State: RemoteStateOff, LastError: ended}
	if f, err := remote.Load(); err == nil {
		st.ManageConnections = f.Manages(server)
	}
	if cfg != nil {
		if srv, ok := cfg.Servers[server]; ok {
			keyID, keyError := credential.StoredKey(credential.KeyDir(), server)
			if p, paired := validRemotePairing(credential.KeyDir(), srv.Host, keyID); keyError == nil && paired {
				st.Paired, st.DeviceID = true, p.DeviceID
			}
		}
	}
	switch {
	case l != nil:
		st.Enabled = true
		st.State, st.Since, st.LastError = l.status()
	case savedOn:
		st.Enabled, st.State = true, RemoteStateNotRunning
	}
	return st
}

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// --- API -----------------------------------------------------------------------

func (d *Daemon) handleRemoteList(w http.ResponseWriter, _ *http.Request) {
	respond(w, http.StatusOK, d.remote.statuses())
}

func (d *Daemon) handleRemoteSet(w http.ResponseWriter, r *http.Request) {
	server := r.PathValue("server")
	var req RemoteRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if req.Enabled == nil && req.ManageConnections == nil {
		writeError(w, badRequest(`the body must say {"enabled": true|false}, {"manage_connections": true|false}, or both`))
		return
	}
	if req.ManageConnections != nil && *req.ManageConnections {
		// As `remote manage on`: only for a saved server. Off is always safe.
		if _, _, e := remoteSavedServer(server); e != nil {
			writeError(w, e)
			return
		}
	}
	switch {
	case req.Enabled == nil:
	case *req.Enabled:
		if e := d.remote.enable(server); e != nil {
			writeError(w, e)
			return
		}
	default:
		if err := d.remote.disable(server); err != nil {
			writeError(w, stateError(err))
			return
		}
	}
	if req.ManageConnections != nil {
		// What `qalum remote manage on|off` writes.
		if _, err := remote.SetManageConnections(server, *req.ManageConnections); err != nil {
			writeError(w, configError(err))
			return
		}
		d.remote.changed()
	}
	d.watch.check()
	respond(w, http.StatusOK, d.remote.status(server))
}
