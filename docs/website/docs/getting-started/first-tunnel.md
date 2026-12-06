---
sidebar_position: 3
title: 5 分鐘開啟你的第一條通道
description: 跟著三個簡單步驟完成電腦核准、啟動第一條公開通道並確認外部連線成功。
---

# 5 分鐘開啟你的第一條通道

**這頁會幫你完成**：不需要先學複雜設定，只要做完三個動作，就能把你電腦上正在跑的網頁或 API 變成一個公開網址。

## 開始前先準備好這三樣東西

1. **已經裝好 `qalum`**（還沒裝？先看 [安裝 Qalum](./install)）
2. **團隊或公司的伺服器網址與帳號**（以下先用 `https://control.example.com` 示範，請換成你們自己的網址）
3. **本機有一個正在跑的服務**（以下假設是 `localhost:3000`；如果手邊沒有，可以先開另一個終端機跑 `python3 -m http.server 3000` 當測試網頁）

---

## 第一步：登入並核准這台電腦

在終端機輸入（`--name work` 是幫這台伺服器取個好記的暱稱，你可以換成 `company` 或任何名字）：

```bash
qalum login https://control.example.com --name work
```

這時終端機會印出一段網址與一串 `SHA256:...` 指紋，並自動幫你打開瀏覽器：

```text
To authorise this machine, open:

    https://control.example.com/console/devices/approve?handle=...

It should show the key fingerprint SHA256:9fA2...
```

在瀏覽器頁面上：
1. 用你的帳號登入主控台。
2. 瞄一眼畫面上的指紋，確認和終端機印出的一模一樣。
3. 按下「**核准**」。

回到終端機，你會看到確認訊息：

```text
Registered laptop with work as device key 3f9c…
This machine acts as morgan (Morgan Chen): every tunnel it opens is recorded under that account.
```

恭喜！**登入只要做這一次**。以後開通道都不需要再輸入密碼，也不會把你的密碼存進這台電腦（它用的是只有這台機器持有的專屬裝置金鑰）。

---

## 第二步：開啟你的第一條通道

現在，把你電腦的 `3000` 埠公開成一個叫 `myapp` 的網址：

```bash
qalum connect myapp --app myapp --service-port 3000
```

成功後畫面會像這樣：

```text
  server    work (https://control.example.com)
  app       myapp
  public    https://myapp.tunnel.example.com
  forward   → http://127.0.0.1:3000

  ⚠  the upstream is now publicly reachable; anyone with the URL can reach it

  connected · attached · Ctrl-C closes the tunnel
```

- **`public` 那一行就是你的公開網址！**
- 終端機還會貼心地問你：「要不要把 `myapp` 存成連線捷徑？」回答 **`y`** 存下來，以後就只要打 `qalum connect myapp`，不用再背 `--app` 和 `--service-port` 了。
- 目前這條通道跟著這個終端機視窗活著——按 **`Ctrl-C`** 就會關掉。如果想讓通道在背景繼續跑、不佔住終端機，下次加上 **`-d`**（`qalum connect myapp -d`）就好。

---

## 第三步：用瀏覽器驗證通了沒！

把上面 `public` 的網址（例如 `https://myapp.tunnel.example.com`）貼到瀏覽器或傳到手機打開。看到你的本機網頁順利顯示出來，就代表成功了！

:::warning 使用前請記住一件很重要的事
**只要拿到公開網址的人，都能直接連到你的本機服務。**
Qalum 不會在你的服務前面自動加密碼鎖。測試結束後記得按 `Ctrl-C`（或執行 `qalum disconnect myapp`）把通道關掉；如果服務本身含敏感資料，請在你的程式端加上登入驗證。
:::

---

## 卡住了嗎？三個最常見的新手狀況

- **「名稱被佔用」或無法使用 `myapp`**：可能已經有同事用了 `myapp`。換一個名字（例如 `--app morgan-app`）再試一次就好。
- **打開公開網址看到 `503`**：通道本身是通的，但你本機 `localhost:3000` 的程式還沒啟動（或當掉了）。把本機服務啟動後重新整理網頁，不用重開通道就會立刻恢復。
- **完全連不上伺服器**：輸入 `qalum doctor`，它會像健檢醫師一樣逐項檢查網路、金鑰與本機連接埠，直接告訴你哪裡出問題。

:::tip 接下來想怎麼用？
- 喜歡圖形介面一鍵操作？直接看 **[桌面版操作指南](../desktop/getting-started)**
- 想學更多終端機實用技巧（背景執行、除錯 Webhook、團隊共用設定）？看 **[開啟、查看與關閉通道](../cli/tunnels)**
:::
