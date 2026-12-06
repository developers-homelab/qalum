# DESIGN — QALUM Identity

**Status:** Design draft
**Applies to:** `qalum-server` (identity, credentials, provider integration)
**Related:** QALUM — Edge Proxy & Deployment Specification v0.1 · DESIGN — QALUM Client CLI

Requirements here are identified `ID-NNN`.

---

## 0. Purpose

Defines how the server records principals, authenticates clients, and accepts and revokes the two tunnel credentials of `AUTH-001`: device keys and API keys.

Identity exists to serve five things and nothing more. Anything not traceable to one of them is out of scope until it is:

| Owned resource | Source |
|---|---|
| Claimed prefixes in the App Registry | HM-010 |
| Verified custom domains | TLS-006 |
| Concurrent tunnel limits | LIM-001 |
| Rate-limit keys | SEC-007 |
| Audit attribution | OBS-005 |

---

## 1. 認證

2026-09-06 從頭重新設計，取代原本的 device code flow 與三層認證資訊儲存鏈。條號用 `AUTH-` 前綴，
與舊條號無關。

### 1.1 兩種通道金鑰

**AUTH-001** — 能開啟控制通道的金鑰只有兩種：**device key** 與 **API key**。密碼開不了通道。

**AUTH-002** — **device key** 是 CLI 在本機產生的 Ed25519 金鑰對。**私鑰 MUST NOT 離開該台
機器**；註冊時送出的是公鑰。伺服器 **MUST** 只保存公鑰。

伺服器不保存任何可以直接拿去用的秘密。資料庫外洩得到的是公開資訊。

**AUTH-003** — 一台機器一把 device key。撤銷一把 **MUST** 只影響那一台。

**AUTH-004** — **API key** 由使用者在管理介面上建立，供沒有人在場的機器使用（CI、自動化）。
以 `QALUM_HOST` + `QALUM_TOKEN` 成對供給，見 `DESIGN.qalum-cli.md` §9.2。

**AUTH-005** — API key 的形狀，比照同類產品的慣例：

| | 預設 | 說明 |
|---|---|---|
| 秘密長度 | **256 bit** 亂數 | 以 base64url 呈現 |
| 前綴 | 有，固定字串 | 便於在日誌與 secret scanner 中辨識，比照 GitHub 的 `ghp_` |
| 有效期 | **無** | 以撤銷為主要手段（Ollama 的 API key 亦同）。要加有效期是後續增強，不影響現在的形狀 |
| 顯示 | **只在建立時顯示一次** | 伺服器只保存雜湊 |
| 撤銷 | 隨時可撤，立刻生效（`AUTH-032`） | |

### 1.2 CLI 登入

**AUTH-010** — `login` **MUST NOT** 使用 RFC 8628 device authorization grant。沒有 user code，
也沒有輸入碼的頁面。

**AUTH-011** — `login` 的流程：

```
1. 產生或重用金鑰對
2. 向伺服器開一個註冊請求，取得登入 URL 與輪詢用的 handle
3. 開啟瀏覽器，並且**同時把 URL 印出來**
4. 輪詢等待，直到核准、拒絕或逾時
5. 核准者的帳號要求確認碼時（AUTH-026），讀入確認碼並送出
6. 以剛核准的金鑰簽一個請求，問伺服器這把金鑰屬於哪個帳號，並印出來（AUTH-016）
```

**AUTH-012** — URL **MUST** 印在輸出裡，不只是開瀏覽器。SSH 進遠端機器的使用者靠複製這個 URL
到自己的瀏覽器完成登入——他要授權的是**遠端那台機器**的金鑰，而 URL 帶著那把公鑰，所以在哪裡
開都正確。

**AUTH-013** — 完成偵測 **MUST** 用輪詢，**MUST NOT** 用 localhost callback。SSH 場景下瀏覽器
在另一台機器上，callback 會導到錯的地方。

**AUTH-014** — 伺服器 **MUST** 提供手動貼上公鑰的入口，給無法開瀏覽器也無法複製貼上的機器。

**AUTH-015** — device key 在管理介面上 **MUST** 以 hostname（客戶端有提供時）加 key id 標示。

**AUTH-016** — `login` 完成時 **MUST** 印出這台機器綁定到哪個帳號，並記在本機的金鑰檔；
`whoami` **MUST** 顯示它。帳號由 CLI 以剛核准的 device key 簽署 `GET /v1/console/me` 取得
（`AUTH-100`），**MUST NOT** 放進輪詢回應——輪詢只憑 handle，持有登入 URL 的任何人都能輪詢。

核准發生在瀏覽器裡。那個瀏覽器可能登入的是別人的帳號，或是自己的另一個帳號；機器端原本完全看不
出來，之後開的通道就全記在別人名下，直接違背「可追究責任」這個目標。一把金鑰終生只屬於一個帳號，
所以登入時記下的帳號不會過期；取不到時（例如伺服器較舊）只警告，登入仍算成功。但若伺服器以 401／403
拒絕為剛核准的金鑰發 challenge——核准者在核准頁上立刻撤銷了它——`login` **MUST** 視為失敗，
**MUST NOT** 把那把金鑰寫進金鑰檔取代原本可用的那把。

帳號 **MUST** 先印出持有者無法自選的部分：本機帳號的 username、經 IdP 驗證的 email，兩者皆無時用
帳號 id；顯示名稱放在後面的括號裡，並去掉控制字元與雙向文字格式字元。顯示名稱可能來自 IdP 的
`name` claim，也就是帳號持有者自己能改的欄位；單獨顯示時，攻擊者的帳號可以叫做受害者的名字。

### 1.3 瀏覽器登入頁

**AUTH-020** — 登入頁 **MUST** 提供本機帳號（使用者名稱／密碼）登入。

**AUTH-021** — 設定了 OIDC provider 時，登入頁 **MUST** 額外提供以該 provider 登入，並由
**使用者在頁面上選擇**用哪一種。客戶端不做這個選擇。

**AUTH-022** — 對 OIDC provider 走 authorization code flow + PKCE。qalum 在這一段是
**relying party**，**MUST NOT** 對外充當 authorization server。

**AUTH-023** — 登入之後，同一個頁面 **MUST** 讓使用者核准或拒絕正在等待的 device key 註冊。
不論以哪一種方式登入（`AUTH-028`）。

核准與手動貼上公鑰（`AUTH-014`）都會產生一把金鑰，所以比照建立 API key 需要 `apikeys:create`，
**MUST** 要求 permission `devicekeys:create`（`AUTH-074`）；只憑 session 不夠，否則被收回所有
role 的帳號仍能替自己產生金鑰。讀取與拒絕不產生任何東西，只要 session。沒有這個 permission 時，
核准頁 **MUST** 說明原因並保留拒絕。

**AUTH-024** — 待核准的註冊 **MUST** 只對持有其登入 URL（其中的 handle）的人顯示。伺服器
**MUST NOT** 提供列出待核准註冊的介面，包括數量。

註冊端點不需要金鑰，所以在核准之前，把一把待核准的公鑰連到「那台機器前面的人」的，只有它
印出來的那段 URL；而 URL 裡的 handle 同時就是核准它的鑰匙。把待核准清單列給每個已登入的使用
者，等於讓任何人都能把陌生人的機器核准進自己的帳號（之後那台機器開的通道全記在他名下），或
直接拒絕它。2026-10-28 修正前就是這樣。

仍然擋不住的是釣魚：攻擊者自己執行 `login`，把 URL 傳給受害者，受害者一核准，攻擊者的機器就
以受害者的身分開通道。這是「拿 URL 去別處核准」這種流程本身的性質（`AUTH-012` 要的正是這個
能力）。頁面上 **MUST** 提醒：只有這次登入是自己發起的才核准。

擋不住不代表什麼都不做。下面三條對應 OAuth 的 cross-device BCP（draft-ietf-oauth-cross-device-security
§6.1）把措施分成的三類：預防（Prevent）、打斷（Disrupt）、事後補救（Recover）。

核准、拒絕、讀取待核准註冊與手動貼上公鑰（`AUTH-014`）**MUST** 只接受瀏覽器 session，
**MUST NOT** 接受 device key 簽章（`AUTH-100`）。否則一把被釣走的金鑰可以再核准、再貼入別的金鑰，
「立即撤銷」只撤得掉第一把；開了確認碼的帳號，確認碼也會直接交給那把金鑰。

**AUTH-025** — 核准頁 **MUST** 顯示：核准後機器會綁定到哪個帳號（目前登入的帳號，附「不是這個
帳號？登出」）、這個登入請求的來源位址與發起時間。來源位址與檢視者自己的位址**不同**時，頁面
**MUST** 醒目地說明這個請求不是從他目前所在的網路發出，除非他正在自己登入另一台機器（例如透過
SSH），否則應拒絕。兩者**相同**時 **MUST NOT** 顯示任何「安全」之類的字樣。

對應 BCP §6.1.14（User Experience：清楚呈現是誰、從哪裡發起，讓拒絕容易）與 §6.1.1（Establish
Proximity：同一網路是一種鄰近訊號）。兩個位址都由同一個 resolver 依 §7 的規則取得，所以「不同」
是真的不同；但「相同」證明不了什麼——沒設信任代理時，兩個請求看起來都來自代理本身。位址在匿名
的 register 請求抵達時就記下，因為之後再也沒有人看得到那台機器。

**AUTH-026** — 每個帳號 **MAY** 開啟「核准新裝置時要求確認碼」，設定存在伺服器（預設關閉）。開啟
後，以該帳號核准時，伺服器 **MUST NOT** 立刻建立 device key；它產生一組確認碼，**只顯示給核准者
一次**，只保存其 SHA-256，並把註冊轉為等待確認。CLI 必須送出這組碼，伺服器比對相符才建立金鑰。
錯碼最多 5 次，用完即拒絕這筆註冊。核准者在確認前 **MUST** 能取消。設定 **MUST** 只能從瀏覽器
session 變更，不接受 device key 簽章——它守的正是 device key。

確認碼的方向與 RFC 8628 的 user code 相反：由伺服器顯示、在被授權的那台機器上輸入（BCP §6.1.16
Request Initiation Verification）。被騙去核准別人 login 的人，手上拿到的是攻擊者沒有的碼；攻擊
者要完成登入，還得再騙他把碼交出來（頁面因此寫明 qalum 不會在別處索取這組碼）。它只防開了這個
設定的帳號，沒開的帳號仍是一鍵核准。

這個設定**只作用於 device key 登入**（`qalum login`）。API key 由使用者自己在管理介面建立
（`AUTH-004`），沒有「別人核准」這一步，確認碼在那裡沒有意義；API key 的建立、以
`QALUM_TOKEN` 開通道、手動貼上公鑰（`AUTH-014`，貼的人已在自己的 session 裡）都不經過它。

**AUTH-027** — 核准成功後，頁面 **MUST** 立刻提供撤銷這把金鑰的動作；經確認碼完成的登入，頁面在
CLI 送出確認碼、金鑰產生之後同樣提供。console 的做法是金鑰一產生就把使用者帶到「我的金鑰」，在那裡
提供這個動作；剛核准的是哪一把只經由瀏覽器的 history state 傳過去，**MUST NOT** 從網址讀取，否則
一條連結就能讓頁面宣稱一筆沒發生過的核准。重新整理之後是一般的金鑰清單。device key **MUST** 記錄它來自哪個位址（`registered_from`），
並在擁有者的金鑰清單上與建立時間一起顯示。核准的稽核事件 **MUST** 帶上註冊來源與核准者兩端的
位址；經確認碼完成時，金鑰產生的那一刻另寫一筆帶 key id 的事件，確認碼用盡也寫一筆。

對應 BCP §6.1.6（Detect and Remediate）。BCP 那一節講的是通知資源伺服器；qalum 自己就是資源
伺服器，撤銷立即關閉通道（`AUTH-032`），所以補救直接放在核准後落地的金鑰清單上。寄信
通知不在範圍內（§8：outbound email）。匿名的 register 本身不寫稽核：那等於讓任何人往 append-only
的雜湊鏈裡灌資料。

**不採用：每個帳號的核准次數上限。** BCP §6.1.11（Rate Limits）講的是限制請求的頻率——要碼的次數、
發給同一個人的請求數——不是限制核准的次數；註冊端點的請求頻率依 `SEC-007` 屬於邊緣代理。釣魚只需
要被害人核准一次，次數上限擋不到；它只會擋到正常換機器的人。

**AUTH-028** — 以 OIDC 登入時，登入完成後 **MUST** 回到發起登入的那個 console 頁面，包括它的
query（核准頁的 handle 就在那裡）；首次登入先經過建立或綁定帳號（`AUTH-050`）時亦同。回跳位址
**MUST** 只接受 console 自己的路徑：以單一 `/` 開頭、不含 scheme 與主機、不含反斜線、`..` 與
控制字元；不合格就忽略，回到 console 首頁，登入照常完成。回跳位址存在已簽章的交易 cookie 裡，
**MUST NOT** 送給 IdP。

本機密碼登入不離開頁面，原本就會留在原處；OIDC 則一律回到 `/console/`，核准頁的 handle 在途中
遺失，使用者只能回終端機重開 URL。公開服務最主要的登入方式很可能正是這一條。

### 1.4 通道認證

**AUTH-030** — 建立控制通道時，伺服器 **MUST** 發出挑戰，客戶端以私鑰簽署，伺服器以註冊的
公鑰驗證。API key 則直接比對。

**AUTH-033** — device key 簽署的內容 **MUST** 包含 audience：客戶端所連的伺服器名稱（host，
小寫、去掉 port 與結尾的點，IDN 轉成 punycode；定義在 `pkg/protocol` 的 `Audience`）。伺服器
**MUST** 只接受 audience 等於自己 Control Host 的簽章。

少了 audience，簽章只證明「持有這把私鑰的人要過一個 nonce」：一台客戶端被指向的伺服器，可以
把客戶端為它簽的東西轉送給另一台伺服器。官方 CLI 每台伺服器各用一把金鑰（`AUTH-003`），所以
原本不受影響；但安全性不能建立在客戶端的慣例上，第三方客戶端若跨伺服器共用金鑰就會中招。
不比對 port，理由與 host 路由相同：伺服器在邊緣代理之後無從得知客戶端連的是哪個 port，而它的
認證端點本來就只在 Control Host 上提供（不論 port）。

**AUTH-031** — 通道存續期間 **MUST NOT** 定期重新驗證。

**AUTH-032** — 撤銷金鑰時，伺服器 **MUST** 主動關閉該金鑰持有的連線，**立刻生效**。

不重驗是因為權威在伺服器自己的金鑰表裡，而連線也握在伺服器手上——要斷直接關掉，不需要繞一圈
等對方重簽。定期重驗只在權威位於外部、可能在別處被撤銷時才有價值。

### 1.5 使用者與身分來源

**AUTH-040** — qalum **MUST** 自行保有使用者。OIDC provider 是掛在使用者身上的一種登入
方式，不是使用者的權威來源。

**AUTH-041** — 一個使用者可以有：**至多一組本機密碼**、**任意多個外部身分**（每個是一組
`(issuer, subject)`）、任意多把 device key、任意多把 API key。

**AUTH-042** — 只有外部身分、沒有密碼的使用者，只能以該 provider 登入。這是設計的結果，不是
缺陷。

### 1.6 OIDC 首次登入

**AUTH-050** — OIDC 回來後以 `(issuer, subject)` 尋找使用者。找不到時 **MUST** 提供兩條路：
**建立新帳號** 或 **綁定既有帳號**。

**AUTH-051** — 綁定既有帳號 **MUST** 要求輸入該帳號的密碼。綁定成功後，該 `(issuer, subject)`
記到既有使用者上。

**AUTH-052** — 「建立新帳號」由設定決定，三選一：**自動註冊** ／ **手動核准** ／ **完全禁止**。
部署有一個預設值；每個 OIDC 提供者 MAY 設定自己的值覆寫它（沒設就沿用預設）。以哪個提供者為準，
看這次登入所經過的那一個，並在建立帳號的當下重新讀取；提供者已不存在時視為完全禁止。

**AUTH-053** — 這個設定 **只管建立新帳號**。**綁定既有帳號在三種模式下都 MUST 可行**——它不
產生新使用者，而且使用者必須提出既有帳號的密碼，等同自我授權。

**AUTH-054** — 手動核准模式下，首次登入產生一筆**待核准**的使用者紀錄；管理介面 **MUST** 能
列出待審項目並核准或拒絕。

### 1.7 停用與刪除

**AUTH-060** — 停用與刪除 **MUST** 兩者都有。

**AUTH-061** — 停用或刪除一個使用者時，**MUST 立刻刪除該使用者建立的所有通道**，不論該通道是
用 device key 還是 API key 開的。

**AUTH-062** — 刪除使用者時，歷史紀錄 **MUST** 保留一份當時的顯示名稱快照，使紀錄在使用者消失
之後仍然讀得懂是誰。

**AUTH-063** — `device_key` 與 `api_key` 表 **MUST NOT** 對 `principal` 設外鍵，與 `session`、
`audit_event` 一致。

理由是 schema 自己已經寫下的那一條：`session` 與 `audit_event` **刻意**不對 principal 設外鍵，
因為「刪除使用者不能毀掉稽核軌跡」。這兩張金鑰表同樣承載歷史——`session` 列會指名是哪一把金鑰
開的（`AUD-001`），所以金鑰列必須活得比 principal 久：金鑰是**撤銷**而非刪除（保留
`revoked_at`），列還在，有外鍵的話 `DELETE FROM principal` 就永遠違反約束。v0.1 的 `credential`
表正是這樣讓刪除使用者失敗的；那張表屬於 `AUTH-001` 取代的 `pth_` 模型，schema 12 已移除。

**AUTH-064** — 刪除的順序 **MUST** 是：撤銷該使用者的所有金鑰 → 刪除密碼 → 刪除 principal。
先刪 principal 會在第一句就失敗，而且失敗發生在通道已經被關閉之後，留下「通道斷了、帳號還在、
重試永遠失敗」的半途狀態。

### 1.8 權限

**AUTH-070** — 授權採授予來源（permission provider）的形狀，行為以 ABP 的 permission 系統為準：
permission 授予給「某個授予來源底下的一個 key」；帳號持有哪些 role 是 identity 的紀錄，兩者不串成連續的多對多。

- 授予只有一種形狀：`(permission, provider, provider_key)`，存在 `permission_grant`，三欄合起來唯一。
  有兩個授予來源：`role`，key 是 role 名稱；`user`，key 是帳號 ID，也就是直接授予帳號本身。
- 檢查分兩步：每個授予來源先從已驗證的呼叫者算出它的 key（`role` 給出這個帳號持有的 role，`user`
  給出帳號自己的 ID），再用這組 key 一次查出所有授予。有效權限是這些授予的聯集；沒有「拒絕蓋過授予」
  （ABP 內建的授予來源也只回「授予」或「未定」）。
- 一筆授予只有在它的 permission 有定義、沒有停用、而且定義允許這個授予來源時才算數（ABP 的
  `PermissionChecker`）。
- 權限這一側不認識 role：誰持有哪個 role 記在 `principal_role`（含 OIDC claim 授予的 `source`），只有
  `role` 授予來源讀它。帳號 ↔ role 仍是多對多。刪除帳號時一併刪除直接授予它的權限。
- 要讓 permission 能授予新一種對象，就新增一個授予來源，不新增 join 表。每筆授予都帶著授予來源，查得出
  權限從哪裡來。
- permission 的定義在程式碼裡，唯讀：名稱、功能分類、資源範圍、上層權限（Parent）、允許的授予來源
  （Providers，空白表示全部）、是否停用，以及 `user` 是否預設持有（`AUTH-074`）。

role 只經由指派與移除改變。修改帳號的其他欄位（例如顯示名稱）**MUST NOT** 改動任何 role：移除的
role 不會因此被補回，以 role 指派的管理員也不會因此被降權。principal 上舊的 `is_admin` 欄位只是
「是否持有 `admin` role」的另一種寫法：讀取時由 role 推導；寫入時只有與目前持有的 role 不同才指派
或移除 `admin`，不碰其他 role。2026-10-30 修正前，每次更新都依那個欄位重寫 role，改名會補回 `user`、
拿走沒有旗標的 `admin`（包括唯一的管理員，繞過 `CN-024`）。

**AUTH-071** — 預設出貨兩個 role：**admin** 與 **user**。新帳號建立時取得 `user`。`admin` 預設持有每一項
permission；`user` 預設持有 `AUTH-074` 表中標 ✓ 的。內建 role 的預設授予在每次 schema 升級時補上缺少的
（ABP 的 permission data seeder 也只補不收）；之後可依 `AUTH-075` 修改。

**AUTH-072** — 程式碼 **MUST** 檢查 permission，**MUST NOT** 檢查 role。加入新的 role 不應該
需要回頭修改每一處角色判斷。

**AUTH-073** — permission 的命名採 `資源:動作`，與 Grafana 的 RBAC 一致（`dashboards:read`、
`teams:delete`、`users.authtoken:read`）。牽涉「自己的」與「別人的」的操作，以 `.any` 後綴
區分：沒有後綴代表只作用於自己。

**AUTH-074** — 出貨的 permission 集合，依功能分類排列（主控台照這個順序分組）：

| permission | 動作 | 功能分類 | 資源範圍 | admin | user |
|---|---|---|---|:--:|:--:|
| `tunnels:read` / `tunnels:close` | 列出、關閉**自己的**通道 | 通道管理 | 僅自己 | ✓ | ✓ |
| `tunnels:read.any` / `tunnels:close.any` | 對**任何人的**通道 | 通道管理 | 所有使用者 | ✓ | |
| `apikeys:create` / `apikeys:read` / `apikeys:revoke` | 建立、列出、撤銷**自己的** API key | API 金鑰 | 僅自己 | ✓ | ✓ |
| `apikeys:read.any` / `apikeys:revoke.any` | 對**任何人的** API key | API 金鑰 | 所有使用者 | ✓ | |
| `devicekeys:create` | 為**自己的**帳號核准 device key 登入、手動貼上公鑰（`AUTH-023`、`AUTH-014`） | 裝置金鑰 | 僅自己 | ✓ | ✓ |
| `devicekeys:read` / `devicekeys:revoke` | 列出、撤銷**自己的** device key | 裝置金鑰 | 僅自己 | ✓ | ✓ |
| `devicekeys:settings` | 變更**自己的** device key 登入設定：核准時是否要求確認碼（`AUTH-026`） | 裝置金鑰 | 僅自己 | ✓ | ✓ |
| `devicekeys:read.any` / `devicekeys:revoke.any` | 對**任何人的** device key | 裝置金鑰 | 所有使用者 | ✓ | |
| `users:create` / `users:read` / `users:write` | 建立、檢視、修改使用者 | 使用者管理 | 所有使用者 | ✓ | |
| `users:suspend` / `users:delete` | 停用、刪除 | 使用者管理 | 所有使用者 | ✓ | |
| `users:approve` | 核准或拒絕待審的 OIDC 註冊（`AUTH-054`） | 使用者管理 | 所有使用者 | ✓ | |
| `users.permissions:write` | 檢視並修改**直接授予帳號**的權限（`AUTH-075`） | 使用者管理 | 所有使用者 | ✓ | |
| `roles:assign` | 指派 role | 角色與權限 | 所有使用者 | ✓ | |
| `roles.permissions:write` | 檢視並修改**授予角色**的權限（`AUTH-075`） | 角色與權限 | 系統管理 | ✓ | |
| `roles:write` | 新增、修改（改名、說明）、刪除**自訂** role；`builtin` 的 role 不能改刪 | 角色與權限 | 系統管理 | ✓ | |
| `identities:bind` | 綁定**自己的**外部身分 | 身分綁定 | 僅自己 | ✓ | ✓ |
| `remote:enable` | 讓**自己的**機器配對、建立並維持 Remote 連線（`RM-003`；另外要求 Remote 資格 `RM-001`） | 遠端操作 | 僅自己 | ✓ | ✓ |
| `remote:use` | 從主控台開關**自己的**機器上允許的連線、查操作結果（`RM-003`；另外要求 Remote 資格 `RM-001`） | 遠端操作 | 僅自己 | ✓ | ✓ |
| `remote:configure` | 從主控台新增、修改、刪除**自己的**機器上使用者層的連線（`RM-080`；上層權限 `remote:use`；裝置另須開著管理連線開關） | 遠端操作 | 僅自己 | ✓ | |
| `remote:manage` | Remote 的系統預設、每個帳號的設定，以及**任何人的**配對裝置（`RM-003`） | 遠端操作 | 系統管理 | ✓ | |
| `audit:read` / `audit:export` | 讀取、匯出稽核 | 稽核紀錄 | 系統管理 | ✓ | |
| `settings:write` | 修改系統設定（含註冊模式三段） | 系統設定 | 系統管理 | ✓ | |

功能分類與資源範圍是定義的一部分，不從名稱推：`users:*` 沒有 `.any` 後綴，作用的卻是所有使用者。
新增一項 permission，是在定義（`identity.PermissionDefinitions`）加一項、補上主控台三語文字，並升
`SchemaVersion`，seed 才會在既有的資料庫把它授予內建 role。

上層權限：關閉、建立、撤銷、設定類的權限掛在同一資源的讀取權限之下（例如 `tunnels:close` 在
`tunnels:read` 之下，`tunnels:close.any` 在 `tunnels:read.any` 之下，`users:*` 在 `users:read` 之下，
`audit:export` 在 `audit:read` 之下）。如同 ABP，server 檢查時不要求上層權限；主控台授予子權限時一併授予
上層權限，撤銷上層權限時一併撤銷其下的權限。

**AUTH-075** — 授予可以修改，行為以 ABP 的 permission management 為準（`GET`／`PUT
/v1/console/admin/permission-grants?provider=&key=`）：

- 每個授予來源有自己的權限：`role` 需要 `roles.permissions:write`，`user` 需要 `users.permissions:write`
  （ABP 的 ProviderPolicies）。讀與寫用同一個權限。
- `GET` 列出這個授予來源能授予的每個權限（已停用或不允許這個來源的不列），標出是否已授予、從哪些授予而來；
  查帳號時，它持有的 role 的授予也列出來。
- `PUT` 只改列出的權限，只寫和現況不同的部分。未定義的權限略過；停用的、或定義不允許這個授予來源的，整批拒絕。
- 呼叫者只能授予或撤銷自己持有的權限：其他的從請求中略去，並在 `GET` 標為不可編輯（ABP 以 admin role
  豁免；Qalum 不檢查 role 名稱（`AUTH-072`），admin 預設持有全部，結果相同）。
- 撤銷後若沒有任何啟用中的帳號持有 `roles:assign` 或 `roles.permissions:write`，整批拒絕（`CN-024`）：
  否則沒有人能再指派角色或把權限加回去。
- 每一筆授予與撤銷各寫一筆稽核：`permission_granted`／`permission_revoked`，含權限、授予來源與 key。

`.any` 的讀取受 `CN-083` 約束：管理員調閱他人明細本身要寫入稽核。

### 1.9 第一個管理員

**AUTH-080** — 第一個管理員來自**部署設定**（`seed:` 區塊）。依 `CFG-006`／`CFG-007`，該區塊
的每個鍵自動可由 `QALUM__SEED__…` 環境變數提供。

**AUTH-081** — **MUST NOT** 為此另外發明裸環境變數。`CFG-006` 要求三個設定來源共用同一個鍵
命名空間。

**AUTH-082** — seed **MUST** 在**沒有任何啟用中的管理員**時套用。這一條同時涵蓋首次啟動與
「管理員把自己鎖死」兩種情況，而且**不會覆蓋使用者自行改過的密碼**——那種情況下存在啟用中的
管理員，條件不成立。

**AUTH-083** — 另提供一個明示的重置開關（例如 `seed.resetAdmin`），設定後於該次啟動強制套用，
**MUST** 寫入稽核。這是忘記密碼時的回復途徑。

**AUTH-084** — 沒有設定 seed 且沒有任何管理員時，伺服器 **MUST** 正常啟動並輸出明確警告，
指出應設定哪些鍵。**MUST NOT** 內建預設密碼。

設定值本身如何以檔案、環境變數或命令列提供，見邊緣代理規範的 `CFG-005`…`CFG-007`。

## 2. Data Model

Credentials are separated from principals because a user holds several — a device key for each machine they ran `qalum login` on (`AUTH-003`), and API keys for CI (`AUTH-004`) — and revoking one must not disturb the others.

```text
user
├── id                     internal, stable
├── display_name
├── status                 active | pending_approval | suspended
├── created_at
│
├── password               0 或 1（本機帳號）
│
├── identity × N           外部身分
│   ├── issuer             OIDC issuer URL
│   └── subject            sub claim
│
├── device_login_confirmation  核准 device key 時是否要求確認碼（AUTH-026）
│
├── device_key × N
│   ├── id                 key id
│   ├── public_key         Ed25519 公鑰（伺服器只存這個）
│   ├── hostname           客戶端提供時
│   ├── registered_from    產生它的 login 的來源位址（AUTH-027）
│   ├── created_at
│   ├── last_used_at
│   └── revoked_at
│
├── api_key × N            使用者在管理介面建立
│
└── role × N               多對多；role 再對 permission 多對多
```

**ID-010** — 一筆**外部身分**以 `(issuer, subject)` 為鍵，**MUST NOT** 以 email 為鍵。一個使用者可以持有多筆（`AUTH-041`）；使用者本身有自己的 id，不由任何一個身分來源決定。

Three independent reasons: email changes; some directories reassign a departed employee's address to a successor; and `sub` is unique only within an issuer, so multi-provider deployments need the issuer in the key regardless.

**ID-011** — `email` is display-only. The server MUST NOT grant anything on the basis of an email claim unless `email_verified` is true. Some providers let users set an arbitrary unverified address, which would otherwise be an impersonation path.

**ID-012** — 本機帳號是掛在使用者身上的**一組密碼**（`AUTH-041`），不是一筆 `issuer = "local"` 的身分列。兩條登入路徑最後都解析到同一個使用者，所以授權只有一條程式路徑。

### 2.1 Sessions and Audit

Session records are the project's primary deliverable, not a byproduct (specification §1.0, §13). They are stored relationally so that "who used what, when, and for how long" is a query rather than a log-reconstruction exercise.

```text
session
├── id
├── principal_id           surviving reference — see ID-016
├── principal_label        snapshot of display name at session time
├── credential_id
├── requested_prefix
├── allocated_prefix
├── started_at             UTC
├── ended_at               NULL while open
├── end_reason             client_closed | revoked | server_shutdown | timeout | error
├── client_address
├── client_address_trusted whether §7 resolution came from a trusted hop
├── bytes_in / bytes_out
└── request_count

audit_event
├── id
├── occurred_at
├── principal_id / credential_id     nullable — failed auth has no principal yet
├── event_type
├── detail                            JSON, subject to AUD-016
└── prev_hash / hash                  AUD-011 chain
```

**ID-014** — A session row is inserted when the tunnel opens (AUD-002), and updated on close. A row with `ended_at` NULL and no live Control Channel indicates an unclean shutdown, and MUST be reconciled on startup by setting `end_reason = error` rather than left indefinitely open.

**ID-015** — Reconnection within the grace period (HM-015) updates the existing session row. It MUST NOT insert a new one (AUD-003).

**ID-016** — `principal_id` in session and audit tables MUST NOT have a cascading foreign key to `principal`. Deleting a principal (ID-051) leaves audit rows intact with the identifier and the label snapshot (AUD-012). Enforce with a lint or schema test; a well-meaning `ON DELETE CASCADE` added later would silently destroy the audit trail.

### 2.2 Storage

**ID-013** — SC-001 fixes v0.1 at a single instance, so an embedded database is appropriate. SQLite via a pure-Go driver (`modernc.org/sqlite`) preserves the single static binary; cgo would forfeit it. SQLite remains the default. The schema and every query go through one ORM (Ent), so PostgreSQL and MySQL can be selected instead without a second code path; the schema is defined in code (`internal/db/ent/schema`) and versioned by `db.SchemaVersion` (ID-019).

Relational storage rather than key-value is warranted by referential integrity across principal → app → domain → session, transactional delete semantics (ID-052), and indexed audit queries over time ranges.

**ID-017** — WAL mode MUST be enabled. Audit writes occur on every session open and close while queries may run concurrently; the default rollback journal would serialise them.

**ID-018** — Audit tables MUST be writable only through an append-only path in the data layer (AUD-010). No `UPDATE` or `DELETE` statement against `audit_event` may exist outside the retention job (AUD-013).

The path is enforced by the data layer's client, not by database triggers: every mutation of `audit_event` goes through one client whose hook refuses updates and refuses deletes unless the retention job's context allows them. A statement issued directly against the database handle is not refused; the hash chain (AUD-011) is what detects it afterwards. Where the database supports roles (PostgreSQL, MySQL), the application's role SHOULD hold INSERT and SELECT on `audit_event` only. The chain is ordered by a unique, application-assigned `seq`; a writer that loses a race for the head fails on the duplicate `seq` and retries.

**ID-019** — Schema migrations MUST be versioned and applied at startup, refusing to start on an unknown future version rather than operating against a schema it does not understand.

### 2.3 Login state cache

資料庫存的是要留下來的東西。登入過程中有三樣東西只活幾秒到幾分鐘，而且有兩樣是匿名端點寫入的：
device key 簽署的 challenge（60 秒）、待核准的註冊（10 分鐘）、密碼節流的計數（ID-022，連同保留
30 天的「熟悉來源」標記）。

**ID-080** — 這三樣 **MUST NOT** 存在資料庫。它們存在登入狀態快取：沒設 `cache.url` 時是這個
行程的記憶體，設了時是 Redis（`redis://`、`rediss://`、`unix://`，Redis／Valkey 相容）。

**ID-081** — 快取故障 **MUST** fail closed：回 503 `unavailable`。**MUST NOT** 報成 challenge
過期（409）、金鑰無效（401）或密碼錯誤——客戶端會照著一個不是真的理由去做事。

**ID-082** — 設了 `cache.url` 但啟動時連不上，伺服器 **MUST** 拒絕啟動，錯誤訊息指名
`cache.url` 且遮蔽密碼。改用記憶體繼續會悄悄把一個以為共用登入狀態的部署變成不共用的。

**ID-083** — 待核准的註冊在到期後再保留 10 分鐘（讓 CLI 能再輪詢一次知道結果），之後由快取自行
遺忘：Redis 以 key 的到期時間，記憶體以定期清理。兩種實作 **MUST** 都有總量上限（10 萬筆），
滿了回 503，而不是讓匿名的 register 端點把行程撐爆、或把 challenge 與密碼節流共用的快取塞滿。
記憶體模式下伺服器重啟會讓進行中的 login 失效，CLI 會被告知重新執行。

**ID-085** — Redis **MUST** 至少是 6.2（`SET … PXAT`）；啟動時檢查，較舊的版本拒絕啟動。每次快取
呼叫有短的逾時（連線 2 秒、讀寫 1 秒、重試 1 次，`cache.url` 的參數可以覆寫），快取不回應時登入
相關請求很快得到 503，而不是卡住數十秒。

**ID-086** — 能寫入這個 Redis，就能讓任何帳號多出一把金鑰：待核准註冊的紀錄（包括核准者與確認碼
的雜湊）沒有另外簽章，伺服器信任其內容。Redis 的存取權限 **MUST** 與資料庫同級對待：專用的實例
或 database、設定密碼或 ACL、只在內部網路開放，跨主機時用 `rediss://`。

**ID-084** — 各 store 的不變量是介面契約，不是某個實作的細節：每把 key 最多 8 個未兌換的
challenge、最舊的被淘汰、過期不可兌換、恰好兌換一次；一筆註冊的決定只發生一次（原子的
讀－改－寫）；節流依 ID-022 的規則。每個實作 **MUST** 通過同一套契約測試
（`internal/identity/identitytest`）。

核准跨兩個 store：決定在快取裡先搶占（pending → approving），之後才以公鑰為鍵**冪等**地寫入
device key。同時核准與拒絕時，勝負在寫資料庫之前就決定，輸的一方不會留下金鑰。搶占之後的步驟不再
受請求本身的生命週期影響（瀏覽器在途中關閉不會讓它停在半途）。剩下的窗口是「兩步之間行程崩潰或
快取斷線」：金鑰已寫入、註冊還停在 approving。輪詢時發現同一把公鑰已經屬於核准者，就把註冊補成
approved，CLI 照常拿到 key id。

這是 `SC-004` 水平擴充的前置作業，不是它的全部：設定 Redis 後登入狀態可以在實例之間共用、重啟不
遺失，但通道登錄、prefix 分配與 SQLite 仍然在單一實例上。在 `SC-004` 規範那些之前，部署仍然只能跑
一個實例。

---

## 3. 本機帳號、金鑰與撤銷

新設計（§1）定義了登入流程與金鑰形式；這一節是**不隨登入流程改變**的部分：密碼怎麼存、認證
怎麼節流、金鑰怎麼撤。條號沿用原本的編號，因為 console 與邊緣代理規範都在引用。這一節說的「金鑰」
（credential）一律指 `AUTH-001` 的兩種：device key 與 API key。

**ID-020** — The server MAY support local username/password accounts, controlled by `auth.localAccounts` and **enabled by default** so a fresh deployment is usable without an external IdP.

**ID-021** — Passwords MUST be hashed with Argon2id. Unlike an API key's secret (`ID-031`), a password is low-entropy and human-chosen, so a memory-hard function is required.

**ID-022** — Password authentication MUST be rate-limited per account and per source address, with exponential backoff. This is the one place in QALUM where online guessing is viable.

具體規則（`internal/identity/throttle.go`）：只計**失敗**。每次嘗試同時計入三種計數，各自退避：

- **配對**（這個帳號、從這個來源）：前 5 次失敗不等待，之後每多一次失敗，下一次嘗試要等的時間從
  1 秒起倍增，上限 15 分鐘。陡峭的退避在這裡：誰猜錯，誰等。
- **來源**（這個來源、所有帳號）：前 20 次不等待，之後同樣倍增。擋的是拿同一組密碼試很多帳號。
- **帳號**（這個帳號、所有來源）：前 100 次不等待，之後同樣倍增。擋的是分散到很多位址的猜測；
  100 是 NIST SP 800-63B-4 §3.2.2 對單一驗證器連續失敗次數的上限。

IPv6 位址以所在的 /64 為一個來源；來源帶 port 時不看 port。沒有來源位址的嘗試不計來源，同一個帳號的
這類嘗試共用一個配對。最後一次失敗 1 小時後計數歸零。

**熟悉的來源**：帳號 30 天內曾從某個來源成功登入，從那個來源嘗試時不必等「帳號」的計數（仍然計入，
也仍要等自己的配對與來源）。分散式的猜測讓帳號計數超過門檻之後，新的來源都要等，擁有者平常登入的
地方不受影響。NIST 同一節把 IP 位址列為降低合法使用者被鎖在外面的調適技術之一。

一次嘗試在比對密碼**之前**先「預約」：檢查三種計數都不必等待、並先把這次記為失敗，兩件事在同一個
原子步驟裡完成；密碼正確時清除配對的計數、把配對標為熟悉，並把這一次還給來源與帳號。先查、比對完
再記，會讓同時送出的一批嘗試全都看到「不必等待」。成功不清除來源與帳號**先前**的失敗：來源的，否則
攻擊者用自己的帳號登入一次就能洗掉來源的紀錄；帳號的，因為那是別人的猜測，擁有者一登入就清掉，等於
再送分散式的攻擊者 100 次。這一點與 NIST 該節「成功後 SHOULD 不再計入先前的失敗」不同：熟悉的來源
已經讓擁有者不受帳號計數影響，清掉它只會幫到攻擊者。

這套規則的代價：

- 分散式的攻擊讓帳號計數超過門檻後，擁有者從**新的**來源（換了網路、換了裝置）登入也要等，直到攻擊
  停止後一小時。
- 和擁有者共用同一個來源的人（同一個 NAT、同一個 /64）猜錯時，擁有者也要等：他們在同一個配對裡。
- 記憶體模式下，伺服器重啟會忘掉熟悉的來源，擁有者下一次成功登入前，從平常的地方登入也要等帳號計數。
- 伺服器在代理後面卻沒有設定 `proxy.trustedProxies` 時，所有人共用同一個來源：任何人一小時二十次
  失敗就讓大家都要等，任何人對一個帳號錯五次就讓那個帳號的擁有者要等，熟悉的來源也失去作用。部署
  文件中警告。

不存在的帳號照樣計數，等待時間因此不洩漏帳號是否存在。被拒的嘗試回 429，
`Retry-After` 是實際的等待秒數。計數存在登入狀態快取（§2.3）：多個實例共用 Redis 時共用計數，
N 個實例不再是 N 倍的猜測次數。快取連不上時拒絕嘗試（503）：不經節流的密碼比對正是這一條要防的。

**ID-023** — The server MUST NOT accept passwords over the Control Channel. A password signs in to the console (`AUTH-020`) and is never exchanged for a tunnel credential (`AUTH-001`): the Control Channel only ever sees a device key's signature or an API key.

**ID-031** — API key 的秘密 MUST carry at least 128 bits of entropy and MUST be hashed with SHA-256（`AUTH-005` 訂為 256 bit）。device key 沒有秘密可存——伺服器只保存公鑰（`AUTH-002`）。原文：The secret MUST carry at least 128 bits of entropy and MUST be hashed with SHA-256. Argon2id and bcrypt are designed for low-entropy inputs; applying them to a high-entropy random value adds CPU cost on every connection and no security.

**ID-032** — device key 一台機器一把（`AUTH-003`），以 hostname 加 key id 標示，可另加標籤（`AUTH-015`）；API key 以建立時給的標籤加 key id 標示（`AUTH-004`）。所以 `revoke` 是針對一把的有意義操作，不是「全部登出」。原文：Every credential is scoped to one device and carries a user-supplied or inferred label, so `revoke` is a meaningful operation rather than a logout-everywhere.

**ID-033** — The server MUST record `last_used_at`. It is the only sound basis for identifying credentials that should be pruned.

**ID-034** — Revocation MUST terminate Control Channels currently authenticated by that credential. The server maintains a credential → active channel mapping and closes affected channels on revoke.

Checking only at handshake would make revocation ineffective for exactly the sessions that matter — a channel established before revocation can outlive it by days.

**ID-035** — Channels closed by revocation MUST use a close code distinguishable from transport failure, so the client enters the terminal `failed` state (CLI-003, CD-021) rather than backing off and retrying against a credential that will never work again.

**ID-036** — Suspending a principal MUST have the same immediate effect across all of its credentials.

**ID-070** — 登入頁 MUST NOT be reachable through a Tunnel Domain, only through the Control Host (HM-005). A page that authenticates users must never be servable from a hostname a user can allocate.

---

## 5. Provisioning

**ID-040** — OIDC 回來後，`(issuer, subject)` 找不到對應使用者時走 `AUTH-050`：頁面上讓使用者
在**建立新帳號**與**綁定既有帳號**之間選擇。沒有「認證成功就自動有帳號」這條隱含路徑。

**ID-041** — 「建立新帳號」由 `identity.registration` 決定，三選一（`AUTH-052`）：

| 值 | 行為 |
|---|---|
| `auto` | 直接建立，狀態 `active` |
| `approval` | 建立一筆 `pending_approval` 的使用者，等管理員核准（`AUTH-054`） |
| `disabled` | 拒絕建立，訊息指向管理員 |

**預設 `approval`。** `auto` 會讓任何持有該 provider 帳號的人在個人部署上拿到通道；`disabled`
則讓一個沒有既有帳號的新人完全無路可走，連留下待審紀錄都不行。要改成另外兩種，在設定檔寫
`identity.registration: auto`，或以 `QALUM__IDENTITY__REGISTRATION=auto` 提供（`CFG-006`）。

**綁定既有帳號在三種模式下都可行**（`AUTH-053`）——它不產生新使用者。

**每個 provider 各自覆寫。** `identity.registration` 是預設；`identity.providers[].registration`
（`QALUM__IDENTITY__PROVIDERS__<n>__REGISTRATION`）與 console 建立的 provider 的
`registration` 欄位可以只對那一個 provider 覆寫它，值同樣是三選一，空白＝沿用預設。`auto` 因此
成為「信任這個 provider」的聲明，而不是整個部署的態度。值不是三種之一時，設定檔啟動失敗、console
存檔回 400，不退回預設。

**ID-042** — A provider MAY carry claim conditions. A principal is provisioned only if every condition matches:

```yaml
identity:
  providers:
    - id: google
      issuer: https://accounts.google.com
      clientId: ...
      clientSecret: ...
      allowedClaims:
        hd: example.com
```

**ID-043** — Claim conditions MUST be evaluated on every authentication, not only at provisioning. A user who leaves the domain must lose access without an administrator noticing.

### 5.1 Provider configuration

```yaml
identity:
  localAccounts: true         # 預設 true（ID-020）
  registration: approval      # auto | approval | disabled，預設 approval（ID-041）

  providers:
    - id: keycloak
      issuer: https://kc.example.com/realms/main
      clientId: qalum
      clientSecret: ...
      registration: auto          # 選填，覆寫上面的預設（ID-041）

    - id: google
      issuer: https://accounts.google.com
      clientId: ...
      clientSecret: ...
      allowedClaims:
        hd: example.com

  claimMapping:
    displayName: name
    quotaTier: qalum_tier      # optional; drives quota
```

**ID-044** — Endpoints and JWKS are discovered from `<issuer>/.well-known/openid-configuration`. Individual endpoints MUST NOT be configured by hand.

**ID-045** — JWKS MUST be cached with a bounded refresh. An unknown `kid` MAY trigger a refresh, but refreshes MUST be rate-limited: an unthrottled refresh-on-unknown-kid is a denial-of-service path against both QALUM and the provider.

**ID-046** — The server MUST validate `iss`, `aud`, `exp`, `nonce`, and the signature. Validation failure is refusal, never a downgrade to an unverified path.

**ID-047** — Claim-to-quota mapping is optional and one-directional: QALUM reads claims and never writes to the provider. Tiering by directory group is a benefit of the Relying Party position and requires no QALUM-side group model.

---

## 6. Administration

```bash
# 使用者
qalum admin user list [--status active|pending|suspended] [--json]
qalum admin user show <id>
qalum admin user modify <id> [--display-name <s>]
qalum admin user set-password <id> [--force]                   # 本地帳號；密碼從終端機或 stdin 讀，不接受參數
qalum admin user suspend <id> [--reason <s>] [--force] | resume <id>
qalum admin user delete <id> [--force]
qalum admin user approve <id> | reject <id> [--reason <s>] [--force]     # AUTH-054

# role
qalum admin role list
qalum admin role grant <user-id> <role>                        # roles:assign
qalum admin role revoke <user-id> <role> [--force]

# 金鑰
qalum admin devicekey list <user-id> [--json]                  # 自己的見主控台「我的金鑰」
qalum admin devicekey revoke <user-id> <key-id> [--reason <s>] [--force]   # 原因記在金鑰與稽核紀錄
qalum admin apikey list <user-id> [--json]
qalum admin apikey revoke <user-id> <key-id> [--reason <s>] [--force]

# quota
qalum admin quota set <user-id> --max-tunnels <n> --max-prefixes <n>

# audit
qalum admin session list [--user <id>] [--since <t>] [--until <t>] [--active] [--json]
qalum admin session show <session-id>
qalum admin audit export [--since <t>] [--until <t>] [--type <e>] [--principal <id>]   # JSON Lines，讀完每一頁（ID-063）
qalum admin audit verify                                        # 含封存邊界與封存檔（ID-066）
qalum admin audit archive [--before <t>] [--dry-run] [--force]  # ID-067
```

查詢命令印出整份清單，不是第一頁（`CD-111`）。

標 `[--force]` 的是會刪除或切斷東西的操作，依 CLI 設計的 `CD-032`：互動時先確認，非互動時沒有
`--force` 就拒絕執行，請求不送出。

**ID-050** — 管理操作是一般的 API 呼叫，授權依 permission（`AUTH-072`／`AUTH-074`），不是靠 principal 上的一個布林旗標。

**ID-056** — `user modify` **MUST NOT** 允許改動任何一筆外部身分的 `issuer` 或 `subject`。那一對是該身分的鍵（`ID-010`）；要換身分來源就是解除綁定再重新綁定，不是就地編輯。

**ID-057** — `user suspend` takes effect immediately across all credentials (ID-036) and MUST close active Control Channels with the revocation close code (ID-035). Suspension that leaves existing tunnels running is not suspension.

**ID-058** — Every administrative action MUST be recorded with the acting principal, not only the affected one (AUD-005). "Who suspended this account" is as necessary as "who was suspended".

**ID-051** — `user delete` **MUST NOT** 因為對象有存續中的通道而拒絕，也 **MUST NOT** 要求另一個
`--cascade` 旗標。`AUTH-061` 已經訂了：停用或刪除時，該使用者的所有通道**立刻被刪除**。

（原本這一條要求「有通道就先拒絕，加 `--cascade` 才做」。新設計取代了它：確認刪除的是使用者，
不是通道；讓刪除在第二個旗標前停下來，只是把一個已經決定好的動作變成兩步。`app`／`domain`
兩種持久資源在 v0.2 尚未實作，等它們存在時再談要不要為它們設門檻。）

**ID-052** — 刪除 **MUST** 在一個交易內完成，順序依 `AUTH-064`：撤銷該使用者的所有金鑰 →
關閉並刪除其通道 → 刪除密碼與外部身分 → 刪除 principal。中途失敗 **MUST** 整筆回滾，
**MUST NOT** 留下「通道斷了、帳號還在」的半途狀態。

**ID-059** — Deletion MUST NOT remove session or audit records (AUD-012, ID-016). It removes the principal row; audit rows retain the identifier and the display-name snapshot taken at the time.

### 6.1 Audit access

**ID-060** — `admin session list --active` MUST show currently open tunnels with elapsed duration. This is the "who is using it right now" view, and is the query most often needed under time pressure.

**ID-061** — `admin audit verify` recomputes the hash chain (AUD-011) and reports the first inconsistency. Tamper evidence is only useful if checking it is a routine one-command operation.

**ID-062** — Audit reads MUST themselves be audited (AUD-015).

以下五條是 0.6.0 的稽核匯出與封存（2026-11-11）。

**ID-063** — 稽核匯出（`AUD-014`）**MUST** 分頁，依鏈的順序（seq）由舊到新：一頁最多 10000 行，還有下一頁時回應標頭帶
`X-Qalum-Next-Cursor`（並照舊帶 `X-Qalum-Truncated: true`），最後一頁兩者都沒有。每一行多一個 `seq`。
時間篩選 **MUST** 依記錄的實際時刻比較：存下的 `occurred_at` 是去掉尾端 0 的 RFC3339Nano，拿整個字串和界線比，
會把界線所在那一秒的記錄放錯邊（2026-11-11 實測：`--since 14:37:54Z --until 14:37:55Z` 漏掉 14:37:54 那一秒的 268 筆）。
資料庫只依「到秒為止」的前綴縮小範圍，界線本身在讀出後依解析的時刻判斷。

**ID-064** — `audit.retention` 到期的記錄，在 `audit.archive.dir` 有設定時 **MUST** 先封存再刪除：

- 到期的是鏈開頭連續的一段（每一筆都早於截止點）。之後若有更舊的記錄夾在新的之後，等下一次，鏈始終是一段。
- 這一段寫成 `audit-<第一個 seq>-<最後一個 seq>.jsonl`（每行一筆，`occurred_at` 保留存下的字串，雜湊才驗得過），
  旁邊是 `.manifest.json`：筆數、seq 範圍、第一筆的 `prev_hash`、最後一筆的 `hash`、檔案的 SHA-256、截止點。
- 檔案寫完後重新讀出，逐筆與資料庫比對；比對通過才在**同一個交易**裡刪除這一段，並在鏈上加一筆邊界記錄
  `audit_archived`（`through_seq`、`tail_hash`、檔名、由誰觸發）。任何一步失敗都**不刪任何東西**。
- 沒有設定封存目錄時照舊刪除，邊界記錄是 `audit_purged`，server 以 WARN 記下刪了哪些 seq。
- server 啟動時執行一次；失敗只記錄錯誤、照常啟動（沒有刪任何東西，下次啟動再試），不因為封存磁碟滿了就讓通道停擺。

**ID-065** — 封存（含啟動時的保留作業）是刪除稽核記錄唯一的途徑（`ID-018`）。它先把記錄完整寫到封存目錄並驗證，
不是直接刪除或修改記錄（`AUD-010`）；沒有封存目錄時，API 觸發的封存一律拒絕（`ID-067`）。

**ID-066** — `admin audit verify`（`ID-061`）**MUST** 跨過封存邊界：鏈的第一筆的 `prev_hash` 不是空字串時，只有鏈上的邊界記錄
說明「到這個 seq 為止已封存或刪除，最後一筆的雜湊是這個」才算完整；沒有對應的邊界記錄就是被移除的記錄，回報斷在第一筆。
有封存目錄時一併檢查每個封存檔：與 manifest 的 SHA-256、檔內的鏈、與前一個檔案的銜接，以及最後一個封存檔與鏈首的銜接
（邊界記錄指名的檔案、seq 與雜湊都要對上；只檢查檔案彼此的銜接，看不出最新的封存檔被刪掉）。鏈或封存檔不完整 **MUST** 以 `200`
回答 `intact: false` 與斷點（`first_broken_id`、`archives.first_broken_file`），不是 `500`：「被竄改了」與「server 出錯了」要分得出來。

**ID-067** — 封存可以隨時要求：`POST /admin/audit/archive {before, dry_run}`，需要 `audit:export`（封存就是把記錄匯出到封存目錄再移出，
只有 admin role 有；不另設 permission，以免 schema 升版讓資料庫無法換回舊版）。`before` 省略時用保留期限的截止點，不能晚於現在；
`dry_run` 只回報會封存哪些 seq、幾筆，什麼都不改。沒有設定 `audit.archive.dir` 時，非乾跑的請求以 `409` 拒絕。
CLI 是 `qalum admin audit archive [--before <t>] [--dry-run]`，非乾跑時依 `CD-032` 先確認。

**AUTH-100** — `admin` 子命令 **MUST** 以客戶端既有的 device key 認證：以私鑰簽署請求，伺服器
用註冊的公鑰驗證，再依該使用者的 role 判定是否具備對應的 permission（`AUTH-070`…`AUTH-072`）。

**MUST NOT** 為管理路徑另外發明第三種金鑰。`gh`、`kubectl`、`docker` 都是客戶端手上有什麼就用
什麼，管理與非管理操作共用同一組金鑰，差別在授權而不在金鑰種類。

**AUTH-101** — `admin` 請求的簽章 **MUST** 涵蓋該請求本身：method、request target（path 加
query，照實際送出的樣子）、body 的 SHA-256，以及 audience（`AUTH-033`）。它的 domain
separator **MUST** 與控制通道的不同，讓兩者不能互相頂替。

只簽 nonce 時，這組 header 是「一次性通行證」而不是請求簽章：路徑上任何能改寫請求的人——明文
的那一段，或終結 TLS 的邊緣代理（規範 §1 把它放在 QALUM 的信任邊界之外）——都能把一個讀取
請求的 header 搬到寫入請求上，或換掉 body（例如把指派 `user` 改成指派 `admin`）。2026-10-28
修正前就是這樣。

## 7. Audit

**See specification §13**, which is authoritative and not reproduced here. The data model that satisfies it is §2.1 above; the access commands are §6.1.

Two consequences worth restating because they constrain implementation choices made elsewhere in this document:

- Audit records outlive the principals they describe (AUD-012), which is why ID-016 forbids a cascading foreign key.
- The audit store is append-only through every exposed interface (AUD-010), which is why ID-018 confines mutation to the retention job.

---

## 8. Out of Scope for v0.1

Each of these turns identity from "owner of five things" into an independent subsystem:

- Organisations, teams, groups (§1.3)
- 沒有既有帳號也沒有 OIDC 身分的自助註冊（登入頁上的「註冊」入口）
- Password reset flows and outbound email
- SCIM or directory synchronisation
- Issuing QALUM credentials to third-party applications
- Session management beyond credential revocation

授權依 permission，permission 授予給 role（§1.8）；登入頁與管理介面都是產品的一部分，是各自獨立的路徑空間，各有自己的
session 模型。

---

## 9. Open Questions

| # | Question | Notes |
|:--:|---|---|
| ~~Q-1~~ | ~~Do credentials expire?~~ **已答：預設不過期**，以撤銷為手段（`AUTH-005`）。原註記：| Non-expiring is simpler and revocation already covers compromise. An optional maximum age would bound the damage from a credential leaked without being noticed |
| ~~Q-2~~ | ~~`last_used_at` 每次寫或抽樣？~~ **已答：抽樣**，以有界的間隔寫入——它的用途是找出該清掉的閒置金鑰，不需要精確到單次請求。原註記：| Per-request writes on a busy tunnel are wasteful; sampling at a bounded interval is likely sufficient for the pruning purpose (ID-033) |
| ~~Q-3~~ | ~~Can a principal hold both a local password and an OIDC identity?~~ | **已回答：可以**（`AUTH-041`）。綁定既有帳號產生的就是這種 |
| ~~Q-4~~ | ~~`qalum admin ...` 用什麼金鑰認證？~~ | **已回答**：device key（`AUTH-100`） |
| ~~Q-5~~ | ~~密碼節流要不要改成以（帳號、來源）配對計數？~~ | **已回答**（2026-10-30）：要。陡峭的退避只落在（帳號、來源）配對上；帳號層級的門檻 100 次，30 天內成功登入過的來源不必等它（`ID-022`） |
