package commands

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// completionHome points everything install reads at a scratch directory: the
// user home (both spellings, for Windows), the config home, and the variables
// that would redirect a startup file or the shell choice.
func completionHome(t *testing.T) string {
	t.Helper()
	isolatedHome(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, k := range []string{"SHELL", "ZDOTDIR", "XDG_CONFIG_HOME"} {
		t.Setenv(k, "")
	}
	return home
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDetectShell(t *testing.T) {
	cases := []struct {
		shellEnv, os string
		want         string
		ok           bool
	}{
		{"/bin/bash", "linux", "bash", true},
		{"/usr/bin/zsh", "darwin", "zsh", true},
		{"/usr/bin/fish", "linux", "fish", true},
		{`C:\Program Files\Git\usr\bin\bash.exe`, "windows", "bash", true},
		{"/bin/tcsh", "linux", "tcsh", false},
		// $SHELL set on Windows means an MSYS shell; one qalum does not know
		// is not silently treated as PowerShell.
		{"/usr/bin/tcsh", "windows", "tcsh", false},
		{"", "windows", "powershell", true},
		{"", "linux", "", false},
	}
	for _, c := range cases {
		t.Setenv("SHELL", c.shellEnv)
		goos = c.os
		got, ok := detectShell()
		if got != c.want || ok != c.ok {
			t.Errorf("SHELL=%q on %s: got (%q, %v), want (%q, %v)", c.shellEnv, c.os, got, ok, c.want, c.ok)
		}
	}
	t.Cleanup(func() { goos = runtime.GOOS })
}

func TestBlockRoundTripAndIdempotence(t *testing.T) {
	block := loadBlock("bash", "/h/.qalum/completion/qalum.bash", "\n")
	for _, original := range []string{"", "alias x=y\n", "alias x=y\n\nexport A=1\n"} {
		once, err := withBlock(original, block, "\n")
		if err != nil {
			t.Fatal(err)
		}
		twice, err := withBlock(once, block, "\n")
		if err != nil {
			t.Fatal(err)
		}
		if once != twice {
			t.Errorf("installing twice changed the file:\n%q\n%q", once, twice)
		}
		if n := strings.Count(twice, completionBegin); n != 1 {
			t.Errorf("%d blocks after two installs", n)
		}
		back, changed, err := withoutBlock(twice, "\n")
		if err != nil || !changed || back != original {
			t.Errorf("uninstall of %q gave %q (changed=%v, err=%v)", original, back, changed, err)
		}
	}
}

func TestBlockKeepsTheFilesLineEndingsAndNeighbours(t *testing.T) {
	original := "first\r\nsecond\r\n"
	block := loadBlock("bash", "/p", "\r\n")
	got, err := withBlock(original, block, "\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
		t.Errorf("a bare LF entered a CRLF file: %q", got)
	}
	back, _, _ := withoutBlock(got, "\r\n")
	if back != original {
		t.Errorf("round trip changed a CRLF file: %q", back)
	}
	// Text the user wrote after the block survives its removal untouched.
	mid, _ := withBlock("a\n", loadBlock("bash", "/p", "\n"), "\n")
	back, _, _ = withoutBlock(mid+"tail\n", "\n")
	if back != "a\ntail\n" {
		t.Errorf("text after the block was disturbed: %q", back)
	}
}

func TestBlockWithoutEndMarkerIsRefused(t *testing.T) {
	broken := "x\n" + completionBegin + "\nunfinished\n"
	if _, err := withBlock(broken, "b", "\n"); !errors.Is(err, errBlockUnterminated) {
		t.Errorf("withBlock err = %v", err)
	}
	if _, _, err := withoutBlock(broken, "\n"); !errors.Is(err, errBlockUnterminated) {
		t.Errorf("withoutBlock err = %v", err)
	}
}

func TestLoadBlockQuotesThePathForItsShell(t *testing.T) {
	if got := loadBlock("powershell", `C:\Users\O'Neil\p.ps1`, "\n"); !strings.Contains(got, `'C:\Users\O''Neil\p.ps1'`) {
		t.Errorf("powershell quoting: %s", got)
	}
	if got := loadBlock("bash", `/home/o'neil/p.bash`, "\n"); !strings.Contains(got, `'/home/o'\''neil/p.bash'`) {
		t.Errorf("posix quoting: %s", got)
	}
	if got := loadBlock("zsh", "/p", "\n"); !strings.Contains(got, "compinit") {
		t.Errorf("zsh block does not make sure compinit has run: %s", got)
	}
}

func TestInstallBashThenUninstallRestoresTheProfile(t *testing.T) {
	home := completionHome(t)
	goos = "linux"
	t.Cleanup(func() { goos = runtime.GOOS })
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("export KEEP=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := runCLI(t, "completion", "install", "bash")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	cfg := os.Getenv("QALUM_CONFIG_HOME")
	script := filepath.Join(cfg, "completion", "qalum.bash")
	if s := readFile(t, script); !strings.Contains(s, "__start_qalum") {
		t.Errorf("script file is not a bash completion script: %.80s", s)
	}
	body := readFile(t, rc)
	if !strings.HasPrefix(body, "export KEEP=1\n") || !strings.Contains(body, completionBegin) {
		t.Errorf("profile after install:\n%s", body)
	}

	// A second run replaces the block in place.
	if _, _, err := runCLI(t, "completion", "install", "bash"); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(readFile(t, rc), completionBegin); n != 1 {
		t.Errorf("%d blocks after a second install", n)
	}

	out, _, err = runCLI(t, "completion", "install", "bash", "--uninstall")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if got := readFile(t, rc); got != "export KEEP=1\n" {
		t.Errorf("profile after uninstall = %q", got)
	}
	if _, err := os.Stat(script); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("script file still there after uninstall: %v", err)
	}

	out, _, err = runCLI(t, "completion", "install", "bash", "--uninstall")
	if err != nil || !strings.Contains(out, "Nothing to remove") {
		t.Errorf("uninstalling twice: err=%v out=%q", err, out)
	}
}

func TestInstallFishWritesOnlyTheAutoloadedFile(t *testing.T) {
	home := completionHome(t)
	if _, _, err := runCLI(t, "completion", "install", "fish"); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(home, ".config", "fish", "completions", "qalum.fish")
	if s := readFile(t, f); !strings.Contains(s, "complete -c qalum") {
		t.Errorf("not a fish completion file: %.80s", s)
	}
	if _, err := os.Stat(filepath.Join(home, ".bashrc")); err == nil {
		t.Error("fish install touched a bash profile")
	}
	if _, _, err := runCLI(t, "completion", "install", "fish", "--uninstall"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fish file still there: %v", err)
	}
}

func TestInstallZshHonoursZDOTDIR(t *testing.T) {
	completionHome(t)
	zdot := t.TempDir()
	t.Setenv("ZDOTDIR", zdot)
	if _, _, err := runCLI(t, "completion", "install", "zsh"); err != nil {
		t.Fatal(err)
	}
	if s := readFile(t, filepath.Join(zdot, ".zshrc")); !strings.Contains(s, "compinit") {
		t.Errorf(".zshrc under ZDOTDIR:\n%s", s)
	}
}

func TestInstallPowershellWritesEveryEditionsProfile(t *testing.T) {
	home := completionHome(t)
	p5 := filepath.Join(home, "Documents", "WindowsPowerShell", "profile.ps1")
	p7 := filepath.Join(home, "Documents", "PowerShell", "profile.ps1")
	powershellProfiles = func() ([]string, error) { return []string{p5, p7}, nil }
	t.Cleanup(func() { powershellProfiles = findPowershellProfiles })

	// An existing profile with a byte-order mark and CRLF keeps both; a new
	// one is created with the mark.
	if err := os.MkdirAll(filepath.Dir(p5), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := append(append([]byte{}, utf8BOM...), []byte("Set-Alias k kubectl\r\n")...)
	if err := os.WriteFile(p5, existing, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := runCLI(t, "completion", "install", "powershell"); err != nil {
		t.Fatal(err)
	}
	raw5, _ := os.ReadFile(p5)
	if !bytes.HasPrefix(raw5, utf8BOM) || !bytes.Contains(raw5, []byte("Set-Alias k kubectl\r\n")) {
		t.Errorf("existing profile lost its mark or content: %q", raw5)
	}
	if strings.Contains(strings.ReplaceAll(string(raw5), "\r\n", ""), "\n") {
		t.Errorf("a bare LF entered a CRLF profile: %q", raw5)
	}
	raw7, _ := os.ReadFile(p7)
	if !bytes.HasPrefix(raw7, utf8BOM) || !strings.Contains(string(raw7), "Test-Path -LiteralPath") {
		t.Errorf("new profile: %q", raw7)
	}

	if _, _, err := runCLI(t, "completion", "install", "powershell", "--uninstall"); err != nil {
		t.Fatal(err)
	}
	back, _ := os.ReadFile(p5)
	if !bytes.Equal(back, existing) {
		t.Errorf("profile after uninstall = %q, want %q", back, existing)
	}
}

func TestInstallLeavesEverythingAloneWhenABlockIsBroken(t *testing.T) {
	home := completionHome(t)
	rc := filepath.Join(home, ".bashrc")
	broken := "x\n" + completionBegin + "\nhalf\n"
	if err := os.WriteFile(rc, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := runCLI(t, "completion", "install", "bash")
	if err == nil || !strings.Contains(err.Error(), "no end marker") {
		t.Fatalf("err = %v", err)
	}
	if got := readFile(t, rc); got != broken {
		t.Errorf("profile was changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("QALUM_CONFIG_HOME"), "completion")); err == nil {
		t.Error("script was written although the profile could not take the block")
	}
}

func TestInstallFollowsASymlinkedProfile(t *testing.T) {
	home := completionHome(t)
	real := filepath.Join(t.TempDir(), "dotfiles-bashrc")
	if err := os.WriteFile(real, []byte("a=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".bashrc")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	if _, _, err := runCLI(t, "completion", "install", "bash"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced by a regular file")
	}
	if !strings.Contains(readFile(t, real), completionBegin) {
		t.Error("the block did not land in the symlink's target")
	}
}

func TestInstallRejectsAnUnknownShellAndNeedsOneWhenItCannotTell(t *testing.T) {
	completionHome(t)
	_, _, err := runCLI(t, "completion", "install", "tcsh")
	if err == nil || !strings.Contains(err.Error(), "unsupported shell") {
		t.Errorf("unknown shell: %v", err)
	}
	goos = "linux"
	t.Cleanup(func() { goos = runtime.GOOS })
	_, _, err = runCLI(t, "completion", "install")
	if err == nil || !strings.Contains(err.Error(), "cannot tell which shell") {
		t.Errorf("no SHELL on linux: %v", err)
	}
}

func TestInstallSaysWhatItDetected(t *testing.T) {
	home := completionHome(t)
	t.Setenv("SHELL", "/bin/bash")
	out, _, err := runCLI(t, "completion", "install")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Detected shell: bash") {
		t.Errorf("detection not announced:\n%s", out)
	}
	if !strings.Contains(readFile(t, filepath.Join(home, ".bashrc")), completionBegin) {
		t.Error("detected install wrote no block")
	}
}

func TestAddToPathCommandIsWrittenForTheShellBeingInstalled(t *testing.T) {
	home := completionHome(t)
	t.Cleanup(func() { goos = runtime.GOOS })

	goos = "windows"
	if got := addToPathCommand("powershell", `D:\my tools\o'neil`); got !=
		`[Environment]::SetEnvironmentVariable('Path', [Environment]::GetEnvironmentVariable('Path', 'User') + ';' + 'D:\my tools\o''neil', 'User')` {
		t.Errorf("powershell on windows: %s", got)
	}
	// Git Bash wants /d/x in PATH; a drive-letter path is split at its colon.
	got := addToPathCommand("bash", `D:\my tools\o'neil`)
	rc := filepath.ToSlash(filepath.Join(home, ".bashrc"))
	want := `printf '%s\n' 'export PATH="$PATH":'\''/d/my tools/o'\''\'\'''\''neil'\''' >> '` + rc + `'`
	if got != want {
		t.Errorf("bash on windows:\n got %s\nwant %s", got, want)
	}

	goos = "linux"
	if got := addToPathCommand("fish", `/opt/o'neil`); got != `fish_add_path '/opt/o\'neil'` {
		t.Errorf("fish: %s", got)
	}
	if got := addToPathCommand("zsh", "/opt/p"); !strings.HasSuffix(got, ".zshrc'") {
		t.Errorf("zsh should append to .zshrc: %s", got)
	}
	if got := addToPathCommand("powershell", "/opt/p"); !strings.HasPrefix(got, "Add-Content $PROFILE.CurrentUserAllHosts -Value ") {
		t.Errorf("powershell off windows: %s", got)
	}
}
