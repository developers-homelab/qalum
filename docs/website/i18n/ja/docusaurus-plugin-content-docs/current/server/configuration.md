---
sidebar_position: 5
title: サーバー設定リファレンスと環境変数ルール
description: qalum-server の全設定項目の早見表、3 層の優先順位、QALUM__* 環境変数の変換ルール、およびコンソールから再起動なしで変更できる設定をまとめています。
---

# サーバー設定リファレンスと環境変数ルール

このページは、システム管理者がすべての設定キーと既定値を引くためのリファレンスです。実行中のバージョンと 100% 一致した一覧を確認したいときは、いつでもバイナリ自体に次のコマンドで問い合わせられます。

```bash
qalum-server -h
```

## 3 層の設定優先順位とマージの仕組み

`qalum-server` は 3 つの設定ソースに対応しており、**キー単位（per-key）でマージ**されます（たとえば `control.host` だけを上書きしても、隣の `control.pongTimeout` が消えることはありません）。

```text
高  コマンドライン引数  --server.listen=0.0.0.0:18080   （必ず = が必要）
│   環境変数            QALUM__SERVER__LISTEN=0.0.0.0:18080
│   YAML ファイル       -config /etc/qalum/config.yaml または QALUM_SERVER_CONFIG
低  組み込みの既定値
```

### 環境変数の命名ルール（`QALUM__`）

- 先頭は必ずアンダースコア 2 つの **`QALUM__`** で始め、階層の区切りにも**アンダースコア 2 つ `__`** を使います。配列の添字は `0`・`1` を 1 階層として表現します。
- 各フィールド名に含まれるキャメルケースは、大文字＋単一アンダースコアへ変換します（例：`adminListen` → `ADMIN_LISTEN`）。
- 例：`domains[0].host` → `QALUM__DOMAINS__0__HOST`、`identity.providers[0].clientSecret` → `QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET`。
- **厳格な誤入力チェック**：`QALUM__*` のキー名を 1 文字でも書き間違えると、起動を拒否して（終了コード `2`）正しいスペル候補を表示します。アンダースコアが 1 つ足りない場合（例：`QALUM_CONTROL_HOST`）は起動ログに `WARN` が出ます。上書きされたキーは出どころのみがログに記録され、**値そのものは一切出力されません**。
- **値の書式**：時間は `30s`・`5m`・`1h30m`、サイズは `32MiB`・`1GiB` と書きます。通常のリストはカンマ区切り `a,b,c`（リスト全体を置換）です。OIDC のグループ一覧（`allowedGroups`・`adminGroups`）は LDAP DN 内のカンマと衝突しないよう改行 `\n` 区切りになります。Map 型（`allowedClaims`・`labels`・`integrations`）は YAML ファイルでのみ指定できます。

:::tip コンソールから「再起動なし」で変更できる設定
Web コンソールの **「管理 / 設定」** から変更すると、再起動なしで即座に反映されます。対象は `console.pollInterval`、`accessTokenTTL`、`sessionTTL`、`idleTimeout`、`identity.registration`、`limits.*`、`tunnels.gracePeriod`、`tunnels.randomFallback`、`audit.retention`、さらにトンネルドメインの追加とコンソール管理の OIDC プロバイダーです。
:::

---

## 全設定項目の早見表

### ネットワークと基本データ（`server` / `proxy` / `control` / `domains`）

| 設定キー | 既定値 | 説明 |
|---|---|---|
| `server.listen` | `127.0.0.1:8080` | 公開の待ち受けアドレス（コンテナ内では `0.0.0.0:18080` に変更） |
| `server.adminListen` | `127.0.0.1:8081` | 管理用の待ち受けアドレス（`/healthz`・`/readyz`・`/metrics`） |
| `server.debugListen` | `127.0.0.1:8082` | デバッグ用の待ち受け（`/debug/pprof/`）。`""` にすると無効 |
| `server.dataDir` | `.` | SQLite データベースとローカル状態の保存ディレクトリ（コンテナでは永続ボリュームをマウント） |
| `server.drainTimeout` | `30s` | 終了シグナル受信後、処理中リクエストの完了を待つ猶予時間 |
| `server.nodeID` | ホスト名 | コンソールのライブ画面に表示されるノード名 |
| `proxy.forwardedHeaders` | `false` | `X-Forwarded-*` ヘッダーを信頼するか（有効時は次の 2 項目のいずれかが必須） |
| `proxy.trustedProxies` | 空 | 信頼するリバースプロキシの正確な IP または CIDR の一覧 |
| `proxy.trustedHopCount` | `0` | リバースプロキシの段数（`trustedProxies` とは排他） |
| `proxy.proxyProtocol` | `false` | PROXY protocol v1/v2 を有効化（L4 ロードバランサー向け） |
| `control.host` | — | 管理用ホスト名（Control Host） |
| `control.keepaliveInterval` / `pongTimeout` | `30s` / `10s` | 制御チャネルのキープアライブ間隔と切断判定タイムアウト |
| `control.allowedOrigins` | 空 | 制御チャネルで許可する WebSocket Origin の一覧 |
| `domains[].id` / `host` / `default` | — | Tunnel Domain の一覧（少なくとも 1 件に `default: true` を設定） |
| `domains[].reservedLabels` | 組み込みに追加 | 割り当てを禁止するサブドメインラベルを追加指定（組み込みで `www`、`api`、`admin`、`control`、`mail`、`smtp`、`imap`、`ftp`、`ns`、`mx`、`autodiscover`、`_domainkey`、`_dmarc` を予約済み） |

### 通信上限・トンネル・監査・コンソール（`limits` / `tunnels` / `audit` / `console`）

| 設定キー | 既定値 | 説明 |
|---|---|---|
| `limits.maxRequestBody` / `maxResponseBody` | `32MiB` / `1GiB` | 1 リクエストおよびレスポンス本文のサイズ上限 |
| `limits.maxHeaderBytes` | `64KiB` | リクエストヘッダー合計サイズの上限 |
| `limits.responseHeaderTimeout` | `30s` | トンネルへ送信後、ローカルサービスからレスポンスヘッダーが返るまでのタイムアウト |
| `limits.requestBodyIdleTimeout` | `60s` | 呼び出し側のリクエスト本文送信停止、またはレスポンス本文読み取り停止に対する双方向アイドル上限 |
| `limits.maxStreamsPerTunnel` | `128` | トンネル 1 本あたりの最大同時リクエスト数 |
| `limits.maxTunnelsPerIdentity` | `10` | 1 アカウントが同時に開けるトンネル数の上限（`0` で無制限） |
| `tunnels.gracePeriod` | `60s` | 予期しない切断後、元の所有者のためにプレフィックスを保持する猶予期間（期間中は `503` + `Retry-After` を返却） |
| `tunnels.randomFallback` | `false` | 希望の名前が使用中のとき、`<名前>-<ランダム文字列>` への代替を許可するか |
| `audit.retention` | `365d` | 監査ログの保持日数（`0` で永久保持） |
| `audit.archive.dir` | 空 | 保持期間を超えた監査 JSONL と `.manifest.json` のアーカイブ先ディレクトリ |
| `console.enabled` | `true` | `/console/` の Web コンソールと API を有効にするか |
| `console.accessTokenTTL` | `5m` | アクセストークンの有効期間（上限 `15m`、`sessionTTL` 以下であること） |
| `console.sessionTTL` / `idleTimeout` | `720h` / `72h` | ブラウザログインの最長有効期間と、無操作によるサインアウト時間 |
| `console.pollInterval` | `5s` | ライブ画面の更新・ハートビート間隔（最短 `1s`） |

### 外部データベース・キャッシュ・初期管理者・システム環境変数

| 設定キー / 環境変数 | 既定値 | 説明 |
|---|---|---|
| `database.url` | 空（SQLite） | `postgres://...`（PostgreSQL 16）または `mysql://...`（MySQL 8.0.13+ / 8.4） |
| `QALUM_MIGRATION_RUNTIME_URL` | 未設定 | PostgreSQL migrator 専用。未作成の app ログインを作成し `pangolin_app` を付与する接続 URL。両接続は同じ DB を指定 |
| `cache.url` | 空（インメモリ） | `redis://...`、`rediss://...`、`unix://...`（Redis 6.2+ / Valkey） |
| `seed.username` / `password` / `name` / `resetAdmin` | — | 最初の管理者の作成および緊急リセット |
| `QALUM_SERVER_CONFIG` | コンテナ既定 `/etc/qalum/config.yaml` | ベースとなる YAML ファイルのパス（`""` で組み込み既定値のみ使用） |
| `GOMEMLIMIT` / `GOMAXPROCS` | 未設定 | Go のメモリソフト上限（例：`512MiB`）と CPU 並列度の制限 |
| `SSL_CERT_FILE` / `SSL_CERT_DIR` | システム既定 | プライベート CA で署名された OIDC IdP と通信するときに信頼する CA 証明書を指定 |

> コンテナイメージには `tzdata` が含まれていないため、サーバーログの時刻はすべて **UTC** で統一されています。サーバーの終了コードは、`2` が設定エラー（未起動）、`1` が実行時エラー（待ち受けポートやデータベースの障害）を表します。
