package autostart

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func entry() Entry {
	return Entry{Scope: "1b49f8aa", Exe: `C:\Tools & Co\qalum.exe`, ConfigHome: `C:\Users\me\.qalum`,
		User: "S-1-5-21-1-2-3-1001", Home: `C:\Users\me`}
}

func decodeUTF16(t *testing.T, b []byte) string {
	t.Helper()
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xFE {
		t.Fatalf("not UTF-16LE with a BOM: % x", b[:4])
	}
	u := make([]uint16, 0, len(b)/2)
	for i := 2; i+1 < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(u))
}

func TestTheWindowsTaskRunsAtBootAsTheUserWithoutAPassword(t *testing.T) {
	e := entry()
	xml := decodeUTF16(t, e.TaskXML())
	for _, want := range []string{
		`<BootTrigger><Enabled>true</Enabled></BootTrigger>`,
		`<UserId>S-1-5-21-1-2-3-1001</UserId>`,
		`<LogonType>S4U</LogonType>`, // whether or not anybody is logged on, no stored password
		`<RunLevel>LeastPrivilege</RunLevel>`,
		`<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`,
		`<Command>C:\Tools &amp; Co\qalum.exe</Command>`,
		`<Arguments>__daemon --config-home &quot;C:\Users\me\.qalum&quot; --no-idle-shutdown</Arguments>`,
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("task XML lacks %s\n%s", want, xml)
		}
	}
	p, err := EnablePlan(e, "windows", `C:\tmp`)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Run) != 1 || strings.Join(p.Run[0], " ") !=
		`schtasks /Create /TN \qalum\daemon-1b49f8aa /XML C:\tmp\qalum-daemon-1b49f8aa.xml /F` {
		t.Fatalf("run = %q", p.Run)
	}
	d, _ := DisablePlan(e, "windows")
	if strings.Join(d.Run[0], " ") != `schtasks /Delete /TN \qalum\daemon-1b49f8aa /F` {
		t.Fatalf("disable = %q", d.Run)
	}
}

func TestTheSystemdUnitIsAUserUnitThatLingers(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	e := Entry{Scope: "1b49f8aa", Exe: "/usr/local/bin/qalum", ConfigHome: "/home/me/.qalum", User: "me", Home: "/home/me"}
	if got, want := e.UnitPath(), filepath.Join("/home/me", ".config", "systemd", "user", "qalum-daemon-1b49f8aa.service"); got != want {
		t.Fatalf("unit path = %q, want %q", got, want)
	}
	unit := string(e.Unit())
	for _, want := range []string{
		`ExecStart="/usr/local/bin/qalum" __daemon --config-home "/home/me/.qalum" --no-idle-shutdown`,
		"Restart=on-failure", "WantedBy=default.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q\n%s", want, unit)
		}
	}
	p, _ := EnablePlan(e, "linux", "/tmp")
	var cmds []string
	for _, c := range p.Run {
		cmds = append(cmds, strings.Join(c, " "))
	}
	if strings.Join(cmds, "; ") != "systemctl --user daemon-reload; systemctl --user enable qalum-daemon-1b49f8aa.service; loginctl enable-linger me" {
		t.Fatalf("enable runs %q", cmds)
	}
	d, _ := DisablePlan(e, "linux")
	if len(d.Remove) != 1 || d.Remove[0] != e.UnitPath() {
		t.Fatalf("disable removes %q", d.Remove)
	}
	for _, c := range d.Run {
		if strings.Contains(strings.Join(c, " "), "linger") {
			t.Fatalf("disable turns lingering off, which other user services may need: %q", c)
		}
	}
}

func TestTheLaunchDaemonRunsAsTheUserWithNothingFromTheEnvironment(t *testing.T) {
	e := Entry{Scope: "1b49f8aa", Exe: "/usr/local/bin/qalum", ConfigHome: "/Users/me/.qalum", User: "me"}
	plist := string(e.Plist())
	for _, want := range []string{
		"<key>UserName</key><string>me</string>",
		"<string>__daemon</string><string>--config-home</string><string>/Users/me/.qalum</string><string>--no-idle-shutdown</string>",
		"<key>RunAtLoad</key><true/>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %q", want)
		}
	}
	// The socket is in the config home now (D8): nothing has to tell the
	// boot daemon where to put it.
	if strings.Contains(plist, "EnvironmentVariables") || strings.Contains(plist, "QALUM_RUNTIME_DIR") {
		t.Errorf("plist still sets an environment:\n%s", plist)
	}
	p, _ := EnablePlan(e, "darwin", "/tmp")
	if len(p.Run) != 0 || len(p.Manual) != 2 || !strings.HasPrefix(p.Manual[0], "sudo cp ") ||
		!strings.Contains(p.Manual[1], "launchctl bootstrap system /Library/LaunchDaemons/net.qalum.daemon.1b49f8aa.plist") {
		t.Fatalf("enable = %+v; installing a LaunchDaemon is root's, and left to the user", p)
	}
}

func TestApplyWritesThenRunsAndStopsAtTheFirstFailure(t *testing.T) {
	dir := t.TempDir()
	var ran []string
	run := func(name string, args ...string) ([]byte, error) {
		ran = append(ran, name)
		if name == "second" {
			return []byte("Access is denied."), errors.New("exit status 1")
		}
		return nil, nil
	}
	p := Plan{
		Write: []File{{Path: filepath.Join(dir, "a", "unit"), Content: []byte("x"), Mode: 0o600}},
		Run:   [][]string{{"first"}, {"second"}, {"third"}},
	}
	err := Apply(p, run)
	if err == nil || !strings.Contains(err.Error(), "Access is denied.") {
		t.Fatalf("err = %v, want the failing command's output", err)
	}
	if strings.Join(ran, ",") != "first,second" {
		t.Fatalf("ran %v, want to stop at the failure", ran)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "a", "unit")); err != nil || string(b) != "x" {
		t.Fatalf("file = %q, %v", b, err)
	}
}

func TestAnUnknownPlatformIsRefused(t *testing.T) {
	if _, err := EnablePlan(entry(), "plan9", "/tmp"); err == nil {
		t.Fatal("plan9 got a boot entry")
	}
}
