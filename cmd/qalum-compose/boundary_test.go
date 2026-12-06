package main

import (
	"bufio"
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ST-034: the plugin uses qalum only through the daemon API. It does not
// read or write the config home, does not import a package that reads or
// writes qalum's files, does not parse a stack file and does not run the
// qalum CLI. This test holds it to that mechanically, as Desktop's
// PluginBoundaryTests do: every package the plugin builds from inside this
// module, followed import by import (each platform's files, every build tag),
// must be none of the forbidden ones, and the plugin's own code must not run a
// program, parse YAML or touch a file.

// forbiddenPackages read or write qalum's files. internal/cli/daemon is
// one too: it imports internal/cli/config.
var forbiddenPackages = []string{
	"internal/cli/config",
	"internal/cli/remote",
	"internal/cli/daemon",
}

// forbiddenImports in the plugin's own files: running a program, and parsing
// YAML (the daemon parses the stack file, ST-001).
var forbiddenImports = []string{
	"os/exec",
	"gopkg.in/yaml.v3",
	"gopkg.in/yaml.v2",
	"sigs.k8s.io/yaml",
	"github.com/goccy/go-yaml",
}

// forbiddenOSCalls touch the file system or start a process. The plugin needs
// none: the daemon reads the stack file, and the endpoint is a path it only
// computes.
var forbiddenOSCalls = map[string]bool{
	"ReadFile": true, "WriteFile": true, "Open": true, "OpenFile": true, "Create": true, "CreateTemp": true,
	"Mkdir": true, "MkdirAll": true, "MkdirTemp": true, "Remove": true, "RemoveAll": true, "Rename": true,
	"Stat": true, "Lstat": true, "ReadDir": true, "Chmod": true, "Symlink": true, "Link": true, "Truncate": true,
	"StartProcess": true, "DirFS": true, "CopyFS": true,
}

func modulePath(t *testing.T, root string) string {
	t.Helper()
	f, err := os.Open(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if m, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "module "); ok {
			return strings.TrimSpace(m)
		}
	}
	t.Fatal("go.mod names no module")
	return ""
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test")
		}
		dir = parent
	}
}

// sourceImports lists the imports of a package's non-test files, on every
// platform and with every build tag.
func sourceImports(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			seen[p] = true
		}
	}
	var out []string
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// moduleDeps follows the plugin's imports through the packages of this module
// and returns each one reached, with the package that imports it.
func moduleDeps(t *testing.T, startRel string) map[string]string {
	t.Helper()
	root := moduleRoot(t)
	mod := modulePath(t, root)
	start := mod + "/" + startRel
	reached := map[string]string{start: ""}
	queue := []string{start}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		rel := strings.TrimPrefix(strings.TrimPrefix(pkg, mod), "/")
		for _, imp := range sourceImports(t, filepath.Join(root, filepath.FromSlash(rel))) {
			if imp != mod && !strings.HasPrefix(imp, mod+"/") {
				continue
			}
			if _, ok := reached[imp]; !ok {
				reached[imp] = pkg
				queue = append(queue, imp)
			}
		}
	}
	return reached
}

func TestThePluginBuildsFromNoPackageThatReadsQalumsFiles(t *testing.T) {
	mod := modulePath(t, moduleRoot(t))
	deps := moduleDeps(t, "cmd/qalum-compose")
	for _, f := range forbiddenPackages {
		p := mod + "/" + f
		if by, ok := deps[p]; ok {
			t.Errorf("the plugin builds from %s (imported by %s); it may use qalum only through the daemon API (ST-034)", p, by)
		}
	}
}

func TestThePluginRunsNoProgramParsesNoYAMLAndTouchesNoFile(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, p := range boundaryProblems(t, name, src) {
			t.Errorf("%s: %s (ST-034)", name, p)
		}
	}
	if checked < 5 {
		t.Fatalf("checked %d files; the glob no longer finds the plugin's code", checked)
	}
}

// boundaryProblems lists what in one file crosses the plugin's boundary.
func boundaryProblems(t *testing.T, name string, src []byte) []string {
	t.Helper()
	var out []string
	if bytes.Contains(src, []byte("exec.Command")) {
		out = append(out, "exec.Command")
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	osName := ""
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		for _, bad := range forbiddenImports {
			if p == bad {
				out = append(out, "imports "+p)
			}
		}
		if p == "os" {
			osName = "os"
			if imp.Name != nil {
				osName = imp.Name.Name
			}
		}
	}
	if osName != "" {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == osName && forbiddenOSCalls[sel.Sel.Name] {
				out = append(out, strconv.Itoa(fset.Position(sel.Pos()).Line)+": "+osName+"."+sel.Sel.Name)
			}
			return true
		})
	}
	return out
}

// The check itself catches what it is for: a file that runs the CLI, parses
// YAML, or reads the config home.
func TestTheBoundaryCheckCatchesAViolation(t *testing.T) {
	bad := []byte(`package main

import (
	"os"
	"os/exec"

	"gopkg.in/yaml.v3"
)

func f() {
	_ = exec.Command("qalum", "ps")
	_, _ = os.ReadFile("config")
	_ = yaml.Unmarshal
}
`)
	got := strings.Join(boundaryProblems(t, "bad.go", bad), "; ")
	for _, want := range []string{"exec.Command", "imports os/exec", "imports gopkg.in/yaml.v3", "os.ReadFile"} {
		if !strings.Contains(got, want) {
			t.Errorf("the check missed %s: %s", want, got)
		}
	}
	// The walk follows imports through the module: from internal/cli/daemon it
	// reaches internal/cli/config, the reason daemon is forbidden.
	mod := modulePath(t, moduleRoot(t))
	if _, ok := moduleDeps(t, "internal/cli/daemon")[mod+"/internal/cli/config"]; !ok {
		t.Error("the import walk does not reach internal/cli/config from internal/cli/daemon")
	}
}
