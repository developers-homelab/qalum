package commands

import (
	"bytes"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/connect"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

func TestInspectWithNoDaemonSaysSoAndSucceeds(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "inspect", "shop"); err != nil {
		t.Fatalf("CD-015: inspect with nothing running = %v, want exit 0", err)
	}
}

func TestConnectSaysWhenALocalConfigTurnedRecordingOn(t *testing.T) {
	var b bytes.Buffer
	connect.PrintEstablished(&b, connect.EstablishedView{ServerName: "s", Allocated: "web", Local: 3000,
		Name: "web", Inspect: connect.InspectFromLocal})
	if !strings.Contains(b.String(), "inspect   on (from the local config) · qalum inspect web") {
		t.Fatalf("block:\n%s", b.String())
	}
	b.Reset()
	connect.PrintEstablished(&b, connect.EstablishedView{ServerName: "s", Allocated: "web", Local: 3000, Name: "web"})
	if strings.Contains(b.String(), "inspect") {
		t.Fatalf("a tunnel that does not record mentions inspect:\n%s", b.String())
	}
}

func TestConfigConnectionTakesTheInspectSettings(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "server", "add", "s", "--host", "https://control.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCmd(t, "config", "connection", "add", "web", "--app", "web", "--service-port", "3000",
		"--inspect", "--inspect-max-entries", "20"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCmd(t, "config", "connection", "modify", "web", "--inspect-max-mb", "8"); err != nil {
		t.Fatal(err)
	}
	out := captureCmdOut(t, func() error { _, err := runCmd(t, "config", "connection", "list", "--json"); return err })
	for _, want := range []string{`"inspect": true`, `"inspectMaxEntries": 20`, `"inspectMaxMB": 8`} {
		if !strings.Contains(out, want) {
			t.Errorf("saved connection lacks %s:\n%s", want, out)
		}
	}
	if _, err := runCmd(t, "config", "connection", "modify", "web", "--inspect-max-mb", "-1"); codeOf(err) != exitcode.UsageConfigError {
		t.Fatalf("negative limit = %v", err)
	}
}
