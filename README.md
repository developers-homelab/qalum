<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="design/logos/qalum-logo-night.webp">
    <source media="(prefers-color-scheme: light)" srcset="design/logos/qalum-logo-day.webp">
    <img alt="Qalum" src="design/logos/qalum-logo-day.webp" width="560">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/pangolin-framework/pangolin">
    <img alt="Built with panGOlin" src="https://img.shields.io/badge/built%20with-panGOlin-355f7f">
  </a>
</p>

# Qalum

> **Qalum**（布農語：台灣穿山甲）是將本地開發伺服器安全公開到網際網路的開源反向通道（reverse tunnel）。

在本地啟動服務後，由 server 端的 tunnel domain 分配一個公開可達的 URL，外部請求經由 server 透過 WebSocket 轉發回本機服務。

```text
Browser/Client ──▶ Edge Proxy (TLS) ──▶ qalum-server ──WebSocket──▶ qalum (CLI / Desktop) ──▶ localhost:port
```

- `qalum-server`：管理身份認證、通道路由、前綴分配、稽核與內嵌 Web Console；部署在具有 wildcard DNS/TLS 的環境。
- `qalum`：客戶端 CLI 與背景 daemon；從本地建立 WebSocket 通道到 server，並透過本機 REST IPC 提供給外掛與桌面端使用。
- `qalum-compose`：管理多連線組合（`qalum-compose.yaml`）的 CLI plugin（`qalum compose`）。
- `qalum-desktop`：跨平台原生桌面管理介面（Avalonia / .NET），作為 CLI plugin（`qalum desktop`）透過 daemon API 運作。

## 需求

- **Go 1.27+**（無 CGO；內嵌 SQLite 由 `modernc.org/sqlite` 提供，亦支援 PostgreSQL 與 MySQL）
- **Node 22+** —— 僅在建置 Web Console 前端時需要
- **.NET 10+ SDK** —— 僅在建置 Qalum Desktop 時需要

## 建置

```bash
go build -o bin/qalum-server ./cmd/qalum-server
go build -o bin/qalum ./cmd/qalum
go build -o bin/qalum-compose ./cmd/qalum-compose
```

Web Console 前端（Vue 3 + Vite）的建置產物會嵌入 `qalum-server` 執行檔：

```bash
cd web/console && npm ci && npm run build
cd ../.. && go build -o bin/qalum-server ./cmd/qalum-server
```

沒有 Node 一樣能編譯 `qalum-server`，此時 `/console/` 會顯示前端尚未編入的說明頁。Docker build 會自動完成前端階段。

建置與測試 Desktop：

```bash
dotnet test desktop/Qalum.Desktop.slnx
```

## 啟動 server

```bash
# Docker（loopback，不需反向代理）
cd deployments/docker
docker compose up -d

# 或直接執行 binary
bin/qalum-server -config deployments/docker/config.yaml.example
```

第一個管理員可透過設定檔、環境變數或命令列帶入：

```bash
QALUM__SEED__USERNAME=admin QALUM__SEED__PASSWORD=… bin/qalum-server -config config.yaml
```

完整設定項目、反向代理、OIDC、備份與疑難排解見 [Server 部署指南](docs/server/README.md)。

`v0.9.1` 使用官方 panGOlin Framework `v0.8.0`，修復 `v0.9.0` 的 PostgreSQL 授權與部署問題。
目前 `develop` 使用 panGOlin Framework `v0.8.2`；PostgreSQL 部署從 `v0.9.1` 升級至此開發版時，須先執行管理者 migrator，補跑新增的 API Key 索引 migration `4930001`。
PostgreSQL 請先以資料庫管理者連線執行 `qalum-server -migrate`，成功後再以繼承 `pangolin_app` 的
app 帳號啟動 server。既有部署的備份、停機與角色來源對帳步驟見 [v0.9.1 升級說明](RELEASE-NOTE.md)。
新版 Web 操作路徑見 [主控台操作指南](docs/website/docs/server/web-console.md)，桌面操作見 [Desktop 手冊](desktop/README.md)。

## 開第一條通道

```bash
bin/qalum config server add work --host http://127.0.0.1:18080
bin/qalum config server use work   # 預設 server：未加 --server 的命令都用它
bin/qalum config connection add demo --app demo --service-port 3000
bin/qalum login work               # 印出核准 URL，在主控台上核准這台機器
bin/qalum connect demo
```

接著從公開 URL 測試：

```bash
curl -H "Host: demo.tunnel.local.example.test" http://127.0.0.1:18080/
```

其餘命令、API key、Remote 控制與機器可讀輸出見 [CLI 操作說明](docs/cli/README.md)。

## 目錄結構

```text
cmd/                server、CLI、compose plugin 與 seedadmin 進入點
internal/           server 核心、身份認證、稽核、主控台 API、client CLI
pkg/protocol/       client 與 server 共用的通道與 Remote 協定
web/console/        主控台前端（Vue 3 + Vite，四時穿山甲主題）
desktop/            跨平台桌面端 plugin（Avalonia / .NET）
deployments/        Docker 部署範例
design/             Qalum 品牌標誌與四時巢穴設計原始檔
docs/
  server/           Server 部署指南
  cli/              CLI 操作說明
  api/              Daemon IPC OpenAPI 規格（qalum-daemon.yaml）
  GLOSSARY.md       詞彙表
  RELEASING.md      GitHub Actions 發版與 GHCR 流程
```

## 文件

- [Server 部署指南](docs/server/README.md)
- [CLI 操作說明](docs/cli/README.md)
- [Desktop 說明](desktop/README.md)
- [Daemon API 規格](docs/api/qalum-daemon.yaml)
- [發版流程](docs/RELEASING.md) —— tag 規則、GitHub Releases 與 GHCR 映像發佈

## 授權

本專案採用 [Apache License, Version 2.0](LICENSE) 授權。
