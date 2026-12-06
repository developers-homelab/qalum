// package config is the CLI-side configuration home. It manages local state
// only — server connections and the active server. Top-level nouns (app,
// domain) call the server and live elsewhere. The shape of the command tells
// the user where state lives (invariant 2 of the CLI design).
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// DirName is the config home under the user home directory, and FileName the
// state file inside it. Written out: `~/.qalum/config` (CD-018).
const (
	DirName  = ".qalum"
	FileName = "config"
)

// Home is the CLI config home: $QALUM_CONFIG_HOME, or `~/.qalum`.
//
// One path, character for character the same on all three platforms. It is
// deliberately not os.UserConfigDir(), which answers a different question --
// where does this operating system keep application configuration -- and so
// gives three different answers, each of which buries `qalum` under a
// system directory instead of the other way round. A path a person can type
// from memory, and a runbook that reads the same whichever machine it was
// written on, are worth more here than following each platform's convention.
func Home() (string, error) {
	if v := os.Getenv("QALUM_CONFIG_HOME"); v != "" {
		return v, nil
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config home: %w", err)
	}
	return filepath.Join(dir, DirName), nil
}

// legacyHome is where state lived before it moved to ~/.qalum: the
// per-platform os.UserConfigDir(). Nothing writes there; it exists so an
// existing install is carried across once rather than coming up empty with no
// explanation. An explicit QALUM_CONFIG_HOME has no legacy -- the caller
// said where to look.
func legacyHome() string {
	if os.Getenv("QALUM_CONFIG_HOME") != "" {
		return ""
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "qalum")
}

// EnsureHome creates the config home directory if missing.
func EnsureHome() (string, error) {
	h, err := Home()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(h, 0o700); err != nil {
		return "", err
	}
	return h, nil
}

// ConfigHomeFile is the single state file under the home: `~/.qalum/config`.
func ConfigHomeFile() (string, error) {
	h, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, FileName), nil
}

// ServerEntry is a configured server: a name and its control host.
type ServerEntry struct {
	Name string `json:"name" yaml:"name"`
	Host string `json:"host" yaml:"host"`
}

// ConnectionEntry is a local shortcut: server + requested prefix + local
// upstream. Removing one never touches the server registry (invariant 11).
type ConnectionEntry struct {
	Name string `json:"name"`
	// A connection names no server: which server a run opens on is the
	// run's choice -- --server, else the effective default (CD-091). A
	// "server" key an older version wrote is ignored when read and not
	// written back.
	App string `json:"app"`
	// ServiceHost is what the tunnel forwards to (CD-024). Empty is
	// 127.0.0.1, so an existing configuration keeps working unchanged.
	ServiceHost string `json:"serviceHost,omitempty"`
	// ServicePort is the local port. On disk it is a number, or the string
	// "auto" in a local config (CD-094), which sets ServiceAuto and leaves
	// this 0: the port is whatever the server started under the root is listening on
	// when the tunnel opens.
	ServicePort int `json:"servicePort"`
	// ServiceAuto is servicePort "auto". It has no key of its own; the JSON
	// methods below read and write it through servicePort.
	ServiceAuto bool `json:"-"`
	// ServiceDir narrows an automatic port to servers started in this
	// directory, relative to the local config's root (CD-096). Empty is the root.
	ServiceDir string `json:"serviceDir,omitempty"`
	// ServicePortRange narrows an automatic port to "lo-hi" (CD-096).
	ServicePortRange string `json:"servicePortRange,omitempty"`
	ServiceProtocol  string `json:"serviceProtocol,omitempty"`
	ServiceSNI       string `json:"serviceSni,omitempty"`
	ServiceTLSVerify bool   `json:"serviceTlsVerify,omitempty"`
	RandomFallback   string `json:"randomFallback,omitempty"` // reject|accept
	// Detach makes this connection run in the background without `-d`.
	// Whether a tunnel is long-lived is a property of the connection, not of
	// how it happened to be invoked: a connection that exists to stay up
	// should not depend on the caller remembering a flag.
	Detach bool `json:"detach,omitempty"`
	// Inspect records the requests this connection's tunnel forwards, for
	// `qalum inspect` and the inspector page (CD-100). Off unless set: it
	// is a development aid, and most tunnels only need to forward.
	Inspect bool `json:"inspect,omitempty"`
	// InspectMaxEntries and InspectMaxMB bound what is kept (CD-102); 0 is
	// the default of 100 requests and 32 MB.
	InspectMaxEntries int `json:"inspectMaxEntries,omitempty"`
	InspectMaxMB      int `json:"inspectMaxMB,omitempty"`
	// Restart is what the daemon does with this connection when it starts
	// (CD-121): RestartNo (empty), RestartAlways or RestartUnlessStopped,
	// named after Docker's. Only the user config: the daemon reads
	// nothing else.
	Restart string `json:"restart,omitempty"`
	// LocalRoot is the root of the local config whose config this connection came
	// from, and empty for one from the user config. It is where the
	// file was found rather than anything the file says, so it is never
	// stored: a local config that named its own root could point an
	// automatic port at any directory on the machine.
	LocalRoot string `json:"-"`
}

// Restart policies (CD-121), as Docker names them. A tunnel that drops is
// reconnected under every policy, as it always was (CLI-002, Docker's
// on-failure); the policy is what the daemon does when it starts.
const (
	// RestartNo leaves the connection until somebody connects it.
	RestartNo = "no"
	// RestartAlways connects it whenever the daemon starts, however it last
	// ended.
	RestartAlways = "always"
	// RestartUnlessStopped connects it when the daemon starts, unless it
	// last ended because the user disconnected it or the server closed it.
	RestartUnlessStopped = "unless-stopped"
)

// ValidRestart reports whether s is a restart policy; empty is RestartNo.
func ValidRestart(s string) bool {
	switch s {
	case "", RestartNo, RestartAlways, RestartUnlessStopped:
		return true
	}
	return false
}

// State is the whole local state persisted under the config home.
type State struct {
	CurrentServer  string                     `json:"currentServer"`
	Servers        map[string]ServerEntry     `json:"servers"`
	Connections    map[string]ConnectionEntry `json:"connections"`
	Interactive    *bool                      `json:"interactive,omitempty"`
	Language       string                     `json:"language,omitempty"`
	RandomFallback string                     `json:"randomFallback,omitempty"`
	// DaemonIdle is the CD-013 idle period, as a Go duration ("5m", "30s").
	// CD-013 calls the period configurable, so it has to be settable from
	// somewhere the user can reach; empty means the 5 minute default.
	DaemonIdle string `json:"daemonIdle,omitempty"`
	// InspectPort is where the inspector page listens (CD-107); 0 is 4653.
	// Personal, like language: a local config file cannot set it.
	InspectPort int `json:"inspectPort,omitempty"`
	// CliPluginsExtraDirs are directories searched for CLI plugins before
	// `<config home>/cli-plugins` and the cli-plugins next to the qalum
	// executable (CD-129), in order; Docker's key of the same
	// name. Absolute paths only. Personal, like language: a local config is a
	// stranger's file, and a directory it named would be code `qalum` runs.
	CliPluginsExtraDirs []string `json:"cliPluginsExtraDirs,omitempty"`
}

// DefaultState returns a fresh State with safe defaults (randomFallback=reject).
func DefaultState() *State {
	return &State{
		Servers:        map[string]ServerEntry{},
		Connections:    map[string]ConnectionEntry{},
		RandomFallback: "reject", // CD-009 default
	}
}

// ErrNotFound is returned when a local entry is missing.
var ErrNotFound = errors.New("config: not found")

// ErrAlreadyExists is returned when a local entry's key is taken.
var ErrAlreadyExists = errors.New("config: already exists")
