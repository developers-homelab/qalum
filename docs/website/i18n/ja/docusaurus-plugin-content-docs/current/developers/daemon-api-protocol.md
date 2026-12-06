---
sidebar_position: 1
title: Daemon API プロトコル基礎（接続・セキュリティ・ストリーム）
description: Qalum Daemon のローカル Owner-Only IPC 転送、Windows SDDL と Unix Socket の権限、エンドポイント算出ルール、バージョンネゴシエーション、NDJSON ストリーム、エラー構造を詳しく解説します。
---

# Daemon API プロトコル基礎（接続・セキュリティ・ストリーム）

**対象読者**：プログラムからローカルのトンネルを自動制御したい開発者、独自監視ツールを作成したい開発者、または Qalum CLI プラグインを実装したいエンジニア向けです。完全な OpenAPI 3.1 仕様書は [`qalum-daemon.yaml`](/qalum-daemon.yaml) から直接ダウンロードできます。

Qalum Daemon API は Docker Engine API と同じ設計思想を採用しています。すなわち、**ローカル IPC 上の HTTP/1.1 REST** + **パス先頭のバージョンプレフィックス（`/v1.2/...`）** + **chunked NDJSON リアルタイムストリーム**です。`qalum` CLI、`qalum-compose`、Qalum Desktop のいずれも、このプロトコルの標準クライアントとして動作します。

## 1. なぜ TCP ポートを開かないのか？ローカル安全転送の設計

Daemon は **一切の TCP ポート（`127.0.0.1` を含む）を待ち受けません**。同一マシン上の別アカウントから loopback ポートへ接続できてしまうためです。代わりに、OS ネイティブの「単一所有者専用 IPC」を使用します。

| プラットフォーム | IPC エンドポイントの場所 | OS 権限と実装の詳細 |
|---|---|---|
| **Linux / macOS** | `<設定ホーム>/run/daemon.sock` | 先に `0700` の `run/` ディレクトリを作成してから `bind()` を実行し（アトミックな排他制御により TOCTOU 競合を防止）、その後ソケットを `0600` に設定します。パスはカーネルの `sockaddr_un.sun_path` 上限（**Linux 107 bytes、macOS 103 bytes**）の制約を受けるため、長すぎる場合はより短い `QALUM_CONFIG_HOME` を指定する必要があります |
| **Windows** | `\\.\pipe\qalum-daemon-<scope>` | Named Pipe に保護付き SDDL `D:P(A;;GA;;;<UserSID>)(A;;GA;;;SY)` を付与します（権限継承を無効化し、現在ログイン中のユーザー SID と LocalSystem にのみフルコントロールを許可。Unix の `0600` に相当） |

### エンドポイント算出ルール（全クライアント共通の必須仕様）

Daemon にはエンドポイントを上書きする環境変数はありません。**1 つの設定ホームにつき 1 つの daemon が固定で対応します**（別の daemon に接続したい場合は `QALUM_CONFIG_HOME` を切り替えてください。`QALUM_HOST` は API キー専用であり、エンドポイント算出には一切使われません）。

1. パスを取得します：`QALUM_CONFIG_HOME`（未設定の場合は `~/.qalum`、Windows では `%USERPROFILE%\.qalum`）。
2. **絶対パスへ変換して正規化**します（Go の `filepath.Clean(filepath.Abs(home))` と同等。末尾のスラッシュを除去し、元の大小文字は保持します）。
3. **Windows における `<scope>` の算出**：正規化したパスを UTF-8 エンコードして **SHA-256** ハッシュを計算し、**先頭 4 bytes（小文字 16 進数 8 文字）**を取り出します。

ローカルのエンドポイントを素早く確認するコマンド：

```bash
qalum daemon status --json
# daemon が起動していなくても、レスポンスの socket フィールドに正確なパスが出力されます
```

## 2. CSRF・リダイレクト対策のセキュリティミドルウェア

daemon に届くすべての HTTP リクエストは、まず 3 層のミドルウェア検証を通過します（対応ソース：`internal/cli/daemon/server.go`）。

1. **アクティビティタイマー（`activity`）**：処理中のリクエストがある間はアイドル終了カウントダウンを一時停止し、レスポンス完了後に再計測します。
2. **Host と送信元チェック（`checkOrigin`、Tailscale LocalAPI に準拠）**：
   - `Host` ヘッダー（ポート番号を除いた値）が **`qalum-daemon` と完全一致**していなければ、**`403 Forbidden`**（`error_code: "forbidden"`）を返します。
   - **`Origin` または `Referer` ヘッダーの付与を禁止**：いずれかが含まれていた場合は一律 **`403 Forbidden`** を返し、転送されたソケット経由の悪意ある Web ページからのクロスサイト呼び出しを防ぎます。
3. **バージョンプレフィックスの抽出（`versioned`）**：`/v<major>.<minor>/...` を解析し、daemon のサポート範囲内かを検証します。

```bash title="Linux / macOS で curl から直接呼び出す例"
SOCK="$(qalum daemon status --json | jq -r .socket)"
curl --unix-socket "$SOCK" -H "Host: qalum-daemon" http://qalum-daemon/v1.2/info
```

## 3. API バージョンネゴシエーションと前方互換性の原則

現在 daemon がサポートする範囲は **`Min-API-Version: 1.0`** から **`API-Version: 1.2`** までです。

1. クライアント起動時にまず **`GET /_ping`**（バージョンプレフィックスなし）を呼び出し、レスポンスヘッダーから `API-Version` と `Min-API-Version` を取得します。
2. 「双方がサポートする最大バージョン」を選び、以降すべてのパスプレフィックス（例：`/v1.2/tunnels`）として使用します。範囲外のバージョンを指定すると `400 api_version_unsupported` が返ります。
3. **フィールド拡張のルール**：JSON フィールドの追加ではバージョンは**上がりません**。クライアントはデシリアライズ時に**未知のフィールドを必ず無視**する必要があります。フィールドの削除やセマンティクスの変更を伴う場合のみバージョンが上がります。

| バージョン | 主な追加マイルストーン |
|---|---|
| `1.0` | システム情報、トンネルのライフサイクル、リアルタイムイベント、ログ、リクエスト検査・再送、ローカルインスペクター Web、ログインストリーム、Remote のオン／オフ |
| `1.1` | ユーザー設定の CRUD（サーバー・接続・リネーム）、環境診断（`/diagnostics`）、キー管理（`DELETE /credentials/{server}`）、Remote ペアリングと接続権限、`config`/`credentials`/`remote` イベント |
| `1.2` | ディレクトリ設定（`dir`/`scope` パラメーターと `/local-config`）、自動ポートと複数候補（`candidates`/`pid`）、スタック向けエンドポイント一式（`/stacks`）、接続の単発上書き（`overrides`）、`Status` での `language`/`interactive` 返却 |

## 4. NDJSON ストリームとイベントのバックプレッシャー保護

すべてのロングコネクション型エンドポイントは `Content-Type: application/x-ndjson` を返します（1 行につき独立した 1 つの JSON オブジェクトを書き込み、即時 flush します）。

- **接続切断＝キャンセル／終了**：非デタッチ（`detach: false`）でのトンネル起動やスタックの `up` ストリームでは、HTTP 接続を閉じると今回開いたトンネルを即座に閉じるよう daemon に通知されます。`/logins` や `/pairings` ストリームでは、接続を閉じるとフローが中断され、キーは一切保存されません。
- **イベント購読のバックプレッシャー（`GET /events`）**：
  - 購読開始時に過去のスナップショットは**補完送信されません**。正しい同期パターンは **先に `/events` を開く → 続いて `GET /tunnels`（および他の一覧）を取得する → 後続イベントを適用する** です。
  - 各購読者のイベントバッファ上限は **256 件** です。消費が追いつかずバッファが溢れた場合、daemon はその購読を能動的に切断します（欠損した状態ストリームをクライアントに渡さないため）。クライアントは切断を検知したら再接続し、スナップショットを取り直してください。
  - いずれかのクライアントが `/events` を購読している間、daemon はアイドル自動終了のカウントダウンを自動的に一時停止します（`GET /info` の `idle_paused` が `"subscribers"` になります）。

## 5. 統一エラーモデル（`APIError`）

`404` や `405 Method Not Allowed`（`Allow` ヘッダー付き）を含め、すべてのエラーは統一された JSON 構造で返されます。

```json
{
  "error": "\"demo\" is already connected; run qalum disconnect demo first",
  "error_code": "already_running",
  "exit_code": 2,
  "tunnel": { "name": "demo", "state": "connected", "local": 3000 }
}
```

- `error`：デバッグおよびログ確認用の英語メッセージ。
- `error_code`：安定した機械判別用コード。多言語クライアントはこのキーをもとに各言語のメッセージを表示してください。
- `exit_code`：対応する CLI 終了ステータスコード（0〜6）。
- **状況別の付加フィールド**：`tunnel`（競合または失敗したトンネル）、`exchange`（再送失敗の履歴）、`web`（ポート使用中時に `free_port` を添付）、`candidates`（`auto_port_ambiguous` 時のローカルサービス候補一覧）、`connection`（スタック内で失敗した接続）、`server`（スタックの `401 not_logged_in` 時にキー不足サーバーの `name` と `host` を添付。そのまま `POST /logins` に渡せます）。

### 全 `error_code` カテゴリ別一覧

| カテゴリ | エラーコード |
|---|---|
| **プロトコルとルーティング** | `bad_request`、`api_version_unsupported`、`forbidden`、`not_found` |
| **トンネルとローカルポート** | `already_running`、`no_such_tunnel`、`not_connected`、`tunnel_running`、`local_port_not_listening`、`auto_port_needs_local_config`、`auto_port_ambiguous` |
| **設定とディレクトリ設定** | `config_unreadable`、`config_unwritable`、`server_not_found`、`server_exists`、`server_host_taken`、`connection_not_found`、`connection_exists`、`local_config_not_found`、`local_config_exists` |
| **ログインとキー** | `not_logged_in`、`no_credential`、`invalid_credential`、`credential_busy`、`login_in_progress`、`no_such_login`、`no_question` |
| **検査と再送** | `no_such_exchange`、`not_replayable`、`replay_failed`、`port_in_use` |
| **Remote** | `not_paired`、`pairing_in_progress`、`remote_target_unavailable` |
| **スタック（Stacks）** | `stack_not_found`、`stack_exists`、`stack_invalid`、`stack_file_not_found`、`stack_name_changed` |

:::note クライアントとサーバー間のトンネル下層プロトコル（Wire Protocol）について
Daemon と `qalum-server` 間の WebSocket 制御トンネル（`/connect`）は、現在バージョン 2 とバージョン 3 のプロトコルに対応しています（ハンドシェイク時に自動ネゴシエーション）。
- 1 つの body chunk の上限は **32 KiB**、1 つの frame の上限は **256 KiB** です。
- **プロトコル v3（0.7.0 以降）**では本文を 4-byte binary header（`0x01 | flags | uint16_be(sidLen) | sid | rawPayload`）で転送し、Base64 による 33% のオーバーヘッドを削減しています。さらにストリーム単位のフロー制御ウィンドウ（`StreamWindow = 4 MiB`、`WindowGrant = 1 MiB`）を導入し、1 つの低速ダウンロードが同じトンネル上の他リクエストを遅延させるのを防いでいます。
:::
