package conformance

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// RM-042: the console says why a device refused, in the reader's language, by
// the result code; only `failed` shows the device's own English message. A
// code the daemon gains without a sentence in the console reaches a zh-TW or
// ja page as English again. That is how this test came to be: on 2026-11-24 a
// remote open of a port nothing listened on was reported as `failed`, and the
// Chinese page read "nothing is listening on 127.0.0.1:3000; start the local
// service first".

func TestEveryRemoteRefusalCodeHasConsoleWords(t *testing.T) {
	root := repoRoot(t)
	codes := remoteResultCodes(t, filepath.Join(root, "pkg", "protocol", "remote.go"))
	if len(codes) < 2 {
		t.Fatalf("found %d RemoteErr codes in pkg/protocol/remote.go; the parse is wrong", len(codes))
	}
	view := readFile(t, filepath.Join(root, "web", "console", "src", "views", "RemoteDevices.vue"))
	spec := readFile(t, filepath.Join(root, "web", "console", "tests", "remote.spec.ts"))
	for _, code := range codes {
		if code == protocol.RemoteErrFailed {
			continue
		}
		mapped := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(code) + `:\s*'remote\w+',`)
		if !mapped.MatchString(view) {
			t.Errorf("RemoteDevices.vue has no sentence for the device's %q: the page would show its English message", code)
		}
		if !strings.Contains(spec, "['"+code+"', ") {
			t.Errorf("remote.spec.ts does not check what the page says for %q", code)
		}
	}
}

// remoteResultCodes returns the values of the RemoteErr* constants in path.
func remoteResultCodes(t *testing.T, path string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var codes []string
	for _, decl := range f.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "RemoteErr") || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("%s is not a string literal", name.Name)
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				codes = append(codes, v)
			}
		}
	}
	return codes
}
