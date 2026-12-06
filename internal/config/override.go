// Configuration sources and precedence (CFG-005 … CFG-014).
//
// The file is the base; the environment overrides it per key; the command line
// overrides both. Every name is derived from the `yaml` struct tags by
// reflection rather than from a table of aliases, because a table drifts from
// the schema and the drift surfaces as a key that is settable from one source
// and not another (CFG-006).
package config

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

// envSep separates path segments. Two underscores, so that a segment may
// itself contain one (ADMIN_LISTEN) without ambiguity (CFG-007).
const envSep = "__"

// EnvPrefix is the namespace the Server owns in the environment (CFG-007). The
// separator is used for the prefix too, so the namespace is disjoint from the
// rest of QALUM_* by the prefix alone. Distinguishing them any other way —
// by testing for a separator somewhere in the name — leaves the single
// underscore spelling of a real key matching nothing and being ignored in
// silence, which is the outcome CFG-012 exists to rule out.
const EnvPrefix = "QALUM" + envSep

// Source identifies where an override came from, for the CFG-014 log.
type Source string

const (
	SourceFile Source = "file"
	SourceEnv  Source = "environment"
	SourceCLI  Source = "command line"
)

// Applied records that an override changed a key. It deliberately carries no
// value: the keys most likely to be overridden are the secret-bearing ones,
// so logging values would defeat moving them out of the file (CFG-014).
type Applied struct {
	Path   string // dotted key path, e.g. "server.adminListen"
	Name   string // the name the operator actually wrote
	Source Source
}

// Override is one requested key change, already parsed out of its source.
type Override struct {
	Name   string   // as written by the operator, for error messages
	Segs   []string // path segments, in the source's own spelling
	Value  string
	Source Source
	// envSpelling is true when Segs are environment-style (UPPER_SNAKE) and
	// false when they are file keys as written on the command line.
	envSpelling bool
}

// envSegment renders one file key as its environment segment: upper case, with
// an underscore inserted where a lower-case letter is followed by an upper-case
// one (CFG-007). "adminListen" becomes ADMIN_LISTEN, "clientID" becomes
// CLIENT_ID and "redirectURL" becomes REDIRECT_URL — the run of capitals in an
// initialism stays together, which a naive per-capital split would break.
func envSegment(key string) string {
	var b strings.Builder
	runes := []rune(key)
	for i, r := range runes {
		if i > 0 && r >= 'A' && r <= 'Z' {
			prev := runes[i-1]
			if prev >= 'a' && prev <= 'z' || prev >= '0' && prev <= '9' {
				b.WriteByte('_')
			}
		}
		b.WriteRune(r)
	}
	return strings.ToUpper(b.String())
}

// EnvName renders a dotted key path as its environment variable name. Exposed
// so documentation and error messages agree with the binder rather than
// restating the rule.
func EnvName(path string) string {
	segs := strings.Split(path, ".")
	out := make([]string, len(segs))
	for i, s := range segs {
		out[i] = envSegment(s)
	}
	return EnvPrefix + strings.Join(out, envSep)
}

// yamlKey returns the field's configuration key, or "" when the field is not
// part of the schema.
func yamlKey(f reflect.StructField) string {
	tag, ok := f.Tag.Lookup("yaml")
	if !ok {
		return ""
	}
	name := strings.Split(tag, ",")[0]
	if name == "" || name == "-" {
		return ""
	}
	return name
}

// Keys lists every settable key path in the schema, sorted. Used by the
// unknown-key error to suggest a real name and by the documentation test that
// keeps the reference tables honest.
func Keys() []string {
	var out []string
	collectKeys(reflect.TypeOf(Config{}), "", &out, 0)
	sort.Strings(out)
	return out
}

func collectKeys(t reflect.Type, prefix string, out *[]string, depth int) {
	if depth > 8 {
		return
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		if t == reflect.TypeOf(time.Time{}) {
			*out = append(*out, prefix)
			return
		}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			key := yamlKey(f)
			if key == "" {
				continue
			}
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			collectKeys(f.Type, path, out, depth+1)
		}
	case reflect.Slice:
		if isLeafKind(t.Elem()) {
			*out = append(*out, prefix) // whole-list replacement (CFG-009)
			return
		}
		collectKeys(t.Elem(), prefix+".<n>", out, depth+1)
	case reflect.Map:
		// CFG-011: file-only, so it is not a settable override key.
	default:
		*out = append(*out, prefix)
	}
}

// isLeafKind reports whether a type is set from a single string value.
func isLeafKind(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

// Apply merges overrides into cfg, in the order given, and reports what
// changed. An override naming a key the schema does not define is an error
// (CFG-012) — ignoring it is what lets a typo produce a server that starts and
// silently disregards the operator.
func Apply(cfg *Config, overrides []Override) ([]Applied, error) {
	var applied []Applied
	for _, o := range overrides {
		path, err := setPath(reflect.ValueOf(cfg).Elem(), o.Segs, o.Value, o.envSpelling)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", o.Source, o.Name, err)
		}
		applied = append(applied, Applied{Path: path, Name: o.Name, Source: o.Source})
	}
	return applied, nil
}

// setPath walks segs from v and assigns raw at the leaf, returning the
// canonical dotted key path it resolved to.
func setPath(v reflect.Value, segs []string, raw string, envSpelling bool) (string, error) {
	var canonical []string
	for len(segs) > 0 {
		seg := segs[0]

		for v.Kind() == reflect.Pointer {
			if v.IsNil() {
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}

		switch v.Kind() {
		case reflect.Struct:
			f, key, ok := fieldFor(v, seg, envSpelling)
			if !ok {
				return "", unknownKeyError(strings.Join(canonical, "."), seg)
			}
			canonical = append(canonical, key)
			v, segs = f, segs[1:]

		case reflect.Slice:
			// A list of scalars is replaced whole and has no index segment
			// (CFG-009); reaching here with a segment left means the operator
			// indexed something that is not a list of objects.
			if isLeafKind(v.Type().Elem()) {
				form := "a comma-separated value"
				if ListSeparator(strings.Join(canonical, ".")) == "\n" {
					form = "one item per line"
				}
				return "", fmt.Errorf("%q is a list; set the whole list as %s, not element %q",
					strings.Join(canonical, "."), form, seg)
			}
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 {
				return "", fmt.Errorf("%q is a list; expected a numeric index, got %q",
					strings.Join(canonical, "."), seg)
			}
			// CFG-010: an index at or beyond the length appends.
			if i >= v.Len() {
				grown := reflect.MakeSlice(v.Type(), i+1, i+1)
				reflect.Copy(grown, v)
				v.Set(grown)
			}
			canonical = append(canonical, seg)
			v, segs = v.Index(i), segs[1:]

		case reflect.Map:
			// CFG-011: map keys are operator-chosen text that the CFG-007
			// transformation cannot round-trip, so they stay file-only.
			return "", fmt.Errorf("%q holds free-form keys and can only be set in the configuration file (CFG-011)",
				strings.Join(canonical, "."))

		default:
			return "", fmt.Errorf("%q takes a value; it has no member %q",
				strings.Join(canonical, "."), seg)
		}
	}

	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		v = v.Elem()
	}
	path := strings.Join(canonical, ".")
	if v.Kind() == reflect.Struct || v.Kind() == reflect.Map {
		return "", fmt.Errorf("%q is a section, not a value; name one of its keys", path)
	}
	if err := setScalar(v, raw, ListSeparator(path)); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return path, nil
}

// fieldFor finds the struct field a segment names, in either spelling.
func fieldFor(v reflect.Value, seg string, envSpelling bool) (reflect.Value, string, bool) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		key := yamlKey(t.Field(i))
		if key == "" {
			continue
		}
		if envSpelling {
			if envSegment(key) == strings.ToUpper(seg) {
				return v.Field(i), key, true
			}
			continue
		}
		if key == seg {
			return v.Field(i), key, true
		}
	}
	return reflect.Value{}, "", false
}

// unknownKeyError names the offending key and, when one is close, suggests the
// key that was probably meant (CFG-012).
func unknownKeyError(prefix, seg string) error {
	want := seg
	if prefix != "" {
		want = prefix + "." + seg
	}
	if s := closestKey(want); s != "" {
		return fmt.Errorf("no such configuration key %q; did you mean %q (%s)?", want, s, EnvName(s))
	}
	return fmt.Errorf("no such configuration key %q", want)
}

// closestKey returns the schema key whose last segment is nearest the one that
// was written, ignoring case and underscores. A typo is the common case — the
// suggestion is worth most precisely when the name is misspelled rather than
// merely spelled in the wrong style — so this measures edit distance rather
// than only matching exactly.
func closestKey(want string) string {
	segs := strings.Split(want, ".")
	tail := normalizeKey(segs[len(segs)-1])
	if tail == "" {
		return ""
	}
	// A third of the name may differ, at least one character and at most three:
	// enough for a transposition or a dropped letter, tight enough that an
	// unrelated key is not offered as though it were meant.
	budget := len(tail) / 3
	if budget < 1 {
		budget = 1
	}
	if budget > 3 {
		budget = 3
	}
	best, bestDist := "", budget+1
	for _, k := range Keys() {
		ks := strings.Split(k, ".")
		d := editDistance(tail, normalizeKey(ks[len(ks)-1]))
		if d < bestDist {
			best, bestDist = k, d
		}
	}
	return best
}

// normalizeKey folds away the differences between the file, environment and
// command-line spellings of one segment.
func normalizeKey(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "_", ""))
}

// editDistance is Damerau-Levenshtein over two short key segments. Plain
// Levenshtein charges two edits for a transposition, which would put the most
// ordinary typo of all — HSOT for HOST — out of suggesting range.
func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	// Three rows: the one before last is what a transposition looks back at.
	prev2 := make([]int, len(br)+1)
	prev := make([]int, len(br)+1)
	cur := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, min(cur[j-1]+1, prev[j-1]+cost))
			if i > 1 && j > 1 && ar[i-1] == br[j-2] && ar[i-2] == br[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[len(br)]
}

// setScalar assigns raw to a leaf, using the one grammar of CFG-009. sep
// separates the items of a list (ListSeparator).
func setScalar(v reflect.Value, raw, sep string) error {
	if !v.CanSet() {
		return fmt.Errorf("not settable")
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(raw)
		return nil

	case reflect.Bool:
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("%q is not a boolean (want true or false)", raw)
		}
		v.SetBool(b)
		return nil

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v.Type() == reflect.TypeOf(time.Duration(0)) {
			d, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil {
				return fmt.Errorf("%q is not a duration (want 30s, 5m, 1h30m)", raw)
			}
			v.SetInt(int64(d))
			return nil
		}
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			return fmt.Errorf("%q is not a whole number", raw)
		}
		v.SetInt(n)
		return nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := ParseByteSize(raw)
		if err != nil {
			return err
		}
		v.SetUint(uint64(n))
		return nil

	case reflect.Slice:
		if !isLeafKind(v.Type().Elem()) {
			return fmt.Errorf("is a list of objects; address an element by index")
		}
		// CFG-009: a list override replaces the list rather than appending.
		parts := []string{}
		if strings.TrimSpace(raw) != "" {
			for _, p := range strings.Split(raw, sep) {
				parts = append(parts, strings.TrimSpace(p))
			}
		}
		out := reflect.MakeSlice(v.Type(), len(parts), len(parts))
		for i, p := range parts {
			if err := setScalar(out.Index(i), p, sep); err != nil {
				return err
			}
		}
		v.Set(out)
		return nil
	}
	return fmt.Errorf("unsupported configuration type %s", v.Kind())
}

// FromEnv collects overrides from an environment listing in os.Environ form.
// Only the Server's own namespace is considered: QALUM_SERVER_CONFIG
// selects the file rather than a key, and the CLI's own QALUM_TOKEN and
// QALUM_LANG are not this process's business (CFG-012).
func FromEnv(environ []string) []Override {
	var out []Override
	for _, kv := range environ {
		eq := strings.IndexByte(kv, '=')
		if eq < 0 {
			continue
		}
		name, val := kv[:eq], kv[eq+1:]
		if !strings.HasPrefix(name, EnvPrefix) {
			continue
		}
		rest := strings.TrimPrefix(name, EnvPrefix)
		out = append(out, Override{
			Name:        name,
			Segs:        strings.Split(rest, envSep),
			Value:       val,
			Source:      SourceEnv,
			envSpelling: true,
		})
	}
	// os.Environ has no defined order; a deterministic one keeps the CFG-014
	// log and any error stable between runs.
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// FromArgs splits argv into configuration overrides and the remaining
// operational flags. A configuration override is --<dotted.path>=<value>; the
// dot is what tells the two namespaces apart, so no operational flag needs
// reserving (CFG-008).
func FromArgs(args []string) (overrides []Override, rest []string) {
	for _, a := range args {
		if a == "--" {
			rest = append(rest, a)
			continue
		}
		trimmed := strings.TrimLeft(a, "-")
		if len(a)-len(trimmed) == 0 || trimmed == "" {
			rest = append(rest, a)
			continue
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			rest = append(rest, a)
			continue
		}
		name, val := trimmed[:eq], trimmed[eq+1:]
		if !strings.Contains(name, ".") {
			rest = append(rest, a)
			continue
		}
		overrides = append(overrides, Override{
			Name:   a,
			Segs:   strings.Split(name, "."),
			Value:  val,
			Source: SourceCLI,
		})
	}
	return overrides, rest
}

// SuspectEnvNames reports variables that are outside the key namespace but
// spell a real key path once underscores are ignored — QALUM_SERVER_LISTEN
// for QALUM__SERVER__LISTEN. Such a name is almost certainly an override
// that was written with one underscore too few, and it would otherwise take
// effect nowhere and say nothing.
//
// It is a warning and not a failure: the name lies outside the namespace the
// Server declares, and refusing to start over a variable that is not ours is
// overreach. The match is exact against a real key, so a false positive would
// take a deliberately confusing name.
func SuspectEnvNames(environ []string) []string {
	index := map[string]string{}
	for _, k := range Keys() {
		index[normalizeKey(strings.ReplaceAll(k, ".", ""))] = k
	}
	var out []string
	for _, kv := range environ {
		eq := strings.IndexByte(kv, '=')
		if eq < 0 {
			continue
		}
		name := kv[:eq]
		if !strings.HasPrefix(name, "QALUM_") || strings.HasPrefix(name, EnvPrefix) {
			continue
		}
		key, ok := index[normalizeKey(strings.TrimPrefix(name, "QALUM_"))]
		if !ok {
			continue
		}
		out = append(out, fmt.Sprintf("%s is not a configuration key and was ignored; %s sets %s", name, EnvName(key), key))
	}
	sort.Strings(out)
	return out
}
