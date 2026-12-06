package config

import (
	"errors"
)

// target.go decides which config a write changes and which a listing reads
// (CD-093), the way `git config` does: under a local config the local config
// (`config init` made it, as `git init` makes .git/config), ScopeGlobal the
// user's own ~/.qalum/config, ScopeLocal the local config explicitly.
// Where there is no local config the user's own is the only one there is,
// unless ScopeLocal asked for a local config's: then it is ErrNoLocal.
//
// The CLI (from its working directory) and the daemon API (from the `dir` a
// client names) both decide through here, so a write from either lands in the
// same file. Each write reads and changes the one file it is going to write --
// never the merged view, which would copy the other file's entries into it.

// Scope is which config a command or a request was told to use.
type Scope int

const (
	// ScopeDefault: the local config when there is one, else the user config
	// (CD-093); a listing reads the two merged (CD-091).
	ScopeDefault Scope = iota
	// ScopeGlobal: the user config only (`--global`).
	ScopeGlobal
	// ScopeLocal: the local config only (`--local`).
	ScopeLocal
)

// Target is the config a write changes.
type Target struct {
	// State is what the write changes: the user's own state, or the local
	// config's.
	*State
	// User is the user's own state either way. Personal settings -- whether
	// to ask, above all -- are read from it, never from a local config.
	User *State
	// Local is the local config being written; nil when it is the user's own.
	Local *Local
}

// OpenTarget opens the config a write made from dir changes. dir is where the
// search for a local config starts (CD-090); empty searches nowhere, and the
// user config is the only one there is.
//
// Errors: a user config that cannot be read is a *StoreError with Op "load";
// a local config that is there and cannot be used is FindLocal's or
// OpenLocalAt's own error -- never a reason to write the user's instead
// (CD-090); ScopeLocal without a local config is ErrNoLocal.
func OpenTarget(dir string, scope Scope) (*Target, error) {
	user, err := Load()
	if err != nil {
		return nil, &StoreError{Op: "load", Err: err}
	}
	if scope == ScopeGlobal {
		return UserTarget(user), nil
	}
	if dir == "" {
		if scope == ScopeLocal {
			return nil, ErrNoLocal
		}
		return UserTarget(user), nil
	}
	p, err := OpenLocalAt(dir)
	switch {
	case errors.Is(err, ErrNoLocal) && scope == ScopeDefault:
		return UserTarget(user), nil
	case err != nil:
		return nil, err
	}
	return LocalTarget(p, user), nil
}

// UserTarget is the user config as a write target.
func UserTarget(user *State) *Target { return &Target{State: user, User: user} }

// LocalTarget is the local config p as a write target; user is the user's own
// state, read for personal settings and to check the write against (CD-092).
func LocalTarget(p *Local, user *State) *Target {
	return &Target{State: p.State, User: user, Local: p}
}

// Update makes change to the file this target writes and saves it.
//
// For the user config that is Update: change is made to the state as it is on
// disk at that moment, under the config lock, so the daemon or a command
// writing at the same time loses nothing to this one (D3). What was read
// earlier is a snapshot; change looks again in the state it is handed, and
// t.State is that state once saved. change runs under the lock, so it must not
// read the config itself. Errors are Update's: change's own as it returned
// them, a *StoreError for reading or writing.
//
// A local config is changed and saved as it was read. Its write is checked
// against the user config first (CD-092): a *ServerConflictError, and nothing
// written. A write that fails is a *StoreError with Op "save".
func (t *Target) Update(change func(*State) error) error {
	if t.Local != nil {
		if err := change(t.State); err != nil {
			return err
		}
		if err := t.Local.Save(t.User); err != nil {
			var conflict *ServerConflictError
			if errors.As(err, &conflict) {
				return err
			}
			return &StoreError{Op: "save", Err: err}
		}
		return nil
	}
	return Update(func(s *State) error {
		if err := change(s); err != nil {
			return err
		}
		*t.State = *s
		return nil
	})
}

// Root is the local config's root an automatic port is looked for under, and
// empty for the user config, where there is none (CD-094).
func (t *Target) Root() string {
	if t.Local == nil {
		return ""
	}
	return t.Local.Root
}

// File is the file the target writes: the local config's path, or empty for
// the user config.
func (t *Target) File() string {
	if t.Local == nil {
		return ""
	}
	return t.Local.File
}

// ServerCopyError is ServerRef failing to copy one of the user's servers into
// a local config: AddServer's refusal, about Server.
type ServerCopyError struct {
	Server ServerEntry
	Err    error
}

func (e *ServerCopyError) Error() string {
	return "config: copy server " + e.Server.Name + ": " + e.Err.Error()
}
func (e *ServerCopyError) Unwrap() error { return e.Err }

// ServerRef resolves the server a current-server choice names, by name or
// address, to its name in the file being written: ErrNotFound when neither
// file has it.
//
// In a local config, a server only the user has is copied in whole, as
// `config init --server` does, so the file says where it is for whoever
// clones the local config; their key stays theirs to get. A server the local
// config already has at that address is that one, under the local config's
// name. A copy refused is a *ServerCopyError. The copy is made to t.State, and
// saved with the write that follows.
func (t *Target) ServerRef(arg string) (string, error) {
	if e, ok := t.FindServer(arg); ok {
		return e.Name, nil
	}
	if t.Local == nil {
		return "", ErrNotFound
	}
	e, ok := t.User.FindServer(arg)
	if !ok {
		return "", ErrNotFound
	}
	if pe, ok := t.FindServer(e.Host); ok {
		return pe.Name, nil
	}
	if err := t.AddServer(e); err != nil {
		return "", &ServerCopyError{Server: e, Err: err}
	}
	return e.Name, nil
}

// InUserOnly reports whether a write to a local config was asked to change an
// entry (kind "server" or "connection") the user config has and the local
// config does not. Saying "no such server" about a name a merged listing just
// showed would be wrong; the caller says where it is instead. Always false
// for the user config.
func (t *Target) InUserOnly(kind, name string) bool {
	if t.Local == nil {
		return false
	}
	if kind == "server" {
		_, in := t.User.FindServer(name)
		return in
	}
	_, in := t.User.Connections[name]
	return in
}

// LoadForList is what a listing shows from dir: the merged view by default
// (CD-091), or with ScopeGlobal or ScopeLocal that one file alone, as
// `git config --list --global|--local`. ScopeLocal without a local config is
// ErrNoLocal; a user config that cannot be read is Load's error.
func LoadForList(dir string, scope Scope) (*Effective, error) {
	switch scope {
	case ScopeGlobal:
		user, err := Load()
		if err != nil {
			return nil, err
		}
		return &Effective{State: user}, nil
	case ScopeLocal:
		if dir == "" {
			return nil, ErrNoLocal
		}
		p, err := OpenLocalAt(dir)
		if err != nil {
			return nil, err
		}
		return p.Effective(), nil
	}
	return LoadEffectiveAt(dir)
}

// SourceOf is where a listed entry came from (CD-091): SourceUser, or the
// local config file's path when fromLocal.
func (e *Effective) SourceOf(fromLocal bool) string {
	if fromLocal && e.LocalFile != "" {
		return e.LocalFile
	}
	return SourceUser
}

// SourceUser is SourceOf for an entry of the user config.
const SourceUser = "user"
