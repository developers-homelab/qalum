// Package remote is this machine's side of Qalum Remote
// (DESIGN.qalum-remote.md): which connections a server's Remote may open
// and close (operable.go, RM-050) -- every connection of the user config
// unless the owner excluded it, and the local config connections the owner
// allowed (remote.json) -- the pairing with each server
// (remote-<audience>.json, RM-012), and the checks made before a command runs
// (RM-041, RM-052).
//
// The CLI writes these files and the daemon reads them. Both ask this package,
// for the reason package credential exists: an approval the CLI wrote under
// one version function and the daemon checked under another would refuse
// every command, or worse, accept one it should not.
package remote

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// FileName is the approvals file, in the config home next to `config`
// (RM-050). It is the user's, never a local config's: a repository cannot approve
// its own connections for remote control.
const FileName = "remote.json"

// Approval is one local config connection the owner allowed (`remote allow`):
// any server whose Remote is on may open and close it (RM-050).
//
// What it records is the target the owner saw: the host as configured, what
// it resolved to then, and the port. A connection whose host or port has
// changed since is not offered until it is allowed again; any other change --
// its public name, its protocol -- is synced, not re-approved.
type Approval struct {
	// ID is stable for the life of the approval and random: it is what the
	// server and the console address the connection by (RM-031), and it says
	// nothing about the machine.
	ID   string `json:"id"`
	Name string `json:"name"`
	// Scope is always protocol.RemoteScopeLocal. A file written before
	// connections of the user config were operable without one may hold
	// global approvals: they are read as nothing and dropped on the next save.
	Scope string `json:"scope"`
	// Dir is the local config's root directory. It stays on this machine; the
	// server is told only its last element (RM-031). Two local configs'
	// connections of one name are two approvals.
	Dir string `json:"dir,omitempty"`
	// Host, Addresses and Port are the target as shown to the owner when they
	// approved it (RM-050): the host as configured, what it resolved to, and
	// the port.
	Host      string   `json:"host"`
	Addresses []string `json:"addresses"`
	Port      int      `json:"port"`
	// ApprovedAt is RFC 3339 UTC.
	ApprovedAt string `json:"approved_at"`
}

// Exclusion is one connection of the user config the owner took out of a
// server's Remote (`remote disallow --global`). Every other connection of the
// user config is operable once Remote is on (RM-050).
type Exclusion struct {
	Name   string `json:"name"`
	Server string `json:"server"`
}

// Target is host:port, as a snapshot names it (RM-031).
func (a Approval) Target() string { return TargetOf(a.Host, a.Port) }

// DirLabel is what the server is told about the local config: the directory's
// name, never its path (RM-031).
func (a Approval) DirLabel() string {
	if a.Dir == "" {
		return ""
	}
	return filepath.Base(a.Dir)
}

// File is remote.json.
type File struct {
	Approvals []Approval  `json:"approvals"`
	Excluded  []Exclusion `json:"excluded,omitempty"`
	// ManageConnections names the servers whose console may add, change and
	// remove connections of the user config on this machine (`remote manage
	// on`, RM-080). A server not named may not: the switch is off by default.
	ManageConnections []string `json:"manage_connections,omitempty"`
}

// LockFileName guards remote.json's read-change-write, as config.lock guards
// the config: the CLI and the daemon both rewrite it.
const LockFileName = "remote.lock"

// Path is where remote.json lives: the config home, made absolute so the CLI
// and the daemon it started agree on it whatever their working directories.
func Path() (string, error) {
	home, err := config.Home()
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	return filepath.Join(home, FileName), nil
}

// Load reads remote.json. A missing file is an empty list; one that cannot be
// read or parsed is an error, and the daemon treats it as allowing nothing.
func Load() (*File, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	unlock := config.ReadLock(filepath.Dir(p), LockFileName)
	defer unlock()
	return load(p)
}

func load(p string) (*File, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return &File{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("remote: read %s: %w", p, err)
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("remote: parse %s: %w", p, err)
	}
	f.normalize()
	return &f, nil
}

// normalize keeps what this version reads: local config approvals, one per
// local config and name (a file from before approvals named no server may
// hold one per server), ordered by name and directory.
func (f *File) normalize() {
	var kept []Approval
	for _, a := range f.Approvals {
		if a.Scope != protocol.RemoteScopeLocal || a.Dir == "" {
			continue
		}
		dup := false
		for _, k := range kept {
			if k.Name == a.Name && config.SamePath(k.Dir, a.Dir) {
				dup = true
				break
			}
		}
		if !dup {
			kept = append(kept, a)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].Name != kept[j].Name {
			return kept[i].Name < kept[j].Name
		}
		return kept[i].Dir < kept[j].Dir
	})
	f.Approvals = kept
	sort.SliceStable(f.Excluded, func(i, j int) bool {
		if f.Excluded[i].Name != f.Excluded[j].Name {
			return f.Excluded[i].Name < f.Excluded[j].Name
		}
		return f.Excluded[i].Server < f.Excluded[j].Server
	})
	var servers []string
	for _, s := range f.ManageConnections {
		if s != "" && !slices.Contains(servers, s) {
			servers = append(servers, s)
		}
	}
	sort.Strings(servers)
	f.ManageConnections = servers
}

// Save writes remote.json whole, through a temporary file, owner-only. A
// change to what is there is Update, so that another process's change made
// in between is not lost.
func Save(f *File) error {
	return Update(func(cur *File) error {
		*cur = *f
		return nil
	})
}

// Update is remote.json's read-change-write under its lock (LockFileName):
// the CLI and the daemon both change it, and neither loses the other's
// change. change's error is returned as it is and nothing is written. change
// must not call Load, Save or Update.
func Update(change func(*File) error) error {
	p, err := Path()
	if err != nil {
		return err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	unlock, err := config.Lock(dir, LockFileName, true)
	if err != nil {
		return err
	}
	defer unlock()
	f, err := load(p)
	if err != nil {
		return err
	}
	if err := change(f); err != nil {
		return err
	}
	f.normalize()
	if f.Approvals == nil {
		f.Approvals = []Approval{}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteAtomic(p, b, 0o600)
}

// Manages reports whether server's console may add, change and remove
// connections of the user config here (RM-080).
func (f *File) Manages(server string) bool {
	return slices.Contains(f.ManageConnections, server)
}

// SetManage turns that on or off for server. It reports false when it
// already was so.
func (f *File) SetManage(server string, on bool) bool {
	i := slices.Index(f.ManageConnections, server)
	switch {
	case on && i < 0:
		f.ManageConnections = append(f.ManageConnections, server)
		return true
	case !on && i >= 0:
		f.ManageConnections = slices.Delete(f.ManageConnections, i, i+1)
		return true
	}
	return false
}

// SetManageConnections turns server's switch on or off and saves it. changed
// is false when it already was so, and nothing is written.
func SetManageConnections(server string, on bool) (changed bool, err error) {
	return updateIfChanged(func(f *File) bool { return f.SetManage(server, on) })
}

// errUnchanged ends an Update whose change changed nothing, so nothing is
// written.
var errUnchanged = errors.New("remote: unchanged")

// updateIfChanged is Update for a change that reports whether it changed
// anything; one that did not writes nothing.
func updateIfChanged(change func(*File) bool) (bool, error) {
	err := Update(func(f *File) error {
		if !change(f) {
			return errUnchanged
		}
		return nil
	})
	if errors.Is(err, errUnchanged) {
		return false, nil
	}
	return err == nil, err
}

// Find returns the index of the approval of the connection name of the local
// config at dir, or -1.
func (f *File) Find(name, dir string) int {
	for i, a := range f.Approvals {
		if a.Name == name && config.SamePath(a.Dir, dir) {
			return i
		}
	}
	return -1
}

// IsExcluded reports whether the user config's connection name is taken out
// of server's Remote.
func (f *File) IsExcluded(name, server string) bool {
	return f.excludedAt(name, server) >= 0
}

func (f *File) excludedAt(name, server string) int {
	for i, e := range f.Excluded {
		if e.Name == name && e.Server == server {
			return i
		}
	}
	return -1
}

// Exclude takes the user config's connection name out of server's Remote. It
// reports false when it already was.
func (f *File) Exclude(name, server string) bool {
	if f.IsExcluded(name, server) {
		return false
	}
	f.Excluded = append(f.Excluded, Exclusion{Name: name, Server: server})
	return true
}

// Include puts it back. It reports false when it was not excluded.
func (f *File) Include(name, server string) bool {
	i := f.excludedAt(name, server)
	if i < 0 {
		return false
	}
	f.Excluded = append(f.Excluded[:i], f.Excluded[i+1:]...)
	return true
}

// NewID makes an approval id: random, so it says nothing about the machine or
// the connection, and short enough for the snapshot's bound (RM-030).
func NewID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("remote: no randomness: " + err.Error())
	}
	return "rc_" + hex.EncodeToString(b[:])
}

// writeFileAtomic writes b to path through a temporary file in the same
// directory, so a crash leaves the old file or the new one, never half.
func writeFileAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".remote-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	// POSIX only; on Windows the file inherits the config directory's ACL, the
	// protection the device key has there too.
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
