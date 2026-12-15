---
sidebar_position: 2
title: GitHub 公式イメージ（GHCR）で構築する
description: GitHub Container Registry の公式マルチアーキテクチャイメージを取得し、Docker Compose でテスト環境や本番環境を素早く構築して、最初の管理者を作成する方法を解説します。
---

# GitHub 公式イメージ（GHCR）で素早く構築する

**このページでできること**：GitHub 公式のコンテナイメージを使って `qalum-server` を起動し、コンテナネットワークでありがちな落とし穴を避けながら、安全に最初の管理者アカウントを作成して Web コンソールにサインインします。

## GitHub 公式コンテナイメージ（GHCR）について

Qalum の正式リリースごとに、テストを通過し最新の Web コンソールを組み込んだバイナリが GitHub Actions によって **GitHub Container Registry** へ公開されます。

```text
ghcr.io/developers-homelab/qalum-server:<バージョンタグ>
```

- **アーキテクチャ自動対応**：同じタグで `linux/amd64`（一般的な x86 サーバー）と `linux/arm64`（AWS Graviton、Raspberry Pi、Apple Silicon）の両方に対応しており、Docker が環境に合ったものを自動で取得します。
- **軽量構成**：`alpine:3.20` ベースで、中身は `qalum-server`・`seedadmin`・CA 証明書・`wget` のみ。余計なビルドツールは入っていません。
- **タグの選び方**：
  - 本番環境ではバージョンを固定することをおすすめします。たとえば **`0.9`**（最新の `0.9.x` を追跡）やパッチ指定の **`0.9.1`** などです。
  - プレリリース版を試したい場合は **`0.10.0-beta.1`** のようなタグを使います。

まずはイメージを取得して、問題なく動くか確認しましょう。

```bash
docker pull ghcr.io/developers-homelab/qalum-server:0.9
docker run --rm ghcr.io/developers-homelab/qalum-server:0.9 -version
```

---

## パターン A：ローカルや 1 台のマシンで手軽に試す（外部 DB 不要）

まずはローカル環境や検証機で全体の使用感を試したい場合は、次の `docker-compose.yml` を用意するだけで動かせます。

```yaml title="docker-compose.yml（単体でのクイックスタート）"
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
      # 空文字を指定すると外部 YAML ファイルを読まず、以下の環境変数だけで設定する
      QALUM_SERVER_CONFIG: ""
      QALUM__SERVER__LISTEN: "0.0.0.0:18080"
      QALUM__SERVER__ADMIN_LISTEN: "0.0.0.0:18081"
      QALUM__SERVER__DATA_DIR: "/var/lib/qalum"
      QALUM__CONTROL__HOST: "127.0.0.1:18080"
      QALUM__DOMAINS__0__ID: "default"
      QALUM__DOMAINS__0__HOST: "tunnel.local.example.test"
      QALUM__DOMAINS__0__DEFAULT: "true"
      # 最初の管理者を作成（管理者がまだ存在しない場合のみ有効）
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

起動して動作確認をします。

```bash
docker compose up -d
curl -s http://127.0.0.1:18081/healthz
```

OK が返ってきたら、ブラウザで `http://127.0.0.1:18080/console/` を開き、先ほど設定した `admin` でサインインしてみてください。Qalum の Web コンソールが表示されます。

---

## パターン B：チーム本番環境向けテンプレート（GHCR + PostgreSQL 16 + Redis 7）

チームで継続的に本番運用する場合は、一般的な設定を `config.yaml` にまとめ、データベースのパスワードなどの機密情報は環境変数から渡す構成がおすすめです。

### 1. `config.yaml` を作成する

```yaml title="config.yaml"
server:
  listen: "0.0.0.0:18080"
  adminListen: "0.0.0.0:18081"
  dataDir: "/var/lib/qalum"

proxy:
  forwardedHeaders: true
  # ここには前段リバースプロキシの正確な IP を指定してください（次ページで詳しく解説）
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

### 2. 本番用の `docker-compose.yml` を作成する

```yaml title="docker-compose.yml（本番環境）"
name: qalum-prod

services:
  postgres:
    image: postgres:16-alpine
    restart: unless-stopped
    environment:
      POSTGRES_USER: qalum
      POSTGRES_PASSWORD: "${POSTGRES_PASSWORD:?POSTGRES_PASSWORD を設定してください}"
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
      - "${REDIS_PASSWORD:?REDIS_PASSWORD を設定してください}"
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

**panGOlin `v0.8.2` を使う開発版への更新**：上記の Qalum `0.9.1` イメージは引き続きフレームワーク `v0.8.0` を使用します。`qalum-migrate` と `qalum-server` の両方の `image` を、この更新を含む同じ新版または自分でビルドしたイメージに変更してください。フレームワークの `0.8.2` は Qalum のイメージ tag ではありません。DB をバックアップして旧 server を停止し、新版 migrator を管理者接続で実行して API キー索引 migration `4930001` を適用した後、app ログインで新版 server を起動します。Qalum の `5000000+` が適用済みでも必要です。互換性と OIDC の注意事項は [アップグレードガイド](./maintenance) を参照してください。

デプロイ前に `POSTGRES_PASSWORD`、`POSTGRES_APP_PASSWORD`、`REDIS_PASSWORD`、`INITIAL_ADMIN_PASSWORD` を設定します。DB 管理者のパスワードは PostgreSQL と `qalum-migrate` のみに渡し、server は別の `qalum_app` ログインを使います。URL 内のパスワードはパーセントエンコードしてください。

更新前にバックアップして旧 server を停止し、`docker compose up -d --force-recreate qalum-migrate qalum-server` を実行します。新版 migrator が再実行され、完了後に server が起動します。付与元の照合とロールバックは [アップグレードガイド](./maintenance) を参照してください。

:::danger 公開前に必ず押さえておきたい 2 つのコンテナの落とし穴
1. **コンテナ内では必ず `0.0.0.0` にバインドし、`127.0.0.1` にしない**：`server.listen` を `127.0.0.1:18080` にしてしまうと、Docker 経由で転送された通信が切断されて空の応答になるのに、コンテナ内の `healthcheck` は緑のまま `healthy` になり、原因調査にとても苦労します。外部からのアクセス制限は compose 側の `127.0.0.1:18080:18080` で行ってください。
2. **compose に余計な `command: ["-config", ...]` を書かない**：公式イメージには既定で `QALUM_SERVER_CONFIG=/etc/qalum/config.yaml` が設定されています。`-config` を追加で書いてしまうと、コマンドライン引数が環境変数より優先されて上書きしてしまいます。
:::

## 管理者の作成と、パスワードを忘れたときの復旧方法

- **初回起動**：上記の `QALUM__SEED__USERNAME` と `QALUM__SEED__PASSWORD`（または `config.yaml` の `seed:` セクション）を指定するだけで、最初の管理者が自動作成されます。有効な管理者が 1 人でも存在したあとは、**この設定が変更後のパスワードを上書きすることはありません**。
- **すべての管理者パスワードを忘れた場合**：一時的に `QALUM__SEED__RESET_ADMIN=true` を付けてコンテナを 1 回再起動すると、強制的にパスワードをリセットできます（監査ログにも記録が残ります）。サインインして新しいパスワードへ変更したら、忘れずにこの環境変数を外しておきましょう。
- **SQLite を使っていてサーバーが起動できない場合**：イメージに同梱されているオフラインツールを使い、`docker compose exec qalum-server seedadmin -db /var/lib/qalum -user admin` を実行すると、新しいランダムな管理者パスワードを発行できます。

> ダウンロードした `qalum-server` の単体バイナリを Linux / macOS / Windows ホスト上で直接実行する場合は、`qalum-server -config config.yaml` の 1 行だけで起動できます（この場合は `server.listen` を `127.0.0.1:18080` にバインドして問題ありません）。

:::tip 次のステップ
コンテナが起動したら、外部向けの HTTPS リバースプロキシを接続しましょう → **[リバースプロキシの設定（Traefik / Nginx / Caddy）](./reverse-proxy)**。
:::
