// Command qalum-server is the QALUM control and data plane.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/logging"
	"github.com/developers-homelab/qalum/internal/server"
)

// errUsage is returned for an argv the flag set could not parse. It carries no
// message of its own: the flag package has already written one.
var errUsage = errors.New("usage")

// version is what `qalum-server -version` prints and the startup log
// reports: the next release this tree is heading for, as -dev. A release
// build overrides it with -ldflags "-X main.version=v0.2.0"
// (ci/build-binaries.sh, the Dockerfile's VERSION). The CLI and the server
// always share one version, so internal/cli/commands/root.go holds the same
// line; ci/release-version.sh checks a tag against both, so each keeps exactly
// this form (docs/RELEASING.md).
var version = "v0.10.0-dev"

// cmdline is what argv asked for, configuration overrides aside.
type cmdline struct {
	// configPath is the configuration file to load; explicit reports that the
	// operator named it, so it must exist.
	configPath string
	explicit   bool
	// showVersion is -version: print the version and exit, reading nothing.
	showVersion bool
	migrateOnly bool
}

// parseArgs parses the operational flags and determines which configuration
// file to load, and whether the operator asked for it explicitly.
//
// The documented invocation everywhere -- the Dockerfile CMD, both compose
// files, the deployment guide -- is `qalum-server -config <path>`. argv was
// previously not parsed at all, so every one of those silently started a
// server on built-in defaults; a typo'd path and a correct one behaved
// identically. QALUM_SERVER_CONFIG remains the fallback for environments
// that would rather not pass arguments.
func parseArgs(args []string, stderr io.Writer) (cmdline, error) {
	fs := flag.NewFlagSet("qalum-server", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to the server configuration file (YAML)")
	showVersion := fs.Bool("version", false, "print the version and exit")
	migrateOnly := fs.Bool("migrate", false, "apply database migrations using an administrator connection, then exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: qalum-server [-config <path>] [--<key.path>=<value> ...]\n")
		fmt.Fprintf(stderr, "       qalum-server -version\n\n")
		fs.PrintDefaults()
		fmt.Fprintf(stderr, "\nWithout -config, QALUM_SERVER_CONFIG is used; without either, built-in defaults apply.\n")
		fmt.Fprintf(stderr, "\nAny configuration key may be overridden per key (CFG-005), highest precedence first:\n")
		fmt.Fprintf(stderr, "  command line   --server.listen=0.0.0.0:18080\n")
		fmt.Fprintf(stderr, "  environment    QALUM__SERVER__LISTEN=0.0.0.0:18080\n")
		fmt.Fprintf(stderr, "  file           the -config YAML\n")
		fmt.Fprintf(stderr, "\nKeys (<n> is a list index):\n")
		for _, k := range config.Keys() {
			fmt.Fprintf(stderr, "  %-38s %s\n", k, config.EnvName(k))
		}
	}
	if perr := fs.Parse(args); perr != nil {
		return cmdline{}, errUsage
	}
	if rest := fs.Args(); len(rest) > 0 {
		fmt.Fprintf(stderr, "qalum-server: unexpected argument %q\n", rest[0])
		fs.Usage()
		return cmdline{}, errUsage
	}
	c := cmdline{showVersion: *showVersion, migrateOnly: *migrateOnly}
	if *cfgPath != "" {
		c.configPath, c.explicit = *cfgPath, true
	} else if env := config.DefaultPath(); env != "" {
		c.configPath, c.explicit = env, true
	}
	return c, nil
}

func main() {
	// CFG-008: --<dotted.path>=<value> is a configuration override, not an
	// operational flag. Splitting first keeps the flag set strict about
	// genuinely unknown flags without teaching it the config schema.
	_, operational := config.FromArgs(os.Args[1:])

	args, err := parseArgs(operational, os.Stderr)
	if err != nil {
		os.Exit(2)
	}
	// Before the configuration: the image names a file by default
	// (QALUM_SERVER_CONFIG), and asking a container for its version must
	// not need one mounted.
	if args.showVersion {
		fmt.Println("qalum-server " + version)
		return
	}
	path, explicit := args.configPath, args.explicit
	// A path the operator named must exist. Falling back to defaults here is
	// what made a wrong path indistinguishable from a right one.
	if explicit {
		if _, statErr := os.Stat(path); statErr != nil {
			fmt.Fprintf(os.Stderr, "qalum-server: config %s: %v\n", path, statErr)
			os.Exit(2)
		}
	}

	// CFG-005: file, then environment, then command line, merged per key.
	resolved, err := config.LoadMerged(path, os.Environ(), os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "qalum-server: config load failed: %v\n", err)
		os.Exit(2)
	}
	cfg := resolved.Config

	// Startup validation per CFG-003. Fails fast with a specific, actionable
	// message rather than starting in a degraded state.
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "qalum-server: invalid configuration: %v\n", err)
		os.Exit(2)
	}

	// CFG-004: warn on broad public trusted ranges. Emitted before the
	// operational logger is installed, so it shares the stream with the
	// startup errors above rather than the request log below.
	for _, w := range cfg.Warnings() {
		slog.Warn(w)
	}

	// CFG-012: a name outside the key namespace that nonetheless spells a real
	// key. It changed nothing, which is worth saying out loud.
	for _, w := range resolved.Warnings {
		slog.Warn(w)
	}

	logOpts := &logging.Options{Level: slog.LevelInfo, RedactAuth: true}
	logger := logging.New(logOpts)
	slog.SetDefault(logger)

	// The first line of the operational log names the build, so a log handed
	// over with a bug report says which code produced it. Logs only: an error
	// document never carries it (ERR-004).
	logger.Info("qalum-server starting", "version", version)

	// Say which file was read. Without this the only way to tell a loaded
	// configuration from an ignored one is to infer it from the listen
	// addresses, which is how -config went unnoticed.
	if path != "" {
		logger.Info("configuration loaded", "path", path)
	} else {
		logger.Info("no configuration file; using built-in defaults")
	}

	// CFG-014: which keys an override changed and which source won. Never the
	// values — the keys most worth moving out of the file are the secrets.
	for _, line := range resolved.ProvenanceLog() {
		logger.Info("configuration override", "detail", line)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if args.migrateOnly {
		if err := server.MigrateDatabase(ctx, cfg, os.Getenv("QALUM_MIGRATION_RUNTIME_URL")); err != nil {
			logger.Error("database migration failed", "error", err)
			os.Exit(1)
		}
		logger.Info("database migrations complete")
		return
	}

	app, err := server.NewApp(ctx, resolved, version, logger)
	if err != nil {
		logger.Error("server bootstrap failed", "error", err)
		os.Exit(1)
	}
	defer func() { _ = app.Close() }()

	if err := app.Run(ctx); err != nil {
		logger.Error("server stopped with error", "error", err)
		os.Exit(1)
	}
}
