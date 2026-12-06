//go:build integration

package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// These tests run a real plugin: testdata/fakeplugin, built with go build and
// copied under a plugin's file name. It starts no process of its own, so
// nothing here re-executes the test binary.

const fakeImport = "github.com/developers-homelab/qalum/internal/cli/plugin/testdata/fakeplugin"

// buildFake builds the fake plugin and returns its path.
func buildFake(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "fakeplugin"+exeSuffix())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", out, fakeImport)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the fake plugin: %v\n%s", err, b)
	}
	return out
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// install copies the fake plugin into dir as qalum-<name>.
func install(t *testing.T, fake, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, fileFor(name))
	if err := os.WriteFile(p, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// behave tells the fake plugin called name what to do.
func behave(t *testing.T, name string, b map[string]any) {
	t.Helper()
	dir := os.Getenv("QALUM_FAKE_PLUGIN_DIR")
	if dir == "" {
		dir = t.TempDir()
		t.Setenv("QALUM_FAKE_PLUGIN_DIR", dir)
	}
	data, _ := json.Marshal(b)
	if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

type report struct {
	Name  string   `json:"name"`
	Exe   string   `json:"exe"`
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
	Env   []string `json:"env"`
}

func TestThePluginIsAskedForItsMetadataDirectly(t *testing.T) {
	fake := buildFake(t)
	dir := t.TempDir()
	install(t, fake, dir, "hello")
	behave(t, "hidden", map[string]any{"metadata": `{"SchemaVersion":"0.1.0","ShortDescription":"Not shown","Hidden":true}`})
	install(t, fake, dir, "hidden")

	plugins, problems := Discover(context.Background(), []string{dir}, nil, ExecMetadata)
	if len(problems) != 0 || len(plugins) != 2 {
		t.Fatalf("plugins = %+v, problems = %+v", plugins, problems)
	}
	if p := plugins[0]; p.Name != "hello" || p.Err != nil || p.Metadata.ShortDescription != "Fake plugin hello" || p.Metadata.Version != "1.0.0" {
		t.Fatalf("hello = %+v", p)
	}
	if p := plugins[1]; p.Name != "hidden" || p.Err != nil || !p.Metadata.Hidden {
		t.Fatalf("hidden = %+v", p)
	}
}

func TestAPluginThatDoesNotAnswerInTimeIsInvalid(t *testing.T) {
	fake := buildFake(t)
	dir := t.TempDir()
	behave(t, "slow", map[string]any{"metadataDelayMS": 20000})
	install(t, fake, dir, "slow")
	behave(t, "broken", map[string]any{"metadataExit": 3})
	install(t, fake, dir, "broken")
	old := metadataTimeout
	metadataTimeout = 500 * time.Millisecond
	t.Cleanup(func() { metadataTimeout = old })

	start := time.Now()
	plugins, _ := Discover(context.Background(), []string{dir}, nil, ExecMetadata)
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("took %s; the metadata timeout did not hold", took)
	}
	for _, p := range plugins {
		if p.Err == nil || p.Err.Reason != MetadataFailed {
			t.Errorf("%s: err = %+v, want MetadataFailed", p.Name, p.Err)
		}
	}
	if len(plugins) != 2 || !strings.Contains(plugins[1].Err.Detail, "no answer within") {
		t.Fatalf("plugins = %+v; want slow timed out", plugins)
	}
}

func TestRunPassesArgumentsStreamsAndEnvironmentAsTheyAre(t *testing.T) {
	fake := buildFake(t)
	path := install(t, fake, t.TempDir(), "hello")
	behave(t, "hello", map[string]any{"readStdin": true})

	args := []string{"--lang", "ja", "hello", "a b", "--flag=x", "", "ü", "--help"}
	var out, errb bytes.Buffer
	code, err := Run(path, args, strings.NewReader("from stdin"), &out, &errb)
	if err != nil || code != 0 {
		t.Fatalf("Run = %d, %v; stderr %s", code, err, errb.String())
	}
	var r report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("plugin output %q: %v", out.String(), err)
	}
	if !reflect.DeepEqual(r.Args, args) {
		t.Errorf("args = %q, want %q", r.Args, args)
	}
	if r.Stdin != "from stdin" {
		t.Errorf("stdin = %q", r.Stdin)
	}
	// The environment is qalum's, with nothing added: there is no variable
	// telling a plugin how to run qalum back (D1).
	want := append([]string(nil), os.Environ()...)
	got := append([]string(nil), r.Env...)
	sort.Strings(want)
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("environment differs\n got %q\nwant %q", got, want)
	}
}

func TestRunReturnsThePluginsExitCode(t *testing.T) {
	fake := buildFake(t)
	path := install(t, fake, t.TempDir(), "hello")
	for _, want := range []int{0, 1, 2, 3, 42, 255} {
		behave(t, "hello", map[string]any{"exit": want})
		code, err := Run(path, []string{"hello"}, nil, &bytes.Buffer{}, &bytes.Buffer{})
		if err != nil || code != want {
			t.Errorf("exit %d: Run = %d, %v", want, code, err)
		}
	}
}

func TestAPluginEndedByASignalIs128PlusTheSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no signals; its exit code is passed on as it is")
	}
	fake := buildFake(t)
	path := install(t, fake, t.TempDir(), "hello")
	behave(t, "hello", map[string]any{"kill": true})
	code, err := Run(path, []string{"hello"}, nil, &bytes.Buffer{}, &bytes.Buffer{})
	if err != nil || code != 128+9 {
		t.Fatalf("Run = %d, %v; want 137 (SIGKILL)", code, err)
	}
}

func TestAPluginThatCannotStartIsAnError(t *testing.T) {
	if _, err := Run(filepath.Join(t.TempDir(), fileFor("gone")), []string{"gone"}, nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("Run of a missing file succeeded")
	}
}
