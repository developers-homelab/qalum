---
sidebar_position: 3
title: 5 分で最初のトンネルを開く
description: 3 つの簡単なステップで PC の承認、最初の公開トンネルの起動、外部からのアクセス確認までを完了させます。
---

# 5 分で最初のトンネルを開く

**このページでできるようになること**：難しい設定を先に覚える必要はありません。3 つのステップを順にこなすだけで、PC 上で動いている Web サイトや API を公開 URL として外部から開けるようになります。

## 始める前に用意しておく 3 つのもの

1. **`qalum` のインストールが完了していること**（まだの場合は [Qalum のインストール](./install) を先にご覧ください）
2. **チームや会社のサーバー URL とアカウント**（以下では例として `https://control.example.com` を使います。ご自身の環境の URL に置き換えてください）
3. **PC 上で動いているローカルサービス**（以下では `localhost:3000` を想定します。手元になければ、別のターミナルで `python3 -m http.server 3000` を起動すればテスト用のページとして使えます）

---

## ステップ 1：ログインしてこの PC を承認する

ターミナルで次のコマンドを実行します（`--name work` はこのサーバーに付ける覚えやすいニックネームです。`company` などお好みの名前に変えて構いません）。

```bash
qalum login https://control.example.com --name work
```

実行すると、ターミナルに URL と `SHA256:...` のフィンガープリントが表示され、ブラウザーが自動で開きます。

```text
To authorise this machine, open:

    https://control.example.com/console/devices/approve?handle=...

It should show the key fingerprint SHA256:9fA2...
```

開いたブラウザーのページで次の操作を行います。
1. ご自身のアカウントでコンソールにサインインします。
2. 画面に表示されたフィンガープリントを見て、ターミナルに出ているものと完全に一致しているか確認します。
3. 「**承認**」ボタンを押します。

ターミナルに戻ると、登録完了のメッセージが表示されます。

```text
Registered laptop with work as device key 3f9c…
This machine acts as morgan (Morgan Chen): every tunnel it opens is recorded under that account.
```

お疲れさまでした！**ログインはこの 1 回だけで完了です**。これから先トンネルを開くたびにパスワードを入力する必要はなく、この PC にパスワードが保存されることもありません（このマシン専用のデバイスキーを使って安全に認証します）。

---

## ステップ 2：最初のトンネルを開く

それでは、PC の `3000` 番ポートを `myapp` という名前の公開 URL で開いてみましょう。

```bash
qalum connect myapp --app myapp --service-port 3000
```

成功すると、画面に次のように表示されます。

```text
  server    work (https://control.example.com)
  app       myapp
  public    https://myapp.tunnel.example.com
  forward   → http://127.0.0.1:3000

  ⚠  the upstream is now publicly reachable; anyone with the URL can reach it

  connected · attached · Ctrl-C closes the tunnel
```

- **`public` の行に表示されているのが公開 URL です！**
- ターミナルから「`myapp` を接続のショートカットとして保存しますか？」と尋ねられたら、ぜひ **`y`** と答えて保存しておきましょう。次回からは `qalum connect myapp` だけで開けるようになり、`--app` や `--service-port` を毎回入力する必要がなくなります。
- いま開いたトンネルはこのターミナルウィンドウと連動しているため、**`Ctrl-C`** を押すと閉じます。ターミナルを占有せずバックグラウンドで動かし続けたい場合は、次回から **`-d`** を付けて実行してください（`qalum connect myapp -d`）。

---

## ステップ 3：ブラウザーでつながるか確かめる！

上の `public` に表示された URL（例：`https://myapp.tunnel.example.com`）をブラウザーに貼り付けるか、スマートフォンへ送って開いてみてください。手元のローカルページがそのまま表示されれば大成功です！

:::warning 使う前に必ず覚えておきたいこと
**公開 URL を知っている人なら誰でも、あなたのローカルサービスへ直接アクセスできます。**
Qalum はサービスの前に自動でパスワード保護を掛けるわけではありません。確認が終わったら忘れずに `Ctrl-C`（または `qalum disconnect myapp`）でトンネルを閉じてください。機密情報を扱うサービスの場合は、アプリ側にもログイン認証を設けておきましょう。
:::

---

## うまくいかないときは？よくある 3 つのつまずき

- **「名前が使用中」などで `myapp` が使えない**：すでに他の同僚が `myapp` を使っている可能性があります。別の名前（例：`--app morgan-app`）に変えてもう一度試してみてください。
- **公開 URL を開くと `503` が表示される**：トンネル自体はつながっていますが、PC 側の `localhost:3000` のサービスが起動していない（または停止している）状態です。ローカルサービスを起動してからページを再読み込みすれば、トンネルを開き直さなくてもすぐにつながります。
- **サーバーにまったく接続できない**：`qalum doctor` を実行してみてください。健康診断のようにネットワーク、キー、ローカルポートを順にチェックし、どこに原因があるかをわかりやすく教えてくれます。

:::tip 次にやってみたいことは？
- 画面を見ながらクリック操作で使いたい方 → **[デスクトップ版操作ガイド](../desktop/getting-started)**
- ターミナルでの便利な使い方（バックグラウンド実行、Webhook デバッグ、チームでの設定共有）を知りたい方 → **[トンネルの起動・確認・停止](../cli/tunnels)**
:::
