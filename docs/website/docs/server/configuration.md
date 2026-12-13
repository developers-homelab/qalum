---
sidebar_position: 5
title: 伺服器設定總表與環境變數規則
description: qalum-server 全部設定項目的完整查表、三層優先順序、QALUM__* 環境變數換算公式，以及哪些設定可在主控台免重啟修改。
---

# 伺服器設定總表與環境變數規則

這頁是給系統管理員查詢所有設定鍵與預設值的工具書。任何時候你也可以直接問執行檔本身取得與該版本 100% 同步的完整清單：

```bash
qalum-server -h
```

## 三層設定優先順序與合併規則

`qalum-server` 支援三種來源，並以**逐鍵（per-key）合併**（修改 `control.host` 不會把旁邊的 `control.pongTimeout` 清掉）：

```text
最高  命令列參數    --server.listen=0.0.0.0:18080   （一定要有 = 號）
  │   環境變數      QALUM__SERVER__LISTEN=0.0.0.0:18080
  │   YAML 檔案     -config /etc/qalum/config.yaml 或 QALUM_SERVER_CONFIG
最低  內建預設值
```

### 環境變數怎麼寫？（`QALUM__` 規則）

- 開頭固定兩個底線 **`QALUM__`**，路徑每一層之間也用**兩個底線 `__`**；陣列用 `0`、`1` 當一層。
- 單一欄位名稱內的駝峰命名轉大寫加單底線（例如 `adminListen` → `ADMIN_LISTEN`）。
- 範例：`domains[0].host` → `QALUM__DOMAINS__0__HOST`；`identity.providers[0].clientSecret` → `QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET`。
- **防呆很嚴格**：拼錯任何 `QALUM__*` 鍵名會直接拒絕啟動（exit `2`）並提示正確拼法；少打一條底線（如 `QALUM_CONTROL_HOST`）會在啟動日誌發出 `WARN`；所有被覆蓋的鍵只記錄來源、**絕不印出值**。
- **值的寫法**：時間寫 `30s`／`5m`／`1h30m`；大小寫 `32MiB`／`1GiB`；一般清單用逗號 `a,b,c`（整份取代）；OIDC 群組清單（`allowedGroups`、`adminGroups`）用換行 `\n` 分隔（避免跟 LDAP DN 裡的逗號打架）；Map 型別（`allowedClaims`、`labels`、`integrations`）只能寫在 YAML 檔。

:::tip 哪些設定在主控台改了「不用重啟」？
登入 Web 主控台 **「管理 / 設定」** 可即時修改並生效：`console.pollInterval`、`accessTokenTTL`、`sessionTTL`、`idleTimeout`、`identity.registration`、`limits.*`、`tunnels.gracePeriod`、`tunnels.randomFallback`、`audit.retention`，以及新增通道網域與主控台來源 OIDC 供應商。
:::

---

## 全部設定項目速查

### 基本網路與資料（`server` / `proxy` / `control` / `domains`）

| 設定鍵 | 預設值 | 說明 |
|---|---|---|
| `server.listen` | `127.0.0.1:8080` | 公開監聽位址（容器內請改 `0.0.0.0:18080`） |
| `server.adminListen` | `127.0.0.1:8081` | 管理監聽位址（`/healthz`、`/readyz`、`/metrics`） |
| `server.debugListen` | `127.0.0.1:8082` | 除錯監聽埠（`/debug/pprof/`）；設 `""` 關閉 |
| `server.dataDir` | `.` | SQLite 資料庫與本機狀態目錄（容器請掛載持久化 Volume） |
| `server.drainTimeout` | `30s` | 關機訊號後等待進行中請求完成的寬限時間 |
| `server.nodeID` | 主機名稱 | 在主控台即時視圖顯示的節點名稱 |
| `proxy.forwardedHeaders` | `false` | 是否採信 `X-Forwarded-*`（開啟時必設下面兩項之一） |
| `proxy.trustedProxies` | 空 | 受信任反向代理的精確 IP 或 CIDR 清單 |
| `proxy.trustedHopCount` | `0` | 反向代理層數（與 `trustedProxies` 互斥） |
| `proxy.proxyProtocol` | `false` | 啟用 PROXY protocol v1/v2（供 L4 負載平衡器） |
| `control.host` | — | 管理主機名稱（Control Host） |
| `control.keepaliveInterval` / `pongTimeout` | `30s` / `10s` | 控制通道心跳與斷線判定逾時 |
| `control.allowedOrigins` | 空 | 控制通道允許的 WebSocket Origin 清單 |
| `domains[].id` / `host` / `default` | — | Tunnel Domain 清單（至少一筆設 `default: true`） |
| `domains[].reservedLabels` | 疊加內建 | 額外禁止配發的子網域標籤（內建已保留 `www`、`api`、`admin`、`control`、`mail`、`smtp`、`imap`、`ftp`、`ns`、`mx`、`autodiscover`、`_domainkey`、`_dmarc`） |

### 流量上限、通道、稽核與主控台（`limits` / `tunnels` / `audit` / `console`）

| 設定鍵 | 預設值 | 說明 |
|---|---|---|
| `limits.maxRequestBody` / `maxResponseBody` | `32MiB` / `1GiB` | 單一請求與回應本文上限 |
| `limits.maxHeaderBytes` | `64KiB` | 請求標頭總大小上限 |
| `limits.responseHeaderTimeout` | `30s` | 請求送入通道後等待本機服務回傳標頭的逾時 |
| `limits.requestBodyIdleTimeout` | `60s` | 呼叫端停送請求 body 或停讀回應 body 的雙向閒置上限 |
| `limits.maxStreamsPerTunnel` | `128` | 單條通道最大並行請求數 |
| `limits.maxTunnelsPerIdentity` | `10` | 每個帳號同時可開啟的通道上限（`0` 表不限） |
| `tunnels.gracePeriod` | `60s` | 非預期斷線後保留原前綴給原主人的緩衝時間（期間回 `503` + `Retry-After`） |
| `tunnels.randomFallback` | `false` | 名稱被佔用時是否允許替換為 `<名稱>-<隨機碼>` |
| `audit.retention` | `365d` | 稽核保留天數（`0` 表永久保留） |
| `audit.archive.dir` | 空 | 超過保留期的稽核 JSONL 與 `.manifest.json` 封存目錄 |
| `console.enabled` | `true` | 是否啟用 `/console/` 主控台與 API |
| `console.accessTokenTTL` | `5m` | Access Token 壽命（上限 `15m`，不得超過 `sessionTTL`） |
| `console.sessionTTL` / `idleTimeout` | `720h` / `72h` | 瀏覽器登入絕對壽命與閒置登出時間 |
| `console.pollInterval` | `5s` | 即時視圖推送與 heartbeat 間隔（最小 `1s`） |

### 外部資料庫、快取、初始管理員與系統環境變數

| 設定鍵 / 變數 | 預設值 | 說明 |
|---|---|---|
| `database.url` | 空（SQLite） | `postgres://...`（PostgreSQL 16）或 `mysql://...`（MySQL 8.0.13+ / 8.4） |
| `QALUM_MIGRATION_RUNTIME_URL` | 未設 | 僅限 PostgreSQL migrator：指定 app 登入連線，建立缺少的登入帳號並授予 `pangolin_app`；兩個連線須指向同一資料庫 |
| `cache.url` | 空（記憶體） | `redis://...`、`rediss://...`、`unix://...`（Redis 6.2+ / Valkey） |
| `seed.username` / `password` / `name` / `resetAdmin` | — | 初始管理員建立與緊急重設 |
| `QALUM_SERVER_CONFIG` | 容器預設 `/etc/qalum/config.yaml` | 選擇基準 YAML 檔路徑（設 `""` 改用內建預設） |
| `GOMEMLIMIT` / `GOMAXPROCS` | 未設 | Go 記憶體軟上限（如 `512MiB`）與 CPU 平行度限制 |
| `SSL_CERT_FILE` / `SSL_CERT_DIR` | 系統預設 | 呼叫私有 CA 簽發的 OIDC IdP 時指定信任 CA |

> 容器映像未安裝 `tzdata`，所有伺服器日誌時間統一為 **UTC**。伺服器離開狀態碼：`2` 代表設定錯誤（未啟動）、`1` 代表執行期錯誤（監聽埠或資料庫失敗）。
