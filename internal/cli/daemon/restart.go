package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/failure"
)

// restart.go is the connect lifecycle (CD-121, plan §3.10): a saved connection
// with a restart policy is opened by the daemon when it starts -- after a
// reboot, an idle shutdown, a `daemon restart` -- the way Docker brings a
// container back. While the daemon runs nothing changes: a tunnel that drops
// is reconnected, as it always was, and one the server closes stays closed.
//
// unless-stopped has to remember, across daemon runs, which connections were
// stopped on purpose: by the user (`disconnect`, or leaving an attached
// `connect`), or by the server (closed from the console, a revoked key). That
// is kept in the config home, next to the config the policy is in.

// stoppedFileName is the state file, in the config home.
const stoppedFileName = "daemon-state.json"

// Who stopped a connection.
const (
	StoppedByUser   = "user"
	StoppedByServer = "server"
)

type stoppedEntry struct {
	At string `json:"at"`
	By string `json:"by"`
}

type daemonState struct {
	Stopped map[string]stoppedEntry `json:"stopped,omitempty"`
	// Remote is whether Remote is on, by the saved name of the server it was
	// turned on for (RM-051). The name is what is kept, not "the default": a
	// daemon restarted after the default server changed comes back for the
	// server that was chosen, not the one that is current now.
	Remote map[string]remoteEntry `json:"remote,omitempty"`
	// LastServer is the server each saved connection was last opened on from
	// this machine, by connection name. A connection names no server; the
	// run does (`connect --server`, or the default then). A restart policy
	// brings a connection back where it last ran, not wherever the default
	// points by the time the daemon starts. Runs Remote opened are not
	// recorded: they live on Remote's lease (RM-044), not on a policy.
	LastServer map[string]string `json:"lastServer,omitempty"`
	// Handoff is what a `daemon restart` left for the next daemon to open
	// again (CD-130); that daemon reads it once and removes it.
	Handoff *handoff `json:"handoff,omitempty"`
}

type remoteEntry struct {
	Enabled bool   `json:"enabled"`
	At      string `json:"at"`
}

func statePath() (string, error) {
	home, err := config.Home()
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	return filepath.Join(home, stoppedFileName), nil
}

// loadState reads the state file. A missing or unreadable one is empty: the
// worst it costs is an unless-stopped connection opened once more.
func loadState() daemonState {
	st := daemonState{Stopped: map[string]stoppedEntry{}, Remote: map[string]remoteEntry{}, LastServer: map[string]string{}}
	p, err := statePath()
	if err != nil {
		return st
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return st
	}
	_ = json.Unmarshal(b, &st)
	if st.Stopped == nil {
		st.Stopped = map[string]stoppedEntry{}
	}
	if st.Remote == nil {
		st.Remote = map[string]remoteEntry{}
	}
	if st.LastServer == nil {
		st.LastServer = map[string]string{}
	}
	return st
}

// stateLockName guards the state file's read-change-write across processes,
// as config.lock guards the config: the daemon writes it, and so do commands
// that run without one -- `remote off` (RM-053) and `config connection
// rename`, which moves what it keeps by a connection's name. stateMu alone
// serialises only the daemon's own writes.
const stateLockName = "daemon-state.lock"

// updateState is the state file's read-change-write under stateLockName.
// change reports whether it changed anything; nothing is written when it did
// not. change must not call updateState.
func updateState(change func(*daemonState) bool) error {
	p, err := statePath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	unlock, err := config.Lock(dir, stateLockName, true)
	if err != nil {
		return err
	}
	defer unlock()
	st := loadState()
	if !change(&st) {
		return nil
	}
	return writeState(st)
}

// writeState writes the state file whole, through a temporary file, so a
// crash leaves the old one or the new one and never half of either. Callers
// hold stateLockName (updateState).
func writeState(st daemonState) error {
	p, err := statePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// setRemoteState records whether Remote is on for server.
func (d *Daemon) setRemoteState(server string, enabled bool) error {
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	return recordRemote(server, enabled)
}

func recordRemote(server string, enabled bool) error {
	return updateState(func(st *daemonState) bool {
		st.Remote[server] = remoteEntry{Enabled: enabled, At: time.Now().UTC().Format(time.RFC3339)}
		return true
	})
}

// SetRemoteEnabled writes whether Remote is on for server into the state file
// directly. It is for `remote off` when no daemon is running (RM-053): the
// next daemon reads it, so off takes effect at once even then. With a daemon
// running, ask it (PUT /remote/{server}) instead -- it holds the channel.
func SetRemoteEnabled(server string, enabled bool) error { return recordRemote(server, enabled) }

// SavedRemote is what the state file says Remote is on or off for, by server:
// what a daemon would restore if it started now.
func SavedRemote() map[string]bool {
	out := map[string]bool{}
	for name, e := range loadState().Remote {
		out[name] = e.Enabled
	}
	return out
}

// isSavedConnection reports whether name is a saved connection of the user's
// own config, the only config the daemon reads.
func isSavedConnection(name string) bool {
	st, err := config.Load()
	if err != nil {
		return false
	}
	_, ok := st.Connections[name]
	return ok
}

// savedWithPolicy reports whether name is a saved connection of the user's
// own config with a restart policy: the only ones whose stopping matters.
func savedWithPolicy(name string) bool {
	st, err := config.Load()
	if err != nil {
		return false
	}
	c, ok := st.Connections[name]
	return ok && c.Restart != "" && c.Restart != config.RestartNo
}

// markStopped records that name was stopped on purpose, and by whom.
func (d *Daemon) markStopped(name, by string) {
	if !savedWithPolicy(name) {
		return
	}
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	_ = updateState(func(st *daemonState) bool {
		st.Stopped[name] = stoppedEntry{At: time.Now().UTC().Format(time.RFC3339), By: by}
		return true
	})
}

// opened records that spec's connection was opened: no longer stopped
// (CD-121, unless-stopped), and, for a saved connection opened from this
// machine, the server it is on now -- where a restart policy brings it back.
func (d *Daemon) opened(spec TunnelSpec) {
	if spec.Stack != "" {
		// A stack's tunnel is no saved connection, even under a saved
		// connection's name, and the daemon never brings a stack back.
		return
	}
	record := spec.Origin != OriginRemote && spec.Server != "" && isSavedConnection(spec.Name)
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	_ = updateState(func(st *daemonState) bool {
		_, stopped := st.Stopped[spec.Name]
		if !stopped && (!record || st.LastServer[spec.Name] == spec.Server) {
			return false
		}
		delete(st.Stopped, spec.Name)
		if record {
			st.LastServer[spec.Name] = spec.Server
		}
		return true
	})
}

// restartServer is the server a restart policy opens name on: the one it
// last ran on from this machine, else the user config's current server.
func restartServer(name string, cfg *config.State) string {
	if s := loadState().LastServer[name]; s != "" {
		return s
	}
	return cfg.CurrentServer
}

// closedByServer reports whether a failed tunnel was closed on purpose by
// the server: from the console (CN-054), or its credential revoked or its
// account suspended (ID-035). A dropped path or a restarted server is not
// that, and is reconnected (SC-005).
func closedByServer(info TunnelInfo) bool {
	if info.State != StateFailed {
		return false
	}
	switch failure.Code(info.ReasonCode) {
	case failure.CodeClosedByOwner, failure.CodeRevoked:
		return true
	}
	return false
}

// restartSaved opens the saved connections whose policy says to, as the
// daemon starts. It does not wait for them: each settles on its own, and one
// that cannot open says why as a warning event. A name in skip was handed
// over by a `daemon restart` (CD-130) and is already open, or is about to be
// reopened by the attached client that held it.
func (d *Daemon) restartSaved(skip map[string]bool) {
	cfg, err := config.Load()
	if err != nil {
		return
	}
	stopped := loadState().Stopped
	names := make([]string, 0, len(cfg.Connections))
	for n := range cfg.Connections {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		if skip[name] {
			continue
		}
		c := cfg.Connections[name]
		switch c.Restart {
		case config.RestartAlways:
		case config.RestartUnlessStopped:
			if _, ok := stopped[name]; ok {
				continue
			}
		default:
			continue
		}
		if c.ServiceAuto {
			continue // needs a local config's root, which the daemon has none of
		}
		spec := connectionSpec(name, c, cfg, restartServer(name, cfg), true)
		spec.Scope = ScopeGlobal
		if _, e := d.register(spec); e != nil {
			d.events.publish(Event{Type: EventTypeTunnel, Action: EventWarning, Name: name,
				Warning: "restart policy " + c.Restart + ": " + e.Message})
		}
	}
}
