package conformance

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// A unit test exercises logic only: no network, database, process, daemon or
// server, and no waiting on the clock. Its result is the same on a workstation
// and on a CI runner that is ten times slower and busy with other builds.
// Everything else is an integration test and carries //go:build integration;
// CI runs `go test ./...` (unit tests), and docs/RELEASING.md step 4 runs
// `go test -tags integration ./...` before a tag.
//
// The 0.7 tag failed in CI because this was not so: go test ./... was almost
// all integration tests, which decided failure by how long a daemon took to
// answer or an event to arrive.

// Calls, by import path, that cross a boundary or wait on the clock.
var unitTestForbiddenCalls = map[string]map[string]bool{
	"net/http/httptest": names("NewServer", "NewTLSServer", "NewUnstartedServer"),
	"net": names("Listen", "ListenTCP", "ListenUnix", "ListenPacket", "ListenConfig",
		"Dial", "DialTimeout", "DialTCP", "DialUnix", "Dialer"),
	// Since and Until measure how long something took on this machine.
	"time":         names("Sleep", "After", "AfterFunc", "NewTimer", "NewTicker", "Tick", "Since", "Until"),
	"context":      names("WithTimeout", "WithDeadline", "WithTimeoutCause", "WithDeadlineCause"),
	"database/sql": names("Open"),
	"net/http":     names("Get", "Post", "Head", "PostForm", "ListenAndServe", "Serve", "DefaultClient"),
	"os":           names("StartProcess", "Executable"),
	"os/signal":    names("Notify"),

	"github.com/developers-homelab/qalum/internal/db":         names("Open", "OpenEnt", "OpenLegacy", "OpenURL"),
	"github.com/developers-homelab/qalum/internal/cli/daemon": names("Connect", "ConnectOrSpawn", "Spawn"),
	"github.com/developers-homelab/qalum/internal/cli/client": names("DialAndRun", "Dial"),
}

// Packages whose every use is a boundary.
var unitTestForbiddenPackages = names(
	"os/exec",
	"github.com/developers-homelab/qalum/internal/db/dbtest",
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore",
	"github.com/developers-homelab/qalum/internal/identity/redisstore",
	"github.com/developers-homelab/qalum/internal/bootstrap",
	"github.com/redis/go-redis/v9",
	"github.com/coder/websocket",
	"github.com/Microsoft/go-winio",
)

// Same-package calls that do the same, by the package they are called in.
var unitTestForbiddenLocalCalls = map[string]map[string]bool{
	"db":        names("Open", "OpenEnt", "OpenLegacy", "OpenURL"),
	"bootstrap": names("Wire", "WireResolved"),
	"daemon":    names("Spawn", "listenIPC", "dialIPC", "startDaemon", "Connect", "ConnectOrSpawn"),
	"commands":  names("withRunningDaemon"),
	"server":    names("startServer"),
	"main":      names("run"),
}

// Methods that run a server or a daemon: d.Run(ctx), srv.Serve(ln). t.Run is a
// subtest and m.Run the tests of TestMain, so their receivers are left out.
var unitTestForbiddenMethods = names("Run", "Serve", "ListenAndServe")
var subtestReceivers = names("t", "b", "tb", "f", "tt", "m")

func names(xs ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}

func TestUnitTestsTouchNoBoundaryAndDoNotWaitOnTheClock(t *testing.T) {
	root := repoRoot(t)
	var problems []string
	err := walkModule(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if info.Name() == "web" && filepath.Dir(path) == root {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		for _, p := range unitTestBoundaries(t, path) {
			problems = append(problems, filepath.ToSlash(rel)+": "+p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		t.Fatalf("%d calls in unit tests cross a boundary or wait on the clock. Move each test that makes one into a file "+
			"that starts with //go:build integration (usually <name>_integration_test.go), or rewrite it as logic only "+
			"(docs/RELEASING.md step 4):\n  %s", len(problems), strings.Join(problems, "\n  "))
	}
}

// unitTestBoundaries lists the forbidden calls in path, or nothing when the
// file is not part of the unit build.
func unitTestBoundaries(t *testing.T, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if !inUnitBuild(f) {
		return nil
	}
	imports := map[string]string{} // local name -> import path
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		name := p[strings.LastIndex(p, "/")+1:]
		if strings.HasPrefix(name, "v") && len(name) > 1 && strings.Trim(name[1:], "0123456789") == "" {
			// .../go-redis/v9 is package redis: name it by the element before.
			prev := strings.TrimSuffix(p, "/"+name)
			name = prev[strings.LastIndex(prev, "/")+1:]
		}
		name = strings.TrimPrefix(name, "go-")
		if imp.Name != nil {
			name = imp.Name.Name
		}
		imports[name] = p
	}
	var out []string
	report := func(n ast.Node, what string) {
		out = append(out, strconv.Itoa(fset.Position(n.Pos()).Line)+": "+what)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			id, ok := x.X.(*ast.Ident)
			if !ok {
				return true
			}
			p, isImport := imports[id.Name]
			if !isImport || id.Obj != nil {
				return true
			}
			if unitTestForbiddenPackages[p] {
				report(x, id.Name+"."+x.Sel.Name)
			} else if unitTestForbiddenCalls[p][x.Sel.Name] {
				report(x, id.Name+"."+x.Sel.Name)
			}
		case *ast.CallExpr:
			switch fn := x.Fun.(type) {
			case *ast.Ident:
				if unitTestForbiddenLocalCalls[f.Name.Name][fn.Name] {
					report(x, fn.Name)
				}
			case *ast.SelectorExpr:
				if id, ok := fn.X.(*ast.Ident); ok && unitTestForbiddenMethods[fn.Sel.Name] {
					if _, isImport := imports[id.Name]; !isImport && !subtestReceivers[id.Name] {
						report(x, id.Name+"."+fn.Sel.Name)
					}
				}
			}
		}
		return true
	})
	return out
}

// inUnitBuild reports whether the file is compiled without the integration
// tag: its build line, if any, does not require integration.
func inUnitBuild(f *ast.File) bool {
	for _, cg := range f.Comments {
		if cg.Pos() > f.Package {
			break
		}
		for _, c := range cg.List {
			if !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			if err != nil {
				return true
			}
			// Off on every platform once integration is off: try each
			// platform this module builds for.
			for _, goos := range []string{"linux", "windows", "darwin"} {
				if expr.Eval(func(tag string) bool { return tag == goos || tag == "unix" && goos != "windows" }) {
					return true
				}
			}
			return false
		}
	}
	return true
}
