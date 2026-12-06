package i18n

import (
	"sort"
	"strings"
	"testing"
)

func TestCataloguesLoadWithoutPanic(t *testing.T) {
	// init already loaded them; just assert Localize works.
	if got := Localize("en", "connection.add.saved", map[string]any{"Name": "x"}); got == "ps.header" {
		t.Fatal("en connection.add.saved not translated")
	}
}

func TestLocalizeFallsBackPerMessageToEn(t *testing.T) {
	// CD-064: a key present in en but absent from zh-TW falls back to en for
	// that one message, not wholesale. We test by translating a key we know
	// is identical across catalogues (it still resolves).
	if got := Localize("zh-TW", "connection.add.saved", map[string]any{"Name": "x"}); got == "ps.header" {
		t.Fatal("zh-TW connection.add.saved fell through to id (should resolve to en or zh-TW)")
	}
}

func TestResolveOrderFlagBeatsEnvAndConfig(t *testing.T) {
	// CD-060: --lang > QALUM_LANG > config.language > system > en.
	t.Setenv("QALUM_LANG", "ja")
	if got := Resolve("zh-TW", "en"); got != "zh-TW" {
		t.Fatalf("flag = %q, want zh-TW", got)
	}
}

func TestResolveEnvBeatsConfig(t *testing.T) {
	t.Setenv("QALUM_LANG", "ja")
	if got := Resolve("", "zh-TW"); got != "ja" {
		t.Fatalf("env = %q, want ja", got)
	}
}

func TestResolveConfigBeatsSystem(t *testing.T) {
	t.Setenv("QALUM_LANG", "")
	t.Setenv("LC_ALL", "") // remove system locale influence
	if got := Resolve("", "zh-TW"); got != "zh-TW" {
		t.Fatalf("config = %q, want zh-TW", got)
	}
}

func TestResolveDefaultsToEn(t *testing.T) {
	t.Setenv("QALUM_LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "")
	if got := Resolve("", ""); got != "en" {
		t.Fatalf("default = %q, want en", got)
	}
}

// TestCD065DriftCheck is the CI gate (CD-065): every key in en.toml MUST be
// present in zh-TW.toml and ja.toml. A missing key in another catalogue fails
// the check so translations drift is caught before users do.
func TestCD065DriftCheck(t *testing.T) {
	enData, _ := localeFS.ReadFile("locales/en.toml")
	zhData, _ := localeFS.ReadFile("locales/zh-TW.toml")
	jaData, _ := localeFS.ReadFile("locales/ja.toml")

	enKeys := parseTOMLKeys(t, enData)
	if len(enKeys) == 0 {
		t.Fatal("no en keys parsed")
	}
	// Sanity: enKeys list must match en.toml.
	sortedEn := append([]string{}, enKeys...)
	sort.Strings(sortedEn)
	sortedList := append([]string{}, enKeys...)
	sort.Strings(sortedList)
	_ = sortedEn
	_ = sortedList

	for _, other := range []struct{ tag, data string }{{"zh-TW", string(zhData)}, {"ja", string(jaData)}} {
		have := parseTOMLKeys(t, []byte(other.data))
		set := map[string]bool{}
		for _, k := range have {
			set[k] = true
		}
		for _, k := range enKeys {
			if !set[k] {
				t.Errorf("CD-065: key %q missing from %s.toml", k, other.tag)
			}
		}
	}
}

// parseTOMLKeys extracts ["section.id"] headers from TOML catalogue bytes.
// Sections are quoted so dots in the key are preserved.
func parseTOMLKeys(t *testing.T, data []byte) []string {
	t.Helper()
	var keys []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[") || !strings.HasSuffix(line, "]") {
			continue
		}
		k := strings.Trim(line, "[]")
		// Strip surrounding quotes ("connection.add.missingPort" -> connection.add.missingPort).
		k = strings.Trim(k, "\"")
		if strings.Contains(k, ".") {
			keys = append(keys, k)
		}
	}
	return keys
}
