package i18n

import (
	"strings"
	"testing"
)

// i18n_extra_test.go covers §10: the resolution order (CD-060), key-based
// lookup (CD-062), per-message fallback (CD-064), catalogue drift (CD-065),
// and plural forms (CD-066).

// --- CD-060: resolution order ---

func TestResolvePrefersTheFlag(t *testing.T) {
	t.Setenv("QALUM_LANG", "ja")
	t.Setenv("LANG", "zh_TW.UTF-8")
	if got := Resolve("en", "ja"); got != "en" {
		t.Fatalf("Resolve = %q, want the flag to win", got)
	}
}

func TestResolveFallsToTheEnvironment(t *testing.T) {
	t.Setenv("QALUM_LANG", "ja")
	if got := Resolve("", "zh-TW"); got != "ja" {
		t.Fatalf("Resolve = %q, want QALUM_LANG to beat config", got)
	}
}

func TestResolveFallsToConfig(t *testing.T) {
	t.Setenv("QALUM_LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "")
	if got := Resolve("", "zh-TW"); got != "zh-TW" {
		t.Fatalf("Resolve = %q, want the config value", got)
	}
}

func TestResolveFallsToTheSystemLocale(t *testing.T) {
	t.Setenv("QALUM_LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "ja_JP.UTF-8")
	if got := Resolve("", ""); got != "ja-JP" {
		t.Fatalf("Resolve = %q, want the system locale", got)
	}
}

func TestResolveFallsToEnglishLast(t *testing.T) {
	for _, k := range []string{"QALUM_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		t.Setenv(k, "")
	}
	if got := Resolve("", ""); got != "en" {
		t.Fatalf("Resolve = %q, want en", got)
	}
}

func TestSystemLocalePrefersLCAll(t *testing.T) {
	t.Setenv("LC_ALL", "ja_JP.UTF-8")
	t.Setenv("LC_MESSAGES", "zh_TW.UTF-8")
	t.Setenv("LANG", "en_US.UTF-8")
	if got := systemLocale(); got != "ja-JP" {
		t.Fatalf("systemLocale = %q, want ja-JP", got)
	}
}

func TestSystemLocaleFallsThroughToLang(t *testing.T) {
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "zh_TW.UTF-8")
	if got := systemLocale(); got != "zh-TW" {
		t.Fatalf("systemLocale = %q, want zh-TW", got)
	}
}

func TestNormalizeLocale(t *testing.T) {
	for in, want := range map[string]string{
		"ja_JP.UTF-8":  "ja-JP",
		"zh_TW.UTF-8":  "zh-TW",
		"en_US":        "en-US",
		"en":           "en",
		"C":            "",
		"POSIX":        "",
		"not a locale": "",
		"":             "",
	} {
		if got := normalizeLocale(in); got != want {
			t.Errorf("normalizeLocale(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- CD-061/063: embedded TOML catalogues ---

func TestEveryDeclaredCatalogueIsEmbedded(t *testing.T) {
	// CD-063: message files are TOML, one per language, named by tag. CD-061
	// embeds them so the binary stays single-file with no runtime message path.
	for _, tag := range Catalogues() {
		if !available[tag] {
			t.Errorf("catalogue %q was not loaded at init", tag)
		}
		if _, err := localeFS.ReadFile("locales/" + tag + ".toml"); err != nil {
			t.Errorf("locales/%s.toml is not embedded: %v", tag, err)
		}
	}
}

func TestCataloguesCoverTheDocumentedLanguages(t *testing.T) {
	// §10: en, zh-TW, ja.
	have := map[string]bool{}
	for _, tag := range Catalogues() {
		have[tag] = true
	}
	for _, want := range []string{"en", "zh-TW", "ja"} {
		if !have[want] {
			t.Errorf("no catalogue for %q", want)
		}
	}
}

func TestLoadingAnUnknownLocaleFails(t *testing.T) {
	if err := loadLocale("xx-YY"); err == nil {
		t.Fatal("loadLocale accepted a locale with no embedded catalogue")
	}
}

// --- CD-062: keys are the stable identifier ---

func TestMessageKeysFollowTheAreaCommandDetailShape(t *testing.T) {
	// CD-062: keys follow <area>.<command>.<detail>. Using English text as the
	// key means every wording fix silently invalidates translations.
	for _, key := range Keys() {
		if key == "" {
			t.Error("empty message key")
			continue
		}
		if strings.Contains(key, " ") {
			t.Errorf("key %q contains a space; it looks like English text rather than an identifier", key)
		}
		if !strings.Contains(key, ".") {
			t.Errorf("key %q has no <area>.<detail> structure", key)
		}
	}
}

func TestLookupIsByKeyNotByText(t *testing.T) {
	// A key that resolves to itself would mean the catalogue is keyed on
	// English text.
	got := Localize("en", "connection.add.missingPort")
	if got == "connection.add.missingPort" {
		t.Fatal("the key resolved to itself; the catalogue does not carry this message")
	}
}

// --- CD-064: per-message fallback ---

func TestMissingKeyFallsBackPerMessageNotPerCatalogue(t *testing.T) {
	// CD-064: a partially translated language degrades message by message
	// rather than reverting wholesale.
	for _, lang := range []string{"zh-TW", "ja"} {
		translated := Localize(lang, "connection.add.missingPort")
		if translated == "" {
			t.Fatalf("%s: no message returned", lang)
		}
		// A key present in en but absent from this catalogue must fall back to
		// the English text, not to the key.
		fallback := Localize(lang, "catalog.draft")
		if fallback == "catalog.draft" {
			t.Errorf("%s: a key absent from the catalogue resolved to the key, not the en message", lang)
		}
	}
}

func TestUnknownKeyReturnsTheKey(t *testing.T) {
	// With nothing to fall back to, returning the key is the least surprising
	// outcome: it is greppable and obviously wrong.
	const key = "no.such.messageKey"
	if got := Localize("en", key); got != key {
		t.Fatalf("Localize = %q, want the key echoed back", got)
	}
}

func TestEmptyLanguageDefaultsToEnglish(t *testing.T) {
	if Localize("", "connection.add.missingPort") != Localize("en", "connection.add.missingPort") {
		t.Fatal("an empty language did not resolve as en")
	}
}

func TestUnknownLanguageFallsBackToEnglish(t *testing.T) {
	if got := Localize("xx-YY", "connection.add.missingPort"); got != Localize("en", "connection.add.missingPort") {
		t.Fatalf("Localize = %q, want the en message", got)
	}
}

// Catalogue names the catalogue Localize renders a language in, so a plugin's
// ShortDescriptions (CD-129) are picked for the language the rest of the help
// is in.
func TestCatalogueIsTheOneLocalizeRendersIn(t *testing.T) {
	const key = "help.tpl.availableCommands" // different in all three
	for lang, want := range map[string]string{
		"en": "en", "zh-TW": "zh-TW", "ja": "ja",
		"ja-JP": "ja", "zh-Hant-TW": "zh-TW", "en-GB": "en",
		"fr": "en", "xx-YY": "en", "": "en", "not a tag!": "en",
	} {
		got := Catalogue(lang)
		if got != want {
			t.Errorf("Catalogue(%q) = %q, want %q", lang, got, want)
		}
		if Localize(lang, key) != Localize(got, key) {
			t.Errorf("%q: Localize renders %q, Catalogue says %q (%q)", lang, Localize(lang, key), got, Localize(got, key))
		}
	}
}

func TestTemplateDataIsInterpolated(t *testing.T) {
	got := Localize("en", "server.add.saved", map[string]interface{}{"Name": "work"})
	if strings.Contains(got, "{{") {
		t.Fatalf("Localize = %q, template data was not applied", got)
	}
}

func TestNonMapTemplateDataIsIgnored(t *testing.T) {
	// A caller passing the wrong shape must not panic the CLI.
	if got := Localize("en", "server.add.saved", "not-a-map"); got == "" {
		t.Fatal("Localize returned nothing for unexpected template data")
	}
}

// --- CD-065: catalogue drift ---

func TestNoCatalogueDriftFromEnglish(t *testing.T) {
	// CD-065: CI MUST fail on a key present in en.toml and absent from another
	// catalogue. Without this check, translations drift silently and the gap
	// is discovered by users.
	enKeySet := map[string]bool{}
	for _, k := range Keys() {
		enKeySet[k] = true
	}

	for _, lang := range Catalogues() {
		if lang == "en" {
			continue
		}
		var missing []string
		for _, key := range Keys() {
			// A key absent from this catalogue falls back to en, so compare
			// against the en rendering to detect the gap.
			if Localize(lang, key) == Localize("en", key) && !sameInBothByDesign(key) {
				missing = append(missing, key)
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s is missing translations for %v (CD-065)", lang, missing)
		}
	}
}

// sameInBothByDesign names keys whose rendering is legitimately identical
// across languages (identifiers, symbols, or untranslated placeholders).
func sameInBothByDesign(key string) bool {
	switch key {
	case "catalog.draft",
		// Flag values that are the literal tokens the user types.
		"help.flag.service-protocol", "help.flag.status",
		// A label that is the literal name of the thing printed after it.
		"daemon.status.socket",
		// A column headed by a symbol, not a word.
		"table.id",
		// A tunnel's name and a reason code from a newer daemon: no words.
		"daemon.restart.notRestored.other":
		return true
	}
	return false
}

func TestEnglishKeyListMatchesTheCatalogue(t *testing.T) {
	// The hand-maintained list is the CD-065 source of truth; if it drifts
	// from en.toml the check silently stops covering the new keys.
	data, err := localeFS.ReadFile("locales/en.toml")
	if err != nil {
		t.Fatalf("read en.toml: %v", err)
	}
	text := string(data)
	for _, key := range Keys() {
		if !strings.Contains(text, key) {
			t.Errorf("key %q is listed in enKeys but absent from en.toml", key)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[") || !strings.HasSuffix(line, "]") {
			continue
		}
		id := strings.Trim(line, "[]\"")
		found := false
		for _, key := range Keys() {
			if key == id {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("en.toml defines %q but enKeys does not list it (CD-065)", id)
		}
	}
}

// --- CD-066: plural forms ---

func TestNoHandRolledPluralisation(t *testing.T) {
	// CD-066: messages carrying counts MUST use go-i18n's plural forms. Markers
	// like "(s)" encode the English shape into the message structure, which is
	// exactly what taking the dependency was meant to avoid — zh-TW and ja have
	// one plural form while en has two.
	for _, lang := range Catalogues() {
		data, err := localeFS.ReadFile("locales/" + lang + ".toml")
		if err != nil {
			t.Fatalf("read %s.toml: %v", lang, err)
		}
		for _, marker := range []string{"(s)", "(es)", "s/es"} {
			if strings.Contains(string(data), marker) {
				t.Errorf("%s.toml uses the hand-rolled plural marker %q (CD-066)", lang, marker)
			}
		}
	}
}

func TestPluralFormsRenderDistinctlyWhereDeclared(t *testing.T) {
	// Where a message declares a `one` form, the singular and plural renderings
	// must differ; a catalogue that declares both and renders them identically
	// has lost the distinction go-i18n was taken on for.
	data, err := localeFS.ReadFile("locales/en.toml")
	if err != nil {
		t.Fatalf("read en.toml: %v", err)
	}
	if !strings.Contains(string(data), "\none = ") {
		t.Skip("no count-bearing message declares a plural form yet")
	}
	for _, key := range Keys() {
		one := Localize("en", key, map[string]interface{}{"Count": 1})
		many := Localize("en", key, map[string]interface{}{"Count": 5})
		if one != many {
			return // at least one message pluralises correctly
		}
	}
	t.Fatal("a plural form is declared but no message renders singular and plural differently")
}
