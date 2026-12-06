---
sidebar_position: 2
title: 安裝 Qalum
description: 在 Windows、macOS 與 Linux 上用一行官方安裝腳本完成 Qalum CLI、桌面版與 Compose 的安裝、升級與移除。
---

# 安裝 Qalum

**這頁會幫你完成**：在你的電腦上安裝 Qalum 核心指令（`qalum`），並一併裝好你想用的桌面版（`desktop`）或連線組工具（`compose`）。

使用官方安裝腳本是最省心的做法：它會自動判斷你的系統與處理器架構（Intel 或 Apple Silicon / ARM64）、從 GitHub 下載對應檔案、自動驗證檔案完整性，並順手把終端機 Tab 自動補全與背景開機服務設定好。

:::info 開始前請確認
- 如果你想同時安裝桌面版與多服務工具，下面指令裡的 `desktop,compose` 保持原樣即可。
- 如果只需要終端機指令，把 `--plugins desktop,compose` 改成 `--no-plugins`（Windows 改為 `-NoPlugins`）。
:::

## Windows 安裝步驟

1. 前往 [Qalum GitHub 儲存庫](https://github.com/developers-homelab/qalum/blob/main/scripts/qalum-installer.ps1) 下載 `qalum-installer.ps1`。
2. 打開你平常使用的 **PowerShell**（Windows PowerShell 5.1 或 PowerShell 7 皆可），切換到下載資料夾後貼上執行：

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force
.\qalum-installer.ps1 -Plugins desktop,compose
```

:::note 為什麼需要第一行 `Set-ExecutionPolicy`？
Windows 預設會擋下沒有商業數位簽章的下載腳本，並出現「並未數位簽章，無法執行」的紅字。加上 `-Scope Process` **只會暫時放行目前這一個 PowerShell 視窗**，視窗關掉就自動恢復原狀，不會更動你電腦的系統安全設定，而且安裝完後 `qalum` 指令在這個視窗立刻就能用。
:::

安裝程式不需要系統管理員權限就能把檔案裝到你的個人資料夾並加入 `PATH`。唯獨最後一步「設定開機自動啟動背景服務」會需要管理員權限——如果它提示權限不足，照畫面上印出的那行指令，另外開一個「以系統管理員身分執行」的 PowerShell 貼上跑一次即可（不影響平常使用）。

## macOS 與 Linux 安裝步驟

打開終端機，直接執行以下一行指令：

```bash
curl -fsSL https://raw.githubusercontent.com/developers-homelab/qalum/main/scripts/qalum-installer.sh \
  | sh -s -- --plugins desktop,compose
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

只要看到版本號（例如 `qalum v0.8.0`），且命令清單中出現 `compose*` 與 `desktop*`（星號代表已載入的 plugin），就表示安裝圓滿成功！

## 日後如何升級或解除安裝

升級與移除都用**同一支安裝腳本**，而且不用擔心弄丟設定——**解除安裝永遠不會刪除你的帳號設定與金鑰資料夾（`~/.qalum`）**。

### 升級到最新版本

重新跑一次相同的安裝指令即可原地更新。若想鎖定特定版本，加上 `--version 0.8.0`（Windows 為 `-Version 0.8.0`）。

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
sh qalum-installer.sh --uninstall desktop

# 全部移除（移除所有 plugin、開機項目、停止背景服務與 CLI）
sh qalum-installer.sh --uninstall --all --force
```

```powershell title="Windows PowerShell"
.\qalum-installer.ps1 -Uninstall desktop
.\qalum-installer.ps1 -Uninstall -All -Force
```

> 想看手動比對 `SHA256SUMS` 或從原始碼自行編譯？請見 [進階參考：從原始碼建置](../developers/source-and-design)。

:::tip 下一步
裝好之後，立刻花 5 分鐘實際打通你的第一條通道 → **[5 分鐘開啟你的第一條通道](./first-tunnel)**。
:::
