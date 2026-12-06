package main

import (
	"embed"
	"fmt"
	"strings"

	goi18n "github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/pelletier/go-toml/v2"
	"golang.org/x/text/language"
)

// The plugin's own message catalogues, in the CLI's form (CD-061 … CD-066):
// go-i18n, TOML per language tag, keys `<area>.<detail>`, a missing key falls
// back to English for that message alone. They are the plugin's own because
// internal/cli/i18n holds the CLI's catalogues; this program shares no package
// with the CLI (ST-034) and its messages are not the CLI's.

//go:embed locales/*.toml
var localeFS embed.FS

// catalogues are the languages the plugin speaks, as the CLI does.
var catalogues = []string{"en", "zh-TW", "ja"}

var bundle = loadBundle()

func loadBundle() *goi18n.Bundle {
	b := goi18n.NewBundle(language.English)
	b.RegisterUnmarshalFunc("toml", toml.Unmarshal)
	for _, tag := range catalogues {
		data, err := localeFS.ReadFile("locales/" + tag + ".toml")
		if err != nil {
			panic(fmt.Sprintf("i18n: %s: %v", tag, err))
		}
		if _, err := b.ParseMessageFileBytes(data, tag+".toml"); err != nil {
			panic(fmt.Sprintf("i18n: %s: %v", tag, err))
		}
	}
	return b
}

// resolveLang is CD-060's order for a plugin (ST-033): --lang, QALUM_LANG,
// the user config's language as `GET /info` reports it, the system locale, en.
func resolveLang(flag string, getenv func(string) string, saved string) string {
	if flag != "" {
		return flag
	}
	if v := getenv("QALUM_LANG"); v != "" {
		return v
	}
	if saved != "" {
		return saved
	}
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := getenv(key); v != "" {
			v = strings.ReplaceAll(strings.SplitN(v, ".", 2)[0], "_", "-")
			if _, err := language.Parse(v); err == nil {
				return v
			}
			break
		}
	}
	return "en"
}

// translator renders messages in one language.
type translator struct {
	lang string
	loc  *goi18n.Localizer
	en   *goi18n.Localizer
}

func newTranslator(lang string) *translator {
	if lang == "" {
		lang = "en"
	}
	return &translator{lang: lang, loc: goi18n.NewLocalizer(bundle, lang), en: goi18n.NewLocalizer(bundle, "en")}
}

// T renders id; pairs are name, value, … for the {{.Name}} placeholders.
func (t *translator) T(id string, pairs ...any) string {
	return t.render(&goi18n.LocalizeConfig{MessageID: id, TemplateData: templateData(pairs)})
}

// N renders a message with plural forms for count (CD-066); count is also
// {{.Count}}.
func (t *translator) N(id string, count int, pairs ...any) string {
	data := templateData(pairs)
	data["Count"] = count
	return t.render(&goi18n.LocalizeConfig{MessageID: id, TemplateData: data, PluralCount: count})
}

func (t *translator) render(cfg *goi18n.LocalizeConfig) string {
	if msg, err := t.loc.Localize(cfg); err == nil {
		return msg
	}
	if msg, err := t.en.Localize(cfg); err == nil {
		return msg
	}
	return cfg.MessageID
}

func templateData(pairs []any) map[string]any {
	data := map[string]any{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if name, ok := pairs[i].(string); ok {
			data[name] = pairs[i+1]
		}
	}
	return data
}
