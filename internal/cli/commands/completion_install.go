package commands

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/spf13/cobra"
)

// `qalum completion <shell>` only prints a script; nothing loads it. A user
// had to work out which shell they run, where its profile lives, and paste the
// output there. `completion install` does those three steps and `--uninstall`
// undoes exactly them.
//
// What it writes, per shell:
//   - the script, regenerated on every run, under the config home
//     (`completion/qalum.<ext>`), or for fish into fish's own autoloaded
//     completions directory, which needs no further wiring;
//   - one marked block in the shell's startup file that loads that script
//     when it exists. Marked, so a second install replaces it rather than
//     stacking another, and uninstall can remove it without touching anything
//     else in a file the user also edits by hand.
//
// The script is a file and not a `qalum completion ... | source` line so
// that opening a shell costs no process start, and a qalum that has moved
// or been removed leaves the shell starting cleanly instead of printing an
// error each time. The price is that the script is only as new as the last
// install; the commands it completes at Tab time are asked of qalum itself.

const (
	completionBegin = "# >>> qalum completion >>>"
	completionEnd   = "# <<< qalum completion <<<"
)

var completionShells = []string{"bash", "zsh", "fish", "powershell"}

// goos and powershellProfiles are seams for tests. The first lets one host
// exercise another platform's choices; the second keeps a test from launching
// the developer's real PowerShell and reading their real profile path.
var (
	goos               = runtime.GOOS
	powershellProfiles = findPowershellProfiles
)

func newCompletionInstallCmd() *cobra.Command {
	var uninstall bool
	c := &cobra.Command{
		Use:       "install [bash|zsh|fish|powershell]",
		Short:     "Install tab completion for your shell",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: completionShells,
		RunE: func(cmd *cobra.Command, args []string) error {
			shell, detected, err := pickShell(args)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if detected {
				fmt.Fprintln(out, tr("completion.install.detected",
					"Shell", shell, "Choices", strings.Join(completionShells, ", ")))
			}
			if uninstall {
				return uninstallCompletion(out, shell)
			}
			if err := installCompletion(out, cmd.Root(), shell); err != nil {
				return err
			}
			// The install did what was asked; this is about whether Tab will work.
			if w := pathWarning(shell); w != "" {
				fmt.Fprintln(cmd.ErrOrStderr(), w)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&uninstall, "uninstall", false, "remove what install set up")
	return c
}

// executablePath and lookPath are seams for tests, like goos above.
var (
	executablePath = os.Executable
	lookPath       = exec.LookPath
)

// pathWarning says so when Tab completion will not reach this executable. The
// completion script asks `qalum __complete ...` by name at every Tab, so a
// qalum that is not on PATH, or a different one that comes first, leaves
// completion silently empty (PowerShell also records an error each time).
// It returns "" when PATH resolves `qalum` to this very file. PATH is
// never changed here: that is the user's setting, not this command's.
//
// When qalum is missing from PATH the warning carries the command that adds
// its directory, written for the shell being installed. It is shown, not run.
// No command is offered for the other case: on Windows a user-level change
// cannot outrank a machine-level PATH entry, so it would not fix it.
func pathWarning(shell string) string {
	exe, err := executablePath()
	if err != nil {
		return ""
	}
	found, err := lookPath("qalum")
	if err != nil {
		dir := filepath.Dir(exe)
		return tr("completion.install.notOnPath", "Exe", exe, "Dir", dir) + "\n" +
			tr("completion.install.addToPath") + "\n  " + addToPathCommand(shell, dir)
	}
	a, errA := os.Stat(exe)
	b, errB := os.Stat(found)
	if errA == nil && errB == nil && os.SameFile(a, b) {
		return ""
	}
	return tr("completion.install.otherOnPath", "Found", found, "Exe", exe)
}

// Quoting is built by construction, never by hand, so a directory with spaces
// or a quote in its name yields a command that still means that directory.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// posixPath is dir as bash and zsh on Windows (Git Bash, MSYS) want it in
// PATH: `/d/x`. A drive-letter path there is split at its colon.
func posixPath(dir string) string {
	if goos == "windows" && len(dir) >= 2 && dir[1] == ':' {
		return "/" + strings.ToLower(dir[:1]) + slash(dir[2:])
	}
	return slash(dir)
}

// slash is s with forward slashes. It follows goos, not the host the binary
// runs on, so a Windows path is converted the same way wherever the test
// that stands in for Windows runs: filepath.ToSlash only converts on Windows.
func slash(s string) string {
	if goos == "windows" {
		return strings.ReplaceAll(s, `\`, "/")
	}
	return filepath.ToSlash(s)
}

// addToPathCommand is the command that appends dir to PATH for good, for the
// given shell. It appends and does not prepend, so it reorders nothing.
func addToPathCommand(shell, dir string) string {
	switch shell {
	case "powershell":
		if goos == "windows" {
			return "[Environment]::SetEnvironmentVariable('Path', " +
				"[Environment]::GetEnvironmentVariable('Path', 'User') + ';' + " + psQuote(dir) + ", 'User')"
		}
		return "Add-Content $PROFILE.CurrentUserAllHosts -Value " +
			psQuote("$env:PATH = $env:PATH + ':' + "+psQuote(dir))
	case "fish":
		return "fish_add_path " + fishQuote(dir)
	default: // bash, zsh
		rc := "~/.bashrc"
		if shell == "zsh" {
			rc = "~/.zshrc"
		}
		if t, err := targetFor(shell); err == nil && len(t.rc) > 0 {
			rc = shQuote(filepath.ToSlash(t.rc[0]))
		}
		line := `export PATH="$PATH":` + shQuote(posixPath(dir))
		return "printf '%s\\n' " + shQuote(line) + " >> " + rc
	}
}

// pickShell takes the named shell, or detects one. pwsh is accepted for
// powershell because that is what its executable is called.
func pickShell(args []string) (shell string, detected bool, err error) {
	if len(args) == 1 {
		s := strings.ToLower(args[0])
		if s == "pwsh" {
			s = "powershell"
		}
		if !slices.Contains(completionShells, s) {
			return "", false, usageError(tr("completion.install.unsupported",
				"Shell", quoted(args[0]), "Choices", strings.Join(completionShells, ", ")))
		}
		return s, false, nil
	}
	if s, ok := detectShell(); ok {
		return s, true, nil
	}
	return "", false, usageError(tr("completion.install.noShell",
		"Choices", strings.Join(completionShells, ", ")))
}

// detectShell reads $SHELL. Where that is unset on Windows the shell is
// PowerShell: cmd.exe has no programmable completion, and the MSYS shells
// (Git Bash) do set SHELL. $SHELL is the login shell, which is not always the
// one running this command, so the caller prints what was detected and a named
// shell overrides it.
func detectShell() (string, bool) {
	if v := os.Getenv("SHELL"); v != "" {
		base := strings.TrimSuffix(strings.ToLower(path.Base(slash(v))), ".exe")
		return base, slices.Contains(completionShells, base)
	}
	if goos == "windows" {
		return "powershell", true
	}
	return "", false
}

// completionTarget is where one shell's completion lives: the script file, and
// the startup files that load it.
type completionTarget struct {
	script string
	rc     []string
}

func targetFor(shell string) (completionTarget, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return completionTarget{}, err
	}
	if shell == "fish" {
		base := os.Getenv("XDG_CONFIG_HOME")
		if base == "" {
			base = filepath.Join(home, ".config")
		}
		return completionTarget{script: filepath.Join(base, "fish", "completions", "qalum.fish")}, nil
	}
	cfg, err := config.Home()
	if err != nil {
		return completionTarget{}, err
	}
	dir := filepath.Join(cfg, "completion")
	switch shell {
	case "bash":
		// macOS terminals start login shells, which read .bash_profile and not
		// .bashrc.
		rc := ".bashrc"
		if goos == "darwin" {
			rc = ".bash_profile"
		}
		return completionTarget{script: filepath.Join(dir, "qalum.bash"), rc: []string{filepath.Join(home, rc)}}, nil
	case "zsh":
		zdot := os.Getenv("ZDOTDIR")
		if zdot == "" {
			zdot = home
		}
		return completionTarget{script: filepath.Join(dir, "qalum.zsh"), rc: []string{filepath.Join(zdot, ".zshrc")}}, nil
	default:
		profiles, err := powershellProfiles()
		if err != nil {
			return completionTarget{}, err
		}
		return completionTarget{script: filepath.Join(dir, "qalum.ps1"), rc: profiles}, nil
	}
}

// findPowershellProfiles asks each installed PowerShell for its own
// all-hosts profile path. The path is not derivable: the Documents folder may
// be redirected (OneDrive), and Windows PowerShell 5.1 and PowerShell 7 keep
// separate profiles, so every edition found gets the block.
func findPowershellProfiles() ([]string, error) {
	exes := []string{"pwsh"}
	if goos == "windows" {
		exes = append(exes, "powershell")
	}
	var found []string
	for _, exe := range exes {
		p, err := exec.LookPath(exe)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		// The path comes back as base64 of its UTF-8 bytes. Redirected output is
		// encoded in whatever code page the console uses, and the path of a
		// redirected Documents folder is exactly where non-ASCII turns up.
		raw, err := exec.CommandContext(ctx, p, "-NoProfile", "-NonInteractive", "-Command",
			"[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($PROFILE.CurrentUserAllHosts))").Output()
		cancel()
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[len(lines)-1]))
		if err != nil || len(decoded) == 0 {
			continue
		}
		if line := string(decoded); !slices.Contains(found, line) {
			found = append(found, line)
		}
	}
	if len(found) == 0 {
		return nil, errors.New(tr("completion.install.noPowershell"))
	}
	return found, nil
}

// completionScript renders the script the way cobra's own `completion <shell>`
// does, with descriptions.
func completionScript(root *cobra.Command, shell string) ([]byte, error) {
	var b bytes.Buffer
	var err error
	switch shell {
	case "bash":
		err = root.GenBashCompletionV2(&b, true)
	case "zsh":
		err = root.GenZshCompletion(&b)
	case "fish":
		err = root.GenFishCompletion(&b, true)
	default:
		err = root.GenPowerShellCompletionWithDesc(&b)
	}
	return b.Bytes(), err
}

// loadBlock is the marked block for a startup file. The path is quoted for the
// shell that reads it.
func loadBlock(shell, script, nl string) string {
	var lines []string
	if shell == "powershell" {
		q := "'" + strings.ReplaceAll(script, "'", "''") + "'"
		lines = []string{"if (Test-Path -LiteralPath " + q + ") { . " + q + " }"}
	} else {
		q := "'" + strings.ReplaceAll(filepath.ToSlash(script), "'", `'\''`) + "'"
		if shell == "zsh" {
			lines = append(lines, "(( $+functions[compdef] )) || { autoload -U compinit && compinit; }")
		}
		lines = append(lines, "[ -f "+q+" ] && . "+q)
	}
	return completionBegin + nl + strings.Join(lines, nl) + nl + completionEnd
}

// rcText is a startup file as read: its text without a byte-order mark, and
// the two things that must come back unchanged on write.
type rcText struct {
	body   string
	bom    bool
	nl     string
	exists bool
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func readRC(p string) (rcText, error) {
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return rcText{nl: "\n"}, nil
	}
	if err != nil {
		return rcText{}, err
	}
	r := rcText{exists: true, nl: "\n"}
	if bytes.HasPrefix(raw, utf8BOM) {
		r.bom = true
		raw = raw[len(utf8BOM):]
	}
	r.body = string(raw)
	if strings.Contains(r.body, "\r\n") {
		r.nl = "\r\n"
	}
	return r, nil
}

// writeRC replaces the file through a temporary one beside it, so a failure
// cannot leave a half-written startup file. A symlinked file (dotfile
// managers) is replaced at its target, not turned into a regular file.
func writeRC(p string, r rcText) error {
	target := p
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		target = resolved
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(target); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".qalum-completion-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	data := []byte(r.body)
	if r.bom {
		data = append(append([]byte{}, utf8BOM...), data...)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

var errBlockUnterminated = errors.New("completion block has no end marker")

// blockSpan finds the marked block: [begin, end) of the marker lines.
func blockSpan(body string) (begin, end int, found bool, err error) {
	begin = strings.Index(body, completionBegin)
	if begin < 0 {
		return 0, 0, false, nil
	}
	rel := strings.Index(body[begin:], completionEnd)
	if rel < 0 {
		return 0, 0, false, errBlockUnterminated
	}
	return begin, begin + rel + len(completionEnd), true, nil
}

// withBlock puts block in body: in place of an existing one, else after the
// existing text, behind one blank line.
func withBlock(body, block, nl string) (string, error) {
	begin, end, found, err := blockSpan(body)
	if err != nil {
		return "", err
	}
	if found {
		return body[:begin] + block + body[end:], nil
	}
	sep := ""
	if body != "" {
		if !strings.HasSuffix(body, "\n") {
			sep = nl
		}
		sep += nl
	}
	return body + sep + block + nl, nil
}

// withoutBlock is the inverse of withBlock for a block it appended: the block,
// its line ending, and the one blank line put in front of it.
func withoutBlock(body, nl string) (string, bool, error) {
	begin, end, found, err := blockSpan(body)
	if err != nil || !found {
		return body, false, err
	}
	head, rest := body[:begin], body[end:]
	rest = strings.TrimPrefix(strings.TrimPrefix(rest, "\r"), "\n")
	if strings.HasSuffix(head, nl+nl) {
		head = head[:len(head)-len(nl)]
	}
	return head + rest, true, nil
}

func badBlock(p string) error {
	return fmt.Errorf("%s", tr("completion.install.badBlock", "Path", p))
}

func installCompletion(out io.Writer, root *cobra.Command, shell string) error {
	t, err := targetFor(shell)
	if err != nil {
		return err
	}
	script, err := completionScript(root, shell)
	if err != nil {
		return err
	}

	// Work out every startup-file edit before writing anything, so a file the
	// block cannot be placed in stops the command with nothing changed.
	type edit struct {
		path string
		text rcText
	}
	var edits []edit
	for _, p := range t.rc {
		r, err := readRC(p)
		if err != nil {
			return wrap("completion.install.writeFailed", err, "Path", p)
		}
		body, err := withBlock(r.body, loadBlock(shell, t.script, r.nl), r.nl)
		if err != nil {
			return badBlock(p)
		}
		r.body = body
		if !r.exists && shell == "powershell" {
			// Windows PowerShell 5.1 reads a profile without a byte-order mark
			// as the system code page, which garbles a non-ASCII user name in
			// the path.
			r.bom = true
		}
		edits = append(edits, edit{p, r})
	}

	if shell == "powershell" {
		script = append(append([]byte{}, utf8BOM...), script...)
	}
	if err := os.MkdirAll(filepath.Dir(t.script), 0o755); err != nil {
		return wrap("completion.install.writeFailed", err, "Path", t.script)
	}
	if err := os.WriteFile(t.script, script, 0o644); err != nil {
		return wrap("completion.install.writeFailed", err, "Path", t.script)
	}
	fmt.Fprintln(out, tr("completion.install.script", "Path", t.script))
	for _, e := range edits {
		if err := writeRC(e.path, e.text); err != nil {
			return wrap("completion.install.writeFailed", err, "Path", e.path)
		}
		fmt.Fprintln(out, tr("completion.install.rc", "Path", e.path))
	}
	fmt.Fprintln(out, tr("completion.install.done", "Shell", shell))
	return nil
}

func uninstallCompletion(out io.Writer, shell string) error {
	t, err := targetFor(shell)
	if err != nil {
		return err
	}
	removed := false
	for _, p := range t.rc {
		r, err := readRC(p)
		if err != nil {
			return wrap("completion.install.writeFailed", err, "Path", p)
		}
		if !r.exists {
			continue
		}
		body, changed, err := withoutBlock(r.body, r.nl)
		if err != nil {
			return badBlock(p)
		}
		if !changed {
			continue
		}
		r.body = body
		if err := writeRC(p, r); err != nil {
			return wrap("completion.install.writeFailed", err, "Path", p)
		}
		fmt.Fprintln(out, tr("completion.uninstall.rc", "Path", p))
		removed = true
	}
	switch err := os.Remove(t.script); {
	case err == nil:
		fmt.Fprintln(out, tr("completion.uninstall.script", "Path", t.script))
		removed = true
	case !errors.Is(err, os.ErrNotExist):
		return wrap("completion.install.writeFailed", err, "Path", t.script)
	}
	if !removed {
		fmt.Fprintln(out, tr("completion.uninstall.nothing", "Shell", shell))
	}
	return nil
}
