---
sidebar_position: 1
title: 1 つの YAML で複数サービスをまとめて起動する
description: qalum-compose.yaml の書き方を学び、バックエンド API・フロントエンド・任意のデバッグツールを依存順に起動できる再利用可能なスタックとしてまとめます。
---

# 1 つの YAML で複数サービスをまとめて起動する

**このページでできること**：最初の `qalum-compose.yaml`（**compose ファイル**と呼びます）を作成し、チーム全員がターミナルを 3 つ開いて順番に `qalum connect` を 3 回打つ手間を省き、コマンド 1 行ですべてまとめて立ち上げられるようにします。

## 「スタック」はどんなときに使う？

公開したい Web アプリが 1 つだけなら、[ディレクトリ設定](../cli/team-local-config)（`.qalum/config`）だけで十分便利です。
一方で、次のように複数のサービスを同時に扱う場面では、少し工夫が必要になります。

- バックエンド API が**先に接続されてから**フロントエンドを立ち上げないと、つなぎ先がない
- 普段の開発では `api` と `web` だけ動かせばよく、バグ調査のときだけ `inspector` のデバッグ用トンネルを追加で開きたい

そんなときに活躍するのが **Qalum Compose** です。Docker Compose と同じように直感的な感覚で複数サービスをまとめて管理できます。

## 最初の `qalum-compose.yaml` を書いてみよう

ソースコードのフォルダ直下に `qalum-compose.yaml` を作成します（設定のみを記述し、キーや資格情報は一切含めないため、安心して Git にコミットできます）。

```yaml title="qalum-compose.yaml"
name: shop

servers:
  staging:
    host: https://control.staging.example.com

currentServer: staging
randomFallback: reject

connections:
  # 1. バックエンド API（最初に起動）
  api:
    app: shop-api
    servicePort: 8080

  # 2. フロントエンド（api の接続完了を待ってから起動し、apps/web 配下の動的ポートを自動追跡）
  web:
    app: shop
    servicePort: auto
    serviceDir: apps/web
    servicePortRange: 5173-5199
    dependsOn: [api]

  # 3. 任意のデバッグツール（普段は起動せず、--profile debug 指定時のみ一緒に起動）
  inspector:
    app: shop-debug
    servicePort: 9229
    inspect: true
    profiles: [debug]
```

## 押さえておきたい 4 つの便利な仕組み

### 1. `dependsOn`：依存順に起動し、逆順に終了する
上の例では `web` が `api` に依存しています。起動時、Qalum はまず `api` が確実に「接続済み」になるのを待ってから `web` を開きます。逆に終了（`down`）するときは `web` → `api` の順に閉じます。万が一うっかり循環依存を書いてしまっても、起動前にすぐ知らせてくれるため、1 本も誤って開くことはありません。

### 2. `profiles`：「毎回開くもの」と「必要なときだけ開くもの」を分ける
- `profiles` を書いていないサービス（`api` や `web` など）：`qalum compose up` を実行するだけで自動的に起動します。
- `profiles: [debug]` を指定したサービス（`inspector` など）：普段は邪魔にならず、デバッグしたいときに `--profile debug` を付けると一緒に起動します。
- 特定のサービスを名指しで起動した場合（例：`qalum compose up inspector`）は、`profiles` が付いていてもそのまま起動し、依存先のサービスも自動的に先に立ち上げてくれます。

### 3. `name` とトンネルの命名ルール
`name`（小文字の英数字と `-`・`_` が使用可能。省略するとフォルダ名になります）を指定すると、スタック内の各トンネルに自動でプレフィックスが付きます。上の例では、`qalum ps` やデスクトップアプリ上の完全なトンネル名は `shop-api`・`shop-web` となるため、別のリポジトリの `api` と名前がぶつかる心配がありません。一方で `qalum compose` のコマンド内では、そのまま短い名前 `api`・`web` で指定できます。

### 4. デスクトップアプリとも完全同期
スタックはバックグラウンドの `daemon` が一元管理しています。ターミナルから一度起動しておけば、**Qalum Desktop** の「スタック」タブに自動で表示され、あとはマウスクリックだけで開け閉めできます。

## 指定できるすべてのフィールド一覧

| 記述場所 | 使用できるフィールド | 説明 |
|---|---|---|
| **トップレベル** | `name`、`servers`、`currentServer`、`randomFallback`、`connections`（必須） | 一度に起動するサービスはすべて同じサーバーへ接続されます（優先順：`--server` → compose ファイルの `currentServer` → ディレクトリの既定サーバー） |
| **各接続** | `app`、`serviceHost`、`servicePort`（必須・数値または `auto`）、`serviceDir`、`servicePortRange`、`serviceProtocol`、`serviceSni`、`serviceTlsVerify`、`randomFallback`、`inspect`、`inspectMaxEntries`、`inspectMaxMB`、`dependsOn`、`profiles` | `detach`（`up -d` で制御）と `restart`（再起動時にスタックを自動復元しないため）は指定不可。フィールド名のスペルミスは起動前に該当箇所を指摘します。`${VAR}` 形式の変数展開には対応していません |

:::note 安全のためのガード機能
compose ファイルは外部リポジトリから取得するケースもあるため、ディレクトリ設定と同じ安全保護が働きます。同じサーバー名でアドレスが異なる場合は拒否され、固定ポートでローカルサービスが待ち受けていないときは空のトンネルを開かずに事前警告します。また、ローカル以外のアドレスへの転送やファイル内でのリクエスト記録の有効化についても、明確に通知されます。
:::

:::tip 次のステップ
YAML の書き方がわかったら、毎日使える 5 つのコマンドを確認しましょう → **[`qalum compose` の日常操作](./commands)**。
:::
