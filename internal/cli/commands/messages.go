package commands

import (
	"fmt"

	"github.com/developers-homelab/qalum/internal/cli/i18n"
)

// tr renders a catalogue message in the display language. Pairs are
// name, value, name, value ... and fill the {{.Name}} placeholders.
//
// Everything a person reads from a command goes through here or through
// i18n.Localize, so that --lang and `config lang` change all of it and not a
// handful of sentences. Machine output (--json, NDJSON events, wire fields)
// does not: those are contracts, not prose.
func tr(key string, pairs ...any) string {
	data := map[string]any{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if name, ok := pairs[i].(string); ok {
			data[name] = pairs[i+1]
		}
	}
	return i18n.Localize(displayLang(), key, data)
}

// wrap prefixes err with a catalogue message, keeping it unwrappable. It is
// the localized form of fmt.Errorf("load config: %w", err): the fixed prefix
// is prose the user reads, the wrapped error underneath is whatever the lower
// layer reported and stays as it was.
func wrap(key string, err error, pairs ...any) error {
	return fmt.Errorf("%s: %w", tr(key, pairs...), err)
}

// quoted is a name as it appears inside a sentence, the way %q rendered it
// before the sentence moved into the catalogue.
func quoted(s string) string { return fmt.Sprintf("%q", s) }
