package commands

import (
	"bytes"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/spf13/cobra"
)

// connectWith returns the connect command with args parsed, so the helpers can
// be asked about it the way RunE asks.
func connectWith(t *testing.T, in string, args ...string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	cmd := find(t, "connect")
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatalf("ParseFlags %v: %v", args, err)
	}
	var out bytes.Buffer
	cmd.SetIn(strings.NewReader(in))
	cmd.SetErr(&out)
	cmd.SetOut(&out)
	return cmd, &out
}

func savedWeb() config.ConnectionEntry {
	return config.ConnectionEntry{
		Name: "web", App: "web",
		ServiceHost: "10.0.0.5", ServicePort: 3000,
		ServiceProtocol: "https", ServiceSNI: "app.local", ServiceTLSVerify: true,
		RandomFallback: "accept",
	}
}

// A saved connection with flags: the flags override this run, and a flag that
// was not given leaves the saved value alone -- including the ones whose flag
// default differs from what is saved (https, TLS verify, the host).
func TestConnectFlagsOverrideOnlyWhatWasGiven(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	st.Connections["web"] = savedWeb()
	saveState(t, st)

	cmd, _ := connectWith(t, "", "--service-port", "4000", "--app", "other")
	got, quick, err := resolveConnect(cmd, st, "web")
	if err != nil || quick {
		t.Fatalf("resolveConnect = quick %v, err %v; want a saved connection with overrides", quick, err)
	}
	want := savedWeb()
	want.ServicePort, want.App = 4000, "other"
	if got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if loadState(t).Connections["web"] != savedWeb() {
		t.Error("an override was written back to the saved connection")
	}
}

// CD-094: a port given on the command line is this run's port, and nothing
// automatic is looked for -- nor are the settings that only narrow an
// automatic port left behind to be refused as misplaced.
func TestAGivenServicePortOverridesAnAutomaticOne(t *testing.T) {
	st := config.DefaultState()
	st.Connections["web"] = config.ConnectionEntry{Name: "web", App: "web", ServiceAuto: true,
		ServiceDir: "apps/web", ServicePortRange: "5173-5199", LocalRoot: t.TempDir()}
	cmd, _ := connectWith(t, "", "--service-port", "5180")
	got, _, err := resolveConnect(cmd, st, "web")
	if err != nil {
		t.Fatal(err)
	}
	if got.ServiceAuto || got.ServicePort != 5180 || got.ServiceDir != "" || got.ServicePortRange != "" {
		t.Errorf("got %+v, want a fixed 5180", got)
	}
	if _, isAuto, err := got.AutoFor(); isAuto || err != nil {
		t.Errorf("AutoFor = %v, %v; want a plain fixed port", isAuto, err)
	}
}

// A flag may also switch a saved boolean off; Changed, not the value, decides.
func TestConnectFlagCanTurnASavedSettingOff(t *testing.T) {
	st := config.DefaultState()
	st.Connections["web"] = savedWeb()
	cmd, _ := connectWith(t, "", "--service-tls-verify=false", "--service-protocol", "http")
	got, _, err := resolveConnect(cmd, st, "web")
	if err != nil {
		t.Fatal(err)
	}
	if got.ServiceTLSVerify || got.ServiceProtocol != "http" {
		t.Errorf("got verify=%v protocol=%q, want false / http", got.ServiceTLSVerify, got.ServiceProtocol)
	}
}

func TestConnectQuickStartBuildsTheConnectionFromTheFlags(t *testing.T) {
	st := config.DefaultState()
	cmd, _ := connectWith(t, "", "--service-port", "3000", "--app", "web")
	got, quick, err := resolveConnect(cmd, st, "web")
	if err != nil || !quick {
		t.Fatalf("resolveConnect = quick %v, err %v; want a quick start", quick, err)
	}
	want := config.ConnectionEntry{
		Name: "web", App: "web", ServiceHost: "127.0.0.1", ServicePort: 3000,
		ServiceProtocol: "http", ServiceSNI: "localhost", RandomFallback: "reject",
	}
	if got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// A typo in a name must stay an error: without --service-port nothing says the
// caller meant to start something new.
func TestConnectUnknownNameWithoutAPortIsStillNotConfigured(t *testing.T) {
	st := config.DefaultState()
	cmd, _ := connectWith(t, "", "--app", "web")
	_, _, err := resolveConnect(cmd, st, "wbe")
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("err = %v, want \"not configured\"", err)
	}
	if got := exitCodeOf(err); got != exitcode.UsageConfigError {
		t.Errorf("exit code = %d, want %d", got, exitcode.UsageConfigError)
	}
}

func TestConnectRefusesAnInvalidPortAndConflictingSaveFlags(t *testing.T) {
	st := config.DefaultState()
	st.Connections["web"] = savedWeb()
	for _, tc := range []struct {
		name string
		args []string
		conn string
		want string
	}{
		{"port too large", []string{"--service-port", "70000"}, "new", "is not a port"},
		{"port zero", []string{"--service-port", "0"}, "new", "is not a port"},
		{"save and no-save", []string{"--service-port", "3000", "--save", "--no-save"}, "new", "mutually exclusive"},
		{"save on a saved name", []string{"--save"}, "web", "already saved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, _ := connectWith(t, "", tc.args...)
			_, _, err := resolveConnect(cmd, st, tc.conn)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if got := exitCodeOf(err); got != exitcode.UsageConfigError {
				t.Errorf("exit code = %d, want %d", got, exitcode.UsageConfigError)
			}
		})
	}
}

func quickConn() config.ConnectionEntry {
	return config.ConnectionEntry{
		Name: "web", App: "web", ServiceHost: "127.0.0.1", ServicePort: 3000,
		ServiceProtocol: "http", ServiceSNI: "localhost", RandomFallback: "reject",
	}
}

func TestOfferSave(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		input     string
		jsonOut   bool
		wantAsked bool
		wantSaved bool
	}{
		{"yes saves", []string{"--interactive"}, "y\n", false, true, true},
		{"empty answer declines", []string{"--interactive"}, "\n", false, true, false},
		{"end of input declines", []string{"--interactive"}, "", false, true, false},
		{"--no-save never asks", []string{"--interactive", "--no-save"}, "y\n", false, false, false},
		{"--save does not ask", []string{"--interactive", "--save"}, "", false, false, true},
		{"no one to ask: not saved", []string{"--no-interactive"}, "y\n", false, false, false},
		{"no one to ask, --save saves", []string{"--no-interactive", "--save"}, "", false, false, true},
		{"--json does not ask", []string{"--interactive"}, "y\n", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolatedHome(t)
			cmd, out := connectWith(t, tc.input, tc.args...)
			offerSave(cmd, quickConn(), tc.jsonOut)

			if asked := strings.Contains(out.String(), "[y/N]"); asked != tc.wantAsked {
				t.Errorf("asked = %v, want %v\n%s", asked, tc.wantAsked, out.String())
			}
			got, saved := loadState(t).Connections["web"]
			if saved != tc.wantSaved {
				t.Fatalf("saved = %v, want %v\n%s", saved, tc.wantSaved, out.String())
			}
			if saved && got != quickConn() {
				t.Errorf("saved %+v, want %+v", got, quickConn())
			}
		})
	}
}

// The tunnel is already up when the save happens, so a save that cannot be done
// is said and goes no further.
func TestOfferSaveReportsAFailureWithoutPanicking(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	st.Connections["web"] = savedWeb()
	saveState(t, st)

	cmd, out := connectWith(t, "", "--no-interactive", "--save")
	offerSave(cmd, quickConn(), false)
	if !strings.Contains(out.String(), "could not save") {
		t.Errorf("output = %q, want a could-not-save message", out.String())
	}
	if loadState(t).Connections["web"] != savedWeb() {
		t.Error("an existing connection was overwritten")
	}
}
