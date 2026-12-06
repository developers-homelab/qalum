package connect

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
)

// This package no longer opens tunnels — the daemon does, in both modes — so
// what is left to test is the vocabulary and the rendering. The classifier
// tests that used to live here moved with the code to internal/cli/failure;
// the URL builders moved to internal/cli/client. Neither lost coverage.

// --- CD-035: retryable on every failure event -------------------------------

func TestAFailureEventAlwaysCarriesRetryable(t *testing.T) {
	// The field has no omitempty for one reason: `false` is the value that
	// matters most, and a false that vanishes from the wire leaves a machine
	// consumer unable to tell "will not retry" from "nobody said".
	b, err := json.Marshal(Event{Event: "failed", Name: "demo", Reason: "invalid credential"})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(b), `"retryable":false`) {
		t.Fatalf("event = %s, want an explicit retryable:false (CD-035)", b)
	}
}

func TestRetryableIsCarriedWhenTrue(t *testing.T) {
	b, _ := json.Marshal(Event{Event: "failed", Reason: "connection refused", Retryable: true})
	if !strings.Contains(string(b), `"retryable":true`) {
		t.Fatalf("event = %s, want retryable:true", b)
	}
}

// --- CD-020: the five states --------------------------------------------------

func TestTheStateNamesAreTheDesignsNames(t *testing.T) {
	// CD-020 fixes these five. Renaming one silently breaks every consumer
	// filtering on it, and `ps` renders from the same vocabulary.
	for got, want := range map[State]string{
		StateConnecting:   "connecting",
		StateConnected:    "connected",
		StateReconnecting: "reconnecting",
		StateFailed:       "failed",
		StateStopped:      "stopped",
	} {
		if string(got) != want {
			t.Errorf("state = %q, want %q", got, want)
		}
	}
}

func TestReconnectingAndFailedAreDistinctStates(t *testing.T) {
	// CD-021's premise: they must not be the same value wearing different
	// text. One recovers on its own and one never will.
	if StateReconnecting == StateFailed {
		t.Fatal("reconnecting and failed are the same value")
	}
}

// --- CD-022 / §6.2: the established block -------------------------------------

func TestTheBlockStatesThePublicExposure(t *testing.T) {
	// CD-022: `connect` MUST say the upstream is now publicly reachable, as a
	// fixed part of the output rather than a prompt.
	var b bytes.Buffer
	PrintEstablished(&b, EstablishedView{
		ServerName: "work", ServerHost: "https://control.example.com",
		Requested: "demo", Allocated: "demo",
		Public: "https://demo.tunnel.example.com", Local: 3000,
	})
	if !strings.Contains(b.String(), PublicWarning) {
		t.Fatalf("block = %q, want the CD-022 statement", b.String())
	}
}

func TestTheBlockNamesTheServerAnAutomaticPortFound(t *testing.T) {
	// CD-099: the user can tell from the block that it is the server they
	// meant, and an IPv6-only one reads as an address, not a mangled port.
	var b bytes.Buffer
	PrintEstablished(&b, EstablishedView{
		ServerName: "work", ServerHost: "https://control.example.com", Requested: "demo", Allocated: "demo",
		Local: 5174, Auto: &AutoView{Host: "::1", PID: 4242, Process: "node", Dir: "/src/app"},
	})
	for _, want := range []string{"http://[::1]:5174", "pid 4242 node", "/src/app"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("block = %q, want %q", b.String(), want)
		}
	}
}

func TestPublicWarningNamesWhoCanReachIt(t *testing.T) {
	// SEC-006. "exposed" alone does not tell a reader what to do; naming that
	// anyone with the URL can reach it does.
	for _, want := range []string{"publicly reachable", "anyone with the URL"} {
		if !strings.Contains(PublicWarning, want) {
			t.Errorf("PublicWarning = %q, want it to mention %q", PublicWarning, want)
		}
	}
}

func TestASubstitutedPrefixShowsBothNames(t *testing.T) {
	// Invariant 7 / CD-008: a requested prefix is not a claim. Showing only
	// what was allocated hides that the user is about to share a different URL
	// from the one they asked for.
	var b bytes.Buffer
	PrintEstablished(&b, EstablishedView{
		ServerName: "work", ServerHost: "https://control.example.com",
		Requested: "demo", Allocated: "demo-2",
		Public: "https://demo-2.tunnel.example.com", Local: 3000,
	})
	out := b.String()
	if !strings.Contains(out, "demo") || !strings.Contains(out, "demo-2") {
		t.Fatalf("block = %q, want both the requested and the allocated prefix", out)
	}
	if !strings.Contains(out, "already taken") {
		t.Fatalf("block = %q, want it to say why the name changed", out)
	}
}

func TestAnUnsubstitutedPrefixIsNotRenderedAsAChange(t *testing.T) {
	var b bytes.Buffer
	PrintEstablished(&b, EstablishedView{
		ServerName: "work", ServerHost: "h", Requested: "demo", Allocated: "demo", Local: 3000,
	})
	if strings.Contains(b.String(), "already taken") {
		t.Fatalf("block = %q, want no substitution notice when nothing was substituted", b.String())
	}
}

func TestTheClosingLineSaysWhichModeThisIs(t *testing.T) {
	// The two modes differ in exactly the thing a user needs to know here:
	// whether closing this terminal closes the tunnel. Rendering them alike
	// would leave that unanswerable from the output.
	var detached, attached bytes.Buffer
	PrintEstablished(&detached, EstablishedView{ServerName: "w", ServerHost: "h", Allocated: "demo", Local: 1, Detached: true})
	PrintEstablished(&attached, EstablishedView{ServerName: "w", ServerHost: "h", Allocated: "demo", Local: 1, Detached: false})

	if !strings.Contains(detached.String(), "detached") {
		t.Fatalf("detached block = %q, want it to say so", detached.String())
	}
	if !strings.Contains(detached.String(), "qalum ps") {
		t.Fatalf("detached block = %q, want it to point at ps", detached.String())
	}
	if !strings.Contains(attached.String(), "attached") {
		t.Fatalf("attached block = %q, want it to say so", attached.String())
	}
	if !strings.Contains(attached.String(), "Ctrl-C") {
		t.Fatalf("attached block = %q, want it to say what ends the tunnel", attached.String())
	}
	if strings.Contains(attached.String(), "detached") {
		t.Fatalf("attached block = %q, want it not to claim to be detached", attached.String())
	}
}

func TestTheBlockNamesTheLocalTarget(t *testing.T) {
	// CD-002: the forward line names 127.0.0.1, not localhost, because that is
	// what the client actually dials.
	var b bytes.Buffer
	PrintEstablished(&b, EstablishedView{ServerName: "w", ServerHost: "h", Allocated: "demo", Local: 3000})
	if !strings.Contains(b.String(), "127.0.0.1:3000") {
		t.Fatalf("block = %q, want the local target spelled out", b.String())
	}
}

func TestTheProtocolDefaultsToHTTP(t *testing.T) {
	var b bytes.Buffer
	PrintEstablished(&b, EstablishedView{ServerName: "w", ServerHost: "h", Allocated: "demo", Local: 3000})
	if !strings.Contains(b.String(), "http://127.0.0.1:3000") {
		t.Fatalf("block = %q, want http assumed when no protocol is given", b.String())
	}
}

func TestAnHTTPSUpstreamIsRenderedAsHTTPS(t *testing.T) {
	var b bytes.Buffer
	PrintEstablished(&b, EstablishedView{ServerName: "w", ServerHost: "h", Allocated: "demo", Local: 8443, Protocol: "https"})
	if !strings.Contains(b.String(), "https://127.0.0.1:8443") {
		t.Fatalf("block = %q, want the configured protocol", b.String())
	}
}

func TestPublicWarningConstMatchesTheCatalogue(t *testing.T) {
	// PrintEstablished renders the catalogue entry, and the constant is what the
	// rest of the code and its tests refer to. They must say the same thing.
	if got := i18n.T("connect.publicWarning"); got != PublicWarning {
		t.Errorf("catalogue = %q, const = %q", got, PublicWarning)
	}
}
