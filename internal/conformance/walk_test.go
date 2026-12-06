package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// walkModule is filepath.Walk restricted to this module's own tree. Every
// walk in this package goes through it, so what counts as "ours" is decided
// once.
//
// It does not descend into:
//   - .git, which holds no source;
//   - .claude, where worktrees/<name> is another Claude session's git
//     worktree: a full second copy of the source, on whatever branch that
//     session has checked out;
//   - node_modules, which holds npm dependencies;
//   - a directory below root with its own go.mod, which is another module.
//
// fn sees everything else, directories included, and may return
// filepath.SkipDir to narrow the walk further.
func walkModule(root string, fn filepath.WalkFunc) error {
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.IsDir() && path != root && outsideModule(path, info.Name()) {
			return filepath.SkipDir
		}
		return fn(path, info, err)
	})
}

// outsideModule reports whether the directory at path, named name, holds
// nothing of the module being walked. A go.mod that cannot be stat'ed for a
// reason other than absence leaves the directory in: the checks stay strict
// and the walk itself reports what it cannot read.
func outsideModule(path, name string) bool {
	switch name {
	case ".git", ".claude", "node_modules":
		return true
	}
	_, err := os.Stat(filepath.Join(path, "go.mod"))
	return err == nil
}

const (
	// moduleTest is declared by the fixture module itself.
	moduleTest = "TestInTheFixtureModule"
	// copyOnlyTest is declared only by the source copy.
	copyOnlyTest = "TestNamedOnlyInTheCopy"
)

// TestChecksWalkOnlyThisModule plants a copy of some source in a place the
// module does not own and runs every walk in this package over the tree. The
// copy breaks both AUTH-072 rules and declares a test nothing else declares;
// none of that may reach a check.
//
// The first case is the one that broke: Claude keeps other sessions' git
// worktrees under .claude/worktrees/<name>, each a full second checkout. On
// 2026-11-04 the admin-flag check reported 27 files in the main checkout,
// every one inside a worktree, and the checklist check would have accepted a
// test name that only existed on another session's branch.
func TestChecksWalkOnlyThisModule(t *testing.T) {
	outside := []struct {
		name  string
		dir   string
		goMod bool
	}{
		{"another session's worktree", ".claude/worktrees/x", true},
		// A worktree carries go.mod, so the nested-module rule alone would
		// skip it. Without one, only the .claude rule stands in the way.
		{"anything else under .claude", ".claude/worktrees/x", false},
		{"npm dependencies", "node_modules/pkg", false},
		{"a nested module", "tools/nested", true},
	}
	for _, c := range outside {
		t.Run(c.name, func(t *testing.T) {
			root := fixtureModule(t)
			writeSourceCopy(t, filepath.Join(root, filepath.FromSlash(c.dir)), c.goMod)

			if got := roleNameComparisons(t, root); len(got) > 0 {
				t.Errorf("the role-name check reached into %s:\n  %s", c.dir, strings.Join(got, "\n  "))
			}
			if got := adminFlagMentions(t, root); len(got) > 0 {
				t.Errorf("the admin-flag check reached into %s:\n  %s", c.dir, strings.Join(got, "\n  "))
			}
			names := allTestNames(t, root)
			if names[copyOnlyTest] {
				t.Errorf("allTestNames counted %s, which exists only in %s", copyOnlyTest, c.dir)
			}
			if !names[moduleTest] {
				t.Errorf("allTestNames missed %s, which the module itself declares", moduleTest)
			}
		})
	}

	// The same copy inside the module must trip every check. Without this
	// case the ones above would also pass on a copy that violates nothing.
	t.Run("the copy inside the module", func(t *testing.T) {
		root := fixtureModule(t)
		writeSourceCopy(t, root, false)

		if got := roleNameComparisons(t, root); len(got) != 1 {
			t.Errorf("the role-name check found %d comparisons, want 1: %q", len(got), got)
		}
		if got := adminFlagMentions(t, root); len(got) != 1 {
			t.Errorf("the admin-flag check found %d mentions, want 1: %q", len(got), got)
		}
		if !allTestNames(t, root)[copyOnlyTest] {
			t.Errorf("allTestNames missed %s", copyOnlyTest)
		}
	})
}

// fixtureModule returns the root of a fresh module that declares moduleTest
// and nothing else.
func fixtureModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, "go.mod"), "module example.com/fixture\n\ngo 1.22\n")
	writeFixture(t, filepath.Join(root, "internal", "ok", "ok_test.go"),
		"package ok\n\nimport \"testing\"\n\nfunc "+moduleTest+"(t *testing.T) {}\n")
	return root
}

// writeSourceCopy writes, under dir, a production file that compares against
// a role name and reads the admin flag, and a test file declaring
// copyOnlyTest. With goMod, dir is also the root of a module of its own, as a
// worktree is.
//
// The test function is assembled rather than written out so this file does
// not itself declare copyOnlyTest to allTestNames.
func writeSourceCopy(t *testing.T, dir string, goMod bool) {
	t.Helper()
	if goMod {
		writeFixture(t, filepath.Join(dir, "go.mod"), "module example.com/copy\n\ngo 1.22\n")
	}
	writeFixture(t, filepath.Join(dir, "internal", "console", "gate.go"),
		"package console\n\n"+
			"type principal struct{ IsAdmin bool }\n\n"+
			"func allowed(p principal, role string) bool {\n"+
			"\treturn role == \"admin\" || p.IsAdmin\n"+
			"}\n")
	writeFixture(t, filepath.Join(dir, "internal", "console", "gate_test.go"),
		"package console\n\nimport \"testing\"\n\nfunc "+copyOnlyTest+"(t *testing.T) {}\n")
}

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
