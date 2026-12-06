---
sidebar_position: 4
title: Build Your First Qalum Plugin
description: Complete Go tutorial for building a boundary-compliant qalum-watch plugin covering trilingual metadata, cross-platform IPC, version negotiation, live event streaming, and installation.
---

# Build Your First Qalum Plugin

This tutorial walks you through building a spec-compliant, cross-platform plugin from scratch—**`qalum-watch`** (invoked as `qalum watch`)—which connects to the local daemon, negotiates the API version, and streams every tunnel state change live.

## Step 1: Derive the Daemon Endpoint (`endpoint.go`)

Compute the Unix socket or Windows Named Pipe path according to the [Daemon API Protocol](./daemon-api-protocol), without importing any `internal/cli/config` package:

```go title="endpoint.go"
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
)

func daemonEndpoint() (string, error) {
	home := os.Getenv("QALUM_CONFIG_HOME")
	if home == "" {
		u, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(u, ".qalum")
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	clean := filepath.Clean(abs)

	if runtime.GOOS == "windows" {
		sum := sha256.Sum256([]byte(clean))
		scope := hex.EncodeToString(sum[:4]) // First 8 lowercase hex characters
		return `\\.\pipe\qalum-daemon-` + scope, nil
	}
	return filepath.Join(clean, "run", "daemon.sock"), nil
}
```

## Step 2: Cross-Platform HTTP-over-IPC Transport

Create separate build-tagged files for Unix and Windows (on Windows, run `go get github.com/Microsoft/go-winio`):

```go title="transport_unix.go"
//go:build !windows

package main

import (
	"context"
	"net"
	"net/http"
)

func newDaemonClient(endpoint string) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", endpoint)
			},
		},
	}
}
```

```go title="transport_windows.go"
//go:build windows

package main

import (
	"context"
	"net"
	"net/http"

	"github.com/Microsoft/go-winio"
)

func newDaemonClient(endpoint string) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return winio.DialPipeContext(ctx, endpoint)
			},
		},
	}
}
```

## Step 3: Implement Metadata, Version Negotiation & Event Streaming (`main.go`)

```go title="main.go"
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
)

type pluginMetadata struct {
	SchemaVersion     string            `json:"SchemaVersion"`
	Version           string            `json:"Version"`
	ShortDescription  string            `json:"ShortDescription"`
	ShortDescriptions map[string]string `json:"ShortDescriptions"`
}

type daemonEvent struct {
	Type   string `json:"type"`
	Action string `json:"action"`
	Name   string `json:"name,omitempty"`
	Time   string `json:"time"`
}

func main() {
	// 1. Respond to the CLI metadata probe first (must return quickly without initializing resources)
	if len(os.Args) == 2 && os.Args[1] == "qalum-cli-plugin-metadata" {
		_ = json.NewEncoder(os.Stdout).Encode(pluginMetadata{
			SchemaVersion:    "0.1.0",
			Version:          "0.1.0",
			ShortDescription: "Stream live tunnel events from the qalum daemon",
			ShortDescriptions: map[string]string{
				"en":    "Stream live tunnel events from the qalum daemon",
				"zh-TW": "即時監看 qalum daemon 的通道狀態事件",
				"ja":    "qalum デーモンのトンネルイベントをリアルタイム表示する",
			},
		})
		return
	}

	endpoint, err := daemonEndpoint()
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ cannot resolve daemon endpoint: %v\n", err)
		os.Exit(1)
	}
	client := newDaemonClient(endpoint)

	// 2. Check daemon liveness and API version via GET /_ping (Host: qalum-daemon is required)
	pingReq, _ := http.NewRequest(http.MethodGet, "http://qalum-daemon/_ping", nil)
	pingReq.Host = "qalum-daemon"
	pingResp, err := client.Do(pingReq)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗ qalum daemon is not running; start it with: qalum daemon start")
		os.Exit(1)
	}
	apiVer := pingResp.Header.Get("API-Version")
	_ = pingResp.Body.Close()
	fmt.Fprintf(os.Stderr, "Connected to qalum daemon (API %s)\n", apiVer)

	// 3. Subscribe to GET /v1.0/events and exit cleanly on Ctrl-C
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	evReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://qalum-daemon/v1.0/events", nil)
	evReq.Host = "qalum-daemon"
	evResp, err := client.Do(evReq)
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ failed to subscribe events: %v\n", err)
		os.Exit(1)
	}
	defer evResp.Body.Close()

	scanner := bufio.NewScanner(evResp.Body)
	for scanner.Scan() {
		var ev daemonEvent
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			continue
		}
		fmt.Printf("[%s] %s.%s %s\n", ev.Time, ev.Type, ev.Action, ev.Name)
	}
}
```

> Advanced argument parsing tip: When a user runs `qalum --lang ja watch --json`, your binary receives `["--lang", "ja", "watch", "--json"]` in `os.Args[1:]`. For a complete reference implementation, see `cmd/qalum-compose/cli.go` in the official repository.

## Step 4: Build & Test

Place the compiled binary in `~/.qalum/cli-plugins/` (during development, you can also put it in the repository's `bin/cli-plugins/`):

```bash title="Linux / macOS"
mkdir -p ~/.qalum/cli-plugins
go build -o ~/.qalum/cli-plugins/qalum-watch .
chmod +x ~/.qalum/cli-plugins/qalum-watch

qalum --help          # Should list watch* with the localized description
qalum daemon start
qalum watch
```

```powershell title="Windows PowerShell"
New-Item -ItemType Directory -Force "$env:USERPROFILE\.qalum\cli-plugins" | Out-Null
go build -o "$env:USERPROFILE\.qalum\cli-plugins\qalum-watch.exe" .

qalum --help
qalum watch
```

## Pre-Release Quality Checklist

- [ ] `qalum-<name> qalum-cli-plugin-metadata` outputs valid JSON with `SchemaVersion` set to `"0.1.0"` and exits `0` within 1 second.
- [ ] Every request sends `Host: qalum-daemon` and omits `Origin` and `Referer`.
- [ ] JSON deserialization safely ignores unknown fields added in future API versions.
- [ ] Automated static boundary tests verify that the plugin neither reads/writes `~/.qalum/` nor executes the `qalum` binary.
- [ ] When the daemon is stopped, the plugin clearly tells the user to run `qalum daemon start`.
