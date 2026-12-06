package daemon

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ipc.go holds the objects the daemon API carries -- what a tunnel is asked
// to be (TunnelSpec) and what it is (TunnelInfo) -- and how a client finds the
// daemon. The API itself is in api.go, server.go and client.go.

// State is one of the five CD-020 tunnel states. It lives here because the
// daemon owns the state machine: invariant 6 puts backoff and terminal-failure
// determination in the daemon, and the CLI only renders what it is told.
type State string

const (
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
	StateFailed       State = "failed"
	StateStopped      State = "stopped"
)

// TunnelSpec is a tunnel as a client asks for it (`POST /tunnels`).
//
// The credential is one of two (CD-118, plan §3.11). By default the daemon
// uses what this machine stores: Server names a server in the user's own
// config, and the daemon looks up its address and the approved device key
// itself -- so a client needs no credential of its own, and the key never
// travels, not even over the local socket. A client with an API key sends it
// as a token credential with the address it belongs to; the API key is the
// requesting command's, which is why the daemon never reads QALUM_TOKEN
// from its own environment: it was started by whichever command came first,
// and its environment would give the tunnel the wrong credential, or none.
//
// A spec is resolved: a server by name, a port as a number. To open a
// connection of a local config, or one with an automatic port, a client names
// the directory instead (`POST /connections/{name}/connect?dir=`,
// connect_named.go): the daemon resolves it with the CLI's code and never
// uses a working directory of its own.
type TunnelSpec struct {
	Name   string `json:"name"`
	Server string `json:"server"`
	// Credential is how the tunnel authenticates; nil is the stored one.
	Credential *CredentialSpec `json:"credential,omitempty"`

	// What the credential resolved to. The daemon fills these in; they are
	// never read from a request or written to a response.
	ServerHost string `json:"-"`
	Token      string `json:"-"`
	// DeviceKeyID names this machine's key (AUTH-002); the daemon reads the
	// private half from KeyDir itself.
	DeviceKeyID string `json:"-"`
	KeyDir      string `json:"-"`

	// Who opened the tunnel, filled in by the daemon and never read from a
	// request: a client cannot claim a tunnel is the Remote channel's (RM-044).
	// Origin is OriginRemote for a tunnel a server's Remote command opened,
	// with RemoteServer the server and RemoteID the id the server addressed
	// the connection by (remote.Operable); empty is OriginLocal.
	Origin       string `json:"-"`
	RemoteServer string `json:"-"`
	RemoteID     string `json:"-"`
	// Addresses are what the target resolved to when the Remote command
	// opened it; a remotely opened tunnel connects to nothing else (RM-055).
	Addresses []string `json:"-"`
	// Scope and Dir say which config a saved connection was opened from
	// (TunnelInfo.Scope, TunnelInfo.Dir), filled in by the daemon when it
	// resolves one by name; never read from a request.
	Scope string `json:"-"`
	Dir   string `json:"-"`
	// Stack and StackConnection say which stack's connection the tunnel is
	// (ST-030), filled in by the daemon when a stack goes up; never read
	// from a request, so no client can claim a tunnel for a stack.
	Stack           string `json:"-"`
	StackConnection string `json:"-"`

	App              string `json:"app"`
	AcceptRandom     bool   `json:"accept_random"`
	ServiceHost      string `json:"service_host,omitempty"`
	ServicePort      int    `json:"service_port"`
	ServiceProtocol  string `json:"service_protocol"`
	ServiceSNI       string `json:"service_sni"`
	ServiceTLSVerify bool   `json:"service_tls_verify"`
	// Detach asks the daemon to keep this tunnel after the requesting
	// connection closes. Without it the tunnel is attached: it lives exactly
	// as long as the connection that opened it, so Ctrl-C, a closed terminal
	// and a killed process all end it, which is one rule rather than three.
	Detach bool `json:"detach"`
	// Auto, when set, makes ServicePort an automatic one (CD-095): the port
	// the CLI found the service on. The daemon keeps it true for as
	// long as the tunnel lives (CD-098).
	Auto *AutoSpec `json:"auto,omitempty"`
	// Inspect is how this tunnel records exchanges; nil records nothing until
	// `inspect --enable` (CD-100).
	Inspect *InspectSpec `json:"inspect,omitempty"`
}

// AutoSpec is where an automatic port is looked for, and what was found.
type AutoSpec struct {
	// Dir is the directory whose servers are candidates (the local config's root, or
	// its serviceDir).
	Dir string `json:"dir"`
	// PortMin and PortMax bound the port; both 0 for no bound.
	PortMin int `json:"port_min,omitempty"`
	PortMax int `json:"port_max,omitempty"`
	// PID is the server found: forwarding stops the moment it exits.
	PID int `json:"pid"`
	// Process names it, for `ps` and the logs, and Cwd is where it was
	// started: inside Dir, and possibly a subdirectory of it.
	Process string `json:"process,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
}

// The credential a tunnel presents (AUTH-001), in the words `whoami --json`
// uses for its `kind`.
const (
	// CredentialDeviceKey is this machine's key, written by `qalum login`.
	CredentialDeviceKey = "device_key"
	// CredentialToken is an API key, created in the console and supplied in
	// QALUM_TOKEN (AUTH-004).
	CredentialToken = "token"
)

// The two kinds of CredentialSpec.
const (
	// CredentialStored uses this machine's approved device key for Server,
	// looked up by the daemon.
	CredentialStored = "stored"
	// CredentialToken (above) is an API key the client supplies.
)

// CredentialSpec is the credential a client asks a tunnel to present.
type CredentialSpec struct {
	// Kind is CredentialStored or CredentialToken.
	Kind string `json:"kind"`
	// Token and ServerHost, for CredentialToken: the API key and the server
	// address it belongs to. The token is never written back -- not in a
	// response, an event or a log line.
	Token      string `json:"token,omitempty"`
	ServerHost string `json:"server_host,omitempty"`
}

// CredentialKind names the credential this spec presents once the daemon has
// resolved it; empty means neither.
func (s TunnelSpec) CredentialKind() string {
	switch {
	case s.DeviceKeyID != "":
		return CredentialDeviceKey
	case s.Token != "":
		return CredentialToken
	}
	return ""
}

// InspectSpec is how a tunnel records exchanges (CD-100, CD-102).
type InspectSpec struct {
	Enabled    bool  `json:"enabled"`
	MaxEntries int   `json:"max_entries,omitempty"`
	MaxBytes   int64 `json:"max_bytes,omitempty"`
}

// ReplaySpec is what a replay changes about the recorded request (CD-106).
// Anything left empty is sent as it was recorded.
type ReplaySpec struct {
	Method string `json:"method,omitempty"`
	// Path replaces the path and, when it carries a "?", the query too.
	Path string `json:"path,omitempty"`
	// Header sets these headers, replacing every recorded value of each.
	Header map[string][]string `json:"header,omitempty"`
	// RemoveHeader drops these headers.
	RemoveHeader []string `json:"remove_header,omitempty"`
	// Body replaces the body when BodySet is true.
	Body    []byte `json:"body,omitempty"`
	BodySet bool   `json:"body_set,omitempty"`
}

// WebInfo is the inspector page's address and a sign-in link to it.
type WebInfo struct {
	Port int    `json:"port"`
	URL  string `json:"url"`
	// Login is a one-time link that signs a browser in; it works once, for
	// LoginTTLSeconds.
	Login           string `json:"login,omitempty"`
	LoginTTLSeconds int    `json:"login_ttl_seconds,omitempty"`
	// Started is set when this request started the page.
	Started bool `json:"started,omitempty"`
	// Revoked counts the sessions a revoke ended.
	Revoked int `json:"revoked,omitempty"`
	// FreePort, with ErrorPortInUse, is a port nearby that is free.
	FreePort int `json:"free_port,omitempty"`
}

// TunnelInfo is one `ps` row (§6.1). REQUESTED and PUBLIC are separate fields
// for the same reason they are separate columns: collapsing them hides a
// substituted prefix (invariant 7).
type TunnelInfo struct {
	Name      string `json:"name"`
	Server    string `json:"server"`
	Requested string `json:"requested"`
	Allocated string `json:"allocated,omitempty"`
	Public    string `json:"public,omitempty"`
	// LocalHost is the upstream this tunnel forwards to (CD-024). Empty means
	// loopback, which is the default and the ordinary case. It is a field of
	// its own rather than folded into Local so a script reading `local` keeps
	// getting a port.
	LocalHost string `json:"local_host,omitempty"`
	Local     int    `json:"local"`
	// LocalAuto is an automatic port (CD-095): Local is where the local config's
	// server is now, and moves when it does (CD-098).
	LocalAuto bool `json:"local_auto,omitempty"`
	// Waiting is an automatic port with no server to forward to. The tunnel
	// stays up and answers 503 until one is back; Local is 0 meanwhile.
	Waiting bool `json:"waiting,omitempty"`
	// ServiceDir is where an automatic port is looked for, and ServicePID the
	// server it forwards to now.
	ServiceDir string `json:"service_dir,omitempty"`
	ServicePID int    `json:"service_pid,omitempty"`
	State      State  `json:"state"`
	// Attempt and NextInMs are the reconnecting-only fields CD-021 requires:
	// `reconnecting` shows an attempt count and a countdown, `failed` shows
	// neither. They stay zero in every other state so a renderer cannot
	// accidentally present a dead tunnel as one working on the problem.
	Attempt  int    `json:"attempt,omitempty"`
	NextInMs int    `json:"next_in_ms,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// ReasonCode is what the failure was, at the granularity advice needs.
	// CD-036's exit codes are deliberately coarser: a refused prefix and a
	// tunnel closed from the console are both 5, and telling the second user
	// to try another name would send them to change something that was never
	// wrong (CN-054).
	ReasonCode string `json:"reason_code,omitempty"`
	// Credential is what the tunnel presents: CredentialDeviceKey or
	// CredentialToken. A refused credential has a different fix for each --
	// `login` replaces a device key and does nothing for an API key -- and the
	// `ps` asking is not the command that opened the tunnel, so its own
	// environment cannot say which one this was. Empty from a daemon built
	// before the field existed.
	Credential string `json:"credential,omitempty"`
	// AcceptRandom is whether the tunnel asked with a substitute prefix
	// acceptable (CD-009). A refused prefix is fixed by --random only when it
	// was not already in effect. Nil from a daemon built before the field: it
	// does not say, and a false there would misreport a tunnel opened with
	// --random.
	AcceptRandom *bool `json:"accept_random,omitempty"`
	// NoSubstitute is set on a failed row whose prefix the server refused
	// while saying it makes no substitute (HM-011): --random has no effect on
	// that server. Absent otherwise, and from a server or daemon that predates
	// the statement.
	NoSubstitute bool `json:"no_substitute,omitempty"`
	// Retryable has no omitempty: CD-035 requires it on every failure, and a
	// false that vanishes from the wire is the one value that matters most.
	Retryable bool  `json:"retryable"`
	Requests  int64 `json:"requests"`
	// Detached says nobody is holding this tunnel open. An attached tunnel
	// disappears when its terminal does, which is a materially different
	// thing to be looking at in `ps`, so the two are never rendered alike.
	Detached bool   `json:"detached"`
	Since    string `json:"since,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
	// Inspect is whether this tunnel is recording exchanges (CD-100).
	Inspect bool `json:"inspect"`
	// Origin is who opened it: OriginLocal (this machine), or OriginRemote (a
	// server's Remote command, RM-054). A remote one is closed when its
	// server's Remote channel stays down, is turned off, or is revoked
	// (RM-044); a local one never is. Empty from a daemon built before.
	Origin string `json:"origin,omitempty"`
	// InstanceID is new each time a tunnel is opened, so a Remote close names
	// this run of it and no other (RM-041).
	InstanceID string `json:"instance_id,omitempty"`
	// Scope is which config a tunnel of a saved connection came from:
	// ScopeGlobal (the user config) or ScopeLocal (a local config, whose root
	// is Dir). Empty for a tunnel described in full by its request.
	Scope string `json:"scope,omitempty"`
	// Dir is the local config's root with ScopeLocal, and the stack file's
	// directory with Stack.
	Dir string `json:"dir,omitempty"`
	// Stack is the stack the tunnel belongs to (ST-030), and StackConnection
	// the connection's name in its file. Whose a tunnel is, is read from
	// here, never from its name: `shop`'s `web-api` and `shop-web`'s `api`
	// are both `shop-web-api`.
	Stack           string `json:"stack,omitempty"`
	StackConnection string `json:"stack_connection,omitempty"`
}

// Values of TunnelInfo.Scope and of the API's `scope` parameter.
const (
	ScopeGlobal = "global"
	ScopeLocal  = "local"
)

// Values of TunnelInfo.Origin, the words the Remote snapshot uses (RM-031).
const (
	OriginLocal  = "local"
	OriginRemote = "remote"
)

// LogLine is one line of a tunnel's log stream.
type LogLine struct {
	Name string `json:"name"`
	Ts   string `json:"ts"`
	Text string `json:"text"`
}

// Status answers `daemon status` (CD-014).
type Status struct {
	Pid    int    `json:"pid"`
	Socket string `json:"socket"`
	// ConfigHome identifies the daemon's authoritative user-data source. It is
	// an absolute directory path only; no configuration or key contents leave.
	ConfigHome string `json:"config_home,omitempty"`
	Tunnels    int    `json:"tunnels"`
	// IdleInMs is the remaining idle countdown, or -1 when no countdown is
	// running. CD-014: a daemon that disappears without warning reads as a
	// bug, so the countdown has to be visible -- and so does why there is
	// none.
	IdleInMs int `json:"idle_in_ms"`
	// IdlePaused says what keeps the daemon up instead of counting down:
	// IdlePausedTunnels, IdlePausedRemote or IdlePausedSubscribers (CD-013,
	// RM-051). Empty while a countdown runs.
	IdlePaused string `json:"idle_paused,omitempty"`
	// Subscribers counts clients following GET /events.
	Subscribers int `json:"subscribers"`
	// Language and Interactive are the user config's personal settings
	// (CD-091: never a local config's), for a plugin to speak and ask as the
	// CLI would; empty when unset. Interactive is "true" or "false".
	Language    string `json:"language,omitempty"`
	Interactive string `json:"interactive,omitempty"`
	Version     string `json:"version"`
	Since       string `json:"since"`
}

// Refusals the daemon names in APIError.Code.
const (
	// ErrorAlreadyRunning: connect for a name whose tunnel is live (Q-1).
	// Tunnel carries that tunnel, so the CLI can say what state it is in.
	ErrorAlreadyRunning = "already_running"
	// ErrorNoSuchTunnel: disconnect or logs for a name this daemon does not
	// hold.
	ErrorNoSuchTunnel = "no_such_tunnel"
	// ErrorNoSuchExchange: an id the tunnel's record does not hold.
	ErrorNoSuchExchange = "no_such_exchange"
	// ErrorNotReplayable: the recorded request cannot be sent as it was --
	// its body was cut off, or it was an upgrade. Error carries which.
	ErrorNotReplayable = "not_replayable"
	// ErrorReplayFailed: the application could not be reached.
	ErrorReplayFailed = "replay_failed"
	// ErrorPortInUse: the inspector page's port is taken; Web.FreePort
	// suggests another.
	ErrorPortInUse = "port_in_use"
)

// Version is the daemon build identity reported by `daemon status` and
// GET /version. The qalum binary sets it from the CLI's version when it
// starts (internal/cli/commands, root.go), so the two are one value; nothing
// sets it with -ldflags. The default is only what this package's tests see.
var Version = "dev"

// ErrNoDaemon indicates no daemon is currently running. CD-015 turns this into
// "not running" and exit 0 for every read-only command, rather than an error.
var ErrNoDaemon = errors.New("daemon: not running")

// ErrDaemonBusy means a daemon holds the socket and did not answer in time. It
// is not ErrNoDaemon: the daemon is there with whatever tunnels it holds, and
// a read-only command that reported "not running" would be stating something
// false. That is how `ps` once listed no tunnels while `connect` refused to
// open one that was live.
var ErrDaemonBusy = errors.New("daemon: not answering")

// ErrDaemonGone means the daemon closed the connection mid-exchange.
var ErrDaemonGone = errors.New("daemon: connection closed before a reply")

// ErrStaleSocket means a socket file is present with nothing listening behind
// it: what a crash or a reboot leaves (CD-011). Only Probe reports it; Connect
// removes the socket instead.
var ErrStaleSocket = errors.New("daemon: stale socket")

// Probe reports whether a daemon answers at socketPath, and changes nothing to
// find out: it never starts a daemon (CD-015) and never removes a stale socket,
// which it reports as ErrStaleSocket. It exists for `doctor`, which reports and
// suggests the corrective command but does not act (§3.5) -- going through
// Connect would clear the stale socket before doctor could see it, and CD-040
// puts "stale socket present" in doctor's scope.
func Probe(ctx context.Context, socketPath string) error {
	c, err := dialIPC(ctx, socketPath)
	if err == nil {
		_ = c.Close()
		return nil
	}
	if isStale(socketPath, err) {
		return ErrStaleSocket
	}
	if isNotRunning(err) {
		return ErrNoDaemon
	}
	if isBusy(err) {
		return busyError(socketPath, err)
	}
	return fmt.Errorf("dial daemon at %s: %w", socketPath, err)
}

func busyError(socketPath string, err error) error {
	return fmt.Errorf("%w at %s: %v", ErrDaemonBusy, socketPath, err)
}

// nowRFC3339 is the single timestamp format on the wire.
func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }
