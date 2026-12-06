---
sidebar_position: 2
title: Qalum のインストール
description: Windows、macOS、Linux で公式ワンラインインストールコマンドを使い、Qalum CLI・デスクトップ版・Compose のインストール、アップデート、アンインストールを行う手順を解説します。
---

# Qalum のインストール

**このページでできるようになること**：お使いの PC に Qalum の本体コマンド（`qalum`）をインストールし、あわせて使いたいデスクトップ版（`desktop`）やスタック管理ツール（`compose`）もまとめて導入します。

公式ワンラインインストールを使うのが一番手軽で安心です。GitHub へのログイン不要で、OS と CPU アーキテクチャ（Intel または Apple Silicon / ARM64）を自動判別し、GitHub Releases から対応ファイルをダウンロードして `SHA256SUMS` を照合したうえで、Tab 補完やバックグラウンドサービスの自動起動設定まで整えてくれます。

:::info 始める前に確認
- インストール中に対話メニューでプラグイン（`desktop`、`compose`）を選びたい場合は、そのまま対話コマンドを実行してください。
- ターミナルのコマンドだけ必要な場合は、macOS・Linux では `--no-plugins`、Windows では `$env:QALUM_NO_PLUGINS='1'` を指定します。
:::

## Windows でのインストール手順

普段使っている **PowerShell**（Windows PowerShell 5.1 でも PowerShell 7 でも構いません）を開き、次の 1 行をそのまま実行します（手動ダウンロードや `Set-ExecutionPolicy` の変更は不要です）：

```powershell
irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

実行すると対話メニューが表示され、導入するプラグイン（デスクトップ版・Compose）を選択できます。**非対話の 1 行自動化インストール**を行う場合は、環境変数で指定できます：

```powershell
# CLI・デスクトップ版・Compose をまとめてインストール
$env:QALUM_PLUGINS='desktop,compose'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex

# CLI のみインストール（プラグインなし）
$env:QALUM_NO_PLUGINS='1'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

インストーラーは管理者権限なしで個人のフォルダー（既定 `%LOCALAPPDATA%\Programs\qalum`）へ配置し、`PATH` への追加および Windows の「**設定 → アプリ**」への Qalum Desktop 登録まで自動で行います。最後の「OS 起動時にバックグラウンドサービスを自動起動する設定」だけは管理者権限が必要です。権限不足の案内が出た場合は、画面に表示された 1 行のコマンドを「管理者として実行」した PowerShell に貼り付けて一度だけ実行してください（普段の利用には支障ありません）。

## macOS・Linux でのインストール手順

ターミナルを開き、次の 1 行をそのまま実行します：

```bash
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --plugins desktop,compose
```

CLI のみ（プラグインなし）でインストールする場合：

```bash
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --no-plugins
```

スクリプトの既定のインストール先は `/usr/local/bin/qalum` です（書き込み権限が必要な場合は `sudo` のパスワードを求められます。`sudo` が使えない環境では `~/.local/bin/qalum` へインストールし、`PATH` への追加方法を案内します）。
- **macOS**：デスクトップ版は `/Applications/Qalum Desktop.app` に自動でインストールされるため、普段のアプリと同じように Launchpad や Spotlight から起動できます。
- **Linux**：デスクトップ版はアプリケーションメニューに自動でアイコンが作成されます（デスクトップ版のインストールは `root` ではなく、普段ログインしているアカウントで実行してください）。

:::caution macOS で手動ダウンロードした際に「開発元を検証できないため開けません」と出た場合
現在の実行ファイルは Apple の公証（Notarization）を受けていません。ブラウザーから手動でダウンロードした場合は、ターミナルで隔離属性を取り除くと開けるようになります。
```bash
xattr -d com.apple.quarantine qalum
xattr -dr com.apple.quarantine "Qalum Desktop.app"
```
:::

## インストールできたか確認する

ターミナルで次の 2 行を実行します：

```bash
qalum version
qalum --help
```

バージョン番号（例：`qalum v0.8.0`）が表示され、コマンド一覧に `compose*` と `desktop*`（アスタリスクは読み込み済みのプラグインを意味します）が出ていれば、インストールはバッチリ完了です！

## アップデートとアンインストール

アップデートもアンインストールも**同じ公式インストールスクリプト**で行えます。設定が消えてしまう心配もありません——**アンインストールしても、アカウント設定やキーを保存しているフォルダー（`~/.qalum`）は絶対に削除されません**。

### 最新バージョンまたは指定バージョンへアップデート

同じインストールコマンドをもう一度実行するだけで上書き更新できます。特定のバージョン（例：`v0.8.0` や先行版 `v0.8.0-rc.1`）に固定する場合：

```powershell title="Windows PowerShell"
$env:QALUM_VERSION='v0.8.0'; $env:QALUM_PLUGINS='desktop,compose'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

```bash title="macOS / Linux"
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --plugins desktop,compose --version v0.8.0
```

:::tip アップデート後はバックグラウンドサービスの再起動をお忘れなく
アップデートで更新されるのはディスク上のファイルだけで、バックグラウンドで動いているデーモンは旧バージョンのままです。都合のよいタイミングで次のコマンドを一度実行してください。
```bash
qalum daemon restart
```
（再起動すると現在開いているトンネルはいったん閉じます。必要に応じて開き直してください。）
:::

### アンインストール

```bash title="macOS / Linux"
# デスクトップ版だけを削除（CLI と設定は残す）
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --uninstall desktop

# すべて削除（すべてのプラグイン、自動起動項目、バックグラウンドサービスの停止、CLI を含む）
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --uninstall --all --force
```

```powershell title="Windows PowerShell"
# デスクトップ版は Windows の「設定 → アプリ」から削除するか、ローカルに保存されたスクリプトを実行します：
& "$env:LOCALAPPDATA\Programs\qalum\qalum-installer.ps1" -Uninstall desktop

# すべて削除（すべてのプラグイン、自動起動項目、バックグラウンドサービスの停止、CLI を含む）
& "$env:LOCALAPPDATA\Programs\qalum\qalum-installer.ps1" -Uninstall -All -Force
```

> `SHA256SUMS` を手動で照合したい場合や、ソースコードから自分でビルドしたい場合は、[詳細リファレンス：ソースコードからのビルド](../developers/source-and-design) をご覧ください。

:::tip 次のステップ
インストールが終わったら、さっそく 5 分で最初のトンネルを開通させてみましょう → **[5 分で最初のトンネルを開く](./first-tunnel)**。
:::
