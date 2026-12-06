---
sidebar_position: 4
title: 最初の Qalum プラグインを実装する
description: 完全 Go チュートリアル：公式の境界仕様に準拠した qalum-watch プラグインを作成し、3 言語 Metadata、クロスプラットフォーム IPC 接続、バージョンネゴシエーション、イベント監視、インストールと動作確認まで実践します。
---

# 最初の Qalum プラグインを実装する

このチュートリアルでは、仕様に完全準拠したクロスプラットフォームのプラグイン **`qalum-watch`**（実行コマンドは `qalum watch`）をゼロから実装します。ローカルの daemon に接続し、API バージョンを確認したうえで、トンネル状態の変化イベントをリアルタイムにストリーム表示します。

## ステップ 1：エンドポイント算出を実装する（`endpoint.go`）

[Daemon API プロトコル](./daemon-api-protocol) の規則に従い、Unix Socket または Windows Named Pipe を算出します。`internal/cli/config` などの内部パッケージには一切依存しません。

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
		scope := hex.EncodeToString(sum[:4]) // 先頭 8 文字の小文字 16 進数
		return `\\.\pipe\qalum-daemon-` + scope, nil
	}
	return filepath.Join(clean, "run", "daemon.sock"), nil
}
```

## ステップ 2：クロスプラットフォーム HTTP over IPC Transport

Unix 用と Windows 用の 2 つのビルドファイルを作成します（Windows では `go get github.com/Microsoft/go-winio` が必要です）。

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

## ステップ 3：Metadata・バージョンネゴシエーション・イベント監視を実装する（`main.go`）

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
	// 1. CLI の metadata プローブに最優先で応答する（他リソースを起動せず高速に返すこと）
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

	// 2. GET /_ping で daemon の生存確認と対応 API バージョン取得を行う（Host: qalum-daemon 必須）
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

	// 3. GET /v1.0/events ストリームを購読し、Ctrl-C を捕捉して安全に終了する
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

> 発展的な引数パースのヒント：ユーザーが `qalum --lang ja watch --json` と入力した場合、プログラムが受け取る `os.Args[1:]` は `["--lang", "ja", "watch", "--json"]` です。本格的な実装例は公式リポジトリの `cmd/qalum-compose/cli.go` を参照してください。

## ステップ 4：ビルドして動作確認する

ビルドした実行ファイルを `~/.qalum/cli-plugins/` に置きます（開発中はリポジトリの `bin/cli-plugins/` に置くこともできます）。

```bash title="Linux / macOS"
mkdir -p ~/.qalum/cli-plugins
go build -o ~/.qalum/cli-plugins/qalum-watch .
chmod +x ~/.qalum/cli-plugins/qalum-watch

qalum --help          # 一覧に watch* と対応言語の説明が表示されるはず
qalum daemon start
qalum watch
```

```powershell title="Windows PowerShell"
New-Item -ItemType Directory -Force "$env:USERPROFILE\.qalum\cli-plugins" | Out-Null
go build -o "$env:USERPROFILE\.qalum\cli-plugins\qalum-watch.exe" .

qalum --help
qalum watch
```

## 公開前品質チェックリスト

- [ ] `qalum-<name> qalum-cli-plugin-metadata` が 1 秒以内に有効な JSON を出力し、`SchemaVersion` が `"0.1.0"` で終了コード `0` を返すこと。
- [ ] すべてのリクエストに `Host: qalum-daemon` を付与し、`Origin`／`Referer` を一切含めないこと。
- [ ] JSON パーサーが将来のバージョンで追加される未知フィールドを安全に無視できること。
- [ ] `~/.qalum/` を読み書きせず、`qalum` 実行ファイルも呼び出さないことを検証する自動静的境界テストを追加済みであること。
- [ ] Daemon 未起動時に `qalum daemon start` の実行をわかりやすく案内すること。
