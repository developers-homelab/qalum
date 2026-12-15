---
sidebar_position: 6
title: バックアップ・アップグレード・監視・トラブルシューティング
description: Qalum Server 公開後の日常運用ガイド。バックアップと安全なアップグレードの原則、監査アーカイブのチェーン検証、ヘルスチェックと Prometheus メトリクス、よくあるトラブルの対処法をまとめています。
---

# バックアップ・アップグレード・監視・トラブルシューティング

**このページでできること**：公開後に安心して運用し続けるためのルーチンを整えます。取りこぼしのないバックアップ対象、アップグレード前の必須チェック、監視・アラート連携、そして夜間のトラブル時にもすぐ原因を引ける早見表をまとめました。

## 1. バックアップとアップグレードの原則

### バックアップが必要な 3 つのデータ
1. **データベース**：
   - 組み込み **SQLite**（WAL モード）の場合：`sqlite3 /var/lib/qalum/qalum.db ".backup '/backup/qalum.db'"` を使うか、サービスを停止したうえで `-wal`・`-shm` ファイルも一緒にコピーします。
   - **PostgreSQL / MySQL** の場合：社内で標準的に使っている `pg_dump`・`mysqldump` やボリュームスナップショットを利用します。
   - （Redis に保存されるのは数分で期限切れになるログインの一時状態だけなのでバックアップ不要です。ただしアクセス権はデータベースと同等に保護してパスワードを設定し、`maxmemory-policy noeviction` を指定してください。）
2. **監査アーカイブ先ディレクトリ**（`audit.archive.dir` を設定している場合）：その中にある `audit-*.jsonl` と `.manifest.json` ファイル。
3. **設定ファイル `config.yaml` と外部 Secret の管理台帳**。

### アップグレード前の鉄則
- **アップグレード前に必ずデータベースをバックアップする**：Qalum のデータベーススキーマは前方互換の移行のみを行い、**古いバイナリは新しいスキーマのデータベースでは起動を拒否します**。万が一ロールバックする場合は、アップグレード前のデータベースバックアップも一緒に戻す必要があります。
- **CLI と Server は別々のタイミングでアップグレードできる**：0.7.0 以降、クライアントとサーバーはトンネル接続時に双方が対応する最新のプロトコルバージョンを自動でネゴシエーションします（各バージョンは 1 つ前のマイナーバージョンと互換性があります）。全員に同じ日のアップデートを強制する必要はありません。

:::warning `v0.8.0` から `v0.9.0` へのアップグレード時のデータベース構造変更
`v0.9.0` より `qalum-server` は **panGOlin Framework** ベースのモジュラー構成と新しいデータベーススキーマを採用したため、**既存の `v0.8.0` データベースをそのまま引き継ぐことはできません**。先に旧データベースをバックアップしたうえで、新しいデータベースまたはボリュームで `v0.9.0` を起動し、`seed` で初期管理者を再作成してください（既存の CLI / Desktop バイナリはそのまま互換性があり、`qalum login` の再実行だけで接続できます）。
:::

### `v0.9.0` から `v0.9.1` へのアップグレード

Qalum `v0.9.1` は panGOlin Framework を `v0.8.0` に更新し、PostgreSQL のロール認可と管理者の監査アクセスを修正します。Qalum とフレームワークのバージョン番号は別です。

データベースをバックアップして旧 server を停止してください。既存の `v0.9.0` フレームワーク DB はそのまま移行できます。PostgreSQL は DB 管理者の接続で新版の `qalum-server -migrate` を実行し、成功後に `pangolin_app` を継承する app ログインで server を起動します。各プロセスで `QALUM__DATABASE__URL` を別々に設定し、実行中の server に管理者資格情報を渡さないでください。migrator の `QALUM_MIGRATION_RUNTIME_URL` で未作成の app ログインを作成できます。省略する場合は DBA が管理します。

SQLite／MySQL は新版 server の起動時に移行します。手動と claim のロール付与元は維持されます。付与元が不明な旧レコードは [フレームワークの照合ガイド](https://github.com/pangolin-framework/pangolin/blob/v0.8.0/docs/guides/oidc-origin-reconciliation.md) に従って分類し、再実行してください。migration 記録は削除しないでください。ロールバックには旧バイナリと移行前の DB バックアップの復元が必要です。

### 開発版：panGOlin Framework `v0.8.2`

現在の `develop` はフレームワーク `v0.8.2` を使用します。Qalum `v0.9.1` 正式版には含まれません。更新前に DB をバックアップして旧 server を停止し、PostgreSQL は DB 管理者で新版 `qalum-server -migrate` を実行して API キーの索引 migration `4930001` を適用した後、app ログインで起動します。Qalum の `5000000+` が適用済みでも必要です。必要な migration の欠落や記録済み checksum の不一致は起動時に拒否されます。

OIDC の既存設定と紐づけは自動変更しません。issuer の末尾 `/` を維持し、IdP の公開値と厳密に一致させます。issuer を変える場合は別の provider が必要です。subject は大文字・小文字、途中の空白、表示可能な Unicode を維持し、前後の空白、制御文字、255 bytes 超を拒否します。更新前に discovery を確認し、紐づけ解除には API が返した元の identity ID を使ってください。

### 監査ログが改ざんされていないか定期検証する
Qalum の監査ログは、レコード同士がハッシュチェーンで連結されています。毎週または毎月、定期ジョブで次を実行することをおすすめします。

```bash
qalum admin audit verify
```

データベースと `audit.archive.dir` 内の全アーカイブファイルについて、SHA-256 とハッシュチェーンのつながりに欠損がないか一括検証します。古いレコードを前倒しでアーカイブしてデータベースを軽くしたい場合は、まず `qalum admin audit archive --dry-run` で対象をプレビューしてから本実行してください（すべてのアーカイブは書き出し後に読み戻して照合してからデータベースから移されます）。

---

## 2. 監視とリアルタイムのパフォーマンス調査

### ヘルスチェックと Prometheus（管理用待ち受けポート `:18081`）

| エンドポイント | おすすめの用途 |
|---|---|
| `GET /healthz` | コンテナ / Kubernetes の Liveness Probe |
| `GET /readyz` | Readiness Probe |
| `GET /metrics` | Prometheus の Scrape Target |

注目しておきたい 5 つのメトリクス：
- `qalum_active_tunnels` / `qalum_active_channels`：現在稼働中のトンネル数と制御接続数
- `qalum_requests_total{category}`：公開トンネルへの総リクエスト数（ステータスコード区分別。5xx 急増アラートに有用）
- `qalum_request_duration_microseconds_sum{category}`：リクエスト処理時間の合計
- `qalum_channel_events_total{event}`：制御チャネルの接続・切断イベント数

### 動作が詰まったときに Go のプロファイルを取得する（デバッグ用の待ち受け `127.0.0.1:8082`）

既定でローカルのループバック上に開いているため、サーバーを再起動せずにその場でスナップショットを取得できます（パスワード漏えい防止のため `/debug/pprof/cmdline` は無効化済みです）。

```bash
# コンテナ内の全 goroutine 状態を取得（ハング調査の第一手）
docker exec <コンテナ名> wget -qO- 'http://127.0.0.1:8082/debug/pprof/goroutine?debug=2' > goroutines.txt

# 30 秒間の CPU プロファイル、またはメモリヒープを取得
docker exec <コンテナ名> wget -qO- 'http://127.0.0.1:8082/debug/pprof/profile?seconds=30' > cpu.pprof
docker exec <コンテナ名> wget -qO- 'http://127.0.0.1:8082/debug/pprof/heap' > heap.pprof
```

---

## 3. よくあるトラブル対処マニュアル

| 発生した症状 | 最も多い原因 | 解決方法 |
|---|---|---|
| **コンテナは緑で `healthy` なのに、ブラウザから `:18080` に一切つながらない** | コンテナ内の `server.listen` が `127.0.0.1:18080` になっており、外部から届かないのにコンテナ内部のヘルスチェックだけ通っている | `0.0.0.0:18080` に変更し、外部公開の制限は compose 側の `127.0.0.1:18080:18080` で行う |
| **コンソールと監査ログの送信元 IP がすべてリバースプロキシの内部 IP になる** | `proxy.trustedProxies` の設定漏れ、または広すぎる指定（`/16` サブネット全体など） | ログの `peer=` 表示を確認し、`trustedProxies` をプロキシコンテナ単体の IP `/32` に絞り込む |
| **トンネルの公開 URL を開くと証明書エラーまたは自己署名証明書が出る** | `*.example.com` しか取得しておらず、1 階層深い `*.tunnel.example.com` をカバーできていない | DNS-01 認証で `*.tunnel.example.com` 専用のワイルドカード証明書を追加取得する |
| **トンネル経由で大容量ファイルをアップロードすると約 1 分後に `504` が返る** | 前段の Traefik が既定の `readTimeout=60s` でリクエストを途中切断している | Traefik の entrypoint で `readTimeout` を `0` に設定し、制御は Qalum の `requestBodyIdleTimeout` に任せる |
| **コンテナが起動直後に終了する（終了コード `2`）** | 設定ファイルの構文ミス、環境変数キーのスペルミス、`forwardedHeaders` 有効時に `trustedProxies` が未指定、または Control Host と Tunnel Domain の重複 | `docker compose logs qalum-server` を確認する。エラーメッセージが該当キーを名指しで教えてくれます |
| **`/console/` を開くとフロントエンドが組み込まれていない旨のエラーが出る** | 手動ビルド時に `web/console` で先に `npm run build` を実行し忘れている | フロントエンドを先にビルドしてから Go バイナリをコンパイルするか、GitHub 公式の GHCR イメージを使用する |
| **環境変数 `QALUM_SERVER_CONFIG` を変えたのに反映されない** | compose に `command: ["-config", ...]` が書かれており、コマンドライン引数が環境変数に勝っている | `command:` を削除し、起動ログの `configuration loaded` で実際に読み込まれたファイルを確認する |
| **ログインがずっと `503 unavailable` を返す** | `cache.url` を設定しているが、Redis が切断されているかメモリ上限に達している（`noeviction`） | Redis の疎通とメモリ使用量を確認する。Redis が復旧すればログインも自動で回復します |
