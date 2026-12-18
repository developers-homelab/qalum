package daemon

import (
	"net/http"
	"sort"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// handoff.go is what `daemon restart` keeps (CD-130): the daemon being
// replaced writes down the tunnels it holds, and the daemon that replaces it
// opens them again before any restart policy (CD-121) acts. Only an explicit
// restart does this -- `POST /shutdown` with `restart` -- never `daemon stop`,
// a crash or a reboot, which are CD-121's alone.
//
// What comes back is the same tunnel opened again: the same spec, server and
// app. What was in flight through it is not: the process holding the sockets
// is replaced, and the inspect record never leaves memory (CD-103).

// Why a live tunnel is not brought back by a restart.
const (
	// NotRestoredToken: it presents an API key (QALUM_TOKEN), which the
	// daemon never writes to disk.
	NotRestoredToken = "token_not_kept"
	// NotRestoredRemote: a server's Remote command opened it, and it lives on
	// Remote's lease (RM-044), not on this machine's say.
	NotRestoredRemote = "remote_lease"
	// NotRestoredAttachedStack: an attached `qalum compose up` holds it; its
	// stream ends with the daemon and nothing opens it again.
	NotRestoredAttachedStack = "attached_stack"
)

// ErrorStateUnwritable: a restart could not write down what to bring back,
// so the daemon was not stopped.
const ErrorStateUnwritable = "state_unwritable"

// ShutdownRequest is the body of `POST /shutdown`, which may be left out.
type ShutdownRequest struct {
	// Restart: a new daemon is about to start, and is to open again what this
	// one holds (CD-130).
	Restart bool `json:"restart,omitempty"`
}

// ShutdownResult answers `POST /shutdown` with restart: what the next daemon
// opens again, what the attached clients holding them reopen themselves, and
// what nobody does, with why.
type ShutdownResult struct {
	Restored    []string              `json:"restored"`
	Reattach    []string              `json:"reattach"`
	NotRestored []ShutdownNotRestored `json:"not_restored"`
}

// ShutdownNotRestored is a live tunnel a restart does not bring back.
type ShutdownNotRestored struct {
	Name       string `json:"name"`
	ReasonCode string `json:"reason_code"`
}

// handoff is what a restarting daemon leaves for the next one, in
// daemon-state.json. It is read once and removed.
type handoff struct {
	At      string          `json:"at"`
	Tunnels []handoffTunnel `json:"tunnels,omitempty"`
	// Attached are the attached tunnels, which their clients open again: the
	// next daemon's restart policies leave these names alone, so a client
	// coming back does not find its name taken by a detached copy.
	Attached []string `json:"attached,omitempty"`
}

// handoffTunnel is the part of a TunnelSpec that may be written down. There
// is no credential in it: a tunnel brought back presents the stored device
// key, and one that presented an API key is not brought back.
type handoffTunnel struct {
	Name             string       `json:"name"`
	Server           string       `json:"server"`
	App              string       `json:"app"`
	AcceptRandom     bool         `json:"accept_random,omitempty"`
	ServiceHost      string       `json:"service_host,omitempty"`
	ServicePort      int          `json:"service_port"`
	ServiceProtocol  string       `json:"service_protocol,omitempty"`
	ServiceSNI       string       `json:"service_sni,omitempty"`
	ServiceTLSVerify bool         `json:"service_tls_verify,omitempty"`
	Auto             *AutoSpec    `json:"auto,omitempty"`
	Inspect          *InspectSpec `json:"inspect,omitempty"`
	Scope            string       `json:"scope,omitempty"`
	Dir              string       `json:"dir,omitempty"`
	Stack            string       `json:"stack,omitempty"`
	StackConnection  string       `json:"stack_connection,omitempty"`
}

// spec is the tunnel to open again: detached, with the stored credential.
func (h handoffTunnel) spec() TunnelSpec {
	return TunnelSpec{
		Name: h.Name, Server: h.Server, App: h.App, AcceptRandom: h.AcceptRandom,
		ServiceHost: h.ServiceHost, ServicePort: h.ServicePort,
		ServiceProtocol: h.ServiceProtocol, ServiceSNI: h.ServiceSNI,
		ServiceTLSVerify: h.ServiceTLSVerify,
		Auto:             h.Auto, Inspect: h.Inspect,
		Scope: h.Scope, Dir: h.Dir, Stack: h.Stack, StackConnection: h.StackConnection,
		Detach: true,
	}
}

// handoffOf is t as it runs now: an automatic port where follow has it, and
// inspection as `inspect --enable|--disable` last left it.
func handoffOf(t *tunnel) handoffTunnel {
	// Only read the fields we persist. The supervisor can rotate DeviceKeyID.
	s := &t.spec
	h := handoffTunnel{
		Name: s.Name, Server: s.Server, App: s.App, AcceptRandom: s.AcceptRandom,
		ServiceHost: s.ServiceHost, ServicePort: s.ServicePort,
		ServiceProtocol: s.ServiceProtocol, ServiceSNI: s.ServiceSNI,
		ServiceTLSVerify: s.ServiceTLSVerify,
		Scope:            s.Scope, Dir: s.Dir, Stack: s.Stack, StackConnection: s.StackConnection,
	}
	if s.Auto != nil {
		a := *s.Auto
		t.mu.Lock()
		if t.autoPort != 0 {
			h.ServiceHost, h.ServicePort = t.autoHost, t.autoPort
			a.PID, a.Process = t.autoPID, t.autoProc
		}
		t.mu.Unlock()
		h.Auto = &a
	}
	if t.store != nil {
		l := t.store.Limits()
		h.Inspect = &InspectSpec{Enabled: t.store.Enabled(), MaxEntries: l.MaxEntries, MaxBytes: l.MaxBytes}
	} else if s.Inspect != nil {
		in := *s.Inspect
		h.Inspect = &in
	}
	return h
}

// planHandoff sorts the live tunnels into what the next daemon opens, what
// attached clients reopen, and what nobody does.
func (d *Daemon) planHandoff() (handoff, ShutdownResult) {
	d.mu.Lock()
	defer d.mu.Unlock() // also guards t.store while inspection is attached
	ts := make([]*tunnel, 0, len(d.tunnels))
	for _, t := range d.tunnels {
		ts = append(ts, t)
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].spec.Name < ts[j].spec.Name })

	h := handoff{At: time.Now().UTC().Format(time.RFC3339)}
	res := ShutdownResult{Restored: []string{}, Reattach: []string{}, NotRestored: []ShutdownNotRestored{}}
	notRestored := func(name, code string) {
		res.NotRestored = append(res.NotRestored, ShutdownNotRestored{Name: name, ReasonCode: code})
	}
	for _, t := range ts {
		if !t.live() {
			continue // failed or closed: nothing to bring back
		}
		name := t.spec.Name
		switch {
		case t.origin == OriginRemote:
			notRestored(name, NotRestoredRemote)
		case !t.spec.Detach && t.spec.Stack != "":
			notRestored(name, NotRestoredAttachedStack)
		case !t.spec.Detach:
			h.Attached = append(h.Attached, name)
			res.Reattach = append(res.Reattach, name)
		case t.credential == CredentialToken:
			notRestored(name, NotRestoredToken)
		default:
			h.Tunnels = append(h.Tunnels, handoffOf(t))
			res.Restored = append(res.Restored, name)
		}
	}
	return h, res
}

// saveHandoff writes h for the next daemon, replacing any left before.
func (d *Daemon) saveHandoff(h handoff) error {
	empty := len(h.Tunnels) == 0 && len(h.Attached) == 0
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	return updateState(func(st *daemonState) bool {
		if empty {
			if st.Handoff == nil {
				return false
			}
			st.Handoff = nil
			return true
		}
		st.Handoff = &h
		return true
	})
}

// takeHandoff reads the handoff a restarting daemon left and removes it, so
// it is acted on once.
func (d *Daemon) takeHandoff() *handoff {
	var h *handoff
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	err := updateState(func(st *daemonState) bool {
		h = st.Handoff
		if h == nil {
			return false
		}
		st.Handoff = nil
		return true
	})
	if err != nil {
		// Do not replay a handoff we could not consume.
		d.events.publish(Event{Type: EventTypeDaemon, Action: EventWarning,
			Warning: "could not consume daemon restart handoff: " + err.Error()})
		return nil
	}
	return h
}

// restoreHandoff opens again what the daemon before this one handed over,
// and returns every name it handed over -- the attached ones too -- for the
// restart policies to leave alone. A tunnel that cannot open says why as a
// warning event, as a restart policy's does.
func (d *Daemon) restoreHandoff() map[string]bool {
	skip := map[string]bool{}
	h := d.takeHandoff()
	if h == nil {
		return skip
	}
	for _, name := range h.Attached {
		skip[name] = true
	}
	for _, ht := range h.Tunnels {
		skip[ht.Name] = true
		if _, e := d.register(ht.spec()); e != nil {
			d.events.publish(Event{Type: EventTypeTunnel, Action: EventWarning, Name: ht.Name,
				Warning: "daemon restart: " + e.Message})
		}
	}
	return skip
}

// handleShutdown closes every tunnel and ends the process. The answer goes out
// first, because a client that gets a closed connection instead cannot tell a
// stop from a daemon that crashed while it asked.
//
// With restart (CD-130) the tunnels to bring back are written down before the
// answer: a handoff that could not be saved is refused and the daemon keeps
// running, rather than stopping and losing them.
func (d *Daemon) handleShutdown(w http.ResponseWriter, r *http.Request) {
	var req ShutdownRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if !req.Restart {
		w.WriteHeader(http.StatusNoContent)
		d.stopSoon()
		return
	}
	h, res := d.planHandoff()
	if err := d.saveHandoff(h); err != nil {
		writeError(w, &APIError{StatusCode: http.StatusInternalServerError, Code: ErrorStateUnwritable,
			ExitCode: exitcode.Unspecified,
			Message:  "could not write down the tunnels to bring back, so the daemon was not stopped: " + err.Error()})
		return
	}
	d.restarting.Store(true)
	respond(w, http.StatusOK, res)
	d.stopSoon()
}

// stopSoon stops the daemon once the answer has had the time to leave.
func (d *Daemon) stopSoon() {
	go func() {
		time.Sleep(50 * time.Millisecond)
		d.Stop()
	}()
}
