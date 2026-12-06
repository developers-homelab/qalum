---
sidebar_position: 1
title: 用一份 YAML 同時啟動多個服務
description: 學習如何撰寫 qalum-compose.yaml，把後端 API、前端網頁與選配除錯工具整理成可重用、照相依順序啟動的連線組。
---

# 用一份 YAML 同時啟動多個服務

**這頁會幫你完成**：寫出第一份 `qalum-compose.yaml`（稱作 **compose 檔**），讓你和團隊不用開三個終端機、手動照順序打三次 `qalum connect`，只要一行指令就能全部搞定。

## 什麼時候該用「連線組（Stack）」？

如果你的專案只有一個網頁，用 [目錄層設定](../cli/team-local-config)（`.qalum/config`）就非常夠用了。
但當專案同時包含多個服務，例如：
- 後端 API 必須**先連上**，前端網頁再開起來才有東西接；
- 平常開發只要開 `api` 和 `web`，偶爾追 Bug 時才需要多開一條 `inspector` 除錯通道；

這時候就輪到 **Qalum Compose** 登場——它的概念就跟 Docker Compose 一樣直覺！

## 動手寫第一份 `qalum-compose.yaml`

在程式碼資料夾的根目錄新增 `qalum-compose.yaml`（只含設定、絕不含金鑰，放心 commit 進 Git）：

```yaml title="qalum-compose.yaml"
name: shop

servers:
  staging:
    host: https://control.staging.example.com

currentServer: staging
randomFallback: reject

connections:
  # 1. 後端 API（最先開啟）
  api:
    app: shop-api
    servicePort: 8080

  # 2. 前端網頁（等 api 確定連上後再開，且自動追蹤 apps/web 下的動態 Port）
  web:
    app: shop
    servicePort: auto
    serviceDir: apps/web
    servicePortRange: 5173-5199
    dependsOn: [api]

  # 3. 選配除錯工具（平常不開，指定 --profile debug 才一起開）
  inspector:
    app: shop-debug
    servicePort: 9229
    inspect: true
    profiles: [debug]
```

## 看懂裡面的四個實用設計

### 1. `dependsOn`：照順序開、反順序關
上面寫了 `web` 相依於 `api`。啟動時，Qalum 會先等 `api` 真正進入「已連線」狀態，才會開啟 `web`；關閉（`down`）時則會反過來先關 `web` 再關 `api`。如果不小心寫成循環相依，啟動前就會立刻提醒你，一條都不會誤開。

### 2. `profiles`：區分「每次必開」與「需要才開」
- 沒寫 `profiles` 的服務（如 `api`、`web`）：直接跑 `qalum compose up` 就會自動開啟。
- 有寫 `profiles: [debug]` 的服務（如 `inspector`）：平常不打擾你，要除錯時加上 `--profile debug` 才會一併啟動。
- 如果你直接點名某條服務（如 `qalum compose up inspector`），就算它有掛 profile 也會照樣開，而且它相依的服務也會自動先幫你開好。

### 3. `name` 與通道命名規則
`name`（需為小寫英數，可含 `-` 或 `_`；省略時會取資料夾名稱）會自動幫裡面每條通道加上前綴。以上例來說，在 `qalum ps` 或桌面版看到的完整通道名稱會是 `shop-api`、`shop-web`，不會跟另一個專案的 `api` 撞名；而在 `qalum compose` 裡依然可以直接叫它們短名字 `api`、`web`。

### 4. 與桌面版完全同步
連線組是交給背景 `daemon` 統一管理的。只要你在終端機開過一次，打開 **Qalum Desktop** 的「連線組」分頁就會自動看到它，點滑鼠就能開關！

## 全部可用的欄位整理

| 位置 | 可用欄位 | 說明 |
|---|---|---|
| **頂層** | `name`、`servers`、`currentServer`、`randomFallback`、`connections`（必填） | 一次開啟的所有服務會連向同一台伺服器（依序取 `--server` → 檔案 `currentServer` → 目錄預設伺服器） |
| **單一連線** | `app`、`serviceHost`、`servicePort`（必填，數字或 `auto`）、`serviceDir`、`servicePortRange`、`serviceProtocol`、`serviceSni`、`serviceTlsVerify`、`randomFallback`、`inspect`、`inspectMaxEntries`、`inspectMaxMB`、`dependsOn`、`profiles` | 不接受 `detach`（改由 `up -d` 控制）與 `restart`（重開機不自動恢復連線組）；欄位拼錯會在開啟前直接指出檔案位置，不支援 `${VAR}` 變數替換 |

:::note 安全防呆提醒
因為 compose 檔可能來自外部儲存庫，它和目錄層設定享有同樣的安全保護：伺服器同名異址會被拒絕、固定 Port 沒開服務時會在開啟前擋下提醒（不開空通道），轉發至非本機位址或檔案內開啟請求錄製時也會明確提示。
:::

:::tip 下一步
寫好 YAML 後，來看看五個超好用的日常操作指令 → **[`qalum compose` 日常操作](./commands)**。
:::
