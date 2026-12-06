# DESIGN — QALUM Remote v1

**狀態：** 0.7.0 實作（2026-11-22）
**計畫：** [`PLAN.qalum-remote.md`](PLAN.qalum-remote.md)
**相關：** Identity（`ID-`、`AUTH-`）· Console（`CN-`）· Client CLI（`CD-`）· Edge Proxy（`AUD-`）

需求編號為 `RM-NNN`。Remote 讓帳號擁有者從 Web Console 開關自己裝置上的連線：`remote on` 之後使用者層的
連線全部可以操作（可以逐條排除），目錄層的連線要在本機手動允許。Remote 是為了方便，不增加操作負擔：設定改了就
同步，不用重新核准。裝置主動連回 server 待命；server 只轉送擁有者的操作，並以 server 金鑰簽章；裝置再依自己
的設定核對後才執行。

---

## 1. 名詞

qalum 共用的名詞（設定層、通道、連線等）見 [`GLOSSARY.md`](GLOSSARY.md)；下表是 Remote 自己的名詞。

| 名詞 | 意思 |
|---|---|
| 裝置（device） | 一組 Remote 配對，server 端的 `remote_device` 一列，id 形如 `rd_…`。一台機器對一台 server 一組 |
| Remote 金鑰 | 裝置在配對時產生的 Ed25519 金鑰，私鑰留在裝置，只用來開 Remote 連線 |
| 原 device key | 發起配對的那把 device key（`AUTH-001`）。資料通道照舊用它 |
| Server 金鑰 | server 用來簽指令的 Ed25519 金鑰，種子存在 `server_secret`（`remote_signing_seed`）。裝置在配對時記下公鑰 |
| 可操作的連線 | 一台 server 的 Remote 可以開關的連線：使用者層沒被排除的全部，加上目錄層已允許、目標沒變的（RM-050） |
| 排除 | `remote disallow --global`：把使用者層的一條連線從一台 server 的 Remote 拿掉；記在 `remote.json` |
| 允許 | `remote allow`：目錄層的一條連線可以被每台 server 的 Remote 開關；記在 `remote.json` |
| 快照 | 裝置上報的「可操作的連線＋每條的狀態」完整列表 |
| 世代（generation） | server 每接受一條 Remote 連線就加一；舊世代的快照與回報一律丟棄 |
| 執行實例（instance） | daemon 每開一次通道給的新 id；關閉指令綁定它 |
| 管理連線開關（`manage_connections`） | 裝置對一台 server 的開關：開著時那台 server 的主控台可以新增、修改、刪除這台機器使用者層的連線（RM-080）。記在 `remote.json`，預設關閉 |

## 2. 資格（eligibility）

**RM-001** — 帳號能不能用 Remote 由 server 決定：系統預設 `allow`／`deny`（新安裝為 `deny`），每個帳號另有
`follow`／`allow`／`deny`（預設 `follow`）。生效結果 = 帳號設定為 `follow` 時取系統預設，否則取帳號設定。改系統預設
立即套用到所有 `follow` 的帳號。兩者是設定系統的同一個設定 `remote.access`（`DESIGN.qalum-settings.md`）：系統
預設是它的全域值，帳號設定是帳號自己的值，`follow` 就是沒有自己的值。

**RM-002** — 一個帳號的生效結果從允許變成拒絕時（改預設、改帳號、停權、刪除），server **MUST** 撤銷它所有
配對（`revoked`，原因 `not_allowed`／`principal_suspended`／`principal_deleted`），對在線的裝置送 `revoke` 並斷線。
資格恢復後要重新配對。

帳號不再持有 `remote:enable`（RM-003）時**不撤銷**配對：Remote 連線在握手時被拒（`403 remote_not_allowed`），已經
連著的在下一次重查（連上後立即一次、之後每次 ping，RM-022）以 close code `4004`（`not_allowed`）斷線，**不送**
`revoke`。裝置保留配對、照常退避重連，權限恢復後自動接回，不必重新配對。每次開關連線也當場重查（RM-061）。

**RM-003** — 權限（`AUTH-074`，`user`、`admin` 兩個內建角色預設都持有前兩項）：

- `remote:enable`：讓自己的機器配對（RM-010～RM-012），並建立、維持 Remote 連線（RM-020，連線上每次重查都看它）。
- `remote:use`：從主控台操作自己的裝置：開關連線、查操作結果（RM-060）。
- `remote:configure`（只有 `admin`；上層權限 `remote:use`）：從主控台新增、修改、刪除自己裝置上使用者層的連線（RM-080）。
  裝置還要開著管理連線開關。
- `remote:manage`（只有 `admin`）：改系統預設、帳號設定，以及列出／刪除所有裝置。

有效權限是帳號持有的所有 role 的授予合起來（`AUTH-070`）。`remote:enable` 與 `remote:use` 另外要求 RM-001 的生效
結果為允許；`remote:manage` 不需要。列出自己的裝置只要兩者其一；撤銷自己的配對不要求任何 Remote 權限，縮小曝險
不該被擋。

## 3. 配對

**RM-010** — 配對由裝置發起：CLI 以原 device key 簽章（`AUTH-100`）`POST /v1/console/me/remote/pairings`
`{"remote_public_key": <base64url>, "hostname": <顯示用>}`。只接受 device key 簽章的請求（瀏覽器 session 回
`403`）；帳號沒有 `remote:enable` 或生效結果為拒絕回 `403 remote_not_allowed`。server 建立 `pending` 的裝置列，回
`201 {"device_id", "code", "confirm_url", "expires_at", "server_public_key"}`。`code` 是 8 個字元（`XXXX-XXXX`，
排除易混淆字元），只存雜湊，10 分鐘到期。同一把 device key 只能有一筆 `pending`，新的取代舊的。

**RM-011** — 擁有者在 console 的 `confirm_url`（`/console/remote/pair/<device_id>`）確認：畫面顯示裝置名稱、原
device key（標籤、主機名稱、指紋）與發起時間，擁有者輸入 CLI 印出的 `code`。確認時**重新驗證身分**：帳號有本機
密碼時要輸入密碼；沒有本機密碼（只用 OIDC）時，session 必須在 10 分鐘內建立（否則回 `403 reauth_required`，請他
登出再登入）。`code` 錯 5 次該筆配對作廢。只有原 device key 的擁有者看得到與確認（別人看到 `404`）。

**RM-012** — CLI 以同一把 device key 簽章輪詢 `GET /v1/console/me/remote/pairings/<device_id>`，回
`{"status": "pending"|"active"|"revoked"|"expired", "pairing_version"}`；`active` 後把配對（device id、配對版本、
Remote 私鑰、server 公鑰）寫進金鑰目錄 `remote-<audience>.json`（權限同 device key 檔）。

**RM-013** — 配對失效：擁有者在 console 撤銷、管理員刪除裝置、RM-002、原 device key 被撤銷。之後的 Remote 連線
被拒（`pairing_revoked`），裝置要重新 `remote on`。登出（刪除 device key 檔）或換 device key 後，舊配對因 device
key 不同而不能再用。

## 4. Remote 連線

**RM-020** — 裝置先以 `POST /v1/remote/challenge {"device_id"}` 取 nonce（只對 `active` 的配對發；其他一律
`404`），再以 WebSocket 連 `GET /v1/remote/connect`，標頭 `Qalum-Remote-Device`、`Qalum-Challenge`、
`Qalum-Signature`（Remote 私鑰對 `protocol.RemoteChallengeMessage(audience, device_id, nonce)` 的簽章）。server
核對：nonce 未用過、簽章、配對 `active`、帳號 active 且生效結果為允許、原 device key 未撤銷、帳號持有
`remote:enable`。失敗回 JSON 錯誤 `401`／`403`，`error` 為 `pairing_revoked`、`remote_not_allowed`、
`device_key_revoked` 或 `unauthorized`。連上之後同樣的核對在連上時與每次 ping 重做：會撤銷配對的失敗送 `revoke`
並以 `4003` 斷線；只有缺 `remote:enable` 以 `4004` 斷線、配對保留（RM-002）。

**RM-021** — 每條被接受的連線是新的世代；同一裝置的舊連線以 close code `4001`（`replaced`）關閉。close code
一覽：`4001` 被新連線取代、`4003` 配對被撤銷（先送 `revoke`）、`4004` 帳號缺 `remote:enable`（配對保留，RM-002）。server 先送
`hello {"device_id", "pairing_version", "generation", "server_time"}`。

**RM-022** — 訊息是 JSON text，最大 1 MiB；格式在 `pkg/protocol/remote.go`。雙方每 20 秒送 WebSocket ping；
server 60 秒沒有收到任何東西就斷線並當作離線。

**RM-023** — Remote 連線與通道各自獨立：不同的 WebSocket、讀寫迴圈與有上限的佇列（server 對每台裝置的待執行
指令最多 16 筆，滿了回 `429 remote_busy`）。開通道在背景做，接令迴圈繼續處理心跳、關閉與撤銷。

## 5. 快照

**RM-030** — 裝置在連上後、以及可操作的連線或連線狀態有變時，上報**完整**快照 `snapshot {"generation", "seq",
"connections": [...]}`（最多 256 項）。daemon 每 3 秒重讀設定與 `remote.json`，內容有變就上報，所以用 CLI 或手動
改設定檔新增、修改、改名、刪除連線，幾秒內就同步到 server；通道開關立刻上報。server 只接受目前世代、`seq` 比上一份大的快照，並以它**整份替換**該裝置的
暫存清單；空清單代表清空。內容不合法（欄位缺、超長、id 重複、超過上限）→ 該裝置標為未同步，停止接受操作，直到
下一份合法快照。

**RM-031** — 每一項：`id`（裝置產生、穩定：使用者層的連線由名稱導出，設定改了不變、改名就是另一條；目錄層的是
允許時產生的隨機值）、`name`、`scope`（`global` 使用者層／`local` 目錄層）、`dir`（目錄層
根目錄的顯示名稱，只有最後一段，不含完整路徑；使用者層的連線沒有）、`version`（設定的雜湊，設定變了就變）、`target`（`host:port`）、`prefix`（要求的公開
名稱，可空）、`state`（`closed`／`starting`／`running`）、`origin`（`local`／`remote`，`running` 時）、
`instance_id`、`public_url`，以及使用者層的連線才有的 `settings`（存起來的樣子，供主控台的編輯表單回填，RM-082）。
快照本身另帶 `manage_connections`：這台 server 的管理連線開關（RM-080）。

改名只在本機做（CLI `config connection rename`、daemon API `POST /connections/{name}/rename`，`CD-128`）。使用者層
的連線改名後 id 隨名稱改變，主控台把它視為另一條：舊的那條從下一份快照消失，舊畫面對舊 id 的操作得 `not_allowed`
（RM-041）；它的排除跟著搬到新名稱，所以改名不會讓它變成可操作。目錄層連線的允許跟著改名，id 不變、`version`
（含名稱）改變，舊畫面的操作得 `connection_changed`。

**RM-032** — 暫存清單只放在 server 記憶體：Remote 斷線、心跳逾時、`remote off`（裝置關線）、配對失效時清掉；
server 重啟後從空開始。console 對未同步或離線的裝置只顯示最後上線時間，不開放操作。

## 6. 指令

**RM-040** — console 的操作經 server 轉成指令 `cmd {"op_id", "action": "open"|"close"|"create"|"update"|"delete",
"device_id", "pairing_version", "connection_id", "config_version", "instance_id", "expires_at", "settings", "sig"}`，
`sig` 是 server 金鑰對 `protocol.CommandMessage` 的簽章，`expires_at` 為送出後 30 秒。`create`、`update`、`delete`
見 RM-080～RM-082；只有 `create`、`update` 帶 `settings`，它的 JSON 編碼也在簽章範圍內（不帶 `settings` 的指令簽的
內容與之前相同）。

**RM-041** — daemon 執行前 **MUST** 核對：簽章（配對時記下的 server 公鑰）、`device_id` 與配對版本是自己的、
未過期、`op_id` 沒執行過（記住 10 分鐘）、Remote 對這台 server 是開著的、`connection_id` 是這台 server 目前可
操作的連線（不是就回 `not_allowed` 並重送快照）且 `version` 與目前設定相同、目標現在解析出的位址都不是特殊目的地
（RM-052）。`close` 另外要求 `instance_id` 是目前那條通道的執行實例。任何一項不符就拒絕並回報原因；設定版本不符回
`connection_changed` 並重送快照。`open` 開在送出指令的那台 server，用它的 device key；連線不指定 server
（`CD-126`），所以不是本機的預設 server。同一條連線已經在本機開著（不論開在哪台 server）時回 `already_running`。

**RM-042** — daemon 回報 `result {"op_id", "ok", "code", "message", "instance_id", "public_url"}`。server 只收
目前世代、送給這台裝置、且還沒有結果的 `op_id`。拒絕或失敗時 `code` 是 `bad_signature`、`wrong_device`、`expired`、
`duplicate`、`remote_off`、`not_allowed`、`connection_changed`、`target_changed`（目標主機現在解析不到）、`forbidden_target`、
`instance_mismatch`、`already_running`、`local_port_not_listening`（目標埠沒有服務在聽，與 `connect` 開啟前的探測
相同：只有目錄層設定的連線會因此被拒，使用者層設定的連線照樣開）、`manage_disabled`、`connection_exists`、`invalid`、
`not_loopback`（後四個見 RM-081）之一，其他失敗是 `failed`。`message` 是裝置的英文說明：console 依 `code` 以使用者的語言說明原因，只有
`failed` 與它不認得的 `code` 才顯示 `message`。

**RM-043** — console 的同一個 `op_id`（瀏覽器產生）只建立一個指令：重複點擊回同一個操作。裝置在結果回來前斷線
→ 操作標為 `unknown`（「結果待確認」），裝置重連後以快照呈現實際狀態。操作紀錄在記憶體保存 10 分鐘。

**RM-080** — 主控台可以新增、修改、刪除裝置上**使用者層**的連線，要同時滿足：操作者持有 `remote:configure`（`admin`
擁有；`user` 角色預設沒有），以及裝置對這台 server 開著管理連線開關。開關每台 server 一個，記在 `remote.json`
（`"manage_connections": [<server 名稱>…]`），**預設關閉**：

- `qalum remote manage on|off [--server <名稱>]`：`on` 照 `remote on` 的規則決定 server（`--server`，否則有效預設，
  都沒有時可以互動就選、不能互動 exit 2），只接受已存的 server；`off` 也接受已經不在設定裡的名稱。已經是那樣時說明、
  exit 0。只寫 `remote.json`，不需要 daemon；Remote 還沒開時另外提示 `remote on`。
- daemon API `PUT /remote/{server}` 的可選欄位 `manage_connections`（同上，`on` 要已存的 server）；欄位缺少時維持原值，
  所以只送 `{"enabled"}` 的用戶端不會關掉它。`GET /remote` 每台 server 回報 `manage_connections`。
- `remote status` 每台 server 多一行「管理連線：開啟／關閉」，`--json` 帶 `manage_connections`。

目錄層的連線不能從主控台變更（repo 裡的設定不屬於這台機器的擁有者）。主控台也不能改名任何連線（`update` 的
`settings.name` 必須是原名稱，RM-081）：改名要搬動 `remote.json` 與 `daemon-state.json` 裡以名稱記的紀錄，只在
本機以 CLI 或 daemon API 做（`CD-128`）。

Remote **MUST NOT** 新增、修改、刪除裝置上的 server，也不得改變目前的 server：Remote 建立在裝置的 server 設定之上，能改 server 的 Remote 就能改寫自己被信任的基礎。指令的 `action` 只有 `open`、`close`、`create`、`update`、`delete`，每一個都只作用在一條連線上（`protocol.IsRemoteAction`）；其他值 server 在記錄與送出之前拒絕，daemon 以 `failed` 拒絕。`settings` 沒有 server 欄位，連線本來就不記 server（`CD-126`）。

**RM-081** — daemon 收到 `create`／`update`／`delete` 時，先做 RM-041 的簽章、裝置、期限、`op_id`、Remote 開關檢查，
再依序核對：

1. 這台 server 的管理連線開關開著，否則 `manage_disabled`。
2. `create`／`update` 帶 `settings`（名稱必填、各欄位在協定的長度內，否則 `invalid`），且 `service_host` 是這台機器
   的回送位址：`localhost`、`127.0.0.0/8`、`::1`，空值即 `127.0.0.1`；以設定的文字判斷、不看名稱解析結果，否則
   `not_loopback`。RM-052 照舊在開啟時把關。
3. `update`／`delete`：`connection_id` 是這台 server 目前可操作的**使用者層**連線（否則 `not_allowed` 並重送快照），
   `config_version` 與目前設定相同（否則 `connection_changed` 並重送快照）；寫入時在設定檔鎖內再核對一次版本。
   `update` 的 `settings.name` 必須是原名稱（否則 `invalid`）。
4. 寫入與 CLI `config connection add|modify|remove --global`、daemon API `POST|PUT|DELETE /connections` 相同：同一組
   檢查（`config.CheckConnection`）、同一組預設值（`ConnectionRequest`）、在設定檔鎖內讀改寫（`config.Update`）。
   名稱已存在（包括被排除或 `auto` 埠、所以不在快照裡的）回 `connection_exists`；CLI 會拒絕的設定回 `invalid`，
   `message` 說明哪一項。`update` 取代 `ConnectionRequest` 涵蓋的全部欄位，其餘（`randomFallback`）保留。

成功後立刻重送快照。刪除後，這台 server 的 Remote 為它開的通道照 RM-050 關閉（3 秒內）；本機開的不受影響。

**RM-082** — server 端：`create`／`update`／`delete` 沿用 RM-040～RM-043 的轉送、等待結果與 `op_id` 冪等。送出前
server 以裝置最後的合法快照預先檢查：管理連線開關關著回 `409 manage_disabled`；`create` 的名稱已在快照的使用者層
連線裡回 `409 connection_exists`；`update`／`delete` 的連線不在快照或版本不同回 `409 connection_changed`，是目錄層的
回 `400 bad_request`。快照的每條使用者層連線帶 `settings`（欄位同 daemon API 的 `ConnectionRequest`，每個欄位都送），
主控台以它回填編輯表單；沒有 `remote:configure` 或裝置的開關關著時，主控台不顯示新增、編輯、刪除，並說明原因。

**RM-044** — 遠端開的通道有 60 秒可續期的租約：daemon 與這台 server 的 Remote 連線中斷超過 60 秒，就關閉所有
遠端開的通道。`remote off`、收到 `revoke` 時立即關閉。本機手動開的通道都不受影響。

## 7. 裝置端

**RM-050** — 一台 server 的 Remote 可以開關哪些連線：

| 連線 | `remote on` 之後 | 設定改了 | 手動控制 |
|---|---|---|---|
| 使用者層 | 全部可以操作，不用核准 | 同步到 server，不用重新核准；改名是另一條，刪除就從清單消失 | `remote disallow --global` 對一台 server 排除，`remote allow` 恢復 |
| 目錄層 | 只有手動允許過的 | 公開名稱、協定等同步；目標主機或埠改了就不再列出，直到再允許一次 | `remote allow` 允許（每台 server 都適用），`remote disallow` 取消 |

`auto` 服務埠的連線一律不能遠端操作（RM-052）。排除與允許都寫在 `~/.qalum/remote.json`，只屬於使用者，
repo 裡的目錄層設定不能替自己開放遠端操作。

`qalum remote allow [<連線>] [--global | --local] [--server <名稱>] [--yes]`：照 `CD-091` 找這條連線——目前
目錄往上的目錄層有這個名稱就是目錄層的，否則是使用者層的；`--local` 只找目錄層（找不到目錄層時 exit 2，同
`CD-093`），`--global` 只找使用者層，兩個同時給是 usage error。
- 使用者層的連線：取消它在一台 server 的排除；server 照 `CD-126` 決定（`--server`，否則有效預設，都沒有時可以互動
  就選、不能互動 exit 2）。沒被排除時說明不需要允許、什麼都不寫，exit 0。不詢問。
- 目錄層的連線：顯示目標主機、解析出的 IP 與埠，確認後記下（不能互動時要 `--yes`）。記下的是目標主機與埠，以及
  當時解析出的位址（只供 `remote status` 顯示）。核准一次，Remote 開著的每台 server 都能操作，`--server` 對它沒有
  作用。兩個目錄層的同名連線是不同的項目，以根目錄區分；同一條再允許一次就更新那一筆，id 不變。
- 沒有任何 server 開著 Remote 時照樣寫入，並提示 `remote on`。沒給連線名稱時，可以互動就列出這個命令會接受的
  連線（`auto` 服務埠的不列）讓使用者選。

`remote disallow [<連線>] [--global | --local] [--server <名稱>]`：
- 使用者層的連線：從一台 server（照 `CD-126` 決定）排除；已經排除時說明、exit 0。`--server` 給的名稱已經不在設定裡時
  照樣接受。
- 目錄層的連線：取消允許。`--local` 只看目前目錄往上的目錄層允許的項目。沒給 `--global`、`--local` 時：目前目錄
  往上的目錄層有這個名稱就是它的；否則使用者層有這個名稱就是使用者層的；否則找別處目錄層允許的同名項目，不只一個
  時可以互動就列出位置讓使用者選一個，不能互動時 exit 2 並列出同樣的資訊（同 `CD-095` 的候選規則）。根目錄已經
  刪除的項目也因此移除得掉。
- 沒給連線名稱時，可以互動就列出可以排除或取消的項目讓使用者選。

排除或取消允許之後，那台 server 的 Remote 先前開的通道會關閉（3 秒內）。

**RM-051** — `qalum remote on [--server <名稱>]`：`--server` 省略時取有效預設（目錄層的 `currentServer` 優先於
使用者層）；都沒有時可以互動就從已存的 server 選，不能互動就提示先選定 server 或給 `--server`（`CD-126`）。還沒配對就先配對（RM-010～RM-012，印出網址與 code、等待
確認）。然後請 daemon 開啟（daemon 沒在跑就啟動），寫進 `daemon-state.json`：daemon 重啟後依啟用時保存的 server
恢復，即使之後預設 server 換了。Remote 開著時 daemon 即使沒有通道也不閒置關閉。

**RM-052** — 特殊目的地一律拒絕允許與遠端開啟：link-local（`169.254.0.0/16`、`fe80::/10`）、未指定位址、multicast、
雲端 metadata（`169.254.169.254`、`fd00:ec2::254`、`100.100.100.200`）。開啟時以當下解析出的位址判斷，所以使用者
層的連線不用核准也照樣把關。`auto` 服務埠的連線不能遠端操作（v1）。

**RM-055** — 遠端開的通道只連開啟當下解析出的位址：每次連上游（一般請求與 WebSocket upgrade）都重新解析主機，解析
結果有任何一個不在那些位址內就拒絕連線，該筆請求回 `502`、本機服務收不到。通道開著時 DNS 改指到新位址不會被跟過去；
下次開啟重新解析，不用人做任何事。本機開的通道不受影響。

**RM-053** — `qalum remote off [--server]` 在本機立即生效：daemon 在跑就關閉 Remote 連線與遠端開的通道；沒在
跑也寫進狀態檔。保留配對。`qalum remote status [--server] [--json]`：配對、開關、連線狀態、最後錯誤，以及每台
server 的連線：使用者層的每一條是「可操作」或「已排除」，目錄層允許的每一條是「可操作」或「已變更」（目標改了或
連線不在了），以及管理連線開關（RM-080）。`--json` 每台 server 帶 `manage_connections`，`connections` 每項有 `name`、
`scope`、`dir`、`target`、`status`（`allowed`／`excluded`／`changed`）。

**RM-054** — daemon API（`CD-113`）：`GET /remote`（每台 server 的 Remote 狀態，含 `manage_connections`）、
`PUT /remote/{server}` `{"enabled": bool, "manage_connections": bool}`（兩個都可選、至少一個；缺少的維持原值，兩個都給時
先套用 `enabled`，它被拒時不改 `manage_connections`）。通道資訊多 `origin`（`local`／`remote`）與 `instance_id`。

`remote.json` 的讀改寫與使用者層設定一樣在跨行程的檔案鎖內（`remote.lock`，與 `config.lock` 同一套機制、各自一個鎖檔），
以暫存檔＋rename 原子寫入：CLI（`remote allow|disallow|manage`）與 daemon（API、指令）同時寫也不會互相蓋掉。

## 8. Console 與管理

**RM-060** — console 端點（`CN-` 的規則照舊：每次請求授權、寫入都記稽核）：

| 方法 | 路徑 | 權限 | 用途 |
|---|---|---|---|
| POST | `/me/remote/pairings` | device key 簽章＋`remote:enable` | 開始配對（RM-010） |
| GET | `/me/remote/pairings/{id}` | `remote:enable`（session 或簽章） | 配對狀態；session 另外看到確認畫面需要的資訊 |
| POST | `/me/remote/pairings/{id}/confirm` | session＋`remote:enable` | 確認配對（RM-011） |
| GET | `/me/remote/devices` | `remote:enable` 或 `remote:use` | 自己的裝置、在線狀態與暫存清單（含預計網址） |
| DELETE | `/me/remote/devices/{id}` | 擁有者（不要求 Remote 權限） | 撤銷自己的配對 |
| POST | `/me/remote/devices/{id}/connections/{cid}/open` | `remote:use` | 開啟（`{"op_id", "config_version"}`） |
| POST | `/me/remote/devices/{id}/connections/{cid}/close` | `remote:use` | 關閉（`{"op_id", "instance_id"}`） |
| POST | `/me/remote/devices/{id}/connections` | `remote:configure` | 新增使用者層的連線（`{"op_id", "settings"}`，RM-080～RM-082） |
| PUT | `/me/remote/devices/{id}/connections/{cid}` | `remote:configure` | 修改（`{"op_id", "config_version", "settings"}`） |
| DELETE | `/me/remote/devices/{id}/connections/{cid}` | `remote:configure` | 刪除（`{"op_id", "config_version"}`） |
| GET | `/me/remote/devices/{id}/ops/{op_id}` | `remote:use` | 操作結果 |
| GET、PUT | `/admin/remote/policy` | `remote:manage` | 系統預設 |
| GET | `/admin/remote/users` | `remote:manage` | 帳號設定與生效結果（分頁） |
| PUT | `/admin/users/{id}/remote` | `remote:manage` | 帳號設定 |
| GET | `/admin/remote/devices` | `remote:manage` | 所有裝置，可依最後上線時間篩選（分頁） |
| DELETE | `/admin/remote/devices/{id}` | `remote:manage` | 撤銷並刪除裝置 |

**RM-061** — 每個操作都重查：操作者是裝置的擁有者且持有 `remote:use`（新增、修改、刪除是 `remote:configure`）、帳號生效結果為允許且持有
`remote:enable`、裝置在線且已同步、連線在暫存清單且 `config_version` 相同（不同回 `409 connection_changed`）。
v1 只有擁有者能操作自己的裝置。

**RM-062** — 開啟前畫面 **MUST** 顯示裝置、服務目標與預計公開網址，經確認才送出；關閉本機開的通道也要確認。
畫面標出啟動來源（本機／遠端）。操作的結果（開啟或關閉成功、裝置拒絕的原因、尚未回報、待確認）**MUST** 顯示在
該連線那一列的正下方，清單重新整理後仍保留，直到使用者關閉它或再次操作同一條連線。

**RM-063** — `qalum admin remote default allow|deny`、`qalum admin user remote <帳號> follow|allow|deny`、
`qalum admin remote devices [--seen-before <時間>]`、`qalum admin remote revoke <device_id>`。

## 9. 稽核與保存

**RM-070** — 稽核事件：`remote_pairing_started`、`remote_paired`、`remote_pairing_revoked`、`remote_device_deleted`、
`remote_policy_changed`、`remote_access_changed`、`remote_command`（`detail` 有操作者、擁有者、裝置、連線、動作、
`op_id`、結果；`create`／`update`／`delete` 另有 `connection_name`）。操作者與擁有者分開記錄。

**RM-071** — 保存：資格隨帳號；配對到撤銷或刪除（帳號刪除時一併刪除）；暫存清單與操作只在記憶體；稽核照既有
保留政策。

## 附錄 A：console API 的 JSON 形狀

路徑都在 `/v1/console` 之下；錯誤照既有信封 `{"error": <code>, "message": <句子>}`。時間是 RFC 3339 UTC。

```text
POST /me/remote/pairings                (device key 簽章)
  req  {"remote_public_key": "<b64url>", "hostname": "devbox"}
  201  {"device_id": "rd_…", "pairing_version": 1, "code": "ABCD-EFGH",
        "confirm_url": "https://<control>/console/remote/pair/rd_…",
        "expires_at": "…", "server_public_key": "<b64url>"}
  403  remote_not_allowed | forbidden（不是簽章請求）

GET /me/remote/pairings/{id}            (session 或簽章；不是自己的 → 404)
  200  {"pairing": {"device_id", "hostname", "status": "pending|active|revoked|expired",
        "pairing_version", "created_at", "expires_at",
        "device_key": {"id", "label", "hostname", "fingerprint", "registered_from"},
        "needs_password": bool,       // 帳號有本機密碼：確認時要輸入
        "reauth_ok": bool}}           // 沒有本機密碼時，這個 session 是否夠新（10 分鐘內）

POST /me/remote/pairings/{id}/confirm   (session)
  req  {"code": "ABCD-EFGH", "password": "…"}
  200  {"pairing": {…, "status": "active"}}
  400  bad_code（另帶 "attempts_left"） | 403 reauth_required | 403 wrong_password
  410  expired（逾時或錯太多次）

GET /me/remote/devices
  200  {"devices": [{"id", "hostname", "status": "active|revoked", "online": bool, "synced": bool,
        "node", "last_seen_at", "created_at", "manage_connections": bool,
        "device_key": {"id", "label", "hostname", "fingerprint"},
        "connections": [{"id", "name", "scope", "dir", "version", "target", "prefix",
                         "state", "origin", "instance_id", "public_url", "expected_url",
                         "settings": {…RemoteSettings…}}]}]}
        // connections 只在 online && synced 時有；expected_url 由 server 依 prefix 與預設網域算，
        // prefix 空時為 ""（開啟時才配發名稱）；settings 只有 scope = global 的有；
        // manage_connections 只在 online && synced 時可能是 true

RemoteSettings（同 daemon API 的 ConnectionRequest，每個欄位都送）
  {"name", "app", "service_host", "service_port", "service_protocol", "service_sni",
   "service_tls_verify", "detach", "inspect", "inspect_max_entries", "inspect_max_mb", "restart"}

POST   /me/remote/devices/{id}/connections         req {"op_id", "settings"}
PUT    /me/remote/devices/{id}/connections/{cid}   req {"op_id", "config_version", "settings"}
DELETE /me/remote/devices/{id}/connections/{cid}   req {"op_id", "config_version"}
  200/202  同 open 的 {"op": {…, "action": "create|update|delete", "connection_name"}}
  400  bad_request（缺 settings、名稱空白或過長、缺 config_version、op_id 不合格、目錄層的連線）
  409  manage_disabled | connection_exists | connection_changed | device_offline | device_not_synced
  403  remote_not_allowed | forbidden（沒有 remote:configure）     429 remote_busy

DELETE /me/remote/devices/{id}          200 {"revoked": "rd_…"}

POST /me/remote/devices/{id}/connections/{cid}/open    req {"op_id", "config_version"}
POST /me/remote/devices/{id}/connections/{cid}/close   req {"op_id", "instance_id"}
GET  /me/remote/devices/{id}/ops/{op_id}
  200  {"op": {"op_id", "device_id", "connection_id", "action", "state": "done|failed|unknown",
        "code", "message", "public_url", "instance_id", "created_at", "finished_at"}}
  202  同上，"state": "pending"（15 秒內沒有結果）
  409  connection_changed | device_offline | device_not_synced
  403  remote_not_allowed     429 remote_busy     404 not_found

GET /admin/remote/policy                200 {"default": "allow|deny"}
PUT /admin/remote/policy  req {"default"}  200 {"default", "revoked_pairings": n}
GET /admin/remote/users?cursor&limit
  200  {"default", "users": [{"principal": {…既有 principal 形狀…}, "access": "follow|allow|deny",
        "effective": "allow|deny", "source": "default|account"}], "next_cursor"}
PUT /admin/users/{id}/remote  req {"access"}
  200  {"principal_id", "access", "effective", "revoked_pairings": n}
GET /admin/remote/devices?cursor&limit&seen_before=<時間>
  200  {"devices": [{"id", "principal_id", "principal_name", "hostname", "status", "online",
        "last_seen_at", "created_at"}], "next_cursor"}
DELETE /admin/remote/devices/{id}       200 {"deleted": "rd_…"}
```

`POST /v1/remote/challenge`（不在 console 之下）：req `{"device_id"}` → 200 `{"nonce": "<b64url>", "expires_in": 秒}`。

## 10. 範圍外（v1）

代理人或管理員代為操作、多台 server 節點之間轉送指令（裝置連到哪個節點，就只能從那個節點操作；console 會說明）、
`auto` 服務埠、配對保留期限；從主控台變更目錄層的連線、改名、指向回送位址以外的服務。
