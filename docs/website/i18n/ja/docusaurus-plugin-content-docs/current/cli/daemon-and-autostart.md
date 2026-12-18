---
sidebar_position: 6
title: バックグラウンド常駐（Daemon）・自動起動・環境診断
description: Qalum のバックグラウンド daemon の仕組みと自動休止、PC 起動時に定番トンネルへ自動接続する設定、そして qalum doctor によるセルフ診断を解説します。
---

# バックグラウンド常駐（Daemon）・自動起動・環境診断

**このページでできるようになること**：Qalum に `daemon` というバックグラウンドプロセスがある理由、PC を起動しただけで指定のトンネルを自動接続させる手順、そして接続の調子がおかしいときに 1 行の診断コマンドで原因を突き止める方法を理解します。

## Daemon とは？ふだん意識する必要はありますか？

ふだんは**ほとんど手動で気にする必要はありません**。

`qalum connect` を実行すると、Qalum が自動的にあなた専用の管理役（`daemon`）をバックグラウンドで立ち上げ、CLI・Desktop・Compose のどこから開いたトンネルもまとめて一元管理してくれます。

- **省電力の自動休止**：手動操作をきっかけに起動した daemon は、**すべてのトンネルが閉じてから 5 分経つと**自動で終了し、メモリを無駄に使いません。トンネルが稼働している間、Qalum Desktop を開いている間、または Qalum Remote が有効な間は終了しません。
- **自動休止までの時間を変えたいとき**：`~/.qalum/config` に `"daemonIdle": "15m"` を設定するか、環境変数 `QALUM_DAEMON_IDLE=15m` を指定します。

### たまに使う 4 つのコマンド

```bash
qalum daemon status     # daemon が動いているか、稼働中トンネル数、休止までの残り時間を確認
qalum daemon start      # 手動で先に起動（Compose や Desktop を使う前など）
qalum daemon stop       # すべてのトンネルを閉じて daemon を終了
qalum daemon restart    # 新しいバイナリを適用し、引き継げるトンネルを再接続
```

`daemon restart` では、新しい daemon が保存済みのデバイスキーでバックグラウンドのトンネルを再接続します。フォアグラウンドの `connect` は自動的に再接続します。バックグラウンドで `QALUM_TOKEN` を使うトンネル、Remote やフォアグラウンドの `compose up` で開いたトンネルは引き継げず、理由が表示されます。

> ちょっとした配慮：`qalum ps`、`qalum logs`、`qalum daemon status` のような参照専用コマンドは、daemon が止まっていれば正直に「未起動」とだけ表示し、問い合わせのためだけに裏でプロセスを勝手に立ち上げることはしません。

## PC 起動時に指定のトンネルへ自動接続させる

オフィスの常設 PC や Raspberry Pi、検証サーバーなどで、**再起動しても（デスクトップにログインしなくても）決まったトンネルを自動で開いておきたい**ときは、次の 2 ステップだけで設定できます。

### ステップ 1：自動起動したい接続に再起動ポリシーを設定する

指定方法は Docker と同じで直感的です（ユーザー設定の接続のみ対象のため、`--global` を付けます）。

```bash
# daemon が起動するたびに必ず自動で開く
qalum config connection modify web --restart always --global

# 前回自分で disconnect（またはコンソールから切断）していなければ自動で開く
qalum config connection modify api --restart unless-stopped --global

# デフォルト（自動起動しない）に戻す
qalum config connection modify web --restart no --global
```

各接続は「前回どのサーバーで開いていたか」を自動で記憶しているため、あとからデフォルトサーバーを別環境に切り替えても、自動起動トンネルが違うサーバーへつながってしまうことはありません。

### ステップ 2：Daemon の OS 自動起動を登録する

```bash
# まずシステムに何が書き込まれるかプレビュー（システムを変更せず安全に確認）
qalum daemon autostart enable --dry-run

# 自動起動を正式に登録
qalum daemon autostart enable

# あとから状態を確認・解除したいとき
qalum daemon autostart status
qalum daemon autostart disable
```

OS ごとの動作の違い：
- **Windows**：タスクスケジューラの項目を作成します（パスワード保存不要・サインイン前から起動可能）。`enable` は「**管理者として実行**」したターミナルで実行してください。
- **Linux**：systemd のユーザーサービスを作成し、`linger` を有効化します。
- **macOS**：`sudo` で実行する LaunchDaemon のインストールコマンドが表示されるので、そのまま貼り付けて実行してください。

:::tip OS 自動起動の Daemon は自動休止しません
OS の自動起動から立ち上がった daemon には自動で `--no-idle-shutdown` が付くため、一時的にトンネルが 0 本になっても常時待機し続けます。Qalum Desktop や Qalum Remote と組み合わせる用途にもぴったりです。
:::

## つながらないときは、まず `qalum doctor` を 1 行！

「トンネルが開けない」「いまどのキーが使われているのか分からない」「ポート自動検出が反応しない」といったときは、当てずっぽうで悩む前にまず診断コマンドを実行しましょう。

```bash
qalum doctor
```

次の項目を順にチェックし、`ok` / `warn` / `fail` で分かりやすく表示してくれます。
1. 設定ディレクトリと設定ファイル（現在のディレクトリ設定を含む）に構文エラーや名前の競合がないか
2. 保存してある各サーバーへネットワーク疎通できるか
3. 各サーバーに対してデバイスキーと `QALUM_TOKEN` のどちらが使われているか
4. バックグラウンドの daemon が正常に動作しているか
5. 各保存済み接続のローカルポートでサービスが待ち受けているか、ポート自動検出でどのプロセスが見つかったか（または複数候補が出ていないか）

1 つでも `fail` があれば `qalum doctor` は非ゼロの終了コードを返すため、チーム開発の起動前チェックスクリプトに組み込む用途にも便利です！
