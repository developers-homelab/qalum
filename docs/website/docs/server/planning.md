---
sidebar_position: 1
title: 架設前準備：網域、憑證與架構規劃
description: 正式動手架設 Qalum Server 前的規劃指南：網域分層、DNS 紀錄、Wildcard TLS 憑證、防火牆埠與團隊規模選型建議。
---

# 架設前準備：網域、憑證與架構規劃

**這頁會幫你完成**：在打開終端機啟動容器之前，先花 5 分鐘把網域、HTTPS 憑證、防火牆與資料庫規模一次規劃到位，避免上線後踩到「憑證涵蓋不到」或「架構重做」的冤枉路。

## 一張圖看懂上線架構

`qalum-server` 本身設計得非常精簡，**只講純 HTTP**；對外的 HTTPS 加密與憑證續期全交給你熟悉的反向代理（Traefik、Nginx、Caddy）：

```mermaid
flowchart TB
  User["外部訪客 / 開發者 CLI / 主控台瀏覽器"]
  Proxy["反向代理（對外 :80 / :443）<br/>處理 HTTPS 與 Wildcard 憑證"]
  Pub["qalum-server 公開埠 (:18080)<br/>通道流量 · 控制通道 · Web 主控台"]
  Admin["qalum-server 管理埠 (:18081)<br/>健康檢查 · Prometheus 指標（僅內網）"]
  Debug["除錯監聽埠 (127.0.0.1:8082)<br/>Go pprof（僅本機）"]

  User -->|"HTTPS / WSS"| Proxy
  Proxy -->|"HTTP/1.1"| Pub
  Pub --- Admin
  Pub --- Debug
```

## 第一項準備：規劃兩個分開的網域

架設 Qalum Server 前，你需要在 DNS 管理後台規劃兩組網址：

| 名稱 | 建議範例 | 用途 | 需要建立的 DNS 紀錄 |
|---|---|---|---|
| **Control Host（管理網域）** | `control.example.com` | 給同事登入 Web 主控台，以及讓 CLI／Remote 連進來 | `A` / `AAAA` 指向反向代理公開 IP |
| **Tunnel Domain（通道網域）** | `tunnel.example.com` | 每條通道會拿到 `<名稱>.tunnel.example.com` | **`*.tunnel.example.com`** 萬用字元 `A` / `AAAA` 指向同一台反向代理 |

:::warning 為什麼不能用同一個網域？憑證又有什麼陷阱？
1. **安全隔離**：通道網址裡跑的是開發者本機的各種測試網站，把管理主控台（`control.example.com`）與通道網域（`*.tunnel.example.com`）分在不同層級，才能徹底隔開 Cookie 與來源信任邊界（伺服器啟動時也會自動擋下兩者同名的設定）。
2. **Wildcard 憑證只管「一層」**：一張 `*.example.com` 的憑證**涵蓋不到** `demo.tunnel.example.com`！你必須透過 **DNS-01 驗證**（例如 Cloudflare、Route53 API Token；HTTP-01 無法申請萬用字元憑證），另外替 `*.tunnel.example.com` 取得專屬憑證。
:::

## 第二項準備：防火牆連接埠規劃

| 連接埠 | 開放對象 | 說明 |
|---|---|---|
| **80 / 443（反向代理）** | 網際網路（或公司 VPN） | 對外唯一入口，負責所有 HTTPS 與 WebSocket 連線 |
| **18080（公開監聽埠）** | **僅反向代理可連** | 不要直接對網際網路開 18080，否則流量未經 TLS 加密 |
| **18081（管理監聽埠）** | **僅內部監控系統／本機** | 提供 `/healthz`、`/readyz`、`/metrics`，切勿經過反向代理公開 |
| **8082（除錯監聽埠）** | **僅本機 `127.0.0.1`** | 提供效能剖析 `/debug/pprof/`，不應對外開放 |

## 第三項準備：依團隊規模選擇資料庫與快取

Qalum 內建免安裝資料庫，但也支援企業級外部資料庫與 Redis。照你們團隊的規模直接挑選就好：

| 團隊規模與情境 | 資料庫選擇 | 快取（`cache.url`） | 適合原因 |
|---|---|---|---|
| **個人測試／小型團隊（10 人以內）** | **內嵌 SQLite（預設）** | 不需設定（使用記憶體） | 零外部相依，只要把 `/var/lib/qalum` 掛載 Volume 並定期備份就能穩穩跑 |
| **中大型團隊／正式維運** | **PostgreSQL 16**（或 **MySQL 8.4**） | **Redis 6.2+**（或 Valkey） | 方便整合公司既有 DB 備份機制；加上 Redis 後，重啟伺服器不會中斷正在進行的 `qalum login`，密碼防暴力嘗試計數也不會歸零 |

:::info 先評估需求再加元件
即使使用 PostgreSQL 與 Redis，目前通道路由仍由單一 `qalum-server` 實例承載（不需一開始就做複雜叢集）。一台 2 vCPU / 1–2 GB RAM 的主機已足以支撐多數研發團隊的日常通道流量。
:::

:::tip 下一步
網域與規模心裡有底之後，立刻來用 GitHub 官方發布的容器映像把伺服器跑起來 → **[使用 GitHub 官方映像（GHCR）架設](./deploy-docker)**。
:::
