---
sidebar_position: 1
title: 連線到伺服器與登入帳號
description: 如何管理多台 Qalum 伺服器、在不同工作環境（本機、SSH、遠端桌面）安全完成裝置登入，以及查看身分與登出。
---

# 連線到伺服器與登入帳號

**這頁會幫你完成**：告訴 Qalum 你要連哪一台伺服器、幫這台電腦取得合法的登入金鑰，以及日後怎麼確認登入狀態或切換帳號。

## 為什麼登入時要開瀏覽器核准，而不是直接打密碼？

在 Qalum 裡，帳號密碼只拿來登入網頁主控台，**不會留在你的開發機上**。當你執行 `qalum login` 時：
1. 你的電腦會在自己硬碟裡產生一把專屬的「裝置金鑰」（私鑰永遠不離開這台電腦）。
2. 它把公鑰送到伺服器，再請你透過瀏覽器登入主控台「親自點頭核准這台電腦」。
3. 以後萬一這台筆電遺失或交接，只要在網頁主控台撤銷這一台的金鑰，其他電腦完全不受影響。

## 依你的工作環境選擇登入方式

### 情境 1：就在自己電腦前（最常見）

```bash
qalum login https://control.example.com --name work
```

瀏覽器會自動跳出核准畫面。確認畫面上的 `SHA256:...` 指紋跟終端機一致後按下「核准」，就完成了。核准成功後，`work` 會自動被存起來並成為你的預設伺服器（若失敗或中途取消，不會留下任何多餘設定）。

### 情境 2：透過 SSH 連進遠端開發機

遠端伺服器打不開瀏覽器，可以加上 `--no-browser`（其實沒加也會把網址印出來）：

```bash
qalum login https://control.example.com --name work --no-browser
```

把終端機印出的核准網址複製到**你自己筆電的瀏覽器**打開並核准即可——這條網址代表的是遠端那台機器的金鑰，所以在哪裡開都沒問題。

### 情境 3：用遠端桌面操作、網址複製不出來

透過 AnyDesk、NoMachine 或機房螢幕操作時，加上 `--qrcode`：

```bash
qalum login work --qrcode
```

終端機會直接畫出一個 QR Code，拿起手機掃描並在手機瀏覽器上按核准就搞定。

### 如果你的帳號有開啟「核准確認碼」

如果為了加強防護而在主控台的「我的金鑰」開啟了確認碼，核准後網頁會顯示一組像 `K7Q2-M9XD` 的短碼，照終端機提示輸入（最多可試 5 次）才算完成。

## 幫不同環境管理多台伺服器

如果你同時有公司的測試環境（`staging`）和正式環境（`prod`），可以各自存一個好記的名字，隨時切換預設值：

```bash
# 新增伺服器（只寫主機名稱會自動補上 https://；本機測試則明寫 http://）
qalum config server add staging --host control.staging.example.com
qalum config server add prod --host control.example.com

# 查看已存的所有伺服器
qalum config server list

# 切換「目前的預設伺服器」（之後未加 --server 的指令都會用它）
qalum config server use staging

# 改網址或移除
qalum config server modify staging --host https://control2.staging.example.com
qalum config server remove staging
```

:::note 小貼心：不怕重複存錯網址
`https://Control.Example.com:443/` 和 `control.example.com` 會自動被視為同一台伺服器，不會不小心存兩份；而且任何需要輸入伺服器名稱的地方（像 `--server`、`login`、`logout`），直接打網址也能找到它。
:::

## 查看目前身分、換帳號與安全登出

### 查詢每台伺服器的登入狀態

```bash
qalum whoami
```

它會列出你存過的每一台伺服器、目前是用裝置金鑰還是環境變數 API key，以及這台電腦正代表哪一個帳號在開通道。

### 已經登入過，想改綁另一個帳號或換新金鑰

平常對同一台伺服器再跑一次 `qalum login work` 不會重發金鑰（會告訴你既有金鑰還活著、直接沿用）。如果你真的想換帳號或輪換金鑰，加上 `--new-key`：

```bash
qalum login work --new-key --label "工作筆電"
```

新金鑰核准後，Qalum 會**自動幫你在伺服器上撤銷被取代的舊金鑰**，不用怕舊金鑰殘留；原本開著的通道也會自動改用新金鑰無縫接回來。

### 登出並撤銷金鑰

```bash
qalum logout work    # 只登出 work
qalum logout         # 登出所有伺服器
```

`logout` 會先通知伺服器撤銷這台電腦的金鑰（相關通道立即關閉），再刪掉本機的金鑰檔。如果當下沒網路連不上伺服器，它會先清掉本機檔案，並提醒你記得有空去網頁主控台手動撤銷。

:::tip 下一步
登入完成後，來學日常最常用到的開通道、看狀態與關通道技巧 → **[開啟、查看與關閉通道](./tunnels)**。
:::
