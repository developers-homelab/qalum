// Package plugin finds the CLI plugins `qalum <name>` runs when no built-in
// command has that name (CD-129).
//
// It is Docker's cli-plugins, taken item by item for what qalum needs: a
// plugin is an executable `qalum-<name>` in one of a fixed list of
// directories, which answers `qalum-cli-plugin-metadata` with a JSON
// document. Nothing here looks at PATH, and there is no system-wide directory.
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/developers-homelab/qalum/internal/cli/realpath"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	// Prefix starts the file name of every plugin: qalum-<name>.
	Prefix = "qalum-"
	// MetadataCommand is the one argument the CLI runs a plugin with to learn
	// what it is, without running it for the user.
	MetadataCommand = "qalum-cli-plugin-metadata"
	// DirName is the directory searched under the config home and next to the
	// qalum executable.
	DirName = "cli-plugins"
)

var (
	nameRE   = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	schemaRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
)

// ValidName reports whether s can name a plugin: a lower-case letter, then
// lower-case letters and digits.
func ValidName(s string) bool { return nameRE.MatchString(s) }

// Reason says why a plugin, or a directory, is not used.
type Reason string

const (
	BadName         Reason = "name"            // the name does not match ^[a-z][a-z0-9]*$
	Builtin         Reason = "builtin"         // a built-in command or alias has the name
	MetadataFailed  Reason = "metadata-failed" // running it for its metadata failed; Detail says how
	MetadataInvalid Reason = "metadata-invalid"
	SchemaVersion   Reason = "schema-version" // Detail is the version it gave
	RelativeDir     Reason = "relative-dir"   // a cliPluginsExtraDirs entry that is not absolute
	UnreadableDir   Reason = "unreadable-dir" // Detail is the error
	NoExecutableDir Reason = "executable-dir" // the qalum executable's directory is unknown
)

// Error is why a plugin or a directory is not used. The CLI words it in the
// display language from Reason; Error gives the English.
type Error struct {
	Reason Reason
	Detail string
}

func (e *Error) Error() string {
	switch e.Reason {
	case BadName:
		return "the name must match " + nameRE.String()
	case Builtin:
		return "a built-in command has this name"
	case MetadataFailed:
		return "could not get its metadata (" + MetadataCommand + "): " + e.Detail
	case MetadataInvalid:
		return "its metadata is not valid: " + e.Detail
	case SchemaVersion:
		return "SchemaVersion " + strconv.Quote(e.Detail) + " is not supported: it must be 0.x.y or 1.x.y"
	case RelativeDir:
		return "cliPluginsExtraDirs: not an absolute path; ignored"
	case UnreadableDir:
		return "cannot be read: " + e.Detail
	case NoExecutableDir:
		return "the directory of the qalum executable is unknown: " + e.Detail
	}
	return string(e.Reason) + ": " + e.Detail
}

// Metadata is what a plugin prints for MetadataCommand. Fields Docker has and
// qalum does not use (Vendor, URL, hooks) are ignored when present.
type Metadata struct {
	// SchemaVersion is required: 0.1.0 today; any 0.x.y or 1.x.y is accepted.
	SchemaVersion    string `json:"SchemaVersion"`
	Version          string `json:"Version,omitempty"`
	ShortDescription string `json:"ShortDescription,omitempty"`
	// ShortDescriptions are ShortDescription in the CLI's languages, keyed by
	// catalogue tag: en, zh-TW, ja. Optional; see Description.
	ShortDescriptions Descriptions `json:"ShortDescriptions,omitempty"`
	// Hidden keeps the plugin out of `qalum --help`; it still runs.
	Hidden bool `json:"Hidden,omitempty"`
}

// Description is the ShortDescription for the CLI language catalogue (en,
// zh-TW or ja): its entry in ShortDescriptions when there is a non-empty one,
// otherwise ShortDescription.
func (m Metadata) Description(catalogue string) string {
	if s := m.ShortDescriptions[catalogue]; s != "" {
		return s
	}
	return m.ShortDescription
}

// Descriptions is the ShortDescriptions object. One that is not an object of
// strings is dropped rather than failing the metadata: the descriptions are a
// nicety, and ShortDescription still says what the plugin is.
type Descriptions map[string]string

// UnmarshalJSON keeps an object whose values are all strings and drops
// anything else, a null value included.
func (d *Descriptions) UnmarshalJSON(data []byte) error {
	*d = nil
	var raw map[string]any
	if json.Unmarshal(data, &raw) != nil || raw == nil {
		return nil
	}
	m := make(Descriptions, len(raw))
	for k, v := range raw {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		m[k] = s
	}
	*d = m
	return nil
}

// ParseMetadata reads a plugin's answer to MetadataCommand.
func ParseMetadata(data []byte) (Metadata, *Error) {
	var m Metadata
	if err := json.Unmarshal(data, &m); err != nil {
		return Metadata{}, &Error{Reason: MetadataInvalid, Detail: err.Error()}
	}
	if !supportedSchema(m.SchemaVersion) {
		return Metadata{}, &Error{Reason: SchemaVersion, Detail: m.SchemaVersion}
	}
	return m, nil
}

// supportedSchema accepts MAJOR.MINOR.PATCH with major 0 or 1.
func supportedSchema(v string) bool {
	m := schemaRE.FindStringSubmatch(v)
	return m != nil && (m[1] == "0" || m[1] == "1")
}

// Plugin is one name found in the plugin directories. Err is nil for a plugin
// that runs; otherwise `qalum <name>` is an unknown command.
type Plugin struct {
	Name string
	// Path is the file that answers for Name: the first found, in the order
	// of the directories.
	Path string
	// ShadowedPaths are files of the same name in later directories, unused.
	ShadowedPaths []string
	Metadata      Metadata
	Err           *Error
}

// Problem is a directory that could not be searched as it was given.
type Problem struct {
	Dir string
	Err *Error
}

// Fetcher runs the plugin at path with MetadataCommand and returns what it
// printed on stdout.
type Fetcher func(ctx context.Context, path string) ([]byte, error)

// Dirs returns the directories to search, in order: each of extra (absolute
// paths only), <home>/cli-plugins, then cli-plugins next to the qalum
// executable after its symlinks are resolved. A directory named twice is
// searched once, where it first appears.
func Dirs(extra []string, home string, executable func() (string, error)) ([]string, []Problem) {
	var dirs []string
	var problems []Problem
	add := func(d string) {
		for _, have := range dirs {
			if samePath(have, d) {
				return
			}
		}
		dirs = append(dirs, d)
	}
	for _, d := range extra {
		if !filepath.IsAbs(d) {
			problems = append(problems, Problem{Dir: d, Err: &Error{Reason: RelativeDir}})
			continue
		}
		add(filepath.Clean(d))
	}
	if home != "" {
		if abs, err := filepath.Abs(home); err == nil {
			add(filepath.Join(abs, DirName))
		}
	}
	if d, p := ExecutableDir(executable); p != nil {
		problems = append(problems, *p)
	} else {
		add(d)
	}
	return dirs, problems
}

// ExecutableDir is cli-plugins in the directory the qalum executable
// really is in: a symlink to it (a package manager's bin directory) does not
// move the plugins installed with it.
func ExecutableDir(executable func() (string, error)) (string, *Problem) {
	exe, err := executable()
	if err != nil {
		return "", &Problem{Dir: "qalum", Err: &Error{Reason: NoExecutableDir, Detail: err.Error()}}
	}
	real, err := realpath.Of(exe)
	if err != nil {
		return "", &Problem{Dir: exe, Err: &Error{Reason: NoExecutableDir, Detail: err.Error()}}
	}
	return filepath.Join(filepath.Dir(real), DirName), nil
}

// samePath compares two cleaned paths the way this platform's usual file
// system does: case-insensitive on Windows and macOS.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// NameFromFile returns the plugin name a file name carries on goos, and
// whether it is a candidate at all: it starts with Prefix and, on Windows,
// ends in .exe.
func NameFromFile(file, goos string) (string, bool) {
	if !strings.HasPrefix(file, Prefix) {
		return "", false
	}
	name := strings.TrimPrefix(file, Prefix)
	if goos == "windows" {
		if filepath.Ext(name) != ".exe" {
			return "", false
		}
		name = strings.TrimSuffix(name, ".exe")
	}
	return name, name != ""
}

// scan lists the candidates in dirs: name → paths in search order. Only a
// regular file, or a symlink that resolves to one, is a candidate. A directory
// that does not exist is skipped without a word; one that cannot be read is a
// problem.
func scan(dirs []string) (map[string][]string, []Problem) {
	found := map[string][]string{}
	var problems []Problem
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				problems = append(problems, Problem{Dir: dir, Err: &Error{Reason: UnreadableDir, Detail: err.Error()}})
			}
			continue
		}
		for _, e := range entries {
			name, ok := NameFromFile(e.Name(), runtime.GOOS)
			if !ok {
				continue
			}
			path := filepath.Join(dir, e.Name())
			info, err := os.Stat(path) // follows a symlink; a broken one fails
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			found[name] = append(found[name], path)
		}
	}
	return found, problems
}

// check decides whether p runs, asking the plugin for its metadata only once
// nothing else rules it out.
func check(ctx context.Context, p *Plugin, builtins map[string]bool, fetch Fetcher) {
	switch {
	case !ValidName(p.Name):
		p.Err = &Error{Reason: BadName}
		return
	case builtins[p.Name]:
		p.Err = &Error{Reason: Builtin}
		return
	}
	out, err := fetch(ctx, p.Path)
	if err != nil {
		p.Err = &Error{Reason: MetadataFailed, Detail: err.Error()}
		return
	}
	m, perr := ParseMetadata(out)
	if perr != nil {
		p.Err = perr
		return
	}
	p.Metadata = m
}

func newPlugin(name string, paths []string) Plugin {
	return Plugin{Name: name, Path: paths[0], ShadowedPaths: paths[1:]}
}

// Discover finds every plugin in dirs, valid or not, sorted by name, and the
// directories that could not be read. The plugins are asked for their
// metadata in parallel.
func Discover(ctx context.Context, dirs []string, builtins map[string]bool, fetch Fetcher) ([]Plugin, []Problem) {
	found, problems := scan(dirs)
	names := make([]string, 0, len(found))
	for n := range found {
		names = append(names, n)
	}
	sort.Strings(names)
	plugins := make([]Plugin, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		plugins[i] = newPlugin(n, found[n])
		wg.Add(1)
		go func(p *Plugin) {
			defer wg.Done()
			check(ctx, p, builtins, fetch)
		}(&plugins[i])
	}
	wg.Wait()
	return plugins, problems
}

// Find returns the plugin that answers for name — the first found in dirs —
// and whether there is one. A later file of the same name is never tried in
// its place, even when the first is not valid.
func Find(ctx context.Context, dirs []string, name string, builtins map[string]bool, fetch Fetcher) (Plugin, bool) {
	found, _ := scan(dirs)
	paths, ok := found[name]
	if !ok {
		return Plugin{}, false
	}
	p := newPlugin(name, paths)
	check(ctx, &p, builtins, fetch)
	return p, true
}
