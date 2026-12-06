---
sidebar_position: 2
title: qalum compose 日常操作
description: 學會使用 qalum compose up、down、ps、logs 與 config 五個指令管理多服務連線組，以及常見情境排除。
---

# `qalum compose` 日常操作與注意事項

**這頁會幫你完成**：熟練操作五個 `qalum compose` 指令，並知道遇到「尚未登入伺服器」、「有多個本機服務」或「改過 YAML 檔」時系統會怎麼幫你處理。

:::info 開始前確認背景服務有在跑
`qalum compose` 是獨立 plugin，不會自行拉起背景程式。如果還沒跑 daemon，先執行一行 `qalum daemon start`（已設定開機啟動的話平常就會一直在背景等著你）。
:::

## 五個核心指令

只要在 `qalum-compose.yaml` 所在的資料夾（或它的任何子資料夾）裡執行，Qalum 會自動往上找到這份檔案：

### 1. 開啟整組服務（`up`）

```bash
# 前景開啟：即時看全部服務的日誌，按 Ctrl-C 自動收掉這一次開啟的所有通道
qalum compose up

# 背景開啟，並順便把 debug profile 的服務一起打開
qalum compose up -d --profile debug

# 只開其中一條（它相依的服務會自動先開好），或臨時換連另一台伺服器
qalum compose up -d --server prod web
```

**兩個超貼心的自動引導：**
- **還沒登入檔案裡的伺服器？** 在終端機操作時不用自己跳出去跑 `qalum login`，`compose up` 會當場印出核准網址帶你完成登入，核准完直接把所有通道打開！
- **自動 Port 發現好幾個本機服務？** 會直接列出清單讓你輸入編號挑一個，不用重打指令。

### 2. 查看整組狀態（`ps`）

```bash
qalum compose ps
```

一眼看到這份 compose 檔裡每條服務的短名稱、對應通道名、連線狀態與公開網址。

### 3. 合併追蹤多個服務的日誌（`logs`）

```bash
# 一次看全部服務的日誌（每行前面會標上服務名稱）
qalum compose logs

# 即時跟隨特定兩條服務的日誌
qalum compose logs -f api web
```

### 4. 全部關閉（`down`）

```bash
# 照反向相依順序關閉所有通道（不論是由 CLI 還是桌面版開啟的）
qalum compose down

# 如果你剛剛從 YAML 刪掉了某條服務，順便把還開著的舊通道（孤兒通道）清乾淨
qalum compose down --remove-orphans
```

`down` 只會關閉通道，**不會**刪掉你的 `qalum-compose.yaml`，連線組也會繼續留在桌面版清單裡，隨時可以再點開啟。

### 5. 檢查 YAML 寫得對不對（`config`）

```bash
qalum compose config
```

寫完新檔案或放到 CI 檢查時特別好用：它會請背景服務完整檢查語法、相依順序與欄位，並印出解析結果，**不會登記也不會開啟任何通道**。

---

## 兩個最容易踩到的小細節

### 小細節 1：指定別份檔案時，`-f` 要放哪裡？
如果你有一份測試專用的 `staging.yaml`，可以用 `-f` 或 `--file` 指定：
```bash
qalum compose -f staging.yaml up -d
```
唯一要注意的是搭配 **`logs`** 時：寫在 `logs` **後面**的 `-f` 代表「追蹤日誌（`--follow`）」，所以檔案路徑要寫在 `logs` **前面**，或者改寫成 `--file`：
```bash
qalum compose -f staging.yaml logs -f web
# 或
qalum compose logs --file staging.yaml -f web
```

### 小細節 2：改過檔案裡的 `name` 欄位
平常修改裡面的連線設定或 Port，只要重跑 `up` 就會立刻套用新檔案。唯獨如果你把檔案最上方的 **`name`** 改掉了，原本登記的名稱對不起來，系統會提醒你先在 Qalum Desktop 的連線組選單點「移除」（或呼叫 Daemon API 移除舊登記）後再重新開啟。
