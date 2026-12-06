// Package connect holds the vocabulary and the rendering of opening a tunnel:
// the five-state model (CD-020), the NDJSON event shape (CD-034), and the
// established block (§6.2).
//
// It does not open tunnels. Both `connect` and `connect -d` hand the request
// to the daemon, which is what lets `ps` see either of them and what stops two
// terminals from opening the same connection at once. The in-process tunnel
// this package used to run was the reason `ps` had nothing to list, and it is
// gone rather than kept as a second way to do the same thing.
package connect

import (
	"fmt"
	"io"
	"net"
	"strconv"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
)

// State is one of the five tunnel states (CD-020).
type State string

const (
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
	StateFailed       State = "failed" // terminal; will not retry (CLI-003)
	StateStopped      State = "stopped"
)

// Event is one NDJSON line emitted by `connect --json` (CD-034).
type Event struct {
	Event     string `json:"event"`
	Name      string `json:"name,omitempty"`
	Requested string `json:"requested,omitempty"`
	Allocated string `json:"allocated,omitempty"`
	Public    string `json:"public,omitempty"`
	Local     int    `json:"local,omitempty"`
	State     State  `json:"state,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Retryable bool   `json:"retryable"` // CD-035: present on EVERY failure event (incl. false — no omitempty)
	Attempt   int    `json:"attempt,omitempty"`
	NextInMs  int    `json:"next_in_ms,omitempty"`
	Ts        string `json:"ts"`
}

// EstablishedView is everything the §6.2 block renders. It is built from
// primitives rather than from a client or daemon type so that one function
// renders both modes. Two renderers would drift, and the first thing to go
// would be the requested/allocated pair that invariant 7 keeps visible.
type EstablishedView struct {
	ServerName string
	ServerHost string
	Requested  string
	Allocated  string
	Public     string
	Protocol   string
	Local      int
	// Detached says the tunnel outlives this command. The closing line says
	// which it is, because "connected" alone leaves the user guessing whether
	// closing the terminal closes the tunnel — and the answer differs.
	Detached bool
	// Auto is set for an automatic port (CD-095): which server was found, so
	// the user can tell it is the one they meant.
	Auto *AutoView
	// Name is the connection's name, for the command the inspect line names.
	Name string
	// Inspect says the tunnel records its requests (CD-100): InspectOn, or
	// InspectFromLocal when a local config turned it on (CD-104), which
	// the line says so that a cloned repository cannot turn recording on
	// unseen. Empty when it does not record.
	Inspect string
}

// Values of EstablishedView.Inspect.
const (
	InspectOn        = "on"
	InspectFromLocal = "local"
)

// AutoView is the server an automatic port was found on.
type AutoView struct {
	Host    string // 127.0.0.1 or ::1 (CD-097)
	PID     int
	Process string
	Dir     string
}

// PrintEstablished renders the §6.2 block: what was asked for, what was
// allocated, where it is reachable, and what it forwards to.
func PrintEstablished(w io.Writer, v EstablishedView) {
	fmt.Fprintf(w, "\n  %s\n", i18n.T("connect.established.server", "Name", v.ServerName, "Host", v.ServerHost))
	if v.Requested != "" && v.Allocated != v.Requested {
		// Invariant 7: a requested prefix is not a claim, so the allocated one
		// never appears without it.
		fmt.Fprintf(w, "  %s\n", i18n.T("connect.established.appTaken",
			"Requested", v.Requested, "Arrow", markArrow, "Allocated", v.Allocated, "Warn", markWarn))
	} else {
		fmt.Fprintf(w, "  %s\n", i18n.T("connect.established.app", "Allocated", v.Allocated))
	}
	if v.Public != "" {
		fmt.Fprintf(w, "  %s\n", i18n.T("connect.established.public", "Public", v.Public))
	}
	if a := v.Auto; a != nil {
		fmt.Fprintf(w, "  %s\n", i18n.T("connect.established.forwardAuto",
			"Arrow", markArrow, "Proto", orDefault(v.Protocol, "http"),
			"Addr", net.JoinHostPort(a.Host, strconv.Itoa(v.Local)),
			"PID", a.PID, "Process", orDefault(a.Process, "?"), "Dir", a.Dir))
	} else {
		fmt.Fprintf(w, "  %s\n", i18n.T("connect.established.forward",
			"Arrow", markArrow, "Proto", orDefault(v.Protocol, "http"), "Port", v.Local))
	}
	switch v.Inspect {
	case InspectOn:
		fmt.Fprintf(w, "  %s\n", i18n.T("connect.established.inspect", "Dot", markDot, "Name", v.Name))
	case InspectFromLocal:
		fmt.Fprintf(w, "  %s\n", i18n.T("connect.established.inspectLocal", "Dot", markDot, "Name", v.Name))
	}
	// CD-022: a fixed part of the output rather than a prompt. A prompt trains
	// users to dismiss it; a permanent line does not interrupt and stays true.
	fmt.Fprintf(w, "\n  %s  %s\n", markWarn, i18n.T("connect.publicWarning"))
	if v.Detached {
		fmt.Fprintf(w, "\n  %s\n\n", i18n.T("connect.established.detached", "Dot", markDot))
		return
	}
	fmt.Fprintf(w, "\n  %s\n\n", i18n.T("connect.established.attached", "Dot", markDot))
}

// Output marks, named so the format strings stay readable.
const (
	markWarn  = "\u26a0" // ⚠
	markArrow = "\u2192" // →
	markDot   = "\u00b7" // ·
)

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// PublicWarning is the English of the CD-022 statement that the upstream is
// now publicly reachable (SEC-006). It is a fixed part of the output, not a
// prompt; PrintEstablished renders it from the catalogue, and a test holds the
// two equal.
const PublicWarning = "the upstream is now publicly reachable; anyone with the URL can reach it"
