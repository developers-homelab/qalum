// Command fakeplugin stands in for a CLI plugin in integration tests (CD-129).
// The tests build it with go build and copy it to qalum-<name>; it starts
// no process of its own.
//
// What it does is read from $QALUM_FAKE_PLUGIN_DIR/<name>.json, where <name>
// comes from its own file name; without that file it is a valid plugin that
// echoes and exits 0.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type behaviour struct {
	// Metadata is printed for qalum-cli-plugin-metadata as it is; empty
	// prints a valid document.
	Metadata string `json:"metadata"`
	// MetadataExit is the exit code after printing the metadata.
	MetadataExit int `json:"metadataExit"`
	// MetadataDelayMS holds the metadata answer back this long.
	MetadataDelayMS int `json:"metadataDelayMS"`
	// Exit is the exit code of a run.
	Exit int `json:"exit"`
	// Kill makes a run end itself with os.Kill instead of exiting.
	Kill bool `json:"kill"`
	// ReadStdin makes a run read stdin to its end and report it.
	ReadStdin bool `json:"readStdin"`
}

// report is what a run prints on stdout.
type report struct {
	Name  string   `json:"name"`
	Exe   string   `json:"exe"`
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
	Env   []string `json:"env"`
}

func main() {
	exe, _ := os.Executable()
	name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(exe), "qalum-"), ".exe")

	var b behaviour
	if dir := os.Getenv("QALUM_FAKE_PLUGIN_DIR"); dir != "" {
		if data, err := os.ReadFile(filepath.Join(dir, name+".json")); err == nil {
			if err := json.Unmarshal(data, &b); err != nil {
				fmt.Fprintln(os.Stderr, "fakeplugin: bad behaviour file:", err)
				os.Exit(99)
			}
		}
	}

	if len(os.Args) == 2 && os.Args[1] == "qalum-cli-plugin-metadata" {
		time.Sleep(time.Duration(b.MetadataDelayMS) * time.Millisecond)
		if b.Metadata == "" {
			b.Metadata = `{"SchemaVersion":"0.1.0","Version":"1.0.0","ShortDescription":"Fake plugin ` + name + `"}`
		}
		fmt.Print(b.Metadata)
		os.Exit(b.MetadataExit)
	}

	var stdin []byte
	if b.ReadStdin {
		stdin, _ = io.ReadAll(os.Stdin)
	}
	_ = json.NewEncoder(os.Stdout).Encode(report{Name: name, Exe: exe, Args: os.Args[1:], Stdin: string(stdin), Env: os.Environ()})
	if b.Kill {
		p, _ := os.FindProcess(os.Getpid())
		_ = p.Signal(os.Kill)
		time.Sleep(10 * time.Second)
	}
	os.Exit(b.Exit)
}
