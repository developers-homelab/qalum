---
sidebar_position: 2
title: Qalum のインストール
description: Windows、macOS、Linux で公式インストールスクリプトを使い、Qalum CLI・デスクトップ版・Compose のインストール、アップデート、アンインストールを行う手順を解説します。
---

# Qalum のインストール

**このページでできるようになること**：お使いの PC に Qalum の本体コマンド（`qalum`）をインストールし、あわせて使いたいデスクトップ版（`desktop`）やスタック管理ツール（`compose`）もまとめて導入します。

公式インストールスクリプトを使うのが一番手軽で安心です。OS と CPU アーキテクチャ（Intel または Apple Silicon / ARM64）を自動で判別し、GitHub から対応ファイルをダウンロードして整合性を検証したうえで、ターミナルの Tab 補完やバックグラウンドサービスの自動起動設定までまとめて整えてくれます。

:::info 始める前に確認
- デスクトップ版と複数サービス用ツールを両方入れたい場合は、下のコマンドの `desktop,compose` をそのままお使いください。
- ターミナルのコマンドだけ必要な場合は、`--plugins desktop,compose` を `--no-plugins`（Windows では `-NoPlugins`）に変更します。
:::

## Windows でのインストール手順

1. [Qalum GitHub リポジトリ](https://github.com/developers-homelab/qalum/blob/main/scripts/qalum-installer.ps1) から `qalum-installer.ps1` をダウンロードします。
2. 普段使っている **PowerShell**（Windows PowerShell 5.1 でも PowerShell 7 でも構いません）を開き、ダウンロード先のフォルダーへ移動して以下を貼り付けて実行します。

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force
.\qalum-installer.ps1 -Plugins desktop,compose
```

:::note なぜ 1 行目の `Set-ExecutionPolicy` が必要なの？
Windows では既定で、商用デジタル署名のないダウンロード済みスクリプトがブロックされ、「デジタル署名されていないため実行できません」といった赤字のエラーが出ます。`-Scope Process` を付けると**現在開いているこの PowerShell ウィンドウだけ一時的に許可**され、ウィンドウを閉じれば自動で元に戻ります。PC のシステムセキュリティ設定は変更されず、インストール完了後すぐにこのウィンドウで `qalum` コマンドを使えるようになります。
:::

インストーラーは管理者権限なしで個人のフォルダーへファイルを保存し、`PATH` にも追加できます。最後の「OS 起動時にバックグラウンドサービスを自動起動する設定」だけは管理者権限が必要です。もし権限不足のメッセージが出た場合は、画面に表示された 1 行のコマンドを、別の「管理者として実行」した PowerShell に貼り付けて一度だけ実行してください（普段の利用には支障ありません）。

## macOS・Linux でのインストール手順

ターミナルを開き、次の 1 行をそのまま実行します。

```bash
curl -fsSL https://raw.githubusercontent.com/developers-homelab/qalum/main/scripts/qalum-installer.sh \
  | sh -s -- --plugins desktop,compose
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

ターミナルで次の 2 行を実行します。

```bash
qalum version
qalum --help
```

バージョン番号（例：`qalum v0.8.0`）が表示され、コマンド一覧に `compose*` と `desktop*`（アスタリスクは読み込み済みのプラグインを意味します）が出ていれば、インストールはバッチリ完了です！

## アップデートとアンインストール

アップデートもアンインストールも**同じインストールスクリプト**で行えます。設定が消えてしまう心配もありません——**アンインストールしても、アカウント設定やキーを保存しているフォルダー（`~/.qalum`）は絶対に削除されません**。

### 最新バージョンへアップデート

同じインストールコマンドをもう一度実行するだけで上書き更新できます。特定のバージョンに固定したい場合は `--version 0.8.0`（Windows は `-Version 0.8.0`）を付けてください。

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
sh qalum-installer.sh --uninstall desktop

# すべて削除（すべてのプラグイン、自動起動項目、バックグラウンドサービスの停止、CLI を含む）
sh qalum-installer.sh --uninstall --all --force
```

```powershell title="Windows PowerShell"
.\qalum-installer.ps1 -Uninstall desktop
.\qalum-installer.ps1 -Uninstall -All -Force
```

> `SHA256SUMS` を手動で照合したい場合や、ソースコードから自分でビルドしたい場合は、[詳細リファレンス：ソースコードからのビルド](../developers/source-and-design) をご覧ください。

:::tip 次のステップ
インストールが終わったら、さっそく 5 分で最初のトンネルを開通させてみましょう → **[5 分で最初のトンネルを開く](./first-tunnel)**。
:::
