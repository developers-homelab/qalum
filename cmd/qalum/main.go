// Command qalum is the client CLI and daemon. It MUST NOT import
// internal/server (CD-071, §3.4 of the CLI design — the Client and Server
// are distinct conformance classes).
package main

import (
	"os"

	"github.com/developers-homelab/qalum/internal/cli/commands"
)

func main() {
	os.Exit(commands.Execute())
}
