---
sidebar_position: 2
title: Daemon API v1.2 端點完整參考
description: Qalum Daemon API v1.2 全端點速查：系統與事件、通道、檢視重播、設定與目錄層、連線組、登入金鑰與 Remote。
---

# Daemon API v1.2 端點完整參考

所有路徑均應加上協商後的版本前綴（如 `/v1.2/...`）並附帶 `Host: qalum-daemon`。完整欄位型別與範例可直接參閱 OpenAPI 3.1 規格檔：[`qalum-daemon.yaml`](/qalum-daemon.yaml)。

> **關於 `?dir=<絕對路徑>&scope=local|global`（v1.2）**：Daemon 行程本身永不使用自己的工作目錄。未帶 `dir` 時一律只讀寫使用者層設定；帶入已存在的絕對路徑 `dir` 後，daemon 會向上尋找 `.qalum/config` 並套用與 CLI 相同的合併與安全檢查規則。

## 1. 系統、版本、事件與診斷

| 方法 | 路徑 | 回應 | 說明 |
|---|---|---|---|
| `GET` | `/_ping` | `200 text/plain` (`OK`) | 確認存活並透過 `API-Version`、`Min-API-Version` 標頭協商版本 |
| `GET` | `/v1.2/version` | `VersionInfo` | 回傳 `api_version`、`min_api_version`、`version`、`os`、`arch` |
| `GET` | `/v1.2/info` | `Status` | 回傳 `pid`、`socket`、`config_home`、`tunnels`、`idle_in_ms`、`idle_paused`、`subscribers`、`language`、`interactive`、`version`、`since` |
| `GET` | `/v1.2/events` | **NDJSON** `DaemonEvent` | 推送即時事件：`tunnel`（`created`/`state`/`removed`/`warning`）、`daemon`（`stopping`）、`config`（`changed`，附 `resource: servers\|connections\|stacks`）、`credentials`（`changed`）、`remote`（`changed`） |
| `POST` | `/v1.2/shutdown` | `204` | 先回應 204，再關閉全部通道並結束 daemon |
| `GET` | `/v1.2/diagnostics` | `DiagnosticResult[]` | 支援 `?dir=&scope=`；執行與 `qalum doctor --json` 相同的檢查（不讀 `QALUM_TOKEN`） |

## 2. 通道管理與日誌

| 方法 | 路徑 | 回應 | 說明 |
|---|---|---|---|
| `GET` | `/v1.2/tunnels` | `200 TunnelInfo[]` | 依名稱排序列出全部通道（含 `origin`、`instance_id`、`scope`、`dir`、`stack`、`stack_connection`） |
| `POST` | `/v1.2/tunnels` | `201 TunnelInfo`（背景）<br/>`200` **NDJSON** `ConnectMessage`（前景） | 依 `TunnelSpec` 開啟通道；已執行回 `409 already_running`；未連上回 `502 not_connected` |
| `DELETE` | `/v1.2/tunnels` | `200 TunnelInfo[]` | 關閉所有通道並回傳關閉清單 |
| `GET` | `/v1.2/tunnels/{name}` | `200 TunnelInfo` | 取得單一通道狀態（`404 no_such_tunnel`） |
| `DELETE` | `/v1.2/tunnels/{name}` | `200 TunnelInfo` | 等待該通道完全關閉後回傳最終狀態 |
| `GET` | `/v1.2/tunnels/{name}/logs` | **NDJSON** `LogLine` | 輸出記憶體保留日誌；加 `?follow=true` 持續接收新行 |

```json title="POST /v1.2/tunnels 請求範例（預設使用本機已存裝置金鑰，私鑰絕不經過 IPC）"
{
  "name": "demo",
  "server": "work",
  "credential": { "kind": "stored" },
  "app": "demo",
  "accept_random": false,
  "service_host": "127.0.0.1",
  "service_port": 3000,
  "service_protocol": "http",
  "detach": true,
  "inspect": { "enabled": true, "max_entries": 200, "max_bytes": 52428800 }
}
```

若要使用 API Key，將 `credential` 改為 `{ "kind": "token", "token": "pthk_...", "server_host": "https://control.example.com" }`（token 絕不會回寫於回應、事件或日誌中）。

## 3. 請求檢視、重播與本機檢視網頁

| 方法 | 路徑 | 回應 | 說明 |
|---|---|---|---|
| `GET` | `/v1.2/tunnels/{name}/exchanges` | `ExchangeList` 或 **NDJSON** `ExchangeMessage` | 支援 `?full=true`（含完整 payload）與 `?follow=true`（先傳歷史摘要與 `stats` 分界，再推即時事件） |
| `DELETE` | `/v1.2/tunnels/{name}/exchanges` | `200 Stats` | 清空該通道所有已錄製請求 |
| `GET` | `/v1.2/tunnels/{name}/exchanges/{id}` | `200 ExchangeDetail` | 查詢單筆完整標頭、body（`utf8` 或 `base64`）、標頭改寫差異與 WebSocket 訊息 |
| `POST` | `/v1.2/tunnels/{name}/exchanges/{id}/replay` | `201 Exchange` | 傳入 `ReplaySpec`（`{}` 表原樣重播）；不可重播回 `409 not_replayable`，上游不通回 `502 replay_failed` |
| `PUT` | `/v1.2/tunnels/{name}/recording` | `200 Stats` | 傳入 `{"enabled": true\|false}` 即時開關錄製 |
| `POST` | `/v1.2/inspector/sessions` | `200 WebInfo` | 啟動本機檢視器並核發 60 秒一次性登入連結（可傳 `{"port": 4653, "lang": "zh-TW"}`；埠佔用回 `409 port_in_use` 附 `web.free_port`） |
| `DELETE` | `/v1.2/inspector/sessions` | `200 WebInfo` | 立即登出所有已開啟檢視網頁的瀏覽器 |

## 4. 設定、目錄層設定與已存連線

下列端點皆支援 `?dir=&scope=`（`/local-config` 的 `GET` 必填 `dir`）：

| 方法 | 路徑 | 說明 |
|---|---|---|
| `GET` / `POST` | `/v1.2/local-config` | 向上尋找目錄層設定（回 `{root, file}`），或建立新的 `<dir>/.qalum/config`（已存在回 `409 local_config_exists`） |
| `GET` / `POST` | `/v1.2/servers` | 列出已存伺服器與金鑰狀態（`approved\|pending\|none`），或新增伺服器（同名 `409 server_exists`、同址 `409 server_host_taken`） |
| `GET` / `PATCH` / `DELETE` | `/v1.2/servers/{name}` | 讀取、更新位址或刪除伺服器（刪除伺服器不移除裝置金鑰） |
| `PUT` | `/v1.2/current-server` | 切換預設伺服器（`{"server": "work"}`） |
| `GET` / `POST` | `/v1.2/connections` | 列出或新增已存連線（目錄層支援 `service_auto`、`service_dir`、`service_port_range`） |
| `GET` / `PUT` / `DELETE` | `/v1.2/connections/{name}` | 讀取、覆寫設定或刪除已存連線 |
| `POST` | `/v1.2/connections/{name}/rename` | 改名（`{"name": "shop"}`）並同步搬移 Remote 與 daemon 狀態；通道執行中回 `409 tunnel_running` |
| `POST` | `/v1.2/connections/{name}/connect` | 以已存連線開啟通道（`ConnectRequest`：`detach`、`server`、`pid`、`no_check`、`overrides`；多候選自動 Port 回 `409 auto_port_ambiguous` 並附 `candidates`） |

## 5. 連線組（Stacks）

| 方法 | 路徑 | 說明 |
|---|---|---|
| `GET` / `POST` | `/v1.2/stacks` | 列出已登記連線組；或傳入 `{"file": "..."}`／`{"dir": "..."}` 驗證登記（加 `?dry_run=true` 只驗證不登記） |
| `GET` / `DELETE` | `/v1.2/stacks/{stack}` | 重讀 compose 檔並回傳各連線與孤兒通道狀態；`DELETE` 會先關閉全部通道（含孤兒）再取消登記，不動原 YAML 檔 |
| `POST` | `/v1.2/stacks/{stack}/up` | 依相依順序開啟（`StackUpRequest`：`connections`、`profiles`、`server`、`detach`、`pids`；前景模式回傳 **NDJSON** `StackMessage` 串流） |
| `POST` | `/v1.2/stacks/{stack}/down` | 依反向相依順序關閉通道；可帶 `{"remove_orphans": true}` |

## 6. 登入流程與金鑰

| 方法 | 路徑 | 說明 |
|---|---|---|
| `POST` | `/v1.2/logins` | 啟動裝置金鑰登入，回傳 **NDJSON** `LoginEvent`（`started` → `message`/`approve`/`question` → `done`/`error`；同時僅限一個進行中登入，`409 login_in_progress`） |
| `POST` | `/v1.2/logins/{id}/answer` | 回覆 `question`（確認碼或新伺服器名稱），body `{"answer": "..."}` |
| `DELETE` | `/v1.2/logins/{id}` | 取消進行中的登入 |
| `GET` | `/v1.2/credentials` | 列出使用者層伺服器的裝置金鑰公開中繼資料（狀態、ID、指紋、帳號；絕無私鑰） |
| `DELETE` | `/v1.2/credentials/{server}` | 於伺服器撤銷裝置金鑰並移除本機金鑰檔（登入／配對進行中回 `409 credential_busy`） |

## 7. Qalum Remote

| 方法 | 路徑 | 說明 |
|---|---|---|
| `GET` | `/v1.2/remote` | 列出各伺服器 Remote 狀態（`RemoteStatus[]`） |
| `PUT` | `/v1.2/remote/{server}` | 開關 `enabled` 或 `manage_connections`（可單獨傳送其一；未配對開 `enabled` 回 `422 not_paired`） |
| `POST` | `/v1.2/remote/{server}/pairings` | 發起 Remote 裝置配對，回傳 **NDJSON** `RemotePairingEvent`（`approve` 含網址與 8 碼代碼 → `done`/`error`；不自動開啟 Remote） |
| `GET` / `PUT` | `/v1.2/remote/{server}/connections` · `/{name}` | 查詢或切換單一連線的允許狀態（`{"allowed": true\|false}`；加 `?dir=&scope=local` 操作目錄層授權） |
