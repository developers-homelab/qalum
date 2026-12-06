---
sidebar_position: 2
title: トンネルを開く・確認する・閉じる
description: フォアグラウンド／バックグラウンドでのトンネル起動、保存済みの接続の作成、1 回限りのオプション上書き、qalum ps の見方、リアルタイムログの確認方法を解説します。
---

# トンネルを開く・確認する・閉じる

**このページでできるようになること**：毎日もっともよく使う 4 つのコマンド——`connect`、`ps`、`logs`、`disconnect`——を使いこなし、「先に設定を保存すべき場面」と「その場で直接開いたほうが速い場面」を見分けられるようになります。

## その場で一時的に開く vs よく使う接続として保存する

### 1 回だけ一時的に開く（事前設定は不要）

ローカルの `8080` 番ポートをチームメンバーにちょっと見せたいだけなら、次のように直接実行します。

```bash
qalum connect demo --app demo --service-port 8080
```

トンネルが開くと、この `demo` を保存するかどうかをターミナルが尋ねてきます（毎回聞かれたくないときは `--no-save`、確認なしで保存したいときは `--save` を付けられます）。

### 毎日使うサービスなら「保存済みの接続」に

よく開くサービスは、個人用のショートカットとして保存しておくと便利です。

```bash
# myapp という名前で接続を保存
qalum config connection add myapp --app myapp --service-port 3000

# 以降は名前を指定するだけで開けます
qalum connect myapp

# 保存した名前を忘れても大丈夫！名前なしで connect を実行すると、矢印キーで選べるメニューが開きます
qalum connect
```

保存済みの接続を変更・削除したいときは、次のコマンドを使います。

```bash
qalum config connection list                             # 保存済みの接続を一覧表示
qalum config connection modify myapp --service-port 8080 # 設定を恒久的に変更
qalum config connection rename myapp shop                # 名前を変更（トンネル稼働中は先に閉じる必要あり）
qalum config connection remove shop                      # このローカルの接続設定を削除
```

:::tip 「今回だけ」一時的にポートや URL を変えたいときは？
設定ファイルをわざわざ書き換える必要はありません！`connect` の後ろに変えたいオプションをそのまま付けるだけで、**今回 1 回だけに適用**され、次回は保存してある元の設定で開きます。
```bash
qalum connect myapp --service-port 8080
qalum connect myapp --app myapp-test --server staging
```
:::

## フォアグラウンド実行 vs バックグラウンド実行（`-d`）

| 開き方 | いつ閉じるか | 向いている場面 |
|---|---|---|
| **フォアグラウンド（デフォルト）**：`qalum connect myapp` | `Ctrl-C` を押すか、そのターミナルウィンドウを閉じると自動で終了 | 一時的な動作確認やちょっとしたデモなど、閉じ忘れを防ぎたいとき |
| **バックグラウンド**：`qalum connect myapp -d` | コマンドはすぐ終了し、トンネルはバックグラウンドで動き続ける（`qalum disconnect` するまで維持） | 1 日中 Webhook を受け取り続けたいなど、ターミナルのタブを占有したくないとき |

毎回 `-d` を打たずに**つねにバックグラウンドで開きたい**接続は、設定自体に書き込んでおくこともできます。

```bash
qalum config connection modify myapp --detach
```

:::note 同じ名前の接続を同時に 2 本開くことはできません
フォアグラウンドでもバックグラウンドでも、すべてのトンネルは同じバックグラウンドサービス（daemon）が一元管理しています。別のターミナルからもう一度 `myapp` を開こうとすると自動でブロックされるため、自分の公開 URL をうっかり上書きしてしまう事故を防げます。
:::

## 希望の URL 名がすでに使われているときは？

デフォルトでは、`--app demo` を指定したときにサーバー側で誰かがすでに `demo` を使っていると、Qalum は黙って別の見慣れない URL に変えるのではなく、はっきりとエラーにして教えてくれます。

後ろにランダムな文字列が付いても構わない場合（例：`demo-7f3a`）は、`--random` を付けて実行します。

```bash
qalum connect myapp --random
```

> メモ：この機能を使うには、サーバー側でもランダムフォールバック（`tunnels.randomFallback`）が許可されている必要があります。会社のサーバーでこの設定が無効になっている場合は、別の `--app` 名を試すようターミナルに明確な案内が表示されます。

## 現在開いているトンネルを確認する（`qalum ps`）

「いま何の URL が開いているのか」「ターミナルを閉じても消えないか」「さっきリクエストが届いたか」を知りたいときは、次の 1 行で確認できます。

```bash
qalum ps
```

ひと目でわかるステータス表が表示されます。

```text
NAME  SERVER   REQUESTED  PUBLIC                             LOCAL      MODE      STATUS
----  ------   ---------  ------                             -----      ----      ------
demo  work     demo       https://demo-2.tunnel.example.com  3000       detached  connected · 14 reqs
web   work     web        https://web.tunnel.example.com     5174 auto  detached  connected · 3 reqs
api   work     api        https://api.tunnel.example.com     8080       detached  reconnecting · #3 · 8s
old   staging  old        —                                  3001       detached  ✗ auth rejected · qalum login staging
```

見方のポイント：
- **`MODE`**：`detached` はターミナルを閉じても維持されるバックグラウンド状態、`attached` は起動したターミナルと連動して終了するフォアグラウンド状態です。
- **`connected · 14 reqs`**：正常に接続中で、これまでに 14 件のリクエストを転送しています。
- **`reconnecting · #3 · 8s`**：ネットワークが一時的に切れたため、バックグラウンドで自動再接続を試みています（手動での対応は不要です）。
- **`✗ ...`（リトライ回数の表示なし）**：キーの失効や名前の拒否など、自動では復旧できない状態です。後ろにそのまま対処コマンドが表示されるので、案内どおりに実行してください。

## リアルタイムログの確認とトンネルの終了

```bash
# 指定したトンネルの直近のログを表示（-f を付けるとリアルタイムに追跡）
qalum logs myapp
qalum logs myapp -f

# 特定のトンネルだけを閉じる（保存済みの接続設定は消えません）
qalum disconnect myapp

# 開いているトンネルをすべてまとめて閉じる
qalum disconnect --all
```

:::tip よく使う応用オプション
- ローカルのサービスが HTTPS で動いている場合（自己署名証明書を使う ASP.NET や Vite HTTPS など）：`--service-protocol https` を付けます（デフォルトではローカルの自己署名証明書を検証しません。正規の社内 HTTPS サイトへ転送する場合は `--service-tls-verify` を併用してください）。
- サービスを起動する前に先に URL を確保しておきたい場合（ディレクトリ設定の接続や、直接指定で開く接続）：`--no-check` を付けます。サービスが立ち上がるまでは外部に分かりやすい `503` 応答を返し、起動した瞬間にそのままつながるようになります。
:::
