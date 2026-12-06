---
sidebar_position: 2
title: 開啟、查看與關閉通道
description: 學會前景與背景開通道、建立個人連線捷徑、單次臨時覆蓋參數、讀懂 qalum ps 狀態與追蹤即時日誌。
---

# 開啟、查看與關閉通道

**這頁會幫你完成**：掌握每天最常打的四個指令——`connect`、`ps`、`logs`、`disconnect`——並且弄懂什麼時候該先存設定、什麼時候直接開最快。

## 臨時直接開 vs 先存成常用連線

### 臨時開一次（不用先設定）

臨時想讓同事看一眼你本機的 `8080` 埠，直接打：

```bash
qalum connect demo --app demo --service-port 8080
```

通道打開後，終端機會問你要不要把 `demo` 存起來（不想每次被問，加上 `--no-save`；想直接存起來就加 `--save`）。

### 每天都要用？先存成「已存連線」

常開的服務可以存成個人捷徑：

```bash
# 存一筆叫 myapp 的連線
qalum config connection add myapp --app myapp --service-port 3000

# 以後只要打名稱就能開
qalum connect myapp

# 忘記存過哪些名字？在終端機直接打 connect（不給名字）會跳出選單讓你用方向鍵選！
qalum connect
```

需要調整已存連線時：

```bash
qalum config connection list                           # 列出全部已存連線
qalum config connection modify myapp --service-port 8080   # 永久修改設定
qalum config connection rename myapp shop              # 改名稱（通道執行中須先關閉）
qalum config connection remove shop                    # 刪除這筆本機捷徑
```

:::tip 只想「這一次」臨時換個 Port 或網址？
不需要跑去改設定檔！直接在 `connect` 後面加上要換的參數就好，**只影響這一次**，下次還是照原本存好的值開：
```bash
qalum connect myapp --service-port 8080
qalum connect myapp --app myapp-test --server staging
```
:::

## 前景執行 vs 背景執行（`-d`）

| 怎麼開 | 什麼時候關閉 | 適合情境 |
|---|---|---|
| **前景（預設）**：`qalum connect myapp` | 你按 `Ctrl-C` 或關掉這個終端機視窗就自動關閉 | 臨時測試、Demo 一下就關，不怕忘記關 |
| **背景**：`qalum connect myapp -d` | 指令馬上結束，通道留在背景跑，直到你下 `qalum disconnect` | 一整天都要開著接 Webhook，不想佔著一個終端機分頁 |

如果某條連線你希望**每次都自動走背景**、不用每次記得打 `-d`，可以直接寫進連線設定：

```bash
qalum config connection modify myapp --detach
```

:::note 同一個名稱不能同時開兩次
不管前景還是背景，所有通道都由同一個背景服務管理，所以另一個終端機如果再開一次 `myapp` 會被擋下來，避免不小心蓋掉自己的網址。
:::

## 想要的網址名字被佔用怎麼辦？

預設情況下，如果你要 `--app demo` 但伺服器已經有人用了 `demo`，Qalum 會直接失敗提醒你，而不會偷偷換給你一個你沒注意到的怪網址。

如果你不在意後面多一串隨機碼（變成 `demo-7f3a`），只要加上 `--random`：

```bash
qalum connect myapp --random
```

> 小提醒：這項功能需要伺服器端也允許隨機替換（`tunnels.randomFallback`）；如果公司伺服器關閉了這個選項，終端機會明確提醒你換一個 `--app` 名稱再試。

## 查看目前開著哪些通道（`qalum ps`）

想知道「我現在到底開了哪些網址、關掉終端機它會不會消失、剛剛有沒有流量打進來」，打一行：

```bash
qalum ps
```

你會看到清楚的狀態表：

```text
NAME  SERVER   REQUESTED  PUBLIC                             LOCAL      MODE      STATUS
----  ------   ---------  ------                             -----      ----      ------
demo  work     demo       https://demo-2.tunnel.example.com  3000       detached  connected · 14 reqs
web   work     web        https://web.tunnel.example.com     5174 auto  detached  connected · 3 reqs
api   work     api        https://api.tunnel.example.com     8080       detached  reconnecting · #3 · 8s
old   staging  old        —                                  3001       detached  ✗ auth rejected · qalum login staging
```

一眼判讀重點：
- **`MODE`**：`detached` 代表關掉終端機它還在；`attached` 代表跟著開啟它的終端機同生共死。
- **`connected · 14 reqs`**：正常連線中，目前已經幫你轉發了 14 個請求。
- **`reconnecting · #3 · 8s`**：網路暫時中斷，背景正在自動重連（你不用動手）。
- **`✗ ...`（沒有重試次數）**：確定無法自動恢復（例如金鑰過期或名稱被拒），後面會直接告訴你要打哪一行指令修正。

## 查看即時日誌與關閉通道

```bash
# 查看某條通道最近的記錄，加上 -f 持續即時追蹤
qalum logs myapp
qalum logs myapp -f

# 關閉單一條通道（不會刪除你的已存連線）
qalum disconnect myapp

# 一鍵關閉全部通道
qalum disconnect --all
```

:::tip 常用進階情境
- 本機服務跑在 HTTPS（例如自簽憑證的 ASP.NET / Vite HTTPS）：加上 `--service-protocol https`（預設不驗證本機自簽憑證；若轉發到正式內部 HTTPS 站點請加 `--service-tls-verify`）。
- 服務還沒啟動想先佔好網址（針對目錄層或直接開啟的連線）：加上 `--no-check`，服務還沒起來前外部會收到友善的 `503` 提示，服務一起來立刻通。
:::
