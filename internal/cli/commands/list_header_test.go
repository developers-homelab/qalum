package commands

import (
	"strings"
	"testing"
)

// The listings print a header by default, as ps does, and --no-header drops it
// (and the rule under it) so a script reads rows only.

func seedListing(t *testing.T) {
	t.Helper()
	isolatedHome(t)
	for _, args := range [][]string{
		{"config", "server", "add", "work", "--host", "control.example.com"},
		{"config", "connection", "add", "myapp", "--app", "myapp", "--service-port", "3000"},
	} {
		if _, err := runCmd(t, args...); err != nil {
			t.Fatalf("seed %v: %v", args, err)
		}
	}
}

func TestConnectionListPrintsAHeaderUnlessAskedNotTo(t *testing.T) {
	seedListing(t)

	out, err := runCmd(t, "config", "connection", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || strings.Fields(lines[0])[0] != "NAME" || !strings.HasPrefix(lines[1], "----") {
		t.Fatalf("want header, rule, one row; got %q", out)
	}
	if f := strings.Fields(lines[2]); strings.Join(f, " ") != "myapp myapp 3000" {
		t.Errorf("row = %q", lines[2])
	}

	out, err = runCmd(t, "config", "connection", "ls", "--no-header")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(out); strings.Join(got, " ") != "myapp myapp 3000" || strings.Contains(out, "NAME") {
		t.Errorf("--no-header output = %q, want only the row", out)
	}
}

func TestServerListPrintsAHeaderUnlessAskedNotTo(t *testing.T) {
	seedListing(t)

	out, err := runCmd(t, "config", "server", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "NAME") || !strings.Contains(out, "HOST") {
		t.Fatalf("no header: %q", out)
	}

	out, err = runCmd(t, "config", "server", "list", "--no-header")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "NAME") || !strings.HasPrefix(out, "work") {
		t.Errorf("--no-header output = %q, want only the row", out)
	}
}

func TestPsHasANoHeaderFlag(t *testing.T) {
	if find(t, "ps").Flags().Lookup("no-header") == nil {
		t.Fatal("ps has no --no-header")
	}
}
