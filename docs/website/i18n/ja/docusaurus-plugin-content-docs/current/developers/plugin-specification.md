---
sidebar_position: 3
title: CLI プラグイン仕様とセキュリティ境界
description: Qalum CLI プラグインの技術コントラクト完全仕様：命名規則、ディレクトリ探索順、Metadata JSON 仕様、引数とシグナルの転送、および必須のセキュリティ境界。
---

# CLI プラグイン仕様とセキュリティ境界

Qalum の CLI プラグイン機構は **Docker `cli-plugins`** に準拠しており、公式の `qalum-compose` と `qalum-desktop` もすべてこの仕様に従っています。任意のチームやサードパーティが好みの言語（Go、.NET、Rust、Python など）で `qalum <名前>` のプラグインコマンドを開発できます。

## 1. ファイル名と探索の優先順位

- **実行ファイル名**：Linux／macOS では `qalum-<名前>`（実行権限を持つ通常ファイル、または通常ファイルを指す symlink）、Windows では `qalum-<名前>.exe`。
- **名前の制約**：正規表現 `^[a-z][a-z0-9]*$` に一致する必要があります（小文字アルファベットで始まり、小文字英数字のみが続く形式）。
- **組み込みコマンド優先**：既存の組み込みコマンドやエイリアス（`help`、`completion` を含む）と名前が重複する場合は、一律で無効（`builtin`）と判定され実行されません。

CLI は以下の固定順で探索します（**`PATH` は一切スキャンせず**、システム共有ディレクトリもありません）。

```mermaid
flowchart LR
  D1["1. ~/.qalum/config の cliPluginsExtraDirs<br/>（絶対パス限定。ディレクトリ設定では指定不可）"] --> D2["2. <設定ホーム>/cli-plugins<br/>（個人用カスタムプラグイン）"]
  D2 --> D3["3. <qalum 実行ファイルの実際のディレクトリ>/cli-plugins<br/>（symlink 解決後。公式インストール先）"]
```

**先に見つかったものが優先（フォールバックなし）**：複数のディレクトリに同名ファイルが存在する場合、最初に見つかった 1 つだけが採用されます。仮に最初に見つかったファイルの metadata が無効であっても、後続ディレクトリの同名ファイルは**試行しません**。これにより、乗っ取りやバージョン誤認を防ぎます。

## 2. Metadata ハンドシェイク契約（`qalum-cli-plugin-metadata`）

`qalum --help` の実行時やプラグイン起動前、CLI は実行ファイルへ単一引数 `qalum-cli-plugin-metadata` を直接渡して呼び出し（シェル経由なし、stdin なし、Windows でコンソールウィンドウを開かない）、**10 秒タイムアウト**・**stdout 上限 1 MiB**（stderr 上限 4 KiB）の範囲内で JSON を読み取ります。

```json
{
  "SchemaVersion": "0.1.0",
  "Version": "0.8.0",
  "ShortDescription": "Open and manage stacks from qalum-compose.yaml",
  "ShortDescriptions": {
    "en": "Open and manage stacks from qalum-compose.yaml",
    "zh-TW": "依 qalum-compose.yaml 開啟與管理連線組",
    "ja": "qalum-compose.yaml からスタックを開いて管理する"
  },
  "Hidden": false
}
```

| フィールド | 必須 | 仕様 |
|---|---|---|
| `SchemaVersion` | **はい** | `MAJOR.MINOR.PATCH` 形式でメジャーバージョンが `0` または `1` であること（`"0.1.0"` を推奨） |
| `Version` | いいえ | プラグインのバージョン文字列 |
| `ShortDescription` | いいえ | 既定の英語概要（CLI の言語が `ShortDescriptions` にない場合に使用） |
| `ShortDescriptions` | いいえ | `en`、`zh-TW`、`ja` に対応する多言語概要。形式不正時は黙って無視され、有効判定には影響しません |
| `Hidden` | いいえ | `true` にすると `qalum --help` には表示されませんが、直接呼び出すことはできます |

:::tip Windows 開発時のヒント
metadata JSON を出力する際は、非 ASCII 文字を `\uXXXX` にエスケープした純粋な ASCII とすることを推奨します。Windows コンソールのコードページ（Code Page）差異による文字化けを防げます。また、GUI 実行ファイル（.NET Desktop など）の場合、metadata 応答時には**ウィンドウフレームワークを初期化せず**、ミリ秒単位で即座に返却してください。
:::

有効なプラグインは `qalum --help` のコマンド一覧に組み込まれ、名前の横に `*` が付きます。無効なファイルや読み取れないディレクトリは、末尾の `Invalid Plugins:` にまとめて表示され、具体的な理由（`name`、`builtin`、`metadata-failed`、`metadata-invalid`、`schema-version`、`relative-dir`、`unreadable-dir`、`executable-dir`）が示されます。

## 3. 引数・標準ストリーム・シグナルの転送

ユーザーが `qalum --lang ja myplugin subcmd --flag` を実行した場合：
- **`argv[1:]` をそのまま転送**：実行ファイルが受け取る引数には、先頭のグローバルフラグとプラグイン名自体も含まれます（`["--lang", "ja", "myplugin", "subcmd", "--flag"]`）。「`qalum <名前>` 経由の呼び出し」と「`qalum-<名前>` の直接実行」の両方に対応させることを推奨します。
- **I/O と環境変数の透過転送**：`stdin`、`stdout`、`stderr` および環境変数はそのまま引き継がれます。
- **シグナルと終了コードの忠実な伝播**：CLI は終了シグナルを捕捉してプラグイン子プロセスへ転送します。プラグインの終了コードはそのまま `qalum` の終了コードになります（シグナル終了時は `128 + signal`）。

## 4. 必須アーキテクチャ境界（Plugin Boundary Contract）

複数プログラム間でのファイル競合、秘密鍵の漏洩、仕様の乖離を防ぐため、すべての Qalum プラグインは次の 5 つの鉄則を守る必要があります（公式リポジトリでは `cmd/qalum-compose/boundary_test.go` と `desktop/tests/Qalum.Desktop.Tests/PluginBoundaryTests.cs` で自動静的検証を行っています）。

1. **すべての操作は [Daemon API](./daemon-api-protocol) 経由のみ**：`.qalum/config` や `qalum-compose.yaml` を自前で解析せず、ディレクトリやファイルのパスを API 経由で daemon に渡してください。
2. **`~/.qalum/` 配下のファイルを一切読み書きしない**：プラグイン独自の UI 設定などを保存したい場合は、専用ディレクトリを使用してください（例：Desktop は `QALUM_DESKTOP_HOME` を使用）。
3. **子プロセスとして `qalum` CLI を実行しない**：Daemon が起動していない場合は、`qalum daemon start` の実行を案内する親切なメッセージを表示し、非ゼロの終了コードを返してください。
4. **IPC エンドポイントを自前で算出しバージョンネゴシエーションを行う**：`QALUM_CONFIG_HOME`／`~/.qalum` からソケットまたは Named Pipe を算出し、起動時に `GET /_ping` で `API-Version` と `Min-API-Version` を確認してください。
5. **CLI の言語・対話設定を引き継ぐ**：コマンドラインで渡された `--lang`／`--interactive`／`--no-interactive` を最優先とし、未指定時は `GET /v1.2/info` の `language` と `interactive` フィールドを参照してください。
