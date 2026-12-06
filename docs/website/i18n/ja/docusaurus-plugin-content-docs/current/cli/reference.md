---
sidebar_position: 8
title: CLI リファレンス（コマンド・補完・管理・ファイル保存先）
description: Qalum に慣れた方向けのクイックリファレンス。全コマンド一覧、グローバルフラグ、Tab 補完、多言語表示、qalum admin 管理コマンド、終了コード、ローカルファイルの保存先をまとめています。
---

# CLI リファレンス

このページは「Qalum の使い方はもう分かっていて、コマンドやオプション、終了コード、設定ファイルの場所を 10 秒で引きたい」という方向けの早見表です。

## よく使う個人設定：Tab 補完と表示言語

### ターミナルの Tab 自動補完を有効にする

```bash
qalum completion install               # 現在のシェルを自動検出（bash / zsh / fish / powershell）
qalum completion install zsh           # シェルを明示的に指定する場合
qalum completion install --uninstall   # 補完設定をきれいに削除
```

ターミナルを再起動すると、`qalum` と打って Tab キーを押すだけでサブコマンドやフラグが自動補完されるようになります（何度実行しても安全に上書きされ、同じ設定が重複して追記されることはありません）。

### ターミナルの表示言語を切り替える（`en`、`zh-TW`、`ja` に対応）

```bash
qalum config lang ja                   # 恒久的に日本語へ変更
qalum config lang                      # 現在有効な言語を確認
qalum --lang en ps                     # 今回 1 回だけ英語で表示
```

優先順位：`--lang` → 環境変数 `QALUM_LANG` → 設定ファイル → OS のロケール → `en`（`--json` 出力のキー名はつねに英語のまま翻訳されません）。

---

## グローバルフラグ（すべてのコマンド・プラグイン共通）

| フラグ | 役割 |
|---|---|
| `--lang <en\|zh-TW\|ja>` | 今回 1 回だけ表示言語を上書き |
| `--interactive` | 標準入力がターミナル（TTY）でない場合でも対話モードを強制有効化（パイプで 1 行ずつ入力を渡せます） |
| `--no-interactive` | すべての対話プロンプトを無効化。必須項目の不足や破壊的操作での `--force` 漏れは終了コード `2` で即座に失敗 |

---

## 全コマンド早見表

| カテゴリ | コマンド | よく使うフラグ |
|---|---|---|
| **ログインとキー** | `qalum login <server>`<br/>`qalum whoami`<br/>`qalum logout [<server>]` | `--name`、`--label`、`--no-browser`、`--qrcode`、`--new-key`、`--timeout`、`--json` |
| **サーバー設定** | `qalum config server add\|list\|use\|modify\|remove` | `--host`、`--global`、`--local`、`--force`、`--json`、`--no-header` |
| **接続設定** | `qalum config init [<name>]`<br/>`qalum config connection add\|list\|modify\|rename\|remove` | `--app`、`--service-host`、`--service-port <ポート\|auto>`、`--service-dir`、`--service-port-range`、`--service-protocol`、`--service-sni`、`--service-tls-verify`、`--detach`、`--restart <no\|always\|unless-stopped>`、`--inspect`、`--inspect-max-entries`、`--inspect-max-mb`、`--global`、`--local`、`--force` |
| **トンネル操作** | `qalum connect [<name>]`<br/>`qalum ps`<br/>`qalum logs <name>`<br/>`qalum disconnect <name> \| --all` | `-d`/`--detach`、`--server`、`--no-check`、`--random`、`--no-random`、`--save`、`--no-save`、`-f`（logs）、`--json`、`--no-header` |
| **確認とリプレイ** | `qalum inspect [<name> [<id>]]`<br/>`qalum replay <name> <id>` | `--status`、`--path`、`-n`、`-f`、`--enable`、`--disable`、`--clear`、`--body req\|resp`、`--raw`、`--curl`、`--web`、`--port`、`--no-open`、`--revoke`、`--yes`、`--method`、`-H`、`--remove-header`、`--body-file` |
| **リモート制御** | `qalum remote on\|off\|allow\|disallow\|manage\|status` | `--server`、`--global`、`--local`、`--yes`、`--json` |
| **常駐と診断** | `qalum daemon status\|start\|stop\|restart`<br/>`qalum daemon autostart enable\|disable\|status`<br/>`qalum doctor` | `--dry-run`、`--json` |
| **ツールとプラグイン** | `qalum version`<br/>`qalum completion install`<br/>`qalum compose ...` / `qalum desktop` | [Compose コマンド](../compose/commands) と [デスクトップ版](../desktop/getting-started) を参照 |

---

## システム管理者コマンド（`qalum admin`）

管理者は、ローカルで承認済みのデバイスキーをそのまま使ってターミナルからサーバーを管理できます（別途管理者用キーを発行する必要はありません。`--server` と `--json` に対応し、スクリプトから破壊的操作を行う場合は `--force` が必要です）。

```bash
# ユーザー管理と登録承認
qalum admin user list [--status active|pending|suspended]
qalum admin user show <id>
qalum admin user modify <id> --display-name "新しい表示名"
qalum admin user set-password <id>         # ターミナルで非表示入力を 2 回、または stdin から 1 行渡して --force
qalum admin user suspend <id>              # アカウントを停止し、稼働中トンネルをすべて即座に切断
qalum admin user resume <id>
qalum admin user delete <id>
qalum admin user pending | approve <id> | reject <id>

# ロールと権限の管理
qalum admin role list
qalum admin role create <name> [--description "..."]
qalum admin role update <role> [--name "..."] [--description "..."]
qalum admin role delete <role>
qalum admin role grant <user-id> <role>
qalum admin role revoke <user-id> <role>

# キーの照会と緊急失効（--reason は最大 200 文字、監査ログに記録）
qalum admin devicekey list <user-id>
qalum admin devicekey revoke <user-id> <key-id> [--reason "ノートPC紛失"]
qalum admin apikey list <user-id>
qalum admin apikey revoke <user-id> <key-id> [--reason "キーのローテーション"]

# セッションと監査証跡
qalum admin session list --active
qalum admin session list --user <user-id> --since 2026-09-01T00:00:00Z
qalum admin audit export [--since ...] [--until ...] [--type ...] [--principal ...] > audit.jsonl
qalum admin audit verify                   # ハッシュチェーン全体を再計算（アーカイブ分を含む）
qalum admin audit archive [--before ...] [--dry-run]

# Remote のガバナンス管理
qalum admin remote default [allow|deny]
qalum admin user remote <user-id> <follow|allow|deny>
qalum admin remote devices [--seen-before ...]
qalum admin remote revoke <device-id>
```

---

## 終了コード（Exit Codes）

| 終了コード | 意味 |
|---|---|
| `0` | 成功 |
| `1` | 一般的な実行時エラー |
| `2` | コマンド引数の誤り、設定ファイルの破損／競合、非対話モードでの必須項目または `--force` 不足、ポート自動検出の複数候補で確認不可 |
| `3` | 認証失敗（キーの拒否・失効、未ログイン、または確認コードの不一致） |
| `4` | サーバーに接続できない（リトライ可能） |
| `5` | トンネルの作成失敗（公開名の拒否など） |
| `6` | ローカルサービスが待ち受けていない（またはリプレイ時にローカルサービスが無応答） |
| `130` | `Ctrl-C` による中断 |

---

## ローカル設定ディレクトリと環境変数

3 つの OS すべてで、個人用の設定は **`~/.qalum/`** に保存されます（Windows では `C:\Users\<ユーザー名>\.qalum`。このディレクトリを削除すると、このマシン上の Qalum の状態を丸ごと初期化できます）。

- `~/.qalum/config`：サーバー、個人用の接続、表示言語などの設定（ユーザー設定）
- `~/.qalum/keys/`：デバイスキーの秘密鍵と Remote のペアリングファイル（POSIX パーミッション `0600`）
- `~/.qalum/remote.json`：Remote の許可・除外ルール
- `~/.qalum/daemon-state.json`：daemon の再起動をまたぐ状態（再起動ポリシーと Remote のオン／オフ）
- `~/.qalum/stacks.json`：登録済みのスタック一覧
- `~/.qalum/cli-plugins/`：自分で置いた CLI プラグインの保存先

| 環境変数 | 用途 |
|---|---|
| `QALUM_CONFIG_HOME` | 別の隔離された設定ディレクトリを使用（独立した daemon もあわせて分離されます） |
| `QALUM_HOST` / `QALUM_TOKEN` | CI／自動化専用のサーバー URL と API キー（必ずセットで設定） |
| `QALUM_LANG` | 表示言語を上書き |
| `QALUM_NO_INTERACTIVE` | `1` または `true` にすると対話プロンプトを完全に無効化 |
| `QALUM_DAEMON_IDLE` | トンネルがないときの daemon 自動休止時間を変更（例：`5m`） |
| `NO_COLOR` | ターミナルのカラー出力を無効化 |
