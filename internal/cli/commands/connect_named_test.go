package commands

import (
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// `connect <name>` for a saved connection asks the daemon to open it by name
// from this directory; these are the parts of that which are this command's
// own: the request it sends, and the question it asks when the daemon finds
// the automatic port's servers changed.

func TestTheRandomFlagsAreOneOverride(t *testing.T) {
	for _, tc := range []struct {
		refuse, accept bool
		fallback       string
		want           string // "" for none
	}{
		{false, false, "", ""},
		{true, false, "", "reject"},
		{false, true, "", "accept"},
		{false, false, "accept", "accept"},
		{false, false, "reject", "reject"},
		// Anything but accept refuses a substitute, as it always has.
		{false, false, "maybe", "reject"},
	} {
		got := randomOverride(tc.refuse, tc.accept, tc.fallback)
		if (got == nil) != (tc.want == "") || (got != nil && *got != tc.want) {
			t.Errorf("randomOverride(%v, %v, %q) = %v, want %q", tc.refuse, tc.accept, tc.fallback, got, tc.want)
		}
	}
}

func TestTheNamedRequestCarriesTheFlagsAsOverrides(t *testing.T) {
	isolatedHome(t)
	cmd, _ := connectCmdFor(t, "", "--app", "preview", "--service-port", "3001", "--service-tls-verify")
	conn := config.ConnectionEntry{Name: "web"}
	accept := "accept"
	n := namedOpenFor(cmd, conn, &config.Effective{State: config.DefaultState()},
		&daemon.AutoSpec{PID: 42}, false, true, true, &accept, true)
	o := n.req.Overrides
	if o == nil || *o.App != "preview" || *o.ServicePort != 3001 || !*o.ServiceTLSVerify || *o.RandomFallback != "accept" ||
		!o.Inspect || o.ServiceHost != nil || o.ServiceProtocol != nil {
		t.Fatalf("overrides = %+v", o)
	}
	if n.req.PID != 42 || !n.req.NoCheck || n.req.Detach == nil || !*n.req.Detach {
		t.Errorf("request = %+v", n.req)
	}
	// Nothing given, nothing overridden: the saved connection as it is.
	cmd, _ = connectCmdFor(t, "")
	if n := namedOpenFor(cmd, conn, &config.Effective{State: config.DefaultState()}, nil, false, false, false, nil, false); n.req.Overrides != nil || n.req.PID != 0 {
		t.Errorf("bare request = %+v", n.req)
	}
}

func TestChangedCandidatesAreAskedAboutOrListed(t *testing.T) {
	// CD-095, when the daemon's look differs from this command's.
	local, web, _ := autoLocal(t)
	conn, _ := autoConn(local)
	cands := []daemon.AutoCandidate{
		{Port: 5173, Host: "127.0.0.1", PID: 200, Process: "node", Cwd: web},
		{Port: 9229, Host: "127.0.0.1", PID: 201, Process: "node", Cwd: web},
	}
	cmd, out := connectCmdFor(t, "2\n", "--interactive")
	pid, err := chooseCandidate(cmd, conn, "repo/.qalum/config", cands, false)
	if err != nil || pid != 201 {
		t.Fatalf("asked: pid %d, %v\n%s", pid, err, out)
	}
	if !strings.Contains(out.String(), "5173") || !strings.Contains(out.String(), "9229") {
		t.Errorf("the question did not list both: %q", out)
	}
	for _, tc := range []struct {
		name string
		args []string
		json bool
	}{
		{"not interactive", []string{"--no-interactive"}, false},
		{"--json", []string{"--interactive"}, true},
	} {
		cmd, out := connectCmdFor(t, "1\n", tc.args...)
		_, err := chooseCandidate(cmd, conn, "repo/.qalum/config", cands, tc.json)
		var xe exitErr
		if !errorsAs(err, &xe) || xe.code != exitcode.UsageConfigError || !strings.Contains(xe.msg, "9229") ||
			!strings.Contains(xe.msg, "repo/.qalum/config") {
			t.Errorf("%s: err = %v, want exit 2 listing them and naming the file", tc.name, err)
		}
		if out.Len() != 0 {
			t.Errorf("%s: asked anyway: %q", tc.name, out)
		}
	}
}

func errorsAs(err error, xe *exitErr) bool {
	e, ok := err.(exitErr)
	if ok {
		*xe = e
	}
	return ok
}
