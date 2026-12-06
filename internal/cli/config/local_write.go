package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"sort"
)

// local_write.go is the local config layer opened on its own (CD-093): what a
// write command changes under a local config, as `git config` writes a
// repository's local settings, and what `config … list --local` reads.
//
// The local config is edited as a State, with the same methods that edit
// the user's -- the same name and address rules, the same duplicate checks --
// and written back holding only what a local config holds. Personal
// settings (language, interactivity, the daemon's idle period, the inspector
// port) are never written into it: a local config cannot set them (CD-091), so a
// value there would only look as if it did.

// ErrNoLocal is OpenLocal finding no local config.
var ErrNoLocal = errors.New("config: no local config")

// Local is a local config opened on its own.
type Local struct {
	// File is the local config, and Root the directory holding its
	// `.qalum`.
	File string
	Root string
	// State is what the file says: currentServer, randomFallback, servers and
	// connections. A command changes it like the user's own.
	*State

	// raw is the file as it was read, by top-level key, so a key this version
	// does not manage is written back as it was rather than dropped.
	raw map[string]json.RawMessage
}

// OpenLocal opens the local config the working directory is in: the one
// LoadEffective lays over the user's.
func OpenLocal() (*Local, error) {
	dir, err := LocalSearchDir()
	if err != nil {
		return nil, err
	}
	return OpenLocalAt(dir)
}

// OpenLocalAt is OpenLocal searching from start.
func OpenLocalAt(start string) (*Local, error) {
	file, root, err := FindLocal(start)
	if err != nil {
		return nil, err
	}
	if file == "" {
		return nil, ErrNoLocal
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, &LocalFileError{File: file, Err: err}
	}
	p, err := parseLocalFile(file, data)
	if err != nil {
		return nil, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, &LocalFileError{File: file, Err: err}
	}
	s := &State{
		CurrentServer:  p.CurrentServer,
		RandomFallback: p.RandomFallback,
		Servers:        p.Servers,
		Connections:    p.Connections,
	}
	if s.Servers == nil {
		s.Servers = map[string]ServerEntry{}
	}
	if s.Connections == nil {
		s.Connections = map[string]ConnectionEntry{}
	}
	// A connection is named by its key, as merge reads it; the name inside
	// is written to match.
	for name, c := range s.Connections {
		c.Name = name
		s.Connections[name] = c
	}
	return &Local{File: file, Root: root, State: s, raw: raw}, nil
}

// Effective is the local config alone, as a listing shows it: every entry
// from the local config file.
func (p *Local) Effective() *Effective {
	eff := &Effective{State: p.State, LocalFile: p.File, LocalRoot: p.Root,
		localServers: map[string]bool{}, localConns: map[string]bool{},
		localCurrent: p.CurrentServer != ""}
	for name := range p.Servers {
		eff.localServers[name] = true
	}
	for name := range p.Connections {
		eff.localConns[name] = true
	}
	return eff
}

// Save writes the local config back.
//
// user is the user's own state. What is written has to be a local config
// every command can still read here: one naming a server the user has saved
// under the same name at another address would stop them all (CD-092), so it
// is refused with that error and nothing is written.
func (p *Local) Save(user *State) error {
	file := p.file()
	if _, err := merge(user, file, p.File, p.Root); err != nil {
		return err
	}
	data, err := p.encode(file)
	if err != nil {
		return err
	}
	// The file exists, so its permissions stay what they are: 0644 from
	// `config init`, or whatever its owner chose.
	return os.WriteFile(p.File, data, 0o644)
}

func (p *Local) file() *localFile {
	return &localFile{
		CurrentServer:  p.CurrentServer,
		RandomFallback: p.RandomFallback,
		Servers:        p.Servers,
		Connections:    p.Connections,
	}
}

// encode writes the keys a local config holds in the order `config init`
// writes them, then any other key the file had, as it was. A file people
// commit and review should not reorder itself on every change.
func (p *Local) encode(f *localFile) ([]byte, error) {
	managed := []struct {
		key   string
		value any
		omit  bool
	}{
		{"currentServer", f.CurrentServer, f.CurrentServer == ""},
		{"randomFallback", f.RandomFallback, f.RandomFallback == ""},
		{"servers", f.Servers, len(f.Servers) == 0},
		{"connections", f.Connections, false},
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	write := func(key string, value json.RawMessage) {
		if buf.Len() > 1 {
			buf.WriteByte(',')
		}
		k, _ := json.Marshal(key)
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(value)
	}
	known := map[string]bool{}
	for _, m := range managed {
		known[m.key] = true
		if m.omit {
			continue
		}
		v, err := json.Marshal(m.value)
		if err != nil {
			return nil, err
		}
		write(m.key, v)
	}
	others := make([]string, 0, len(p.raw))
	for k := range p.raw {
		if !known[k] {
			others = append(others, k)
		}
	}
	sort.Strings(others)
	for _, k := range others {
		write(k, p.raw[k])
	}
	buf.WriteByte('}')
	var out bytes.Buffer
	if err := json.Indent(&out, buf.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}
