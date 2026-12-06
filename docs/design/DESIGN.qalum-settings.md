# DESIGN — qalum-server 設定系統

**狀態：** 2026-11-23，0.7.0 之後的開發中版本。
**依據：** ABP Framework 的 Setting system 與 Setting Management 模組（行為以 ABP 為準；本文件只寫 Qalum 的對應與 ABP 沒有涵蓋的部分）。

## 1. 範圍

server 端的設定集中在一個設定系統：設定由程式碼定義，值來自部署設定（設定檔、環境變數、命令列）與資料庫。主控台的「設定」頁依權限顯示個人設定與系統設定。

瀏覽器端的偏好（語言、外觀、位置）不在範圍內。帳號、金鑰、角色等業務資源仍用各自的 API，不轉成設定。

## 2. 定義

**SET-001** — 每個設定在程式碼定義（`internal/setting`，ABP 的 `SettingDefinition`）：名稱、型別、內建預設、允許的值來源（Providers）、是否繼承（IsInherited）、是否加密存放（IsEncrypted）、是否機密、所屬分頁、生效時機與管理它的權限。

- 名稱就是 `CFG-006` 的扁平鍵：`console.pollInterval`；清單項目的欄位以索引為一段：`domains.3.host`。
- 部署設定的每個鍵都有定義，內建預設取自部署設定的預設，不另寫一份。
- 預設只允許內建預設與部署設定兩個來源；可在執行期覆蓋的鍵另外列出（§4）。

## 3. 值來源與取值

| 來源 | 名稱 | ABP | 可寫入 |
|---|---|---|---|
| 內建預設 | `default` | D | 否 |
| 部署設定（設定檔＋環境變數＋命令列，`CFG-005`） | `config` | C | 否 |
| 全域（資料庫） | `global` | G | 是 |
| 個人（資料庫，key 是帳號 ID） | `user` | U | 是 |

**SET-002** — 取值由最具體的來源往下找：`user` → `global` → `config` → `default`，只問定義允許的來源，第一個有值的就是結果（ABP `SettingProvider`）。部署設定只算來源明確給了的鍵：留在內建預設的鍵屬於 `default`，不屬於 `config`。

**SET-003** — 寫入照 ABP `SettingManager`：

- 只有 `global` 與 `user` 能寫入；`default` 與 `config` 拒絕。
- 定義不允許的來源拒絕。
- 值等於下一層來源會給的值時，不存，而是清除該來源的值（不分大小寫）。
- 值為 null 就是清除（「恢復繼承」）。
- 一批變更在一個交易內寫入，任何一筆不合法就整批不寫。
- 值依型別檢查並寫成部署設定的值文法（`CFG-009`）：`30s`、`32MiB`、`true`、逗號分隔的清單。

## 4. 可在執行期覆蓋的設定

| 設定 | 來源 | 生效時機 |
|---|---|---|
| `console.pollInterval` | default、config、global | 下一個請求 |
| `console.accessTokenTTL` | default、config、global | 新的存取權杖 |
| `console.sessionTTL` | default、config、global | 新的工作階段 |
| `console.idleTimeout` | default、config、global | 下一個請求 |
| `identity.registration` | default、config、global | 下一次登入 |
| `limits.maxRequestBody`、`maxResponseBody`、`responseHeaderTimeout`、`requestBodyIdleTimeout` | default、config、global | 下一個請求 |
| `limits.maxStreamsPerTunnel`、`maxTunnelsPerIdentity` | default、config、global | 新開的通道 |
| `tunnels.gracePeriod`、`tunnels.randomFallback` | default、config、global | 立即 |
| `audit.retention` | default、config、global | 下一次保留作業 |
| `domains.<n>.*` | default、config、global | 立即 |
| `identity.providers.<n>.*` | default、config、global（OIDC 自己的頁面） | 下一次登入 |
| `remote.access` | default（deny）、global、user | 立即 |
| `identity.deviceLoginConfirmation` | default（false）、global、user | 下一次審核 |

其他部署設定的鍵只有 default 與 config，主控台只顯示、不能改（例如 `server.*`、`database.url`、`identity.localAccounts`、`console.enabled`）。

`remote.access` 是 RM-001 的資格：global 是系統預設，帳號自己的值覆蓋它，沒有自己的值就是 follow。`identity.deviceLoginConfirmation` 是 AUTH-026 的確認碼。

**SET-004** — 服務在使用時讀值，不在啟動時複製一份。全域值保留一份記憶體副本：本節點寫入後立即重讀，另每 10 秒重讀一次，其他節點的變更最晚在一個週期內生效。全域值改變時，網域路由、前綴寬限時間、隨機前綴與每帳號通道上限隨之更新。Remote 資格與帳號的值仍在每次檢查時讀資料庫。

## 5. 清單

**SET-005** — 清單項目是扁平鍵的一組欄位（`domains.3.host`、`domains.3.id`），照 ABP 逐鍵取值，並擴增定義的規則：

- 部署設定設定了某個索引的任何欄位，那個索引的項目整筆屬於部署設定：資料庫不能覆蓋、也不能刪除它。
- 新增的項目取所有已用索引之後的下一個索引。
- 部署設定之後才用到某個索引時，資料庫在那個索引的項目被遮蔽，不再生效。
- 一個清單變更後的整份清單交給清單的檢查；移除項目前另有移除檢查。

**SET-006** — 通道網域（`domains`）：

- 每個網域都要有 id 與 host，id 不重複。
- host 不得與其他網域或控制面主機重疊（`CFG-003`、`HM-005`）。
- 至多一個預設網域；部署設定指定了預設時，資料庫的網域不能設為預設。
- 有通道開著時不能移除網域：通道在每個網域下都能連到。
- DNS 的 wildcard 紀錄與邊緣端的 wildcard 憑證在 qalum 之外設定，主控台會提醒。

主控台新增的 OIDC 提供者是 `identity.providers` 的項目，由 OIDC 自己的頁面與既有的 registry 規則管理（同 id 時部署設定優先、不能刪掉最後一個登入方式）。

## 6. 儲存

**SET-007** — 值存在 `setting_value(name, provider, provider_key, value)`，三欄合起來唯一，與 `permission_grant` 同形。`global` 的 key 是空字串，`user` 的 key 是帳號 ID。誰在何時改了什麼記在稽核，不放在列上。刪除帳號時一併刪除它的個人值。

加密的定義（OIDC 的 client secret）以 AES-256-GCM 封存，金鑰是 `server_secret` 的 `setting_key`，名稱、來源與 key 是附加資料，封存的值搬到別處就打不開。機密的值不離開 server：主控台只知道是否已設定。

schema 17 的搬移：

- `server_setting` 的 `remote.default` 變成 `remote.access` 的 global 值，然後刪除 `server_setting`。
- `principal.remote_access` 為 allow 或 deny 的帳號，變成該帳號的 `remote.access`；follow 不搬。
- `principal.device_login_confirmation` 為開啟的帳號，變成該帳號的 `identity.deviceLoginConfirmation`。
- 等於內建預設的值不搬（ABP 也不會存它們）。
- `oidc_provider` 的資料列在啟動時搬成 `identity.providers` 的項目（那時才知道部署設定有幾個提供者），完成後刪除表與 `oidc_client_key`；中斷後重新啟動會補完。

## 7. API 與權限

**SET-008** — `GET`／`PUT /v1/console/settings?scope=user|global`：

- `scope=user`：呼叫者自己的值與每個值的來源。只能改定義允許帳號本人改的設定（目前是確認碼，需要 `devicekeys:settings`），而且只能從瀏覽器工作階段改：device key 不能改保護它自己的設定。
- `scope=global`：需要 `settings:write` 或 `remote:manage`。每個定義由它的管理權限決定能否看到與修改：Remote 是 `remote:manage`，其他是 `settings:write`。
- `PUT` 的 body 是 `{"values": {"名稱": "值" | null}}`，只改列出的設定，整批寫入。不合法的值回 400 並指出是哪個設定；部署設定的清單項目回 409。
- 有自己副作用的設定（Remote 的撤銷配對、OIDC 的重新載入）只能從它們自己的端點改。
- 每一筆變更寫一筆稽核 `setting_changed`：名稱、來源、舊值與新值；機密只記是否設定。

## 8. 主控台

**SET-009** — 主導覽的「管理」區每個帳號都有「設定」。設定頁分「個人設定」與「系統設定」兩個範圍，系統設定的各分頁只對持有對應權限的人出現。

- 每個設定顯示有效值、來源（個人 DB、全域 DB、部署設定、內建預設；部署設定再標出設定檔、環境變數或命令列）、生效時機，並可展開完整的來源鏈。
- 「自訂此設定」讓這個範圍有自己的值；「恢復繼承」清除它。
- 一頁的變更一起儲存；離開有未儲存變更的頁面前會先確認。
- 「設定來源」頁列出每個設定的有效值、來源與生效時機：依所屬分頁分組（順序同分頁清單），可收合；可搜尋設定名稱與值、
  依分頁篩選、只看不是內建預設的值，並顯示符合的筆數；部署設定的值標出設定檔、環境變數或命令列。
- 原本的 OIDC 頁成為系統設定的一頁；Remote 的系統預設與帳號設定移到「Remote 政策」頁，裝置清單仍在 Remote 頁；「我的金鑰」的確認碼開關改為連到「登入安全」。
