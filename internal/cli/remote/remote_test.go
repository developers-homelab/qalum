package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// remote_test.go covers what the CLI and the daemon both decide through this
// package: what an approval is keyed by, what its version covers, which
// destinations are refused, and where a pairing is kept (RM-012, RM-041,
// RM-050, RM-052).

// home is a config home with one server and one saved connection.
func home(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", dir)
	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: "https://work.example.com"}); err != nil {
		t.Fatal(err)
	}
	st.CurrentServer = "work"
	st.Connections["web"] = config.ConnectionEntry{Name: "web", App: "shop", ServicePort: 3000, ServiceProtocol: "http"}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	return dir
}

// local writes a local config at dir with one connection.
func local(t *testing.T, dir string, c config.ConnectionEntry) {
	t.Helper()
	if _, err := config.InitLocal(dir, config.LocalInit{Connection: &c}); err != nil {
		t.Fatal(err)
	}
}

func TestLocalApprovalsAreKeptByNameAndDir(t *testing.T) {
	// RM-050: two local configs' connections of one name are two approvals,
	// each for every server.
	home(t)
	shop, blog := filepath.Join(t.TempDir(), "shop"), filepath.Join(t.TempDir(), "blog")
	f := &File{Approvals: []Approval{
		{ID: NewID(), Name: "web", Scope: protocol.RemoteScopeLocal, Dir: shop},
		{ID: NewID(), Name: "web", Scope: protocol.RemoteScopeLocal, Dir: blog},
	}}
	if err := Save(f); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if i := got.Find("web", shop); i < 0 || got.Approvals[i].Dir != shop {
		t.Fatalf("shop's web not found: %d", i)
	}
	if i := got.Find("web", blog); i < 0 || got.Approvals[i].Dir != blog {
		t.Fatalf("blog's web not found: %d", i)
	}
	if got.Find("web", filepath.Join(t.TempDir(), "other")) >= 0 {
		t.Fatal("another local config's web matched")
	}
	if a := got.Approvals[0]; a.DirLabel() != "" && strings.ContainsAny(a.DirLabel(), `/\`) {
		t.Fatalf("the label %q carries a path", a.DirLabel())
	}
	if runtime.GOOS != "windows" {
		p, _ := Path()
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("remote.json mode = %v, %v; want 0600", info.Mode(), err)
		}
	}
}

func TestAnOlderApprovalsFileReadsAsWhatThisVersionKeeps(t *testing.T) {
	// Approvals used to be per server, and connections of the user config
	// needed one. A global approval is nothing now -- every such connection is
	// operable -- and a local config's approval for two servers is one.
	home(t)
	shop := filepath.Join(t.TempDir(), "shop")
	p, _ := Path()
	old := `{"approvals":[
	  {"id":"rc_aaaaaaaaaaaaaaaaaaaaaaaa","name":"web","scope":"global","server":"work","version":"v","host":"127.0.0.1","addresses":["127.0.0.1"],"port":3000},
	  {"id":"rc_bbbbbbbbbbbbbbbbbbbbbbbb","name":"web","scope":"local","dir":` + strconvQuote(shop) + `,"server":"work","version":"v","host":"127.0.0.1","addresses":["127.0.0.1"],"port":4000},
	  {"id":"rc_cccccccccccccccccccccccc","name":"web","scope":"local","dir":` + strconvQuote(shop) + `,"server":"home","version":"v","host":"127.0.0.1","addresses":["127.0.0.1"],"port":4000}
	]}`
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Approvals) != 1 || f.Approvals[0].ID != "rc_bbbbbbbbbbbbbbbbbbbbbbbb" || f.Approvals[0].Scope != protocol.RemoteScopeLocal {
		t.Fatalf("approvals = %+v, want shop's web once", f.Approvals)
	}
	if err := Save(f); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), `"global"`) || strings.Contains(string(b), `"server"`) || strings.Contains(string(b), `"version"`) {
		t.Fatalf("the saved file still carries what this version does not read:\n%s", b)
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestTheDirLabelIsTheDirectoryNameOnly(t *testing.T) {
	// RM-031: the server sees the local config's name, never where it is.
	a := Approval{Scope: protocol.RemoteScopeLocal, Dir: filepath.Join("C:", "Users", "me", "src", "shop")}
	if got := a.DirLabel(); got != "shop" {
		t.Fatalf("label = %q, want shop", got)
	}
}

func TestAnUnreadableApprovalsFileIsAnError(t *testing.T) {
	// The daemon treats it as allowing nothing; it must not read as empty and
	// be overwritten by the next allow.
	home(t)
	p, _ := Path()
	if err := os.WriteFile(p, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("a broken remote.json loaded")
	}
}

func TestTheVersionChangesWithEverythingThatDecidesWhatIsExposed(t *testing.T) {
	// RM-031, RM-041: a command carries the version the console read, and one
	// for a connection that changed since is refused as connection_changed.
	base := Settings{Name: "web", Scope: protocol.RemoteScopeLocal, Dir: "/src/shop", Server: "work",
		ServerHost: "https://work.example.com", App: "shop", ServicePort: 3000, ServiceProtocol: "http"}
	if base.Version() != base.Version() {
		t.Fatal("the version is not deterministic")
	}
	if len(base.Version()) > protocol.RemoteMaxIDLen {
		t.Fatalf("version %q is longer than a snapshot allows", base.Version())
	}
	for name, change := range map[string]func(*Settings){
		"name":           func(s *Settings) { s.Name = "api" },
		"scope":          func(s *Settings) { s.Scope = protocol.RemoteScopeGlobal },
		"dir":            func(s *Settings) { s.Dir = "/src/blog" },
		"server":         func(s *Settings) { s.Server = "home" },
		"server address": func(s *Settings) { s.ServerHost = "https://other.example.com" },
		"public name":    func(s *Settings) { s.App = "shop2" },
		"random":         func(s *Settings) { s.RandomFallback = "accept" },
		"host":           func(s *Settings) { s.ServiceHost = "10.0.0.5" },
		"port":           func(s *Settings) { s.ServicePort = 3001 },
		"auto":           func(s *Settings) { s.ServiceAuto = true },
		"protocol":       func(s *Settings) { s.ServiceProtocol = "https" },
		"sni":            func(s *Settings) { s.ServiceSNI = "shop.local" },
		"tls verify":     func(s *Settings) { s.ServiceTLSVerify = true },
	} {
		s := base
		change(&s)
		if s.Version() == base.Version() {
			t.Errorf("changing the %s kept the version", name)
		}
	}
}

// operableNames is OperableFor(server) as name@scope, in order.
func operableNames(t *testing.T, f *File, server string) []string {
	t.Helper()
	var out []string
	for _, o := range f.OperableFor(server) {
		out = append(out, o.Name+"@"+o.Scope)
	}
	return out
}

func TestEveryUserConfigConnectionIsOperableUnlessExcluded(t *testing.T) {
	// RM-050: once Remote is on, the user config's connections are all
	// operable, with nothing approved; one with an automatic port never is.
	home(t)
	st, _ := config.Load()
	st.Connections["api"] = config.ConnectionEntry{Name: "api", ServicePort: 8080, ServiceProtocol: "http"}
	st.Connections["dev"] = config.ConnectionEntry{Name: "dev", ServiceAuto: true}
	if err := st.AddServer(config.ServerEntry{Name: "home", Host: "https://home.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	f := &File{}
	if got := strings.Join(operableNames(t, f, "work"), ","); got != "api@global,web@global" {
		t.Fatalf("operable on work = %s, want api and web", got)
	}
	// Excluded for one server: still operable by the other.
	if !f.Exclude("web", "work") || f.Exclude("web", "work") {
		t.Fatal("Exclude did not report the first time only")
	}
	if got := strings.Join(operableNames(t, f, "work"), ","); got != "api@global" {
		t.Fatalf("after excluding web for work = %s", got)
	}
	if got := strings.Join(operableNames(t, f, "home"), ","); got != "api@global,web@global" {
		t.Fatalf("home lost web too: %s", got)
	}
	if !f.Include("web", "work") || f.Include("web", "work") {
		t.Fatal("Include did not report the first time only")
	}
	if got := strings.Join(operableNames(t, f, "work"), ","); got != "api@global,web@global" {
		t.Fatalf("after putting web back = %s", got)
	}
	// A server the user config does not have operates nothing of it.
	if got := operableNames(t, f, "gone"); len(got) != 0 {
		t.Fatalf("an unknown server operates %v", got)
	}
}

func TestAUserConfigConnectionIsReportedAsItIsNow(t *testing.T) {
	// A change is synced, never re-approved: the same connection keeps its id
	// as its settings change, and the version tells the console it changed. A
	// rename is another connection; a removal takes it off the list.
	home(t)
	f := &File{}
	before, ok := f.OperableByID("work", GlobalID("web"))
	if !ok || before.ID != GlobalID("web") || before.Connection.App != "shop" {
		t.Fatalf("web = %+v, %v", before, ok)
	}
	st, _ := config.Load()
	c := st.Connections["web"]
	c.App, c.ServicePort = "shop2", 3001
	st.Connections["web"] = c
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	after, ok := f.OperableByID("work", GlobalID("web"))
	if !ok || after.Connection.App != "shop2" || after.Target() != "127.0.0.1:3001" {
		t.Fatalf("after the change web = %+v, %v; want it as it is now", after, ok)
	}
	if after.Version() == before.Version() {
		t.Fatal("the version did not change with the settings")
	}
	delete(st.Connections, "web")
	st.Connections["site"] = c
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.OperableByID("work", GlobalID("web")); ok {
		t.Fatal("a renamed connection is still listed under its old id")
	}
	if _, ok := f.OperableByID("work", GlobalID("site")); !ok {
		t.Fatal("the renamed connection is not listed")
	}
	if GlobalID("web") == GlobalID("site") || len(GlobalID("web")) > protocol.RemoteMaxIDLen {
		t.Fatalf("ids %q %q", GlobalID("web"), GlobalID("site"))
	}
}

func TestALocalApprovalIsForEveryServerUntilItsTargetChanges(t *testing.T) {
	// RM-050: allowed once, for every server. A change to the public name is
	// synced; a change to the host or port needs allowing again.
	home(t)
	st, _ := config.Load()
	if err := st.AddServer(config.ServerEntry{Name: "home", Host: "https://home.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	shop := filepath.Join(t.TempDir(), "shop")
	local(t, shop, config.ConnectionEntry{Name: "web", App: "shop-web", ServicePort: 4000, ServiceProtocol: "http"})
	a := Approval{ID: NewID(), Name: "web", Scope: protocol.RemoteScopeLocal, Dir: shop, Host: "127.0.0.1", Port: 4000}
	f := &File{Approvals: []Approval{a}}
	for _, server := range []string{"work", "home"} {
		o, ok := f.OperableByID(server, a.ID)
		if !ok || o.Scope != protocol.RemoteScopeLocal || o.DirLabel() != "shop" || o.Settings.Server != server {
			t.Fatalf("on %s the approval = %+v, %v", server, o, ok)
		}
	}

	edit := func(change func(*config.ConnectionEntry)) {
		t.Helper()
		l, err := config.OpenLocalAt(shop)
		if err != nil {
			t.Fatal(err)
		}
		c := l.Connections["web"]
		change(&c)
		l.Connections["web"] = c
		user, _ := config.Load()
		if err := l.Save(user); err != nil {
			t.Fatal(err)
		}
	}
	edit(func(c *config.ConnectionEntry) { c.App = "shop-web2" })
	if o, ok := f.OperableByID("work", a.ID); !ok || o.Connection.App != "shop-web2" {
		t.Fatalf("after a public name change = %+v, %v; want it synced", o, ok)
	}
	edit(func(c *config.ConnectionEntry) { c.ServicePort = 4001 })
	if _, ok := f.OperableByID("work", a.ID); ok {
		t.Fatal("a local config connection whose port changed is still operable")
	}
	if _, err := a.Resolve(""); !errors.Is(err, ErrTargetChanged) {
		t.Fatalf("Resolve = %v, want ErrTargetChanged", err)
	}
}

func TestALocalApprovalReadsItsOwnLocalConfigAndNoOther(t *testing.T) {
	home(t)
	shop := filepath.Join(t.TempDir(), "shop")
	local(t, shop, config.ConnectionEntry{Name: "web", App: "shop-web", ServicePort: 4000, ServiceProtocol: "http"})
	r, err := ResolveConnection("web", protocol.RemoteScopeLocal, shop, "work")
	if err != nil {
		t.Fatal(err)
	}
	if r.Connection.App != "shop-web" || r.Settings.Server != "work" {
		t.Fatalf("resolved %+v on %q, want the local config's web for work", r.Connection, r.Settings.Server)
	}
	// The user's own web is another connection: the user config's must not
	// pick up the local config's, and the other way round.
	g, err := ResolveConnection("web", protocol.RemoteScopeGlobal, "", "work")
	if err != nil || g.Connection.App != "shop" {
		t.Fatalf("global web = %+v, %v; want the user's own", g, err)
	}
	if _, err := ResolveConnection("web", protocol.RemoteScopeLocal, t.TempDir(), "work"); err == nil {
		t.Fatal("a local config connection resolved in a directory with no local config")
	}
	if _, err := ResolveConnection("web", protocol.RemoteScopeGlobal, "", "gone"); !errors.Is(err, ErrNoServer) {
		t.Fatalf("a server not saved resolved: %v", err)
	}
	if r, err := ResolveConnection("web", protocol.RemoteScopeGlobal, "", ""); err != nil || r.Server.Name != "" {
		t.Fatalf("with no server = %+v, %v; want the connection on its own", r, err)
	}
}

func TestSpecialDestinationsAreForbidden(t *testing.T) {
	// RM-052.
	for _, s := range []string{
		"169.254.169.254", "169.254.1.1", "fe80::1", "0.0.0.0", "::", "224.0.0.1", "ff02::1",
		"fd00:ec2::254", "100.100.100.200", "::ffff:169.254.169.254",
	} {
		if !Forbidden(net.ParseIP(s)) {
			t.Errorf("%s is not forbidden", s)
		}
	}
	for _, s := range []string{"127.0.0.1", "::1", "10.0.0.5", "192.168.1.10", "100.100.100.201", "fd00::1"} {
		if Forbidden(net.ParseIP(s)) {
			t.Errorf("%s is forbidden", s)
		}
	}
	var fe *ForbiddenError
	if err := CheckForbidden("meta", []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("169.254.169.254")}); !errors.As(err, &fe) {
		t.Fatalf("a name with one metadata address passed: %v", err)
	}
}

// RM-081: a console may point a connection only at this machine, decided on
// the text as configured.
func TestOnlyThisMachinesLoopbackIsALoopbackHost(t *testing.T) {
	for _, h := range []string{"", " ", "127.0.0.1", "127.8.9.10", "::1", "[::1]", "localhost", "LocalHost", " localhost "} {
		if !IsLoopbackHost(h) {
			t.Errorf("%q is not a loopback host", h)
		}
	}
	for _, h := range []string{"10.0.0.5", "192.168.1.10", "0.0.0.0", "::", "169.254.169.254", "example.com",
		"localhost.example.com", "127.0.0.1.nip.io", "::ffff:10.0.0.5"} {
		if IsLoopbackHost(h) {
			t.Errorf("%q is a loopback host", h)
		}
	}
}

// RM-080: the switch is per server, off unless turned on, and kept in
// remote.json beside the approvals and exclusions without disturbing them.
func TestTheManageSwitchIsPerServerAndOffByDefault(t *testing.T) {
	dir := home(t)
	f, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if f.Manages("work") {
		t.Fatal("the switch is on with no remote.json")
	}
	if changed, err := SetGlobalAllowed("web", "work", false); err != nil || !changed {
		t.Fatalf("exclude = (%v, %v)", changed, err)
	}
	if changed, err := SetManageConnections("work", true); err != nil || !changed {
		t.Fatalf("on = (%v, %v)", changed, err)
	}
	p := filepath.Join(dir, FileName)
	before, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	// Already on: nothing is written.
	if changed, err := SetManageConnections("work", true); err != nil || changed {
		t.Fatalf("on again = (%v, %v)", changed, err)
	}
	if after, _ := os.Stat(p); !after.ModTime().Equal(before.ModTime()) {
		t.Error("an unchanged switch rewrote remote.json")
	}
	f, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if !f.Manages("work") || f.Manages("home") || !f.IsExcluded("web", "work") {
		t.Fatalf("after on: %+v", f)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"manage_connections": [`) {
		t.Errorf("remote.json = %s", b)
	}
	if changed, err := SetManageConnections("work", false); err != nil || !changed {
		t.Fatalf("off = (%v, %v)", changed, err)
	}
	if f, _ = Load(); f.Manages("work") || !f.IsExcluded("web", "work") {
		t.Fatalf("after off: %+v", f)
	}
	// A file naming a server twice, or an empty name, reads as one each.
	if err := os.WriteFile(p, []byte(`{"approvals":[],"manage_connections":["b","a","b",""]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if f, err = Load(); err != nil || strings.Join(f.ManageConnections, ",") != "a,b" {
		t.Fatalf("normalized = (%v, %v)", f.ManageConnections, err)
	}
	// The lock sits beside remote.json, never on it.
	if _, err := os.Stat(filepath.Join(dir, LockFileName)); err != nil {
		t.Errorf("no %s after a write: %v", LockFileName, err)
	}
}

func TestResolveUsesTheResolverForNamesOnly(t *testing.T) {
	old := LookupIP
	t.Cleanup(func() { LookupIP = old })
	asked := 0
	LookupIP = func(context.Context, string) ([]net.IP, error) {
		asked++
		return []net.IP{net.ParseIP("10.0.0.5")}, nil
	}
	if ips, err := Resolve(context.Background(), "127.0.0.1"); err != nil || len(ips) != 1 || asked != 0 {
		t.Fatalf("an address went to the resolver: %v %v %d", ips, err, asked)
	}
	if ips, err := Resolve(context.Background(), "svc.test"); err != nil || ips[0].String() != "10.0.0.5" || asked != 1 {
		t.Fatalf("a name did not: %v %v %d", ips, err, asked)
	}
	if TargetHost(config.ConnectionEntry{}) != "127.0.0.1" || TargetHost(config.ConnectionEntry{ServiceHost: "[::1]"}) != "::1" {
		t.Fatal("the default or bracketed target host is wrong")
	}
}

func TestAPairingIsKeptPerServerBesideTheDeviceKeys(t *testing.T) {
	// RM-012: remote-<audience>.json in the key directory.
	dir := t.TempDir()
	p, err := PairingPath(dir, "https://Work.Example.com:8443")
	if err != nil || filepath.Base(p) != "remote-work.example.com.json" {
		t.Fatalf("path = %q, %v", p, err)
	}
	if v6, _ := PairingPath(dir, "http://[::1]:8080"); strings.ContainsAny(filepath.Base(v6), ":[]") {
		t.Fatalf("an IPv6 audience reached the file name: %s", v6)
	}
	if _, err := LoadPairing(dir, "https://work.example.com"); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("no pairing = %v, want ErrNotPaired", err)
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	spub, _, _ := ed25519.GenerateKey(rand.Reader)
	in := &Pairing{DeviceID: "rd_1", PairingVersion: 2, DeviceKeyID: "k1",
		PrivateKey: protocol.EncodeKey(priv), ServerPublicKey: protocol.EncodeKey(spub)}
	if err := SavePairing(dir, "https://work.example.com", in); err != nil {
		t.Fatal(err)
	}
	out, err := LoadPairing(dir, "https://work.example.com")
	if err != nil || out.DeviceID != "rd_1" || out.PairingVersion != 2 {
		t.Fatalf("read back %+v, %v", out, err)
	}
	gotPriv, gotPub, err := out.Keys()
	if err != nil || !gotPriv.Equal(priv) || !gotPub.Equal(spub) {
		t.Fatalf("keys did not survive: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(p)
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("pairing mode = %v, want 0600 like the device key", info.Mode())
		}
	}
	if removed, err := DeletePairing(dir, "https://work.example.com"); !removed || err != nil {
		t.Fatalf("delete = %v, %v", removed, err)
	}
	if removed, _ := DeletePairing(dir, "https://work.example.com"); removed {
		t.Fatal("a second delete removed something")
	}
}
