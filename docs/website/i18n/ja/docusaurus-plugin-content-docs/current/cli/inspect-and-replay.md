---
sidebar_position: 4
title: Webhook のデバッグ：リクエストの確認とリプレイ
description: 外部サービス側で何度もテストを再送信する必要はありません。qalum inspect と qalum replay でリクエストの中身を確認・編集してローカルでリプレイしたり、ブラウザ画面から HAR をエクスポートしたりする方法を解説します。
---

# Webhook のデバッグ：リクエストの確認とリプレイ

**このページでできるようになること**：決済サービス、LINE Bot、GitHub Webhook などの連携を開発するときに、外部から届くリクエストをすべて記録して中身を確認し、バグ修正後は**ローカルで一瞬でリプレイして検証する**ワークフローを身につけます。外部サービスの管理画面へ何度も戻ってイベントを再発火させる必要はありません。

:::info プライバシーとパフォーマンスへの配慮
- リクエストの記録機能は**デフォルトでオフ**になっており、普段どおりトンネルを使うだけでは余計なメモリを消費しません。
- 有効にしたあとも、記録データはすべて**お使いのマシン上のバックグラウンドメモリにのみ保持**され、ディスクへ書き出されたりサーバーへ送信されたりすることは一切ありません。バックグラウンドサービスを終了すると記録はクリアされます。
:::

## ステップ 1：リクエスト記録を有効にする

1 回限りのデバッグなのか、その Webhook 用接続では毎回記録したいのかに合わせて選べます。

```bash
# 今回のトンネル起動中だけ記録を有効にする
qalum connect shop --inspect

# shop の接続では今後毎回自動で記録するようにする
qalum config connection modify shop --inspect

# すでに開いているトンネルに対して途中から記録をオン／オフする
qalum inspect shop --enable
qalum inspect shop --disable
```

デフォルトではトンネルごとに直近 **100 件**（合計上限 **32 MB**）、各リクエスト／レスポンス本文は先頭 **1 MB** まで保持されます（増やしたい場合は接続設定で `--inspect-max-entries` や `--inspect-max-mb` を指定できます）。

## ステップ 2：届いたリクエストを確認する（一覧と詳細）

たとえば Stripe から Webhook が届き、あなたのアプリが `500` を返したとします。

```bash
# このトンネルで受信したリクエストを一覧表示（新しいものが上）
qalum inspect shop
```

```text
shop   https://shop.tunnel.example.com → 127.0.0.1:3000   recorded 4 · 2.3K/32.0M · recording

# TIME     METHOD PATH                STATUS DURATION SIZE
- ----     ------ ----                ------ -------- ----
4 14:05:02 POST   ↻1 /webhooks/stripe 200    38ms     18B
3 14:04:40 POST   /webhooks/stripe    200    41ms     18B
2 14:03:30 GET    /health             200    3ms      2B
1 14:03:21 POST   /webhooks/stripe    500    312ms    67B
```

通信量が多いときは、直感的な条件で絞り込んだりリアルタイムに監視したりできます。

```bash
qalum inspect shop --status 5xx                # 失敗したリクエストだけを表示
qalum inspect shop --path /webhooks -n 20      # /webhooks を含む最新 20 件だけを表示
qalum inspect shop -f                          # 新しく届くリクエストをリアルタイム表示
```

`#1` が `500` を返していることが分かったら、すぐに詳細を開いて中身を確認しましょう（JSON は自動整形され、gzip は自動展開され、WebSocket のやり取りまで確認できます）。

```bash
qalum inspect shop 1
```

リクエスト本文をファイルに保存したり、チームメンバーへ再現用として渡せる `curl` コマンドを生成したりすることもできます。

```bash
qalum inspect shop 1 --body req > payload.json
qalum inspect shop 1 --curl
```

## ステップ 3：コードを直したら、`#1` をそのままリプレイ！

ローカルのコードを修正したら、外部サービスの画面へ戻ってテスト注文をやり直す必要はありません。`#1` をそのままローカルサービスへ再送信できます。

```bash
qalum replay shop 1
```

うっかり二重課金や意図しない書き込みをしてしまわないよう、`POST` / `PUT` / `DELETE` など読み取り専用ではないリクエストは実行前に `[y/N]` で確認が入ります（`GET` / `HEAD` / `OPTIONS` はそのまま送信されます）。リプレイが終わると、ターミナルに**「元のリクエスト `#1`」と「リプレイ結果 `#4`」が並べて表示**されるので、直ったかどうかがひと目で分かります。

```text
         original #1                              replay #4
STATUS   500                                      200
DURATION 312ms                                    38ms
response TypeError: Cannot r…(reading 'customer') {"received": true}
```

### ヘッダーや JSON 本文を少し書き換えてリプレイしたいときは？

```bash
# 編集した payload.json を本文に使い、テスト用ヘッダーを付けてリプレイ
qalum replay shop 1 \
  -H "X-Test-Retry: true" \
  --remove-header Cookie \
  --body-file payload.json
```

## もっと見やすく確認する：ローカルの Web インスペクターを開く

リクエストの JSON が長いときや、画面上でじっくり見比べたいとき、あるいは **HAR ファイル**を書き出して Postman や Chrome DevTools に取り込みたいときは、内蔵のローカル Web 画面を開きましょう。

```bash
qalum inspect --web
```

ブラウザが自動で開き、このマシンだけ（`127.0.0.1:4653`）からアクセスできるインスペクターが表示されます。
- すべてのトンネルを切り替えながら検索・フィルタリングでき、画面上でリクエストを編集してリプレイ（送信前に変更点が表示されます）したり、JSON や HAR をワンクリックでエクスポートしたりできます。
- 記録に含まれる `Authorization` ヘッダーや `Cookie` を守るため、Web 画面を開くたびにターミナルが発行する**ワンタイムログインリンク**（有効期限 60 秒・1 回使うと無効化）が必要で、8 時間操作がなければ自動でログアウトされます。
- 画面共有中にうっかりログインリンクを見られてしまった場合は、次の 1 行を実行すればすべてのブラウザセッションを強制ログアウトできます。
  ```bash
  qalum inspect --web --revoke
  ```

> デフォルトのポート `4653` がほかのアプリで使われている場合は、`--port 5000` のように別ポートを指定できます。
