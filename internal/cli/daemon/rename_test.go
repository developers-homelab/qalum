package daemon

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// These are the rename both the CLI and the daemon API go through
// (RenameConnection), driven in process: what moves with the name, and what
// is refused before anything is written.

func saveConn(t *testing.T, names ...string) {
	t.Helper()
	if err := config.Update(func(s *config.State) error {
		for _, n := range names {
			if err := s.AddConnection(config.ConnectionEntry{Name: n, App: n, ServicePort: 3000,
				Restart: config.RestartUnlessStopped}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func excludeFrom(t *testing.T, name string, servers ...string) {
	t.Helper()
	for _, s := range servers {
		if _, err := remote.SetGlobalAllowed(name, s, false); err != nil {
			t.Fatal(err)
		}
	}
}

func remoteFile(t *testing.T) *remote.File {
	t.Helper()
	f, err := remote.Load()
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// TestARenamedConnectionStaysExcluded is the security regression: an
// exclusion left under the old name would make the renamed connection
// operable by the servers it was taken out of (RM-050).
func TestARenamedConnectionStaysExcluded(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	saveConn(t, "web", "other")
	if err := config.Update(func(s *config.State) error {
		return s.AddServer(config.ServerEntry{Name: "work", Host: "https://work.example.com"})
	}); err != nil {
		t.Fatal(err)
	}
	excludeFrom(t, "web", "work", "home")
	excludeFrom(t, "other", "work")

	e, err := RenameConnection(RenameOptions{Old: "web", New: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	if e.Name != "shop" || e.App != "web" || e.ServicePort != 3000 || e.Restart != config.RestartUnlessStopped {
		t.Fatalf("renamed = %+v, want every setting kept", e)
	}
	st, _ := config.Load()
	if _, ok := st.Connections["web"]; ok {
		t.Fatal("the old name is still saved")
	}
	if c := st.Connections["shop"]; c.Name != "shop" || c.App != "web" {
		t.Fatalf("saved = %+v", c)
	}
	f := remoteFile(t)
	for _, s := range []string{"work", "home"} {
		if !f.IsExcluded("shop", s) {
			t.Errorf("shop is not excluded from %s after the rename", s)
		}
		if f.IsExcluded("web", s) {
			t.Errorf("web's exclusion from %s stayed behind", s)
		}
	}
	if !f.IsExcluded("other", "work") {
		t.Error("another connection's exclusion was touched")
	}
	operable := f.OperableFor("work")
	if len(operable) != 0 {
		t.Fatalf("work's Remote may operate %+v; every connection is excluded from it", operable)
	}
}

func TestARenameKeepsAnExclusionTheNewNameAlreadyHad(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	saveConn(t, "web")
	// shop was saved, excluded from home and removed: the exclusion stays,
	// as it would for a connection added again under that name.
	excludeFrom(t, "shop", "home")
	if _, err := RenameConnection(RenameOptions{Old: "web", New: "shop"}); err != nil {
		t.Fatal(err)
	}
	if !remoteFile(t).IsExcluded("shop", "home") {
		t.Fatal("a rename dropped an exclusion")
	}
}

func TestTheRestartRecordFollowsTheName(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	saveConn(t, "web", "api")
	if err := updateState(func(st *daemonState) bool {
		st.Stopped["web"] = stoppedEntry{At: "2026-11-28T00:00:00Z", By: StoppedByUser}
		st.LastServer["web"] = "work"
		st.LastServer["api"] = "home"
		// Left by a connection named shop that was removed since.
		st.LastServer["shop"] = "elsewhere"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := RenameConnection(RenameOptions{Old: "web", New: "shop"}); err != nil {
		t.Fatal(err)
	}
	st := loadState()
	if e, ok := st.Stopped["shop"]; !ok || e.By != StoppedByUser {
		t.Errorf("stopped = %+v, want shop stopped by the user", st.Stopped)
	}
	if _, ok := st.Stopped["web"]; ok {
		t.Error("web is still recorded as stopped")
	}
	if st.LastServer["shop"] != "work" || st.LastServer["api"] != "home" {
		t.Errorf("lastServer = %+v, want shop on work and api untouched", st.LastServer)
	}
	if _, ok := st.LastServer["web"]; ok {
		t.Error("web's last server stayed behind")
	}
}

func TestARenameIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	saveConn(t, "web", "api")
	excludeFrom(t, "web", "work")
	before := snapshotHome(t)

	cases := []struct {
		name string
		o    RenameOptions
		want error
	}{
		{"missing", RenameOptions{Old: "nope", New: "shop"}, config.ErrNotFound},
		{"taken", RenameOptions{Old: "web", New: "api"}, config.ErrAlreadyExists},
		{"itself", RenameOptions{Old: "web", New: "web"}, config.ErrAlreadyExists},
		{"empty", RenameOptions{Old: "web", New: ""}, config.ErrInvalidConnectionName},
		{"spaces", RenameOptions{Old: "web", New: "  "}, config.ErrInvalidConnectionName},
		{"running", RenameOptions{Old: "web", New: "shop",
			Running: func(string) (bool, error) { return true, nil }}, ErrTunnelRunning},
	}
	for _, c := range cases {
		if _, err := RenameConnection(c.o); err != c.want {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if after := snapshotHome(t); after != before {
		t.Fatalf("a refused rename wrote something\n before: %s\n after:  %s", before, after)
	}
}

func TestAnUnreadableRemoteFileRenamesNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	saveConn(t, "web")
	if err := os.WriteFile(filepath.Join(home, remote.FileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := RenameConnection(RenameOptions{Old: "web", New: "shop"})
	re, ok := err.(*RenameError)
	if !ok || re.Step != RenameStepPrepare || re.Renamed() {
		t.Fatalf("err = %v, want a RenameError before the config changed", err)
	}
	if st, _ := config.Load(); st.Connections["web"].Name != "web" {
		t.Fatal("the config was renamed although its exclusions could not be moved")
	}
}

// snapshotHome is the config home's files that a rename writes.
func snapshotHome(t *testing.T) string {
	t.Helper()
	home, _ := config.Home()
	out := ""
	for _, name := range []string{config.FileName, remote.FileName, stoppedFileName} {
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			b = []byte("<none>")
		}
		out += name + "=" + string(b) + ";"
	}
	return out
}

func TestTheAPIRenamesAConnection(t *testing.T) {
	d := apiDaemon(t)
	sub := d.events.subscribe()
	defer d.events.unsubscribe(sub)
	saveConn(t, "web", "api")
	excludeFrom(t, "web", "work")
	d.watch.check()
	for len(sub.ch) > 0 {
		<-sub.ch
	}

	code, body := call(t, d, "POST", "/v1.1/connections/web/rename", `{"name":"shop"}`)
	var c Connection
	_ = json.Unmarshal(body, &c)
	if code != http.StatusOK || c.Name != "shop" || c.App != "web" {
		t.Fatalf("rename = %d %s", code, body)
	}
	if !remoteFile(t).IsExcluded("shop", "work") {
		t.Fatal("the API's rename left the exclusion behind")
	}
	sawConnections := false
	for len(sub.ch) > 0 {
		e := <-sub.ch
		if e.Type == EventTypeConfig && e.Action == EventChanged && e.Resource == ResourceConnections {
			sawConnections = true
		}
	}
	if !sawConnections {
		t.Fatal("no config/changed/connections event after the rename")
	}

	for _, c := range []struct {
		path, body string
		status     int
		code       string
	}{
		{"/v1.1/connections/nope/rename", `{"name":"x"}`, http.StatusNotFound, ErrorConnectionNotFound},
		{"/v1.1/connections/shop/rename", `{"name":"api"}`, http.StatusConflict, ErrorConnectionExists},
		{"/v1.1/connections/shop/rename", `{"name":" "}`, http.StatusBadRequest, ErrorBadRequest},
		{"/v1.1/connections/shop/rename", `{}`, http.StatusBadRequest, ErrorBadRequest},
		{"/v1.1/connections/shop/rename", `{"name":`, http.StatusBadRequest, ErrorBadRequest},
	} {
		code, body := call(t, d, "POST", c.path, c.body)
		if e := apiRefusal(t, body); code != c.status || e.Code != c.code || e.ExitCode != 2 {
			t.Errorf("%s %s = %d %+v, want %d %s exit 2", c.path, c.body, code, e, c.status, c.code)
		}
	}
}

func TestTheAPIRefusesToRenameUnderARunningTunnel(t *testing.T) {
	d := apiDaemon(t)
	saveConn(t, "web")
	// A tunnel registered and connecting, as register leaves it, with
	// nothing dialled.
	d.mu.Lock()
	d.tunnels["web"] = newTunnel(TunnelSpec{Name: "web"})
	d.mu.Unlock()

	code, body := call(t, d, "POST", "/v1.1/connections/web/rename", `{"name":"shop"}`)
	if e := apiRefusal(t, body); code != http.StatusConflict || e.Code != ErrorTunnelRunning || e.ExitCode != 2 {
		t.Fatalf("rename under a running tunnel = %d %+v", code, e)
	}
	if st, _ := config.Load(); st.Connections["web"].Name != "web" {
		t.Fatal("renamed anyway")
	}

	// A tunnel that ended no longer holds the name.
	d.tunnels["web"].mu.Lock()
	d.tunnels["web"].state = StateStopped
	d.tunnels["web"].mu.Unlock()
	if code, body := call(t, d, "POST", "/v1.1/connections/web/rename", `{"name":"shop"}`); code != http.StatusOK {
		t.Fatalf("rename after the tunnel stopped = %d %s", code, body)
	}
}

// A local config connection's approval is the owner's, kept by directory and
// name: it follows the rename in that directory only, and a leftover approval
// of the new name -- one that would allow the renamed connection if its
// target matched -- goes. The daemon's restart record is the user config's
// and is not touched.
func TestALocalConfigRenameMovesItsApprovalOnly(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	dir, elsewhere := t.TempDir(), t.TempDir()
	if _, err := config.InitLocal(dir, config.LocalInit{
		Connection: &config.ConnectionEntry{Name: "web", ServicePort: 3000}}); err != nil {
		t.Fatal(err)
	}
	user, _ := config.Load()
	p, err := config.OpenLocalAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	approval := func(id, name, d string) remote.Approval {
		return remote.Approval{ID: id, Name: name, Scope: protocol.RemoteScopeLocal, Dir: d,
			Host: "127.0.0.1", Port: 3000, Addresses: []string{"127.0.0.1"}}
	}
	if err := remote.Update(func(f *remote.File) error {
		f.Approvals = append(f.Approvals, approval("rc_web", "web", p.Root),
			approval("rc_stale", "shop", p.Root), approval("rc_other", "web", elsewhere))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := updateState(func(st *daemonState) bool { st.LastServer["web"] = "work"; return true }); err != nil {
		t.Fatal(err)
	}

	if _, err := RenameConnection(RenameOptions{Old: "web", New: "shop", Local: p, User: user}); err != nil {
		t.Fatal(err)
	}
	again, err := config.OpenLocalAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := again.Connections["web"]; ok || again.Connections["shop"].ServicePort != 3000 {
		t.Fatalf("local connections = %+v", again.Connections)
	}
	f := remoteFile(t)
	if i := f.Find("shop", p.Root); i < 0 || f.Approvals[i].ID != "rc_web" {
		t.Fatalf("approvals = %+v, want web's approval under shop with its id", f.Approvals)
	}
	if f.Find("web", p.Root) >= 0 {
		t.Fatal("web's approval stayed in the renamed directory")
	}
	if i := f.Find("web", elsewhere); i < 0 || f.Approvals[i].ID != "rc_other" {
		t.Fatal("another directory's approval was touched")
	}
	for _, a := range f.Approvals {
		if a.ID == "rc_stale" {
			t.Fatal("a leftover approval of the new name survived")
		}
	}
	if st, _ := config.Load(); len(st.Connections) != 0 {
		t.Fatalf("the user config changed: %+v", st.Connections)
	}
	if loadState().LastServer["web"] != "work" {
		t.Fatal("a local config rename moved the user config's restart record")
	}
}
