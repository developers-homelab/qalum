// Package daemon is the persistent process owning tunnels (CLI design §5).
//
// The CLI never holds a tunnel, in either mode. `connect` hands it to the
// daemon and stays attached; `connect -d` hands it over and exits. That is why
// `ps` can see both: the daemon keeps the one register of what is running, so
// two terminals can never both think they own the same connection.
//
// The modes differ only in lifetime. A detached tunnel outlives every client
// (C-1). An attached tunnel lives exactly as long as the connection that
// opened it, so Ctrl-C, a closed terminal and a killed process all end it —
// one rule, not three.
//
// Daemon and CLI are the SAME binary; `connect` re-executes os.Args[0] with a
// hidden __daemon subcommand (CD-010, §5.3). They talk over the daemon API,
// REST on the owner-only socket (CD-113, docs/api/qalum-daemon.yaml).
//
// Mutual exclusion comes from exclusive creation of the listening socket, NOT
// a PID-file check-then-bind, which races (CD-010). The daemon shuts down
// after an idle period with no live tunnels (CD-013), and only a command that
// is an explicit instruction to run one may start it (CD-015).
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/client"
	"github.com/developers-homelab/qalum/internal/cli/config"
)

// DefaultIdleShutdown is the CD-013 default.
const DefaultIdleShutdown = 5 * time.Minute

// Daemon owns the IPC socket and the live tunnels.
type Daemon struct {
	socketPath string
	listener   net.Listener
	idleAfter  time.Duration
	started    time.Time

	mu      sync.Mutex
	tunnels map[string]*tunnel
	// inspects holds each name's recorded exchanges, which outlive the
	// tunnel (CD-103). Guarded by mu.
	inspects map[string]*inspectHolder
	// web is the inspector page, once something asked for it (CD-107).
	web *webServer
	// login is the login in progress through /logins, if any. Guarded by mu.
	login *loginSession
	// credentialMu excludes logout from daemon-owned login/pairing flows.
	// These flows share read access; logout takes exclusive access.
	credentialMu sync.RWMutex
	// stateMu serialises the daemon-state file (CD-121).
	stateMu sync.Mutex

	// dial is client.DialAndRun in production and a stub in tests, so the
	// daemon's own behaviour can be exercised without a live server.
	dial dialFunc
	// local watches automatic ports (CD-098).
	local LocalPorts
	// restartSaved is Config.RestartSaved.
	restartSavedOnStart bool

	// events fans out what changes to GET /events subscribers.
	events *eventHub

	// remote is the Remote channel to each server Remote is on for (RM-051).
	remote *remoteManager
	// restoreRemote is Config.RestoreRemote.
	restoreRemote bool
	// noIdleShutdown is Config.NoIdleShutdown.
	noIdleShutdown bool

	// watch notices changes to what clients show -- the config, credentials,
	// Remote -- whoever made them, and says so on /events.
	watch *changeWatch

	// stacksMu serialises reading, changing and writing stacks.json (ST-010);
	// only the daemon writes it.
	stacksMu sync.Mutex
	// stackEvents carries the tunnel events of stacks' tunnels to attached
	// `up` streams (ST-022); it is not /events, and counts no subscriber.
	stackEvents *eventHub
	// stackOpen starts a stack's tunnel; nil is register. A unit test sets
	// it to start tunnels that dial nothing.
	stackOpen func(TunnelSpec) (*tunnel, *APIError)

	closeOnce sync.Once
	stopped   chan struct{}
	// stopping is set before the tunnels are cancelled on the way down, so a
	// stream that sees its tunnel end can tell the daemon stopping from the
	// tunnel failing: Stop cancels the tunnels before it closes stopped.
	stopping atomic.Bool
	// restarting is set once a restart's handoff is written (CD-130), so the
	// attached streams ending with the daemon tell their clients to come back.
	restarting atomic.Bool

	// idleDeadline is the instant an idle shutdown would fire, or nil when
	// live tunnels mean no countdown is running. `daemon status` surfaces the
	// remaining time (CD-014).
	idleDeadline atomic.Pointer[time.Time]

	// tunnelCtx is the parent of every tunnel goroutine. It outlives the IPC
	// connection that created the tunnel — that is the whole point of the
	// daemon (invariant 4).
	tunnelCtx    context.Context
	cancelAllFns context.CancelFunc
}

// Config tells the daemon how to start.
type Config struct {
	SocketPath string
	IdleAfter  time.Duration
	// Dial overrides the tunnel dialler in tests.
	Dial dialFunc
	// Local overrides how automatic ports are watched, in tests.
	Local *LocalPorts
	// RestartSaved consumes the restart handoff (CD-130) and applies saved
	// connection policies (CD-121). The real daemon sets it; a test that
	// runs one in process sets it only when that is what it tests, so it
	// never acts on whatever config the machine running the tests has.
	RestartSaved bool
	// RestoreRemote turns Remote back on, as the daemon starts, for every
	// server the state file says it was on for (RM-051). Set by the real
	// daemon, and by a test only when that is what it tests, as RestartSaved.
	RestoreRemote bool
	// NoIdleShutdown keeps the daemon running however long it is idle
	// (CD-013): `__daemon --no-idle-shutdown`, which the boot entry passes
	// (CD-122, D5).
	NoIdleShutdown bool
	// ChangePoll is how often the daemon looks for changes made without it
	// -- by the CLI, or by hand -- to announce on /events; 0 is the default.
	ChangePoll time.Duration
	// RemoteLease, RemotePoll and RemoteBackoff override the Remote timings in
	// tests: how long remote-opened tunnels outlive a lost Remote channel
	// (RM-044, default protocol.RemoteLeaseTTL), how often the configuration
	// is looked at for changes the snapshot must report (RM-030), and the
	// wait before reconnecting (default CLI-002's backoff).
	RemoteLease   time.Duration
	RemotePoll    time.Duration
	RemoteBackoff func(attempt int) time.Duration
	// RemotePairPoll overrides the pairing approval poll interval in tests.
	RemotePairPoll time.Duration
}

// ConfigHomePath reports the absolute directory selected by config.Home for
// this process. Status clients use it to explain which user's data they see;
// it neither reads files nor changes configuration precedence.
func ConfigHomePath() (string, error) {
	home, err := config.Home()
	if err != nil {
		return "", err
	}
	return filepath.Abs(home)
}

// SocketScope derives the per-config-home identity of a daemon. CD-010 scopes
// exactly one daemon to one config home, so the socket name has to carry the
// home: without it, two homes on one machine would share a daemon and each
// would see the other's tunnels in `ps`.
func SocketScope() (string, error) {
	home, err := config.Home()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		abs = home
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return hex.EncodeToString(sum[:4]), nil
}

// DefaultSocketPath is the IPC endpoint for this config home (CD-012):
// `<config home>/run/daemon.sock`, a 0600 Unix socket, or on Windows the named
// pipe `\\.\pipe\qalum-daemon-<scope>` with an owner-only DACL. The
// daemon serves only its local owner, one per config home, so the config home
// alone decides the endpoint and nothing overrides it: reaching another daemon
// means another QALUM_CONFIG_HOME. The CLI, the daemon and any other client
// derive the same answer from the same input, so none of them has to ask
// another.
func DefaultSocketPath() (string, error) {
	home, err := ConfigHomePath()
	if err != nil {
		return "", err
	}
	scope, err := SocketScope()
	if err != nil {
		return "", err
	}
	return socketPathFor(home, scope)
}

// New constructs a daemon.
func New(cfg Config) (*Daemon, error) {
	if cfg.SocketPath == "" {
		p, err := DefaultSocketPath()
		if err != nil {
			return nil, err
		}
		cfg.SocketPath = p
	}
	if cfg.IdleAfter == 0 {
		cfg.IdleAfter = DefaultIdleShutdown
	}
	if cfg.Dial == nil {
		cfg.Dial = client.DialAndRun
	}
	local := DefaultLocalPorts()
	if cfg.Local != nil {
		local = *cfg.Local
	}
	d := &Daemon{
		socketPath:          cfg.SocketPath,
		idleAfter:           cfg.IdleAfter,
		restartSavedOnStart: cfg.RestartSaved,
		restoreRemote:       cfg.RestoreRemote,
		noIdleShutdown:      cfg.NoIdleShutdown,
		tunnels:             map[string]*tunnel{},
		inspects:            map[string]*inspectHolder{},
		dial:                cfg.Dial,
		local:               local,
		stopped:             make(chan struct{}),
		events:              newEventHub(),
		stackEvents:         newEventHub(),
		started:             time.Now(),
	}
	d.remote = newRemoteManager(d, cfg)
	d.watch = newChangeWatch(d, cfg.ChangePoll)
	return d, nil
}

// SocketPath reports where this daemon listens.
func (d *Daemon) SocketPath() string { return d.socketPath }

// Run binds the socket and serves until ctx is cancelled, `daemon stop`
// arrives, or the idle period elapses with no live tunnels (CD-013).
func (d *Daemon) Run(ctx context.Context) error {
	if err := d.bind(); err != nil {
		return err
	}
	defer d.shutdown()

	d.tunnelCtx, d.cancelAllFns = context.WithCancel(context.Background())
	defer d.cancelAllFns()

	d.armIdle()

	// One connection carries any number of requests (keep-alive), so a client
	// with several steps does not reconnect between them -- a reconnect is
	// where CD-011's stale-socket handling and the spawn race live.
	srv := &http.Server{
		Handler:           d.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	// Register the handed-over names before serving the first status, connect
	// or shutdown request. The actual network dials still run asynchronously.
	var handed map[string]bool
	if d.restartSavedOnStart {
		handed = d.restoreHandoff()
	}
	go func() { _ = srv.Serve(d.listener) }()
	go d.idleWatch()
	go d.watch.run(d.stopped)
	if d.restartSavedOnStart {
		go d.restartSaved(handed)
	}
	if d.restoreRemote {
		d.remote.restore() // RM-051
	}

	select {
	case <-ctx.Done():
	case <-d.stopped:
	}
	// Streams end on d.stopped and say why; Shutdown waits for them to have
	// said it, and Close ends whatever is still open after that.
	d.beginStopping()
	d.cancelAllFns()
	d.remote.shutdown()
	d.shutdown()
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	_ = srv.Close()
	return nil
}

// bind creates the listening socket. Exclusive creation is the mutual
// exclusion (CD-010). CD-011: a socket left behind by a crash or a reboot is
// removed and the bind retried once, because neither should need manual
// cleanup — but only after confirming nothing answers on it, so a live daemon
// is never unlinked out from under itself.
func (d *Daemon) bind() error {
	ln, err := listenIPC(d.socketPath)
	if err == nil {
		d.listener = ln
		return nil
	}
	if !isAddrInUse(err) {
		return fmt.Errorf("bind %s: %w", d.socketPath, err)
	}
	dctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	if c, derr := dialIPC(dctx, d.socketPath); derr == nil {
		_ = c.Close()
		// Another daemon holds it, and CD-010 says there is exactly one.
		return fmt.Errorf("%w: another daemon already owns %s", ErrAlreadyRunning, d.socketPath)
	}
	removeStale(d.socketPath)
	ln2, err2 := listenIPC(d.socketPath)
	if err2 != nil {
		return fmt.Errorf("bind %s after removing a stale socket: %w", d.socketPath, err2)
	}
	d.listener = ln2
	return nil
}

// ErrAlreadyRunning reports that another daemon owns this config home's socket
// (CD-010). The spawning client treats it as success: a daemon is running,
// which is all `connect` needed.
var ErrAlreadyRunning = errors.New("daemon: already running")

func (d *Daemon) shutdown() {
	d.closeOnce.Do(func() {
		if d.listener != nil {
			_ = d.listener.Close()
		}
		// The inspector page goes with the daemon, and with it every
		// session: nothing it showed outlives the memory it came from.
		d.mu.Lock()
		w := d.web
		d.mu.Unlock()
		w.close()
		// A Unix socket outlives its process; leaving it behind is what makes
		// the next start take the CD-011 stale path for no reason.
		removeStale(d.socketPath)
		select {
		case <-d.stopped:
		default:
			close(d.stopped)
		}
	})
}

// closeTunnel cancels a tunnel and forgets it, returning what it looked like
// once closed. Every teardown goes through here -- `disconnect`, `disconnect
// --all`, and an attached client going away -- because three copies of "cancel,
// wait, forget" would eventually disagree about one of the three steps.
//
// It waits for the supervisor to unwind so the reply means the tunnel is
// actually closed, not merely asked to close: a `disconnect` that returns
// early reads as a no-op to anyone who runs `ps` immediately afterwards.
func (d *Daemon) closeTunnel(name string) (TunnelInfo, bool) { return d.closeTunnelIf(name, nil) }

// closeTunnelIf is closeTunnel for the tunnel under name only when match says
// it is the one meant. Remote closes go through here (RM-041, RM-044): between
// deciding to close a remote-opened run and closing it, the name may have been
// opened again from this machine, and that tunnel is not the one to close.
func (d *Daemon) closeTunnelIf(name string, match func(*tunnel) bool) (TunnelInfo, bool) {
	d.mu.Lock()
	t, ok := d.tunnels[name]
	if ok && match != nil && !match(t) {
		ok = false
	}
	if ok {
		delete(d.tunnels, name)
	}
	d.mu.Unlock()
	if !ok {
		return TunnelInfo{}, false
	}
	if t.cancel != nil {
		t.cancel()
	}
	select {
	case <-t.done:
	case <-time.After(3 * time.Second):
	}
	d.releaseInspect(name)
	info := t.info()
	d.publishTunnel(EventRemoved, info)
	d.remote.changed()
	d.armIdle()
	return info, true
}

// snapshot lists every tunnel, ordered by name so `ps` output is stable
// between invocations — an unordered map would reshuffle the rows on every
// call and make the listing unreadable and undiffable.
func (d *Daemon) snapshot() []TunnelInfo {
	d.mu.Lock()
	out := make([]TunnelInfo, 0, len(d.tunnels))
	for _, t := range d.tunnels {
		out = append(out, t.info())
	}
	d.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// beginStopping marks the daemon as on its way down and tells /events
// subscribers, once, before any tunnel is cancelled.
func (d *Daemon) beginStopping() {
	if d.stopping.CompareAndSwap(false, true) {
		d.events.publish(Event{Type: EventTypeDaemon, Action: EventStopping})
	}
}

// Stop closes every tunnel and shuts the daemon down.
func (d *Daemon) Stop() {
	d.beginStopping()
	if d.cancelAllFns != nil {
		d.cancelAllFns()
	}
	d.shutdown()
}

// liveTunnels counts the tunnels that keep the daemon alive (CD-013).
func (d *Daemon) liveTunnels() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, t := range d.tunnels {
		if t.live() {
			n++
		}
	}
	return n
}

// idlePausedBy says what keeps the daemon from counting down to its idle
// shutdown: started never to (D5), live tunnels, or clients following /events
// (CD-013). Empty when nothing does.
func (d *Daemon) idlePausedBy() string {
	switch {
	case d.noIdleShutdown:
		return IdlePausedDisabled
	case d.liveTunnels() > 0:
		return IdlePausedTunnels
	case d.remote.anyEnabled():
		return IdlePausedRemote
	case d.events.count() > 0:
		return IdlePausedSubscribers
	}
	return ""
}

// armIdle restarts the countdown when nothing keeps the daemon up, and cancels
// it when something does. CD-013: a new connection during the countdown
// cancels it.
func (d *Daemon) armIdle() {
	if d.idlePausedBy() != "" {
		d.idleDeadline.Store(nil)
		return
	}
	t := time.Now().Add(d.idleAfter)
	d.idleDeadline.Store(&t)
}

func (d *Daemon) idleWatch() {
	// The tick has to be fine enough that the countdown `daemon status`
	// reports is not visibly wrong, and coarse enough to cost nothing.
	tk := time.NewTicker(500 * time.Millisecond)
	defer tk.Stop()
	for {
		select {
		case <-d.stopped:
			return
		case <-tk.C:
			if d.idlePausedBy() != "" {
				d.idleDeadline.Store(nil)
				continue
			}
			dl := d.idleDeadline.Load()
			if dl == nil {
				// Everything just went quiet; start counting.
				d.armIdle()
				continue
			}
			if !time.Now().Before(*dl) {
				d.Stop()
				return
			}
		}
	}
}

// IdleCountdown reports the time remaining before idle shutdown, or -1 when no
// countdown is running because tunnels are live (CD-014).
func (d *Daemon) IdleCountdown() time.Duration {
	if d.idlePausedBy() != "" {
		return -1
	}
	dl := d.idleDeadline.Load()
	if dl == nil {
		return -1
	}
	if rem := time.Until(*dl); rem > 0 {
		return rem
	}
	return 0
}

func ptr[T any](v T) *T { return &v }
