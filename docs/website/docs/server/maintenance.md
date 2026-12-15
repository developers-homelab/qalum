---
sidebar_position: 6
title: 備份、升級、監控與疑難排解
description: Qalum Server 上線後的日常維運指南：備份與安全升級守則、稽核封存驗鏈、健康檢查與 Prometheus 指標，以及常見問題對照排解表。
---

# 備份、升級、監控與疑難排解

**這頁會幫你完成**：建立上線後的安心維運節奏——包含怎麼備份才不會遺漏資料、升級前必做的檢查、怎麼接上公司監控告警，以及半夜出狀況時最快的排錯對照表。

## 1. 備份與升級守則

### 需要備份哪三樣東西？
1. **資料庫**：
   - 使用內嵌 **SQLite**（WAL 模式）：請用 `sqlite3 /var/lib/qalum/qalum.db ".backup '/backup/qalum.db'"`，或停止服務後連同 `-wal`、`-shm` 檔案一起複製。
   - 使用 **PostgreSQL / MySQL**：使用公司標準的 `pg_dump`、`mysqldump` 或 Volume 快照。
   - （Redis 裡放的全是幾分鐘過期的登入暫存狀態，不需要備份，但存取權限必須比照資料庫妥善加密與設密碼，並設定 `maxmemory-policy noeviction`。）
2. **稽核封存目錄**（如果有設定 `audit.archive.dir`）：裡面的 `audit-*.jsonl` 與 `.manifest.json` 檔案。
3. **設定檔 `config.yaml` 與外部 Secret 清冊**。

### 升級前的黃金守則
- **先備份資料庫再升級**：Qalum 資料庫 Schema 只往前升級，**舊版執行檔遇到新版資料庫會拒絕啟動**；如果升級後需要回滾，必須連同升級前的資料庫備份一起還原。
- **CLI 和 Server 可以分開升級**：自 0.7.0 起，客戶端與伺服器會在建立通道時自動協商雙方共用的最高協定版本（每個版本都相容前一個 minor 版本），因此不必強迫全員同一天升級。

:::warning 從 `v0.8.0` 升級至 `v0.9.0` 的資料庫結構變更
`v0.9.0` 起 `qalum-server` 改採 **panGOlin Framework** 模組化架構與新版資料庫結構，**無法直接掛載 `v0.8.0` 舊資料庫原地升級**。升級前請先備份舊資料庫，改以全新資料庫或 Volume 啟動 `v0.9.0` 並透過 `seed` 重新建立初始管理員（既有 CLI／Desktop 可繼續相容，只需重新執行 `qalum login`）。
:::

### 從 `v0.9.0` 升級至 `v0.9.1`

`v0.9.1` 升級至 panGOlin Framework `v0.8.0`，修復 PostgreSQL 角色授權與 Admin 稽核存取問題。此處的 Qalum 與框架版號屬於不同專案。

先備份並停止舊 server。既有 `v0.9.0` 框架資料庫可原地遷移；PostgreSQL 必須先以資料庫管理者連線執行新版 `qalum-server -migrate`，成功後再以繼承 `pangolin_app` 的 app 登入帳號啟動 server。兩個程序各自設定 `QALUM__DATABASE__URL`，不可把管理者帳號交給執行中的 server。migrator 可透過 `QALUM_MIGRATION_RUNTIME_URL` 建立缺少的 app 登入帳號；省略時由 DBA 管理。

SQLite／MySQL 在新版 server 啟動時遷移。升級會保留人工與 claim 角色來源；若舊指派缺乏來源紀錄，須依 [框架對帳指南](https://github.com/pangolin-framework/pangolin/blob/v0.8.0/docs/guides/oidc-origin-reconciliation.md) 明確分類後重試。請勿清除 migration 紀錄。回滾時需同時還原升級前的資料庫備份。

### 開發版：panGOlin Framework `v0.8.2`

目前 `develop` 使用框架 `v0.8.2`，尚未包含在 Qalum `v0.9.1` 正式版。升級至此開發版前先備份並停止舊 server；PostgreSQL 須以管理者執行新版 `qalum-server -migrate`，補跑 API Key 索引 migration `4930001`，成功後才以 app 帳號啟動。即使資料庫已有較高的 Qalum `5000000+` 版號也不能省略；新版 server 會檢查必要 migration 與已記錄的 checksum，缺漏或不符即拒絕啟動。

OIDC 設定與既有綁定不會自動改寫。issuer 保留尾端 `/`，須與 IdP 公布的值精確一致；更改 issuer 須建立另一個 provider。subject 保留大小寫、中間空格與 Unicode，拒絕前後空白、控制字元及超過 255 bytes 的值。升級前請核對 discovery 的 issuer，並使用 API 回傳的原始 identity ID 解綁，避免自行裁切識別字。

### 定期驗證稽核紀錄有沒有被竄改
Qalum 的稽核紀錄彼此以雜湊鏈串接。建議每週或每月在排程跑一次：

```bash
qalum admin audit verify
```

它會同時核對資料庫與 `audit.archive.dir` 裡所有封存檔的 SHA-256 與雜湊鏈銜接是否完好；若想手動提早將舊紀錄封存瘦身資料庫，可先用 `qalum admin audit archive --dry-run` 預覽，再正式執行（每筆封存都會讀回比對確認無誤才移出資料庫）。

---

## 2. 監控與即時效能除錯

### 健康檢查與 Prometheus（管理監聽埠 `:18081`）

| 端點 | 建議接法 |
|---|---|
| `GET /healthz` | 容器 / Kubernetes Liveness Probe |
| `GET /readyz` | Readiness Probe |
| `GET /metrics` | Prometheus Scrape Target |

五個重點監控指標：
- `qalum_active_tunnels` / `qalum_active_channels`：目前活躍中的通道與控制連線數
- `qalum_requests_total{category}`：公開通道請求總數（依狀態碼分類，可設 5xx 暴增告警）
- `qalum_request_duration_microseconds_sum{category}`：請求耗時總和
- `qalum_channel_events_total{event}`：控制通道連線與斷線事件計數

### 線上卡住時抓取 Go 剖析（除錯監聽埠 `127.0.0.1:8082`）

預設開在本機 loopback，不必重啟就能現場抓快照（`/debug/pprof/cmdline` 已停用以防密碼曝光）：

```bash
# 容器內抓取所有 goroutine 狀態（排查卡死首選）
docker exec <容器名> wget -qO- 'http://127.0.0.1:8082/debug/pprof/goroutine?debug=2' > goroutines.txt

# 抓 30 秒 CPU 使用剖析或記憶體 heap
docker exec <容器名> wget -qO- 'http://127.0.0.1:8082/debug/pprof/profile?seconds=30' > cpu.pprof
docker exec <容器名> wget -qO- 'http://127.0.0.1:8082/debug/pprof/heap' > heap.pprof
```

---

## 3. 常見問題對照排錯手冊

| 遇到的狀況 | 最常見原因 | 怎麼解決 |
|---|---|---|
| **容器亮綠燈 `healthy`，但瀏覽器完全連不上 `:18080`** | 容器裡 `server.listen` 寫成了 `127.0.0.1:18080`，外部打不進去但容器內的健康檢查照樣通過 | 改成 `0.0.0.0:18080`，外圍用 compose 的 `127.0.0.1:18080:18080` 控制存取 |
| **主控台與稽核紀錄裡的來源 IP 全都是反向代理的內網 IP** | `proxy.trustedProxies` 漏設或填得太寬（例如填了整個 `/16` 網段） | 看日誌裡的 `peer=` 提示，把 `trustedProxies` 精準收窄成代理容器的單一 IP `/32` |
| **打開通道公開網址出現憑證錯誤或自簽憑證** | 只申請了 `*.example.com`，沒涵蓋深一層的 `*.tunnel.example.com` | 透過 DNS-01 替 `*.tunnel.example.com` 補簽一張專屬萬用字元憑證 |
| **透過通道上傳大檔約 1 分鐘後收到 `504`** | 前置 Traefik 預設 `readTimeout=60s` 提前切斷請求 | 把 Traefik entrypoint 的 `readTimeout` 設成 `0`，改由 Qalum `requestBodyIdleTimeout` 把關 |
| **容器一啟動就退出（exit `2`）** | 設定檔語法錯、環境變數鍵名拼錯、開了 `forwardedHeaders` 卻沒給 `trustedProxies`，或 Control Host 跟 Tunnel Domain 撞名 | 看 `docker compose logs qalum-server`，錯誤訊息會點名是哪一個鍵 |
| **打開 `/console/` 顯示「前端沒有被編進來」** | 手動編譯執行檔時漏了先在 `web/console` 跑 `npm run build` | 先建置前端再編譯 Go 執行檔，或直接改用 GitHub 官方 GHCR 映像 |
| **改了環境變數 `QALUM_SERVER_CONFIG` 卻沒生效** | compose 裡多寫了一行 `command: ["-config", ...]`，命令列優先順序壓過環境變數 | 拿掉 `command:`，看啟動日誌的 `configuration loaded` 確認實際讀取檔案 |
| **登入一直回傳 `503 unavailable`** | 有設 `cache.url` 但 Redis 斷線或記憶體已滿（`noeviction`） | 檢查 Redis 連線與記憶體用量；Redis 恢復後登入自動恢復正常 |
