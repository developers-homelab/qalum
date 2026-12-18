---
sidebar_position: 6
title: 背景程式（Daemon）、開機啟動與健檢
description: 了解 Qalum 背景 daemon 的運作與自動休眠機制、設定開機自動連回常用通道，以及用 qalum doctor 快速自我診斷。
---

# 背景程式（Daemon）、開機啟動與環境健檢

**這頁會幫你完成**：搞懂為什麼 Qalum 有一個叫 `daemon` 的背景程式、怎麼設定電腦一開機就自動連上固定通道，以及當連線怪怪的時候怎麼用一行健檢指令找出原因。

## 什麼是 Daemon？平常需要理它嗎？

平常你其實**幾乎不需要手動管它**。

當你執行 `qalum connect` 時，Qalum 會自動在背景啟動一個屬於你自己的小管家（`daemon`），所有通道（不管是 CLI、Desktop 還是 Compose 開的）都由這位管家統一保管。

- **自動省電休眠**：如果你透過手動開啟它，在**所有通道都關閉滿 5 分鐘後**，它會自動結束休息，不浪費電腦記憶體。只要有通道在跑、有開 Qalum Desktop，或開啟了 Qalum Remote，它就不會休眠。
- **想改休眠時間**：在 `~/.qalum/config` 設定 `"daemonIdle": "15m"`，或設環境變數 `QALUM_DAEMON_IDLE=15m`。

### 偶爾會用到的四個指令

```bash
qalum daemon status     # 查看背景程式是否在跑、開了幾條通道、離休眠還有多久
qalum daemon start      # 手動先啟動它（例如要用 Compose 或 Desktop 前）
qalum daemon stop       # 關閉所有通道並結束背景程式
qalum daemon restart    # 套用新版 Qalum 並重新開啟可交接的通道
```

執行 `daemon restart` 時，新 daemon 會用已存的裝置金鑰重開背景通道，前景的 `connect` 會自行重連。背景使用 `QALUM_TOKEN`、Remote 開啟及前景 `compose up` 的通道無法交接。指令會列出原因。

> 貼心設計：`qalum ps`、`qalum logs`、`qalum daemon status` 這類純查詢指令，如果背景沒在跑只會誠實告訴你「未執行」，不會為了回答一個問題就偷偷生出背景行程。

## 讓電腦一開機就自動連上指定通道

如果你有一台辦公室主機、樹莓派或測試機，希望**電腦重開機（甚至不用登入桌面）就自動把幾條服務通道連起來**，只要做這兩步：

### 第一步：替想自動開啟的連線設定重啟政策

名稱和 Docker 一樣直覺（只能設在你個人的使用者層連線，加 `--global`）：

```bash
# 每次 daemon 啟動一律自動開啟
qalum config connection modify web --restart always --global

# 除非上次是你主動 disconnect（或從主控台關閉），否則自動開啟
qalum config connection modify api --restart unless-stopped --global

# 改回預設（不自動開啟）
qalum config connection modify web --restart no --global
```

每一條連線都會聰明地記住它「上次開在哪一台伺服器」，就算你之後把預設伺服器切到別台，這條開機通道也不會跟著跑錯家。

### 第二步：開啟 Daemon 的開機自動啟動

```bash
# 先預覽系統會寫入哪些開機設定（不動系統，安心檢查）
qalum daemon autostart enable --dry-run

# 正式登記開機啟動
qalum daemon autostart enable

# 之後想查看或取消
qalum daemon autostart status
qalum daemon autostart disable
```

各作業系統的行為差異：
- **Windows**：建立工作排程器項目（免存密碼、登入前即可啟動），請在「**以系統管理員身分執行**」的終端機跑 `enable`。
- **Linux**：建立 systemd user service 並開啟 `linger`。
- **macOS**：印出需要以 `sudo` 執行的 LaunchDaemon 安裝指令，照著貼上即可。

:::tip 開機啟動的 Daemon 永不休眠
透過開機項目啟動的 daemon 會自動帶上 `--no-idle-shutdown`，即使暫時沒有通道也會隨時保持待命，方便搭配 Qalum Desktop 或 Qalum Remote 使用。
:::

## 連不上？先跑一行 `qalum doctor`！

只要遇到「通道開不起來」、「不知道目前用哪把金鑰」、「自動 Port 為什麼沒反應」，不用盲猜，直接跑健檢：

```bash
qalum doctor
```

它會依序幫你檢查並標示 `ok` / `warn` / `fail`：
1. 設定目錄與設定檔（含目前目錄層設定）有沒有語法錯或名稱衝突
2. 每一台存好的伺服器現在網路通不通
3. 每一台伺服器目前使用的是裝置金鑰還是 `QALUM_TOKEN`
4. 背景 daemon 狀態是否正常
5. 每一筆已存連線的本機 Port 現在有沒有服務在聽、自動 Port 找到了哪一個行程（或是不是出現多個候選）

如果有任何一項是 `fail`，`qalum doctor` 會直接回傳非零狀態碼，也非常適合放在團隊專案的啟動檢查腳本裡！
