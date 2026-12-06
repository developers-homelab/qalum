package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// local config.go is the local config layer (CD-090 … CD-093): a `.qalum/config`
// found by walking up from the working directory and laid over the user's
// own `~/.qalum/config`, the way a repository's settings sit over a
// user's.
//
// The two layers are read together and written apart, as `git config` reads
// a repository's settings over the user's and writes one file at a time. Load
// and Save are the user's file alone, so no command that saves can copy a
// local config's entries into it; LoadEffective is the merged view a command reads
// names through. `config init` creates the local config layer (InitLocal), and
// the write commands change it through OpenLocal (local_write.go).

// LocalSearchDir is where the search for a local config starts: the
// working directory. Tests replace it, so a developer's own directories never
// reach a test run.
var LocalSearchDir = os.Getwd

// localFile is the shape a local config is read and written in. It is the
// user file's shape minus the settings that belong to a person rather than to
// a local config -- language, interactivity and the daemon's idle period -- so a
// repository cannot set those by having them in its file (CD-091).
type localFile struct {
	CurrentServer  string                     `json:"currentServer,omitempty"`
	RandomFallback string                     `json:"randomFallback,omitempty"`
	Servers        map[string]ServerEntry     `json:"servers,omitempty"`
	Connections    map[string]ConnectionEntry `json:"connections"`
}

// LocalFileError is a local config that exists and cannot be used.
type LocalFileError struct {
	File string
	Err  error
}

func (e *LocalFileError) Error() string { return e.File + ": " + e.Err.Error() }
func (e *LocalFileError) Unwrap() error { return e.Err }

// ServerConflictError is a local config naming one of the user's servers at
// a different address (CD-092). Device keys are filed by server name, so
// honouring it would sign challenges for an address the local config chose with a
// key the user approved for another.
type ServerConflictError struct {
	Name            string
	UserHost        string
	LocalConfigHost string
	File            string
}

func (e *ServerConflictError) Error() string {
	return fmt.Sprintf("%s: server %q is %s, but your saved %q is %s", e.File, e.Name, e.LocalConfigHost, e.Name, e.UserHost)
}

// Effective is the configuration a command acts on: the user's state with the
// nearest local config laid over it.
type Effective struct {
	*State
	// LocalFile is the local config that was found, empty when none was.
	LocalFile string
	// LocalRoot is the directory holding LocalFile's `.qalum`.
	LocalRoot string

	localServers map[string]bool
	localConns   map[string]bool
	localCurrent bool
}

// ServerFromLocal reports whether the local config supplied name.
func (e *Effective) ServerFromLocal(name string) bool { return e.localServers[name] }

// ConnectionFromLocal reports whether the local config supplied name.
func (e *Effective) ConnectionFromLocal(name string) bool { return e.localConns[name] }

// CurrentFromLocal reports whether the current server is the local config's
// choice rather than the user's.
func (e *Effective) CurrentFromLocal() bool { return e.localCurrent }

// LoadEffective is Load with the local config of the working directory laid
// over it.
func LoadEffective() (*Effective, error) {
	dir, err := LocalSearchDir()
	if err != nil {
		// Without a working directory there is no local config to find, which is
		// not a reason to refuse the user config.
		dir = ""
	}
	return LoadEffectiveAt(dir)
}

// LoadEffectiveAt is LoadEffective searching from start.
func LoadEffectiveAt(start string) (*Effective, error) {
	user, err := Load()
	if err != nil {
		return nil, err
	}
	eff := &Effective{State: user}
	if start == "" {
		return eff, nil
	}
	file, root, err := FindLocal(start)
	if err != nil || file == "" {
		return eff, err
	}
	proj, err := readLocalFile(file)
	if err != nil {
		return nil, err
	}
	return merge(user, proj, file, root)
}

// FindLocal walks up from start to the nearest `.qalum/config` (CD-090).
//
// The walk stops below the user's home directory: the home's own `.qalum`
// is the user layer, and nothing above it is a local config of the user's. A start
// outside the home walks to the root of its volume. The user's config file is
// never taken for a local config's, which matters when QALUM_CONFIG_HOME puts it
// inside a directory the walk passes through.
func FindLocal(start string) (file, root string, err error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", "", err
	}
	home, _ := os.UserHomeDir()
	userFile, _ := ConfigHomeFile()
	for {
		if home != "" && SamePath(dir, home) {
			return "", "", nil
		}
		candidate := filepath.Join(dir, DirName, FileName)
		if userFile == "" || !SamePath(candidate, userFile) {
			info, err := os.Stat(candidate)
			switch {
			case err == nil && !info.IsDir():
				return candidate, dir, nil
			case err != nil && !errors.Is(err, os.ErrNotExist):
				// A file that is there and cannot be read is not the same as no
				// file: going on up would quietly use a different local config's.
				return "", "", &LocalFileError{File: candidate, Err: err}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", nil
		}
		dir = parent
	}
}

// readLocalFile reads and parses a local config.
func readLocalFile(path string) (*localFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &LocalFileError{File: path, Err: err}
	}
	return parseLocalFile(path, data)
}

// parseLocalFile parses a local config. Unlike Load it fills in no
// defaults: an empty value here means "not set by the local config", and the
// user's value stands.
func parseLocalFile(path string, data []byte) (*localFile, error) {
	var p localFile
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, &LocalFileError{File: path, Err: err}
	}
	for name, e := range p.Servers {
		if err := ValidateServerName(name); err != nil {
			return nil, &LocalFileError{File: path, Err: fmt.Errorf("server %q: %w", name, err)}
		}
		host, err := NormalizeServerURL(e.Host)
		if err != nil {
			return nil, &LocalFileError{File: path, Err: fmt.Errorf("server %q: %w", name, err)}
		}
		p.Servers[name] = ServerEntry{Name: name, Host: host}
	}
	switch p.RandomFallback {
	case "", "accept", "reject":
	default:
		return nil, &LocalFileError{File: path, Err: fmt.Errorf("randomFallback %q: want accept or reject", p.RandomFallback)}
	}
	return &p, nil
}

// merge lays a local config over the user's (CD-091, CD-092).
func merge(user *State, proj *localFile, file, root string) (*Effective, error) {
	s := &State{
		CurrentServer:  user.CurrentServer,
		Servers:        make(map[string]ServerEntry, len(user.Servers)+len(proj.Servers)),
		Connections:    make(map[string]ConnectionEntry, len(user.Connections)+len(proj.Connections)),
		Interactive:    user.Interactive,
		Language:       user.Language,
		RandomFallback: user.RandomFallback,
		DaemonIdle:     user.DaemonIdle,
		InspectPort:    user.InspectPort,

		CliPluginsExtraDirs: user.CliPluginsExtraDirs,
	}
	for k, v := range user.Servers {
		s.Servers[k] = v
	}
	for k, v := range user.Connections {
		s.Connections[k] = v
	}
	eff := &Effective{State: s, LocalFile: file, LocalRoot: root,
		localServers: map[string]bool{}, localConns: map[string]bool{}}

	// A server the local config names at an address the user has saved under
	// another name is the user's server: the address is what a key is approved
	// for, and two people sharing a local config need not have chosen the same name
	// for it. The local config's currentServer follows the user's name.
	ours := map[string]string{}
	for _, name := range sortedNames(proj.Servers) {
		ps := proj.Servers[name]
		if us, ok := user.Servers[name]; ok {
			if us.Host != ps.Host {
				return nil, &ServerConflictError{Name: name, UserHost: us.Host, LocalConfigHost: ps.Host, File: file}
			}
			eff.localServers[name] = true
			continue
		}
		if other, ok := user.serverWithHost(ps.Host, ""); ok {
			ours[name] = other
			continue
		}
		s.Servers[name] = ps
		eff.localServers[name] = true
	}
	rename := func(server string) string {
		if n, ok := ours[server]; ok {
			return n
		}
		return server
	}
	for name, c := range proj.Connections {
		c.Name = name
		c.LocalRoot = root
		s.Connections[name] = c
		eff.localConns[name] = true
	}
	if proj.CurrentServer != "" {
		s.CurrentServer = rename(proj.CurrentServer)
		eff.localCurrent = true
	}
	if proj.RandomFallback != "" {
		s.RandomFallback = proj.RandomFallback
	}
	return eff, nil
}

// Layer is a file other than a local config that brings servers and the
// defaults a local config has -- a stack file (ST-006) -- to be laid over
// what is already in effect. Servers are already checked and normalised
// (ValidateServerName, NormalizeServerURL), with each Name set.
type Layer struct {
	// File is the file the servers come from, for the CD-092 refusal, and
	// Root its directory: where an automatic port of it is looked for.
	File, Root     string
	Servers        map[string]ServerEntry
	CurrentServer  string
	RandomFallback string
}

// With is e with l laid over it by the local config's rules (CD-091,
// CD-092): a server named as one in effect at another address is a
// *ServerConflictError, one at the address of a server in effect under
// another name is that server, and l's currentServer follows. The result's
// LocalFile and LocalRoot are l's; its connections are e's.
func (e *Effective) With(l Layer) (*Effective, error) {
	return merge(e.State, &localFile{CurrentServer: l.CurrentServer, RandomFallback: l.RandomFallback, Servers: l.Servers},
		l.File, l.Root)
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// SamePath reports whether a and b name the same path, by the rules of this
// platform's usual file system: case-insensitive on Windows and macOS.
func SamePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// --- config init (CD-093) --------------------------------------------------

// ErrLocalExists is InitLocal finding a local config already there.
var ErrLocalExists = errors.New("config: local config already exists")

// ErrLocalIsUserConfig is InitLocal asked to write where the user's own
// config lives.
var ErrLocalIsUserConfig = errors.New("config: that is the user config")

// LocalInit is what `config init` writes.
type LocalInit struct {
	// Server, when set, is copied in whole so the file says where it is.
	Server *ServerEntry
	// Connection, when set, is the one connection the file starts with.
	Connection *ConnectionEntry
}

// InitLocal creates dir/.qalum/config and returns its path.
//
// The file is meant to be committed with the local config, so it is written
// readable by others: it holds names and addresses, never a credential (the
// keys stay in the user's home, CD-019).
func InitLocal(dir string, in LocalInit) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	path := filepath.Join(abs, DirName, FileName)
	if home, _ := os.UserHomeDir(); home != "" && SamePath(abs, home) {
		return path, ErrLocalIsUserConfig
	}
	if userFile, _ := ConfigHomeFile(); userFile != "" && SamePath(path, userFile) {
		return path, ErrLocalIsUserConfig
	}
	p := localFile{Connections: map[string]ConnectionEntry{}}
	if in.Server != nil {
		p.Servers = map[string]ServerEntry{in.Server.Name: *in.Server}
		p.CurrentServer = in.Server.Name
	}
	if in.Connection != nil {
		p.Connections[in.Connection.Name] = *in.Connection
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return path, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, err
	}
	// O_EXCL: two inits racing, or a file appearing between a check and the
	// write, must not have one overwrite the other.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return path, ErrLocalExists
		}
		return path, err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return path, err
	}
	return path, f.Close()
}

// --- automatic ports (CD-094, CD-096) ---------------------------------------

// AutoError is an automatic port that cannot be used as configured.
type AutoError struct {
	// Kind is one of the Auto* constants below.
	Kind  string
	Value string
}

// AutoError kinds.
const (
	// AutoOutsideLocal: servicePort "auto" in the user config.
	AutoOutsideLocal = "outside-local"
	// AutoBadDir: serviceDir absolute, or leaving the local config.
	AutoBadDir = "bad-dir"
	// AutoBadRange: servicePortRange not "lo-hi" within 1-65535.
	AutoBadRange = "bad-range"
	// AutoRemoteHost: serviceHost that is not this machine.
	AutoRemoteHost = "remote-host"
	// AutoOnlyField: serviceDir or servicePortRange on a fixed port.
	AutoOnlyField = "auto-only"
)

func (e *AutoError) Error() string { return "config: automatic port: " + e.Kind + " " + e.Value }

// Auto is where an automatic port is looked for.
type Auto struct {
	// Dir is the absolute directory whose servers are candidates.
	Dir string
	// Min and Max bound the port; 0 and 0 when there is no range.
	Min, Max int
}

// AutoFor checks an automatic port's settings and resolves where to look
// (CD-094, CD-096). ok is false for a fixed port with nothing automatic about
// it.
func (c ConnectionEntry) AutoFor() (a Auto, ok bool, err error) {
	if !c.ServiceAuto {
		switch {
		case c.ServiceDir != "":
			return a, false, &AutoError{Kind: AutoOnlyField, Value: "serviceDir"}
		case c.ServicePortRange != "":
			return a, false, &AutoError{Kind: AutoOnlyField, Value: "servicePortRange"}
		}
		return a, false, nil
	}
	if c.LocalRoot == "" {
		return a, true, &AutoError{Kind: AutoOutsideLocal, Value: c.Name}
	}
	if h := strings.TrimSpace(c.ServiceHost); h != "" && !isLoopbackHost(h) {
		return a, true, &AutoError{Kind: AutoRemoteHost, Value: h}
	}
	dir, err := resolveServiceDir(c.LocalRoot, c.ServiceDir)
	if err != nil {
		return a, true, err
	}
	a.Dir = dir
	if c.ServicePortRange != "" {
		lo, hi, err := ParsePortRange(c.ServicePortRange)
		if err != nil {
			return a, true, err
		}
		a.Min, a.Max = lo, hi
	}
	return a, true, nil
}

// resolveServiceDir joins rel to root, refusing anything that would leave it.
// A local config is a file someone else wrote: one that could point an
// automatic port outside its own local config could have it pick any server on the
// machine.
func resolveServiceDir(root, rel string) (string, error) {
	if rel == "" {
		return root, nil
	}
	native := filepath.FromSlash(rel)
	if filepath.IsAbs(native) || filepath.VolumeName(native) != "" || strings.HasPrefix(native, string(filepath.Separator)) {
		return "", &AutoError{Kind: AutoBadDir, Value: rel}
	}
	joined := filepath.Join(root, native)
	back, err := filepath.Rel(root, joined)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", &AutoError{Kind: AutoBadDir, Value: rel}
	}
	return joined, nil
}

// ParsePortRange reads "lo-hi".
func ParsePortRange(s string) (lo, hi int, err error) {
	bad := &AutoError{Kind: AutoBadRange, Value: s}
	a, b, found := strings.Cut(strings.TrimSpace(s), "-")
	if !found {
		return 0, 0, bad
	}
	lo, err1 := strconv.Atoi(strings.TrimSpace(a))
	hi, err2 := strconv.Atoi(strings.TrimSpace(b))
	if err1 != nil || err2 != nil || lo < 1 || hi > 65535 || lo > hi {
		return 0, 0, bad
	}
	return lo, hi, nil
}

// isLoopbackHost reports whether host names this machine.
func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}
