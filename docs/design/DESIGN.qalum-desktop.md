# DESIGN — Qalum Desktop

2026-11-28。對應 [`PLAN.qalum-desktop.md`](PLAN.qalum-desktop.md) 的第一版實作。
daemon API 的唯一資料契約是 [`qalum-daemon.yaml`](../api/qalum-daemon.yaml)。
實測狀態以 `docs/qc/` 的紀錄為準；編譯成功不代表各平台已完成執行驗證。

## 定位：qalum 的 plugin

Desktop 是 qalum 的 plugin（定義見 `GLOSSARY.md` §3）：

- 只透過 daemon API 與 qalum 溝通。不執行 `qalum` CLI 的任何命令，不讀寫 qalum 的檔案
  （`QALUM_CONFIG_HOME` 或 `~/.qalum` 底下的設定、金鑰、`remote.json`）。
  Desktop 自己的偏好設定放在 `QALUM_DESKTOP_HOME`，與 daemon 的設定目錄分開。
- 不附帶、不內嵌 CLI，也不假設 CLI 和自己在同一個目錄。CLI 是否存在只做存在檢查（見〈確認 CLI 已安裝〉）。
- 安裝、開機啟動登記、權限提升、升級、解除安裝都由 qalum 安裝腳本（`scripts/qalum-installer.ps1`、`scripts/qalum-installer.sh`，見〈打包與安裝〉）負責，Desktop 不重做。

Desktop 是 daemon 的另一個 client，與 CLI 共用通道、server、使用者層設定與金鑰。
「共用」以相同設定來源與同一個 daemon 為前提；`QALUM_CONFIG_HOME` 會切換作用範圍。
提供的功能見〈功能〉；`admin` 類的 server 帳號、角色與權限管理不在 Desktop，仍在主控台。
Desktop 不解析、產生或儲存裝置私鑰。

`desktop/tests/Qalum.Desktop.Tests/PluginBoundaryTests.cs` 機械式守住這條邊界：`desktop/src` 裡只有
`PlatformServices.cs`（開啟瀏覽器、送出通知、在檔案管理員中顯示 compose 檔、`qalum desktop` 時重新開啟 Desktop 自己）
可以啟動程序，且它不得指名 `qalum`／`qalum.exe`。

目錄層設定與連線組也只經 daemon API：Desktop 把資料夾的絕對路徑交給 daemon（`dir`），由 daemon 用 CLI 的同一份 Go 程式
往上找、合併、檢查與寫入；Desktop 不讀 `.qalum/config`，也不解析 `qalum-compose.yaml`。Desktop 自己只保存
資料夾清單（`settings.json`），以及為了「在檔案總管中顯示」檢查 compose 檔是否存在。

### CLI plugin `qalum-desktop`

Desktop 的單一執行檔是 CLI plugin `qalum-desktop`（Windows `qalum-desktop.exe`）。CLI 依序在 `cliPluginsExtraDirs`、
`<設定目錄>/cli-plugins`、`<CLI 執行檔實際所在目錄>/cli-plugins` 找它，以原始參數（第一個是 `desktop`）執行；CLI 端的
探索、metadata 驗證與分派見 CLI 規格。Desktop 端（`PluginCommandLine.Parse`，純函式）：

- `qalum-cli-plugin-metadata` → stdout 印 `{"SchemaVersion":"0.1.0","Version":"<InformationalVersion>","ShortDescription":"Open Qalum Desktop","ShortDescriptions":{"en":"Open Qalum Desktop","zh-TW":"開啟 Qalum Desktop","ja":"Qalum Desktop を開く"}}`、
  exit 0，不初始化 Avalonia。不輸出 `Hidden`（預設列在 `qalum --help`）。`ShortDescriptions`（V8）的鍵是 CLI 的語言標籤，
  CLI 依自己解析出的語言挑選；沒有對應語言時用 `ShortDescription`（英文，CLI 的後備語言）。非 ASCII 字元以 `\uXXXX`
  寫出，整行只含 ASCII，不受 stdout 字碼頁影響。
- `desktop` → 以不帶參數的方式重新開啟自己後立即 exit 0（`qalum desktop` 開啟 Desktop、不佔住終端機）：
  Windows 經 shell 啟動（不繼承 handle；GUI 執行檔沒有主控台視窗），Linux／macOS 的標準輸入輸出接到立即關閉的 pipe。
  新程序沿用環境變數（`QALUM_CONFIG_HOME`、`QALUM_DESKTOP_HOME`），工作目錄是執行檔所在目錄。
- `desktop --help`／`-h` → 用法、exit 0；`desktop` 加其他參數 → stderr 錯誤與用法、exit 2（CD-031 的格式）。
- 其他（沒有參數、`--minimized`）是直接啟動：捷徑、launcher、Desktop 的登入啟動，照常開視窗。
- Windows 的 GUI 執行檔在 CLI 的輸出是終端機時拿不到標準 handle：Desktop 先附加到父程序的主控台再輸出；輸出是
  pipe 或檔案時直接寫入。
- `status`、`quit` 這一版不做。

只有 publish 出的檔案改名（組件名稱仍是 `Qalum.Desktop`，資源 URI `avares://Qalum.Desktop/...` 不變）。

## 介面

介面採桌面管理工具的版面：固定側欄選擇工作區（通道、已存連線、資料夾、連線組、Remote、伺服器與金鑰、設定）、
上方標題與主要動作、中央列表、選取通道的詳細資訊與日誌。通道狀態同時以文字及色彩呈現，
已連線／重連／失敗分開顯示；搜尋過濾名稱與目標。空白狀態提供下一步，API 失敗會顯示錯誤並允許重試。
側欄「伺服器與憑證」的畫面文字仍用「憑證」指裝置金鑰，與 GLOSSARY §3 不一致，待改。

### 語言

**DT-060** — Desktop 的語言與 CLI、主控台相同：`en`、`zh-TW`、`ja`（CD-060、CN-076）。介面文字全部在
`Localization/<語言標籤>.json`（內嵌於執行檔），以鍵查詢；某語言缺少的鍵只有那一句退回英文（同 CD-064）。
程式碼不寫任何畫面文字。

**DT-061** — 語言由 Desktop 自己的偏好決定，存在 `QALUM_DESKTOP_HOME` 的 `settings.json`（`Language`）。
Desktop 是 plugin，讀不到 CLI 設定檔的 `language`，daemon API 也不提供，因此比照主控台保存自己的選擇。
沒有選過（或存的值不是三種之一）時，依作業系統的顯示語言決定：`zh` 開頭用 `zh-TW`、`ja` 開頭用 `ja`，其他用 `en`，
與主控台讀瀏覽器語言的方式相同。

**DT-062** — 側欄底部與登入視窗各有語言選單，選項以各語言自己的名稱顯示（English、繁體中文、日本語）。
選擇後立即套用、不必重啟：畫面文字、無障礙名稱、系統匣選單、已顯示的通知與錯誤（Desktop 以鍵與參數保存、顯示時才組字），
以及開著的編輯視窗（保留已選的選項）都換成新語言。daemon 或作業系統回報的原文（例如 Remote 的最後錯誤原文、診斷結果、
daemon 的登入訊息）不是 Desktop 的文字，維持原樣。

**DT-063** — 送給 daemon 的語言跟著目前的語言：`POST /logins` 與 `POST /inspector/sessions` 的 `lang`。

**DT-064** — 測試確保：三個語言檔的鍵與參數一致；程式用到的每個鍵都存在；原始碼（註解以外）沒有中日文字；切換語言後
每一頁都不殘留其他語言的文字。

Avalonia 使用 Skia 自行繪製，三平台共用同一套版面與 Fluent 控制項樣式。
目前採 Avalonia 12.1.6；.NET SDK 精確固定於 `desktop/global.json` 的 10.0.404。
原計畫的 10.0.403 已被本機實際可用的 servicing SDK 10.0.404 取代。

右上角「外觀」按鈕開啟 owner modal，沒有常駐底部外觀列或側欄外觀入口。
對話框提供「明亮現代船艙」「深色航海儀表艙」「極簡未來艙」三種主控台風格，
以及當地時間／晨曦／白晝／黃昏／夜間和海浪／雲層動態開關。變更即時套用並保存在 Desktop 偏好設定。
關閉後焦點回到入口，Escape 可關閉，選單與控制項保留原生鍵盤操作。

舷窗以 Skia RuntimeEffect 將主控台的 `ocean-shader.ts` 移植為原生繪圖，沿用同批窗框資產，
包含雲體積、海浪法線、細波、Fresnel 反射與大氣配色；以 fragment-projected sea 取代 WebGL 網格。
動畫約 15 fps，隱藏或最小化時暫停。「當地時間」與主控台相同：依作業系統的時區（時區只是固定偏移時，再用作業系統的國家／地區）推估地點，以 SunCalc 與 NOAA 公式算出真實的太陽、月亮位置與月相，並自動追蹤太陽或月亮；時區表與主控台共用 `web/console/src/timezone-points.json`。不使用裝置定位，也不需要網路。推估不到地點時，太陽改用示意軌道，月亮仍依當地偏移的赤道點升落。固定時段只改太陽，月亮照當下時間。算法在 `Scenery/`（`SunCalc.cs` 保留 BSD-2-Clause 聲明、`Solar.cs`、`Astronomy.cs`、`TimeZoneLocation.cs`），皆為純函式；天文計算每分鐘重算一次，每幀只做內插與視角追蹤。C# 結果以主控台原始碼產生的 98 組基準數值比對。

## 模組邊界

| 模組 | 責任 |
|---|---|
| `Qalum.Api` | 資料模型、端點解析（`DaemonEndpoint`）、IPC HTTP、版本協商、串流；不依賴 UI，不啟動任何程序 |
| `Qalum.Desktop` | 視窗、工作區狀態、系統匣、登入與配對互動、CLI 存在檢查（`Services/CliPresence`）、原生平台整合 |
| `Qalum.Api.Tests` | OpenAPI 同批 example 的契約測試、端點解析向量、傳輸與錯誤處理、選擇性真 daemon 整合 |
| `Qalum.Desktop.Tests` | Avalonia headless 操作與狀態驗證、plugin 邊界掃描 |
| `Qalum.Platform.Tests` | 設定、URL 驗證、CLI 存在檢查、Desktop 登入啟動登記等不需實際寫入 OS 的測試 |
| `desktop/scripts` | 只建置 Desktop：測試、六 RID 單一執行檔 publish、Desktop 套件 |

## 端點解析與 IPC

Desktop 自己算出 daemon 端點，規則與 CLI 相同（CD-012，寫在 API 規格開頭），不問 CLI、不讀 daemon 的檔案。
端點只由設定目錄決定，沒有覆寫變數：daemon 只服務本機擁有者、每個設定目錄一個，要連另一個 daemon 就換
`QALUM_CONFIG_HOME`。`QALUM_HOST` 只是 `QALUM_TOKEN` 所屬的 server（AUTH-092），Desktop 不讀它
（`DaemonEndpointTests` 釘住設了它也不影響端點）。

設定目錄是 `QALUM_CONFIG_HOME` 或 `%USERPROFILE%`／`$HOME` 加 `.qalum`，以 Go `filepath.Abs`＋`Clean`
的同一套規則正規化（不改大小寫、去掉結尾分隔符）：

- Linux／macOS：`<設定目錄>/run/daemon.sock`；超過 socket 路徑上限（Linux 107、macOS 103 bytes）時報錯並建議較短的
  `QALUM_CONFIG_HOME`。
- Windows：`\\.\pipe\qalum-daemon-<scope>`，`<scope>` 是正規化路徑 UTF-8 的 SHA-256 前 4 bytes（小寫十六進位）。

`DaemonEndpointTests` 以獨立算出的向量（含大小寫、UNC、根目錄、非 ASCII 路徑）鎖住 C# 與 Go `SocketScope` 一致。

Windows 使用 `NamedPipeClientStream`（連線等待上限 2 秒：沒有 daemon 就是連不上，不無限等），
Linux／macOS 使用 Unix-domain socket。`SocketsHttpHandler.ConnectCallback` 將 `HttpClient` 連到該 IPC，
HTTP Host 固定為 `qalum-daemon`，不建立 TCP daemon listener。

## 版本

Desktop 需要 daemon API **1.2**（1.1 的設定、金鑰與診斷端點，加上 1.2 的 `dir`／`scope`、`/local-config` 與
`/stacks`）。連線後先呼叫 `/_ping`，依 `API-Version` 與 `Min-API-Version` 判斷：

- daemon 最高版本低於 1.2：「daemon 太舊」，請更新 qalum（重新執行安裝程式）後重新開機或 `qalum daemon restart`。
- daemon 最低版本高於 1.2：「Qalum Desktop 太舊」，請更新 Desktop。
- 標頭缺少或範圍無效：同樣說明並請更新 qalum。

之後的請求使用 `/v1.2/...` 路徑（`/_ping` 除外）。模型容許未知欄位，保留加欄位的相容性。
daemon 的產品 build 版本與 Desktop 不同時，提示更新與重啟；不因版本落差自動中斷既有通道。

## 確認 CLI 已安裝

Desktop 在 PATH 找 `qalum`（Windows `qalum.exe`）。Windows 另外讀使用者與系統層的 PATH，涵蓋安裝程式在
Desktop 啟動後才加入的目錄。只檢查檔案**存在**，不執行它；相對路徑的 PATH 項目略過，不會找到工作目錄或
Desktop 自己旁邊的檔案。依據是使用者需求：plugin 不假設 CLI 和自己在同一目錄，要先確認 CLI 已安裝在系統上。

找不到時顯示「找不到 qalum CLI，請執行 Qalum 安裝程式。」橫幅，不阻擋 daemon API 的操作；
找到時設定頁顯示其路徑。每次重新連線 daemon 與進入設定頁時重新檢查。

## 生命週期

daemon 的啟動採 Docker Engine 模式：安裝程式執行 `qalum daemon autostart enable`，由作業系統在開機時啟動
`qalum __daemon --config-home <home> --no-idle-shutdown`，這個 daemon 不閒置關閉（CD-013、CD-122）。
CLI 既有的自動啟動 daemon 照舊，Desktop 不依賴它。

**DT-070**（2026-11-30 取代原本的「Desktop 不嘗試啟動 daemon」）— Desktop 啟動時連不上 daemon，就請作業系統執行
安裝程式登記的 daemon 開機項目一次，**不執行 CLI**。項目以 `qalum daemon autostart enable` 的名稱找（scope 與 daemon 的
pipe 名稱相同，`DaemonEndpoint.Scope`）：

| 平台 | 開機項目 | Desktop 的做法 |
|---|---|---|
| Windows | 工作排程器 `\qalum\daemon-<scope>` | 以工作排程器 API 執行這個工作（不開主控台視窗） |
| Linux | systemd user unit `qalum-daemon-<scope>.service` | 有 unit 檔時 `systemctl --user start` |
| macOS | LaunchDaemon `net.qalum.daemon.<scope>`（system domain） | 只有 root 能啟動：不嘗試，說明 `sudo launchctl kickstart system/<label>` |

離線區塊依結果說明：已請作業系統啟動（標題「正在啟動 daemon…」，等 daemon 開始接受連線；超過 30 秒沒有回應就說明並
建議 `qalum daemon status`）、沒有登記開機項目（或這個帳號看不到它：請執行安裝程式或 `qalum daemon autostart enable`）、
沒有權限執行、需要系統管理員、其他失敗（附作業系統的原因）。各情況都附 `qalum daemon start` 與重新開機的做法。
自動嘗試只在 Desktop 啟動時做一次；之後由離線區塊與系統匣的「啟動 daemon」再要求。使用者在 Desktop 停止 daemon 後，
Desktop 不會自動再啟動它。

**待實測**：Windows 的工作由系統管理員建立，一般（未提升權限的）帳號能否執行，或是否看得到它，尚未在已登記的機器上驗證；
看不到時歸為「沒有登記」、被拒時歸為「沒有權限」。

Desktop 每 3 秒重新連線一次，daemon 出現後自動接上；連線中斷時同樣回到等待。

Desktop 保持一條 `/events` NDJSON 訂閱；訂閱存在時 daemon 暫停閒置倒數（對非開機啟動的 daemon 有意義）。
建立訂閱後重新取得 snapshot，事件用於更新狀態；串流中斷後重新連線並重新載入。
日誌、登入與配對是各自可取消的串流，選取改變或離開相關畫面時結束；取消會釋放 HTTP response／transport，
避免遺留 daemon 訂閱或登入程序。

關閉主視窗可由系統匣保留程式；系統匣的「結束」關閉 Desktop 與訂閱，daemon 繼續執行。
「停止 daemon」（設定頁與系統匣）是另一個明確操作，需要確認，會以 `POST /shutdown` 關閉 daemon 與全部通道；
之後 Desktop 不會自動再啟動它，只等待使用者以「啟動 daemon」、終端機或重新開機啟動的 daemon。

## 功能

全部經 daemon API；設定端點與 CLI 命令共用同一份 Go 實作（CD-127），規則與錯誤和 CLI 相同。

### 事件驅動更新

| 事件 | 重新載入 |
|---|---|
| 通道 `created`／`state`／`removed`、`daemon` | 全部，含連線組清單（連線組的連線狀態跟著通道走；避免把緩衝中的舊事件套到較新的狀態上） |
| `config` `changed`，`resource: connections` | 已存連線與 Remote 的連線許可，以及資料夾（合併結果含使用者層） |
| `config` `changed`，`resource: servers` | server、金鑰狀態、Remote 列，以及資料夾 |
| `config` `changed`，`resource: stacks` | 連線組清單 |
| `credentials` `changed` | 金鑰狀態 |
| `remote` `changed` | Remote 列 |

daemon 自己寫入後立即送出事件；CLI 或手動改檔由 daemon 輪詢（每 2 秒）偵測後送出，每個變更只送一次（CD-117）。
Remote 頁開著時另每 3 秒重新整理一次 Remote 狀態。daemon 不監看目錄層設定（只對自己的寫入送事件），所以資料夾頁
開著時 Desktop 每 3 秒（沿用 Remote 頁的間隔）自行重讀已加入的資料夾；請求在 UI 執行緒外送出，回應齊了才更新畫面。

### 通道與已存連線

Connect 使用 `POST /connections/{name}/connect` 並明確採 detached 模式，Desktop 結束後通道仍由 daemon 持有。
Disconnect 只操作指定通道（`DELETE /tunnels/{name}`），不暗中停止其他通道。

`GET /tunnels` 與 CLI `qalum ps` 都反映同一個 daemon 的全部執行中通道，包含 CLI、目錄層設定與連線組開啟的通道。
「已存連線」頁只讀寫使用者層（請求不帶 `dir`，同 CLI `--global`）；目錄層設定的連線在「資料夾」頁開（見〈資料夾〉）。

通道頁依 `TunnelInfo.stack` 分組：不屬於連線組的通道在前，照 daemon 的順序；每個連線組的通道接在一個「連線組 <名稱>」
標題下，列上顯示 compose 檔中的短名稱（`stack_connection`），完整通道名稱放在提示文字。歸屬一律看 `stack` 欄位，不拆
名稱（ST-030）。搜尋也比對連線組名稱。

| 操作 | daemon API | 對應 CLI |
|---|---|---|
| 列出已存連線 | `GET /connections` | `config connection list --global --json` |
| 新增 | `POST /connections`（`ConnectionRequest`） | `config connection add --global` |
| 編輯 | `GET /connections/{name}` 回填，`PUT /connections/{name}` 整筆取代 | `config connection modify --global` |
| 改名 | `POST /connections/{name}/rename` `{"name": "<新名稱>"}` → 200 `Connection` | `config connection rename <舊名> <新名> --global` |
| 刪除 | `DELETE /connections/{name}`（不動執行中通道） | `config connection remove --global` |

改名在編輯表單完成：名稱欄位可修改，儲存時名稱有變就先呼叫改名端點，成功後再對新名稱 `PUT /connections/{新名稱}` 其他欄位（`PUT` 本身不改名）。daemon 的拒絕：`409 tunnel_running`（同名通道執行中）、`409 connection_exists`（新名稱已存在）、`400 bad_request`（新名稱不合法，沿用新增的名稱規則）、`404 connection_not_found`；改名被拒時表單不關閉、其他設定不送出，並以中文說明原因。改名成功但 `PUT` 失敗時，表單說明「名稱已改為 X，其他設定未儲存」，標題與後續儲存都改用新名稱，不會再改名一次。Desktop 的通道清單中該連線有通道執行中（connecting／connected／reconnecting，與 daemon 判斷相同）時，名稱欄位停用並說明「通道執行中無法改名，請先停止通道」；通道停止後隨清單更新解除。新增連線時名稱照常可填。改名時 Remote 的允許／排除紀錄與 daemon 的停止紀錄、上次 server 由 daemon 一併搬移；Remote 連線 ID 由名稱導出（RM-031），主控台會把改名後的連線視為另一條，主控台本身不能改名（RM-080）。

表單分「公開」「本機服務」「其他選項」三區。公開只有要求的前綴（`app`），留空時由 server 分配隨機前綴（Edge HM-012），公開網址用 http 或 https 也由 server 決定（Edge TP-015），表單不提供選擇。本機服務：位址（預設 127.0.0.1）、埠（必填）、本機服務是否使用 TLS（`service_protocol`）；SNI 與 TLS 驗證只在 https 時顯示。其他選項：`detach`、重啟政策（`restart`）、請求記錄（`inspect`），保留筆數／容量上限只在開啟請求記錄時顯示。表單的每個欄位都填進 `ConnectionRequest`；值為空、false 或 0 的欄位不送（daemon 對「沒有」與「空」一視同仁，套用與 CLI 旗標相同的預設），`service_port` 一律送出。
寫目錄層設定的表單（資料夾頁）另有「自動 port」（`service_auto`，CD-094）與它的子目錄（`service_dir`）、port 範圍
（`service_port_range`，CD-096）；勾選時埠欄停用、送 `service_port: 0`。使用者層不能有自動 port，所以「已存連線」頁與
資料夾裡來自使用者層的連線不提供這個選項。
未加 `--global` 的 CLI 列表可能合併目前目錄的目錄層設定，不作為「已存連線」頁的比對基準。

### 資料夾（目錄層設定）

「資料夾」頁讀寫目錄層設定（CD-090～CD-099），以 daemon API 1.2 的 `dir`／`scope` 做到與「在那個目錄執行 CLI」相同的事。
資料夾清單是 Desktop 自己的偏好：存在 `QALUM_DESKTOP_HOME` 的 `settings.json`（`Folders`，根目錄的絕對路徑；不是絕對
路徑或重複的項目在讀取時丟掉）。清單只有路徑，內容一律向 daemon 要。

版面比照 Docker Desktop 列出 compose 專案的方式（2026-11-30）：一張表，欄位是名稱、伺服器、狀態、操作；每個資料夾一列，
按列首的 ▸ 展開、▾ 收合，展開後在它底下列出「連線」與「伺服器」兩組子列。操作欄是三個固定位置、與「操作」標頭靠左
對齊：第一格是開／停（▶ 綠色、■ 紅色，依狀態只出現一個）或「＋」、「登入」，第三格是「⋯」選單，所以上下列的按鈕對齊。
名稱欄只顯示「上層\資料夾」，完整路徑在提示文字；狀態欄以一個詞說明讀不到的原因（「沒有目錄層設定」「找不到資料夾」），
詳細說明在展開的列下。頁尾說明改放在標題旁的 ⓘ 提示。沒有「重新整理」：這一頁開著時每 3 秒自動重讀。展開狀態跨重讀保留，
新加入的資料夾自動展開。

- 「加入資料夾」：資料夾選擇器選一個目錄 → `GET /local-config?dir=<目錄>`，daemon 往上找（CD-090），Desktop 存它回答的
  `root`（同一個根目錄再加一次只選取它）。`404 local_config_not_found` 時確認視窗顯示選的目錄與要建立的檔案完整路徑
  （`<目錄>/.qalum/config`），同意才 `POST /local-config {dir}`（同 `qalum config init`，不帶連線與 server）。
- 資料夾列的「⋯」：「在檔案總管中顯示」（顯示目錄層設定檔，只在 daemon 找到它時可按）、「從清單移除」。「從清單移除」
  只改 Desktop 的清單；目錄層設定檔與執行中的通道都不動。連線子列的「⋯」是編輯、刪除；伺服器子列的「⋯」是「設為這個資料夾
  的伺服器」（目前不是時）、編輯、刪除。
- 連線子列顯示它是否在執行：daemon 的通道中同名、不屬於連線組，目錄層的連線還要 `scope=local` 且 `dir` 是這個根目錄（從別的
  資料夾開的同名通道不算），使用者層的連線是 `scope` 不為 `local` 的。執行中顯示狀態與公開網址（點了以瀏覽器開啟）、■ 以
  `DELETE /tunnels/{name}` 停止；沒有執行時顯示 ▶。
- 每個資料夾顯示 `GET /connections?dir=<根目錄>`、`GET /servers?dir=<根目錄>` 的合併結果（CD-091），每列標出來源
  （`source`：`user` 顯示「使用者層」，否則顯示「目錄層」、提示文字是檔案路徑），以及合併後的目前 server。根目錄不見了
  （`local_config_not_found`）或目錄不存在（`bad_request`）時，該資料夾顯示原因，可從清單移除或重新加入。
- 寫入照來源決定：新增的連線與 server 寫目錄層（`scope=local`）；編輯、改名、刪除時，來自目錄層的寫回目錄層
  （`scope=local`），來自使用者層的寫回使用者層（`scope=global`）。「設為這個資料夾的伺服器」是目錄層的 `currentServer`
  （`PUT /current-server?dir=&scope=local`，只在使用者層的 server 由 daemon 把名稱與位址寫進目錄層，CD-093）。
  裝置金鑰與個人設定（CD-091）只在使用者層，Desktop 從不寫進目錄層；新增目錄層 server 的表單不提供「新增後立即登入」。
- 目錄層 server 沒有核准的金鑰時列上有「登入」：使用者層有同名同址的 server 就以名稱登入，否則以位址加名稱
  （`POST /logins {server: <位址>, name}`，成功後 daemon 存進使用者層，CD-092）。
- 「連線」：`POST /connections/{name}/connect?dir=<根目錄>`（detached，不帶 `server`：用合併後的目前 server）。daemon
  合併、換算 server 名稱（CD-092）、找自動 port（CD-095）。`409 auto_port_ambiguous` 時選擇視窗列出每個候選的 port、位址、
  PID、行程與工作目錄，選定後帶 `pid` 再送一次；取消就不開。`401 not_logged_in` 時開登入視窗（`APIError.server` 有名稱與
  位址時用它，否則用資料夾的目前 server）。

| 操作 | daemon API | 對應 CLI（在根目錄執行） |
|---|---|---|
| 找目錄層 | `GET /local-config?dir=` | — |
| 建立目錄層 | `POST /local-config {dir}` | `config init` |
| 列出連線／server | `GET /connections?dir=`、`GET /servers?dir=`（每列 `source`） | `config connection list`、`config server list`（`--json`） |
| 讀一條連線 | `GET /connections/{name}?dir=&scope=` | — |
| 新增連線／server | `POST /connections?dir=&scope=local`、`POST /servers?dir=&scope=local` | `config connection add --local`、`config server add --local` |
| 編輯 | `PUT /connections/{name}?dir=&scope=`、`PATCH /servers/{name}?dir=&scope=` | `config … modify`（`--local` 或 `--global`） |
| 改名 | `POST /connections/{name}/rename?dir=&scope=` | `config connection rename`（`--local` 或 `--global`） |
| 刪除 | `DELETE /connections/{name}?dir=&scope=`、`DELETE /servers/{name}?dir=&scope=` | `config … remove`（`--local` 或 `--global`） |
| 這個資料夾的 server | `PUT /current-server?dir=&scope=local` | `config server use --local` |
| 開連線 | `POST /connections/{name}/connect?dir=`（`pid` 回答多候選） | `connect <name>` |

### 連線組

「連線組」頁比照 Portainer 的 stacks：daemon 登記與執行連線組（ST-010～ST-023），Desktop 加入、列出、開啟、關閉與移除。
compose plugin（`qalum compose up`）開過的連線組也自動在清單裡。

版面與資料夾頁相同（2026-11-30，比照 Docker Desktop 的 compose 專案）：一張表，每個連線組一列，▸ 展開它的連線子列。連線組列
的操作欄：第一格是開／關（有連線在執行時 ■ 關閉，否則 ▶ 開啟）、第二格是 ▾（檔案有 profile 時：勾選 profile 再「以勾選的
profile 開啟」）、第三格是「⋯」選單。名稱欄只顯示「目錄\compose 檔名」，完整路徑在提示文字；伺服器欄是檔案的 `currentServer`，
沒有時顯示「預設」。沒有「重新整理」：清單隨 daemon 事件更新。頁尾說明改放在標題旁的 ⓘ 提示。新加入的連線組自動展開。

- 「＋ 加入」：檔案選擇器選 compose 檔（篩選 `qalum-compose.yaml`，也可選其他 `.yaml`）→ `POST /stacks {file}`。daemon 的
  拒絕以中文說明並附原文：`stack_exists`（同名的連線組已由另一個檔案登記，請在 compose 檔寫不同的 `name`）、`stack_invalid`
  （檔案哪裡有問題）、`stack_file_not_found`。
- 清單：`GET /stacks`，在每次重新整理、通道事件與 `config`／`stacks` 事件時重新列出。每個連線組顯示名稱、compose 檔完整路徑、
  `error`（檔案不見或不合法，ST-011；仍可移除）、檔案的 `currentServer`，以及各連線的短名稱、狀態（`closed` 顯示「未開啟」）、
  公開網址、profile；完整通道名稱（`tunnel_name`）放在提示文字。
- 「開啟」（up）：`POST /stacks/{name}/up`，一律 detached（Desktop 結束後通道仍由 daemon 持有，ST-022）；勾選的 profile 送
  `profiles`（選擇跨重新整理保留）。`409 auto_port_ambiguous` 帶 `connection` 與 `candidates`：同資料夾的選擇視窗，選定後
  `pids` 帶上那條連線的 PID 再送一次。`401 not_logged_in` 開登入視窗（`APIError.server` 的名稱與位址，沒有時用檔案的
  `currentServer` 或預設 server）。其他錯誤帶 `connection` 時說明是哪一條沒開成、後面的沒開、已開的保留（ST-021）。
- 「關閉」（down）：`POST /stacks/{name}/down`。沒有連線在執行、但有孤兒通道或檔案讀不到時，■ 不出現，「關閉」在「⋯」選單裡。
- 連線子列：執行中的 ■ 以 `DELETE /tunnels/{tunnel_name}` 停止；沒有執行的 ▶ 以 `POST /stacks/{name}/up {connections: [<連線>]}`
  單獨開啟它（有 profile 也開，相依的連線一起開，ST-005）。
- 「移除」：確認視窗說明會先關閉通道再取消登記、compose 檔不會被修改或刪除，同意才 `DELETE /stacks/{name}`（ST-012）。
- 找 compose 檔：「⋯」選單的「複製路徑」與「在檔案總管中顯示」（完整路徑在名稱欄的提示文字）——Windows `explorer /select,"<檔案>"`、
  macOS `open -R <檔案>`、Linux 以 `xdg-open` 開所在目錄（沒有共通的選取檔案方式）。只在檔案存在時可按；不存在時選單項目停用、
  提示說明檔案可能被移走，按下時再檢查一次。絕不以預設程式開啟 compose 檔。啟動檔案管理員只在 `PlatformServices.cs`，
  只接受存在的絕對路徑（不含控制字元與引號）。
- Remote 不處理連線組（ST-031）：這一頁沒有任何 Remote 操作。

| 操作 | daemon API |
|---|---|
| 列出 | `GET /stacks` |
| 加入 | `POST /stacks {file}` |
| 開啟 | `POST /stacks/{name}/up {profiles, pids, detach: true}` |
| 開啟一條連線 | `POST /stacks/{name}/up {connections: [<連線>], detach: true}` |
| 關閉 | `POST /stacks/{name}/down` |
| 停止一條連線 | `DELETE /tunnels/{tunnel_name}` |
| 移除 | `DELETE /stacks/{name}` |

### Server

| 操作 | daemon API | 對應 CLI |
|---|---|---|
| 列出 | `GET /servers` | `config server list --global` |
| 新增 | `POST /servers` `{name, host}` | `config server add --global` |
| 修改位址 | `PATCH /servers/{name}` `{host}` | `config server modify --global` |
| 移除（不動金鑰） | `DELETE /servers/{name}` | `config server remove --global` |
| 設為預設 | `PUT /current-server` `{server}` | `config server use --global` |

錯誤沿用規格：`400 bad_request`、`404 server_not_found`、`409 server_exists`／`server_host_taken`。

### 登入與裝置金鑰

`POST /logins` 由 daemon 執行 device login，Desktop 只顯示 `approve` 的網址／QR，
以 `POST /logins/{id}/answer` 回傳 `question` 所需的確認碼或 server 名稱；取消會結束串流或呼叫 `DELETE /logins/{id}`。
Desktop 只登入已存的 server（`Server` 是名稱，不帶 `Name`）：新 server 先經「＋ 新增伺服器」存下，勾選「新增後立即登入」時接著登入。伺服器頁每列依狀態只顯示一個主要動作（尚未登入：登入；等待核准、金鑰無法使用：重新登入；已核准：無），其餘動作收在「⋯」選單，只列適用項目。重新登入沿用同一個登入串流；切換帳號／換新金鑰時傳入 `LoginRequest.NewKey=true`。

`GET /credentials` 回傳使用者層已存 server 的公開 metadata：`server`、`host`、`stored`、
`state`（none／pending／approved／invalid），以及適用時的裝置金鑰種類、key id、SHA256 指紋、帳號與問題描述。
回應不含私鑰、token 或可用來冒充裝置的秘密；Desktop 不掃描金鑰目錄。

登出使用 `DELETE /credentials/{server}`（無 body，200 `CredentialLogoutResult`），只操作指定 server，
回應區分本機移除、server 撤銷與 server clear 的結果；本機移除成功而遠端撤銷失敗時保留警告，
不把部分成功呈現成完整成功。未知 server 回 404；同一 server 正在登入或配對時回 409 `credential_busy`。
頁面頂部對目前選取的 server 提供明確登出入口，確認與結果訊息都標示該 server。
金鑰的取用、建立、撤銷與刪除都留在 daemon；帳號角色與 server API key 管理仍在主控台。

### 請求檢視與外部瀏覽器

請求檢視使用 `POST /inspector/sessions` 的一次性 `login` 連結，以系統瀏覽器開啟既有檢視頁，
保留既有一次性連結與 session 防護；重播在該檢視頁進行。主控台連結由 server 的 HTTP(S) host 組成（`<host>/console/`）：
側欄「開啟 Console」一律用預設 server（`config server use`；沒有預設時切到伺服器頁），伺服器頁「⋯」的「開啟主控台」
用該列的 server。已存連線頁「連線使用的伺服器」下拉選單跟著預設走：預設改變（Desktop 設為預設，或 CLI 改了而收到
`config/changed/servers` 事件）時切到新預設；手動選擇只作用於當下的連線，不改預設，預設改變或該 server 被移除時回到預設。
系統匣快速連線一律經預設 server（2026-11-28 V6：原本都用下拉選單的選擇，改了預設仍開舊的 server）；
啟動外部 URL 前驗證 scheme，不接受 shell 指令或自訂 executable。

### Remote

Remote 狀態、開關、配對與連線許可全部透過 daemon 端點；Desktop 不讀寫 `remote.json`、Remote 私鑰或 server 資料庫。
配對由裝置發起、經使用者核准；金鑰的產生、保存與 server 簽章驗證都在 daemon 內。

| 操作 | daemon API |
|---|---|
| 取得各 server 的 Remote 狀態與管理連線開關 | `GET /remote`（每列 `manage_connections`） |
| 啟用／停用某個 server 的 Remote | `PUT /remote/{server}` `{enabled}`；已知管理連線開關時一併送出原值 |
| 切換管理連線開關 | `PUT /remote/{server}` `{enabled, manage_connections}` |
| 配對裝置 | `POST /remote/{server}/pairings`，NDJSON 核准網址／代碼、完成或錯誤 |
| 取得使用者層連線許可 | `GET /remote/{server}/connections` |
| 允許／排除指定連線 | `PUT /remote/{server}/connections/{name}` `{allowed}` |

管理連線開關（`manage_connections`，RM-080～RM-082）決定 server 能否從主控台新增、修改、刪除這台電腦的使用者層連線，
預設關閉；只有 daemon 回報這個欄位時才顯示「允許遠端管理連線」開關。遠端新增或修改的連線只能指向本機回送位址，
且帳號需要 server 權限 `remote:configure`，兩者都由 daemon 與 server 把關，Desktop 只切換開關。

頁面比照伺服器頁（2026-11-28 V9）：上方清單、下方所選 server 的詳細資料。

- 清單每列只有摘要：名稱、網址、狀態標籤（`connected` 已連線、`connecting` 連線中、`retrying` 重新連線中；其他狀態依
  `paired` 為已停用或尚未配對），有 `last_error` 時再一行中文摘要。列上沒有按鈕或開關。
- 詳細資料：「Remote」開關（`enabled`；未配對且未啟用時停用）、「允許遠端管理連線」開關（`manage_connections`）、
  「配對這台電腦」（只在 `paired` 為 false 時出現）、狀態、裝置 ID、最後錯誤（中文說明，daemon 原文收在可展開的「詳細」）、
  「可操作的已存連線」表格（連線名稱、目標、「允許」開關；`available` 為 false 的連線開關停用並列出 `reason`）。
  切換到另一台 server 時詳細資料捲回頂端。
- 開關切換沿用原本的確認文字（啟用／停用 Remote、允許／停止遠端管理連線、排除連線；允許連線不需確認）。開關先顯示使用者
  要求的值；使用者取消、daemon 回錯（原因顯示在頁首錯誤列）或 Desktop 忙碌時，回到 daemon 最後回報的值；daemon 接受時以
  回應更新該列，再重新整理。「允許」開關記得自己所屬的 server，改的是該 server 底下的那一條連線。
- 最後錯誤的說明依 daemon 回報的 `last_error`（英文，Go 的錯誤文字）辨識：`the server refused the Remote channel (NNN …)`
  → server 拒絕（401／403：帳號權限或 Remote 政策；5xx：server 錯誤；其他 4xx），連線被拒、逾時、連線中斷、`EOF`、
  `the Remote channel closed` → 連不到 server，`no such host`、`network is unreachable` → 這台電腦可能離線，
  `revoked this pairing` → 配對被撤銷，`is not paired with`／`not_paired` → 尚未配對；其他一律「無法連上 Remote」。
  辨識只決定說明文字，原文一律保留在「詳細」。
- 鍵盤與無障礙名稱沿用伺服器頁做法：開關可用 Tab 移到、Space 切換；名稱為「<server> 的 Remote」「允許 <server>
  遠端管理連線」「允許 <server> 遠端操作 <連線>」「配對這台電腦與 <server>」，「詳細」為「最後錯誤的詳細內容」。

配對畫面顯示 daemon 回傳的核准網址與代碼；取消會關閉配對串流。連線許可列同時呈現
`allowed` 與 `available`，讓使用者區分本機允許狀態和連線目前是否可供該 server 操作。
使用者層連線預設遵循既有 Remote 規則，可針對 server 排除或重新允許。目錄層設定連線的允許（`remote allow --local`，
API 1.2 的 `GET|PUT /remote/{server}/connections?dir=&scope=local`）這一版的 Desktop 不提供，仍由 CLI 處理；連線組不進
Remote（ST-031）。Remote 關閉會終止該 server 遠端開啟的通道；本機／CLI 自行開啟的通道依 daemon 原有語意保留。
server 的 Remote 使用資格、帳號與角色管理仍由主控台負責。

### 診斷

設定頁的「執行診斷」呼叫 `GET /diagnostics`，顯示 `[{check, status, message}]`：與 `qalum doctor --json`
同形狀，只含 daemon 端能做的檢查（`config_home`、`state_file`、`server:<名稱>`、`secret:<名稱>`、`daemon`、
固定埠的 `connection:<名稱>`）。訊息固定英文。

### 設定頁、通知與系統匣

設定頁顯示 daemon 回報的設定目錄、daemon PID、端點、Desktop 與 daemon 版本、PATH 上找到的 CLI 路徑，
讓使用者核對 Desktop 與終端機是否在相同來源。

Desktop 的偏好設定（語言、外觀、通知、系統匣、資料夾清單）與 daemon 的設定分開保存。登入電腦時自動啟動 Desktop 預設關閉，
只有使用者切換開關才註冊／移除 OS 登入項目：Windows 使用使用者層啟動登錄、
Linux 使用 XDG autostart desktop entry、macOS 使用使用者 LaunchAgent。
這是 Desktop 的登入啟動，不是 daemon 的開機啟動（後者屬安裝程式）。

通道狀態變化可發送原生平台通知，通知失敗不影響通道。系統匣顯示 daemon 狀態、
開啟主視窗、已存連線快速 connect／執行中通道 disconnect、啟動 daemon（DT-070，daemon 沒有在執行時）、停止 daemon
及結束 Desktop。
沒有支援系統匣的桌面環境時，仍以主視窗完成操作。

## 打包與安裝

Desktop 建置只產生單一執行檔：六 RID 皆 self-contained、`PublishSingleFile`、`IncludeNativeLibrariesForSelfExtract`、
非 NativeAOT，使用者不需另外安裝 .NET；不建置、不複製 CLI。`desktop/scripts/package.py` 只打包 Desktop，套件名稱
`qalum-desktop-<版本>-<平台>.zip|.tar.gz`，平台與 release 的其他附件相同（`windows|linux|darwin`-`x64|arm64`）：
Windows `.zip` 內 `qalum-desktop.exe`；Linux `.tar.gz` 內 `qalum-desktop`（0755）；macOS `.tar.gz` 內
`Qalum Desktop.app/Contents/{MacOS/qalum-desktop, Info.plist}`（`CFBundleExecutable` 為 `qalum-desktop`）。
publish 目錄有 `.pdb` 以外的其他檔案時失敗。

開發慣例：每個 plugin 的建置把 `qalum-<名稱>(.exe)` 輸出到儲存庫的 `bin/cli-plugins/`，和 `bin/qalum(.exe)` 並列，
`bin/qalum desktop` 就找到它。`desktop/scripts/publish-plugin.ps1` 把本機 RID 的單一執行檔 publish 後複製到
`bin/cli-plugins/qalum-desktop(.exe)`（`-Destination`、`-Runtime` 可改）。

tag 觸發的 release pipeline 在 Go 測試通過後跑 Desktop 單元測試、publish 六個 RID，再以
`package.py --output .release/files` 把套件和 CLI、server 執行檔放在一起，寫進同一份 `SHA256SUMS`，附在 GitHub release。

安裝只有一套：qalum 安裝腳本 `scripts/qalum-installer.ps1`（Windows）、`scripts/qalum-installer.sh`
（Linux、macOS）。第一版是腳本（不做 MSI、DMG、deb／rpm、簽章、公證、自動更新）。用法見 `docs/cli/README.md`〈安裝腳本〉。

- CLI 一定安裝或升級（GitHub release、`SHA256SUMS`、原地升級保留舊檔、PATH、`completion install`），
  之後執行 `qalum daemon autostart enable`。Windows 單一使用者安裝沒有系統管理員權限時會失敗：腳本明確回報，
  印出需以系統管理員執行的確切指令，不中斷其他步驟。Linux lingering、macOS 的 root 步驟照 qalum 印出的指令執行。
  CLI 不放進 Desktop 目錄。
- plugin 以腳本內一張目錄表描述（名稱、說明、各平台 release 附件名、安裝位置、安裝與解除安裝方式），目前只有
  `desktop`。選擇用 `-Plugins`／`--plugins`、`-NoPlugins`／`--no-plugins`；都沒給時依 CLI 的 CD-030 判斷能不能互動：
  能互動出編號選單（已安裝者預先勾選），不能互動依 CD-031 以 exit 2 說明缺什麼並附範例，不套預設。
- 所有下載（CLI 與選的 plugin 套件）都通過 `SHA256SUMS` 驗證後才開始安裝。
- Desktop 是 CLI plugin，隨 CLI 安裝在 `<CLI 安裝目錄>/cli-plugins/qalum-desktop(.exe)`（CLI 經 symlink 找到時是
  實際檔案所在目錄；需要時和 CLI 一樣用 `sudo`），`qalum desktop` 由此找到它（2026-11-28 取代 D10 的獨立目錄）。
  Windows：開始功能表捷徑指向它；HKCU 解除安裝項目 `QalumDesktop`（`InstallLocation` 為 `cli-plugins`）執行複製到
  CLI 目錄的安裝腳本 `-Uninstall desktop`（`cli-plugins` 只放 plugin）。Linux：`.desktop` launcher
  （`${XDG_DATA_HOME:-~/.local/share}/applications`）指向它；launcher 是每使用者的，所以以 root 執行時拒絕。macOS：
  `.app` 留在 `/Applications/Qalum Desktop.app`（Finder、Launchpad、Spotlight 找應用程式的位置），`cli-plugins` 內放
  指向 `Contents/MacOS/qalum-desktop` 的 symlink。Desktop 從安裝位置執行中時，安裝與解除安裝都拒絕並說明；
  解除安裝只刪安裝程式放的檔案（macOS 的 symlink 要指向這個 bundle），`cli-plugins` 空了才刪。
- 解除安裝：`-Uninstall`／`--uninstall <plugin…>` 只移除列出的 plugin；沒列時同上的互動規則。`-All`／`--all` 連 CLI
  一起移除（停用開機啟動、停止 daemon、移除 Tab 補全與 CLI），能互動時先確認，不能互動又沒有 `-Force`／`--force`
  時依 CD-032 拒絕。設定目錄永不刪除。

Desktop 在 Drone 上只跑在 tag 觸發的 release pipeline（`docs/RELEASING.md`「發版完全由 git tag 驅動」，沒有分支 push
或 pull request 觸發的 pipeline）：`desktop binaries` 跑 .NET 單元測試（不設 `QALUM_DESKTOP_TEST_CLI`，啟動真實
daemon 的 `RealDaemonTests` 略過）與單一執行檔 publish，`desktop release files` 把 Desktop 應用程式打成 release 附件（Windows `.zip`、Linux 與 macOS `.tar.gz`）。macOS 簽章與公證需要 Mac 與 Apple Developer 資源；目前執行狀態記為未驗證。

## 驗證與來源

`dotnet test desktop/Qalum.Desktop.slnx` 包含 API、headless UI 與平台測試。真實 daemon 整合測試以
`QALUM_DESKTOP_TEST_CLI` 指定 repo 建出的 CLI：只有測試工具用它在獨立設定目錄啟動並清理測試用 daemon，
Desktop 程式本身不使用。本機 daemon、Windows GUI、SDK 容器、WSLg 及實際 server login 的結果另外記錄；
不以 mock／headless 測試代替實際平台測試。每輪整合後清理工作專用 scratch daemon／server，
不停止既有的使用者程序。

- [Avalonia 12.1.x 套件版本](https://www.nuget.org/packages/Avalonia/12.1.6)
- [Avalonia macOS 部署](https://docs.avaloniaui.net/docs/deployment/macos)
- [Avalonia 系統匣](https://docs.avaloniaui.net/controls/navigation/trayicon)
- [Avalonia Headless xUnit](https://docs.avaloniaui.net/docs/concepts/headless/headless-xunit)
