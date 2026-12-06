package stack

import "fmt"

// UnknownConnectionError is a run naming a connection the file does not
// have.
type UnknownConnectionError struct {
	Stack, Name string
}

func (e *UnknownConnectionError) Error() string {
	return fmt.Sprintf("the stack %q has no connection named %q", e.Stack, e.Name)
}

// Order is every connection of the file in dependency order (ST-004): a
// connection comes after each it depends on; those that become ready
// together keep the file's order. The file is checked (Parse), so there is
// no cycle.
func (f *File) Order() []Connection {
	return f.ordered(func(Connection) bool { return true })
}

// Select is the connections a run opens, in the order it opens them
// (ST-004, ST-005): those named, else every one without profiles and those
// of the profiles given; with each, what it depends on, profile or not.
func (f *File) Select(names, profiles []string) ([]Connection, error) {
	byName := map[string]Connection{}
	for _, c := range f.Connections {
		byName[c.Name] = c
	}
	chosen := map[string]bool{}
	var add func(name string)
	add = func(name string) {
		if chosen[name] {
			return
		}
		chosen[name] = true
		for _, d := range byName[name].DependsOn {
			add(d)
		}
	}
	if len(names) > 0 {
		for _, n := range names {
			if _, ok := byName[n]; !ok {
				return nil, &UnknownConnectionError{Stack: f.Name, Name: n}
			}
			add(n)
		}
	} else {
		want := map[string]bool{}
		for _, p := range profiles {
			want[p] = true
		}
		for _, c := range f.Connections {
			if len(c.Profiles) == 0 || anyOf(c.Profiles, want) {
				add(c.Name)
			}
		}
	}
	return f.ordered(func(c Connection) bool { return chosen[c.Name] }), nil
}

// ordered is the connections keep says, in dependency order: round after
// round, each takes, in the file's order, those whose dependencies an
// earlier round placed.
func (f *File) ordered(keep func(Connection) bool) []Connection {
	var pending []Connection
	for _, c := range f.Connections {
		if keep(c) {
			pending = append(pending, c)
		}
	}
	placed := map[string]bool{}
	out := make([]Connection, 0, len(pending))
	for len(pending) > 0 {
		var round, rest []Connection
		for _, c := range pending {
			ready := true
			for _, d := range c.DependsOn {
				if !placed[d] {
					ready = false
					break
				}
			}
			if ready {
				round = append(round, c)
			} else {
				rest = append(rest, c)
			}
		}
		if len(round) == 0 {
			// A cycle, which Parse refuses: what is left goes last rather
			// than being lost.
			return append(out, rest...)
		}
		for _, c := range round {
			placed[c.Name] = true
		}
		out = append(out, round...)
		pending = rest
	}
	return out
}

func anyOf(have []string, want map[string]bool) bool {
	for _, h := range have {
		if want[h] {
			return true
		}
	}
	return false
}
