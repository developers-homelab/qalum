---
sidebar_position: 3
title: 團隊共享設定與自動偵測 Port
description: 用目錄層設定（.qalum/config）讓團隊成員 clone 專案就能開通道，並讓前端開發伺服器換 Port 時自動跟隨不斷線。
---

# 團隊共享設定與自動偵測 Port

**這頁會幫你完成**：解決團隊協作中最常見的兩個痛點——「新同事每次 clone 專案都要重設一次連線」以及「前端 Vite／Next.js 重啟一換 Port，原本開好的通道就斷了」。

## 什麼是「目錄層設定」？

平常你用 `qalum config connection add` 存的連線，放在自己電腦的家目錄（`~/.qalum/config`，稱作**使用者層設定**），只有你自己看得到。

如果你希望整個團隊的成員一 `git clone` 專案下來，不用記 port、不用問伺服器網址，就能直接 `qalum connect web`，就在程式碼資料夾的根目錄建一份 **目錄層設定（`.qalum/config`）** 並 commit 進 Git！

## 第一步：在專案建立目錄層設定

切換到你的程式碼資料夾，執行：

```bash
qalum config init web --server work --service-port auto --service-dir apps/web
```

這會在目前目錄建立一份乾淨的 `.qalum/config`：

```json title=".qalum/config"
{
  "currentServer": "work",
  "servers": {
    "work": { "name": "work", "host": "https://control.example.com" }
  },
  "connections": {
    "web": {
      "name": "web",
      "app": "web",
      "servicePort": "auto",
      "serviceDir": "apps/web"
    }
  }
}
```

:::tip 可以放心 Commit 進 Git 嗎？
**完全可以！** `.qalum/config` 裡面只會存放伺服器名稱、網址與連線設定，**絕對不會寫入任何人的裝置金鑰、語言偏好或個人資料**。同事拉下來之後，如果還沒登入過 `work`，只要跑一次 `qalum login work`（金鑰一樣存在他自己的家目錄），就能馬上 `qalum connect web`。
:::

## 它怎麼跟你的個人設定一起運作？

它的行為就像你熟悉的 `git config`：
- 只要你在這個資料夾（或它的任何子資料夾）裡執行 `qalum`，Qalum 會自動往上找到這份 `.qalum/config`，並疊加在你的個人設定之上。
- 在這個資料夾底下跑 `qalum config connection add / modify / remove` 時，**預設會修改專案的目錄層設定**；如果想改回自己家目錄的個人設定，只要加上 **`--global`**。
- 跑 `qalum config connection list` 時，畫面上會多出一個 `SOURCE` 欄，一眼分出哪幾筆是團隊共享（目錄層）、哪幾筆是你私人的（`user`）。

:::info 防範惡意專案的安全機制
萬一你 clone 了一個來路不明的外部開源專案，它在 `.qalum/config` 裡故意取了一個跟你公司伺服器一模一樣的名字（例如 `work`），卻填了駭客自己的網址，Qalum 會**立刻擋下報錯**，絕不會傻傻地拿你公司的金鑰去幫陌生網址簽章！
:::

## 第二步：解放雙手的「自動 Port」

寫前端的人一定遇過：專案原本跑在 `5173`，但因為開了兩個視窗，Vite 自動改跑在 `5174`，結果你的通道還指著 `5173` 打不進去。

在目錄層設定中把 `servicePort` 設成 **`auto`** 後，Qalum 會聰明地幫你找對 Port：

1. **只認這個資料夾啟動的服務**：它只會掃描工作目錄位於「目錄層根目錄（或你指定的 `--service-dir`）」底下正在執行的程式。就算電腦上其他不相關的程式佔用了 `5173`，也絕不會被誤公開出去。
2. **精準縮小範圍**：如果這個資料夾同時跑了好幾個程式，可以加上 `--service-dir apps/web` 或 `--service-port-range 5173-5199` 鎖定目標。
3. **找到多個服務時讓你選**：如果有超過一個符合條件的服務，互動終端機會列出每個程式的 Port、PID 與名稱讓你挑；想這一次改用固定埠，也可以直接 `qalum connect web --service-port 5180` 臨時覆蓋。
4. **重啟換 Port，公開網址完全不變！**
   ```text
   forward → http://127.0.0.1:5174   auto: pid 18240 node, D:\work\shop\apps\web
   ```
   當你把開發伺服器關掉重開、它跳到 `5175` 時：
   - 關閉瞬間通道立刻暫停轉發（`qalum ps` 顯示 `waiting for the local service`），避免流量誤打到別的程式。
   - 新服務一啟動，通道自動無縫接回 `5175`，**同事手上的公開網址完全不用換！**

:::caution 什麼時候「自動 Port」抓不到？
如果你的開發伺服器跑在 **Docker 容器**、**WSL** 裡，或是以**系統管理員／其他帳號**身分啟動，作業系統看不到該程式原本的專案工作目錄，自動 Port 就無法辨識。這類情況改填固定埠號（例如 `--service-port 5173`）即可正常使用。
:::

:::tip 下一步
當專案裡不只一條服務，而是要「先開 API、再開前端」一起啟動時，下一招就是 **[多服務連線組（Compose）](../compose/guide)**；如果想先學怎麼除錯 Webhook，繼續看 **[檢視與重播請求](./inspect-and-replay)**。
:::
