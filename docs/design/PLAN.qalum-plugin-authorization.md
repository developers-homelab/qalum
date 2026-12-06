# PLAN — Qalum 本機外掛授權與 CLI 審核

**審核草稿，尚未實作。** 0.7 擬交付 daemon 的本機授權與審核介面，以獨立測試 client 驗收。下列畫面用後續由 Qalum 開發、維護及發佈的**官方外掛** `qalum-compose` 示範完整操作。第三方外掛沿用相同介面及權限檢查。[daemon API 里程碑](PLAN.qalum-daemon-api.md#4-里程碑)

## CLI 審核預想操作

範例中的操作者在自己的終端機執行 `qalum compose up -d`。已安裝的外掛為 `qalum/compose`，`work` 是本機已存的 server，`web` 要公開本機的 3000 埠。申請、授權和通道的 ID 皆為示例。官方 CLI 根據 daemon 回報的發行者、動作和實際目標，在 stderr 顯示審核提示。審核期間，啟動器暫停轉送外掛的終端輸出，由官方 CLI 接收鍵盤輸入。

### 首次執行，逐項決定

新增的項目起初全部未勾選。以下畫面是使用者以方向鍵移動、用空白鍵選取前兩項後的狀態。

```text
$ qalum compose up -d
Qalum 外掛權限審核    req-41
外掛        qalum/compose · Qalum 官方 · 發行者簽章已驗證
伺服器      work  (https://control.example.test)
公開服務    https://web.tunnel.example.test → http://127.0.0.1:3000
執行模式    背景。Compose 結束後，web 會繼續公開，直到停止或撤權。
也可在另一個終端審核    qalum plugin review req-41

  [x] 開啟 web                         這次 up 需要
  [x] 關閉此外掛建立的 web              供日後 down 使用
  [ ] 訂閱 web 的狀態事件               選用
  Enter 繼續   Esc 取消

如何套用這兩項？  僅允許本次 / 記住選取項目 / 拒絕這次
> 記住選取項目
已記住授權 grant-17。允許開啟及關閉 web。狀態事件未授予。
已開啟 web    https://web.tunnel.example.test
```

| 最後選擇 | 操作者會看到的結果 |
|---|---|
| 僅允許本次 | Daemon 回報本次授權 ID 與獲准項目，決定只在記憶體。本次工作階段結束後不能再發新指令。已明確核准的背景通道仍可用 `qalum ps` 找到，也能在授權清單依 ID 撤銷，直到它停止。 |
| 記住選取項目 | Daemon 寫入成功才回報授權 ID，並放行符合範圍的操作。如果寫入失敗，CLI 顯示錯誤，這次不開通道。 |
| 拒絕這次 | CLI 顯示「req-41 已拒絕，web 未開啟」。外掛沒有取得新權限，這次 `up` 以 exit 3 結束。Esc 或 Ctrl-C 取消同樣不授權，Ctrl-C 為 exit 130。 |

最後確認預設為「拒絕這次」。若只選了選用項目，送出前會顯示「目前選取的項目無法開啟 web」。使用者仍可核准該子集，daemon 回報實際授予的項目，這次 `up` 因缺少必要權限以 exit 3 結束。未授予選用項目則不妨礙 `up` 使用已核准的開通道權限。

### 從另一個終端查看待審申請

互動命令等候決定時，同一個 OS 帳號、同一個 config home 的擁有者可開另一個終端。以下是 **req-41 尚未決定時的另一條操作路徑**。

```text
$ qalum plugin requests
申請     外掛              動作                 目標
req-41   qalum/compose   開啟、關閉、狀態事件   work/web → 127.0.0.1:3000

$ qalum plugin review req-41
req-41    qalum/compose · work/web → http://127.0.0.1:3000 · 背景公開
> 拒絕這次
req-41 已拒絕。
```

`review` 使用和原終端相同的發行者、server 位址、目標、背景效期、逐項選單與最後確認。上例略去重複的選單。決定送達後，審核終端的 `review` 成功結束。原終端顯示「req-41 已由另一個終端拒絕，web 未開啟」，`up` 回傳 exit 3。兩邊同時送出時只接受第一個決定，另一邊顯示最終結果。原啟動器先退出時，待審申請失效，稍後執行 `review req-41` 會提示重新發起操作。

### 再次執行，以及目標有變時

回到已記住 `grant-17` 的情境。相同發行者、動作、server 位址與目標都在核准範圍內時，直接執行。先前略過的選用事件不會在每次 `up` 時重問。

```text
$ qalum compose down
已關閉 web。
$ qalum compose up -d
沿用 grant-17。已開啟 web    https://web.tunnel.example.test
```

若專案把本機目標改為 5432，可先透過擁有者命令 `plugin review -- <外掛命令>` 預覽。它讓外掛提出真實申請，但這個工作階段只有申請權限，完成後也不執行通道操作。

```text
$ qalum plugin review -- compose up -d
僅審核    req-42    qalum/compose → work/web
已核准    http://127.0.0.1:3000     grant-17
本次要求  http://127.0.0.1:5432     背景公開
> 拒絕這次
未授予 5432。grant-17 仍只允許 3000，正在執行的 web 維持原目標。
```

直接執行 `compose up` 遇到相同變更，也要先顯示差異並取得決定。相同 ID 換發行者、server 名稱改指另一個位址、或要求額外的必要權限，都不得套用舊核准。使用自動選埠時，審核畫面改列實際專案目錄和允許的埠範圍。

### 查詢核准紀錄與撤權

```text
$ qalum plugin grants qalum/compose
授權       效期   允許的操作   核准目標                     持有中的通道
grant-17   記住   開啟、關閉   work/web → 127.0.0.1:3000    web

$ qalum plugin revoke grant-17
撤銷 qalum/compose 在 work/web 的開啟與關閉權限。
將關閉 1 條通道    web → http://127.0.0.1:3000
確認撤銷？ [y/N] y
已撤銷 grant-17，已關閉 web。

$ qalum plugin grants qalum/compose
目前沒有有效授權。
```

撤權以授權 ID 及實際執行的通道 ID 定址，同時收回相關工作階段、訂閱及僅依這筆授權維持的背景通道。取消確認會保留 grant 和通道。唯讀的 `requests` 與 `grants` 支援 `--json` 單一文件，並遵守 CD-015。Daemon 已停止時，待審清單為空，`grants` 可唯讀列出記住的決定。

### CI 與無人值守

```text
$ qalum --no-interactive compose up -d
缺少必要核准    qalum/compose · 開啟 work/web → http://127.0.0.1:3000
請在同一帳號與 config home 的互動終端執行
  qalum plugin review -- compose up -d
```

缺少必要決定時，CI 立即以 exit 2 結束（CD-030、CD-031），不掛起待審申請，也不開通道。操作者可在同一個 config home 預審，再讓 CI 重跑原指令。

```text
$ qalum plugin review -- compose up -d
僅審核    qalum/compose · work/web → http://127.0.0.1:3000 · 背景公開
> 選取「開啟 web」，記住選取項目
已記住授權 grant-18。這次預審開啟了 0 條通道。

$ qalum --no-interactive compose up -d
沿用 grant-18。已開啟 web    https://web.tunnel.example.test
```

已有授權滿足必要操作時，CI 只使用已核准的子集。「僅允許本次」會隨預審工作階段結束，因此預審畫面提供「記住選取項目」或「拒絕這次」。非互動撤權須明確執行 `qalum --no-interactive plugin revoke grant-18 --force`（CD-032）。`--force` 只略過撤銷確認。[CLI 互動與結束碼](DESIGN.qalum-cli.md#71-interactivity-resolution)

## 誰能決定授權

```mermaid
flowchart TD
    U["本機使用者"] --> C["官方 CLI"]
    C -->|經擁有者連線查詢、審核、撤權| D["使用者層 daemon"]
    C -->|私有管道交付本次工作階段| P["已安裝的外掛"]
    P -->|提出申請、使用已授予的操作| D
    D -->|記住的決定| F["使用者設定目錄的 plugin-grants.json"]
    D -->|本次核准與有效工作階段| M["記憶體"]
    D -->|逐次核對動作與實際目標| T["通道"]
```

```mermaid
sequenceDiagram
    actor U as 使用者
    participant C as 官方 CLI
    participant P as 官方 Compose 外掛
    participant D as daemon
    U->>C: qalum compose up -d
    C->>D: 為已核對身分的外掛建立申請用工作階段
    C->>P: 啟動並交付受限工作階段
    P->>D: 提出此次動作與目標
    alt 必要權限已有核准
        D-->>P: 回報本次可用的範圍
    else 需要新的決定
        D-->>C: 申請編號、已核准與新增的範圍
        C-->>U: 顯示本機審核畫面
        U->>C: 選取範圍與效期，或拒絕
        C->>D: 提交對此申請的決定
        D-->>P: 回報已授予與未授予的項目
    end
    opt 開啟 web 已獲准且本次為執行模式
        P->>D: 開啟 work/web
        D-->>P: 核對實際目標後回傳結果
    end
```

Daemon 只接受擁有者工作階段提交審核決定。外掛透過自己的工作階段提出申請、查自己的結果，並使用獲准的操作。申請綁定啟動實例、已核對的外掛身分及當時顯示的範圍。Daemon 核對外掛宣告、此次申請與使用者選取的項目，只授予三者重疊且 daemon 允許的操作及目標。每次操作都重新核對有效授權。`QALUM_TOKEN` 是連遠端 server 的憑證，本機 IPC 另行驗證。

每次啟動 daemon 時更新擁有者憑證，存放在該 config home 專屬的私有執行期檔。外掛工作階段只交給該次啟動的子行程。發布套件提供靜態 `plugin.json`，簽章涵蓋 manifest 與執行檔摘要。本機開發版可明確核准到特定 build 雜湊。

「記住」寫入 `~/.qalum/plugin-grants.json`，跟隨 `QALUM_CONFIG_HOME`。檔案記錄授權 ID、外掛 ID、發行者指紋或開發版摘要、已授予動作與實際目標、核准時間與修訂號。由 daemon 單獨寫入，在同目錄寫妥暫存檔後原子替換。Unix 使用私有目錄 `0700`、檔案 `0600`，Windows 使用擁有者專用 DACL。專案設定無權增加核准。檔案損壞或權限異常時暫停外掛操作並指出待修復的檔案。

此設計沿用一般使用者安裝及執行的模型，只用本機檔案和記憶體。同帳號的原生程式若能讀擁有者憑證、改使用者檔案或呼叫官方 CLI，仍有該帳號的能力。第一版適用於使用者明確安裝且信任在本機執行的原生外掛。[現有信任邊界](../cli/README.md#兩種金鑰)

## 交付與驗收

| 時點 | 可觀察的結果 |
|---|---|
| 0.7 M1–M2 | 版本探測可完成。一般同帳號測試程式只知道 socket，操作回 `401`。擁有者 CLI 可正常操作。舊協定 `stop` 只由新 CLI 對舊 daemon 使用。 |
| 0.7 M3–M4 | 用獨立測試 client 在 Windows named pipe 和 Linux Unix socket 重現上述申請與部分核准。同一工作階段開 3000 成功、改開 5432 回 `403`。用兩個 CLI 同審一筆申請只產生一個結果。記住時模擬寫入失敗，不回報成功。 |
| 0.7 M6 | 撤權與開通道同時發生，撤權成功後沒有延遲建立的通道。重啟後僅恢復記住的核准，自啟前再查授權，已撤銷或僅本次的權限均不能重新公開通道。 |
| 0.7 之後 | 交付外掛載入器及官方 Compose，逐步走完以上終端操作。另交付第三方開發者使用的公開規格、範例與契約測試。 |
