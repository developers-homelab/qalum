---
sidebar_position: 3
title: CLI Plugin 規範與安全邊界
description: Qalum CLI plugin 的完整技術契約：命名規則、目錄探索順序、Metadata JSON 規格、參數與訊號轉交，以及強制安全邊界。
---

# CLI Plugin 規範與安全邊界

Qalum 的 CLI plugin 架構比照 **Docker `cli-plugins`**，官方的 `qalum-compose` 與 `qalum-desktop` 皆完全遵守這份規範。任何團隊或第三方都能用自己偏好的語言（Go、.NET、Rust、Python 等）開發 `qalum <名稱>` 擴充指令。

## 1. 檔名與探索優先序

- **執行檔命名**：Linux／macOS 為 `qalum-<名稱>`（具執行權限的一般檔案或指向一般檔案的 symlink），Windows 為 `qalum-<名稱>.exe`。
- **名稱限制**：必須符合正規表示式 `^[a-z][a-z0-9]*$`（小寫字母開頭，後接小寫英數字）。
- **內建命令優先**：若與任何內建命令或別名（含 `help`、`completion`）撞名，一律判為無效（`builtin`）且不執行。

CLI 依下列固定順序搜尋（**絕不掃描 `PATH`**，也無系統共用目錄）：

```mermaid
flowchart LR
  D1["1. ~/.qalum/config 的 cliPluginsExtraDirs<br/>（僅限絕對路徑；目錄層設定不可指定）"] --> D2["2. <設定目錄>/cli-plugins<br/>（個人自訂 plugin）"]
  D2 --> D3["3. <qalum 執行檔真實目錄>/cli-plugins<br/>（先解析 symlink；官方安裝位置）"]
```

**先找到者勝出（不降級）**：多個目錄存在同名檔案時，只採計最先找到的那一份；就算最先找到的檔案 metadata 無效，也**不會**繼續嘗試後面目錄的同名檔案，避免潛在劫持或誤判版本。

## 2. Metadata 握手契約（`qalum-cli-plugin-metadata`）

執行 `qalum --help` 或準備啟動 plugin 前，CLI 會以單一參數 `qalum-cli-plugin-metadata` 直接呼叫執行檔（不經 shell、無 stdin、Windows 不彈黑窗），並在 **10 秒逾時**、**stdout 上限 1 MiB**（stderr 上限 4 KiB）內讀取一段 JSON：

```json
{
  "SchemaVersion": "0.1.0",
  "Version": "0.9.0",
  "ShortDescription": "Open and manage stacks from qalum-compose.yaml",
  "ShortDescriptions": {
    "en": "Open and manage stacks from qalum-compose.yaml",
    "zh-TW": "依 qalum-compose.yaml 開啟與管理連線組",
    "ja": "qalum-compose.yaml からスタックを開いて管理する"
  },
  "Hidden": false
}
```

| 欄位 | 必填 | 規範 |
|---|---|---|
| `SchemaVersion` | **是** | 須符合 `MAJOR.MINOR.PATCH` 且主版號為 `0` 或 `1`（建議 `"0.1.0"`） |
| `Version` | 否 | Plugin 版本字串 |
| `ShortDescription` | 否 | 預設英文簡介（當 CLI 語系不在 `ShortDescriptions` 時採用） |
| `ShortDescriptions` | 否 | 對應 `en`、`zh-TW`、`ja` 的多語簡介；格式錯誤時靜默忽略不影響有效判定 |
| `Hidden` | 否 | 設為 `true` 時不列於 `qalum --help`，但仍可直接呼叫 |

:::tip Windows 開發提醒
輸出 metadata JSON 時建議將非 ASCII 字元以 `\uXXXX` 跳脫為純 ASCII，避免受到不同 Windows 主控台字碼頁（Code Page）影響；若是 GUI 執行檔（如 .NET Desktop），回應 metadata 時**不應初始化視窗框架**，以確保毫秒級返回。
:::

合法 plugin 在 `qalum --help` 會併入命令列表並於名稱旁加上 `*`；任何不合法的檔案或無法讀取的目錄，會集中顯示於底部的 `Invalid Plugins:` 並標示確切原因（`name`、`builtin`、`metadata-failed`、`metadata-invalid`、`schema-version`、`relative-dir`、`unreadable-dir`、`executable-dir`）。

## 3. 參數、標準串流與訊號轉傳

當使用者執行 `qalum --lang ja myplugin subcmd --flag` 時：
- **原樣轉交 `argv[1:]`**：你的執行檔收到的參數包含前置全域旗標與 plugin 名稱本身（`["--lang", "ja", "myplugin", "subcmd", "--flag"]`）。建議同時相容「經 `qalum <名稱>` 呼叫」與「直接執行 `qalum-<名稱>`」。
- **I/O 與環境變數直通**：`stdin`、`stdout`、`stderr` 與環境變數原樣傳遞。
- **訊號與結束碼忠實回饋**：CLI 會攔截終止訊號並轉發給 plugin 子行程；plugin 的 exit code 原樣成為 `qalum` 的離開碼（遭訊號結束時為 `128 + signal`）。

## 4. 強制架構邊界（Plugin Boundary Contract）

為避免多支程式互相踩踏檔案、私鑰外洩或規格分歧，所有 Qalum plugin 應遵守五條鐵律（官方程式碼庫以 `cmd/qalum-compose/boundary_test.go` 與 `desktop/tests/Qalum.Desktop.Tests/PluginBoundaryTests.cs` 進行自動化靜態檢驗）：

1. **所有操作只走 [Daemon API](./daemon-api-protocol)**：絕不自行解析 `.qalum/config` 或 `qalum-compose.yaml`，把目錄或檔案路徑透過 API 交給 daemon 處理。
2. **絕不讀寫 `~/.qalum/` 下的任何檔案**：Plugin 若需保存自己的介面偏好，請使用專屬目錄（例如 Desktop 使用 `QALUM_DESKTOP_HOME`）。
3. **絕不透過子行程執行 `qalum` CLI**：Daemon 未啟動時應友善提示使用者執行 `qalum daemon start` 並回傳非零狀態碼。
4. **自行推算 IPC 端點並做版本協商**：依 `QALUM_CONFIG_HOME`／`~/.qalum` 計算 socket 或 named pipe，啟動先呼叫 `GET /_ping` 檢查 `API-Version` 與 `Min-API-Version`。
5. **繼承 CLI 的語言與互動設定**：以命令列帶入的 `--lang`／`--interactive`／`--no-interactive` 為最優先；未指定時讀取 `GET /v1.2/info` 的 `language` 與 `interactive` 欄位。
