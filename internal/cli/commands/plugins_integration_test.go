//go:build integration

package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/plugin"
)

// CD-129 with real processes: the fake plugin of internal/cli/plugin/testdata,
// built with go build. It starts nothing itself, so nothing here re-executes
// the test binary.

func buildFakePlugin(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "fakeplugin")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", out,
		"github.com/developers-homelab/qalum/internal/cli/plugin/testdata/fakeplugin")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the fake plugin: %v\n%s", err, b)
	}
	return out
}

func installFake(t *testing.T, fake, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := plugin.Prefix + name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	p := filepath.Join(dir, file)
	if err := os.WriteFile(p, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func fakeBehaves(t *testing.T, dir, name string, b map[string]any) {
	t.Helper()
	data, _ := json.Marshal(b)
	if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPluginsRunForRealFromEveryDirectory(t *testing.T) {
	isolatedHome(t)
	home := os.Getenv("QALUM_CONFIG_HOME")
	behaviour := t.TempDir()
	t.Setenv("QALUM_FAKE_PLUGIN_DIR", behaviour)
	fake := buildFakePlugin(t)

	// qalum as installed: the binary in one directory, reached through a
	// symlink in another, with its cli-plugins beside the real one.
	bin := t.TempDir()
	exe := filepath.Join(bin, "qalum.exe")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "qalum.exe")
	if err := os.Symlink(exe, link); err != nil {
		t.Skipf("cannot make a symlink here: %v", err)
	}
	old := pluginExecutable
	pluginExecutable = func() (string, error) { return link, nil }
	t.Cleanup(func() { pluginExecutable = old; setResolvedLang("") })

	inExe := installFake(t, fake, filepath.Join(bin, plugin.DirName), "hello")
	fakeBehaves(t, behaviour, "hello", map[string]any{"exit": 7, "metadata": `{"SchemaVersion":"0.1.0",
		"ShortDescription":"Fake plugin hello","ShortDescriptions":{"ja":"偽プラグイン hello"}}`})
	installFake(t, fake, filepath.Join(home, plugin.DirName), "quiet")
	fakeBehaves(t, behaviour, "quiet", map[string]any{"metadata": `{"SchemaVersion":"0.1.0","ShortDescription":"q","Hidden":true}`})
	installFake(t, fake, filepath.Join(home, plugin.DirName), "broken")
	fakeBehaves(t, behaviour, "broken", map[string]any{"metadataExit": 1})

	// Run through the next to the executable, arguments and exit code as they are.
	var out, errb bytes.Buffer
	args := []string{"--lang", "en", "hello", "a", "b c"}
	code, ran := runPlugin(args, pluginStdio{in: strings.NewReader(""), out: &out, err: &errb})
	if !ran || code != 7 {
		t.Fatalf("runPlugin = %d, %v; stderr %s", code, ran, errb.String())
	}
	var r struct {
		Exe  string   `json:"exe"`
		Args []string `json:"args"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("plugin output %q: %v", out.String(), err)
	}
	if !reflect.DeepEqual(r.Args, args) {
		t.Errorf("args = %q, want %q", r.Args, args)
	}
	got, _ := filepath.EvalSymlinks(r.Exe)
	want, _ := filepath.EvalSymlinks(inExe)
	if got == "" || got != want {
		t.Errorf("ran %s, want %s", r.Exe, inExe)
	}

	// cliPluginsExtraDirs shadows the one next to the executable.
	extra := t.TempDir()
	inExtra := installFake(t, fake, extra, "hello")
	setExtraDirs(t, extra)
	out.Reset()
	if code, ran := runPlugin([]string{"hello"}, pluginStdio{in: strings.NewReader(""), out: &out, err: &errb}); !ran || code != 7 {
		t.Fatalf("runPlugin = %d, %v", code, ran)
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Exe != inExtra {
		t.Errorf("ran %s (%v), want %s", r.Exe, err, inExtra)
	}

	// An invalid plugin is an unknown command.
	if code := execute([]string{"broken"}); code != 2 {
		t.Errorf("broken: exit %d, want 2", code)
	}

	help, err := runCmd(t, "--help")
	if err != nil {
		t.Fatal(err)
	}
	list, mark := commandList(t, help, "en")
	if !containsLine(list, helpLine{"hello*", "Fake plugin hello"}) || mark < 0 {
		t.Errorf("hello is not in the command list, marked:\n%s", help)
	}
	for _, want := range []string{"Invalid Plugins:", "broken", "could not get its metadata"} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q:\n%s", want, help)
		}
	}
	if strings.Contains(help, "quiet") {
		t.Errorf("help lists the Hidden plugin:\n%s", help)
	}

	// The description in the help's language, from the plugin itself.
	help, err = runCmd(t, "--lang", "ja", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := commandList(t, help, "ja"); !containsLine(list, helpLine{"hello*", "偽プラグイン hello"}) {
		t.Errorf("hello is not described in Japanese:\n%s", help)
	}
}
