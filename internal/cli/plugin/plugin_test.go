package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"testing"
)

// fileFor is the file name of plugin name on this platform.
func fileFor(name string) string {
	if runtime.GOOS == "windows" {
		return Prefix + name + ".exe"
	}
	return Prefix + name
}

// put writes an (unrunnable) plugin file named for name into dir.
func put(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, fileFor(name))
	if err := os.WriteFile(p, []byte("not run"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// fetcher answers for each path with a document, an error, or (absent) valid
// metadata; it counts what it was asked.
type fetcher struct {
	mu      sync.Mutex
	answers map[string]string
	fails   map[string]error
	asked   []string
}

func (f *fetcher) fetch(_ context.Context, path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, path)
	if err := f.fails[path]; err != nil {
		return nil, err
	}
	if a, ok := f.answers[path]; ok {
		return []byte(a), nil
	}
	return json.Marshal(Metadata{SchemaVersion: "0.1.0", ShortDescription: "from " + path})
}

func exeAt(path string) func() (string, error) {
	return func() (string, error) { return path, nil }
}

func TestDirsAreTheExtraDirsThenTheConfigHomeThenTheExecutablesDirectory(t *testing.T) {
	base := t.TempDir()
	extra1, extra2 := filepath.Join(base, "x1"), filepath.Join(base, "x2")
	home := filepath.Join(base, "home")
	exe := filepath.Join(base, "bin", "qalum.exe")
	put(t, filepath.Dir(exe), "unused") // the bin directory exists
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}

	dirs, problems := Dirs([]string{extra1, "relative/dir", extra2, extra1}, home, exeAt(exe))
	want := []string{extra1, extra2, filepath.Join(home, DirName), filepath.Join(base, "bin", DirName)}
	if !reflect.DeepEqual(dirs, want) {
		t.Fatalf("dirs = %v\nwant %v", dirs, want)
	}
	if len(problems) != 1 || problems[0].Dir != "relative/dir" || problems[0].Err.Reason != RelativeDir {
		t.Fatalf("problems = %+v, want the relative directory alone", problems)
	}
}

func TestTheExecutablesDirectoryIsWhereItReallyIs(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "install", "qalum.exe")
	put(t, filepath.Dir(real), "unused")
	if err := os.WriteFile(real, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "links", "qalum.exe")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot make a symlink here: %v", err)
	}
	got, p := ExecutableDir(exeAt(link))
	if p != nil {
		t.Fatalf("problem: %+v", p.Err)
	}
	wantReal, _ := filepath.EvalSymlinks(filepath.Dir(real))
	if want := filepath.Join(wantReal, DirName); got != want {
		t.Fatalf("dir = %s, want %s (where the link points, not where it is)", got, want)
	}
}

func TestAnUnknownExecutableIsAProblemNotADirectory(t *testing.T) {
	dirs, problems := Dirs(nil, t.TempDir(), func() (string, error) { return "", errors.New("no /proc") })
	if len(dirs) != 1 {
		t.Fatalf("dirs = %v, want only the config home's", dirs)
	}
	if len(problems) != 1 || problems[0].Err.Reason != NoExecutableDir {
		t.Fatalf("problems = %+v", problems)
	}
}

func TestNameFromFile(t *testing.T) {
	for _, tc := range []struct {
		file, goos, name string
		ok               bool
	}{
		{"qalum-desktop", "linux", "desktop", true},
		{"qalum-desktop.exe", "linux", "desktop.exe", true}, // a candidate; its name is not valid
		{"qalum-desktop.exe", "windows", "desktop", true},
		{"qalum-desktop", "windows", "", false}, // Windows runs only .exe
		{"qalum-desktop.bat", "windows", "", false},
		{"qalum-desktop.EXE", "windows", "", false},
		{"docker-compose", "linux", "", false},
		{"qalum-", "linux", "", false},
		{"qalum-.exe", "windows", "", false},
	} {
		name, ok := NameFromFile(tc.file, tc.goos)
		if name != tc.name || ok != tc.ok {
			t.Errorf("NameFromFile(%q, %s) = %q, %v; want %q, %v", tc.file, tc.goos, name, ok, tc.name, tc.ok)
		}
	}
}

func TestTheFirstDirectoryWinsAndTheRestAreShadowed(t *testing.T) {
	base := t.TempDir()
	d1, d2, d3 := filepath.Join(base, "1"), filepath.Join(base, "2"), filepath.Join(base, "3")
	first := put(t, d1, "hello")
	second := put(t, d2, "hello")
	third := put(t, d3, "hello")
	only := put(t, d3, "other")
	f := &fetcher{}

	plugins, problems := Discover(context.Background(), []string{d1, filepath.Join(base, "missing"), d2, d3}, nil, f.fetch)
	if len(problems) != 0 {
		t.Fatalf("problems = %+v; a directory that does not exist is skipped without a word", problems)
	}
	if len(plugins) != 2 || plugins[0].Name != "hello" || plugins[1].Name != "other" {
		t.Fatalf("plugins = %+v", plugins)
	}
	h := plugins[0]
	if h.Path != first || !reflect.DeepEqual(h.ShadowedPaths, []string{second, third}) || h.Err != nil {
		t.Fatalf("hello = %+v; want %s, shadowing %s and %s", h, first, second, third)
	}
	if h.Metadata.ShortDescription != "from "+first {
		t.Fatalf("metadata came from %q, want the first file", h.Metadata.ShortDescription)
	}
	if plugins[1].Path != only {
		t.Fatalf("other = %+v", plugins[1])
	}

	p, ok := Find(context.Background(), []string{d1, d2}, "hello", nil, f.fetch)
	if !ok || p.Path != first {
		t.Fatalf("Find = %+v, %v; want %s", p, ok, first)
	}
	if _, ok := Find(context.Background(), []string{d1, d2}, "nosuch", nil, f.fetch); ok {
		t.Fatal("Find found a plugin that is not there")
	}
}

func TestAnInvalidFirstFileIsNotReplacedByAShadowedOne(t *testing.T) {
	base := t.TempDir()
	bad := put(t, filepath.Join(base, "1"), "hello")
	put(t, filepath.Join(base, "2"), "hello")
	f := &fetcher{answers: map[string]string{bad: `{"SchemaVersion":"9.0.0"}`}}

	p, ok := Find(context.Background(), []string{filepath.Join(base, "1"), filepath.Join(base, "2")}, "hello", nil, f.fetch)
	if !ok || p.Path != bad || p.Err == nil || p.Err.Reason != SchemaVersion {
		t.Fatalf("Find = %+v, %v; want the first file, invalid", p, ok)
	}
}

func TestOnlyRegularFilesAndSymlinksToThemAreCandidates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	target := put(t, t.TempDir(), "target")
	if err := os.MkdirAll(filepath.Join(dir, fileFor("adir")), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "plain")
	if err := os.Symlink(target, filepath.Join(dir, fileFor("linked"))); err != nil {
		t.Skipf("cannot make a symlink here: %v", err)
	}
	if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, fileFor("broken"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, fileFor("adir")), filepath.Join(dir, fileFor("todir"))); err != nil {
		t.Fatal(err)
	}
	plugins, _ := Discover(context.Background(), []string{dir}, nil, (&fetcher{}).fetch)
	var names []string
	for _, p := range plugins {
		names = append(names, p.Name)
	}
	if want := []string{"linked", "plain"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("candidates = %v, want %v", names, want)
	}
}

func TestWindowsRunsOnlyExeFiles(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the .exe rule is Windows'")
	}
	dir := t.TempDir()
	for _, f := range []string{"qalum-noext", "qalum-script.cmd", "qalum-good.exe"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	plugins, _ := Discover(context.Background(), []string{dir}, nil, (&fetcher{}).fetch)
	if len(plugins) != 1 || plugins[0].Name != "good" {
		t.Fatalf("plugins = %+v, want good alone", plugins)
	}
}

func TestWhatMakesAPluginInvalid(t *testing.T) {
	dir := t.TempDir()
	paths := map[string]string{}
	for _, n := range []string{"Upper", "a_b", "9lives", "connect", "noanswer", "notjson", "noschema", "future", "good"} {
		paths[n] = put(t, dir, n)
	}
	f := &fetcher{
		fails: map[string]error{paths["noanswer"]: errors.New("exit status 1")},
		answers: map[string]string{
			paths["notjson"]:  "Usage: something",
			paths["noschema"]: `{"Version":"1.0.0"}`,
			paths["future"]:   `{"SchemaVersion":"2.0.0"}`,
			paths["good"]:     `{"SchemaVersion":"0.1.0","Version":"1.2.3","ShortDescription":"Good","Hidden":true,"Vendor":"ignored"}`,
		},
	}
	plugins, _ := Discover(context.Background(), []string{dir}, map[string]bool{"connect": true}, f.fetch)
	got := map[string]Plugin{}
	for _, p := range plugins {
		got[p.Name] = p
	}
	want := map[string]Reason{
		"Upper": BadName, "a_b": BadName, "9lives": BadName, "connect": Builtin,
		"noanswer": MetadataFailed, "notjson": MetadataInvalid, "noschema": SchemaVersion, "future": SchemaVersion,
	}
	for n, r := range want {
		if p := got[n]; p.Err == nil || p.Err.Reason != r {
			t.Errorf("%s: err = %+v, want %s", n, p.Err, r)
		}
	}
	if g := got["good"]; g.Err != nil || !reflect.DeepEqual(g.Metadata, Metadata{SchemaVersion: "0.1.0", Version: "1.2.3", ShortDescription: "Good", Hidden: true}) {
		t.Errorf("good = %+v", g)
	}
	// A plugin ruled out by its name is never run, not even for its metadata.
	for _, asked := range f.asked {
		for _, n := range []string{"Upper", "a_b", "9lives", "connect"} {
			if asked == paths[n] {
				t.Errorf("%s was asked for its metadata", n)
			}
		}
	}
}

func TestSchemaVersionsAccepted(t *testing.T) {
	for v, ok := range map[string]bool{
		"0.1.0": true, "0.2.13": true, "1.0.0": true, "1.99.0": true,
		"": false, "2.0.0": false, "10.0.0": false, "0.1": false, "v0.1.0": false,
		"01.0.0": false, "0.1.0-rc1": false, "1.0.0+build": false, " 0.1.0": false,
	} {
		_, err := ParseMetadata([]byte(`{"SchemaVersion":"` + v + `"}`))
		if (err == nil) != ok {
			t.Errorf("SchemaVersion %q: err = %v, want accepted=%v", v, err, ok)
		}
	}
	if _, err := ParseMetadata([]byte(`null`)); err == nil || err.Reason != SchemaVersion {
		t.Errorf("null: err = %v, want a missing SchemaVersion", err)
	}
}

func TestShortDescriptionsPickTheCLILanguageAndFallBackToShortDescription(t *testing.T) {
	m, err := ParseMetadata([]byte(`{"SchemaVersion":"0.1.0","ShortDescription":"Open it",
		"ShortDescriptions":{"en":"Open it (en)","zh-TW":"開啟","ja":"","fr":"Ouvrir"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for catalogue, want := range map[string]string{
		"en":    "Open it (en)",
		"zh-TW": "開啟",
		"ja":    "Open it", // empty is as good as absent
		"zh-tw": "Open it", // the keys are the catalogue tags, as written
		"":      "Open it",
	} {
		if got := m.Description(catalogue); got != want {
			t.Errorf("Description(%q) = %q, want %q", catalogue, got, want)
		}
	}

	// Without ShortDescriptions, every language gets ShortDescription.
	plain, err := ParseMetadata([]byte(`{"SchemaVersion":"0.1.0","ShortDescription":"Open it"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.Description("ja"); got != "Open it" {
		t.Errorf("Description(ja) = %q, want ShortDescription", got)
	}
}

func TestAMalformedShortDescriptionsIsIgnoredNotFatal(t *testing.T) {
	for _, v := range []string{
		`"開啟"`, `["開啟"]`, `42`, `true`, `null`,
		`{"zh-TW":42}`, `{"zh-TW":"開啟","ja":null}`, `{"zh-TW":{"text":"開啟"}}`,
	} {
		m, err := ParseMetadata([]byte(`{"SchemaVersion":"0.1.0","ShortDescription":"Open it","Hidden":true,"ShortDescriptions":` + v + `}`))
		if err != nil {
			t.Errorf("ShortDescriptions %s: the plugin became invalid: %v", v, err)
			continue
		}
		if m.ShortDescriptions != nil || m.Description("zh-TW") != "Open it" || !m.Hidden {
			t.Errorf("ShortDescriptions %s: got %+v, want the field dropped and the rest kept", v, m)
		}
	}
}
