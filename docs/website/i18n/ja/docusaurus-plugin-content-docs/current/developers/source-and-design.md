---
sidebar_position: 5
title: ソースビルド・用語集・四時の配色システム
description: コントリビューターとデザイナー向けの総合リファレンス：全コンポーネントのソースビルド手順、公式 3 言語用語集（GLOSSARY）、タイワンセンザンコウ「四時の光影」カラーシステムのインタラクティブプレビュー。
---

import FourTimePalettePreview from '@site/src/components/FourTimePalettePreview';

# ソースビルド・用語集・四時の配色システム

このページでは、コントリビューター、パッケージング担当チーム、ビジュアルデザイナー向けに 3 つの主要リファレンス資料をまとめています。

---

## 1. ソースからのビルドと手動検証

### 開発環境要件
- **Go 1.27+**（Pure Go・CGO 不使用。組み込み SQLite は `modernc.org/sqlite` を利用）
- **Node 22+**（Web コンソールのフロントエンドをビルドする場合のみ必要）
- **.NET 10+ SDK**（Qalum Desktop をビルド・テストする場合のみ必要）

### 各コンポーネントのビルド

```bash
# 1. CLI と compose プラグイン（bin/cli-plugins/ に置くと bin/qalum から自動検出されます）
go build -o bin/qalum ./cmd/qalum
go build -o bin/cli-plugins/qalum-compose ./cmd/qalum-compose

# 2. Web コンソールを組み込んだ qalum-server をビルド
cd web/console && npm ci && npm run build
cd ../.. && go build -ldflags "-X main.version=v0.9.0" -o bin/qalum-server ./cmd/qalum-server

# 3. ソースから Docker イメージをビルド（Node フロントエンドステージおよび CN-072 受入テストを含む）
docker build -f deployments/docker/Dockerfile --build-arg VERSION=0.9.0 -t qalum-server:0.9.0 .
```

```powershell title="Qalum Desktop のビルドとパッケージング（Windows / クロスプラットフォーム 6 種 RID）"
dotnet test desktop/Qalum.Desktop.slnx
./desktop/scripts/publish-plugin.ps1          # bin/cli-plugins/qalum-desktop.exe へ出力
./desktop/scripts/build.ps1                   # 6 プラットフォーム完全パッケージングと SHA256SUMS 生成
```

### GitHub Releases ファイルのハッシュ手動検証

```bash
# Linux
sha256sum -c --ignore-missing SHA256SUMS
# macOS
shasum -a 256 qalum-0.9.0-darwin-arm64
# Windows PowerShell
Get-FileHash qalum-0.9.0-windows-x64.exe -Algorithm SHA256
```

---

## 2. 公式 3 言語用語集（GLOSSARY）

CLI、Web コンソール、Qalum Desktop、Daemon API、およびドキュメントの 3 言語表現を完全に統一するため（また `internal/conformance/glossary_test.go` の自動チェックを通過するため）、翻訳や執筆の際は以下の用語表に従ってください。

| 概念 | 繁体字中国語 (`zh-TW`) | English (`en`) | 日本語 (`ja`) | 補足 |
|---|---|---|---|---|
| `.qalum/config` | **目錄層設定**（目錄層） | **local config** | **ディレクトリ設定** | `--local`、`dir` |
| `~/.qalum/config` | **使用者層設定**（使用者層） | **user config** | **ユーザー設定** | `--global` |
| `.qalum/` があるディレクトリ | **目錄層的根目錄**（根目錄） | **the local config's root** | **ディレクトリ設定のルート** | `LocalRoot` |
| 1 組の compose 接続 | **連線組** | **stack** | **スタック** | `stacks.json`、`/stacks` |
| `qalum-compose.yaml` | **compose 檔** | **stack file** | **compose ファイル** | — |
| `qalum-compose` | **compose plugin** | **compose plugin** | **compose プラグイン** | `qalum compose` |
| リバース転送トンネル | **通道** | **tunnel** | **トンネル** | — |
| 保存済みの転送ショートカット | **連線** | **connection** | **接続** | — |
| Web 管理画面 | **主控台** | **console** | **コンソール** | `/console/` |
| デバイスキー／API キー | **金鑰**（助数詞：把） | **key** / **credential** | **キー** / **資格情報** | TLS 証明書と明確に区別 |
| TLS X.509 | **憑證** | **certificate** | **証明書** | TLS certificate のみを指す |
| パラメーター設定 | **設定** | **config** | **設定** | — |
| 独立したプラグイン実行ファイル | **plugin** | **plugin** | **プラグイン** | Daemon API 経由で連携 |
| DNS ドメイン | **網域** | **domain** | **ドメイン** | — |
| ハッシュチェーン監査 | **稽核** | **audit** | **監査** | — |
| pprof ポート | **除錯監聽埠** | **debug listener** | **デバッグ用の待ち受け** | `server.debugListen` |

---

## 3. タイワンセンザンコウ「四時の光影」カラーシステム

**Web コンソール**、**Qalum Desktop**、そして本 **Docusaurus 操作マニュアル** を貫くビジュアルシステムは、夜行性であるタイワンセンザンコウの生活リズムから着想を得ています。太陽高度角に応じて 4 種類の **WCAG 2.2 AA** セマンティック配色を自動切り替えします（完全オフライン計算で、位置情報の取得やネットワーク通信は一切行いません）。

下のカードをクリックすると、このマニュアルの四時の配色をリアルタイムに切り替えてプレビューできます。

<FourTimePalettePreview />

| セマンティックトークン | `dawn` 夜明け・帰巣 | `day` 昼・巣穴で休息 | `dusk` 夕暮れ・目覚め | `night` 夜・夜間の活動 | 用途 |
|---|---|---|---|---|---|
| `--c-ground` | `#eef3f8` | `#e9f4fc` | `#232033` | `#13233b` | ページ背景色 |
| `--c-surface` | `#ffffff` | `#ffffff` | `#2e2a42` | `#1a2e4c` | カード・テーブルのサーフェス |
| `--c-nav` | `#e3edf6` | `#dfeffa` | `#1c192a` | `#101d32` | ナビゲーションバー・サイドバー |
| `--c-selected` | `#d3e4f2` | `#cde5f7` | `#443d5e` | `#28446c` | 選択項目のハイライト |
| `--c-line` | `#ccd9e6` | `#c7dff0` | `#4b4466` | `#2f496e` | 境界線・区切り線 |
| `--c-text` | `#1e364a` | `#173448` | `#f0eaf6` | `#e6eff8` | 本文テキスト |
| `--c-text-muted` | `#4c6478` | `#456275` | `#bfb6cf` | `#aac0d9` | 補足・補助テキスト |
| `--c-text-loud` | `#122638` | `#0e2536` | `#ffffff` | `#f7fbff` | 見出し・強調テキスト |
| `--c-accent` | `#245d82` | `#166284` | `#f2be96` | `#8eb7d6` | リンク・主要ボタン |
| `--c-brass` | `#7a5b38` | `#755734` | `#e8bf90` | `#dfc193` | 巣穴の暖土色・警告 |
| `--c-ok` | `#226e4e` | `#1f6d4d` | `#8ed9b3` | `#8ed7b0` | 成功・正常ステータス |
| `--c-danger` | `#ac3432` | `#ac3432` | `#ff9f94` | `#ff9e92` | エラー・危険な操作 |

**オフライン太陽高度角の判定ロジック**：IANA タイムゾーンに対応する代表座標から現地の太陽高度角を算出します。`-6°` 未満を `night`、`+6°` 以上を `day`、`-6°` 以上 `+6°` 未満は正午前を `dawn`・正午後を `dusk` と判定します。対応座標がない場合は現地時刻の区分（`05–08` 夜明け、`08–17` 昼、`17–21` 夕暮れ、`21–05` 夜）にフォールバックします。
