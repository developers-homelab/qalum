---
sidebar_position: 2
title: 安裝 Qalum
description: 在 Windows、macOS 與 Linux 上用一行官方安裝指令完成 Qalum CLI、桌面版與 Compose 的安裝、升級與移除。
---

# 安裝 Qalum

**這頁會幫你完成**：在你的電腦上安裝 Qalum 核心指令（`qalum`），並一併裝好你想用的桌面版（`desktop`）或連線組工具（`compose`）。

使用官方一鍵安裝腳本是最省心的做法：免登入 GitHub、自動判斷作業系統與處理器架構（Intel 或 Apple Silicon / ARM64）、從 GitHub Releases 下載對應檔案並驗證 `SHA256SUMS` 完整性，同時設定好終端機 Tab 自動補全與開機自動啟動背景服務。

:::info 開始前請確認
- 如果想在安裝過程中互動挑選要安裝的 plugin（桌面版 `desktop`、多服務連線組 `compose`），直接執行互動安裝指令即可。
- 如果只需要終端機指令，macOS／Linux 請改用 `--no-plugins`，Windows 請設定 `$env:QALUM_NO_PLUGINS='1'`。
:::

## Windows 安裝步驟

打開你平常使用的 **PowerShell**（Windows PowerShell 5.1 或 PowerShell 7 皆可），直接貼上這一行執行（免手動下載檔案、免調整 `Set-ExecutionPolicy`）：

```powershell
irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

腳本會直接顯示互動選單讓你挑選要一併安裝的 plugin（桌面版、Compose）。若要**一行無互動自動化安裝**（或於腳本中部署），可透過環境變數指定：

```powershell
# 同時安裝 CLI、桌面版與 Compose
$env:QALUM_PLUGINS='desktop,compose'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex

# 僅安裝 CLI（不安裝任何 plugin）
$env:QALUM_NO_PLUGINS='1'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

安裝程式不需要系統管理員權限就能把檔案裝到你的個人資料夾（預設 `%LOCALAPPDATA%\Programs\qalum`）、加入 `PATH`，並自動於 Windows「**設定 → 應用程式**」建立 Qalum Desktop 解除安裝項目。唯獨最後一步「設定開機自動啟動背景服務」需要管理員權限——如果提示權限不足，照畫面上印出的那行指令，另外開一個「以系統管理員身分執行」的 PowerShell 貼上跑一次即可（不影響平常使用）。

## macOS 與 Linux 安裝步驟

打開終端機，直接執行以下一行指令：

```bash
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --plugins desktop,compose
```

若只需要 CLI 指令、不裝任何 plugin：

```bash
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --no-plugins
```

腳本預設會安裝到 `/usr/local/bin/qalum`（若該目錄需要權限會詢問 `sudo` 密碼；若無 `sudo` 則改裝到 `~/.local/bin/qalum` 並提示如何加入 `PATH`）。
- **macOS**：桌面版會自動放進 `/Applications/Qalum Desktop.app`，你可以像一般 App 一樣從 Launchpad 或 Spotlight 開啟。
- **Linux**：桌面版會自動在應用程式選單建立圖示（請用平常登入的帳號執行，不要用 `root` 跑桌面版安裝）。

:::caution macOS 如果手動下載執行檔遇到「無法打開，因為無法驗證開發者」
目前執行檔未經 Apple 公證。如果透過瀏覽器手動下載，請在終端機移除隔離標記即可打開：
```bash
xattr -d com.apple.quarantine qalum
xattr -dr com.apple.quarantine "Qalum Desktop.app"
```
:::

## 確認安裝成功

在終端機輸入以下兩行：

```bash
qalum version
qalum --help
```

只要看到版本號（例如 `qalum v0.9.0`），且命令清單中出現 `compose*` 與 `desktop*`（星號代表已載入的 plugin），就表示安裝圓滿成功！

## 日後如何升級或解除安裝

升級與移除都用**同一套安裝腳本**，而且不用擔心弄丟設定——**解除安裝永遠不會刪除你的帳號設定與金鑰資料夾（`~/.qalum`）**。

### 升級到最新版本或指定版本

重新跑一次相同的安裝指令即可原地更新。若想鎖定特定版本（例如 `v0.9.0` 或先行版 `v0.9.0-rc.1`）：

```powershell title="Windows PowerShell"
$env:QALUM_VERSION='v0.9.0'; $env:QALUM_PLUGINS='desktop,compose'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex
```

```bash title="macOS / Linux"
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --plugins desktop,compose --version v0.9.0
```

:::tip 升級完別忘了重啟背景服務
升級只會更新硬碟上的檔案，正在背景運作的 daemon 還是舊版。請在方便的時候執行一次：
```bash
qalum daemon restart
```
（重啟會關掉目前開著的通道，重開即可。）
:::

### 解除安裝

```bash title="macOS / Linux"
# 只移除桌面版（保留 CLI 與設定）
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --uninstall desktop

# 全部移除（移除所有 plugin、開機項目、停止背景服務與 CLI）
curl -fsSL https://developers-homelab.github.io/qalum/install.sh | sh -s -- --uninstall --all --force
```

```powershell title="Windows PowerShell"
# 桌面版可直接從「設定 → 應用程式」移除，或執行本機已留存的解除安裝腳本：
& "$env:LOCALAPPDATA\Programs\qalum\qalum-installer.ps1" -Uninstall desktop

# 全部移除（移除所有 plugin、開機項目、停止背景服務與 CLI）
& "$env:LOCALAPPDATA\Programs\qalum\qalum-installer.ps1" -Uninstall -All -Force
```

> 想看手動比對 `SHA256SUMS` 或從原始碼自行編譯？請見 [進階參考：從原始碼建置](../developers/source-and-design)。

:::tip 下一步
裝好之後，立刻花 5 分鐘實際打通你的第一條通道 → **[5 分鐘開啟你的第一條通道](./first-tunnel)**。
:::
