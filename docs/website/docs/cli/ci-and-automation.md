---
sidebar_position: 7
title: 在 CI/CD 與自動化腳本中使用
description: 在 GitHub Actions、GitLab CI 或排程腳本中以 API Key（QALUM_HOST + QALUM_TOKEN）與 JSON 輸出安全建立自動化通道。
---

# 在 CI/CD 與自動化腳本中使用 Qalum

**這頁會幫你完成**：在無人看管的環境（例如 GitHub Actions、GitLab CI、自動化 E2E 測試容器）裡，怎麼免開瀏覽器完成驗證、取得公開網址，並寫出不會卡住的穩定腳本。

## 第一步：到主控台建立一把 API Key

CI 機器沒有真人可以按瀏覽器核准，所以請改用 **API Key**：
1. 登入伺服器的 Web 主控台，前往 **「我的金鑰」**（或由管理員以專用機器帳號建立）。
2. 建立一把新的 API Key 並取好辨識名稱（例如 `github-actions-e2e`）。
3. **立刻複製存進 CI 的 Secrets**——基於安全考量，這串金鑰只在建立當下顯示一次。

## 第二步：成對設定 `QALUM_HOST` 與 `QALUM_TOKEN`

在腳本或 CI 環境變數中，**這兩個變數必須成對出現**：

```bash
export QALUM_HOST="https://control.example.com"
export QALUM_TOKEN="pthk_xxxxxxxxxxxxxxxx"
```

:::info 為什麼一定要多寫一個 `QALUM_HOST`？
這是一個貼心的防呆設計：避免有人本機同時存了測試機與正式機，匯出一把測試用 Token 後不小心打到正式機把 Token 送出去。只要指定了 `QALUM_HOST`，Qalum 就只會把這把 Token 送給那一台伺服器，而且**不需要先跑 `qalum config server add`**！
:::

## 第三步：開啟通道並用 `--json` 抓出公開網址

在自動化腳本中，記得搭配 `--no-interactive`（雖然非終端機環境本來就會自動停用詢問，明寫更清晰）與 `--json`：

```bash title="CI 腳本範例：啟動背景測試通道並取出公開網址"
#!/usr/bin/env bash
set -euo pipefail

# 1. 先做前置健檢，確認網路與金鑰正常
qalum doctor --no-interactive

# 2. 臨時直接開啟背景通道（不存設定檔），用 --json 讀取結果
OUT=$(qalum connect ci-preview \
  --app "pr-${PR_NUMBER:-demo}" \
  --service-port 3000 \
  --no-save \
  --random \
  -d \
  --json)

# 3. 透過 jq 從 NDJSON 事件中取出實際分配到的公開網址
PUBLIC_URL=$(echo "$OUT" | jq -r 'select(.event == "tunnel_established") | .public')
echo "Preview URL: $PUBLIC_URL"

# 4. 執行你的 Webhook 或外部測試...
curl -fsS "$PUBLIC_URL/health"

# 5. 測試完成收尾
qalum disconnect ci-preview
```

## 讀懂 `--json` 事件與是否該重試

`qalum connect --json` 會一行輸出一個 JSON 物件（NDJSON）：

```json
{"event":"state","name":"ci-preview","state":"connecting","retryable":false,"ts":"2026-11-22T10:00:00Z"}
{"event":"tunnel_established","name":"ci-preview","requested":"pr-42","allocated":"pr-42","public":"https://pr-42.tunnel.example.com","local":3000,"state":"connected","retryable":false,"ts":"2026-11-22T10:00:01Z"}
```

寫重試邏輯時，不需要用字串比對猜錯誤原因，只要看兩個欄位：
- **`retryable`**：只有「暫時連不上伺服器」會是 `true`；認證失敗或名稱被佔用都是 `false`（重試也沒用）。
- **離開狀態碼（Exit Code）**：`4` 代表網路暫時連不上可以重試；`2` 代表參數或設定錯；`3` 代表金鑰無效；`5` 代表名稱被拒；`6` 代表本機測試服務還沒啟動（完整對照表見 [CLI 速查表](./reference)）。

## 腳本防卡住小技巧

- **破壞性操作必加 `--force`**：在非互動環境下，刪除連線、移除伺服器或管理員撤銷動作若沒加 `--force`，CLI 會直接以 exit `2` 拒絕，絕不會停在畫面等確認。
- **Webhook 自動重播腳本加 `--yes`**：`qalum replay shop 1 --yes` 才不會在 `POST` 請求確認處失敗。
- **無表格標題模式**：若用 `awk` / `cut` 處理表格輸出，可在 `qalum ps`、`config server list`、`config connection list` 加上 `--no-header`（但更推薦直接用 `--json` 搭配 `jq`）。
- **多工作隔離**：同一台 CI runner 若同時跑多個並行 job，請幫每個 job 指定不同的暫存 `QALUM_CONFIG_HOME` 目錄，彼此就會有獨立的設定與背景 daemon，互不干擾。
