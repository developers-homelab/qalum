package commands

import (
	"bytes"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/daemon"
)

func TestDaemonRestartSaysWhatCameBackAndWhatDidNot(t *testing.T) {
	// CD-130: every tunnel the old daemon held is accounted for, and one that
	// did not come back says why and how to reopen it.
	var b bytes.Buffer
	printHandoff(&b, daemon.ShutdownResult{
		Restored: []string{"api", "web"},
		Reattach: []string{"fg"},
		NotRestored: []daemon.ShutdownNotRestored{
			{Name: "ci", ReasonCode: daemon.NotRestoredToken},
			{Name: "rm", ReasonCode: daemon.NotRestoredRemote},
			{Name: "shop-web", ReasonCode: daemon.NotRestoredAttachedStack},
			{Name: "new", ReasonCode: "a_reason_from_a_newer_daemon"},
		},
	})
	out := b.String()
	for _, want := range []string{
		"brought back on the new daemon: api, web",
		"reopens it: fg",
		"ci: it uses the API key in QALUM_TOKEN",
		"rm: a server's Remote opened it",
		"shop-web: a qalum compose up running in the foreground held it",
		"new: a_reason_from_a_newer_daemon",
		"qalum connect <name>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestDaemonRestartWithEverythingBackSaysNothingAboutReopening(t *testing.T) {
	var b bytes.Buffer
	printHandoff(&b, daemon.ShutdownResult{Restored: []string{"web"}})
	if out := b.String(); strings.Contains(out, "connect <name>") || strings.Contains(out, "not brought back") {
		t.Fatalf("nothing was left behind, yet:\n%s", out)
	}
}
