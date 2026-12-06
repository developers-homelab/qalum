// Package conformance holds the check that keeps §19's evidence trail honest.
//
// CONFORMANCE-CHECKLIST.md names, for each §19 item, the test that verifies
// it, and Gate G-4 treats that column as the evidence for a v0.1 tag. Nothing
// checked the column against reality: 34 of the 49 test names it cited did not
// exist anywhere in the repository, including every row of §19.2, §19.3 and
// §19.4. Several had drifted after a rename, others had never been written,
// and the document gave no way to tell the two apart.
//
// This test closes that: a name in the checklist must be a test that exists.
package conformance

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	checklistTestRef = regexp.MustCompile(`\bTest[A-Za-z0-9_]+`)
	goTestFunc       = regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]+)\s*\(`)
)

// repoRoot walks up from the test's directory until it finds go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// allTestNames collects every Go test function in the module rooted at root.
func allTestNames(t *testing.T, root string) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	err := walkModule(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if info.Name() == "bin" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		for _, m := range goTestFunc.FindAllStringSubmatch(string(data), -1) {
			names[m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return names
}

func TestEveryTestNamedInTheChecklistExists(t *testing.T) {
	root := repoRoot(t)
	path := filepath.Join(root, "docs", "design", "CONFORMANCE-CHECKLIST.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read checklist: %v", err)
	}

	existing := allTestNames(t, root)
	seen := map[string]bool{}
	var missing []string
	for _, name := range checklistTestRef.FindAllString(string(data), -1) {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !existing[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("%d of %d tests named in CONFORMANCE-CHECKLIST.md do not exist:\n  %s\n\n"+
			"The checklist is Gate G-4's evidence trail; a name that resolves to nothing "+
			"is worse than a blank cell, because it reads as coverage.",
			len(missing), len(seen), strings.Join(missing, "\n  "))
	}
	if len(seen) == 0 {
		t.Fatal("the checklist names no tests at all; the evidence column is empty")
	}
}

func TestChecklistCitesATestForEveryItemRow(t *testing.T) {
	// Every table row that describes a §19 item carries three cells: the item,
	// its implementation, and the test. A row whose third cell names no test
	// is an item with no evidence, and it should say so in a way a reader can
	// see -- an em dash with a reason, not an empty cell.
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "docs", "design", "CONFORMANCE-CHECKLIST.md"))
	if err != nil {
		t.Fatalf("read checklist: %v", err)
	}

	var bare []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") || strings.HasPrefix(line, "|---") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 3 {
			continue
		}
		item, evidence := strings.TrimSpace(cells[0]), strings.TrimSpace(cells[2])
		if item == "" || strings.HasPrefix(item, "§") || item == "Test" {
			continue
		}
		if evidence == "" {
			bare = append(bare, item)
		}
	}
	if len(bare) > 0 {
		t.Fatalf("%d checklist rows have an empty evidence cell:\n  %s",
			len(bare), strings.Join(bare, "\n  "))
	}
}
