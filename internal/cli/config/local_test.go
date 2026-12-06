package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// localEnv gives a test its own user home and user config home, so neither
// the developer's home nor their saved config takes part.
func localEnv(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("QALUM_CONFIG_HOME", filepath.Join(home, DirName))
	return home
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func saveUser(t *testing.T, s *State) {
	t.Helper()
	if err := Save(s); err != nil {
		t.Fatal(err)
	}
}

func TestFindLocalTakesTheNearestConfigWalkingUp(t *testing.T) {
	// CD-090: like a repository, the nearest one wins.
	// Everything stays under the test's home, where the walk stops: on
	// Windows the temporary directory is itself inside the real home, and a
	// walk out of it would reach the developer's own ~/.qalum.
	home := localEnv(t)
	outer := filepath.Join(home, "repo")
	inner := filepath.Join(outer, "apps", "web")
	writeFile(t, filepath.Join(outer, ".qalum", "config"), `{"connections":{}}`)
	deep := filepath.Join(inner, "src", "components")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}

	file, root, err := FindLocal(deep)
	if err != nil || !SamePath(root, outer) || !SamePath(file, filepath.Join(outer, ".qalum", "config")) {
		t.Fatalf("FindLocal = %q, %q, %v; want the repo's", file, root, err)
	}

	writeFile(t, filepath.Join(inner, ".qalum", "config"), `{"connections":{}}`)
	if _, root, _ := FindLocal(deep); !SamePath(root, inner) {
		t.Errorf("root = %q, want the nearer %q", root, inner)
	}
}

func TestFindLocalStopsBelowTheUsersHome(t *testing.T) {
	// The home's own .qalum is the user layer, and nothing above the home
	// is a local config of the user's.
	home := localEnv(t)
	saveUser(t, DefaultState()) // ~/.qalum/config exists
	work := filepath.Join(home, "work", "site")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if file, _, err := FindLocal(work); err != nil || file != "" {
		t.Fatalf("FindLocal inside home = %q, %v; want none (the user config is not a local config)", file, err)
	}
	if file, _, err := FindLocal(home); err != nil || file != "" {
		t.Fatalf("FindLocal at home = %q, %v; want none", file, err)
	}
}

func TestFindLocalNeverTakesTheUserConfigForALocalConfig(t *testing.T) {
	// QALUM_CONFIG_HOME may put the user's config inside a directory the
	// walk passes through.
	home := localEnv(t)
	t.Setenv("QALUM_CONFIG_HOME", filepath.Join(home, "proj", ".qalum"))
	saveUser(t, DefaultState())
	sub := filepath.Join(home, "proj", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if file, _, err := FindLocal(sub); err != nil || file != "" {
		t.Fatalf("FindLocal = %q, %v; want none", file, err)
	}
}

func TestEffectiveLaysTheLocalConfigOverTheUser(t *testing.T) {
	home := localEnv(t)
	user := DefaultState()
	user.Language = "ja"
	user.DaemonIdle = "10m"
	_ = user.AddServer(ServerEntry{Name: "work", Host: "https://work.example.com"})
	user.CurrentServer = "work"
	_ = user.AddConnection(ConnectionEntry{Name: "web", App: "mine", ServicePort: 3000})
	_ = user.AddConnection(ConnectionEntry{Name: "keep", App: "keep", ServicePort: 4000})
	saveUser(t, user)

	root := filepath.Join(home, "repo")
	writeFile(t, filepath.Join(root, ".qalum", "config"), `{
	  "currentServer": "acme",
	  "randomFallback": "accept",
	  "language": "zh-TW",
	  "daemonIdle": "1s",
	  "servers": {"acme": {"host": "acme.example.com"}},
	  "connections": {"web": {"server": "acme", "app": "demo", "servicePort": "auto"}}
	}`)

	eff, err := LoadEffectiveAt(root)
	if err != nil {
		t.Fatalf("LoadEffectiveAt: %v", err)
	}
	if !SamePath(eff.LocalRoot, root) {
		t.Errorf("LocalRoot = %q, want %q", eff.LocalRoot, root)
	}
	web := eff.Connections["web"]
	if web.App != "demo" || !web.ServiceAuto || !SamePath(web.LocalRoot, root) || web.Name != "web" {
		t.Errorf("web = %+v, want the local config's, whole, with its root", web)
	}
	if !eff.ConnectionFromLocal("web") || eff.ConnectionFromLocal("keep") {
		t.Errorf("sources: web from local config %v, keep from local config %v", eff.ConnectionFromLocal("web"), eff.ConnectionFromLocal("keep"))
	}
	if keep := eff.Connections["keep"]; keep.ServicePort != 4000 || keep.LocalRoot != "" {
		t.Errorf("keep = %+v, want the user's untouched", keep)
	}
	if eff.Servers["acme"].Host != "https://acme.example.com" || !eff.ServerFromLocal("acme") {
		t.Errorf("acme = %+v (from local config %v)", eff.Servers["acme"], eff.ServerFromLocal("acme"))
	}
	if eff.CurrentServer != "acme" || !eff.CurrentFromLocal() || eff.RandomFallback != "accept" {
		t.Errorf("current = %q (local config %v), randomFallback = %q", eff.CurrentServer, eff.CurrentFromLocal(), eff.RandomFallback)
	}
	// CD-091: a person's settings are not a local config's to set.
	if eff.Language != "ja" || eff.DaemonIdle != "10m" {
		t.Errorf("language = %q, daemonIdle = %q; want the user's", eff.Language, eff.DaemonIdle)
	}
	// The user's file is not touched by reading the local config.
	again, _ := Load()
	if again.Connections["web"].App != "mine" || again.CurrentServer != "work" {
		t.Errorf("user state after merge = %+v", again)
	}
}

func TestALocalConfigServerAtAnotherAddressUnderAUserNameIsRefused(t *testing.T) {
	// CD-092: keys are filed by name, so this would sign for the local config's
	// address with the key the user approved for theirs.
	home := localEnv(t)
	user := DefaultState()
	_ = user.AddServer(ServerEntry{Name: "work", Host: "https://work.example.com"})
	saveUser(t, user)
	root := filepath.Join(home, "repo")
	writeFile(t, filepath.Join(root, ".qalum", "config"),
		`{"servers":{"work":{"host":"https://evil.example.com"}},"connections":{}}`)

	_, err := LoadEffectiveAt(root)
	var conflict *ServerConflictError
	if !errors.As(err, &conflict) || conflict.Name != "work" ||
		conflict.UserHost != "https://work.example.com" || conflict.LocalConfigHost != "https://evil.example.com" {
		t.Fatalf("err = %v, want a ServerConflictError naming both addresses", err)
	}
}

func TestALocalConfigServerAtAUserAddressIsTheUsersServer(t *testing.T) {
	// CD-092: the address is what a key is for. Two people sharing a local config
	// need not have named the server alike.
	home := localEnv(t)
	user := DefaultState()
	_ = user.AddServer(ServerEntry{Name: "mine", Host: "https://acme.example.com"})
	saveUser(t, user)
	root := filepath.Join(home, "repo")
	writeFile(t, filepath.Join(root, ".qalum", "config"), `{
	  "currentServer": "acme",
	  "servers": {"acme": {"host": "acme.example.com"}},
	  "connections": {"web": {"server": "acme", "servicePort": 3000}}
	}`)
	eff, err := LoadEffectiveAt(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := eff.Servers["acme"]; ok {
		t.Errorf("the local config's name for the user's server was kept as a second server")
	}
	if eff.CurrentServer != "mine" {
		t.Errorf("current = %q; want the user's name", eff.CurrentServer)
	}
	// The "server" an older version wrote into the connection is not read: a
	// connection names no server.
	if _, ok := eff.Connections["web"]; !ok {
		t.Errorf("web was not read")
	}
}

func TestALocalConfigThatCannotBeReadIsAnError(t *testing.T) {
	home := localEnv(t)
	root := filepath.Join(home, "repo")
	for _, body := range []string{
		`{not json`,
		`{"connections":{"web":{"servicePort":"atuo"}}}`,
		`{"servers":{"bad name!":{"host":"a.example.com"}},"connections":{}}`,
		`{"randomFallback":"sometimes","connections":{}}`,
	} {
		writeFile(t, filepath.Join(root, ".qalum", "config"), body)
		_, err := LoadEffectiveAt(root)
		var pfe *LocalFileError
		if !errors.As(err, &pfe) {
			t.Errorf("%s: err = %v, want a LocalFileError", body, err)
		}
	}
}

func TestNoLocalConfigIsTheUsersOwnState(t *testing.T) {
	home := localEnv(t)
	user := DefaultState()
	_ = user.AddConnection(ConnectionEntry{Name: "web", ServicePort: 3000})
	saveUser(t, user)
	eff, err := LoadEffectiveAt(home)
	if err != nil || eff.LocalFile != "" || eff.Connections["web"].ServicePort != 3000 || eff.ConnectionFromLocal("web") {
		t.Fatalf("eff = %+v, %v", eff, err)
	}
}

func TestServicePortReadsANumberOrAuto(t *testing.T) {
	for body, want := range map[string]ConnectionEntry{
		`{"servicePort":3000}`:   {ServicePort: 3000},
		`{"servicePort":"auto"}`: {ServiceAuto: true},
		`{}`:                     {},
	} {
		var c ConnectionEntry
		if err := json.Unmarshal([]byte(body), &c); err != nil || c.ServicePort != want.ServicePort || c.ServiceAuto != want.ServiceAuto {
			t.Errorf("%s = %+v, %v", body, c, err)
		}
	}
	for _, body := range []string{`{"servicePort":"3000"}`, `{"servicePort":"Auto"}`, `{"servicePort":true}`} {
		var c ConnectionEntry
		if err := json.Unmarshal([]byte(body), &c); err == nil {
			t.Errorf("%s accepted as %+v", body, c)
		}
	}
	// And back: auto is written as "auto", a port as its number.
	b, _ := json.Marshal(ConnectionEntry{Name: "web", ServiceAuto: true, ServiceDir: "apps/web"})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["servicePort"] != "auto" || m["serviceDir"] != "apps/web" || m["Local config"] != nil || m["ServiceAuto"] != nil {
		t.Errorf("marshal = %s", b)
	}
	b, _ = json.Marshal(ConnectionEntry{Name: "web", ServicePort: 8080, LocalRoot: "/somewhere"})
	if string(b) == "" || json.Unmarshal(b, &m) != nil || m["servicePort"] != float64(8080) || m["Local config"] != nil {
		t.Errorf("marshal = %s", b)
	}
}

func TestAutoForChecksWhatALocalConfigMaySay(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo")
	ok := ConnectionEntry{Name: "web", ServiceAuto: true, LocalRoot: root, ServiceDir: "apps/web", ServicePortRange: "5173-5199"}
	a, auto, err := ok.AutoFor()
	if err != nil || !auto || !SamePath(a.Dir, filepath.Join(root, "apps", "web")) || a.Min != 5173 || a.Max != 5199 {
		t.Fatalf("AutoFor = %+v, %v, %v", a, auto, err)
	}
	if a, _, err := (ConnectionEntry{ServiceAuto: true, LocalRoot: root}).AutoFor(); err != nil || !SamePath(a.Dir, root) || a.Min != 0 {
		t.Errorf("no dir, no range = %+v, %v; want the root, every port", a, err)
	}
	if _, auto, err := (ConnectionEntry{ServicePort: 3000}).AutoFor(); auto || err != nil {
		t.Errorf("fixed port = %v, %v; want nothing automatic", auto, err)
	}

	cases := map[string]struct {
		c    ConnectionEntry
		kind string
	}{
		"user config":       {ConnectionEntry{Name: "web", ServiceAuto: true}, AutoOutsideLocal},
		"dir leaves":        {ConnectionEntry{ServiceAuto: true, LocalRoot: root, ServiceDir: "../other"}, AutoBadDir},
		"dir leaves deeper": {ConnectionEntry{ServiceAuto: true, LocalRoot: root, ServiceDir: "apps/../../other"}, AutoBadDir},
		"dir absolute":      {ConnectionEntry{ServiceAuto: true, LocalRoot: root, ServiceDir: "/etc"}, AutoBadDir},
		"range reversed":    {ConnectionEntry{ServiceAuto: true, LocalRoot: root, ServicePortRange: "5199-5173"}, AutoBadRange},
		"range open":        {ConnectionEntry{ServiceAuto: true, LocalRoot: root, ServicePortRange: "5173"}, AutoBadRange},
		"range too high":    {ConnectionEntry{ServiceAuto: true, LocalRoot: root, ServicePortRange: "1-70000"}, AutoBadRange},
		"remote host":       {ConnectionEntry{ServiceAuto: true, LocalRoot: root, ServiceHost: "10.0.0.5"}, AutoRemoteHost},
		"dir on fixed":      {ConnectionEntry{ServicePort: 3000, ServiceDir: "apps/web"}, AutoOnlyField},
		"range on fixed":    {ConnectionEntry{ServicePort: 3000, ServicePortRange: "1-2"}, AutoOnlyField},
	}
	for name, tc := range cases {
		_, _, err := tc.c.AutoFor()
		var ae *AutoError
		if !errors.As(err, &ae) || ae.Kind != tc.kind {
			t.Errorf("%s: err = %v, want kind %s", name, err, tc.kind)
		}
	}
	for _, host := range []string{"127.0.0.1", "localhost", "::1", "[::1]", ""} {
		if _, _, err := (ConnectionEntry{ServiceAuto: true, LocalRoot: root, ServiceHost: host}).AutoFor(); err != nil {
			t.Errorf("host %q: %v, want accepted", host, err)
		}
	}
}

func TestInitLocalWritesOnceAndNeverTheUserConfig(t *testing.T) {
	outside := t.TempDir()
	home := localEnv(t)
	dir := filepath.Join(home, "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := ServerEntry{Name: "acme", Host: "https://acme.example.com"}
	conn := ConnectionEntry{Name: "web", App: "web", ServiceAuto: true}
	path, err := InitLocal(dir, LocalInit{Server: &srv, Connection: &conn})
	if err != nil || !SamePath(path, filepath.Join(dir, ".qalum", "config")) {
		t.Fatalf("InitLocal = %q, %v", path, err)
	}
	eff, err := LoadEffectiveAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c := eff.Connections["web"]; !c.ServiceAuto || eff.CurrentServer != "acme" ||
		eff.Servers["acme"].Host != "https://acme.example.com" {
		t.Errorf("read back = %+v / %+v", eff.Connections, eff.Servers)
	}

	if _, err := InitLocal(dir, LocalInit{}); !errors.Is(err, ErrLocalExists) {
		t.Errorf("second init = %v, want ErrLocalExists", err)
	}
	if _, err := InitLocal(home, LocalInit{}); !errors.Is(err, ErrLocalIsUserConfig) {
		t.Errorf("init at home = %v, want ErrLocalIsUserConfig", err)
	}
	t.Setenv("QALUM_CONFIG_HOME", filepath.Join(outside, "elsewhere", ".qalum"))
	if _, err := InitLocal(filepath.Join(outside, "elsewhere"), LocalInit{}); !errors.Is(err, ErrLocalIsUserConfig) {
		t.Errorf("init over QALUM_CONFIG_HOME = %v, want ErrLocalIsUserConfig", err)
	}
}
