package stack

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

// RegistryFileName is where the daemon records its stacks, in the config
// home (ST-010, CD-019).
const RegistryFileName = "stacks.json"

// Entry is one recorded stack: its name, its file and the file's directory.
type Entry struct {
	Name string `json:"name"`
	File string `json:"file"`
	Dir  string `json:"dir"`
}

type registryFile struct {
	Stacks []Entry `json:"stacks"`
}

// RegistryPath is `<config home>/stacks.json`.
func RegistryPath() (string, error) {
	home, err := config.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, RegistryFileName), nil
}

// LoadRegistry reads the stacks recorded at path, ordered by name; none when
// the file is not there yet.
func LoadRegistry(path string) ([]Entry, error) {
	// Shared, so it is never open while SaveRegistry renames over it, which
	// Windows refuses (config.ReadLock).
	unlock := config.ReadLock(filepath.Dir(path), registryLock)
	data, err := os.ReadFile(path)
	unlock()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r registryFile
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	sortEntries(r.Stacks)
	return r.Stacks, nil
}

// SaveRegistry replaces the file at path with entries, owner-only and whole
// (config.WriteAtomic), as every file of the config home is written.
func SaveRegistry(path string, entries []Entry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	out := append([]Entry{}, entries...)
	sortEntries(out)
	data, err := json.MarshalIndent(registryFile{Stacks: out}, "", "  ")
	if err != nil {
		return err
	}
	unlock, err := config.Lock(filepath.Dir(path), registryLock, true)
	if err != nil {
		return err
	}
	defer unlock()
	return config.WriteAtomic(path, append(data, '\n'), 0o600)
}

// registryLock is the lock beside stacks.json (config.Lock).
const registryLock = "stacks.lock"

func sortEntries(es []Entry) {
	sort.Slice(es, func(i, j int) bool { return es[i].Name < es[j].Name })
}

// ExistsError is a name another file is recorded under (ST-010).
type ExistsError struct {
	Name string
	// File is the file that has the name.
	File string
}

func (e *ExistsError) Error() string {
	return fmt.Sprintf("the stack name %q is %s's", e.Name, e.File)
}

// Lookup is the entry named name.
func Lookup(entries []Entry, name string) (Entry, bool) {
	for _, e := range entries {
		if e.Name == name {
			return e, true
		}
	}
	return Entry{}, false
}

// Add records e (ST-010). The same file again is the entry it already is,
// with added false; a name another file has is an *ExistsError.
func Add(entries []Entry, e Entry) (out []Entry, got Entry, added bool, err error) {
	for _, x := range entries {
		if config.SamePath(x.File, e.File) {
			return entries, x, false, nil
		}
	}
	for _, x := range entries {
		if x.Name == e.Name {
			return entries, Entry{}, false, &ExistsError{Name: e.Name, File: x.File}
		}
	}
	out = append(append([]Entry{}, entries...), e)
	sortEntries(out)
	return out, e, true, nil
}

// Remove is entries without the one named name.
func Remove(entries []Entry, name string) []Entry {
	out := make([]Entry, 0, len(entries))
	for _, x := range entries {
		if x.Name != name {
			out = append(out, x)
		}
	}
	return out
}
