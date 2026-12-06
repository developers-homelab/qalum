---
sidebar_position: 2
title: Daemon API v1.2 エンドポイント完全リファレンス
description: Qalum Daemon API v1.2 の全エンドポイント早見表：システム・イベント、トンネル、検査・再送、設定・ディレクトリ設定、スタック、ログイン・キー、Remote。
---

# Daemon API v1.2 エンドポイント完全リファレンス

すべてのパスにはネゴシエーション後のバージョンプレフィックス（例：`/v1.2/...`）を付与し、`Host: qalum-daemon` ヘッダーを添えてください。フィールド型と詳細サンプルは OpenAPI 3.1 仕様書 [`qalum-daemon.yaml`](/qalum-daemon.yaml) を直接参照できます。

> **`?dir=<絶対パス>&scope=local|global` について（v1.2）**：Daemon プロセス自身は自分の作業ディレクトリを一切使用しません。`dir` を省略した場合は常にユーザー設定のみを読み書きします。実在する絶対パスを `dir` に渡すと、daemon が上位ディレクトリへ `.qalum/config` を探索し、CLI と同一のマージおよびセキュリティチェック規則を適用します。

## 1. システム・バージョン・イベント・診断

| メソッド | パス | レスポンス | 説明 |
|---|---|---|---|
| `GET` | `/_ping` | `200 text/plain` (`OK`) | 生存確認および `API-Version`・`Min-API-Version` ヘッダーによるバージョンネゴシエーション |
| `GET` | `/v1.2/version` | `VersionInfo` | `api_version`、`min_api_version`、`version`、`os`、`arch` を返す |
| `GET` | `/v1.2/info` | `Status` | `pid`、`socket`、`config_home`、`tunnels`、`idle_in_ms`、`idle_paused`、`subscribers`、`language`、`interactive`、`version`、`since` を返す |
| `GET` | `/v1.2/events` | **NDJSON** `DaemonEvent` | リアルタイムイベントを配信：`tunnel`（`created`/`state`/`removed`/`warning`）、`daemon`（`stopping`）、`config`（`changed`、`resource: servers\|connections\|stacks` 付き）、`credentials`（`changed`）、`remote`（`changed`） |
| `POST` | `/v1.2/shutdown` | `204` | 先に 204 を返してから、すべてのトンネルを閉じて daemon を終了する |
| `GET` | `/v1.2/diagnostics` | `DiagnosticResult[]` | `?dir=&scope=` に対応。`qalum doctor --json` と同じチェックを実行（`QALUM_TOKEN` は読み取らない） |

## 2. トンネル管理とログ

| メソッド | パス | レスポンス | 説明 |
|---|---|---|---|
| `GET` | `/v1.2/tunnels` | `200 TunnelInfo[]` | すべてのトンネルを名前順で一覧表示（`origin`、`instance_id`、`scope`、`dir`、`stack`、`stack_connection` を含む） |
| `POST` | `/v1.2/tunnels` | `201 TunnelInfo`（バックグラウンド）<br/>`200` **NDJSON** `ConnectMessage`（フォアグラウンド） | `TunnelSpec` に従ってトンネルを開く。起動済みなら `409 already_running`、接続失敗なら `502 not_connected` |
| `DELETE` | `/v1.2/tunnels` | `200 TunnelInfo[]` | すべてのトンネルを閉じ、閉じた一覧を返す |
| `GET` | `/v1.2/tunnels/{name}` | `200 TunnelInfo` | 単一トンネルの状態を取得（`404 no_such_tunnel`） |
| `DELETE` | `/v1.2/tunnels/{name}` | `200 TunnelInfo` | 対象トンネルが完全に閉じるのを待ってから最終状態を返す |
| `GET` | `/v1.2/tunnels/{name}/logs` | **NDJSON** `LogLine` | メモリ上の保持ログを出力。`?follow=true` を付けると新しい行を継続受信 |

```json title="POST /v1.2/tunnels リクエスト例（既定ではローカル保存済みデバイスキーを使用。秘密鍵は IPC を通過しません）"
{
  "name": "demo",
  "server": "work",
  "credential": { "kind": "stored" },
  "app": "demo",
  "accept_random": false,
  "service_host": "127.0.0.1",
  "service_port": 3000,
  "service_protocol": "http",
  "detach": true,
  "inspect": { "enabled": true, "max_entries": 200, "max_bytes": 52428800 }
}
```

API キーを使用する場合は、`credential` を `{ "kind": "token", "token": "pthk_...", "server_host": "https://control.example.com" }` に変更してください（token がレスポンス・イベント・ログへ書き戻されることは一切ありません）。

## 3. リクエスト検査・再送とローカルインスペクター Web

| メソッド | パス | レスポンス | 説明 |
|---|---|---|---|
| `GET` | `/v1.2/tunnels/{name}/exchanges` | `ExchangeList` または **NDJSON** `ExchangeMessage` | `?full=true`（完全な payload を含む）と `?follow=true`（過去サマリーと `stats` 区切りを送信後、リアルタイムイベントを配信）に対応 |
| `DELETE` | `/v1.2/tunnels/{name}/exchanges` | `200 Stats` | そのトンネルで記録済みの全リクエストをクリア |
| `GET` | `/v1.2/tunnels/{name}/exchanges/{id}` | `200 ExchangeDetail` | 1 件の完全なヘッダー、body（`utf8` または `base64`）、ヘッダー書き換え差分、WebSocket メッセージを取得 |
| `POST` | `/v1.2/tunnels/{name}/exchanges/{id}/replay` | `201 Exchange` | `ReplaySpec` を渡す（`{}` はそのまま再送）。再送不可は `409 not_replayable`、アップストリーム疎通不可は `502 replay_failed` |
| `PUT` | `/v1.2/tunnels/{name}/recording` | `200 Stats` | `{"enabled": true\|false}` を渡して記録をリアルタイムにオン／オフ |
| `POST` | `/v1.2/inspector/sessions` | `200 WebInfo` | ローカルインスペクターを起動し、60 秒有効なワンタイムログイン URL を発行（`{"port": 4653, "lang": "ja"}` 等を指定可。ポート使用中時は `409 port_in_use` と `web.free_port` を返す） |
| `DELETE` | `/v1.2/inspector/sessions` | `200 WebInfo` | インスペクター Web を開いているすべてのブラウザから即座にログアウト |

## 4. 設定・ディレクトリ設定・保存済み接続

以下のエンドポイントはすべて `?dir=&scope=` に対応しています（`/local-config` の `GET` は `dir` 必須）。

| メソッド | パス | 説明 |
|---|---|---|
| `GET` / `POST` | `/v1.2/local-config` | 上位ディレクトリへディレクトリ設定を探索（`{root, file}` を返却）、または新しい `<dir>/.qalum/config` を作成（既存時は `409 local_config_exists`） |
| `GET` / `POST` | `/v1.2/servers` | 保存済みサーバーとキー状態（`approved\|pending\|none`）を一覧表示、またはサーバーを追加（同名 `409 server_exists`、同一アドレス `409 server_host_taken`） |
| `GET` / `PATCH` / `DELETE` | `/v1.2/servers/{name}` | サーバーの取得・アドレス更新・削除（サーバー削除ではデバイスキーは削除されません） |
| `PUT` | `/v1.2/current-server` | 既定サーバーを切り替え（`{"server": "work"}`） |
| `GET` / `POST` | `/v1.2/connections` | 保存済み接続の一覧表示または追加（ディレクトリ設定では `service_auto`、`service_dir`、`service_port_range` に対応） |
| `GET` / `PUT` / `DELETE` | `/v1.2/connections/{name}` | 保存済み接続の取得・設定の上書き・削除 |
| `POST` | `/v1.2/connections/{name}/rename` | 接続名を変更（`{"name": "shop"}`）し、Remote と daemon の状態も同期移動。トンネル実行中は `409 tunnel_running` |
| `POST` | `/v1.2/connections/{name}/connect` | 保存済み接続からトンネルを開く（`ConnectRequest`：`detach`、`server`、`pid`、`no_check`、`overrides`。自動ポートで複数候補がある場合は `409 auto_port_ambiguous` と `candidates` を返却） |

## 5. スタック（Stacks）

| メソッド | パス | 説明 |
|---|---|---|
| `GET` / `POST` | `/v1.2/stacks` | 登録済みスタックを一覧表示、または `{"file": "..."}`／`{"dir": "..."}` を渡して検証・登録（`?dry_run=true` で登録せず検証のみ） |
| `GET` / `DELETE` | `/v1.2/stacks/{stack}` | compose ファイルを再読み込みして各接続と孤立トンネルの状態を返却。`DELETE` は全トンネル（孤立を含む）を閉じてから登録解除し、元の YAML ファイルは変更しません |
| `POST` | `/v1.2/stacks/{stack}/up` | 依存順に起動（`StackUpRequest`：`connections`、`profiles`、`server`、`detach`、`pids`。フォアグラウンド時は **NDJSON** `StackMessage` ストリームを返却） |
| `POST` | `/v1.2/stacks/{stack}/down` | 依存の逆順でトンネルを閉じる。`{"remove_orphans": true}` を指定可能 |

## 6. ログインフローとキー

| メソッド | パス | 説明 |
|---|---|---|
| `POST` | `/v1.2/logins` | デバイスキーによるログインを開始し、**NDJSON** `LoginEvent` を返却（`started` → `message`/`approve`/`question` → `done`/`error`。同時実行は 1 件まで、競合時は `409 login_in_progress`） |
| `POST` | `/v1.2/logins/{id}/answer` | `question` への回答（確認コードまたは新規サーバー名）。body は `{"answer": "..."}` |
| `DELETE` | `/v1.2/logins/{id}` | 進行中のログインをキャンセル |
| `GET` | `/v1.2/credentials` | ユーザー設定にあるサーバーのデバイスキー公開メタデータを一覧表示（状態・ID・フィンガープリント・アカウント。秘密鍵は一切含みません） |
| `DELETE` | `/v1.2/credentials/{server}` | サーバー側でデバイスキーを失効させ、ローカルのキーファイルも削除（ログイン／ペアリング進行中は `409 credential_busy`） |

## 7. Qalum Remote

| メソッド | パス | 説明 |
|---|---|---|
| `GET` | `/v1.2/remote` | 各サーバーの Remote 状態を一覧表示（`RemoteStatus[]`） |
| `PUT` | `/v1.2/remote/{server}` | `enabled` または `manage_connections` を切り替え（片方のみ送信可。未ペアリングで `enabled` を有効化すると `422 not_paired`） |
| `POST` | `/v1.2/remote/{server}/pairings` | Remote デバイスのペアリングを開始し、**NDJSON** `RemotePairingEvent` を返却（URL と 8 桁コードを含む `approve` → `done`/`error`。Remote 自体は自動で有効化しません） |
| `GET` / `PUT` | `/v1.2/remote/{server}/connections` · `/{name}` | 単一接続の許可状態を取得または切り替え（`{"allowed": true\|false}`。`?dir=&scope=local` を付けるとディレクトリ設定側の許可を操作） |
