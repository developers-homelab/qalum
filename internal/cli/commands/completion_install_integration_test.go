//go:build integration

package commands

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pathSeams makes pathWarning see a given executable and a given answer to
// "what does PATH say qalum is".
func pathSeams(t *testing.T, exe string, onPath string) {
	t.Helper()
	executablePath = func() (string, error) { return exe, nil }
	lookPath = func(string) (string, error) {
		if onPath == "" {
			return "", errors.New("not found")
		}
		return onPath, nil
	}
	t.Cleanup(func() { executablePath = os.Executable; lookPath = exec.LookPath })
}

func TestInstallWarnsButSucceedsWhenQalumIsNotOnPath(t *testing.T) {
	home := completionHome(t)
	exe := filepath.Join(t.TempDir(), "qalum.exe")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	pathSeams(t, exe, "")
	out, errOut, err := runCLI(t, "completion", "install", "bash")
	if err != nil {
		t.Fatalf("not being on PATH must not fail the install: %v", err)
	}
	if !strings.Contains(errOut, "not on PATH") || !strings.Contains(errOut, filepath.Dir(exe)) {
		t.Errorf("no PATH warning naming the directory:\nstdout=%s\nstderr=%s", out, errOut)
	}
	if !strings.Contains(readFile(t, filepath.Join(home, ".bashrc")), completionBegin) {
		t.Error("install did not complete")
	}
}

func TestInstallIsQuietWhenPathResolvesToThisExecutable(t *testing.T) {
	completionHome(t)
	exe := filepath.Join(t.TempDir(), "qalum.exe")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	pathSeams(t, exe, exe)
	_, errOut, err := runCLI(t, "completion", "install", "bash")
	if err != nil || strings.Contains(errOut, "Warning") {
		t.Errorf("err=%v stderr=%q", err, errOut)
	}
}

func TestInstallWarnsWhenAnotherQalumComesFirstOnPath(t *testing.T) {
	completionHome(t)
	dir := t.TempDir()
	exe, other := filepath.Join(dir, "a", "qalum.exe"), filepath.Join(dir, "b", "qalum.exe")
	for _, p := range []string{exe, other} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pathSeams(t, exe, other)
	_, errOut, err := runCLI(t, "completion", "install", "bash")
	if err != nil || !strings.Contains(errOut, other) || !strings.Contains(errOut, "not this executable") {
		t.Errorf("err=%v stderr=%q", err, errOut)
	}
}

func TestNotOnPathWarningCarriesTheCommand(t *testing.T) {
	completionHome(t)
	exe := filepath.Join(t.TempDir(), "qalum.exe")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	pathSeams(t, exe, "")
	_, errOut, err := runCLI(t, "completion", "install", "fish")
	if err != nil || !strings.Contains(errOut, "To add it, run:\n  fish_add_path ") {
		t.Errorf("err=%v stderr=%q", err, errOut)
	}
	// The shadowing case offers no command: it would not fix it.
	pathSeams(t, exe, filepath.Join(t.TempDir(), "other.exe"))
	_, errOut, _ = runCLI(t, "completion", "install", "fish")
	if strings.Contains(errOut, "To add it") {
		t.Errorf("a command was offered for the shadowing case: %q", errOut)
	}
}
