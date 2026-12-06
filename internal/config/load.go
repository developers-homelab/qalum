package config

import "fmt"

// Resolved is a configuration together with the provenance of every override
// that shaped it, so the caller can satisfy CFG-014 without re-deriving it.
type Resolved struct {
	Config  *Config
	Applied []Applied
	// Warnings are non-fatal notes about the sources themselves, as distinct
	// from Config.Warnings which is about the resulting values (CFG-004).
	Warnings []string
	// present maps every flat key a source named to that source (flat.go).
	present map[string]Source
}

// LoadMerged builds the effective configuration from all three sources in the
// CFG-005 order: built-in defaults, then the file, then the environment, then
// the command line. Precedence is per key — a value the file sets survives
// unless a higher source names that same key.
//
// environ is os.Environ form; args is the argv tail. Neither has to be
// pre-filtered: FromEnv and FromArgs pick out what belongs to the Server.
//
// Validation is the caller's to run, and it MUST run on the result rather than
// on the file (CFG-013): an override can create the very states CFG-003
// rejects.
func LoadMerged(path string, environ []string, args []string) (*Resolved, error) {
	cfg, err := Load(path)
	if err != nil {
		return nil, err
	}

	overrides := FromEnv(environ)
	cliOverrides, _ := FromArgs(args)
	// Environment first, command line second: the later write wins, which is
	// the CFG-005 precedence.
	overrides = append(overrides, cliOverrides...)

	applied, err := Apply(cfg, overrides)
	if err != nil {
		return nil, err
	}

	// Re-run defaults so a merged configuration reaches the same state a
	// file-only one does. A zero remains "unset" here as it does in the file
	// (see applyDefaults) — overriding a key to 0 asks for its default, it
	// does not disable it. maxTunnelsPerIdentity is the exception the schema
	// documents: 0 there means unlimited, and applyDefaults leaves it alone.
	cfg.applyDefaults()

	file, err := readFileKeys(path)
	if err != nil {
		return nil, err
	}
	return &Resolved{
		Config: cfg, Applied: applied, Warnings: SuspectEnvNames(environ),
		present: presentKeys(file, applied),
	}, nil
}

// ProvenanceLog renders the CFG-014 startup lines: which key each override
// changed and which source won it. Values are deliberately absent — the keys an
// operator has most reason to move out of the file are the secret-bearing ones.
func (r *Resolved) ProvenanceLog() []string {
	if r == nil || len(r.Applied) == 0 {
		return nil
	}
	// A key named by more than one source is reported once, for the source
	// that actually won, since that is the question an operator is asking.
	winner := map[string]Applied{}
	order := []string{}
	for _, a := range r.Applied {
		if _, seen := winner[a.Path]; !seen {
			order = append(order, a.Path)
		}
		winner[a.Path] = a
	}
	out := make([]string, 0, len(order))
	for _, p := range order {
		a := winner[p]
		out = append(out, fmt.Sprintf("%s set from %s (%s)", a.Path, a.Source, a.Name))
	}
	return out
}
