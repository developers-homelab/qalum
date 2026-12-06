---
sidebar_position: 7
title: CI/CD や自動化スクリプトで使う
description: GitHub Actions や GitLab CI、定期実行スクリプトで API キー（QALUM_HOST + QALUM_TOKEN）と JSON 出力を使い、安全にトンネルを自動構築する方法を解説します。
---

# CI/CD や自動化スクリプトで Qalum を使う

**このページでできるようになること**：GitHub Actions、GitLab CI、自動 E2E テスト用コンテナのような無人の実行環境で、ブラウザを開かずに認証を済ませ、公開 URL を取得し、途中で止まらない堅牢なスクリプトを書く方法を身につけます。

## ステップ 1：Web コンソールで API キーを作成する

CI の実行環境にはブラウザで「承認」を押せる人がいないため、代わりに **API キー**を使います。
1. サーバーの Web コンソールにサインインし、**「自分の資格情報」** へ移動します（または管理者が専用のボット用アカウントで作成します）。
2. 新しい API キーを作成し、用途が分かるラベルを付けます（例：`github-actions-e2e`）。
3. **作成直後にコピーして CI の Secrets に保存してください**——セキュリティのため、このキー文字列が表示されるのは作成時の 1 回だけです。

## ステップ 2：`QALUM_HOST` と `QALUM_TOKEN` をセットで設定する

スクリプトや CI の環境変数では、**この 2 つを必ずセットで指定**します。

```bash
export QALUM_HOST="https://control.example.com"
export QALUM_TOKEN="pthk_xxxxxxxxxxxxxxxx"
```

:::info なぜ `QALUM_HOST` も毎回指定する必要があるのですか？
うっかりミスを防ぐための安全設計です。たとえばローカルにテスト環境と本番環境の両方が保存されている状態で、テスト用トークンを環境変数に入れたつもりが誤って本番サーバーへ送ってしまう事故を防ぎます。`QALUM_HOST` を明示しておけば、Qalum はそのサーバーにしかトークンを送信しません。また、この方法なら**事前に `qalum config server add` を実行しておく必要もありません**！
:::

## ステップ 3：トンネルを開き、`--json` で公開 URL を取り出す

自動化スクリプトでは、`--no-interactive`（非 TTY 環境ではもともと対話プロンプトが無効になりますが、明記しておくと意図が明確です）と `--json` を組み合わせるのがおすすめです。

```bash title="CI スクリプト例：バックグラウンドで検証用トンネルを開いて公開 URL を取得"
#!/usr/bin/env bash
set -euo pipefail

# 1. 事前診断でネットワークとキーの疎通を確認
qalum doctor --no-interactive

# 2. 一時的なバックグラウンドトンネルを開き（設定ファイルには保存しない）、--json で結果を取得
OUT=$(qalum connect ci-preview \
  --app "pr-${PR_NUMBER:-demo}" \
  --service-port 3000 \
  --no-save \
  --random \
  -d \
  --json)

# 3. NDJSON イベントから実際に割り当てられた公開 URL を jq で抽出
PUBLIC_URL=$(echo "$OUT" | jq -r 'select(.event == "tunnel_established") | .public')
echo "Preview URL: $PUBLIC_URL"

# 4. Webhook や外部からのテストを実行...
curl -fsS "$PUBLIC_URL/health"

# 5. テスト完了後に後片付け
qalum disconnect ci-preview
```

## `--json` のイベントとリトライ判断の見方

`qalum connect --json` は 1 行につき 1 つの JSON オブジェクト（NDJSON）を出力します。

```json
{"event":"state","name":"ci-preview","state":"connecting","retryable":false,"ts":"2026-11-22T10:00:00Z"}
{"event":"tunnel_established","name":"ci-preview","requested":"pr-42","allocated":"pr-42","public":"https://pr-42.tunnel.example.com","local":3000,"state":"connected","retryable":false,"ts":"2026-11-22T10:00:01Z"}
```

リトライ処理を書くとき、エラーメッセージを文字列検索して原因を推測する必要はありません。次の 2 つだけ見れば判断できます。
- **`retryable`**：一時的にサーバーへ接続できないときだけ `true` になります。認証エラーや名前の競合などは `false` です（リトライしても解決しません）。
- **終了コード（Exit Code）**：`4` は一時的なネットワーク障害のためリトライ可能、`2` は引数や設定の誤り、`3` はキー無効、`5` は公開名の拒否、`6` はローカルのテスト対象サービスが未起動であることを表します（一覧は [CLI リファレンス](./reference) を参照してください）。

## スクリプトが途中で止まらないためのコツ

- **破壊的な操作には必ず `--force` を付ける**：非対話環境では、接続やサーバーの削除、管理者による失効操作などに `--force` が付いていないと、確認待ちで止まる代わりに終了コード `2` で即座に失敗します。
- **Webhook の自動リプレイには `--yes` を付ける**：`qalum replay shop 1 --yes` としておくと、`POST` リクエスト時の確認プロンプトで失敗しません。
- **ヘッダー行なしのテーブル出力**：`awk` や `cut` で表形式の出力を加工したいときは、`qalum ps`、`config server list`、`config connection list` に `--no-header` を付けられます（ただし、より安定する `--json` と `jq` の組み合わせがおすすめです）。
- **並列ジョブの分離**：同じ CI ランナー上で複数のジョブを同時に走らせる場合は、ジョブごとに別の一時ディレクトリを `QALUM_CONFIG_HOME` に指定してください。設定もバックグラウンド daemon も完全に分離されるため、互いに干渉しません。
