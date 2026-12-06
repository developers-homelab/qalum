package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/developers-homelab/qalum/internal/cli/plugin"
	"github.com/spf13/cobra"
)

// These tests swap the plugin boundaries (metadata, run, executable) for
// fakes: no process is started. plugins_integration_test.go runs real ones.

type pluginCall struct {
	path string
	args []string
}

// pluginWorld is a config home, an executable directory and the fakes.
type pluginWorld struct {
	home, exeDir string
	answers      map[string]string // path → metadata; absent is valid metadata
	calls        []pluginCall
	exit         int
	asked        int
}

func newPluginWorld(t *testing.T) *pluginWorld {
	t.Helper()
	isolatedHome(t)
	w := &pluginWorld{home: os.Getenv("QALUM_CONFIG_HOME"), answers: map[string]string{}}
	bin := t.TempDir()
	exe := filepath.Join(bin, "qalum.exe")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	w.exeDir = filepath.Join(bin, plugin.DirName)

	oldMeta, oldRun, oldExe := pluginMetadata, pluginRun, pluginExecutable
	t.Cleanup(func() { pluginMetadata, pluginRun, pluginExecutable = oldMeta, oldRun, oldExe })
	pluginExecutable = func() (string, error) { return exe, nil }
	pluginMetadata = func(_ context.Context, path string) ([]byte, error) {
		w.asked++
		if a, ok := w.answers[path]; ok {
			if a == "fail" {
				return nil, errors.New("exit status 1")
			}
			return []byte(a), nil
		}
		return json.Marshal(plugin.Metadata{SchemaVersion: "0.1.0", ShortDescription: "Says " + filepath.Base(path)})
	}
	pluginRun = func(path string, args []string, _ io.Reader, _, _ io.Writer) (int, error) {
		w.calls = append(w.calls, pluginCall{path, append([]string(nil), args...)})
		return w.exit, nil
	}
	t.Cleanup(func() { setResolvedLang("") })
	return w
}

// put writes a plugin file called name into dir.
func (w *pluginWorld) put(t *testing.T, dir, name string) string {
	t.Helper()
	file := plugin.Prefix + name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, file)
	if err := os.WriteFile(p, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func (w *pluginWorld) homeDir() string { return filepath.Join(w.home, plugin.DirName) }

func setExtraDirs(t *testing.T, dirs ...string) {
	t.Helper()
	if err := config.Update(func(s *config.State) error {
		s.CliPluginsExtraDirs = dirs
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func rootHelp(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runCmd(t, append(args, "--help")...)
	if err != nil {
		t.Fatalf("help: %v\n%s", err, out)
	}
	return out
}

func TestAPluginRunsWithTheArgumentsAsGivenAndItsExitCode(t *testing.T) {
	w := newPluginWorld(t)
	path := w.put(t, w.homeDir(), "hello")
	w.exit = 42

	for _, args := range [][]string{
		{"hello", "a", "--flag", "b c", ""},
		{"--lang", "ja", "--no-interactive", "hello", "x"},
		{"hello", "--help"}, // a plugin's help is the plugin's
	} {
		w.calls = nil
		if code := execute(args); code != 42 {
			t.Errorf("%q: exit %d, want the plugin's 42", args, code)
		}
		want := []pluginCall{{path, args}}
		if !reflect.DeepEqual(w.calls, want) {
			t.Errorf("%q: ran %+v, want %+v", args, w.calls, want)
		}
	}
}

func TestTheExtraDirsComeFirstThenTheConfigHomeThenTheExecutablesDirectory(t *testing.T) {
	w := newPluginWorld(t)
	extra := t.TempDir()
	inExtra := w.put(t, extra, "hello")
	inHome := w.put(t, w.homeDir(), "hello")
	inExe := w.put(t, w.exeDir, "hello")

	for _, step := range []struct {
		extra []string
		want  string
	}{
		{[]string{extra}, inExtra},
		{nil, inHome},
	} {
		setExtraDirs(t, step.extra...)
		w.calls = nil
		execute([]string{"hello"})
		if len(w.calls) != 1 || w.calls[0].path != step.want {
			t.Fatalf("extra %v: ran %+v, want %s", step.extra, w.calls, step.want)
		}
	}
	if err := os.Remove(inHome); err != nil {
		t.Fatal(err)
	}
	w.calls = nil
	execute([]string{"hello"})
	if len(w.calls) != 1 || w.calls[0].path != inExe {
		t.Fatalf("ran %+v, want the one next to the executable, %s", w.calls, inExe)
	}
}

func TestABuiltinCommandWinsOverAPluginOfTheSameName(t *testing.T) {
	w := newPluginWorld(t)
	for _, n := range []string{"version", "help", "completion", "config"} {
		w.put(t, w.homeDir(), n)
	}
	for _, args := range [][]string{{"version"}, {"help"}, {"completion", "bash"}, {"config", "--help"}} {
		if code := execute(args); code != 0 {
			t.Errorf("%q: exit %d", args, code)
		}
	}
	if len(w.calls) != 0 || w.asked != 0 {
		t.Fatalf("a plugin was run (%+v) or asked for metadata (%d times) for a built-in command", w.calls, w.asked)
	}
}

func TestAMissingOrInvalidPluginIsAnUnknownCommand(t *testing.T) {
	w := newPluginWorld(t)
	w.answers[w.put(t, w.homeDir(), "badmeta")] = `{"SchemaVersion":"3.0.0"}`
	w.answers[w.put(t, w.homeDir(), "noanswer")] = "fail"
	w.put(t, w.homeDir(), "Upper")
	// The shadowed copy is valid, and still not used in place of the first.
	extra := t.TempDir()
	w.answers[w.put(t, extra, "shadow")] = "not json"
	w.put(t, w.homeDir(), "shadow")
	setExtraDirs(t, extra)

	for _, name := range []string{"nosuch", "badmeta", "noanswer", "Upper", "shadow"} {
		if code := execute([]string{name}); code != 2 {
			t.Errorf("%s: exit %d, want 2 (CD-036 usage error)", name, code)
		}
	}
	if len(w.calls) != 0 {
		t.Fatalf("ran %+v", w.calls)
	}
}

func TestAConfigThatCannotBeReadRunsNoPlugin(t *testing.T) {
	w := newPluginWorld(t)
	w.put(t, w.homeDir(), "hello")
	seedConfig(t, w.home, "{not json")
	if code := execute([]string{"hello"}); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if len(w.calls) != 0 {
		t.Fatalf("ran %+v without knowing cliPluginsExtraDirs", w.calls)
	}
}

func TestRootHelpListsThePluginsAndWhyOthersAreInvalid(t *testing.T) {
	w := newPluginWorld(t)
	w.answers[w.put(t, w.homeDir(), "hello")] = `{"SchemaVersion":"0.1.0","ShortDescription":"Say hello"}`
	w.answers[w.put(t, w.homeDir(), "secret")] = `{"SchemaVersion":"0.1.0","ShortDescription":"Not listed","Hidden":true}`
	w.answers[w.put(t, w.exeDir, "future")] = `{"SchemaVersion":"2.0.0"}`
	w.put(t, w.homeDir(), "connect")
	setExtraDirs(t, "relative/plugins")

	w.answers[w.put(t, w.homeDir(), "aaa")] = `{"SchemaVersion":"0.1.0","ShortDescription":"First of all"}`
	w.answers[w.put(t, w.homeDir(), "zzz")] = `{"SchemaVersion":"0.1.0"}`

	out := rootHelp(t)
	if strings.Contains(strings.ReplaceAll(out, "Invalid Plugins:", ""), "Plugins:") {
		t.Fatalf("the plugins have a section of their own:\n%s", out)
	}
	list, mark := commandList(t, out, "en")
	invalid := strings.Index(out, "Invalid Plugins:")
	flags := strings.Index(out, "Flags:")
	if mark < 0 || invalid < mark || flags < invalid {
		t.Fatalf("want the command list, the * line, Invalid Plugins, then the flags:\n%s", out)
	}
	// The plugins are in the list, marked, in name order with the commands.
	var names []string
	for _, r := range list {
		names = append(names, r.name)
	}
	if !sort.StringsAreSorted(names) {
		t.Errorf("the list is not in name order: %q", names)
	}
	for _, want := range []helpLine{{"aaa*", "First of all"}, {"hello*", "Say hello"}, {"zzz*", ""}, {"version ", "Show the version"}} {
		if !containsLine(list, want) {
			t.Errorf("the list lacks %+v:\n%s", want, out)
		}
	}
	for _, r := range list {
		if strings.HasSuffix(r.name, "*") != (r.name == "aaa*" || r.name == "hello*" || r.name == "zzz*") {
			t.Errorf("%q is marked wrongly", r.name)
		}
	}
	if strings.Contains(out, "secret") || strings.Contains(out, "Not listed") {
		t.Errorf("a Hidden plugin is listed:\n%s", out)
	}
	bad := out[invalid:flags]
	for _, want := range []string{
		"future", `SchemaVersion "2.0.0" is not supported`,
		"connect", "a built-in command has this name",
		"relative/plugins", "not an absolute path",
	} {
		if !strings.Contains(bad, want) {
			t.Errorf("invalid section lacks %q:\n%s", want, bad)
		}
	}
	if len(w.calls) != 0 {
		t.Fatalf("help ran a plugin: %+v", w.calls)
	}

	// Only the root lists plugins.
	sub := rootHelp(t, "config")
	if strings.Contains(sub, "*") || strings.Contains(sub, "hello") || strings.Contains(sub, "Plugins:") {
		t.Errorf("config --help lists plugins:\n%s", sub)
	}
}

func TestRootHelpShowsThePluginsInEveryLanguage(t *testing.T) {
	w := newPluginWorld(t)
	w.answers[w.put(t, w.homeDir(), "hello")] = `{"SchemaVersion":"0.1.0","ShortDescription":"Say hello",
		"ShortDescriptions":{"zh-TW":"打招呼","ja":"あいさつする"}}`
	w.answers[w.put(t, w.homeDir(), "plain")] = `{"SchemaVersion":"0.1.0","ShortDescription":"English only"}`
	w.put(t, w.homeDir(), "Bad")
	for lang, want := range map[string]struct {
		hello, title, reason string
	}{
		"en":    {"Say hello", "Invalid Plugins:", "the name must be a lower-case letter"},
		"zh-TW": {"打招呼", "無效的 plugin:", "名稱必須以小寫英文字母開頭"},
		"ja":    {"あいさつする", "無効なプラグイン:", "名前は英小文字で始まり"},
	} {
		out := rootHelp(t, "--lang", lang)
		list, mark := commandList(t, out, lang)
		if mark < 0 {
			t.Errorf("%s: no line says what * means:\n%s", lang, out)
		}
		if !containsLine(list, helpLine{"hello*", want.hello}) {
			t.Errorf("%s: hello is not listed as %q:\n%s", lang, want.hello, out)
		}
		if !containsLine(list, helpLine{"plain*", "English only"}) {
			t.Errorf("%s: without ShortDescriptions, ShortDescription is not used:\n%s", lang, out)
		}
		invalid := strings.Index(out, "\n"+want.title+"\n")
		if invalid < mark || !strings.Contains(out[invalid:], want.reason) {
			t.Errorf("%s: no invalid section %q with %q after the list:\n%s", lang, want.title, want.reason, out)
		}
	}
}

// oldCommandList is the command list as cobra's template wrote it before
// plugins joined it.
func oldCommandList(cmd *cobra.Command) string {
	var b strings.Builder
	for _, c := range cmd.Commands() {
		if c.IsAvailableCommand() || c.Name() == "help" {
			fmt.Fprintf(&b, "\n  %-*s %s", c.NamePadding(), c.Name(), c.Short)
		}
	}
	return b.String()
}

func TestRootHelpWithoutPluginsIsAsBefore(t *testing.T) {
	w := newPluginWorld(t)
	for _, lang := range []string{"en", "zh-TW", "ja"} {
		root := New()
		root.InitDefaultHelpCmd() // cobra adds help when it executes
		localizeTree(root, lang)
		header := i18n.Localize(lang, "help.tpl.availableCommands")
		mark := i18n.Localize(lang, "help.tpl.pluginMark")
		for _, path := range [][]string{nil, {"config"}, {"config", "server"}} {
			cmd := root
			for _, name := range path {
				cmd, _, _ = cmd.Find([]string{name})
			}
			want := header + oldCommandList(cmd) + "\n\n"
			out := rootHelp(t, append([]string{"--lang", lang}, path...)...)
			if !strings.Contains(out, want) {
				t.Errorf("%s %q: the command list changed; want\n%s\ngot\n%s", lang, path, want, out)
			}
			if strings.Contains(out, mark) || strings.Contains(out, "*") {
				t.Errorf("%s %q: a plugin mark with no plugin:\n%s", lang, path, out)
			}
		}
	}

	// A Hidden plugin is not shown, so the help is still as before.
	before := rootHelp(t)
	w.answers[w.put(t, w.homeDir(), "secret")] = `{"SchemaVersion":"0.1.0","Hidden":true}`
	if after := rootHelp(t); after != before {
		t.Errorf("a Hidden plugin changed the help:\nbefore\n%s\nafter\n%s", before, after)
	}
}

func TestOnlyANameAfterTheGlobalFlagsCanBeAPlugin(t *testing.T) {
	for _, tc := range []struct {
		args []string
		name string
		ok   bool
	}{
		{[]string{"hello"}, "hello", true},
		{[]string{"--lang=ja", "hello", "x"}, "hello", true},
		{[]string{"--interactive=false", "hello"}, "hello", true},
		{[]string{}, "", false},
		{[]string{"--help", "hello"}, "", false},
		{[]string{"-h"}, "", false},
		{[]string{"--", "hello"}, "", false},
		{[]string{"__complete", "c"}, "", false},
		{[]string{"Hello"}, "", false},
		{[]string{"--json", "hello"}, "", false}, // not a global flag
	} {
		name, ok := pluginName(tc.args)
		if name != tc.name || ok != tc.ok {
			t.Errorf("pluginName(%q) = %q, %v; want %q, %v", tc.args, name, ok, tc.name, tc.ok)
		}
	}
}

func TestPluginRowsLineUpWithTheCommands(t *testing.T) {
	w := newPluginWorld(t)
	w.put(t, w.homeDir(), "hi")
	short := commandColumns(t, rootHelp(t))

	// A name longer than every command's widens the whole list, as the
	// command list does for its own longest name; the invalid section follows.
	w.put(t, w.homeDir(), "averyveryverylongpluginname")
	w.put(t, w.homeDir(), "Bad")
	out := rootHelp(t)
	long := commandColumns(t, out)
	if long <= short {
		t.Errorf("a long plugin name did not widen the list: column %d, was %d\n%s", long, short, out)
	}
	if !strings.Contains(out, "\n  "+fmt.Sprintf("%-*s", long-3, "Bad")+" ") {
		t.Errorf("the invalid section does not line up at column %d:\n%s", long, out)
	}
}

// helpLine is a command list row: the name with its mark (a space, or * for
// a plugin) and the description.
type helpLine struct{ name, short string }

func containsLine(list []helpLine, want helpLine) bool {
	for _, l := range list {
		if l == want {
			return true
		}
	}
	return false
}

// commandList parses the command list of a help in lang, and returns where
// the line saying what * means starts (-1 when there is none).
func commandList(t *testing.T, out, lang string) ([]helpLine, int) {
	t.Helper()
	header := i18n.Localize(lang, "help.tpl.availableCommands") + "\n"
	start := strings.Index(out, header)
	if start < 0 {
		t.Fatalf("no %q in:\n%s", header, out)
	}
	var list []helpLine
	for _, line := range strings.Split(out[start+len(header):], "\n") {
		if !strings.HasPrefix(line, "  ") {
			break
		}
		name, short, _ := strings.Cut(line[2:], " ")
		if !strings.HasSuffix(name, "*") {
			name += " "
		}
		list = append(list, helpLine{name, strings.TrimSpace(short)})
	}
	return list, strings.Index(out, "\n"+i18n.Localize(lang, "help.tpl.pluginMark")+"\n")
}

// commandColumns is the column every description in the command list starts
// at; it fails the test when they differ.
func commandColumns(t *testing.T, out string) int {
	t.Helper()
	header := i18n.Localize("en", "help.tpl.availableCommands") + "\n"
	start := strings.Index(out, header)
	col := 0
	for _, line := range strings.Split(out[start+len(header):], "\n") {
		if !strings.HasPrefix(line, "  ") {
			break
		}
		name, _, _ := strings.Cut(line[2:], " ")
		rest := line[2+len(name):]
		if strings.TrimSpace(rest) == "" {
			continue
		}
		c := 2 + len(name) + len(rest) - len(strings.TrimLeft(rest, " "))
		if col != 0 && c != col {
			t.Fatalf("descriptions start at %d and at %d:\n%s", col, c, out)
		}
		col = c
	}
	if col == 0 {
		t.Fatalf("no command list:\n%s", out)
	}
	return col
}
