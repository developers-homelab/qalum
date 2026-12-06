package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// store_extra_test.go covers the local config home: where it lives, what it
// stores, and invariant 11 — removing a connection is a local operation that
// never touches the server registry.

func withHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	return home
}

// --- config home resolution ---

func TestHomeHonoursTheEnvironmentOverride(t *testing.T) {
	home := withHome(t)
	got, err := Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if got != home {
		t.Fatalf("Home = %q, want %q", got, home)
	}
}

func TestTheConfigFileIsDotQalumConfigUnderTheUserHome(t *testing.T) {
	// CD-018. The whole point is that this is one path, not a per-platform
	// one, so the assertion is the literal path -- an assertion that merely
	// checked for a "qalum" component would pass on every wrong answer
	// this is here to prevent.
	t.Setenv("QALUM_CONFIG_HOME", "")
	user, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no user home on this host: %v", err)
	}

	got, err := Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if want := filepath.Join(user, ".qalum"); got != want {
		t.Fatalf("Home = %q, want %q", got, want)
	}

	file, err := ConfigHomeFile()
	if err != nil {
		t.Fatalf("ConfigHomeFile: %v", err)
	}
	if want := filepath.Join(user, ".qalum", "config"); file != want {
		t.Fatalf("config file = %q, want %q", file, want)
	}
	if filepath.Ext(file) != "" {
		t.Fatalf("config file %q has an extension; the path is ~/.qalum/config", file)
	}
}

func TestTheConfigPathDoesNotComeFromTheOSConfigDir(t *testing.T) {
	// os.UserConfigDir is what made the path differ per platform. On a host
	// where the two happen to coincide there is nothing to tell apart, so
	// this only asserts when they differ -- which is all three real platforms.
	t.Setenv("QALUM_CONFIG_HOME", "")
	osConfig, err := os.UserConfigDir()
	if err != nil {
		t.Skipf("no user config dir on this host: %v", err)
	}
	user, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no user home on this host: %v", err)
	}
	if osConfig == user {
		t.Skip("this host puts the config dir at the home dir")
	}
	got, err := Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if got == filepath.Join(osConfig, "qalum") {
		t.Fatalf("Home = %q, which is the OS config dir again", got)
	}
}

func TestSaveAndLoadAgreeOnTheFilename(t *testing.T) {
	// Save used to spell the filename out for itself instead of asking
	// ConfigHomeFile, so changing one changed only half the story: writes
	// went to one file and reads looked in another.
	home := withHome(t)
	if err := Save(&State{CurrentServer: "work"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var names []string
	for _, e := range entries {
		// The lock beside it is not a state file (lock.go).
		if e.Name() != LockFileName {
			names = append(names, e.Name())
		}
	}
	if len(names) != 1 || names[0] != "config" {
		t.Fatalf("config home holds %v, want exactly [config] besides %s", names, LockFileName)
	}
	back, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if back.CurrentServer != "work" {
		t.Fatalf("Load read %q back, want work", back.CurrentServer)
	}
}

func TestEnsureHomeCreatesTheDirectory(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "nested", "qalum")
	t.Setenv("QALUM_CONFIG_HOME", home)

	got, err := EnsureHome()
	if err != nil {
		t.Fatalf("EnsureHome: %v", err)
	}
	if got != home {
		t.Fatalf("EnsureHome = %q, want %q", got, home)
	}
	st, err := os.Stat(home)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !st.IsDir() {
		t.Fatal("EnsureHome did not create a directory")
	}
}

func TestEnsureHomeIsIdempotent(t *testing.T) {
	withHome(t)
	if _, err := EnsureHome(); err != nil {
		t.Fatalf("first EnsureHome: %v", err)
	}
	if _, err := EnsureHome(); err != nil {
		t.Fatalf("second EnsureHome: %v", err)
	}
}

func TestEnsureHomeReportsAnUncreatableDirectory(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocked")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	t.Setenv("QALUM_CONFIG_HOME", filepath.Join(blocker, "qalum"))

	if _, err := EnsureHome(); err == nil {
		t.Fatal("EnsureHome succeeded under a regular file")
	}
}

func TestConfigHomeFileSitsUnderTheHome(t *testing.T) {
	home := withHome(t)
	got, err := ConfigHomeFile()
	if err != nil {
		t.Fatalf("ConfigHomeFile: %v", err)
	}
	if got != filepath.Join(home, "config") {
		t.Fatalf("ConfigHomeFile = %q", got)
	}
}

// --- load / save ---

func TestLoadOnAFreshHomeReturnsDefaults(t *testing.T) {
	withHome(t)
	st, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st.Servers == nil || st.Connections == nil {
		t.Fatal("Load returned nil maps; every caller would have to nil-check")
	}
	if st.RandomFallback != "reject" {
		t.Fatalf("randomFallback = %q, want reject (CD-009)", st.RandomFallback)
	}
}

func TestRandomFallbackDefaultsToReject(t *testing.T) {
	// CD-009: a random URL has little value for the main use — sending a
	// colleague a link — so the default is an explicit failure.
	if got := DefaultState().RandomFallback; got != "reject" {
		t.Fatalf("randomFallback = %q, want reject", got)
	}
}

func TestSaveThenLoadRoundTrips(t *testing.T) {
	withHome(t)
	st := DefaultState()
	if err := st.AddServer(ServerEntry{Name: "work", Host: "control.example.com"}); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	if err := st.AddConnection(ConnectionEntry{
		Name: "demo", App: "demo", ServicePort: 3000,
		ServiceProtocol: "https", ServiceSNI: "localhost", ServiceTLSVerify: true,
		RandomFallback: "accept",
	}); err != nil {
		t.Fatalf("AddConnection: %v", err)
	}
	if err := st.UseServer("work"); err != nil {
		t.Fatalf("UseServer: %v", err)
	}
	if err := Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.CurrentServer != "work" {
		t.Errorf("currentServer = %q", got.CurrentServer)
	}
	if got.Servers["work"].Host != "https://control.example.com" {
		t.Errorf("server = %+v", got.Servers["work"])
	}
	c := got.Connections["demo"]
	if c.ServicePort != 3000 || c.ServiceProtocol != "https" || c.ServiceSNI != "localhost" || !c.ServiceTLSVerify {
		t.Errorf("connection = %+v", c)
	}
	if c.RandomFallback != "accept" {
		t.Errorf("randomFallback = %q", c.RandomFallback)
	}
}

func TestSavedConfigIsMode0600(t *testing.T) {
	// The file records which server a token belongs to; it is not a secret
	// but it is per-user state.
	if runtime.GOOS == "windows" {
		t.Skip("Unix file modes are not meaningful on Windows")
	}
	home := withHome(t)
	if err := Save(DefaultState()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	st, err := os.Stat(filepath.Join(home, "config"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config mode = %#o, want 0600", perm)
	}
}

func TestLoadReportsACorruptConfig(t *testing.T) {
	// Silently resetting to defaults would drop every configured server and
	// connection without telling the user.
	home := withHome(t)
	if err := os.WriteFile(filepath.Join(home, "config"), []byte("{{{"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted a corrupt config")
	}
}

func TestLoadFillsNilMapsFromAMinimalFile(t *testing.T) {
	home := withHome(t)
	if err := os.WriteFile(filepath.Join(home, "config"), []byte(`{"currentServer":"work"}`), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	st, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st.Servers == nil || st.Connections == nil {
		t.Fatal("Load left nil maps for a minimal file")
	}
	if st.RandomFallback != "reject" {
		t.Fatalf("randomFallback = %q, want reject", st.RandomFallback)
	}
}

func TestSaveReportsAnUnwritableHome(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocked")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	t.Setenv("QALUM_CONFIG_HOME", filepath.Join(blocker, "qalum"))

	if err := Save(DefaultState()); err == nil {
		t.Fatal("Save succeeded under a regular file")
	}
}

func TestConfigStoresNoTokenMaterial(t *testing.T) {
	// AUTH-091: configuration holds no secret.
	home := withHome(t)
	st := DefaultState()
	if err := st.AddServer(ServerEntry{Name: "work", Host: "control.example.com"}); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	if err := Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(home, "config"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if string(data) != "" && contains(string(data), "pthk_") {
		t.Fatalf("config contains credential material: %s", data)
	}
}

// --- server CRUD ---

func TestAddServerRejectsADuplicate(t *testing.T) {
	st := DefaultState()
	if err := st.AddServer(ServerEntry{Name: "work", Host: "work.example.com"}); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	if err := st.AddServer(ServerEntry{Name: "work", Host: "work.example.com"}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("AddServer = %v, want ErrAlreadyExists", err)
	}
}

func TestRemoveServerClearsTheCurrentSelection(t *testing.T) {
	// Leaving `currentServer` pointing at a removed entry would make the next
	// command fail with a confusing "unknown server".
	st := DefaultState()
	_ = st.AddServer(ServerEntry{Name: "work", Host: "work.example.com"})
	_ = st.AddServer(ServerEntry{Name: "staging", Host: "staging.example.com"})
	_ = st.UseServer("work")

	if err := st.RemoveServer("work"); err != nil {
		t.Fatalf("RemoveServer: %v", err)
	}
	if st.CurrentServer != "" {
		t.Fatalf("currentServer = %q after removing the selected server", st.CurrentServer)
	}
	if _, ok := st.Servers["staging"]; !ok {
		t.Fatal("removing one server dropped another")
	}
}

func TestRemoveServerLeavesADifferentSelectionAlone(t *testing.T) {
	st := DefaultState()
	_ = st.AddServer(ServerEntry{Name: "work", Host: "work.example.com"})
	_ = st.AddServer(ServerEntry{Name: "staging", Host: "staging.example.com"})
	_ = st.UseServer("work")

	if err := st.RemoveServer("staging"); err != nil {
		t.Fatalf("RemoveServer: %v", err)
	}
	if st.CurrentServer != "work" {
		t.Fatalf("currentServer = %q, want work", st.CurrentServer)
	}
}

func TestRemoveUnknownServer(t *testing.T) {
	if err := DefaultState().RemoveServer("absent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveServer = %v, want ErrNotFound", err)
	}
}

func TestUseServerSelectsAndRejectsUnknown(t *testing.T) {
	st := DefaultState()
	_ = st.AddServer(ServerEntry{Name: "work", Host: "work.example.com"})

	if err := st.UseServer("work"); err != nil {
		t.Fatalf("UseServer: %v", err)
	}
	if st.CurrentServer != "work" {
		t.Fatalf("currentServer = %q", st.CurrentServer)
	}
	if err := st.UseServer("absent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UseServer = %v, want ErrNotFound", err)
	}
	if st.CurrentServer != "work" {
		t.Fatal("a failed UseServer changed the selection")
	}
}

// --- connection CRUD ---

func TestAddConnectionRejectsADuplicate(t *testing.T) {
	st := DefaultState()
	if err := st.AddConnection(ConnectionEntry{Name: "demo"}); err != nil {
		t.Fatalf("AddConnection: %v", err)
	}
	if err := st.AddConnection(ConnectionEntry{Name: "demo"}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("AddConnection = %v, want ErrAlreadyExists", err)
	}
}

func TestRemoveConnectionTouchesNoServerState(t *testing.T) {
	// Invariant 11: removing a local shortcut must not release a hostname.
	// The app registry lives on the server and this function must not reach it.
	st := DefaultState()
	_ = st.AddServer(ServerEntry{Name: "work", Host: "control.example.com"})
	_ = st.AddConnection(ConnectionEntry{Name: "demo", App: "demo", ServicePort: 3000})
	_ = st.UseServer("work")

	if err := st.RemoveConnection("demo"); err != nil {
		t.Fatalf("RemoveConnection: %v", err)
	}
	if _, ok := st.Connections["demo"]; ok {
		t.Fatal("the connection was not removed")
	}
	if _, ok := st.Servers["work"]; !ok {
		t.Fatal("removing a connection removed its server")
	}
	if st.CurrentServer != "work" {
		t.Fatal("removing a connection changed the current server")
	}
}

func TestRemoveUnknownConnection(t *testing.T) {
	if err := DefaultState().RemoveConnection("absent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveConnection = %v, want ErrNotFound", err)
	}
}

func TestConnectionsAndServersAreSeparateNamespaces(t *testing.T) {
	// Invariant 2: `config <noun>` manages local state, and a connection and a
	// server may share a name without colliding.
	st := DefaultState()
	if err := st.AddServer(ServerEntry{Name: "demo", Host: "demo.example.com"}); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	if err := st.AddConnection(ConnectionEntry{Name: "demo"}); err != nil {
		t.Fatalf("AddConnection: %v", err)
	}
	if len(st.Servers) != 1 || len(st.Connections) != 1 {
		t.Fatal("the two namespaces collided")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestAPreMoveInstallIsCarriedAcrossOnFirstRead(t *testing.T) {
	// The config home moved from the OS config dir to ~/.qalum. Someone
	// who upgrades has servers and connections there; coming up with an empty
	// configuration and no message would read as data loss, and re-running
	// login would be the obvious wrong remedy.
	t.Setenv("QALUM_CONFIG_HOME", "")
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	t.Setenv("APPDATA", filepath.Join(base, "AppData", "Roaming"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, ".config"))

	legacy := legacyHome()
	if legacy == "" {
		t.Skip("no legacy home on this host")
	}
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	body := `{"currentServer":"work","servers":{"work":{"name":"work","host":"https://p.example.com"}}}`
	if err := os.WriteFile(filepath.Join(legacy, "config.json"), []byte(body), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.CurrentServer != "work" || got.Servers["work"].Host != "https://p.example.com" {
		t.Fatalf("Load lost the pre-move configuration: %+v", got)
	}

	// It is now at the new path, so the next read needs no legacy at all.
	newPath, err := ConfigHomeFile()
	if err != nil {
		t.Fatalf("ConfigHomeFile: %v", err)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("state was not written to %s: %v", newPath, err)
	}
	// And the original is left alone: an older build run afterwards still
	// finds it where it expects.
	if _, err := os.Stat(filepath.Join(legacy, "config.json")); err != nil {
		t.Fatalf("the pre-move file was removed: %v", err)
	}
}

func TestAnExplicitConfigHomeNeverAdoptsALegacyOne(t *testing.T) {
	// QALUM_CONFIG_HOME is how an isolated environment is built -- CI, a
	// test, a second identity on one machine. Reaching outside it to pull in
	// the developer's own configuration would break that isolation.
	base := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", filepath.Join(base, "isolated"))
	if legacyHome() != "" {
		t.Fatalf("legacyHome = %q with an explicit home set", legacyHome())
	}
	got, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Servers) != 0 {
		t.Fatalf("an explicit home picked up %d server(s)", len(got.Servers))
	}
}

func TestTheMoveCarriesTheKeysButNotTheOldTokenFile(t *testing.T) {
	// Carrying only `config` would list every server and be able to reach
	// none of them: the device key lives beside it. The user would read that
	// as "log in again", which regenerates a key and needs an administrator to
	// approve it -- a lot of work for a moved file.
	//
	// `tokens.enc` belongs to the token store the 2026-09-06 redesign removed.
	// Nothing reads it, so it stays behind instead of becoming a second copy
	// of old secrets that nothing manages.
	t.Setenv("QALUM_CONFIG_HOME", "")
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	t.Setenv("APPDATA", filepath.Join(base, "AppData", "Roaming"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, ".config"))

	legacy := legacyHome()
	if legacy == "" {
		t.Skip("no legacy home on this host")
	}
	if err := os.MkdirAll(filepath.Join(legacy, "keys"), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	files := map[string]string{
		filepath.Join(legacy, "config.json"):       `{"currentServer":"work"}`,
		filepath.Join(legacy, "tokens.enc"):        "encrypted-bytes",
		filepath.Join(legacy, "keys", "work.json"): `{"private_key":"secret"}`,
	}
	for p, body := range files {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatalf("WriteFile %s: %v", p, err)
		}
	}

	if _, err := Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}

	home, err := Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	for _, rel := range []string{"config", filepath.Join("keys", "work.json")} {
		if _, err := os.Stat(filepath.Join(home, rel)); err != nil {
			t.Errorf("%s was not carried across: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "tokens.enc")); !os.IsNotExist(err) {
		t.Errorf("tokens.enc was carried across (stat: %v); nothing reads it", err)
	}
	got, err := os.ReadFile(filepath.Join(home, "keys", "work.json"))
	if err != nil || string(got) != `{"private_key":"secret"}` {
		t.Errorf("the key file did not survive the move: %q %v", got, err)
	}
}

func TestTheMoveNeverOverwritesWhatIsAlreadyThere(t *testing.T) {
	// A home that already holds a key from this version is more current than
	// whatever the old location still has sitting in it.
	t.Setenv("QALUM_CONFIG_HOME", "")
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	t.Setenv("APPDATA", filepath.Join(base, "AppData", "Roaming"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, ".config"))

	legacy := legacyHome()
	if legacy == "" {
		t.Skip("no legacy home on this host")
	}
	if err := os.MkdirAll(filepath.Join(legacy, "keys"), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	_ = os.WriteFile(filepath.Join(legacy, "config.json"), []byte(`{}`), 0o600)
	_ = os.WriteFile(filepath.Join(legacy, "keys", "work.json"), []byte("stale"), 0o600)

	home, err := Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(home, "keys"), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "keys", "work.json"), []byte("current"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, err := Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(home, "keys", "work.json"))
	if string(got) != "current" {
		t.Fatalf("the migration overwrote a current key with %q", got)
	}
}

func TestTheMoveLeavesNoStrayConfigJSONBehind(t *testing.T) {
	// The state file is renamed, not copied. Copying it too would put a
	// `config.json` next to `config` in the new home -- two files that look
	// like the configuration, which is the confusion the move exists to end.
	t.Setenv("QALUM_CONFIG_HOME", "")
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	t.Setenv("APPDATA", filepath.Join(base, "AppData", "Roaming"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, ".config"))

	legacy := legacyHome()
	if legacy == "" {
		t.Skip("no legacy home on this host")
	}
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "config.json"), []byte(`{"currentServer":"work"}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, err := Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	home, err := Home()
	if err != nil {
		t.Fatalf("Home: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "config.json")); err == nil {
		t.Fatal("the new home holds a stray config.json alongside config")
	}
}
