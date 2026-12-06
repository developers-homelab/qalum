---
sidebar_position: 3
title: 設定反向代理（Traefik / Nginx / Caddy）
description: 讓 Traefik v3、Nginx 或 Caddy 安全穩定地轉發 Qalum 流量與 WebSocket，並避開最常見的 trustedProxies 與上傳逾時問題。
---

# 設定反向代理（Traefik / Nginx / Caddy）

**這頁會幫你完成**：把 HTTPS 終止、Wildcard 憑證與 WebSocket 升級正確接上 `qalum-server`，讓外部請求與客戶端通道都能順暢通行。

## 不論用哪套代理，這五件事一定要做到

在複製下面範本之前，先花 30 秒看懂為什麼需要這些設定，以後不管換成哪一種代理都能一眼看出問題：

1. **原封不動保留 `Host` 標頭**：伺服器全靠 `Host` 判斷這個請求要進哪一條通道。代理如果改寫了 `Host`，所有通道網址都會變 `404`。
2. **關閉緩衝（Buffering Off）**：SSE 串流、大檔下載與即時事件都需要邊收邊送，開了緩衝會讓畫面卡到逾時才吐出來。
3. **把 Idle Timeout 調到至少 120 秒**：控制通道和 Remote 是長連線，代理太早踢掉閒置連線會讓大家的通道一直斷線重連。
4. **不要限制「讀完整個請求」的總時間**：如果有人透過通道上傳一個 100 MB 的檔案花超過 60 秒，代理（例如 Traefik 預設 60 秒）會直接切斷並回 `504`。這部分交給 Qalum 內建的 `requestBodyIdleTimeout` 把關就好。
5. **精準填寫 `proxy.trustedProxies`**：讓 Qalum 知道哪一台才是真正的反向代理，才會採信 `X-Forwarded-For` 裡的真實來源 IP。

:::danger 最常踩的地雷：`trustedProxies` 絕對不要填整個 Docker 網段！
把 `172.18.0.0/16` 整段寫進 `trustedProxies` 會同時踩中三個問題：
1. 同網段的其他容器可以隨意偽造來源 IP。
2. 稽核紀錄和即時畫面裡的來源 IP 全部變成代理的 IP。
3. **登入防猜密碼鎖死全公司**：密碼錯誤節流是依來源 IP 算的；如果所有人看起來都來自同一個代理 IP，只要有一個人連續輸錯 20 次密碼，**全公司都得一起等！**

正確做法是在啟動容器時動態查出代理容器的那一個 IP（寫單一 IP 或 `/32` 效果相同）：
```bash
EDGE=$(docker inspect <代理容器名> --format '{{(index .NetworkSettings.Networks "<網路名>").IPAddress}}')
QALUM__PROXY__TRUSTED_PROXIES="$EDGE/32" docker compose up -d
```
如果用的是雲端動態負載平衡器（IP 會一直換），改設 `proxy.trustedHopCount: 1`（代表經過一層代理，與 `trustedProxies` 互斥）；如果前面是 L4 負載平衡器，則啟用 `proxy.proxyProtocol: true`。
:::

---

## 範本一：Traefik v3

Traefik 原生就保留 `Host` 且不緩衝，重點在加上 `readTimeout=0`、DNS-01 憑證，以及 **v3 專屬的 Go regexp 寫法**：

```yaml title="Traefik v3（關鍵片段）"
services:
  traefik:
    image: traefik:v3.1
    command:
      - --entryPoints.web.address=:80
      - --entryPoints.websecure.address=:443
      - --entryPoints.websecure.transport.respondingTimeouts.idleTimeout=180s
      # 必設為 0，避免超過 60 秒的上傳被 Traefik 中斷回 504
      - --entryPoints.websecure.transport.respondingTimeouts.readTimeout=0
      - --entryPoints.web.http.redirections.entryPoint.to=websecure
      - --entryPoints.web.http.redirections.entryPoint.scheme=https
      - --providers.docker=true
      - --providers.docker.exposedbydefault=false
      - --certificatesResolvers.le.acme.dnschallenge=true
      - --certificatesResolvers.le.acme.dnschallenge.provider=cloudflare
      - --certificatesResolvers.le.acme.email=admin@example.com
      - --certificatesResolvers.le.acme.storage=/acme/acme.json
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - acme:/acme

  qalum-server:
    image: ghcr.io/developers-homelab/qalum-server:0.8
    labels:
      - traefik.enable=true
      # 注意：Traefik v3 要寫 Go regexp，舊版 v2 的 {name:...} 語法會靜默配對失敗
      - 'traefik.http.routers.qalum.rule=Host(`control.example.com`) || HostRegexp(`^[a-z0-9-]+\.tunnel\.example\.com$`)'
      - traefik.http.routers.qalum.entryPoints=websecure
      - traefik.http.routers.qalum.tls=true
      - traefik.http.routers.qalum.tls.certResolver=le
      - traefik.http.routers.qalum.tls.domains[0].main=control.example.com
      - traefik.http.routers.qalum.tls.domains[1].main=tunnel.example.com
      - traefik.http.routers.qalum.tls.domains[1].sans=*.tunnel.example.com
      - traefik.http.services.qalum.loadbalancer.server.port=18080
```

---

## 範本二：Nginx

Nginx 記得把 **`/connect`**（控制通道）與 **`/v1/remote/connect`**（Remote 待命通道）都開好 HTTP/1.1 WebSocket 升級，並關掉雙向緩衝：

```nginx title="/etc/nginx/conf.d/qalum.conf"
upstream qalum_backend {
    server 127.0.0.1:18080;
    keepalive 32;
}

map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    http2 on;
    server_name control.example.com *.tunnel.example.com;

    ssl_certificate     /etc/nginx/ssl/wildcard.crt;
    ssl_certificate_key /etc/nginx/ssl/wildcard.key;

    client_max_body_size 0;                                # 由 qalum limits.maxRequestBody 統一控管

    proxy_set_header Host $http_host;                      # 1. 保留原始 Host
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;

    proxy_buffering off;                                   # 2. 關閉緩衝
    proxy_request_buffering off;

    proxy_read_timeout 180s;                               # 3. 逾時 >= 120s
    proxy_send_timeout 180s;

    location / {
        proxy_pass http://qalum_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
    }

    location /connect {
        proxy_pass http://qalum_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
    }

    location /v1/remote/connect {
        proxy_pass http://qalum_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
    }
}
```

---

## 範本三：Caddy

Caddy 寫起來最簡潔，只需裝上對應 DNS 服務商的 DNS plugin 申請萬用字元憑證：

```caddyfile title="Caddyfile"
control.example.com, *.tunnel.example.com {
    tls {
        dns cloudflare {env.CF_API_TOKEN}
    }

    reverse_proxy 127.0.0.1:18080 {
        flush_interval -1
        transport http {
            read_timeout 180s
            write_timeout 180s
        }
    }
}
```

## 上線後如何確認代理設定正確？

1. 打開 `https://control.example.com/`，應自動導向 `/console/` 並呈現合法 HTTPS 鎖頭。
2. 開一條測試通道後，看一眼 `qalum-server` 的日誌：如果沒有出現 `forwarded headers from a peer outside proxy.trustedProxies were ignored` 或 `every address in the forwarded chain is in proxy.trustedProxies` 警告，且主控台「所有連線」顯示的是你的真實外部 IP（而非代理的內網 IP），就代表萬無一失！

> 小提示：外部連到代理可以用 HTTP/2 或 HTTP/3，但**代理連到 `qalum-server` 這一段建議固定用 HTTP/1.1**，WebSocket 升級最穩定；如果代理和伺服器不在同一台主機且跨過不信任網路，記得用 WireGuard 或 mTLS 保護中間那段流量。

:::tip 下一步
對外網址通了之後，接下來幫團隊串好公司單一登入（SSO）與權限分級 → **[帳號、權限與企業 SSO（OIDC）](./users-and-sso)**。
:::
