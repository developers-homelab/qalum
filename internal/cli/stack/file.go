// Package stack reads a stack file (`qalum-compose.yaml`, ST-001 …
// ST-005): what a stack is, which of its connections a run opens and in what
// order, and where the daemon records the stacks it has (ST-010). It is
// logic over a file's bytes and a list of entries; the daemon does the I/O
// that opens tunnels (internal/cli/daemon, stacks.go).
package stack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

// FileName is the stack file found by walking up (ST-002). Not
// `compose.yaml`: that is docker compose's.
const FileName = "qalum-compose.yaml"

// File is a stack file read and checked.
type File struct {
	// Path is the file, absolute; Dir is its directory, the stack's directory
	// (ST-002): serviceDir is relative to it and automatic ports are looked
	// for under it.
	Path string
	Dir  string
	// Name is the stack's name (ST-003): the file's `name`, else the
	// directory's name made into one. NameGiven says the file wrote it.
	Name      string
	NameGiven bool

	Servers        map[string]config.ServerEntry
	CurrentServer  string
	RandomFallback string
	// Connections are in the order the file lists them.
	Connections []Connection
}

// Connection is one connection of a stack file.
type Connection struct {
	Name string
	// Entry is the connection as a local config's would be, with Name set
	// and LocalRoot the stack's directory.
	Entry     config.ConnectionEntry
	DependsOn []string
	Profiles  []string
}

// Error is a stack file that is not a valid one (`stack_invalid`): what is
// wrong, and where.
type Error struct {
	File string
	// Line and Column are 1-based; 0 when the error is about the file as a
	// whole.
	Line, Column int
	Msg          string
}

func (e *Error) Error() string {
	if e.Line == 0 {
		return e.File + ": " + e.Msg
	}
	return fmt.Sprintf("%s:%d:%d: %s", e.File, e.Line, e.Column, e.Msg)
}

// ErrNotFound is Find with no stack file from the start up.
var ErrNotFound = errors.New("stack: no " + FileName + " found")

// Find walks up from start to the nearest FileName, by the rules of a local
// config's walk (CD-090): it stops below the user's home directory, and the
// home itself is not looked in.
func Find(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	for {
		if home != "" && config.SamePath(dir, home) {
			return "", ErrNotFound
		}
		candidate := filepath.Join(dir, FileName)
		info, err := os.Stat(candidate)
		switch {
		case err == nil && !info.IsDir():
			return candidate, nil
		case err != nil && !errors.Is(err, os.ErrNotExist):
			// One that is there and cannot be read is not the same as none:
			// going on up would quietly use another stack.
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrNotFound
		}
		dir = parent
	}
}

// Read reads and checks the stack file at path, which must be absolute. A
// file that cannot be read is the os error (os.ErrNotExist when it is gone);
// one that is not a valid stack is an *Error.
func Read(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(path, data)
}

// Parse checks data as the stack file at path (ST-001 … ST-004). Unknown
// keys, values of the wrong type, a dependsOn naming no connection, a cycle
// and no connections at all are each an *Error naming the place.
func Parse(path string, data []byte) (*File, error) {
	p := parser{file: path}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, p.yamlError(err)
	}
	f := &File{Path: path, Dir: filepath.Dir(path), Servers: map[string]config.ServerEntry{}}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, &Error{File: path, Msg: "the file is empty; it needs connections"}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, p.at(root, "the file must be a mapping of name, servers, currentServer, randomFallback and connections")
	}
	var conns *yaml.Node
	err := p.each(root, func(k, v *yaml.Node) error {
		switch k.Value {
		case "name":
			s, err := p.str(v, "name")
			if err != nil {
				return err
			}
			if !ValidName(s) {
				return p.at(v, fmt.Sprintf("name %q must be lower-case letters, digits, - and _, starting with a letter or digit", s))
			}
			f.Name, f.NameGiven = s, true
		case "servers":
			return p.servers(v, f)
		case "currentServer":
			s, err := p.str(v, "currentServer")
			f.CurrentServer = s
			return err
		case "randomFallback":
			s, err := p.randomFallback(v)
			f.RandomFallback = s
			return err
		case "connections":
			conns = v
		default:
			return p.at(k, fmt.Sprintf("unknown key %q; a stack file has name, servers, currentServer, randomFallback and connections", k.Value))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if conns == nil || conns.Kind == yaml.ScalarNode && conns.Tag == "!!null" {
		return nil, &Error{File: path, Msg: "the file has no connections"}
	}
	if conns.Kind != yaml.MappingNode {
		return nil, p.at(conns, "connections must be a mapping of connection names to connections")
	}
	if len(conns.Content) == 0 {
		return nil, p.at(conns, "connections is empty")
	}
	if err := p.each(conns, func(k, v *yaml.Node) error {
		c, err := p.connection(k, v, f.Dir)
		if err != nil {
			return err
		}
		f.Connections = append(f.Connections, c)
		return nil
	}); err != nil {
		return nil, err
	}
	if !f.NameGiven {
		f.Name = NameFromDir(f.Dir)
		if f.Name == "" {
			return nil, &Error{File: path, Msg: fmt.Sprintf("the directory name %q makes no stack name; write one with name:", filepath.Base(f.Dir))}
		}
	}
	if err := p.dependencies(conns, f); err != nil {
		return nil, err
	}
	return f, nil
}

// ValidName reports whether s is a stack name (ST-003): lower-case letters,
// digits, - and _, starting with a letter or digit -- docker compose's
// project names.
func ValidName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case (r == '-' || r == '_') && i > 0:
		default:
			return false
		}
	}
	return true
}

// NameFromDir is the name of a stack whose file names none (ST-003): the
// directory's name in lower case, without what a name cannot have; empty
// when nothing is left.
func NameFromDir(dir string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(filepath.Base(dir)) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return strings.TrimLeft(b.String(), "-_")
}

// TunnelName is the tunnel a stack's connection runs as (ST-030).
func TunnelName(stack, connection string) string { return stack + "-" + connection }

// --- parsing -------------------------------------------------------------------

type parser struct{ file string }

func (p parser) at(n *yaml.Node, msg string) *Error {
	return &Error{File: p.file, Line: n.Line, Column: n.Column, Msg: msg}
}

// yamlError is a YAML syntax error, with its line when yaml.v3 gives one.
func (p parser) yamlError(err error) *Error {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	var line int
	if rest, ok := strings.CutPrefix(msg, "line "); ok {
		if n, after, ok := strings.Cut(rest, ": "); ok {
			if _, e := fmt.Sscanf(n, "%d", &line); e == nil {
				return &Error{File: p.file, Line: line, Column: 1, Msg: after}
			}
		}
	}
	return &Error{File: p.file, Msg: msg}
}

// each calls fn for every key of the mapping m, refusing a key twice.
func (p parser) each(m *yaml.Node, fn func(k, v *yaml.Node) error) error {
	seen := map[string]bool{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			return p.at(k, "keys must be names")
		}
		if seen[k.Value] {
			return p.at(k, fmt.Sprintf("%q is given twice", k.Value))
		}
		seen[k.Value] = true
		if err := fn(k, v); err != nil {
			return err
		}
	}
	return nil
}

func (p parser) mapping(n *yaml.Node, what string) error {
	if n.Kind != yaml.MappingNode {
		return p.at(n, what+" must be a mapping")
	}
	return nil
}

func (p parser) str(n *yaml.Node, key string) (string, error) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
		return "", p.at(n, key+" must be a string")
	}
	return n.Value, nil
}

func (p parser) boolean(n *yaml.Node, key string) (bool, error) {
	var b bool
	if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" || n.Decode(&b) != nil {
		return false, p.at(n, key+" must be true or false")
	}
	return b, nil
}

func (p parser) integer(n *yaml.Node, key string) (int, error) {
	var i int
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" || n.Decode(&i) != nil {
		return 0, p.at(n, key+" must be a whole number")
	}
	return i, nil
}

func (p parser) names(n *yaml.Node, key string) ([]string, error) {
	if n.Kind != yaml.SequenceNode {
		return nil, p.at(n, key+" must be a list of names")
	}
	out := make([]string, 0, len(n.Content))
	for _, e := range n.Content {
		s, err := p.str(e, key+" entries")
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(s) == "" {
			return nil, p.at(e, key+" entries cannot be blank")
		}
		out = append(out, s)
	}
	return out, nil
}

func (p parser) randomFallback(n *yaml.Node) (string, error) {
	s, err := p.str(n, "randomFallback")
	if err != nil {
		return "", err
	}
	if s != "accept" && s != "reject" {
		return "", p.at(n, fmt.Sprintf("randomFallback must be accept or reject, not %q", s))
	}
	return s, nil
}

// servers reads `servers`: each a name with a host, as a local config's
// (ServerEntry).
func (p parser) servers(n *yaml.Node, f *File) error {
	if err := p.mapping(n, "servers"); err != nil {
		return err
	}
	return p.each(n, func(k, v *yaml.Node) error {
		name := k.Value
		if err := config.ValidateServerName(name); err != nil {
			return p.at(k, fmt.Sprintf("server %q: %v", name, err))
		}
		if err := p.mapping(v, "server "+name); err != nil {
			return err
		}
		var host string
		var hostNode *yaml.Node
		if err := p.each(v, func(k2, v2 *yaml.Node) error {
			if k2.Value != "host" {
				return p.at(k2, fmt.Sprintf("unknown key %q; a server has host", k2.Value))
			}
			s, err := p.str(v2, "host")
			host, hostNode = s, v2
			return err
		}); err != nil {
			return err
		}
		if hostNode == nil {
			return p.at(v, fmt.Sprintf("server %q has no host", name))
		}
		norm, err := config.NormalizeServerURL(host)
		if err != nil {
			return p.at(hostNode, fmt.Sprintf("server %q: %v", name, err))
		}
		f.Servers[name] = config.ServerEntry{Name: name, Host: norm}
		return nil
	})
}

// connection reads one connection: the fields of a local config's
// (ConnectionEntry) less detach and restart, plus dependsOn and profiles.
func (p parser) connection(k, v *yaml.Node, dir string) (Connection, error) {
	name := k.Value
	c := Connection{Name: name, Entry: config.ConnectionEntry{Name: name, LocalRoot: dir}}
	if err := config.ValidateConnectionName(name); err != nil {
		return c, p.at(k, "a connection name cannot be blank")
	}
	if err := p.mapping(v, "connection "+name); err != nil {
		return c, err
	}
	e := &c.Entry
	var portNode *yaml.Node
	err := p.each(v, func(fk, fv *yaml.Node) error {
		var err error
		switch fk.Value {
		case "app":
			e.App, err = p.str(fv, "app")
		case "serviceHost":
			e.ServiceHost, err = p.str(fv, "serviceHost")
		case "servicePort":
			portNode = fv
			if fv.Kind == yaml.ScalarNode && fv.Tag == "!!str" {
				if fv.Value != config.AutoPort {
					return p.at(fv, fmt.Sprintf("servicePort must be a port number or %q, not %q", config.AutoPort, fv.Value))
				}
				e.ServiceAuto = true
				return nil
			}
			e.ServicePort, err = p.integer(fv, "servicePort")
			if err != nil {
				return p.at(fv, fmt.Sprintf("servicePort must be a port number or %q", config.AutoPort))
			}
		case "serviceDir":
			e.ServiceDir, err = p.str(fv, "serviceDir")
		case "servicePortRange":
			e.ServicePortRange, err = p.str(fv, "servicePortRange")
		case "serviceProtocol":
			e.ServiceProtocol, err = p.str(fv, "serviceProtocol")
		case "serviceSni":
			e.ServiceSNI, err = p.str(fv, "serviceSni")
		case "serviceTlsVerify":
			e.ServiceTLSVerify, err = p.boolean(fv, "serviceTlsVerify")
		case "randomFallback":
			e.RandomFallback, err = p.randomFallback(fv)
		case "inspect":
			e.Inspect, err = p.boolean(fv, "inspect")
		case "inspectMaxEntries":
			e.InspectMaxEntries, err = p.integer(fv, "inspectMaxEntries")
		case "inspectMaxMB":
			e.InspectMaxMB, err = p.integer(fv, "inspectMaxMB")
		case "dependsOn":
			c.DependsOn, err = p.names(fv, "dependsOn")
		case "profiles":
			c.Profiles, err = p.names(fv, "profiles")
		case "detach":
			return p.at(fk, "detach is not a stack file setting: up -d detaches")
		case "restart":
			return p.at(fk, "restart is not a stack file setting: the daemon does not bring stacks back when it starts")
		default:
			return p.at(fk, fmt.Sprintf("unknown key %q in connection %q", fk.Value, name))
		}
		return err
	})
	if err != nil {
		return c, err
	}
	if portNode == nil {
		return c, p.at(v, fmt.Sprintf("connection %q has no servicePort", name))
	}
	if err := config.CheckConnection(*e, dir); err != nil {
		return c, p.at(v, fmt.Sprintf("connection %q: %s", name, checkMessage(err, dir)))
	}
	return c, nil
}

// checkMessage words what config.CheckConnection refused.
func checkMessage(err error, dir string) string {
	var ae *config.AutoError
	if !errors.As(err, &ae) {
		return err.Error()
	}
	switch ae.Kind {
	case config.AutoBadDir:
		return fmt.Sprintf("serviceDir %q must be a relative path inside %s", ae.Value, dir)
	case config.AutoBadRange:
		return fmt.Sprintf("servicePortRange %q must be lo-hi within 1-65535", ae.Value)
	case config.AutoRemoteHost:
		return fmt.Sprintf("an automatic port is looked for on this machine, and serviceHost %q is not this machine", ae.Value)
	case config.AutoOnlyField:
		return fmt.Sprintf("%s applies only to servicePort: auto", ae.Value)
	}
	return err.Error()
}

// dependencies checks that every dependsOn names a connection of the file
// and that they make no cycle (ST-004).
func (p parser) dependencies(conns *yaml.Node, f *File) error {
	byName := map[string]*Connection{}
	nodes := map[string]*yaml.Node{}
	for i := range f.Connections {
		byName[f.Connections[i].Name] = &f.Connections[i]
		nodes[f.Connections[i].Name] = conns.Content[2*i]
	}
	for _, c := range f.Connections {
		for _, dep := range c.DependsOn {
			if _, ok := byName[dep]; !ok {
				return p.at(nodes[c.Name], fmt.Sprintf("connection %q depends on %q, which the file does not have", c.Name, dep))
			}
			if dep == c.Name {
				return p.at(nodes[c.Name], fmt.Sprintf("connection %q depends on itself", c.Name))
			}
		}
	}
	if cycle := findCycle(f); cycle != nil {
		return p.at(nodes[cycle[0]], "dependsOn makes a cycle: "+strings.Join(cycle, " -> "))
	}
	return nil
}

// findCycle is one cycle of dependsOn, starting and ending at the same
// connection, or nil.
func findCycle(f *File) []string {
	deps := map[string][]string{}
	for _, c := range f.Connections {
		deps[c.Name] = c.DependsOn
	}
	const (
		unseen = iota
		onPath
		done
	)
	mark := map[string]int{}
	var path []string
	var visit func(n string) []string
	visit = func(n string) []string {
		mark[n] = onPath
		path = append(path, n)
		for _, d := range deps[n] {
			switch mark[d] {
			case onPath:
				for i, x := range path {
					if x == d {
						return append(append([]string{}, path[i:]...), d)
					}
				}
			case unseen:
				if c := visit(d); c != nil {
					return c
				}
			}
		}
		path = path[:len(path)-1]
		mark[n] = done
		return nil
	}
	for _, c := range f.Connections {
		if mark[c.Name] == unseen {
			if cycle := visit(c.Name); cycle != nil {
				return cycle
			}
		}
	}
	return nil
}
