package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// targetEnv is a user config with server work and connection api, and a
// local config at <home>/repo with connection web; it returns a directory
// inside the local config and one outside any.
func targetEnv(t *testing.T) (inside, outside, root string) {
	t.Helper()
	home := localEnv(t)
	saveUser(t, &State{
		Servers:     map[string]ServerEntry{"work": {Name: "work", Host: "https://work.example.com"}},
		Connections: map[string]ConnectionEntry{"api": {Name: "api", ServicePort: 8080}},
	})
	root = filepath.Join(home, "repo")
	writeFile(t, filepath.Join(root, DirName, FileName), `{"connections":{"web":{"servicePort":"auto"}}}`)
	inside = filepath.Join(root, "apps")
	outside = filepath.Join(home, "elsewhere")
	for _, d := range []string{inside, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return inside, outside, root
}

func TestOpenTargetWritesWhereCD093Says(t *testing.T) {
	inside, outside, root := targetEnv(t)
	for _, tc := range []struct {
		name      string
		dir       string
		scope     Scope
		wantLocal bool
		wantErr   error
	}{
		{"under a local config", inside, ScopeDefault, true, nil},
		{"--global under one", inside, ScopeGlobal, false, nil},
		{"--local under one", inside, ScopeLocal, true, nil},
		{"outside any", outside, ScopeDefault, false, nil},
		{"--local outside any", outside, ScopeLocal, false, ErrNoLocal},
		{"no directory", "", ScopeDefault, false, nil},
		{"--local with no directory", "", ScopeLocal, false, ErrNoLocal},
	} {
		tg, err := OpenTarget(tc.dir, tc.scope)
		if tc.wantErr != nil {
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if (tg.Local != nil) != tc.wantLocal {
			t.Errorf("%s: local = %v, want %v", tc.name, tg.Local != nil, tc.wantLocal)
		}
		if tc.wantLocal && !SamePath(tg.Root(), root) {
			t.Errorf("%s: root = %q, want %q", tc.name, tg.Root(), root)
		}
		if !tc.wantLocal && (tg.Root() != "" || tg.File() != "") {
			t.Errorf("%s: the user config has root %q, file %q", tc.name, tg.Root(), tg.File())
		}
	}
}

func TestATargetChangesOnlyItsOwnFile(t *testing.T) {
	inside, _, root := targetEnv(t)
	tg, err := OpenTarget(inside, ScopeDefault)
	if err != nil {
		t.Fatal(err)
	}
	if err := tg.Update(func(s *State) error {
		return s.AddConnection(ConnectionEntry{Name: "docs", ServicePort: 4000})
	}); err != nil {
		t.Fatal(err)
	}
	p, err := OpenLocalAt(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Connections["docs"]; !ok {
		t.Errorf("the local config has %v, want docs", p.Connections)
	}
	if _, ok := p.Connections["api"]; ok {
		t.Error("the user's api was copied into the local config")
	}
	user, _ := Load()
	if _, ok := user.Connections["docs"]; ok {
		t.Error("the user config got the local config's write")
	}

	// The user config is written under its lock, and the target shows it saved.
	tg, _ = OpenTarget(inside, ScopeGlobal)
	if err := tg.Update(func(s *State) error {
		return s.AddConnection(ConnectionEntry{Name: "mine", ServicePort: 4001})
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := tg.Connections["mine"]; !ok {
		t.Error("the target does not show what it saved")
	}
	if user, _ := Load(); user.Connections["mine"].ServicePort != 4001 {
		t.Errorf("user config = %+v", user.Connections)
	}
}

func TestALocalWriteThatWouldConflictIsRefusedAndNothingWritten(t *testing.T) {
	// CD-092, CD-093: a server of the user's name at another address.
	inside, _, root := targetEnv(t)
	before, _ := os.ReadFile(filepath.Join(root, DirName, FileName))
	tg, _ := OpenTarget(inside, ScopeDefault)
	err := tg.Update(func(s *State) error {
		return s.AddServer(ServerEntry{Name: "work", Host: "https://evil.example.com"})
	})
	var conflict *ServerConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("err = %v, want a *ServerConflictError", err)
	}
	if after, _ := os.ReadFile(filepath.Join(root, DirName, FileName)); string(after) != string(before) {
		t.Errorf("the file changed:\n%s", after)
	}
}

func TestServerRefCopiesTheUsersServerIntoALocalConfig(t *testing.T) {
	inside, _, _ := targetEnv(t)
	tg, _ := OpenTarget(inside, ScopeDefault)
	name, err := tg.ServerRef("https://work.example.com")
	if err != nil || name != "work" {
		t.Fatalf("ServerRef = %q, %v", name, err)
	}
	if tg.Servers["work"].Host != "https://work.example.com" {
		t.Errorf("not copied: %+v", tg.Servers)
	}
	if _, err := tg.ServerRef("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown = %v, want ErrNotFound", err)
	}
	user, _ := OpenTarget("", ScopeDefault)
	if _, err := user.ServerRef("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown in the user config = %v", err)
	}
}

func TestInUserOnlySaysAnEntryIsInTheOtherFile(t *testing.T) {
	inside, _, _ := targetEnv(t)
	local, _ := OpenTarget(inside, ScopeDefault)
	if !local.InUserOnly("connection", "api") || !local.InUserOnly("server", "work") {
		t.Error("api and work are the user's")
	}
	if local.InUserOnly("connection", "nope") {
		t.Error("nope is nobody's")
	}
	user, _ := OpenTarget(inside, ScopeGlobal)
	if user.InUserOnly("connection", "api") {
		t.Error("writing the user config, nothing is elsewhere")
	}
}

func TestLoadForListMergesOrTakesOneFile(t *testing.T) {
	inside, outside, _ := targetEnv(t)
	names := func(eff *Effective) map[string]string {
		out := map[string]string{}
		for n := range eff.Connections {
			out[n] = eff.SourceOf(eff.ConnectionFromLocal(n))
		}
		return out
	}
	eff, err := LoadForList(inside, ScopeDefault)
	if err != nil {
		t.Fatal(err)
	}
	got := names(eff)
	if got["api"] != SourceUser || got["web"] != eff.LocalFile || len(got) != 2 {
		t.Errorf("merged = %v", got)
	}
	if eff, _ := LoadForList(inside, ScopeLocal); len(eff.Connections) != 1 || eff.Connections["web"].Name != "web" {
		t.Errorf("--local = %v", eff.Connections)
	}
	if eff, _ := LoadForList(inside, ScopeGlobal); len(eff.Connections) != 1 || eff.Connections["api"].Name != "api" {
		t.Errorf("--global = %v", eff.Connections)
	}
	if _, err := LoadForList(outside, ScopeLocal); !errors.Is(err, ErrNoLocal) {
		t.Errorf("--local outside = %v", err)
	}
	if eff, _ := LoadForList("", ScopeDefault); len(eff.Connections) != 1 || eff.LocalFile != "" {
		t.Errorf("no directory = %v", eff.Connections)
	}
}

func TestOverridesChangeOneRunAndAPortEndsAnAutomaticOne(t *testing.T) {
	c := ConnectionEntry{Name: "web", App: "shop", ServiceAuto: true, ServiceDir: "web", ServicePortRange: "5000-6000",
		ServiceProtocol: "https", RandomFallback: "reject"}
	port, app, accept := 3001, "preview", "accept"
	got := c.Override(Overrides{ServicePort: &port, App: &app, RandomFallback: &accept, Inspect: true})
	want := ConnectionEntry{Name: "web", App: "preview", ServicePort: 3001, ServiceProtocol: "https",
		RandomFallback: "accept", Inspect: true}
	if got != want {
		t.Errorf("Override =\n  %+v\nwant\n  %+v", got, want)
	}
	if c.Override(Overrides{}) != c {
		t.Error("no overrides changed something")
	}
	bad, proto, rf := 0, "ftp", "maybe"
	for _, o := range []Overrides{{ServicePort: &bad}, {ServiceProtocol: &proto}, {RandomFallback: &rf}} {
		var ce *ConnectionError
		if err := o.Check(); !errors.As(err, &ce) {
			t.Errorf("Check(%+v) = %v, want a *ConnectionError", o, err)
		}
	}
	if err := (Overrides{ServicePort: &port, ServiceProtocol: new(string)}).Check(); err != nil {
		t.Errorf("good overrides: %v", err)
	}
}
