package conformance

import (
	"path/filepath"
	"strings"
	"testing"
)

// glossary_test.go keeps the terms docs/GLOSSARY.md rules out from
// coming back: each one in its 「不用」 column, wherever the glossary applies
// (§0) -- the specs, the user and API docs, and what the CLI and the console
// say in all three languages. The CHANGELOG is left out: its migration notes
// quote the old wording on purpose. So are the PLANs, which the glossary does
// not rewrite.

// forbiddenTerms are the 「不用」 entries of GLOSSARY.md §2 and §3 that can
// be matched as text. Two need words around them and stay with review: 「本機
// 設定」 (「管理本機設定」 is this machine's state, §6) and 「應用程式」 (an
// OAuth2 application, §6).
var forbiddenTerms = []string{
	"專案層", "專案設定", "project config", "プロジェクト設定", "本機層", "專案目錄", "專案根目錄",
	"全域設定", "你自己的設定",
	"隧道", "控制台", "密鑰", "證書", "配置", "域名", "審計",
	// 「憑證」 is a TLS certificate. These say it of a device key or an API key,
	// which is 金鑰 (2026-11-23); 「憑證」 alone stays allowed.
	"我的憑證", "已儲存的憑證", "通道憑證", "撤銷憑證", "兩種憑證",
}

// glossaryScope is where the glossary applies, relative to the repository.
var glossaryScope = []string{
	"docs/design/DESIGN.*.md",
	"docs/design/CONFORMANCE-CHECKLIST.md",
	"docs/design/QALUM-Edge-Proxy-Specification-v0.1.md",
	"docs/cli/*.md",
	"docs/server/*.md",
	"docs/api/*.yaml",
	"README.md",
	"internal/cli/i18n/locales/*.toml",
	"web/console/src/locales/*.ts",
}

func TestTheGlossaryListsEveryForbiddenTerm(t *testing.T) {
	// The list above is the glossary's, not a second one: a term dropped
	// from GLOSSARY.md has to be dropped here too, and the other way round.
	g := readFile(t, filepath.Join(repoRoot(t), "docs", "GLOSSARY.md"))
	for _, term := range forbiddenTerms {
		if !strings.Contains(g, term) {
			t.Errorf("%q is not in GLOSSARY.md", term)
		}
	}
}

func TestNoForbiddenTermIsUsedWhereTheGlossaryApplies(t *testing.T) {
	root := repoRoot(t)
	files := 0
	for _, pattern := range glossaryScope {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) == 0 {
			t.Errorf("%s matches no file", pattern)
		}
		for _, p := range matches {
			files++
			rel, _ := filepath.Rel(root, p)
			for i, line := range strings.Split(readFile(t, p), "\n") {
				for _, term := range forbiddenTerms {
					if strings.Contains(strings.ToLower(line), strings.ToLower(term)) {
						t.Errorf("%s:%d uses %q (GLOSSARY.md): %s", filepath.ToSlash(rel), i+1, term, strings.TrimSpace(line))
					}
				}
			}
		}
	}
	if files < 20 {
		t.Fatalf("scanned %d files; the scope no longer finds the documents", files)
	}
}
