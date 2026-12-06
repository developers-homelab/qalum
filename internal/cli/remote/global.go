package remote

import (
	"sort"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

// global.go is what a server's Remote may operate of the user config, for
// `qalum remote status|allow|disallow` and the daemon API's
// `/remote/{server}/connections` alike (RM-050): every connection of the user
// config once Remote is on, less the ones the owner took out for that server.

// GlobalEntry is one connection of the user config as server's Remote sees it.
type GlobalEntry struct {
	Name       string
	Connection config.ConnectionEntry
	// Excluded says the owner took it out of this server's Remote (`remote
	// disallow --global`).
	Excluded bool
}

// GlobalEntries lists the connections of st, the user config, for server, in
// name order.
func GlobalEntries(st *config.State, f *File, server string) []GlobalEntry {
	names := make([]string, 0, len(st.Connections))
	for n := range st.Connections {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]GlobalEntry, 0, len(names))
	for _, n := range names {
		out = append(out, GlobalEntry{Name: n, Connection: st.Connections[n], Excluded: f.IsExcluded(n, server)})
	}
	return out
}

// SetGlobalAllowed puts the user config's connection name back into server's
// Remote (allowed) or takes it out, and saves that. changed is false when it
// already was so, and nothing is written.
func SetGlobalAllowed(name, server string, allowed bool) (changed bool, err error) {
	return updateIfChanged(func(f *File) bool {
		if allowed {
			return f.Include(name, server)
		}
		return f.Exclude(name, server)
	})
}
