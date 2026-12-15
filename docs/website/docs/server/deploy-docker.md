---
sidebar_position: 2
title: 使用 GitHub 官方映像（GHCR）架設
description: 如何拉取 GitHub Container Registry 官方多架構映像，用 Docker Compose 快速完成測試或正式環境架設，並建立第一位管理員。
---

# 使用 GitHub 官方映像（GHCR）快速架設

**這頁會幫你完成**：使用 GitHub 官方發佈的容器映像啟動 `qalum-server`，避開容器網路最常踩的坑，並安全建立第一位管理員帳號登入 Web 主控台。

## 認識 GitHub 官方容器映像（GHCR）

每次專案正式發版，GitHub Actions 都會將通過測試、且已內嵌最新 Web 主控台的執行檔打包推送至 **GitHub Container Registry**：

```text
ghcr.io/developers-homelab/qalum-server:<版本標籤>
```

- **自動對應架構**：同一個標籤同時支援 `linux/amd64`（一般 x86 伺服器）與 `linux/arm64`（AWS Graviton、Raspberry Pi、Apple Silicon），Docker 會自動抓對版本。
- **極致輕量**：基於 `alpine:3.20`，裡面只有 `qalum-server`、`seedadmin`、CA 憑證與 `wget`，沒有多餘的編譯工具。
- **怎麼選版本標籤**：
  - 正式環境建議鎖定版號，例如 **`0.9`**（追蹤最新 `0.9.x`）或精確修正版 **`0.9.1`**。
  - 搶先試用測試版可用 **`0.10.0-beta.1`**。

先拉取並驗證映像是否正常：

```bash
docker pull ghcr.io/developers-homelab/qalum-server:0.9
docker run --rm ghcr.io/developers-homelab/qalum-server:0.9 -version
```

---

## 情境 A：本機或單機快速試跑（免外接資料庫）

如果你想先在本機或測試機感受整個系統，只要準備一份 `docker-compose.yml`：

```yaml title="docker-compose.yml（單機快速試跑）"
name: qalum-demo

services:
  qalum-server:
    image: ghcr.io/developers-homelab/qalum-server:0.9
    restart: unless-stopped
    ports:
      - "127.0.0.1:18080:18080"
      - "127.0.0.1:18081:18081"
    volumes:
      - qalum-data:/var/lib/qalum
    environment:
      # 設為空字串代表不讀外部 YAML 檔，全用下面環境變數設定
      QALUM_SERVER_CONFIG: ""
      QALUM__SERVER__LISTEN: "0.0.0.0:18080"
      QALUM__SERVER__ADMIN_LISTEN: "0.0.0.0:18081"
      QALUM__SERVER__DATA_DIR: "/var/lib/qalum"
      QALUM__CONTROL__HOST: "127.0.0.1:18080"
      QALUM__DOMAINS__0__ID: "default"
      QALUM__DOMAINS__0__HOST: "tunnel.local.example.test"
      QALUM__DOMAINS__0__DEFAULT: "true"
      # 建立第一位管理員（僅在系統尚無管理員時生效）
      QALUM__SEED__USERNAME: "admin"
      QALUM__SEED__PASSWORD: "ChangeMeStrong123!"
    healthcheck:
      test: ["CMD", "wget", "-q", "--spider", "http://127.0.0.1:18081/healthz"]
      interval: 10s
      timeout: 5s
      retries: 3

volumes:
  qalum-data:
```

啟動並檢查：

```bash
docker compose up -d
curl -s http://127.0.0.1:18081/healthz
```

看到回應 OK 後，打開瀏覽器前往 `http://127.0.0.1:18080/console/`，用剛才設的 `admin` 登入，就能看到 Qalum Web 主控台了！

---

## 情境 B：公司正式環境範本（GHCR + PostgreSQL 16 + Redis 7）

要正式給團隊長期使用時，建議搭配一份 `config.yaml` 管理一般設定，而資料庫密碼等機密透過環境變數注入：

### 1. 建立 `config.yaml`

```yaml title="config.yaml"
server:
  listen: "0.0.0.0:18080"
  adminListen: "0.0.0.0:18081"
  dataDir: "/var/lib/qalum"

proxy:
  forwardedHeaders: true
  # 這裡務必填寫你前置反向代理的精確 IP（見下一頁說明）
  trustedProxies:
    - "172.21.0.5/32"

control:
  host: "control.example.com"

domains:
  - id: default
    host: "tunnel.example.com"
    default: true
    reservedLabels: [www, api, admin, control]

audit:
  retention: 365d
  archive:
    dir: "/var/lib/qalum/audit-archive"
```

### 2. 建立正式環境 `docker-compose.yml`

```yaml title="docker-compose.yml（正式環境）"
name: qalum-prod

services:
  postgres:
    image: postgres:16-alpine
    restart: unless-stopped
    environment:
      POSTGRES_USER: qalum
      POSTGRES_PASSWORD: "${POSTGRES_PASSWORD:?請設定 POSTGRES_PASSWORD}"
      POSTGRES_DB: qalum
    volumes:
      - qalum-pgdata:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U qalum -d qalum"]
      interval: 5s
      timeout: 3s
      retries: 15

  redis:
    image: redis:7-alpine
    restart: unless-stopped
    command:
      - redis-server
      - --requirepass
      - "${REDIS_PASSWORD:?請設定 REDIS_PASSWORD}"
      - --maxmemory
      - 256mb
      - --maxmemory-policy
      - noeviction
    volumes:
      - qalum-redisdata:/data
    healthcheck:
      test: ["CMD", "redis-cli", "-a", "${REDIS_PASSWORD}", "ping"]
      interval: 5s
      timeout: 3s
      retries: 15

  qalum-migrate:
    image: ghcr.io/developers-homelab/qalum-server:0.9.1
    restart: "no"
    depends_on:
      postgres:
        condition: service_healthy
    command: ["-migrate"]
    environment:
      QALUM_SERVER_CONFIG: ""
      QALUM__DATABASE__URL: "postgres://qalum:${POSTGRES_PASSWORD}@postgres:5432/qalum?sslmode=disable"
      QALUM_MIGRATION_RUNTIME_URL: "postgres://qalum_app:${POSTGRES_APP_PASSWORD:?Set POSTGRES_APP_PASSWORD}@postgres:5432/qalum?sslmode=disable"

  qalum-server:
    image: ghcr.io/developers-homelab/qalum-server:0.9.1
    restart: unless-stopped
    depends_on:
      qalum-migrate:
        condition: service_completed_successfully
      redis:
        condition: service_healthy
    ports:
      - "127.0.0.1:18080:18080"
      - "127.0.0.1:18081:18081"
    volumes:
      - ./config.yaml:/etc/qalum/config.yaml:ro
      - qalum-data:/var/lib/qalum
      - qalum-audit-archive:/var/lib/qalum/audit-archive
    environment:
      QALUM__DATABASE__URL: "postgres://qalum_app:${POSTGRES_APP_PASSWORD}@postgres:5432/qalum?sslmode=disable"
      QALUM__CACHE__URL: "redis://:${REDIS_PASSWORD}@redis:6379/0"
      QALUM__SEED__USERNAME: "admin"
      QALUM__SEED__PASSWORD: "${INITIAL_ADMIN_PASSWORD}"
      GOMEMLIMIT: "512MiB"
    healthcheck:
      test: ["CMD", "wget", "-q", "--spider", "http://127.0.0.1:18081/healthz"]
      interval: 10s
      timeout: 5s
      retries: 3

volumes:
  qalum-pgdata:
  qalum-redisdata:
  qalum-data:
  qalum-audit-archive:
```

**升級至使用 panGOlin `v0.8.2` 的開發版**：上面固定的 Qalum `0.9.1` 映像仍使用框架 `v0.8.0`。請將 `qalum-migrate` 與 `qalum-server` 的 `image` 一起改為同一個包含本次升級的新版或自行建置映像；不要把框架版號 `0.8.2` 當成 Qalum 映像 tag。先備份並停止舊 server，再使用新版 migrator 的管理者連線補跑 API Key 索引 migration `4930001`，成功後才以 app 帳號啟動新版 server。即使資料庫已有 Qalum `5000000+` migration，仍須執行此步驟。完整相容性與 OIDC 注意事項見 [升級指南](./maintenance)。

部署前設定 `POSTGRES_PASSWORD`、`POSTGRES_APP_PASSWORD`、`REDIS_PASSWORD` 與 `INITIAL_ADMIN_PASSWORD`。資料庫管理者密碼僅供 PostgreSQL 與 `qalum-migrate` 使用，server 使用獨立的 `qalum_app` 帳號。密碼放入 URL 時須做百分比編碼。

升級時先備份並停止舊 server，再執行 `docker compose up -d --force-recreate qalum-migrate qalum-server`，確保新版 migrator 重新執行且成功後才啟動 server。更多角色來源對帳與回滾細節見 [升級指南](./maintenance)。

:::danger 上線前必看兩個容器地雷
1. **容器內一定要綁 `0.0.0.0`，不可綁 `127.0.0.1`**：如果把 `server.listen` 寫成 `127.0.0.1:18080`，Docker 轉發進去的流量會直接斷開得到空回應，但容器自己的 `healthcheck` 依然會綠燈顯示 `healthy`，非常難查！限制外部存取請交給 compose 的 `127.0.0.1:18080:18080`。
2. **不要額外在 compose 裡寫 `command: ["-config", ...]`**：映像預設已經設好 `QALUM_SERVER_CONFIG=/etc/qalum/config.yaml`，多寫 `-config` 反而會壓過環境變數。
:::

## 管理員建立與忘記密碼怎麼救？

- **首次啟動**：只要透過上面 `QALUM__SEED__USERNAME` 與 `QALUM__SEED__PASSWORD`（或在 `config.yaml` 寫 `seed:` 區塊）就會自動建立首位管理員。系統有啟用中的管理員後，**這個設定就不會再覆蓋你改過的新密碼**。
- **忘記所有管理員密碼**：暫時加上 `QALUM__SEED__RESET_ADMIN=true` 重啟容器一次即可強制重設密碼（會留下一筆稽核紀錄），登入換好密碼後記得把這個變數拿掉。
- **使用 SQLite 且伺服器起不來時**：映像裡附帶了離線工具，可直接執行 `docker compose exec qalum-server seedadmin -db /var/lib/qalum -user admin` 產生一組新的隨機管理員密碼。

> 如果你是直接在 Linux/macOS/Windows 主機上執行下載來的 `qalum-server` 單一執行檔，指令只要一行：`qalum-server -config config.yaml`（此時把 `server.listen` 綁在 `127.0.0.1:18080` 即可）。

:::tip 下一步
容器跑起來後，幫它接上對外的 HTTPS 反向代理 → **[設定反向代理（Traefik / Nginx / Caddy）](./reverse-proxy)**。
:::
