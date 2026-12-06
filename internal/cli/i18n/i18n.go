// Package i18n wraps nicksnyder/go-i18n/v2 for the CLI. It embeds the message
// catalogues as TOML (CD-063) and resolves the display language per CD-060.
//
// Message keys follow <area>.<command>.<detail> (CD-062), e.g.
// connection.add.missingPort. Keys are the stable identifier; English text is
// not (CD-062 forbids using English as the lookup key). Per-message fallback
// to the default language is provided by go-i18n/v2's Localizer (CD-064).
package i18n

import (
	"embed"
	"fmt"
	"os"
	"strings"

	goi18n "github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/pelletier/go-toml/v2"
	"golang.org/x/text/language"
)

//go:embed locales/*.toml
var localeFS embed.FS

var bundle *goi18n.Bundle

// available maps tag → loaded bool, used for CI drift check (CD-065).
var available = map[string]bool{}

func init() {
	bundle = goi18n.NewBundle(language.English)
	// Register the TOML unmarshaler so .toml catalogues can be loaded (CD-063).
	bundle.RegisterUnmarshalFunc("toml", toml.Unmarshal)
	// en is the fallback default (CD-064); load it first.
	for _, tag := range []string{"en", "zh-TW", "ja"} {
		if err := loadLocale(tag); err != nil {
			panic(fmt.Sprintf("i18n: load %s: %v", tag, err))
		}
		available[tag] = true
	}
}

func loadLocale(tag string) error {
	data, err := localeFS.ReadFile("locales/" + tag + ".toml")
	if err != nil {
		return err
	}
	_, err = bundle.ParseMessageFileBytes(data, tag+".toml")
	return err
}

// Resolve returns the language tag in CD-060 order:
//
// --lang > QALUM_LANG > config.language > system locale > en
func Resolve(flag, configLang string) string {
	if flag != "" {
		return flag
	}
	if v := os.Getenv("QALUM_LANG"); v != "" {
		return v
	}
	if configLang != "" {
		return configLang
	}
	if sys := systemLocale(); sys != "" {
		return sys
	}
	return "en"
}

func systemLocale() string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(key); v != "" {
			return normalizeLocale(v)
		}
	}
	return ""
}

func normalizeLocale(v string) string {
	v = strings.SplitN(v, ".", 2)[0]
	v = strings.ReplaceAll(v, "_", "-")
	if _, err := language.Parse(v); err != nil {
		return ""
	}
	return v
}

// Localize returns the translation for id in lang with optional template data.
// CD-064: a missing id for a non-en language falls back to en for that
// individual message (go-i18n/v2 does this when the id is absent from the
// requested language's catalogue but present in the default).
func Localize(lang, id string, data ...any) string {
	tag := lang
	if tag == "" {
		tag = "en"
	}
	loc := goi18n.NewLocalizer(bundle, tag)
	cfg := &goi18n.LocalizeConfig{MessageID: id}
	if len(data) > 0 {
		if m, ok := data[0].(map[string]interface{}); ok {
			cfg.TemplateData = m
		}
	}
	msg, err := loc.Localize(cfg)
	if err != nil {
		// Fall back to en for this single message (CD-064).
		enLoc := goi18n.NewLocalizer(bundle, "en")
		msg, err = enLoc.Localize(cfg)
		if err != nil {
			return id
		}
	}
	return msg
}

// Catalogue returns the catalogue tag (en, zh-TW or ja) Localize renders lang
// in, matched the way go-i18n matches it: ja-JP is ja, and a language with no
// catalogue, or none at all, is en.
func Catalogue(lang string) string {
	tags := bundle.LanguageTags()
	var want []language.Tag
	if t, _, err := language.ParseAcceptLanguage(lang); err == nil {
		want = t
	}
	_, i, _ := language.NewMatcher(tags).Match(want...)
	return tags[i].String()
}

// Keys returns the authoritative message ids in en.toml order (CD-065 source).
func Keys() []string { return enKeys }

// Catalogues returns the tags we embed, for the drift check.
func Catalogues() []string { return []string{"en", "zh-TW", "ja"} }

// Supported reports whether a language tag has a catalogue. `config lang`
// checks before saving: a tag with no catalogue would be accepted, written,
// and then silently fall back to English on every message.
func Supported(tag string) bool {
	for _, c := range Catalogues() {
		if c == tag {
			return true
		}
	}
	return false
}

// SupportedTags lists the catalogues, for error messages that name the
// choices rather than leaving the user to guess.
func SupportedTags() []string { return Catalogues() }

// display is the language this process renders prose in. The command layer
// sets it once the language is resolved; packages below it, which cannot see a
// cobra.Command, read it through T. Unset means English, which is also what
// every test of those packages gets, so their assertions do not depend on the
// machine they run on.
var display string

// SetDisplay records the language T renders in.
func SetDisplay(lang string) { display = lang }

// T renders a message in the display language. Pairs are name, value, ... and
// fill the {{.Name}} placeholders of the message.
func T(id string, pairs ...any) string {
	data := map[string]any{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if name, ok := pairs[i].(string); ok {
			data[name] = pairs[i+1]
		}
	}
	return Localize(display, id, data)
}
