package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/remote"
)

// changes.go tells /events subscribers when what they show changed: the user
// config's servers or connections, the stored credentials, or Remote's
// settings. A client that shows them -- the desktop app -- lists them again
// when told, instead of polling.
//
// They change through the daemon (its API) and without it (the CLI writes the
// config itself, D2; a person may edit the file). One watch covers both: it
// compares what it saw last with what is there now, after every write the
// daemon makes and every ChangePoll, and announces each part that differs,
// once, whoever changed it.

// Event types and the action for these changes.
const (
	EventTypeConfig      = "config"
	EventTypeCredentials = "credentials"
	EventTypeRemote      = "remote"
	EventChanged         = "changed"

	// Event.Resource for EventTypeConfig.
	ResourceServers     = "servers"
	ResourceConnections = "connections"
	// ResourceStacks: a stack was added or removed (ST-010). Only the
	// daemon writes stacks.json, so it says so as it writes; the watch does
	// not look at it.
	ResourceStacks = "stacks"
)

// DefaultChangePoll is how often the daemon looks for changes made without
// it: often enough that a CLI command shows in the desktop app before the
// user has switched windows, seldom enough to cost nothing.
const DefaultChangePoll = 2 * time.Second

// changeWatch remembers a fingerprint of each part.
type changeWatch struct {
	d    *Daemon
	poll time.Duration

	mu   sync.Mutex
	last map[changePart]string
}

// changePart is one thing a client shows.
type changePart struct{ typ, resource string }

var changeParts = []changePart{
	{EventTypeConfig, ResourceServers},
	{EventTypeConfig, ResourceConnections},
	{EventTypeCredentials, ""},
	{EventTypeRemote, ""},
}

func newChangeWatch(d *Daemon, poll time.Duration) *changeWatch {
	if poll <= 0 {
		poll = DefaultChangePoll
	}
	w := &changeWatch{d: d, poll: poll}
	// What is there when the daemon starts is the baseline, not a change.
	w.last = fingerprints()
	return w
}

// run looks for changes every poll until stopped closes.
func (w *changeWatch) run(stopped <-chan struct{}) {
	tk := time.NewTicker(w.poll)
	defer tk.Stop()
	for {
		select {
		case <-stopped:
			return
		case <-tk.C:
			w.check()
		}
	}
}

// check announces every part that differs from what was seen last. It is
// called after each write the daemon makes, so its own change is announced
// at once rather than at the next poll, and only once either way.
func (w *changeWatch) check() {
	if w == nil {
		return
	}
	now := fingerprints()
	w.mu.Lock()
	var changed []changePart
	for _, p := range changeParts {
		if now[p] != w.last[p] {
			changed = append(changed, p)
		}
	}
	w.last = now
	w.mu.Unlock()
	for _, p := range changed {
		w.d.events.publish(Event{Type: p.typ, Action: EventChanged, Resource: p.resource})
	}
}

// fingerprints reads each part and hashes what a client would show of it. A
// part that cannot be read hashes its error: becoming unreadable, and readable
// again, are changes too.
func fingerprints() map[changePart]string {
	out := map[changePart]string{}
	cfg, err := config.Load()
	if err != nil {
		e := "error: " + err.Error()
		out[changeParts[0]], out[changeParts[1]], out[changeParts[2]] = e, e, e
	} else {
		out[changeParts[0]] = hashOf(struct {
			Current string
			Servers map[string]config.ServerEntry
		}{cfg.CurrentServer, cfg.Servers})
		out[changeParts[1]] = hashOf(cfg.Connections)
		out[changeParts[2]] = hashOf(credential.List(cfg, credential.KeyDir()))
	}
	out[changeParts[3]] = remoteFingerprint(cfg)
	return out
}

// remoteFingerprint is what `GET /remote` and the Remote permission lists are
// made from, less the channel's own state, which is not a setting.
func remoteFingerprint(cfg *config.State) string {
	f, err := remote.Load()
	policy := any(f)
	if err != nil {
		policy = "error: " + err.Error()
	}
	var paired []string
	if cfg != nil {
		keyDir := credential.KeyDir()
		for name, srv := range cfg.Servers {
			keyID, _ := credential.StoredKey(keyDir, name)
			if p, ok := validRemotePairing(keyDir, srv.Host, keyID); ok {
				paired = append(paired, name+"="+p.DeviceID)
			}
		}
	}
	sort.Strings(paired)
	return hashOf(struct {
		Policy any
		On     map[string]bool
		Paired []string
	}{policy, SavedRemote(), paired})
}

func hashOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "error: " + err.Error()
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
