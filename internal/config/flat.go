package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// flat.go renders the configuration as the one flat key namespace CFG-006
// defines -- `domains.0.host`, `console.pollInterval` -- for the setting system
// (DESIGN.qalum-settings.md), which reads the merged configuration the way
// ABP's configuration provider reads IConfiguration: one string per key, and
// no value for a key no source named.
//
// The rules follow collectKeys: a list of objects takes its index as a path
// segment, a list of scalars is one key holding the comma-separated list
// (CFG-009), and a map is one key holding the map as JSON (it is file-only,
// CFG-011).

var (
	durationType = reflect.TypeOf(time.Duration(0))
	byteSizeType = reflect.TypeOf(ByteSize(0))
	timeType     = reflect.TypeOf(time.Time{})
)

// lineLists are the lists whose items may themselves hold a comma: an OIDC
// group is often a directory DN such as CN=ops,OU=Groups,DC=corp. Their flat
// value, and an override of them, puts one item per line (CFG-009).
var lineLists = map[string]bool{
	"identity.providers.<n>.allowedGroups": true,
	"identity.providers.<n>.adminGroups":   true,
}

// ListSeparator is what separates the items of a list key's flat value: a
// newline for the lineLists, a comma for every other list.
func ListSeparator(key string) string {
	if lineLists[genericKey(key)] {
		return "\n"
	}
	return ","
}

// genericKey writes a key's list indexes as <n>, the spelling the schema's
// kinds use: identity.providers.0.adminGroups is identity.providers.<n>.adminGroups.
func genericKey(key string) string {
	segs := strings.Split(key, ".")
	for i, s := range segs {
		if _, err := strconv.Atoi(s); err == nil {
			segs[i] = "<n>"
		}
	}
	return strings.Join(segs, ".")
}

// Flatten renders every key that has a value. A nil pointer has none.
func Flatten(cfg *Config) map[string]string {
	out := map[string]string{}
	if cfg == nil {
		return out
	}
	flattenValue(reflect.ValueOf(cfg).Elem(), "", out)
	return out
}

func flattenValue(v reflect.Value, prefix string, out map[string]string) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	t := v.Type()
	switch {
	case t == timeType:
		out[prefix] = v.Interface().(time.Time).UTC().Format(time.RFC3339)
		return
	case t == durationType:
		out[prefix] = FormatDuration(time.Duration(v.Int()))
		return
	case t == byteSizeType:
		out[prefix] = ByteSize(v.Uint()).String()
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			key := yamlKey(t.Field(i))
			if key == "" {
				continue
			}
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			flattenValue(v.Field(i), path, out)
		}
	case reflect.Slice:
		if isLeafKind(t.Elem()) {
			parts := make([]string, v.Len())
			for i := range parts {
				parts[i] = scalarString(v.Index(i))
			}
			out[prefix] = strings.Join(parts, ListSeparator(prefix))
			return
		}
		for i := 0; i < v.Len(); i++ {
			flattenValue(v.Index(i), prefix+"."+strconv.Itoa(i), out)
		}
	case reflect.Map:
		if v.Len() == 0 {
			return
		}
		b, err := json.Marshal(v.Interface())
		if err == nil {
			out[prefix] = string(b)
		}
	default:
		out[prefix] = scalarString(v)
	}
}

func scalarString(v reflect.Value) string {
	switch v.Kind() {
	case reflect.Bool:
		return strconv.FormatBool(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(v.Float(), 'g', -1, 64)
	default:
		return v.String()
	}
}

// FormatDuration writes a duration the way an operator would: 30s, 5m, 72h,
// 1h30m. time.Duration.String's "5m0s" parses the same but reads worse.
func FormatDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// fileKeys lists the flat keys the configuration file names, so that a key
// left at its built-in default can be told apart from one the file set.
func fileKeys(data []byte) (map[string]bool, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	if len(root.Content) == 0 {
		return out, nil
	}
	collectNodeKeys(reflect.TypeOf(Config{}), root.Content[0], "", out)
	return out, nil
}

func collectNodeKeys(t reflect.Type, n *yaml.Node, prefix string, out map[string]bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == durationType || t == byteSizeType || t == timeType {
		out[prefix] = true
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		if n.Kind != yaml.MappingNode {
			out[prefix] = true
			return
		}
		fields := map[string]reflect.StructField{}
		for i := 0; i < t.NumField(); i++ {
			if key := yamlKey(t.Field(i)); key != "" {
				fields[key] = t.Field(i)
			}
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i].Value
			f, ok := fields[key]
			if !ok {
				continue
			}
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			collectNodeKeys(f.Type, n.Content[i+1], path, out)
		}
	case reflect.Slice:
		if isLeafKind(t.Elem()) || n.Kind != yaml.SequenceNode {
			out[prefix] = true
			return
		}
		for i, item := range n.Content {
			collectNodeKeys(t.Elem(), item, prefix+"."+strconv.Itoa(i), out)
		}
	default:
		out[prefix] = true
	}
}

// presentKeys is the set of flat keys some source named: the file's keys and
// every override's path, with list indices written as plain numbers.
func presentKeys(file map[string]bool, applied []Applied) map[string]Source {
	out := map[string]Source{}
	for k := range file {
		out[k] = SourceFile
	}
	for _, a := range applied {
		out[canonicalIndices(a.Path)] = a.Source
	}
	return out
}

// canonicalIndices rewrites "domains.03.host" as "domains.3.host".
func canonicalIndices(path string) string {
	segs := strings.Split(path, ".")
	for i, s := range segs {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 {
			segs[i] = strconv.Itoa(n)
		}
	}
	return strings.Join(segs, ".")
}

// Present reports which source named a flat key, if any. A key inside a list
// item or under a section counts as present when the item or section itself
// was given whole.
func (r *Resolved) Present(key string) (Source, bool) {
	if r == nil {
		return "", false
	}
	if s, ok := r.present[key]; ok {
		return s, true
	}
	return "", false
}

// PresentKeys lists every flat key some source named, sorted.
func (r *Resolved) PresentKeys() []string {
	if r == nil {
		return nil
	}
	out := make([]string, 0, len(r.present))
	for k := range r.present {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// DefaultFlat is the built-in defaults as flat keys, after the same
// zero-means-default pass a loaded configuration gets.
func DefaultFlat() map[string]string {
	cfg := Default()
	cfg.applyDefaults()
	return Flatten(cfg)
}

// readFileKeys reads the file a second time for its key set. Load has already
// decoded it, so an error here would be a file that changed in between.
func readFileKeys(path string) (map[string]bool, error) {
	if path == "" {
		return map[string]bool{}, nil
	}
	data, err := readFile(path)
	if err != nil {
		if errors.Is(err, errNotExist) {
			return map[string]bool{}, nil
		}
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]bool{}, nil
	}
	return fileKeys(data)
}

// KeyKinds names the value type of every key Keys lists: string, bool, int,
// duration, size or list (a list of scalars, CFG-009).
func KeyKinds() map[string]string {
	out := map[string]string{}
	collectKinds(reflect.TypeOf(Config{}), "", out, 0)
	return out
}

func collectKinds(t reflect.Type, prefix string, out map[string]string, depth int) {
	if depth > 8 {
		return
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t == durationType:
		out[prefix] = "duration"
		return
	case t == byteSizeType:
		out[prefix] = "size"
		return
	case t == timeType:
		out[prefix] = "string"
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			key := yamlKey(t.Field(i))
			if key == "" {
				continue
			}
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			collectKinds(t.Field(i).Type, path, out, depth+1)
		}
	case reflect.Slice:
		if isLeafKind(t.Elem()) {
			out[prefix] = "list"
			if lineLists[prefix] {
				out[prefix] = "lines"
			}
			return
		}
		collectKinds(t.Elem(), prefix+".<n>", out, depth+1)
	case reflect.Map:
	case reflect.Bool:
		out[prefix] = "bool"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		out[prefix] = "int"
	default:
		out[prefix] = "string"
	}
}

// ResolvedOf wraps a configuration built in code -- a test's, or one whose
// sources are not known -- counting every key that differs from the built-in
// default as set by the file.
func ResolvedOf(cfg *Config) *Resolved {
	r := &Resolved{Config: cfg, present: map[string]Source{}}
	if cfg == nil {
		r.Config = Default()
		return r
	}
	defaults := DefaultFlat()
	for k, v := range Flatten(cfg) {
		if dv, ok := defaults[k]; !ok || dv != v {
			r.present[k] = SourceFile
		}
	}
	return r
}
