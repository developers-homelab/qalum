---
sidebar_position: 4
title: 動手實作你的第一個 Qalum Plugin
description: 完整 Go 教學：實作符合官方邊界規範的 qalum-watch plugin，涵蓋三語 Metadata、跨平台 IPC 連線、版本協商、事件監看與安裝測試。
---

# 動手實作你的第一個 Qalum Plugin

本教學帶你從零寫出一支完全符合規範的跨平台 plugin——**`qalum-watch`**（執行指令為 `qalum watch`），它會連線至本機 daemon，確認 API 版本後即時串流顯示每一筆通道狀態變化。

## 步驟一：建立端點推導（`endpoint.go`）

依照 [Daemon API 協定](./daemon-api-protocol) 的規則推算 Unix Socket 或 Windows Named Pipe，不依賴任何 `internal/cli/config` 套件：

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
		scope := hex.EncodeToString(sum[:4]) // 前 8 碼小寫十六進位
		return `\\.\pipe\qalum-daemon-` + scope, nil
	}
	return filepath.Join(clean, "run", "daemon.sock"), nil
}
```

## 步驟二：跨平台 HTTP over IPC Transport

分別建立 Unix 與 Windows 兩個建置檔案（Windows 需 `go get github.com/Microsoft/go-winio`）：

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

## 步驟三：實作 Metadata、版本協商與事件監看（`main.go`）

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
	// 1. 優先回應 CLI 的 metadata 探測（必須快速返回、不啟動其他資源）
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

	// 2. 透過 GET /_ping 確認 daemon 存活並取得支援的 API 版本（必帶 Host: qalum-daemon）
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

	// 3. 訂閱 GET /v1.0/events 串流，攔截 Ctrl-C 優雅退出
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

> 進階參數解析提示：當使用者輸入 `qalum --lang ja watch --json` 時，程式收到的 `os.Args[1:]` 是 `["--lang", "ja", "watch", "--json"]`。完整做法可參考官方儲存庫的 `cmd/qalum-compose/cli.go`。

## 步驟四：編譯並實測

將執行檔放進 `~/.qalum/cli-plugins/`（開發期間也可放在 repo 的 `bin/cli-plugins/`）：

```bash title="Linux / macOS"
mkdir -p ~/.qalum/cli-plugins
go build -o ~/.qalum/cli-plugins/qalum-watch .
chmod +x ~/.qalum/cli-plugins/qalum-watch

qalum --help          # 清單應出現 watch* 與對應語系說明
qalum daemon start
qalum watch
```

```powershell title="Windows PowerShell"
New-Item -ItemType Directory -Force "$env:USERPROFILE\.qalum\cli-plugins" | Out-Null
go build -o "$env:USERPROFILE\.qalum\cli-plugins\qalum-watch.exe" .

qalum --help
qalum watch
```

## 上架前品質檢核表

- [ ] `qalum-<name> qalum-cli-plugin-metadata` 在 1 秒內輸出合法 JSON、`SchemaVersion` 為 `"0.1.0"` 且 exit `0`。
- [ ] 所有請求皆帶 `Host: qalum-daemon` 且不附帶 `Origin`／`Referer`。
- [ ] JSON 解析器能安全忽略未來版本新增的未知欄位。
- [ ] 已加上自動化靜態邊界測試，確保不讀寫 `~/.qalum/` 亦不執行 `qalum` 執行檔。
- [ ] Daemon 未啟動時明確指引執行 `qalum daemon start`。
