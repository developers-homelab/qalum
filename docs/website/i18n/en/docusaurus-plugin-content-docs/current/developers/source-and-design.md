---
sidebar_position: 5
title: Building from Source, Glossary & Four-Time Palette
description: "Reference for contributors and designers: building every component from source, the official trilingual glossary (GLOSSARY), and an interactive preview of the Taiwanese pangolin Four-Time daylight color system."
---

import FourTimePalettePreview from '@site/src/components/FourTimePalettePreview';

# Building from Source, Glossary & Four-Time Palette

This page brings together three core references for contributors, packaging teams, and visual designers.

---

## 1. Building from Source & Manual Verification

### Development Prerequisites
- **Go 1.27+** (pure Go, no CGO; embedded SQLite is provided by `modernc.org/sqlite`)
- **Node 22+** (only required when building the Web console frontend)
- **.NET 10+ SDK** (only required when building and testing Qalum Desktop)

### Building Components

```bash
# 1. CLI and compose plugin (placing it in bin/cli-plugins/ lets bin/qalum discover it automatically)
go build -o bin/qalum ./cmd/qalum
go build -o bin/cli-plugins/qalum-compose ./cmd/qalum-compose

# 2. Build qalum-server with the embedded Web console
cd web/console && npm ci && npm run build
cd ../.. && go build -ldflags "-X main.version=v0.9.0" -o bin/qalum-server ./cmd/qalum-server

# 3. Build the Docker image from source (includes the Node frontend stage and CN-072 acceptance tests)
docker build -f deployments/docker/Dockerfile --build-arg VERSION=0.9.0 -t qalum-server:0.9.0 .
```

```powershell title="Build and package Qalum Desktop (Windows / 6 cross-platform RIDs)"
dotnet test desktop/Qalum.Desktop.slnx
./desktop/scripts/publish-plugin.ps1          # Outputs to bin/cli-plugins/qalum-desktop.exe
./desktop/scripts/build.ps1                   # Full 6-platform packages and SHA256SUMS
```

### Manually Verifying GitHub Releases Checksums

```bash
# Linux
sha256sum -c --ignore-missing SHA256SUMS
# macOS
shasum -a 256 qalum-0.9.0-darwin-arm64
# Windows PowerShell
Get-FileHash qalum-0.9.0-windows-x64.exe -Algorithm SHA256
```

---

## 2. Official Trilingual Glossary (GLOSSARY)

To keep terminology consistent across the CLI, Web console, Qalum Desktop, Daemon API, and documentation in all three languages (enforced automatically by `internal/conformance/glossary_test.go`), use the terms in the table below:

| Concept | Traditional Chinese (`zh-TW`) | English (`en`) | Japanese (`ja`) | Notes |
|---|---|---|---|---|
| `.qalum/config` | **目錄層設定**（目錄層） | **local config** | **ディレクトリ設定** | `--local`, `dir` |
| `~/.qalum/config` | **使用者層設定**（使用者層） | **user config** | **ユーザー設定** | `--global` |
| Directory containing `.qalum/` | **目錄層的根目錄**（根目錄） | **the local config's root** | **ディレクトリ設定のルート** | `LocalRoot` |
| Group of compose connections | **連線組** | **stack** | **スタック** | `stacks.json`, `/stacks` |
| `qalum-compose.yaml` | **compose 檔** | **stack file** | **compose ファイル** | — |
| `qalum-compose` | **compose plugin** | **compose plugin** | **compose プラグイン** | `qalum compose` |
| Reverse-forwarding tunnel | **通道** | **tunnel** | **トンネル** | — |
| Saved forwarding shortcut | **連線** | **connection** | **接続** | — |
| Web admin UI | **主控台** | **console** | **コンソール** | `/console/` |
| Device key / API key | **金鑰**（量詞：把） | **key** / **credential** | **キー** / **資格情報** | Distinct from TLS certificate |
| TLS X.509 | **憑證** | **certificate** | **証明書** | TLS certificate only |
| Settings / configuration | **設定** | **config** | **設定** | — |
| Standalone companion binary | **plugin** | **plugin** | **プラグイン** | Communicates via Daemon API |
| DNS domain | **網域** | **domain** | **ドメイン** | — |
| Hash-chained audit log | **稽核** | **audit** | **監査** | — |
| pprof port | **除錯監聽埠** | **debug listener** | **デバッグ用の待ち受け** | `server.debugListen` |

---

## 3. Taiwanese Pangolin "Four-Time" Daylight Color System

The visual design system shared across the **Web console**, **Qalum Desktop**, and this **Docusaurus manual** is inspired by the nocturnal rhythm of the Taiwanese pangolin. It switches automatically among four **WCAG 2.2 AA** semantic palettes based on solar elevation—computed completely offline with zero geolocation access and zero network requests.

Click any card below to switch and preview the manual's four-time palettes live:

<FourTimePalettePreview />

| Semantic Token | `dawn` Dawn · Returning to burrow | `day` Day · Sleeping in burrow | `dusk` Dusk · Waking up | `night` Night · Nocturnal foraging | Usage |
|---|---|---|---|---|---|
| `--c-ground` | `#eef3f8` | `#e9f4fc` | `#232033` | `#13233b` | Page background |
| `--c-surface` | `#ffffff` | `#ffffff` | `#2e2a42` | `#1a2e4c` | Card and table surfaces |
| `--c-nav` | `#e3edf6` | `#dfeffa` | `#1c192a` | `#101d32` | Navbar and sidebar |
| `--c-selected` | `#d3e4f2` | `#cde5f7` | `#443d5e` | `#28446c` | Selected item highlight |
| `--c-line` | `#ccd9e6` | `#c7dff0` | `#4b4466` | `#2f496e` | Borders and dividers |
| `--c-text` | `#1e364a` | `#173448` | `#f0eaf6` | `#e6eff8` | Primary body text |
| `--c-text-muted` | `#4c6478` | `#456275` | `#bfb6cf` | `#aac0d9` | Secondary & helper text |
| `--c-text-loud` | `#122638` | `#0e2536` | `#ffffff` | `#f7fbff` | Headings and emphasis |
| `--c-accent` | `#245d82` | `#166284` | `#f2be96` | `#8eb7d6` | Links and primary buttons |
| `--c-brass` | `#7a5b38` | `#755734` | `#e8bf90` | `#dfc193` | Burrow warm earth & warnings |
| `--c-ok` | `#226e4e` | `#1f6d4d` | `#8ed9b3` | `#8ed7b0` | Success and healthy state |
| `--c-danger` | `#ac3432` | `#ac3432` | `#ff9f94` | `#ff9e92` | Errors and destructive actions |

**Offline solar elevation logic**: Using representative coordinates mapped from the IANA time zone, local solar elevation determines the phase: below `-6°` is `night`, at or above `+6°` is `day`, and between `-6°` and `+6°` is `dawn` before solar noon or `dusk` after solar noon. When no coordinate mapping is available, it falls back to local clock intervals (`05–08` dawn, `08–17` day, `17–21` dusk, `21–05` night).
