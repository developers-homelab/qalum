package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestParseArgsReadsEachCommandAsTheCLIPassesIt(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want invocation
	}{
		{"up with everything", []string{"compose", "up", "-d", "--profile", "debug", "--profile=ops", "--server", "work", "web", "api"},
			invocation{command: cmdUp, detach: true, profiles: []string{"debug", "ops"}, server: "work", connections: []string{"web", "api"}}},
		{"global flags before the plugin name, -f before the command", []string{"--lang", "ja", "compose", "-f", "s.yaml", "logs", "-f", "web"},
			invocation{lang: "ja", command: cmdLogs, file: "s.yaml", follow: true, connections: []string{"web"}}},
		{"logs takes the file as --file", []string{"compose", "logs", "--file", "x.yaml"},
			invocation{command: cmdLogs, file: "x.yaml"}},
		{"-f after the command is the file outside logs", []string{"compose", "up", "-f", "x.yaml"},
			invocation{command: cmdUp, file: "x.yaml"}},
		{"down", []string{"compose", "down", "--remove-orphans"},
			invocation{command: cmdDown, removeOrphans: true}},
		{"--no-interactive before the name", []string{"--no-interactive", "compose", "ps"},
			invocation{command: cmdPs, interactive: "false"}},
		{"--interactive=false after the command", []string{"compose", "up", "--interactive=false"},
			invocation{command: cmdUp, interactive: "false"}},
		{"--interactive", []string{"--interactive", "compose", "config"},
			invocation{command: cmdConfig, interactive: "true"}},
		{"--lang= after the command", []string{"compose", "ps", "--lang=zh-TW"},
			invocation{command: cmdPs, lang: "zh-TW"}},
		{"started directly, without the name", []string{"up", "-d"},
			invocation{command: cmdUp, detach: true}},
		{"metadata", []string{metadataCommand}, invocation{metadata: true}},
		{"the name alone asks for the usage", []string{"compose"}, invocation{help: true}},
		{"--help", []string{"compose", "--help"}, invocation{help: true}},
		{"a command's --help", []string{"compose", "up", "-h"}, invocation{command: cmdUp, help: true}},
		{"help <command>", []string{"compose", "help", "logs"}, invocation{command: cmdLogs, help: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseArgs(c.args)
			if err != nil {
				t.Fatalf("parseArgs(%q): %v", c.args, err)
			}
			if !reflect.DeepEqual(*got, c.want) {
				t.Fatalf("parseArgs(%q)\n got  %+v\n want %+v", c.args, *got, c.want)
			}
		})
	}
}

func TestParseArgsRefusesWhatCannotRun(t *testing.T) {
	cases := []struct {
		args []string
		id   string
	}{
		{[]string{"compose", "bogus"}, "usage.unknownCommand"},
		{[]string{"compose", "ps", "web"}, "usage.noArguments"},
		{[]string{"compose", "down", "web"}, "usage.noArguments"},
		{[]string{"compose", "up", "--bogus"}, "usage.flag"},
		{[]string{"compose", "up", "--server="}, "usage.emptyValue"},
		{[]string{"compose", "-f", "", "up"}, "usage.emptyValue"},
		{[]string{"compose", "up", "--profile", " "}, "usage.emptyValue"},
		{[]string{"compose", "up", ""}, "usage.emptyConnection"},
		{[]string{"compose", "logs", "--remove-orphans"}, "usage.flag"},
	}
	for _, c := range cases {
		_, err := parseArgs(c.args)
		u, ok := errorsAsUsage(err)
		if !ok || u.msgID != c.id {
			t.Errorf("parseArgs(%q) = %v, want usage error %s", c.args, err, c.id)
		}
	}
}

func TestUsageErrorsExitTwoBeforeReachingTheDaemon(t *testing.T) {
	h := newHarness(t)
	h.env.connect = func() (*client, string, error) {
		t.Fatal("a usage error must not reach the daemon")
		return nil, "", nil
	}
	if code := h.exec("compose", "bogus"); code != exitUsage {
		t.Fatalf("exit %d, want %d", code, exitUsage)
	}
	if !strings.Contains(h.stderr.String(), `unknown command "bogus"`) || !strings.Contains(h.stderr.String(), "qalum compose --help") {
		t.Fatalf("stderr: %q", h.stderr.String())
	}
}

func TestHelpIsPrintedInTheLanguageAskedWithoutTheDaemon(t *testing.T) {
	h := newHarness(t)
	h.env.connect = func() (*client, string, error) {
		t.Fatal("help must not reach the daemon")
		return nil, "", nil
	}
	if code := h.exec("--lang", "zh-TW", "compose", "up", "--help"); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stdout.String(), "qalum compose up [選項]") {
		t.Fatalf("stdout: %q", h.stdout.String())
	}
}

func TestMetadataIsWhatTheCLIAccepts(t *testing.T) {
	h := newHarness(t)
	h.env.connect = func() (*client, string, error) {
		t.Fatal("metadata must not reach the daemon")
		return nil, "", nil
	}
	if code := h.exec(metadataCommand); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	out := h.stdout.String()
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("metadata must be one JSON document on one line: %q", out)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("metadata is not JSON: %v", err)
	}
	if m["SchemaVersion"] != "0.1.0" {
		t.Errorf("SchemaVersion = %v", m["SchemaVersion"])
	}
	if v, _ := m["Version"].(string); v == "" || strings.HasPrefix(v, "v") {
		t.Errorf("Version = %q, want the version without its v", v)
	}
	if m["ShortDescription"] == "" {
		t.Error("no ShortDescription")
	}
	descs, ok := m["ShortDescriptions"].(map[string]any)
	if !ok {
		t.Fatalf("ShortDescriptions = %v", m["ShortDescriptions"])
	}
	seen := map[string]bool{}
	for _, tag := range []string{"en", "zh-TW", "ja"} {
		s, _ := descs[tag].(string)
		if s == "" || seen[s] {
			t.Errorf("ShortDescriptions[%s] = %q: each language needs its own", tag, s)
		}
		seen[s] = true
	}
	if descs["en"] != m["ShortDescription"] {
		t.Errorf("ShortDescription %q is not the English one %q", m["ShortDescription"], descs["en"])
	}
}

func TestResolveLangFollowsCD060WithTheDaemonsSetting(t *testing.T) {
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	cases := []struct {
		flag  string
		vars  map[string]string
		saved string
		want  string
	}{
		{"ja", map[string]string{"QALUM_LANG": "zh-TW"}, "en", "ja"},
		{"", map[string]string{"QALUM_LANG": "zh-TW"}, "ja", "zh-TW"},
		{"", map[string]string{"LANG": "en_US.UTF-8"}, "ja", "ja"},
		{"", map[string]string{"LANG": "zh_TW.UTF-8"}, "", "zh-TW"},
		{"", map[string]string{"LC_ALL": "ja_JP.UTF-8", "LANG": "en_US"}, "", "ja-JP"},
		{"", map[string]string{"LANG": "C"}, "", "en"},
		{"", map[string]string{}, "", "en"},
	}
	for _, c := range cases {
		if got := resolveLang(c.flag, env(c.vars), c.saved); got != c.want {
			t.Errorf("resolveLang(%q, %v, %q) = %q, want %q", c.flag, c.vars, c.saved, got, c.want)
		}
	}
}

func TestResolveInteractiveFollowsCD030WithTheDaemonsSetting(t *testing.T) {
	none := func(string) string { return "" }
	noInteractive := func(k string) string {
		if k == "QALUM_NO_INTERACTIVE" {
			return "1"
		}
		return ""
	}
	cases := []struct {
		flag  string
		env   func(string) string
		saved string
		tty   bool
		want  bool
	}{
		{"false", none, "", true, false},
		{"true", noInteractive, "false", false, true},
		{"", noInteractive, "", true, false},
		{"", none, "false", true, false},
		{"", none, "true", false, false},
		{"", none, "", false, false},
		{"", none, "", true, true},
	}
	for i, c := range cases {
		if got := resolveInteractive(c.flag, c.env, c.saved, c.tty); got != c.want {
			t.Errorf("case %d: resolveInteractive(%q, …, %q, %v) = %v, want %v", i, c.flag, c.saved, c.tty, got, c.want)
		}
	}
}

func TestStackTargetIsTheAbsoluteFileOrTheWorkingDirectory(t *testing.T) {
	wd := func() (string, error) { return testDir("shop", "web"), nil }
	cases := []struct {
		file string
		want stackRequest
	}{
		{"", stackRequest{Dir: testDir("shop", "web")}},
		{"other.yaml", stackRequest{File: testDir("shop", "web", "other.yaml")}},
		{"../qalum-compose.yaml", stackRequest{File: testDir("shop", "qalum-compose.yaml")}},
		{testDir("elsewhere", "s.yaml"), stackRequest{File: testDir("elsewhere", "s.yaml")}},
	}
	for _, c := range cases {
		got, err := stackTarget(c.file, wd)
		if err != nil || got != c.want {
			t.Errorf("stackTarget(%q) = %+v, %v; want %+v", c.file, got, err, c.want)
		}
	}
}
