---
sidebar_position: 3
title: リバースプロキシの設定（Traefik / Nginx / Caddy）
description: Traefik v3・Nginx・Caddy で Qalum の通信と WebSocket を安全かつ安定して転送する方法と、よくある trustedProxies やアップロードタイムアウトの落とし穴を解説します。
---

# リバースプロキシの設定（Traefik / Nginx / Caddy）

**このページでできること**：HTTPS 終端・ワイルドカード証明書・WebSocket アップグレードを `qalum-server` へ正しくつなぎ、外部リクエストとクライアントのトンネルを安定して通せるようにします。

## どのプロキシを使う場合でも必ず守るべき 5 つのポイント

以下のテンプレートをコピーする前に、なぜその設定が必要なのか 30 秒だけ確認しておきましょう。将来別のプロキシへ乗り換えても、すぐ問題を見抜けるようになります。

1. **`Host` ヘッダーをそのまま保持する**：サーバーは `Host` を見てどのトンネルへ振り分けるかを判断します。プロキシが `Host` を書き換えてしまうと、すべてのトンネル URL が `404` になります。
2. **バッファリングをオフにする（Buffering Off）**：SSE ストリーミングや大容量ファイルのダウンロード、リアルタイムイベントは逐次送受信する必要があります。バッファリングが有効だと、画面が固まったままタイムアウトしてしまいます。
3. **Idle Timeout を 120 秒以上に設定する**：制御チャネルや Remote は長時間の常時接続です。プロキシがアイドル接続を早く切りすぎると、利用者のトンネルが何度も切断・再接続を繰り返す原因になります。
4. **「リクエスト全体の読み取り完了」に総時間制限をかけない**：トンネル経由で 100 MB のファイルをアップロードするのに 60 秒以上かかった場合、プロキシ（たとえば既定 60 秒の Traefik など）が途中で通信を切断して `504` を返してしまいます。この制御は Qalum 組み込みの `requestBodyIdleTimeout` に任せましょう。
5. **`proxy.trustedProxies` を正確に指定する**：どれが本物のリバースプロキシかを Qalum に伝えておくことで、はじめて `X-Forwarded-For` に含まれる本来の送信元 IP を信頼できるようになります。

:::danger 最も踏みやすい落とし穴：`trustedProxies` に Docker のサブネット全体を書かない！
`172.18.0.0/16` のようにサブネット全体を `trustedProxies` に書いてしまうと、次の 3 つの問題が一気に発生します。
1. 同じネットワーク内の別コンテナが送信元 IP を自由に偽装できてしまう。
2. 監査ログやライブ画面に表示される送信元 IP が、すべてプロキシの IP になってしまう。
3. **ログインの総当たり対策で社内全員がロックアウトされる**：パスワード誤入力のスロットリングは送信元 IP ごとに計算されます。全員が同じプロキシ IP から来ているように見えると、誰か 1 人が 20 回連続でパスワードを間違えただけで、**チーム全員が待たされる羽目になります！**

正しいやり方は、コンテナ起動時にプロキシコンテナ単体の IP を動的に調べて渡すことです（単一 IP でも `/32` 付きでも同じ意味になります）。
```bash
EDGE=$(docker inspect <プロキシコンテナ名> --format '{{(index .NetworkSettings.Networks "<ネットワーク名>").IPAddress}}')
QALUM__PROXY__TRUSTED_PROXIES="$EDGE/32" docker compose up -d
```
IP が変動するクラウドのロードバランサーを使う場合は、`trustedProxies` の代わりに `proxy.trustedHopCount: 1`（プロキシを 1 段経由する意味。`trustedProxies` とは排他）を指定してください。前段が L4 ロードバランサーの場合は `proxy.proxyProtocol: true` を有効にします。
:::

---

## テンプレート 1：Traefik v3

Traefik は標準で `Host` を保持しバッファリングも行わないため、ポイントは `readTimeout=0`・DNS-01 証明書、そして **v3 専用の Go 正規表現記法** の 3 つです。

```yaml title="Traefik v3（主要部分の抜粋）"
services:
  traefik:
    image: traefik:v3.1
    command:
      - --entryPoints.web.address=:80
      - --entryPoints.websecure.address=:443
      - --entryPoints.websecure.transport.respondingTimeouts.idleTimeout=180s
      # 必ず 0 を指定（60 秒を超えるアップロードが Traefik に切断されて 504 になるのを防ぐ）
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
    image: ghcr.io/developers-homelab/qalum-server:0.9
    labels:
      - traefik.enable=true
      # 注意：Traefik v3 は Go の正規表現で書きます。旧 v2 の {name:...} 記法はエラーにならず無言で一致しなくなります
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

## テンプレート 2：Nginx

Nginx では、**`/connect`**（制御チャネル）と **`/v1/remote/connect`**（Remote の待機チャネル）の両方で HTTP/1.1 の WebSocket アップグレードを有効にし、双方向のバッファリングをオフにしてください。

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

    client_max_body_size 0;                                # 上限は qalum 側の limits.maxRequestBody で一元管理

    proxy_set_header Host $http_host;                      # 1. 元の Host を保持
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;

    proxy_buffering off;                                   # 2. バッファリングをオフ
    proxy_request_buffering off;

    proxy_read_timeout 180s;                               # 3. タイムアウトは 120s 以上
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

## テンプレート 3：Caddy

Caddy は最も簡潔に書けます。利用している DNS プロバイダー用の DNS プラグインを組み込んでワイルドカード証明書を取得するだけです。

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

## 公開後にプロキシ設定が正しいか確認する

1. `https://control.example.com/` にアクセスし、自動で `/console/` にリダイレクトされ、有効な HTTPS の鍵マークが表示されることを確認します。
2. テスト用トンネルを 1 本開いたあと、`qalum-server` のログを確認します。`forwarded headers from a peer outside proxy.trustedProxies were ignored` や `every address in the forwarded chain is in proxy.trustedProxies` の警告が出ておらず、コンソールの「接続」一覧にプロキシの内部 IP ではなくあなた自身の外部 IP が表示されていれば準備万端です。

> ヒント：外部からプロキシまでは HTTP/2 や HTTP/3 を使って問題ありませんが、**プロキシから `qalum-server` までの区間は HTTP/1.1 に固定する**と WebSocket アップグレードが最も安定します。プロキシとサーバーを別ホストに分けて信頼できないネットワークをまたぐ場合は、その区間を WireGuard や mTLS で保護してください。

:::tip 次のステップ
公開 URL が疎通できたら、次はチームの社内シングルサインオン（SSO）と権限管理を整えましょう → **[アカウント・権限・企業向け SSO（OIDC）](./users-and-sso)**。
:::
