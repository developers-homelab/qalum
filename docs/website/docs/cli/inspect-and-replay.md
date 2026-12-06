---
sidebar_position: 4
title: 除錯 Webhook：檢視與重播請求
description: 不必反覆去第三方平台觸發測試！用 qalum inspect 與 qalum replay 在本機看請求細節、修改後重播，或開本機網頁匯出 HAR。
---

# 除錯 Webhook：檢視與重播請求

**這頁會幫你完成**：在開發金流、LINE Bot、GitHub Webhook 等整合功能時，如何把外部打進來的每筆請求錄下來查看細節，修完 Bug 後**一秒在本機重播驗證**，不必一直去第三方後台重新觸發。

:::info 隱私與效能保證
- 請求檢視**預設關閉**，平常純粹開通道完全不佔額外記憶體。
- 開啟後，所有紀錄**只留在你這台電腦的背景記憶體中**，不會寫入硬碟、也絕不會上傳到伺服器；背景服務關閉時紀錄就會清空。
:::

## 第一步：開啟請求錄製

看你是一次性除錯，還是某條 Webhook 連線每次都需要錄：

```bash
# 只在這次開通道時開啟錄製
qalum connect shop --inspect

# 讓 shop 這條連線以後每次開啟都自動錄製
qalum config connection modify shop --inspect

# 通道已經開著了，現在才想到要錄（或錄完要關掉）
qalum inspect shop --enable
qalum inspect shop --disable
```

預設每條通道保留最近 **100 筆**（總量上限 **32 MB**），每個請求／回應本文保留前 **1 MB**（想調大可在連線設定加上 `--inspect-max-entries` 與 `--inspect-max-mb`）。

## 第二步：看剛剛打進來了什麼（列表與詳情）

假設 Stripe 剛送來一筆 Webhook，你的程式回傳了 `500`：

```bash
# 列出這條通道收到的請求（最新的在最上面）
qalum inspect shop
```

```text
shop   https://shop.tunnel.example.com → 127.0.0.1:3000   recorded 4 · 2.3K/32.0M · recording

# TIME     METHOD PATH                STATUS DURATION SIZE
- ----     ------ ----                ------ -------- ----
4 14:05:02 POST   ↻1 /webhooks/stripe 200    38ms     18B
3 14:04:40 POST   /webhooks/stripe    200    41ms     18B
2 14:03:30 GET    /health             200    3ms      2B
1 14:03:21 POST   /webhooks/stripe    500    312ms    67B
```

流量多時可以用幾個直覺的條件過濾，或開即時監看：

```bash
qalum inspect shop --status 5xx                # 只看失敗的請求
qalum inspect shop --path /webhooks -n 20      # 只看包含 /webhooks 的最新 20 筆
qalum inspect shop -f                          # 即時滾動顯示新進來的請求
```

看到 `#1` 回了 `500`，立刻點開它的完整內容（JSON 會自動排版、gzip 會自動解壓，連 WebSocket 對話訊息都看得到）：

```bash
qalum inspect shop 1
```

如果你想把它的請求本文存成檔案，或直接產出一條 `curl` 指令丟給同事重現：

```bash
qalum inspect shop 1 --body req > payload.json
qalum inspect shop 1 --curl
```

## 第三步：修好程式碼，直接重播 `#1`！

改好本機程式後，不用再去第三方平台重新下單觸發，直接把 `#1` 原封不動再送給本機服務一次：

```bash
qalum replay shop 1
```

為了避免手滑重複觸發扣款或寫入，`POST` / `PUT` / `DELETE` 等非唯讀請求會先問你一次 `[y/N]`（`GET` / `HEAD` / `OPTIONS` 則直接送出）。重播完畢後，終端機會貼心地把**「原請求 `#1`」和「重播結果 `#4`」並排對照**：

```text
         original #1                              replay #4
STATUS   500                                      200
DURATION 312ms                                    38ms
response TypeError: Cannot r…(reading 'customer') {"received": true}
```

### 想改掉某個標頭或 JSON 欄位再重播？

```bash
# 改掉請求本文（從修改後的 payload.json 讀取）並補上測試標頭
qalum replay shop 1 \
  -H "X-Test-Retry: true" \
  --remove-header Cookie \
  --body-file payload.json
```

## 更直覺的方式：打開本機檢視網頁

如果請求 JSON 很長、想用視覺化畫面慢慢比對，或想匯出 **HAR 檔**匯入 Postman／Chrome DevTools，直接開啟內建的本機網頁：

```bash
qalum inspect --web
```

瀏覽器會自動開啟一個只有你本機（`127.0.0.1:4653`）能連的檢視器：
- 可以切換全部通道、搜尋篩選、視覺化編輯請求再重播（送出前會先列出改了哪些地方），並一鍵匯出 JSON 或 HAR。
- 為了保護被錄下的 `Authorization` 與 `Cookie`，每次打開網頁都必須憑終端機簽發的**一次性登入連結**（60 秒內有效、用完即失效），閒置 8 小時自動登出。
- 如果剛才在螢幕分享時不小心讓別人看到了登入連結，立刻執行這一行就能把所有瀏覽器強制登出：
  ```bash
  qalum inspect --web --revoke
  ```

> 預設埠 `4653` 若被其他程式佔用，加上 `--port 5000` 即可改用其他埠。
