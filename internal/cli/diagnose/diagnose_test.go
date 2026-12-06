package diagnose

import (
	"errors"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
)

var en = In("en")

func TestTheStateFileCheckSaysWhatWasReadOrWhyNot(t *testing.T) {
	st := config.DefaultState()
	st.Servers["work"] = config.ServerEntry{Name: "work", Host: "https://w.example.com"}
	if r := StateFile(en, st, nil); r.Check != "state_file" || r.Status != OK || !strings.Contains(r.Message, "1") {
		t.Fatalf("ok = %+v", r)
	}
	if r := StateFile(en, nil, errors.New("parse config: bad")); r.Status != Fail || r.Message != "parse config: bad" {
		t.Fatalf("fail = %+v", r)
	}
}

// The daemon's secret:<server> checks report the stored device key only, in
// the same three outcomes doctor gives it.
func TestDeviceKeyChecksReportWhatIsStored(t *testing.T) {
	dir := t.TempDir()
	st := config.DefaultState()
	for _, n := range []string{"approved", "pending", "none"} {
		st.Servers[n] = config.ServerEntry{Name: n, Host: "https://" + n + ".example.com"}
	}
	store := devicekey.NewStore(dir)
	k, _ := devicekey.NewKey("approved")
	k.KeyID = "dk_0123456789abcdef"
	_ = store.Save(k)
	p, _ := devicekey.NewKey("pending")
	_ = store.Save(p)

	got := map[string]Result{}
	for _, r := range DeviceKeys(en, st, dir) {
		got[r.Check] = r
	}
	if r := got["secret:approved"]; r.Status != OK || !strings.Contains(r.Message, "dk_012345678") {
		t.Errorf("approved = %+v", r)
	}
	if r := got["secret:pending"]; r.Status != Warn || r.Message != credential.PendingProblem {
		t.Errorf("pending = %+v", r)
	}
	if r := got["secret:none"]; r.Status != Warn || r.Message == "" {
		t.Errorf("none = %+v", r)
	}
}

func TestAConnectionWithNoPortFailsWithoutProbing(t *testing.T) {
	rs := Connection(en, "web", config.ConnectionEntry{Name: "web", ServiceProtocol: "https"})
	if len(rs) != 2 || rs[0].Status != Warn || rs[1].Status != Fail || rs[1].Check != "connection:web" {
		t.Fatalf("checks = %+v", rs)
	}
}

func TestAutomaticPortsAreLeftToTheCLI(t *testing.T) {
	st := config.DefaultState()
	st.Connections["auto"] = config.ConnectionEntry{Name: "auto", ServiceAuto: true}
	if rs := Connections(en, st); len(rs) != 0 {
		t.Fatalf("checked an automatic port: %+v", rs)
	}
}
