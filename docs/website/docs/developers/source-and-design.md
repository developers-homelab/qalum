---
sidebar_position: 5
title: 原始碼建置、名詞表與四時配色系統
description: 給貢獻者與設計師的綜合參考：從原始碼建置全部元件、官方三語名詞表（GLOSSARY），以及台灣穿山甲四時光影色彩系統互動預覽。
---

import FourTimePalettePreview from '@site/src/components/FourTimePalettePreview';

# 原始碼建置、名詞表與四時配色系統

本頁集中收錄給專案貢獻者、內部封裝團隊與視覺設計師查閱的三份核心參考資料。

---

## 1. 從原始碼建置與手動驗證

### 開發環境需求
- **Go 1.27+**（純 Go、無 CGO；內嵌 SQLite 由 `modernc.org/sqlite` 提供）
- **Node 22+**（僅在建置 Web 主控台前端時需要）
- **.NET 10+ SDK**（僅在建置與測試 Qalum Desktop 時需要）

### 建置各元件

```bash
# 1. CLI 與 compose plugin（置於 bin/cli-plugins/ 即可由 bin/qalum 自動探索）
go build -o bin/qalum ./cmd/qalum
go build -o bin/cli-plugins/qalum-compose ./cmd/qalum-compose

# 2. 建置內嵌 Web 主控台的 qalum-server
cd web/console && npm ci && npm run build
cd ../.. && go build -ldflags "-X main.version=v0.8.0" -o bin/qalum-server ./cmd/qalum-server

# 3. 從原始碼建置 Docker 映像（內含 Node 前端階段與 CN-072 驗收測試）
docker build -f deployments/docker/Dockerfile --build-arg VERSION=0.8.0 -t qalum-server:0.8.0 .
```

```powershell title="建置與封裝 Qalum Desktop（Windows / 跨平台六種 RID）"
dotnet test desktop/Qalum.Desktop.slnx
./desktop/scripts/publish-plugin.ps1          # 輸出至 bin/cli-plugins/qalum-desktop.exe
./desktop/scripts/build.ps1                   # 完整六平台封裝與 SHA256SUMS
```

### 手動驗證 GitHub Releases 檔案雜湊

```bash
# Linux
sha256sum -c --ignore-missing SHA256SUMS
# macOS
shasum -a 256 qalum-0.8.0-darwin-arm64
# Windows PowerShell
Get-FileHash qalum-0.8.0-windows-x64.exe -Algorithm SHA256
```

---

## 2. 官方三語名詞對照表（GLOSSARY）

為確保 CLI、Web 主控台、Qalum Desktop、Daemon API 與文件三語完全一致（並通過 `internal/conformance/glossary_test.go` 自動化檢驗），翻譯與撰稿請統一使用下表術語：

| 概念 | 正體中文 (`zh-TW`) | English (`en`) | 日本語 (`ja`) | 說明 |
|---|---|---|---|---|
| `.qalum/config` | **目錄層設定**（目錄層） | **local config** | **ディレクトリ設定** | `--local`、`dir` |
| `~/.qalum/config` | **使用者層設定**（使用者層） | **user config** | **ユーザー設定** | `--global` |
| `.qalum/` 所在目錄 | **目錄層的根目錄**（根目錄） | **the local config's root** | **ディレクトリ設定のルート** | `LocalRoot` |
| 一組 compose 連線 | **連線組** | **stack** | **スタック** | `stacks.json`、`/stacks` |
| `qalum-compose.yaml` | **compose 檔** | **stack file** | **compose ファイル** | — |
| `qalum-compose` | **compose plugin** | **compose plugin** | **compose プラグイン** | `qalum compose` |
| 反向轉發通道 | **通道** | **tunnel** | **トンネル** | — |
| 已存轉發捷徑 | **連線** | **connection** | **接続** | — |
| 網頁管理介面 | **主控台** | **console** | **コンソール** | `/console/` |
| 裝置金鑰／API key | **金鑰**（量詞：把） | **key** / **credential** | **キー** / **資格情報** | 與 TLS 憑證區分 |
| TLS X.509 | **憑證** | **certificate** | **証明書** | 僅指 TLS certificate |
| 參數設定 | **設定** | **config** | **設定** | — |
| 獨立擴充程式 | **plugin** | **plugin** | **プラグイン** | 透過 Daemon API 協作 |
| DNS 網域 | **網域** | **domain** | **ドメイン** | — |
| 雜湊鏈稽核 | **稽核** | **audit** | **監査** | — |
| pprof 埠 | **除錯監聽埠** | **debug listener** | **デバッグ用の待ち受け** | `server.debugListen` |

---

## 3. 台灣穿山甲「四時光影」色彩系統

貫穿 **Web 主控台**、**Qalum Desktop** 與本 **Docusaurus 操作手冊** 的視覺系統以台灣穿山甲的夜行作息為靈感，依太陽高度角自動切換四套 **WCAG 2.2 AA** 語意配色（完全離線計算，不取用定位也不發網路請求）。

點擊下方卡片可即時切換並預覽本手冊的四時配色：

<FourTimePalettePreview />

| 語意 Token | `dawn` 清晨・回巢 | `day` 白天・巢中睡覺 | `dusk` 傍晚・甦醒 | `night` 夜晚・起床活動 | 用途 |
|---|---|---|---|---|---|
| `--c-ground` | `#eef3f8` | `#e9f4fc` | `#232033` | `#13233b` | 頁面底色 |
| `--c-surface` | `#ffffff` | `#ffffff` | `#2e2a42` | `#1a2e4c` | 卡片與表格表面 |
| `--c-nav` | `#e3edf6` | `#dfeffa` | `#1c192a` | `#101d32` | 導覽列與側欄 |
| `--c-selected` | `#d3e4f2` | `#cde5f7` | `#443d5e` | `#28446c` | 選取項目高亮 |
| `--c-line` | `#ccd9e6` | `#c7dff0` | `#4b4466` | `#2f496e` | 邊框與分隔線 |
| `--c-text` | `#1e364a` | `#173448` | `#f0eaf6` | `#e6eff8` | 主要內文 |
| `--c-text-muted` | `#4c6478` | `#456275` | `#bfb6cf` | `#aac0d9` | 次要說明文字 |
| `--c-text-loud` | `#122638` | `#0e2536` | `#ffffff` | `#f7fbff` | 標題與強調 |
| `--c-accent` | `#245d82` | `#166284` | `#f2be96` | `#8eb7d6` | 連結與主要按鈕 |
| `--c-brass` | `#7a5b38` | `#755734` | `#e8bf90` | `#dfc193` | 巢穴暖土與警示 |
| `--c-ok` | `#226e4e` | `#1f6d4d` | `#8ed9b3` | `#8ed7b0` | 成功與健康狀態 |
| `--c-danger` | `#ac3432` | `#ac3432` | `#ff9f94` | `#ff9e92` | 錯誤與危險操作 |

**離線太陽高度角判定邏輯**：以 IANA 時區對應代表座標計算當地太陽高度角——低於 `-6°` 為 `night`、高於等於 `+6°` 為 `day`、介於 `-6°` 與 `+6°` 之間於正午前為 `dawn`、正午後為 `dusk`；無對應座標時降級為本地時間區間（`05–08` 清晨、`08–17` 白天、`17–21` 傍晚、`21–05` 夜晚）。
