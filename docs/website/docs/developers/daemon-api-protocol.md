---
sidebar_position: 1
title: Daemon API 協定基礎（連線、安全與串流）
description: 深入 Qalum Daemon 本機 Owner-Only IPC 傳輸、Windows SDDL 與 Unix Socket 權限、端點計算規則、版本協商、NDJSON 串流與錯誤結構。
---

# Daemon API 協定基礎（連線、安全與串流）

**本篇適用對象**：需要以程式自動化控制本機通道、開發自訂監控工具，或撰寫 Qalum CLI plugin 的工程師。完整 OpenAPI 3.1 規格檔請直接下載 [`qalum-daemon.yaml`](/qalum-daemon.yaml)。

Qalum Daemon API 採用與 Docker Engine API 相同的設計哲學：**HTTP/1.1 REST over 本機 IPC** + **路徑版本前綴（`/v1.2/...`）** + **chunked NDJSON 即時串流**。無論是 `qalum` CLI、`qalum-compose` 或 Qalum Desktop，全都是這套協定的標準客戶端。

## 1. 為什麼不開 TCP 連接埠？本機安全傳輸設計

Daemon **永遠不監聽任何 TCP 埠（連 `127.0.0.1` 都不開）**，因為任何同機其他帳號都能連上 loopback 連接埠。取而代之的是作業系統原生的「單一擁有者專屬 IPC」：

| 平台 | IPC 端點位置 | 作業系統權限與實作細節 |
|---|---|---|
| **Linux / macOS** | `<設定目錄>/run/daemon.sock` | 先建立 `0700` 的 `run/` 目錄再 `bind()`（原子互斥，杜絕 TOCTOU 競態），隨後設為 `0600`。路徑受核心 `sockaddr_un.sun_path` 上限限制：**Linux 107 bytes、macOS 103 bytes**，超長須改設較短的 `QALUM_CONFIG_HOME` |
| **Windows** | `\\.\pipe\qalum-daemon-<scope>` | Named Pipe 附加保護型 SDDL `D:P(A;;GA;;;<UserSID>)(A;;GA;;;SY)`（停用權限繼承，只開放目前登入使用者 SID 與 LocalSystem 完全控制，等同 Unix `0600`） |

### 端點推導公式（所有客戶端必遵守）

Daemon 沒有覆寫端點的環境變數——**一個設定目錄固定對應一個 daemon**（想連另一個 daemon 就是切換 `QALUM_CONFIG_HOME`；`QALUM_HOST` 僅供 API Key 使用，絕不參與端點計算）：

1. 取得目錄：`QALUM_CONFIG_HOME`（若未設定則為 `~/.qalum`，Windows 取 `%USERPROFILE%\.qalum`）。
2. 轉為**絕對路徑並正規化**（等同 Go `filepath.Clean(filepath.Abs(home))`，移除尾端斜線、保留原始大小寫）。
3. **Windows 計算 `<scope>`**：將正規化路徑以 UTF-8 編碼取 **SHA-256**，截取**前 4 bytes（8 個小寫十六進位字元）**。

快速驗證本機端點：

```bash
qalum daemon status --json
# 即使 daemon 未啟動，回應的 socket 欄位也會印出確切路徑
```

## 2. 防跨站與防重導安全中介層

每一個送入 daemon 的 HTTP 請求都會先經過三層中介檢查（對應原始碼 `internal/cli/daemon/server.go`）：

1. **活躍計時器（`activity`）**：任何進行中的請求都會暫緩閒置倒數，直到回應結束才重新計時。
2. **Host 與來源檢查（`checkOrigin`，比照 Tailscale LocalAPI）**：
   - `Host` 標頭（移除埠號後）**必須精確等於 `qalum-daemon`**，否則回傳 **`403 Forbidden`**（`error_code: "forbidden"`）。
   - **禁止攜帶 `Origin` 或 `Referer`**：只要出現任一標頭一律回傳 **`403 Forbidden`**，防範惡意網頁透過被轉發的 socket 進行跨站呼叫。
3. **版本前綴剝離（`versioned`）**：解析 `/v<major>.<minor>/...` 並驗證是否在 daemon 支援範圍內。

```bash title="Linux / macOS 用 curl 實測呼叫"
SOCK="$(qalum daemon status --json | jq -r .socket)"
curl --unix-socket "$SOCK" -H "Host: qalum-daemon" http://qalum-daemon/v1.2/info
```

## 3. API 版本協商與向前相容原則

目前 Daemon 支援範圍為 **`Min-API-Version: 1.0`** 到 **`API-Version: 1.2`**：

1. 客戶端啟動時先呼叫 **`GET /_ping`**（不帶版本前綴），從回應標頭取得 `API-Version` 與 `Min-API-Version`。
2. 選取「雙方皆支援的最高版本」作為後續所有路徑前綴（如 `/v1.2/tunnels`）；超出範圍會收到 `400 api_version_unsupported`。
3. **欄位演進規則**：新增 JSON 欄位**不會**升版，客戶端反序列化時**必須忽略未知欄位**；只有移除欄位或變更語意才會升級版本。

| 版本 | 新增里程碑 |
|---|---|
| `1.0` | 系統資訊、通道生命週期、即時事件、日誌、請求檢視與重播、本機檢視網頁、登入串流、Remote 開關 |
| `1.1` | 使用者層設定 CRUD（伺服器、連線、改名）、環境診斷（`/diagnostics`）、金鑰管理（`DELETE /credentials/{server}`）、Remote 配對與連線權限、`config`/`credentials`/`remote` 事件 |
| `1.2` | 目錄層設定（`dir`/`scope` 參數與 `/local-config`）、自動 Port 與多重候選（`candidates`/`pid`）、連線組全套端點（`/stacks`）、連線單次覆蓋（`overrides`）、`Status` 回報 `language`/`interactive` |

## 4. NDJSON 串流與事件背壓保護

所有長連線端點皆回傳 `Content-Type: application/x-ndjson`（每行一個獨立 JSON 物件，寫完立即 flush）：

- **關閉連線即取消／結束**：對非分離（`detach: false`）的開通道或連線組 `up` 串流，關閉 HTTP 連線等同通知 daemon 立即關閉本次開啟的通道；對 `/logins` 或 `/pairings` 串流，關閉連線即放棄流程且不寫入任何金鑰。
- **事件訂閱背壓（`GET /events`）**：
  - 訂閱啟動時**不會**先補發歷史快照——正確同步模式為：**先開 `/events` → 再呼叫 `GET /tunnels`（與其他列表）→ 套用後續事件**。
  - 每位訂閱者的事件緩衝區上限為 **256 筆**；若消費太慢導致緩衝滿溢，daemon 會主動斷開該訂閱（避免客戶端拿到有缺漏的狀態流）。客戶端偵測到斷線後，應重新連線並重拉快照。
  - 只要有任一客戶端訂閱 `/events`，daemon 會自動暫停閒置自動關閉倒數（`GET /info` 的 `idle_paused` 顯示 `"subscribers"`）。

## 5. 統一錯誤模型（`APIError`）

包括 `404` 與 `405 Method Not Allowed`（附帶 `Allow` 標頭）在內，所有錯誤均回傳一致的 JSON 結構：

```json
{
  "error": "\"demo\" is already connected; run qalum disconnect demo first",
  "error_code": "already_running",
  "exit_code": 2,
  "tunnel": { "name": "demo", "state": "connected", "local": 3000 }
}
```

- `error`：給除錯與日誌看的英文說明句。
- `error_code`：穩定的機器識別碼，多語客戶端應依此鍵自行顯示對應語言文案。
- `exit_code`：對應的 CLI 離開狀態碼（0–6）。
- **情境附帶欄位**：`tunnel`（衝突或失敗通道）、`exchange`（重播失敗紀錄）、`web`（埠被佔用時附 `free_port`）、`candidates`（`auto_port_ambiguous` 的候選本機服務清單）、`connection`（連線組失敗的那一條）、`server`（連線組 `401 not_logged_in` 時附缺金鑰伺服器的 `name` 與 `host`，可直接交給 `POST /logins`）。

### 全數 `error_code` 分類索引

| 分類 | 錯誤代碼 |
|---|---|
| **協定與路由** | `bad_request`、`api_version_unsupported`、`forbidden`、`not_found` |
| **通道與本機埠** | `already_running`、`no_such_tunnel`、`not_connected`、`tunnel_running`、`local_port_not_listening`、`auto_port_needs_local_config`、`auto_port_ambiguous` |
| **設定與目錄層** | `config_unreadable`、`config_unwritable`、`server_not_found`、`server_exists`、`server_host_taken`、`connection_not_found`、`connection_exists`、`local_config_not_found`、`local_config_exists` |
| **登入與金鑰** | `not_logged_in`、`no_credential`、`invalid_credential`、`credential_busy`、`login_in_progress`、`no_such_login`、`no_question` |
| **檢視與重播** | `no_such_exchange`、`not_replayable`、`replay_failed`、`port_in_use` |
| **Remote** | `not_paired`、`pairing_in_progress`、`remote_target_unavailable` |
| **連線組（Stacks）** | `stack_not_found`、`stack_exists`、`stack_invalid`、`stack_file_not_found`、`stack_name_changed` |

:::note 關於客戶端與 Server 之間的通道底層協定（Wire Protocol）
Daemon 與 `qalum-server` 之間的 WebSocket 控制通道（`/connect`）目前支援第 2 與第 3 版協定（交握自動協商）：
- 單一 body chunk 上限 **32 KiB**、單一 frame 上限 **256 KiB**。
- **協定第 3 版（0.7.0+）**將本文改以 4-byte binary header（`0x01 | flags | uint16_be(sidLen) | sid | rawPayload`）傳送，省去 33% Base64 膨脹，並引入每條串流獨立的流量控制視窗（`StreamWindow = 4 MiB`、`WindowGrant = 1 MiB`），避免單一慢速下載拖慢同通道其他請求。
:::
