package commands

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// walkVisible visits every command a user can see in help.
func walkVisible(c *cobra.Command, fn func(*cobra.Command)) {
	if c.Hidden {
		return
	}
	fn(c)
	for _, sub := range c.Commands() {
		walkVisible(sub, fn)
	}
}

// flagEnglish is the catalogue's English for a flag, resolved the way
// localizeFlag resolves it.
func flagEnglish(c *cobra.Command, name string) (string, bool) {
	if s, ok := helpText("en", helpKey(c)+".flag."+name, nil); ok {
		return s, true
	}
	return helpText("en", helpFlagPrefix+name, nil)
}

func TestEveryCommandAndFlagHasHelpInTheCatalogue(t *testing.T) {
	// A command added without a catalogue entry would show English under
	// --lang ja and nobody would notice. The code's own English must also equal
	// en.toml, so the two cannot drift.
	walkVisible(New(), func(c *cobra.Command) {
		s, ok := helpText("en", helpKey(c), nil)
		switch {
		case c.Short == "":
			t.Errorf("%q has no description", c.CommandPath())
		case !ok:
			t.Errorf("%q has no catalogue entry %s", c.CommandPath(), helpKey(c))
		case s != c.Short:
			t.Errorf("%q: code says %q, en.toml says %q", c.CommandPath(), c.Short, s)
		}
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			s, ok := flagEnglish(c, f.Name)
			switch {
			case !ok:
				t.Errorf("%q flag --%s has no catalogue entry", c.CommandPath(), f.Name)
			case s != f.Usage:
				t.Errorf("%q flag --%s: code says %q, en.toml says %q", c.CommandPath(), f.Name, f.Usage, s)
			}
		})
	})
}

func TestHelpIsShownInTheChosenLanguage(t *testing.T) {
	isolatedHome(t)
	for lang, want := range map[string][]string{
		"zh-TW": {"用法:", "可用的指令:", "管理本機設定", "全域旗標:", "顯示 config 的說明"},
		"ja":    {"使い方:", "使用できるコマンド:", "ローカル設定を管理", "グローバルフラグ:", "config のヘルプを表示"},
		"en":    {"Usage:", "Available Commands:", "Manage local state", "Global Flags:", "help for config"},
	} {
		out, err := runCmd(t, "--lang", lang, "config", "--help")
		if err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("--lang %s: help lacks %q:\n%s", lang, w, out)
			}
		}
	}
}

func TestHelpFollowsTheSavedLanguage(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "lang", "ja"); err != nil {
		t.Fatal(err)
	}
	out, err := runCmd(t, "ps", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "実行中のトンネルを一覧表示") || strings.Contains(out, "List running tunnels") {
		t.Errorf("saved language ja not applied to help:\n%s", out)
	}
}

func TestEveryHelpKeyIsTranslated(t *testing.T) {
	// CD-065 checks keys across catalogues; this checks the keys the help
	// machinery actually asks for are among them.
	walkVisible(New(), func(c *cobra.Command) {
		for _, lang := range []string{"zh-TW", "ja"} {
			if i18n.Localize(lang, helpKey(c)) == c.Short && !strings.Contains(c.Short, "|") {
				t.Errorf("%s: %q is not translated", lang, c.CommandPath())
			}
		}
	})
}

func TestEveryMessageKeyTheCodeUsesIsInTheCatalogue(t *testing.T) {
	// A tr("...") whose key is not in en.toml prints the key itself, which is
	// how a typo ships. Scan the sources for the keys they ask for.
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`\b(?:tr|wrap)\("([A-Za-z0-9.]+)"`)
	reHeader := regexp.MustCompile(`"(table\.[a-z]+)"`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			keys = append(keys, m[1])
		}
		for _, m := range reHeader.FindAllStringSubmatch(string(src), -1) {
			keys = append(keys, m[1])
		}
		for _, k := range keys {
			if i18n.Localize("en", k) == k {
				t.Errorf("%s asks for %q, which en.toml does not define", f, k)
			}
		}
	}
}

func TestTablesAndStatusesFollowTheLanguage(t *testing.T) {
	isolatedHome(t)
	if _, err := runCmd(t, "config", "connection", "add", "myapp", "--app", "myapp", "--service-port", "3000"); err != nil {
		t.Fatal(err)
	}
	out, err := runCmd(t, "--lang", "zh-TW", "config", "connection", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "名稱") || strings.Contains(out, "NAME") {
		t.Errorf("header not localized:\n%s", out)
	}
	// Columns stay aligned: the rule under a wide-character header is as wide
	// as the header, not as many characters as it has runes.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if got, want := cellWidth(strings.Fields(lines[1])[0]), cellWidth("名稱"); got != want {
		t.Errorf("rule width %d, header width %d", got, want)
	}
}

func TestStoreErrorsAreSaidInTheDisplayLanguage(t *testing.T) {
	isolatedHome(t)
	add := []string{"config", "server", "add", "work", "--host", "h"}
	if _, err := runCmd(t, add...); err != nil {
		t.Fatal(err)
	}
	_, err := runCmd(t, append([]string{"--lang", "ja"}, add...)...)
	if err == nil || !strings.Contains(err.Error(), "すでにあります") || strings.Contains(err.Error(), "config:") {
		t.Errorf("duplicate server error = %v", err)
	}
	_, err = runCmd(t, "config", "server", "use", "absent")
	if err == nil || !strings.Contains(err.Error(), "no server named") {
		t.Errorf("unknown server error = %v", err)
	}
}

func TestNoFlagIsNamedProject(t *testing.T) {
	// GLOSSARY.md §1: project is reserved for the server's organisations and
	// projects. The two config layers are chosen with --global and --local
	// (CD-093) on every command that chooses one, `remote allow|disallow`
	// included (RM-050).
	root := New()
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if strings.Contains(strings.ToLower(f.Name), "project") {
				t.Errorf("%s has a flag --%s", c.CommandPath(), f.Name)
			}
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}

func TestEveryCatalogueKeyHasAUse(t *testing.T) {
	// The other direction from the tests above: a key nothing asks for is a
	// sentence kept in three languages for no reader, and a sign that the
	// catalogue has stopped describing the CLI. A key is used when the help of
	// a command or flag resolves to it, or when the CLI's code names it.
	used := map[string]bool{
		// The CD-064 fixture: a key with no translation on purpose, so the
		// per-message fallback has something to fall back from (en_keys.go).
		"catalog.draft": true,
	}
	root := New()
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		used[helpKey(c)] = true
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			// localizeFlag prefers the command's own key, so a shared one
			// is used only where no command-specific key exists.
			own := helpKey(c) + ".flag." + f.Name
			if _, ok := helpText("en", own, nil); ok {
				used[own] = true
			} else {
				used[helpFlagPrefix+f.Name] = true
			}
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	for _, dir := range []string{"../../cli", "../../../cmd/qalum"} {
		for _, k := range stringLiterals(t, dir) {
			used[k] = true
		}
	}
	for _, k := range i18n.Keys() {
		if !used[k] {
			t.Errorf("%s: no command, flag or code uses it; delete it from every catalogue and en_keys.go", k)
		}
	}
}

var templateKey = regexp.MustCompile(`\{\{T "([A-Za-z0-9.]+)"`)

// stringLiterals is every string literal in the non-test Go files under dir.
// Parsed rather than grepped, so a key named only in a comment is not a use.
func stringLiterals(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			filepath.Base(path) == "en_keys.go" {
			return err
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					out = append(out, s)
					// A help template names its keys inside the literal.
					for _, m := range templateKey.FindAllStringSubmatch(s, -1) {
						out = append(out, m[1])
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFlagDefaultsAreNotLeftInEnglish(t *testing.T) {
	// pflag writes "(default true)" itself; the word has to follow the language.
	isolatedHome(t)
	out, err := runCmd(t, "--lang", "zh-TW", "config", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "(default") || !strings.Contains(out, "(預設值 true)") {
		t.Errorf("default suffix not localized:\n%s", out)
	}
}
