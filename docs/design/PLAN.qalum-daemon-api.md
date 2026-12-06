# PLAN — qalum 協定改版：daemon API（IPC 改成 REST）＋通道協定版本協商

**狀態：** 規劃完成，**尚未開工**（2026-11-12；2026-11-13 加入通道協定的 P1、P2 與 connect 生命週期 M6；
2026-11-13 再補：為之後的獨立外掛 client，把開通道時的憑證改成由 daemon 取用已存的，併入 M4，見 §3.11）。
排程見 [`ROADMAP.md`](../../ROADMAP.md) 0.7.0。
**相關：** `DESIGN.qalum-cli.md` §5（daemon）、§15（inspect）、CD-070（`pkg/protocol`）·
[`PLAN.qalum-desktop.md`](PLAN.qalum-desktop.md)（這份計畫要服務的第一個新 client）

外掛提交權限申請後，使用者如何在終端逐項核准、拒絕或撤銷，見[外掛授權草稿的 CLI 審核預想操作](PLAN.qalum-plugin-authorization.md#cli-審核預想操作)。

這份文件是執行計畫，不是規格。規格的改動列在 §6，實作時和程式碼一起進同一個 commit。

---

## 1. 目的

為桌面版和之後其他的 client 提供一套穩定、有版本、有規格的本機 API。做法比照 Docker Engine API：
傳輸照樣走同一條只有擁有者能存取的 IPC，上面跑的協定改成 REST。

這套 API 要服務的 client：
- CLI（`qalum`）。
- 桌面版（C#，見 `PLAN.qalum-desktop.md`）。
- **獨立外掛 client**：`qalum-compose` 是 Qalum 後續自行開發及發佈的官方外掛，用一份 compose 檔描述多條通道。Docker 的外掛是
  獨立的 binary，檔名以 `docker-` 為前綴；`docker` 在 `~/.docker/cli-plugins` 等目錄找到它之後，把原始參數整個轉交
  （`cli-plugins/manager/manager.go` 的 `PluginRunCommand` 以 `os.Args[1:]` 執行外掛），外掛自己連 Engine API。
  對應到 qalum，外掛就是 daemon 的第二個獨立 client，和 CLI 沒有共用的行程、環境與工作目錄。
  它帶來的要求：**client 不該自己解析憑證**。CLI 解析憑證的邏輯（`resolveCredential`）牽涉 device key 的存放位置與
  未核准金鑰的判斷，外掛若照做就得複製一份；憑證解析應該留在 daemon 一邊（§3.11）。外掛本身不在這份計畫內（§7）。

現況：
- IPC 是逐行 JSON，共 10 個 op（`internal/cli/daemon/ipc.go`）。
- CLI 和 daemon 是同一個 binary，沒有版本協商：見 `ipc.go:20` 的註解、`spawn.go:15`，以及 DESIGN §5.3。
- 雖然沒有正式機制，CLI 和 daemon 的版本落差其實已經存在：`TunnelInfo.Credential`、`AcceptRandom` 的註解，都在
  處理「升級前啟動的 daemon 沒有這個欄位」的情況。

CLI 和 server 之間的通道協定也有同樣的問題：兩端在交握時檢查版本是否完全相同，不同就拒絕（`pkg/protocol/wire.go:237`，
`ProtocolVersion = 2`）。照這個規則，之後任何協定擴充，例如 binary 訊框、新的通道類型，都會變成「CLI 與 server 必須
一起升級」的破壞性變更。為之後的擴充做準備，這份計畫也把通道協定改成可以協商版本（§3.9）。

## 2. 已定案的決定（2026-11-12、2026-11-13 討論）

| 項目 | 決定 |
|---|---|
| 協定 | REST over IPC，比照 Docker Engine API |
| 傳輸 | 不變：Windows 用 owner-only DACL 的 named pipe，Unix 用 `0600` 的 socket（CD-012） |
| CLI | 也改用這套 API；逐行 JSON 協定整個移除（升級過渡用的 `stop` 除外，它在 0.8.0 移除） |
| 範圍 | 除了把現有的 op 換成端點，也包括桌面版需要的新端點：`/events`、`daemon start`、依名稱連線、由 daemon 負責的登入；再加上 connect 生命週期（M6），以及通道協定的版本協商與訊框（P1、P2） |
| 獨立外掛 client | 這套 API 的 client 包括之後的 `qalum-compose`。因此 `POST /tunnels` 的憑證改成二選一：預設由 daemon 取用已存的 device key，client 只給 server 名稱；要用 API key 的 client 自己帶 token。CLI 也走同一條路；回應與事件不含任何秘密（§3.11） |
| 通道協定 | 改成版本協商：交握時交換雙方支援的版本範圍，取雙方都支援的最高版本（§3.9） |
| 通道訊框 | 依吞吐量量測結果決定要不要換成 binary 訊框；要換，binary 訊框就是一個可以協商的新版本（§3.9） |
| connect 生命週期 | 比照 Docker container 的生命週期：連線可以設定隨開機啟動，開機時就啟動、不需要先登入；server 主動切斷（console 關閉、撤銷、停權）不重連；server 重啟或升級時重連（§3.10） |
| 升級過渡 | 過渡版的新 CLI 偵測到舊協定的 daemon 時，只用舊協定送 `stop`，讓 `daemon restart` 照常可用；下一個 minor 版本移除（0.8.0 已移除，見 §3.8） |
| 登入 | 由 daemon 負責（比照 Tailscale 的 LocalAPI `login-interactive`）。不採用 `login --json`：login 是一段要求使用者輸入的雙向對話，而且牽涉私鑰 |
| 啟動 | 新增 `qalum daemon start`。它是明確的指令，符合 CD-015 第二段「The prohibition is on *implicit* starts」，CD-015 不用修訂 |
| 閒置關閉 | 有 `/events` 訂閱連線時，暫停 CD-013 的倒數 |
| 不採用 | 把 Go 編成 c-shared 給 C# 呼叫：Linux 上 .NET 載入 Go c-shared 有已知、未解決的 signal 崩潰（golang/go#78883 以 not planned 關閉；dotnet/runtime#110368 仍是 open） |

## 3. 設計

### 3.1 傳輸與 HTTP

- **listener**：沿用 `listenIPC`（`transport_windows.go`、`transport_unix.go`），daemon 在上面跑 `net/http`。
- **client**：用 `http.Client`，自訂 `DialContext` 去呼叫 `dialIPC`。
- **不新增相依**：Go 1.22 起，`ServeMux` 本身就支援 HTTP method 與路徑參數。
- **Host 與來源檢查**：`Host` 固定為一個虛擬主機名（例如 `qalum-daemon`），不符的請求一律拒絕；帶 `Origin` 或
  `Referer` 標頭的請求也拒絕，比照 Tailscale LocalAPI 的 `validHost` 與它對 Origin／Referer 的處理。瀏覽器本來就
  連不到 pipe／socket，這兩項是縱深防禦。
- **活動判定**：每個請求都算活動，沿用 `daemon.go` 裡 `serve` 呼叫 `armIdle` 的語意。
- **多個請求共用連線**：`serve` 註解寫的「一條連線送多個 request」，理由是避免重連時碰上 CD-011 的 stale socket
  與 spawn 競態。改成 HTTP 後由 keep-alive 達到同樣效果。

### 3.2 版本

- **版本號**：API 版本與產品版本分開，從 `1.0` 起算，路徑寫成 `/v1.0/...`。
- **`GET /_ping`**：在標頭回報 `API-Version` 與 `Min-API-Version`。
- **`GET /version`**：回傳 API 版本、支援的最低版本，以及 daemon 的 build 版本（就是現在的 `daemon.Version`）。
- **協商**：client 選用雙方都支援的最高版本。daemon 太舊或太新時，回一個明確的錯誤，指示使用者執行
  `qalum daemon restart`。
- **何時升版**：加欄位不升版；移除欄位或改變語意才升版。這和 Docker 文件說的「The Docker API is
  backward-compatible」同一個原則。

### 3.3 規格與契約測試

- **規格**：`docs/api/qalum-daemon.yaml`（OpenAPI 3.x）是唯一的來源，每個 schema 都附 example。
- **Go 契約測試**（用現有的 `gopkg.in/yaml.v3`，不新增相依）：
  1. mux 註冊的路由和規格裡的路由一對一。
  2. 每個 example 都要能用 `DisallowUnknownFields` 解碼進 Go 型別，再編碼回來，兩邊欄位一致。
- **C# 端**：計畫 2 的 C# client 使用同一批 example。
- **改寫理由說明**：`ipc.go:20` 的註解「there is no second implementation to keep in step, so a schema compiler would
  buy nothing」，以及 DESIGN §5.3 的理由都要改寫，因為現在有第二份實作了。

### 3.4 串流

- **格式**：以下都用 chunked NDJSON：`logs --follow`、`inspect --follow`、`/events`、登入進度，以及 attached 模式
  `connect` 的事件。
- **client 斷線就是取消**：這沿用現有語意。`logs -f` 本來就是「直到 client 掛斷」；attached 通道則是「連線屬於
  這條通道，client 離開時通道就結束」（`daemon.go` 的 `opConnect`／`streamAttached`）。

### 3.5 錯誤

- **形式**：HTTP 狀態碼，body 是 `{error, error_code, exit_code}`。三個欄位的語意沿用 `Response` 的
  `Error`／`ErrorCode`／`ExitCode`（`ipc.go:301`），`error_code` 的值沿用 `ipc.go` 裡的常數。
- **CLI 對外不變**：CLI 的 exit code（CD-036）與 `--json` 輸出都不變。

### 3.6 端點對照

確切的路徑以 M1、M2 寫出的 OpenAPI 為準。

| 現在的 op | 端點 | 備註 |
|---|---|---|
| `status` | `GET /info`；版本資訊在 `GET /version` | `/info` 和 Docker 的同名端點對應 |
| `ps` | `GET /tunnels`、`GET /tunnels/{name}` | |
| `connect` | `POST /tunnels` | body 是通道描述；M2 先照現有的 `TunnelSpec`，M4 把憑證改成 `stored`／`token` 二選一（§3.11）；attached／detached 的語意不變 |
| `disconnect` | `DELETE /tunnels/{name}`；`--all` 對應 `DELETE /tunnels` | |
| `logs` | `GET /tunnels/{name}/logs?follow=` | |
| `inspect` | `GET /tunnels/{name}/exchanges?full=&follow=`、`GET /tunnels/{name}/exchanges/{id}` | |
| `inspect_control` | `PUT /tunnels/{name}/recording`（開或關）、`DELETE /tunnels/{name}/exchanges`（清除） | |
| `replay` | `POST /tunnels/{name}/exchanges/{id}/replay` | body 是 `ReplaySpec` |
| `inspect_web` | `POST /inspector/sessions`（取得一次性連結）、`DELETE /inspector/sessions`（撤銷全部 session） | CD-107 的本機檢視頁本身不變 |
| `stop` | `POST /shutdown` | |
| （新增） | `GET /events` | 狀態變化的串流；訂閱期間暫停閒置倒數 |
| （新增） | `GET /connections`、`POST /connections/{name}/connect` | 依名稱連線：開使用者層已存的連線 |
| （新增） | `GET /servers` | 使用者層的 server 與有沒有已核准的 device key（§3.11） |
| （新增） | `POST /logins`、`POST /logins/{id}/answer`、`DELETE /logins/{id}` | 由 daemon 負責的登入 |

API 1.1（2026-11-28，`Min-API-Version` 仍為 1.0）另加設定、金鑰與診斷端點，與 CLI 命令共用同一份實作：
`POST /servers`、`GET|PATCH|DELETE /servers/{name}`、`PUT /current-server`、`POST /connections`、
`GET|PUT|DELETE /connections/{name}`、`GET /credentials`、`DELETE /credentials/{server}`、`GET /diagnostics`，
以及 `/events` 的 `config`、`credentials`、`remote` 事件（CD-117、CD-127）。確切形狀以規格為準。

### 3.7 新功能

- **`qalum daemon start`**
  - daemon 已經在跑：回報後以 0 結束；否則呼叫 `daemon.Spawn`。
  - `spawn.go:19` 的註解「Only `connect` may call this」要改，因為現在 `daemon restart`（`daemon_cmds.go:216`）也會呼叫它。
- **`daemon status --json`**：daemon 沒在跑時也輸出 `socket`。2026-11-28 起端點的推導規則寫進 API 規格（CD-012），
  其他語言寫的 client（桌面版）依規則自己算出端點，不執行 CLI。
- **`GET /events`**
  - 推送的事件：通道新增、狀態轉換、通道移除、daemon 即將關閉。
  - 有任何訂閱連線時暫停 CD-013 的倒數；最後一條訂閱斷開後重新起算。
  - `daemon status` 要顯示倒數為什麼暫停（CD-014 要求倒數必須看得到）。
- **依名稱連線**
  - 把 `connect_quick.go:57` 的 `resolveConnect` 和 `connect_cmds.go:656` 的 `resolveCredential` 抽成共用套件。
  - 不帶 `dir` 時只解析使用者層的設定；帶 `dir` 時依該目錄的目錄層解析（API 1.2，見 §3.11 的邊界表）。daemon 不用自己的工作目錄。
  - 只用已存的憑證，不讀環境變數。理由見 `TunnelSpec` 的註解：`QALUM_TOKEN` 屬於發出請求那個命令的環境。
  - 上游檢查（`warnUpstreamExposure`、`checkUpstreamListening`）的警告改成以事件回報。
- **由 daemon 負責登入**
  - 把 `login_cmds.go:65` `runLogin` 的流程抽成共用套件，需要使用者輸入的地方抽成介面：顯示網址或 QR、確認碼、新
    server 的名稱。
  - CLI 用終端機實作這個介面，**行為不變**。驗證方式：既有的 login 測試一行都不改、全部通過。
  - daemon 用 `/logins` 的事件串流加上 `answer` 端點來實作這個介面。
  - 私鑰只在 daemon 行程裡產生並寫檔（`keys.Save`），任何回應都不含私鑰；這和 `TunnelSpec` 註解裡「the key never has
    to travel even over a local socket」是同一個原則。
  - 金鑰目錄要和 CLI 用的相同（`deviceKeyDir`）。

### 3.8 升級過渡

- **偵測舊 daemon**：新 CLI 撥號後，如果收到的不是 HTTP 回應，就判定對方是舊協定的 daemon。舊 daemon 收到無法解析
  的請求時會回一行 JSON：`malformed request`（`daemon.go:268`）。
- **對舊 daemon 只做 stop**：只有 `daemon stop`／`daemon restart` 會用舊協定送 `{"op":"stop"}`；其他命令一律明確
  報錯，並提示執行 `qalum daemon restart`。
- **安裝腳本不用改**：兩個安裝腳本最後都會提示「run 'qalum daemon restart'」（`qalum-installer.ps1:422`、
  `qalum-installer.sh:480`），這個做法在過渡版照樣有效。
- **標示**：0.6.0 已經發佈，來不及事先預告（2026-11-13 決定）。0.7.0 的 CHANGELOG 直接把它記成**破壞性**變更，
  寫明升級後要執行 `qalum daemon restart`。影響是：升級之後，在 daemon 重啟之前，新版 CLI 除了
  `stop`／`restart` 以外的命令都會報錯。
- **移除**（0.8.0，已完成）：刪掉用舊協定送 `stop` 的程式（`StopLegacy`）。偵測舊 daemon 的部分保留：遇到舊 daemon 時，
  包括 `daemon stop`／`restart` 在內的所有命令都 exit 1，請使用者自行結束那個 `qalum` 行程；`doctor` 也給同樣的警告
  （CD-115）。這和 0.7.0 CHANGELOG 的預告一致。

### 3.9 通道協定（P1、P2）

現況：client 登記時送出 `proto`，server 檢查是否相等（`internal/server/channel_wire_loop.go:126`）；server 回覆時也
帶 `proto`，client 再檢查一次（`internal/cli/client/tunnel.go:335`）。不相等就以 `protocol mismatch` 關閉，屬於
終止性失敗，不會重連。

**P1 版本協商**

- **做法**：新增一個選填欄位，表示自己最高支援到第幾版；`proto` 本身照舊送出雙方一定都懂的版本。兩端解碼時都
  不拒絕不認識的欄位，所以舊版會忽略新欄位，照第 2 版溝通。

  | 組合 | 結果 |
  |---|---|
  | 新 client ↔ 舊 server | 舊 server 只看到 `proto` 為 2，照第 2 版 |
  | 舊 client ↔ 新 server | 新 server 沒看到新欄位，照第 2 版 |
  | 新 ↔ 新 | 取雙方都支援的最高版本 |
  | 舊 ↔ 舊 | 不變 |

- **新版也要接受範圍**：新版 client 檢查 server 回覆的 `proto` 時，改成檢查「是否在自己支援的範圍內」，不再要求
  完全相同。
- **雙方沒有交集時**：關閉原因要寫出兩邊各自支援的版本範圍，以及要升級哪一邊。
- **寫進規格**：每個 release 支援哪些版本、什麼時候停止支援舊版本，比照 daemon API 的「最低版本」。
- **加入協商本身不能破壞相容性**：用改動前的舊 binary 和新 binary 實測上表的四種組合。

**P2 訊框**

- 依吞吐量量測結果（記在 `docs/qc/`）決定要不要把 JSON＋base64 換成 binary 訊框；`pkg/protocol/wire.go` 有預留
  這條路。吞吐量量測必須在 P2 開工前完成。
- 要換：binary 訊框就是 P1 之上的一個新版本，新舊兩端會協商出共同的版本，不必同時升級。
- 不換：把量測結果和理由寫進規格。

**效果**：0.5.0「通道協定第 2 版，CLI 與 server 必須一起升級」會是最後一次必須同時升級。之後新增的通道類型，例如
TCP／UDP，都能以新版本的方式加入，不會破壞舊 CLI 的 HTTP 通道。

### 3.10 connect 生命週期（M6）

比照 Docker container 的生命週期。Docker 的重啟政策有 `no`、`on-failure`、`always`、`unless-stopped`：`always`
在 Docker daemon 重啟時會把 container 帶回來，手動停止的除外，要等 daemon 重啟；`unless-stopped` 則連 daemon
重啟後都維持停止。

已定案（2026-11-13）：

| 項目 | 決定 |
|---|---|
| 隨開機啟動 | 開機時就啟動，不需要先登入；由使用者明確開啟，並提供移除的指令 |
| server 主動切斷 | 從 console 關閉（`closed_by_owner`，CN-054）、撤銷或停權（`revoked`，ID-035）都不重連。現在的程式已經是這樣（`internal/cli/failure/failure.go`），M6 維持不變 |
| server 重啟或升級 | `shutdown`（SC-005）照常重連；網路斷線也重連；維持現狀 |

提議，待確認：

| 項目 | 提議 |
|---|---|
| 重啟政策 | 已存的連線新增 `restart: no \| always \| unless-stopped`，名稱比照 Docker，用 `config connection add\|modify --restart` 設定。`no` 就是現在的行為；斷線重連照舊，相當於 Docker 的 `on-failure`，已經內建 |
| 被 server 主動切斷後，daemon 下次啟動時 | 比照 Docker：`always` 會再連；`unless-stopped` 維持停止，直到使用者自己 `connect` |

範圍與相依：

- 只限使用者層級、已存的連線，只用已存的憑證，理由和 §3.7 的依名稱連線相同。
- 相依 M3（`daemon start`）、M4（依名稱連線）。

隨開機啟動的做法：

daemon 一律以使用者本人的身分執行，因為 IPC 只允許擁有者連線（CD-012），金鑰也放在使用者的家目錄。以 SYSTEM 或
root 身分執行的話，CLI 會連不上 daemon。

| 平台 | 做法 | 要實測或處理的 |
|---|---|---|
| Linux | systemd user unit，加上 `loginctl enable-linger` | 開啟 linger 是否需要管理員權限 |
| macOS | 放在 `/Library/LaunchDaemons` 的 LaunchDaemon，用 `UserName` 指定使用者；安裝需要管理員權限 | 2026-11-28 起 socket 固定在 `<config home>/run/daemon.sock`（CD-012），與 session 的 `$TMPDIR` 無關，開機項目不必設定任何環境變數；`QALUM_RUNTIME_DIR` 與設定檔的 `runtimeDir` 已移除。目前沒有 Mac，無法實測 |
| Windows | 工作排程器設「開機時」觸發，以使用者身分執行，選「不論使用者是否登入都執行」 | named pipe 的名稱只跟 config home 有關。需要實測：不保存密碼的 S4U 模式能不能讀到使用者目錄下的金鑰、能不能連上外部網路；建立這種工作是否需要管理員權限 |

### 3.11 憑證由 daemon 取用（給獨立外掛 client）

**問題。** 目前的設計撐不起獨立外掛：
1. `POST /tunnels` 的 body 是 `TunnelSpec`（`internal/cli/daemon/ipc.go:67`），裡面有 `token`、`device_key_id`、
   `key_dir`，也就是 client 要先解析設定與憑證。`resolveCredential`（`internal/cli/commands/connect_cmds.go:656`）
   會先看 `QALUM_TOKEN`，再找已核准的 device key，並區分「金鑰存在但未核准」與「沒有憑證」。外掛照做就得複製這些。
2. `/connections/{name}/connect`（§3.7）只認使用者層已存的連線；compose 檔裡定義的通道不在其中。

**做法：改 `POST /tunnels` 本身，不另開端點。** body 仍是通道描述，憑證改成明確二選一的 `credential`：

| `credential.kind` | client 給什麼 | daemon 做什麼 |
|---|---|---|
| `stored`（沒給 `credential` 時的預設） | 只給 `server` 名稱 | 查使用者層設定取得位址，取用已存、已核准的 device key |
| `token` | `token` 與 `server_host` | 照 client 給的用，不查設定、不讀自己的環境 |

- **`device_key_id`、`key_dir` 從 API 拿掉。** daemon 和連得上它的 client 屬於同一個 config home：socket 名稱由 config
  home 算出（`internal/cli/daemon/daemon.go:95` 的 `SocketScope`），金鑰目錄是 config home 底下的 `keys`
  （`internal/cli/commands/login_cmds.go:563` 的 `deviceKeyDir`），所以 daemon 自己算得出金鑰目錄。`TunnelSpec.KeyDir`
  的註解提到測試或 service manager 可能搬動 config home，這種情況下兩邊是否仍一致，**需要在 M4 實測**。
- **CLI 也走同一條路。** 環境有 `QALUM_TOKEN` 時送 `token`，否則送 `stored`。環境優先於已存金鑰的順序不變
  （`resolveCredential` 的註解、AUTH-095）。這樣 device key 的解析只有 daemon 一份實作，而且每天被 CLI 用到，不會有一條
  只有外掛才走的路徑。
- **外掛可以用 API key。** 外掛自己的環境有 `QALUM_TOKEN` 就自己帶：外掛就是「發出請求的那個命令」，符合 `TunnelSpec`
  註解的原則（`ipc.go:62-66`）。CI 通常沒有 device key、只有 API key，這是 compose 能在 CI 使用的前提。
- **`auto` 連接埠不受限制。** `POST /tunnels` 的 `AutoSpec` 照舊由 client 提供目錄與範圍；依名稱開啟（`connect?dir=`）時由
  daemon 依目錄層解析（API 1.2）。
- **回應與事件不含秘密。** `token` 只進不出；`GET /tunnels` 的憑證資訊只回種類（`device_key`／`token`，`ipc.go:122-125`
  的常數），不回內容。
- **`/connections/{name}/connect`** 是這個端點的特例：daemon 把已存連線填成同一個 body，憑證用 `stored`，之後走同一條路。
- **`GET /servers`**：列出使用者層的 server（名稱、位址、有沒有已核准的 device key），不回憑證內容。桌面版的登入與連線畫面、
  外掛開通道前的檢查都用得到，和 M4 一起做。

**不採用：另開 `POST /servers/{server}/tunnels`，請求 schema 不含任何憑證欄位。**

- 會有兩條平行的開通道路徑，CLI 走一條、外掛走另一條。
- 外掛不能用 API key，CI 用不了 compose。
- 「請求不能帶秘密」不是安全性質：外掛和 CLI 以同一個使用者執行，讀得到同樣的檔案與環境。真正要保證的是回應、事件與 log
  不外洩秘密，兩種做法都一樣要用測試斷言。

**邊界。**

| 項目 | 處理 |
|---|---|
| `QALUM_TOKEN` | daemon 不讀自己的環境（理由見 `TunnelSpec` 註解：daemon 由先到的那個命令啟動，讀它的環境會給通道錯的憑證，或沒有憑證）。要用 API key 的 client 自己讀環境，以 `credential.kind: token` 送出 |
| 依目錄決定的東西 | 目錄層設定（CD-090～093）與 `auto` 連接埠（CD-094～098）都依目錄決定。2026-11-30 起（API 1.2）：client 用 `dir`（絕對路徑，往上找的起點）指出目錄，daemon 用和 CLI 同一份程式（`internal/cli/config` 的 `LoadEffectiveAt`、`OpenTarget`、`LoadForList`，`internal/cli/localport`）往上找、合併（CD-091）、檢查外來輸入（CD-092）、決定寫入哪一份（CD-093）、偵測自動 port（CD-095）。daemon 不用自己的工作目錄，也不猜；沒帶 `dir` 時只讀寫使用者層，同 1.1。`connect <已存名稱>` 因此改走 `POST /connections/{name}/connect?dir=`；快速啟動與 `QALUM_TOKEN` 的 API key 仍由 client 解析成具體值，以 `POST /tunnels` 送出。原本「一律由 client 解析成具體值再給」的做法讓每個 client（Desktop、compose plugin）都要重寫一份目錄層解析，已取代 |
| `stored` 而 server 名稱不在使用者層 | 回 404，`error_code` 為新增的 `server_not_found`，訊息寫出使用者層的 server 名單，並提示要先 `qalum login <名稱>`（CD-092 第三點：登入成功後才存進使用者層）。exit code 沿用 CD-036 的 usage error（2） |
| `stored` 而只有未核准的金鑰 | 報「尚未完成登入」，不提示設定 `QALUM_TOKEN`（沿用 `resolveCredential` 現有的區分）；exit code 沿用 `AuthFailed`（3） |
| 通道名稱衝突 | 沿用現有的同名通道處理（CD-086），不新增語意 |
| 上游檢查警告 | `warnUpstreamExposure`、`checkUpstreamListening` 改成事件回報（同 §3.7） |

**和 M2 的順序。** M2 先把 `connect` 照現有的 `TunnelSpec` 搬成 `POST /tunnels`，M4 再改 body。兩者都在 0.7.0 發佈之前，
API 版本從發佈那一刻才開始計算相容性（§3.2），所以不算破壞性變更。

## 4. 里程碑

這些里程碑都排在 0.7.0（見 ROADMAP）。過渡程式碼的移除排在 0.8.0。

| 里程碑 | 內容 | 風險 | 完成條件 |
|---|---|---|---|
| M1 骨架 | HTTP over IPC、Host／Origin 檢查、`/_ping`、`/version`、`/info`、OpenAPI 初版、CLI 端的版本協商；先讓 `ps` 走新協定 | 中 | 用實際的 binary，在 Windows（named pipe）和 Linux 容器（unix socket）上，`qalum ps` 和 `ps --json` 的結果與改動前相同；契約測試通過 |
| M2 全部換成端點 | 其餘 op 全部換成端點；移除逐行 JSON 的分派程式；加上過渡用的舊協定 `stop`；改寫 DESIGN §5 | 中；升級時屬破壞性 | `ps`／`connect`／`logs`／`inspect`／`replay`／`daemon` 既有的測試全部通過；用改動前的舊 binary 啟動 daemon 並開一條通道，再用新 CLI 執行 `daemon restart`，實測成功 |
| M3 daemon 生命週期 | `daemon start`、`status --json` 輸出 socket、`/events`；增訂 CD-013、CD-014 | 低～中 | 有訂閱時倒數暫停、斷開後恢復，單元測試和實際 binary 都驗證過；`daemon start` 重複執行都以 0 結束 |
| M4 依名稱連線 | 抽出設定與憑證的解析；`/connections`、`/servers` 端點；`POST /tunnels` 的憑證改成 `stored`／`token` 二選一，CLI 改用（§3.11，獨立外掛需要）。併入 M4 的理由：都用同一份抽出來的憑證解析，分開做會抽兩次 | 中（涉及憑證） | 用測試斷言 `/connections`、`/servers`、`POST /tunnels` 的回應與事件不含任何秘密，`token` 模式送入的 token 也不出現在回應、事件與 log；API 的 schema 不再有 `device_key_id`、`key_dir`；`connect` 既有的測試全部通過；同一筆連線，透過 `/connections/{name}/connect` 和 CLI `connect` 得到的通道相同；用實際 binary，以 device key 和 `QALUM_TOKEN` 各對 runestone 開一條通道並轉送請求成功；用 curl 經 IPC 以 `stored` 呼叫 `POST /tunnels` 成功；server 名稱不存在回 `server_not_found`；只有未核准金鑰時回「尚未完成登入」；config home 被搬動時 daemon 找到的金鑰目錄和 CLI 相同（實測） |
| M5 由 daemon 負責登入 | 抽出 `runLogin`；`/logins` 端點 | **高**（身分驗證） | 既有的 login 測試不改、全部通過；透過 `/logins` 對 runestone 實際登入成功（用 curl 經 console API 核准）；用測試斷言所有回應都不含私鑰 |
| M6 connect 生命週期 | 重啟政策；三個平台隨開機啟動的安裝與移除；daemon 啟動時依政策連線 | 中（寫入作業系統的開機項目） | Windows 實機重開機後，設定為開機啟動的通道在登入前就連上；從 console 關閉的通道不重連；server 重啟後會重連；移除指令把開機項目清乾淨。Linux 要在有 systemd 的環境實測（WSL 能不能用，需要實測）；macOS 記為未驗證 |
| P1 通道協定版本協商 | 交握時帶出支援範圍、取最高的共同版本；規格寫明支援範圍 | 中 | 用新舊 binary 實測 §3.9 的四種組合，都能建立通道並轉送請求；沒有交集時，訊息寫出兩邊的版本範圍和要升級哪一邊 |
| P2 通道訊框 | 依量測結果決定；要換，就作為可以協商的新版本 | 中 | 量測結果記在 `docs/qc/`。要換的話，新 ↔ 新用新訊框、新 ↔ 舊退回第 2 版，兩者都實測 |

外掛授權草稿採用後，M4 的獨立 client 以獲准工作階段驗證 `stored` 開通道。相同呼叫缺少本機憑證時回 `401`，有工作階段但改用未核准的服務目標時回 `403`。互動及 CI 的驗收畫面見[本機外掛授權計畫](PLAN.qalum-plugin-authorization.md#cli-審核預想操作)。

**M5 的回滾方式**：CLI 的 `login` 不經過 daemon，所以拿掉 `/logins` 的路由就能回滾，不影響 CLI 登入。

## 5. 驗證

- `go test ./...` 和 conformance 的 checklist 測試要通過。
- 用實際建置出來的 binary 驗證：Windows 本機和 Linux 容器都要跑，不能只看單元測試。
- 通道協定（P1、P2）：用改動前的舊 binary 和新 binary 交叉實測新舊組合，不能只看單元測試。
- 會 spawn daemon 的測試一律要有 TestMain 防護。
- 每一輪驗證結束，都要停掉 scratch 用的 daemon 和 server。

## 6. 實作時要一起改的規格與文件

這些都和程式碼放在同一個 commit：
- `DESIGN.qalum-cli.md`：
  - §5.1 的流程圖改成 HTTP。
  - §5.2 增訂 CD-013（訂閱期間暫停倒數）和 CD-014（顯示暫停原因）；在 CD-015 的說明裡加上 `daemon start`；新的需求要
    給新編號。
  - §5.3 的理由改寫成「單一 binary 加上有版本的 API」。
  - §11 的 Repository Layout 加上 `docs/api/`。
  - 在 CD-070（`pkg/protocol`）附近新增通道協定版本與協商的需求條文。目前規格文件裡沒有這部分，只寫在
    `pkg/protocol/wire.go` 的註解裡。
  - 新增 connect 生命週期（重啟政策、隨開機啟動）的需求條文。
  - 新增「憑證由 daemon 取用」的需求條文（§3.11）：憑證二選一、daemon 不讀自己的環境、`stored` 只認使用者層的 server、
    回應與事件不含秘密。放在 §5（daemon）並註明和 CD-092 的關係；同時改寫 `TunnelSpec` 相關的說明。
- 新增 `docs/api/qalum-daemon.yaml`。
- `CONFORMANCE-CHECKLIST.md` 加上新需求的列。
- `CHANGELOG.md`、`docs/cli/README.md`（`daemon start`）。

## 7. 不在這份計畫內

- [Remote v1](PLAN.qalum-remote.md) 排在本機 IPC 改版（M1–M6）驗收完成之後。屆時由裝置的 daemon 主動連回 server 接收已授權的通道開關指令。
- C# client 和桌面版：見 [`PLAN.qalum-desktop.md`](PLAN.qalum-desktop.md)。
- 讓其他機器透過 TCP 存取 daemon API：不做，API 只開放給本機的擁有者。
- TCP／UDP 通道本身：不在這份計畫內。P1 讓它之後能以新協定版本的方式加入。
- 連線組與 compose plugin `qalum-compose`：不在這份計畫內，規格見
  [`DESIGN.qalum-compose.md`](DESIGN.qalum-compose.md)（`ST-`）。已實作於 API 1.2：compose 檔的格式、解析與排序
  只有 daemon 的一份 Go 實作（`internal/cli/stack`），經 `/stacks` 端點提供；plugin 是這些端點的薄 client，以
  CLI plugin（`CD-129`）的方式探索與轉交參數。這份計畫負責的 §3.11 API 能力是它的前提。

## 8. 來源

- Docker Engine API：https://docs.docker.com/reference/api/engine/ ；規格檔：https://github.com/moby/moby/blob/master/api/swagger.yaml
- Tailscale LocalAPI：https://github.com/tailscale/tailscale/blob/main/ipn/localapi/localapi.go
- golang/go#78883：https://github.com/golang/go/issues/78883 ；dotnet/runtime#110368：https://github.com/dotnet/runtime/issues/110368
- Docker CLI 外掛機制：https://github.com/docker/cli/blob/master/cli-plugins/manager/manager.go ；https://github.com/docker/cli/blob/master/cli-plugins/metadata/metadata.go
- Docker 重啟政策：https://docs.docker.com/engine/containers/start-containers-automatically/
