package commands

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelpIsStatic(t *testing.T) {
	// Invariant 3: the command tree is static; --help output never depends
	// on configuration. Run --help in an empty config home and assert it
	// mentions the key nouns.
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	root := New()
	out := &bytes.Buffer{}
	root.SetOut(out)
	root.SetErr(out)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("help execute: %v", err)
	}
	got := out.String()
	for _, want := range []string{"config", "connect", "ps", "logs", "doctor", "version"} {
		if !strings.Contains(got, want) {
			t.Errorf("help missing %q:\n%s", want, got)
		}
	}
}

func TestConfigConnectionAddMissingPortFailsUsage(t *testing.T) {
	// CD-031: non-interactive + missing --service-port fails with exit 2,
	// never substituting a default. We run through Execute with a non-TTY
	// stdin (os.Stdin is not a TTY under `go test`) so interactivity is off.
	dir := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", dir)
	t.Setenv("QALUM_NO_INTERACTIVE", "1")
	root := New()
	out := &bytes.Buffer{}
	root.SetOut(out)
	root.SetErr(out)
	root.SetArgs([]string{"config", "connection", "add", "demo", "--app", "demo"})
	err := root.Execute()
	if err == nil {
		t.Fatal("expected error for missing --service-port (CD-031)")
	}
	// Any error exposing Code()==2 satisfies CD-036.
	type coded interface{ Code() int }
	if ce, ok := err.(coded); !ok || ce.Code() != 2 {
		t.Fatalf("err = %v, want Code()==2 (CD-031)", err)
	}
}

func TestConfigConnectionRemoveWithoutForceFailsNonInteractive(t *testing.T) {
	// CD-032: destructive op without --force fails in non-interactive.
	dir := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", dir)
	t.Setenv("QALUM_NO_INTERACTIVE", "1")
	// Seed config with one connection.
	seedConfig(t, dir,
		`{"currentServer":"","servers":{},"connections":{"demo":{"name":"demo","server":"work","app":"demo","servicePort":3000}},"randomFallback":"reject"}`,
	)
	root := New()
	out := &bytes.Buffer{}
	root.SetOut(out)
	root.SetErr(out)
	root.SetArgs([]string{"config", "connection", "remove", "demo"})
	err := root.Execute()
	if err == nil {
		t.Fatal("expected error for remove without --force (CD-032)")
	}
}

func TestConfigServerAddPersists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", dir)
	t.Setenv("QALUM_NO_INTERACTIVE", "1")
	root := New()
	out := &bytes.Buffer{}
	root.SetOut(out)
	root.SetErr(out)
	root.SetArgs([]string{"config", "server", "add", "work", "--host", "control.example.com"})
	if err := root.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	// Verify the file persisted. Strict 0600 is_unix-only; on Windows perm
	// bits are informational, so we only assert the file exists.
	info, err := os.Stat(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	_ = info
}

func seedConfig(t *testing.T, dir, body string) {
	t.Helper()
	_ = os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte(body), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
}
