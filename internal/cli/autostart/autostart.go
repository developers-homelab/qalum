// Package autostart installs and removes the boot entry that starts a config
// home's daemon when the machine starts, before anybody logs in (CD-122, plan
// §3.10): a systemd user unit with lingering on Linux, a scheduled task with a
// boot trigger on Windows, a LaunchDaemon on macOS.
//
// The daemon runs as the user, never as SYSTEM or root: the IPC admits only
// its owner (CD-012) and the keys are in the user's config home. The entry runs
// `qalum __daemon --config-home <home> --no-idle-shutdown` in the foreground,
// naming the config home outright (at boot no shell has set
// QALUM_CONFIG_HOME) and keeping the daemon up when idle (D5).
//
// What an entry does is a Plan -- files to write or remove and commands to run
// -- built without touching the machine, so `--dry-run` can show it and tests
// can check it; Apply carries it out.
package autostart

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// Entry is the boot entry of one config home's daemon.
type Entry struct {
	// Scope is the config home's daemon scope (daemon.SocketScope): it names
	// the entry, so two config homes have two.
	Scope string
	// Exe is the qalum binary the entry runs.
	Exe string
	// ConfigHome is the config home, absolute.
	ConfigHome string
	// User is the account the daemon runs as: on Windows its SID, elsewhere
	// its name.
	User string
	// Home is that account's home directory (for the systemd user unit).
	Home string
}

// NoIdleShutdownFlag keeps a daemon started at boot running when it is idle
// (CD-013): it was started for the machine, not for a command, and the clients
// that come later -- the desktop app among them -- expect it there. It is
// named in the entry rather than inferred from --config-home, which a person
// may pass to a daemon they start by hand.
const NoIdleShutdownFlag = "--no-idle-shutdown"

// Args is what the entry runs after Exe.
func (e Entry) Args() []string {
	return []string{"__daemon", "--config-home", e.ConfigHome, NoIdleShutdownFlag}
}

// File is a file a Plan writes.
type File struct {
	Path    string
	Content []byte
	Mode    os.FileMode
}

// Plan is what enabling or disabling does, in order.
type Plan struct {
	Write  []File
	Remove []string
	Run    [][]string
	// Manual is what qalum cannot do itself and the user has to: a step
	// that needs root on macOS.
	Manual []string
	// Notes say what to expect, as catalogue keys for the caller to word.
	Notes []string
}

// Runner runs one command and returns what it printed.
type Runner func(name string, args ...string) ([]byte, error)

// ExecRunner runs commands for real.
func ExecRunner(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// Apply carries out p: files first, then commands, stopping at the first that
// fails.
func Apply(p Plan, run Runner) error {
	for _, f := range p.Write {
		if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(f.Path, f.Content, f.Mode); err != nil {
			return err
		}
	}
	for _, path := range p.Remove {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for _, c := range p.Run {
		if out, err := run(c[0], c[1:]...); err != nil {
			return fmt.Errorf("%s: %w: %s", strings.Join(c, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// --- Windows -----------------------------------------------------------------

// TaskName is the scheduled task, in a folder of its own.
func (e Entry) TaskName() string { return `\qalum\daemon-` + e.Scope }

// TaskXML is the task: a boot trigger, run as the user whether or not anybody
// is logged on, without a stored password (S4U), with least privilege, never
// stopped for running long. UTF-16 with a BOM is what schtasks reads.
func (e Entry) TaskXML() []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-16"?>` + "\r\n")
	b.WriteString(`<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">` + "\r\n")
	fmt.Fprintf(&b, "  <RegistrationInfo><Description>qalum daemon for %s (qalum daemon autostart)</Description></RegistrationInfo>\r\n",
		xmlEscape(e.ConfigHome))
	b.WriteString("  <Triggers><BootTrigger><Enabled>true</Enabled></BootTrigger></Triggers>\r\n")
	fmt.Fprintf(&b, "  <Principals><Principal id=\"Author\"><UserId>%s</UserId><LogonType>S4U</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>\r\n",
		xmlEscape(e.User))
	b.WriteString("  <Settings>\r\n" +
		"    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>\r\n" +
		"    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>\r\n" +
		"    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>\r\n" +
		"    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>\r\n" +
		"    <StartWhenAvailable>true</StartWhenAvailable>\r\n" +
		"    <RestartOnFailure><Interval>PT1M</Interval><Count>3</Count></RestartOnFailure>\r\n" +
		"    <Enabled>true</Enabled>\r\n" +
		"  </Settings>\r\n")
	fmt.Fprintf(&b, "  <Actions Context=\"Author\"><Exec><Command>%s</Command><Arguments>__daemon --config-home &quot;%s&quot; %s</Arguments></Exec></Actions>\r\n",
		xmlEscape(e.Exe), xmlEscape(e.ConfigHome), NoIdleShutdownFlag)
	b.WriteString("</Task>\r\n")
	return utf16LE(b.String())
}

func utf16LE(s string) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xFE})
	for _, u := range utf16.Encode([]rune(s)) {
		_ = binary.Write(&buf, binary.LittleEndian, u)
	}
	return buf.Bytes()
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

func windowsEnable(e Entry, tmp string) Plan {
	// A plan is for its target platform, so the path is joined the Windows way
	// whatever the host is: filepath.Join on another host made C:\tmp/….
	xml := strings.TrimRight(tmp, `\/`) + `\qalum-daemon-` + e.Scope + ".xml"
	return Plan{
		Write: []File{{Path: xml, Content: e.TaskXML(), Mode: 0o600}},
		Run:   [][]string{{"schtasks", "/Create", "/TN", e.TaskName(), "/XML", xml, "/F"}},
		Notes: []string{"daemon.autostart.note.elevated"},
	}
}

func windowsDisable(e Entry) Plan {
	return Plan{Run: [][]string{{"schtasks", "/Delete", "/TN", e.TaskName(), "/F"}}}
}

// --- Linux -------------------------------------------------------------------

// UnitName is the systemd user unit.
func (e Entry) UnitName() string { return "qalum-daemon-" + e.Scope + ".service" }

// UnitPath is where the user unit goes.
func (e Entry) UnitPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(e.Home, ".config")
	}
	return filepath.Join(base, "systemd", "user", e.UnitName())
}

// Unit is the user unit. With lingering on, the user's systemd starts at boot
// without a login, and its XDG_RUNTIME_DIR is the one a login gets, so the
// socket is where the CLI looks.
func (e Entry) Unit() []byte {
	return []byte(fmt.Sprintf(`[Unit]
Description=qalum daemon (%s)
Documentation=https://github.com/developers-homelab/qalum

[Service]
Type=simple
ExecStart="%s" __daemon --config-home "%s" %s
Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
`, e.ConfigHome, e.Exe, e.ConfigHome, NoIdleShutdownFlag))
}

func linuxEnable(e Entry) Plan {
	return Plan{
		Write: []File{{Path: e.UnitPath(), Content: e.Unit(), Mode: 0o644}},
		Run: [][]string{
			{"systemctl", "--user", "daemon-reload"},
			{"systemctl", "--user", "enable", e.UnitName()},
			{"loginctl", "enable-linger", e.User},
		},
		Notes: []string{"daemon.autostart.note.linger"},
	}
}

func linuxDisable(e Entry) Plan {
	return Plan{
		Run:    [][]string{{"systemctl", "--user", "disable", e.UnitName()}},
		Remove: []string{e.UnitPath()},
		Notes:  []string{"daemon.autostart.note.lingerKept"},
	}
}

// --- macOS -------------------------------------------------------------------

// Label is the launchd label.
func (e Entry) Label() string { return "net.qalum.daemon." + e.Scope }

// PlistPath is where the LaunchDaemon goes.
func (e Entry) PlistPath() string { return "/Library/LaunchDaemons/" + e.Label() + ".plist" }

// Plist is the LaunchDaemon: run as the user, at load, and again if it fails.
// The socket is in the config home (`run/daemon.sock`), where the CLI looks
// too, so the daemon needs nothing from an environment launchd does not give
// it.
func (e Entry) Plist() []byte {
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>UserName</key><string>%s</string>
  <key>ProgramArguments</key>
  <array><string>%s</string><string>__daemon</string><string>--config-home</string><string>%s</string><string>%s</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
</dict>
</plist>
`, e.Label(), xmlEscape(e.User), xmlEscape(e.Exe), xmlEscape(e.ConfigHome), NoIdleShutdownFlag))
}

func darwinEnable(e Entry, tmp string) Plan {
	staged := filepath.Join(tmp, e.Label()+".plist")
	return Plan{
		Write: []File{{Path: staged, Content: e.Plist(), Mode: 0o644}},
		Manual: []string{
			fmt.Sprintf("sudo cp %q %s", staged, e.PlistPath()),
			fmt.Sprintf("sudo launchctl bootstrap system %s", e.PlistPath()),
		},
		Notes: []string{"daemon.autostart.note.root"},
	}
}

func darwinDisable(e Entry) Plan {
	return Plan{Manual: []string{
		fmt.Sprintf("sudo launchctl bootout system/%s", e.Label()),
		fmt.Sprintf("sudo rm %s", e.PlistPath()),
	}}
}

// --- per platform --------------------------------------------------------------

// EnablePlan is what enabling does on goos. tmp is where staged files go.
func EnablePlan(e Entry, goos, tmp string) (Plan, error) {
	switch goos {
	case "windows":
		return windowsEnable(e, tmp), nil
	case "linux":
		return linuxEnable(e), nil
	case "darwin":
		return darwinEnable(e, tmp), nil
	}
	return Plan{}, fmt.Errorf("starting the daemon at boot is not supported on %s", goos)
}

// DisablePlan is what disabling does on goos.
func DisablePlan(e Entry, goos string) (Plan, error) {
	switch goos {
	case "windows":
		return windowsDisable(e), nil
	case "linux":
		return linuxDisable(e), nil
	case "darwin":
		return darwinDisable(e), nil
	}
	return Plan{}, fmt.Errorf("starting the daemon at boot is not supported on %s", goos)
}

// Enabled reports whether the entry is installed on goos.
func Enabled(e Entry, goos string, run Runner) (bool, error) {
	switch goos {
	case "windows":
		_, err := run("schtasks", "/Query", "/TN", e.TaskName())
		return err == nil, nil
	case "linux":
		out, err := run("systemctl", "--user", "is-enabled", e.UnitName())
		return err == nil && strings.TrimSpace(string(out)) == "enabled", nil
	case "darwin":
		_, err := os.Stat(e.PlistPath())
		return err == nil, nil
	}
	return false, fmt.Errorf("starting the daemon at boot is not supported on %s", goos)
}
