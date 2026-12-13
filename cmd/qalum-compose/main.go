// Command qalum-compose is the compose plugin (ST-032 … ST-034): the CLI
// plugin (CD-129) behind `qalum compose up|down|ps|logs|config`.
//
// It is a thin client of the daemon API (docs/api/qalum-daemon.yaml, 1.2):
// the daemon reads, checks and runs the stack file; this program only asks it
// to, and prints what it answers. It never reads or writes the config home,
// never parses a stack file and never runs the qalum CLI (ST-034); the
// boundary test (boundary_test.go) holds it to that.
//
// Development build, next to bin/qalum(.exe) so the CLI finds it (CD-129):
//
//	go build -o bin/cli-plugins/qalum-compose.exe ./cmd/qalum-compose   # Windows
//	go build -o bin/cli-plugins/qalum-compose ./cmd/qalum-compose       # Linux, macOS
//
// Release builds come from ci/build-binaries.sh compose.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// version is set by the release build (-X main.version=v<version>); the CLI
// and its plugins share one version.
var version = "v0.10.0-dev"

func main() {
	// Ctrl-C ends an attached `up` by closing its stream, which is what tells
	// the daemon to close the tunnels that run opened (ST-022).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := execute(ctx, os.Args[1:], systemEnvironment())
	stop()
	os.Exit(code)
}
