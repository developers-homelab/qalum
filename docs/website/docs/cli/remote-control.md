---
sidebar_position: 5
title: 人不在電腦前：使用 Qalum Remote
description: 透過 Qalum Remote 配對這台電腦，讓你出門在外時也能從網頁主控台安全開關公司或家中電腦的通道。
---

# 人不在電腦前：使用 Qalum Remote

**這頁會幫你完成**：設定 **Qalum Remote**，讓你人在外面、會議室或家裡時，只需打開瀏覽器登入網頁主控台，就能遠端打開或關閉這台電腦上的服務通道。

## 先放心：Remote 怎麼確保安全？

開放遠端操作聽起來可能讓人有點擔心，因此 Qalum Remote 內建了四層防護網：
1. **必須由你本人配對確認**：首次開啟需要你在瀏覽器重新驗證身分，並手動輸入 8 碼配對碼；伺服器管理員也可以依帳號決定誰能使用 Remote。
2. **只有「固定目標」的連線才能遠端開**：你個人（使用者層）的已存連線在開啟 Remote 後會自動開放，但你隨時可以排除不想開放的那幾條；而**專案裡的目錄層連線**因為可能來自外部程式碼，**預設一律不開放**，一定要由你在本機親眼看過轉發目標後手動允許。
3. **封鎖危險目的地**：自動 Port（`auto`）以及雲端中繼資料位址（例如 `169.254.169.254`）永遠不能透過 Remote 開啟。
4. **斷線 60 秒自動關閉保護**：透過遠端開起來的通道都帶有 60 秒續期租約；萬一這台電腦與伺服器斷線超過 60 秒，或配對被撤銷，所有遠端開起的通道都會自動關掉，不會無人看管地一直掛在網路上。

## 第一步：開啟 Remote 並完成配對

在你想被遠端操作的那台電腦上執行：

```bash
qalum remote on
# 如果想指定特定伺服器，加上 --server work
```

第一次對某台伺服器開啟時，終端機會印出確認網址與 8 碼配對碼：

```text
Pairing this machine with work. Confirm it in the web console, signed in as the account this machine logged in as:

  https://control.example.com/console/remote/pair/rd_8c1f

Enter this code there: ABCD-EFGH
Waiting for confirmation (Ctrl-C cancels)...
```

打開網址、輸入代碼（10 分鐘內有效）並確認，配對就完成了！從此刻起：
- 背景 daemon 會自動與伺服器保持待命連線，且**不會因為沒開通道而閒置休眠**。
- 就算電腦重開機（只要有設好開機啟動），背景服務也會自動連回原來的那台伺服器待命。

## 第二步：微調哪些連線可以遠端開關

### 排除不想被遠端操作的個人連線

`remote on` 之後，你個人 `~/.qalum/config` 裡的連線預設全都能從網頁開關。如果有一條敏感服務（例如內網 NAS）你不想出現在網頁上，可以針對這台伺服器排除它：

```bash
qalum remote disallow nas --global --server work

# 以後想恢復允許：
qalum remote allow nas --global --server work
```

### 允許某個專案資料夾裡的連線

如果某個目錄層（`.qalum/config`）裡的連線你也想從遠端操作，切進那個資料夾並明確點頭允許：

```bash
cd ~/src/shop
qalum remote allow web --local
```

終端機會列出它真正轉發的主機、解析出的 IP 與 Port，你確認無誤按 `y` 才會生效（日後如果這條連線被改了主機或 Port，系統會自動取消授權並請你重新確認，防止被人偷偷偷換目標）。想取消時打 `qalum remote disallow web --local`。

> 小提醒：連線組（`qalum-compose.yaml`）不支援 Remote 遠端操作。

## 選用：讓網頁主控台也能新增、修改連線

預設情況下，網頁主控台**只能開關**你原本就存好的連線。如果你希望出門在外也能臨時從網頁幫這台電腦新增或修改個人連線，可以另外打開連線管理開關（需伺服器帳號持有 `remote:configure` 權限，內建為 `admin`）：

```bash
qalum remote manage on --server work
qalum remote manage off --server work
```

就算打開這個開關，網頁端建立或修改的連線也**只能轉發到本機自己（`localhost` / `127.0.0.1` / `::1`）**，絕無法用來掃描或轉發公司內網其他機器。

## 隨時查看狀態與關閉 Remote

```bash
# 查看每台伺服器的 Remote 狀態、以及哪些連線目前處於允許／排除／已變更
qalum remote status

# 暫時關閉 Remote（立即切斷遠端開啟的通道，但保留配對紀錄，下次 remote on 不用重配對）
qalum remote off --server work
```

你自己在電腦前手動開的通道，不會因為執行 `remote off` 而被關掉。
