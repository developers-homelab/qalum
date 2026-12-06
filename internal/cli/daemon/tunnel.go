package daemon

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/failure"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
)

// CLI-002 backoff: initial 1 s, factor 2, cap 60 s, full jitter.
const (
	backoffInitial = 1 * time.Second
	backoffFactor  = 2
	backoffCap     = 60 * time.Second
)

// logRingSize bounds a tunnel's retained log. Q-5 chose memory over a file:
// history is lost on idle shutdown, and rotation is somebody else's problem.
const logRingSize = 500

// tunnel is one supervised tunnel. The daemon owns it; the CLI only ever sees
// the TunnelInfo snapshot it produces.
type tunnel struct {
	spec TunnelSpec
	// credential is spec.CredentialKind(), taken once. A reconnect may move
	// the tunnel to a newer device key, but never to the other kind, and
	// supervise writes spec.DeviceKeyID without a lock that `ps` could share.
	credential string
	// origin and instanceID are fixed when the tunnel is made (RM-054): who
	// opened it, and which run of the name this is.
	origin     string
	instanceID string

	mu         sync.Mutex
	state      State
	allocated  string
	public     string
	attempt    int
	nextAt     time.Time
	reason     string
	reasonCode failure.Code
	retryable  bool
	exitCode   int
	since      time.Time
	// noSubstitute records that the server refused the prefix and said it
	// makes no substitute (HM-011), which decides the advice `ps` gives.
	noSubstitute bool

	requests atomic.Int64

	// An automatic port (CD-095, CD-098): where requests go, moved by follow
	// as the service comes and goes. Guarded by mu, except moving,
	// which the forward loop reads without a lock.
	moving   *client.MovingUpstream
	autoHost string
	autoPort int
	autoPID  int
	autoProc string
	waiting  bool

	cancel context.CancelFunc
	done   chan struct{}

	// notify is told about every change a client following /events should
	// see: a state transition, or where an automatic port forwards. Set
	// before the tunnel's goroutines start and never changed; nil in tests
	// that build a tunnel by hand.
	notify func(*tunnel)

	// settled closes as soon as the tunnel reaches its first outcome —
	// connected, or a terminal failure. §5.1 has `connect` wait for exactly
	// this and then exit; waiting for anything more would make the CLI hold
	// the tunnel, which invariant 4 forbids.
	settled     chan struct{}
	settledOnce sync.Once

	logMu sync.Mutex
	logs  []LogLine
	subs  map[chan LogLine]struct{}

	// store is the record of this name's exchanges (CD-100), shared with any
	// earlier tunnel of the same name (CD-103).
	store *inspect.Store
}

func newTunnel(spec TunnelSpec) *tunnel {
	origin := OriginLocal
	if spec.Origin == OriginRemote {
		origin = OriginRemote
	}
	t := &tunnel{
		spec:       spec,
		credential: spec.CredentialKind(),
		origin:     origin,
		instanceID: newInstanceID(),
		state:      StateConnecting,
		since:      time.Now(),
		done:       make(chan struct{}),
		settled:    make(chan struct{}),
		subs:       map[chan LogLine]struct{}{},
	}
	if a := spec.Auto; a != nil {
		t.autoHost, t.autoPort, t.autoPID, t.autoProc = spec.ServiceHost, spec.ServicePort, a.PID, a.Process
		t.moving = client.NewMovingUpstream(t.upstream(spec.ServiceHost, spec.ServicePort))
	}
	return t
}

// newInstanceID names one run of a tunnel (RM-041): random, so a close meant
// for a run that has since ended cannot match the one that replaced it.
func newInstanceID() string {
	var b [8]byte
	if _, err := crand.Read(b[:]); err != nil {
		panic("daemon: no randomness: " + err.Error())
	}
	return "ti_" + hex.EncodeToString(b[:])
}

// upstream is the spec's upstream at host and port.
func (t *tunnel) upstream(host string, port int) client.Upstream {
	return client.Upstream{
		Host:      host,
		Port:      port,
		Protocol:  orDefault(t.spec.ServiceProtocol, "http"),
		SNI:       orDefault(t.spec.ServiceSNI, "localhost"),
		TLSVerify: t.spec.ServiceTLSVerify,
		Addresses: t.spec.Addresses,
	}
}

// info snapshots the tunnel for `ps` and for the connect reply.
func (t *tunnel) info() TunnelInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	acceptRandom := t.spec.AcceptRandom
	i := TunnelInfo{
		Name:         t.spec.Name,
		Server:       t.spec.Server,
		Requested:    t.spec.App,
		Allocated:    t.allocated,
		Public:       t.public,
		LocalHost:    t.spec.ServiceHost,
		Local:        t.spec.ServicePort,
		State:        t.state,
		Reason:       t.reason,
		ReasonCode:   string(t.reasonCode),
		Credential:   t.credential,
		AcceptRandom: &acceptRandom,
		NoSubstitute: t.noSubstitute,
		Retryable:    t.retryable,
		Requests:     t.requests.Load(),
		Detached:     t.spec.Detach,
		Since:        t.since.UTC().Format(time.RFC3339),
		ExitCode:     t.exitCode,
		Inspect:      t.store.Enabled(),
		Origin:       t.origin,
		InstanceID:   t.instanceID,
		Scope:        t.spec.Scope,
		Dir:          t.spec.Dir,

		Stack:           t.spec.Stack,
		StackConnection: t.spec.StackConnection,
	}
	if a := t.spec.Auto; a != nil {
		i.LocalAuto, i.ServiceDir, i.Waiting = true, a.Dir, t.waiting
		i.LocalHost, i.Local, i.ServicePID = t.autoHost, t.autoPort, t.autoPID
		if t.waiting {
			i.Local, i.ServicePID = 0, 0
		}
	}
	// CD-021: `reconnecting` shows an attempt count and a countdown; `failed`
	// shows neither. Carrying them in every state is how a renderer ends up
	// presenting a dead tunnel as one still working on the problem, so they
	// are emitted only in the state they describe.
	if t.state == StateReconnecting {
		i.Attempt = t.attempt
		if d := time.Until(t.nextAt); d > 0 {
			i.NextInMs = int(d / time.Millisecond)
		}
	}
	return i
}

// live reports whether this tunnel keeps the daemon alive. `failed` and
// `stopped` do not: CD-013 counts a tunnel that has been closed, and a
// terminal failure is closed in every sense that matters. The row stays in
// `ps` so the user can read the reason, but it stops holding the process open
// — otherwise one authentication failure pins a daemon on the machine forever.
func (t *tunnel) live() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state == StateConnecting || t.state == StateConnected || t.state == StateReconnecting
}

// hasConnected reports whether this tunnel ever reached `connected`.
func (t *tunnel) hasConnected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.allocated != ""
}

// isConnected reports whether the tunnel is connected now. Right after a dial
// returns, that means this dial got as far as being established: a dial that
// never does leaves the state it started in.
func (t *tunnel) isConnected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state == StateConnected
}

func (t *tunnel) setState(s State) {
	t.mu.Lock()
	t.state = s
	t.mu.Unlock()
	t.changed()
}

// changed tells notify about a change. It is called with no lock held,
// because notify reads the tunnel back through info.
func (t *tunnel) changed() {
	if t.notify != nil {
		t.notify(t)
	}
}

// settle marks the first outcome reached. It is idempotent: a tunnel that
// reconnects a hundred times still settled once, when it first came up.
func (t *tunnel) settle() {
	t.settledOnce.Do(func() { close(t.settled) })
}

// appendLog records a line and fans it out to `logs -f` subscribers.
func (t *tunnel) appendLog(text string) {
	line := LogLine{Name: t.spec.Name, Ts: nowRFC3339(), Text: text}
	t.logMu.Lock()
	t.logs = append(t.logs, line)
	if len(t.logs) > logRingSize {
		t.logs = t.logs[len(t.logs)-logRingSize:]
	}
	subs := make([]chan LogLine, 0, len(t.subs))
	for c := range t.subs {
		subs = append(subs, c)
	}
	t.logMu.Unlock()
	for _, c := range subs {
		// Never block the tunnel on a slow reader: a follower that cannot keep
		// up loses lines, it does not stall the forward loop.
		select {
		case c <- line:
		default:
		}
	}
}

func (t *tunnel) history() []LogLine {
	t.logMu.Lock()
	defer t.logMu.Unlock()
	return append([]LogLine(nil), t.logs...)
}

// historyAndSubscribe snapshots the retained lines and registers a follower
// under one lock. Doing them separately leaves a gap: a line written between
// the two is either lost (subscribe after snapshot) or delivered twice
// (snapshot after subscribe), and the caller cannot tell which it got.
func (t *tunnel) historyAndSubscribe() ([]LogLine, chan LogLine) {
	c := make(chan LogLine, 64)
	t.logMu.Lock()
	defer t.logMu.Unlock()
	t.subs[c] = struct{}{}
	return append([]LogLine(nil), t.logs...), c
}

// subscribeNew registers a follower for lines from now on. An attached
// `connect` has already been told what happened up to this point by the
// established block it printed, so replaying the history would say it twice.
func (t *tunnel) subscribeNew() chan LogLine {
	c := make(chan LogLine, 64)
	t.logMu.Lock()
	t.subs[c] = struct{}{}
	t.logMu.Unlock()
	return c
}

func (t *tunnel) unsubscribe(c chan LogLine) {
	t.logMu.Lock()
	delete(t.subs, c)
	t.logMu.Unlock()
}

// supervise runs the connect/reconnect loop until ctx is cancelled or the
// failure is terminal. Invariant 6 puts this in the daemon: the CLI never
// decides whether something is retryable.
func (t *tunnel) supervise(ctx context.Context, dial dialFunc) {
	defer close(t.done)
	// However the loop ends, the caller waiting on the first outcome must be
	// released. Without this a connect that failed in a way the loop returns
	// on would leave the CLI blocked until its own timeout.
	defer t.settle()

	// everConnected records that the server accepted the credential and
	// allocated a prefix at least once. After that, an error this build cannot
	// classify is the path breaking rather than the request being wrong, and
	// giving up would strand a tunnel that a restarted server would happily
	// take back.
	everConnected := false

	for attempt := 0; ; attempt++ {
		if attempt == 0 {
			t.setState(StateConnecting)
			t.appendLog("connecting to " + t.spec.ServerHost)
		}

		err := dial(ctx, t.connectOptions())
		if t.hasConnected() {
			everConnected = true
		}
		if t.isConnected() {
			// This attempt was up, so what follows is a new outage, and
			// CLI-002's backoff starts over. Counting on from the last outage
			// made a drop a second after a recovery wait up to the 60 s cap.
			attempt = 0
		}

		if ctx.Err() != nil {
			// Closed by the user (`disconnect`) or by daemon shutdown. Not a
			// failure, and nothing to retry.
			t.finish(StateStopped, "", failure.CodeNone, 0, false, false)
			t.appendLog("stopped")
			return
		}
		if err == nil {
			// DialAndRun returns on channel close; a nil error means the
			// server closed cleanly without saying why. That is a dropped
			// path, which CLI-002 reconnects.
			err = errors.New("control channel closed by the server")
		}

		rc := failure.Reason(err)
		code := failure.Classify(err)
		retry := failure.Retryable(err)
		if everConnected {
			retry = failure.RetryableAfterEstablished(err)
		}
		if !retry && rc == failure.CodeRevoked && t.keyReplaced() {
			// `login` revokes the key it replaces, and the server closes
			// this channel as revoked (ID-034). The tunnel was not revoked,
			// though: the key file holds the replacement, which the next
			// attempt presents. A revoked key with no replacement still ends
			// the tunnel (ID-035).
			retry = true
		}
		if !retry {
			// CLI-003 / CD-020: terminal. It will not retry, and CD-021
			// requires that to look different in kind, so no attempt count and
			// no countdown are recorded.
			t.finish(StateFailed, err.Error(), rc, code, false, errors.Is(err, client.ErrNoSubstitute))
			t.appendLog("failed: " + err.Error())
			t.settle()
			return
		}

		wait := backoffFor(attempt)
		t.mu.Lock()
		t.state = StateReconnecting
		t.attempt = attempt + 1
		t.nextAt = time.Now().Add(wait)
		t.reason = err.Error()
		t.reasonCode = rc
		t.retryable = true
		t.exitCode = code
		t.mu.Unlock()
		t.changed()
		t.appendLog(fmt.Sprintf("reconnecting in %s (attempt %d): %s",
			wait.Round(time.Millisecond), attempt+1, err.Error()))
		// §5.1 has `connect` wait for "connected | terminal failure", but a
		// retryable first attempt is neither, and waiting for one of the two
		// would hang the CLI for as long as the server stayed down — with
		// backoff capped at 60s, potentially forever. Entering `reconnecting`
		// is an outcome the user can act on: the daemon has the tunnel and is
		// retrying, which `ps` will show.
		t.settle()

		select {
		case <-ctx.Done():
			t.finish(StateStopped, "", failure.CodeNone, 0, false, false)
			t.appendLog("stopped")
			return
		case <-time.After(wait):
		}
	}
}

// finish records a terminal state under one lock so `ps` can never observe a
// half-updated row.
func (t *tunnel) finish(s State, reason string, rc failure.Code, code int, retryable, noSubstitute bool) {
	t.mu.Lock()
	t.state = s
	t.reason = reason
	t.reasonCode = rc
	t.exitCode = code
	t.retryable = retryable
	t.noSubstitute = noSubstitute
	t.attempt = 0
	t.nextAt = time.Time{}
	t.mu.Unlock()
	t.changed()
}

// connectOptions builds the client options, including the callbacks that turn
// a live tunnel into something `ps` can report.
func (t *tunnel) connectOptions() client.ConnectOptions {
	return client.ConnectOptions{
		ServerURL: client.ServerURL(t.spec.ServerHost),
		Token:     t.spec.Token,
		DeviceKey: t.deviceKeyAuth(),
		Upstream:  t.upstream(t.spec.ServiceHost, t.spec.ServicePort),
		// nil for a fixed port; for an automatic one, where follow has the
		// service now, kept across reconnects.
		Moving:          t.moving,
		RequestedPrefix: t.spec.App,
		AcceptRandom:    t.spec.AcceptRandom,
		Logger:          slog.New(&tunnelLogHandler{t: t}),
		OnEstablished: func(e client.Established) {
			t.mu.Lock()
			t.state = StateConnected
			t.allocated = e.Allocated
			t.public = client.PublicURL(e.PublicHost)
			t.attempt = 0
			t.nextAt = time.Time{}
			t.reason = ""
			t.reasonCode = failure.CodeNone
			t.retryable = false
			t.exitCode = exitcode.Success
			t.mu.Unlock()
			t.changed()
			t.appendLog("connected as " + e.Allocated)
			// §5.1: the CLI is waiting for exactly this, and can now exit.
			t.settle()
		},
		OnRequest: func() { t.requests.Add(1) },
		Inspect:   t.store,
	}
}

// dialFunc is client.DialAndRun, injectable so the daemon's own tests do not
// need a live server.
type dialFunc func(context.Context, client.ConnectOptions) error

// backoffFor implements CLI-002: initial 1 s, factor 2, cap 60 s, full jitter.
// Full jitter means the wait is uniform over [0, ceiling), not ceiling with a
// wobble — that is what stops a fleet of clients from retrying in lockstep
// after a shared outage.
func backoffFor(attempt int) time.Duration {
	ceiling := backoffInitial
	for i := 0; i < attempt && ceiling < backoffCap; i++ {
		ceiling *= backoffFactor
	}
	if ceiling > backoffCap {
		ceiling = backoffCap
	}
	return time.Duration(rand.Int63n(int64(ceiling) + 1))
}

// tunnelLogHandler routes the client's slog output into the tunnel's ring, so
// `qalum logs <name>` shows what the tunnel actually did rather than a
// summary the daemon invented.
type tunnelLogHandler struct {
	t     *tunnel
	attrs []slog.Attr
}

func (h *tunnelLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *tunnelLogHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	for _, a := range h.attrs {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
	}
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
		return true
	})
	h.t.appendLog(b.String())
	return nil
}

func (h *tunnelLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &tunnelLogHandler{t: h.t, attrs: append(append([]slog.Attr(nil), h.attrs...), attrs...)}
}

func (h *tunnelLogHandler) WithGroup(string) slog.Handler { return h }

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// keyReplaced reports whether the key file holds an approved key other than
// the one this tunnel last presented.
func (t *tunnel) keyReplaced() bool {
	if t.spec.DeviceKeyID == "" {
		return false
	}
	key, err := devicekey.NewStore(t.spec.KeyDir).Load(t.spec.Server)
	return err == nil && key.KeyID != "" && key.KeyID != t.spec.DeviceKeyID
}

// deviceKeyAuth loads this machine's key and returns what the client needs to
// answer the server's challenge (AUTH-030). Nil when the machine has no key,
// in which case the client falls back to the API key in Token.
//
// The key is read here, at connect time, rather than carried in the spec: a
// key revoked while the daemon was running should stop working on the next
// reconnect, and a key file that has been replaced by a fresh `login` should
// be picked up without restarting the daemon.
//
// The id comes from the same file as the private key, never from the spec.
// The spec's id is the key last presented; after a `login` the file holds
// another pair, and that id signed by the new private key verifies against
// nothing -- the server refuses it as a bad credential, which is terminal.
// The spec's id only says that this tunnel uses a device key, and which one
// it used, so that a replacement is logged once.
func (t *tunnel) deviceKeyAuth() *client.DeviceKeyAuth {
	if t.spec.DeviceKeyID == "" {
		return nil
	}
	store := devicekey.NewStore(t.spec.KeyDir)
	key, err := store.Load(t.spec.Server)
	if err != nil {
		t.appendLog("device key unavailable: " + err.Error())
		return nil
	}
	if key.KeyID == "" {
		t.appendLog("device key unavailable: the key file holds a key that was never approved")
		return nil
	}
	_, priv, err := key.Pair()
	if err != nil {
		t.appendLog("device key unusable: " + err.Error())
		return nil
	}
	if key.KeyID != t.spec.DeviceKeyID {
		// A later login may have approved it as another account, and the
		// tunnel is recorded under whichever account the key belongs to.
		t.appendLog(fmt.Sprintf("device key %s was replaced by a later login; using %s", t.spec.DeviceKeyID, key.KeyID))
		// Only supervise, which calls this, reads or writes the field.
		t.spec.DeviceKeyID = key.KeyID
	}
	c := &devicekey.Client{Host: t.spec.ServerHost}
	return &client.DeviceKeyAuth{
		KeyID:      key.KeyID,
		PrivateKey: priv,
		Challenge:  c.Challenge,
	}
}
