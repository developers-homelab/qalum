package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func catalogueKeys(t *testing.T, tag string) map[string]map[string]any {
	t.Helper()
	data, err := localeFS.ReadFile("locales/" + tag + ".toml")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]map[string]any
	if err := toml.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s.toml: %v", tag, err)
	}
	return m
}

// CD-065: a key in en.toml and missing from another catalogue fails.
func TestEveryCatalogueHasEveryEnglishKey(t *testing.T) {
	en := catalogueKeys(t, "en")
	for _, tag := range catalogues[1:] {
		other := catalogueKeys(t, tag)
		for k := range en {
			if _, ok := other[k]; !ok {
				t.Errorf("%s.toml has no %q", tag, k)
			}
		}
		for k := range other {
			if _, ok := en[k]; !ok {
				t.Errorf("%s.toml has %q, which en.toml does not", tag, k)
			}
		}
	}
}

// Every message the code asks for by a literal key is in en.toml, so none is
// printed as its bare key.
func TestEveryKeyTheCodeUsesIsInTheCatalogue(t *testing.T) {
	en := catalogueKeys(t, "en")
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			var name string
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				name = fn.Sel.Name
			case *ast.Ident:
				name = fn.Name
			}
			if name != "T" && name != "N" && name != "newUsageError" {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				k, _ := strconv.Unquote(lit.Value)
				used[k] = true
			}
			return true
		})
	}
	for _, s := range []string{"closed", "connecting", "connected", "reconnecting", "failed", "stopped"} {
		used["state."+s] = true
	}
	if len(used) < 40 {
		t.Fatalf("found %d keys in the code; the scan no longer sees the calls", len(used))
	}
	var missing []string
	for k := range used {
		if _, ok := en[k]; !ok {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("keys used and not in en.toml: %v", missing)
	}
}

func TestMessagesRenderInEachLanguageWithPluralForms(t *testing.T) {
	en := newTranslator("en")
	if got := en.N("down.orphansLeft", 1); !strings.HasPrefix(got, "1 tunnel of this stack is") {
		t.Errorf("en one: %q", got)
	}
	if got := en.N("down.orphansLeft", 3); !strings.HasPrefix(got, "3 tunnels of this stack are") {
		t.Errorf("en other: %q", got)
	}
	if got := newTranslator("zh-TW").T("up.done", "Name", "shop"); got != "連線組 shop 已開啟" {
		t.Errorf("zh-TW: %q", got)
	}
	// ja-JP has no catalogue of its own and is ja, as go-i18n matches it.
	if got := newTranslator("ja-JP").T("ps.header.state"); got != "状態" {
		t.Errorf("ja-JP: %q", got)
	}
	// A language with no catalogue is English.
	if got := newTranslator("fr").T("ps.header.state"); got != "STATE" {
		t.Errorf("fr: %q", got)
	}
}
