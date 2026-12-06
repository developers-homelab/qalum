# DESIGN — QALUM Web Console

**Status:** Design draft (v0.2)
**Applies to:** `qalum-server` (console API + embedded web console)
**Related:** DESIGN — QALUM Identity (`ID-NNN`) · QALUM — Edge Proxy & Deployment Specification v0.1 (`OBS-`, `SEC-`, `TP-`, `EP-`) · DESIGN — QALUM Client CLI (`CD-`, `CLI-`)

Requirements here are identified `CN-NNN`.

---

## 0. Purpose

Two audiences, one API.

| Audience | Needs | Today |
|---|---|---|
| Administrator | Create, read, modify, suspend/resume and delete users; see who is connected right now | Nothing. `qalum admin` (Identity §6) is specified but unimplemented, and no management endpoint exists |
| Ordinary user | See the tunnels bound to their own account and close one; see their device logins and remove one | Nothing. The CLI shows the daemon's local view only |

The browser login page (see `DESIGN.qalum-identity.md` §1.3) MUST NOT grow an account page or an
administrative view. The console is a separate path space with a separate session model, precisely so
the login page stays the five screens it is allowed to be.

---

## 1. Position

### 1.1 The console is a client of an API, not a feature of the server

**CN-001** — Every console capability MUST be reachable through a documented HTTP API, and the
console MUST NOT be the only way to invoke it. No behaviour may exist that a browser can perform and
an API caller cannot.

`ID-050` already settled the shape: administration is ordinary API calls authorised by permission (`AUTH-074`)
on the principal. That makes the console the second consumer of the surface `qalum admin`
(Identity §6) will consume, not a parallel implementation of it. Writing the API first also means the
console cannot quietly acquire capabilities that never appear in the CLI or the audit trail.

### 1.2 Console tokens are not tunnel credentials

**CN-002** — A console session token MUST NOT authenticate the Control Channel, and a tunnel
credential (device key or API key) MUST NOT authenticate the console API. The two are separate
audiences, verified separately.

A tunnel credential exists so a daemon can hold a tunnel open for days; a console token exists so a
browser tab can act for minutes. Letting either stand in for
the other would put a long-lived tunnel credential in browser storage, or make the console session a
thing that can serve public traffic.

A consequence worth stating because it is the useful half of the separation: revoking every device
login does not end the console session, and losing console access does not disturb a running tunnel.

### 1.3 Where it is served

**CN-003** — The console and its API MUST be served only on the Control Host, and MUST NOT be
reachable through any tunnel domain. A console path arriving on a tunnel host is a 404 from the data
plane, exactly as `ID-070` requires of the auth endpoints.

**CN-004** — The admin listener (`server.adminListen`) MUST continue to carry health and metrics
only. `OBS-003` separates public traffic from operator endpoints; it is not an authorisation
mechanism, and moving user CRUD there would make the admin console reachable by anything that can
reach the port, while leaving the user console — which has to be public — on a different trust
model. One model, one path space, authorised by permission.

---

## 2. Scope

**v0.2 的整體範圍（2026-09-06 決定）**：除了本文件的 web UI 之外，v0.2 要處理的是
**v0.1 走錯方向或漏做的東西**——認證的重新設計（`DESIGN.qalum-identity.md` §1）、實測到的
缺陷、以及規範裡宣告了卻沒有接上的設定。**新功能一律等 v0.2 結束後再談。**

In scope for v0.2:

- Administrator: user list/show/create/modify/suspend/resume/delete; live connection view; close a connection; view and revoke any user's device keys and API keys.
- User: own live connections and close; own device keys and API keys — list, create (API keys), revoke.
- Session authentication for browsers: local password (`ID-020`) and OIDC authorization code.
- **核准佇列**：手動核准模式下列出待審的 OIDC 註冊並核准或拒絕（`AUTH-054`，permission `users:approve`）。
- **OIDC 綁定畫面**：首次以 provider 登入且找不到對應使用者時，提供「建立新帳號」與「綁定既有帳號」兩條路（`AUTH-050`／`AUTH-051`）。
- **存取管理**（`/access`，2026-11-24 起取代導覽列的「使用者」「待核准」「角色與權限」三個入口；導覽列「管理」區的
  「存取管理」，應用列顯示「伺服器主控台 / 存取管理」）：帳號、待核准的註冊、角色、權限與角色異動是同一群帳號的不同面向，
  放在一個入口的五個分頁。每個分頁是自己的路徑（`/access/users`、`/access/pending`、`/access/roles`、`/access/permissions`、
  `/access/changes`），帳號與 role 各有自己的頁面（/access/users/{id}、/access/roles/{name}），分頁先顯示什麼（某項權限、某位使用者的異動、篩選條件）記在網址的 query。持有 `users:read`、
  `users:approve`、`roles:assign` 其中之一就看得到入口；每個分頁只對持有它的 permission 的人出現，網址也只對他們開放，
  `/access` 開啟第一個看得到的分頁。入口與「待核准」分頁標示待核准的數量（每次換頁重讀；佇列開著時隨 `CN-075` 更新）。
  分頁的主要動作（新增使用者、新增角色）在頁首。權限的定義由系統決定、唯讀；會改變東西的是帳號本身的異動、
  指派與移除 role（`AUTH-070`／`AUTH-071`），以及持有 `roles.permissions:write`／`users.permissions:write` 的人修改角色與
  帳號的授予（`AUTH-075`），持有 `roles:write` 的人新增、修改、刪除自訂 role。
  - **使用者**（`users:read`）：依姓名或帳號搜尋（`q`）、依 role 與狀態（含待核准）篩選，篩選條件記在網址；列上只有帳號、
    狀態與持有的 role，沒有動作。點帳號開啟它的頁面（`/access/users/{id}`）：停權與恢復（`users:suspend`；待核准的帳號
    兩者都不提供，改指向「待核准」）、刪除（`users:delete`，不能刪自己）、改名與設定本機帳號密碼（`users:write`）、
    勾選即指派、取消即移除 role（`roles:assign`，以伺服器回答為準；最後一位能指派 role 的人不能被移除，`CN-024`）、
    有效權限（所持 role 與直接授予的聯集）、持有 `users.permissions:write` 時的「直接授予這個帳號」（每項權限可勾選，
    標出它也來自哪些 role；自己沒有的權限不能勾），以及它的 device key 與 API key（`devicekeys:read.any`／`apikeys:read.any`，
    撤銷需要對應的 `.any`）。沒有 `roles:assign` 時，`users:write` 用「設為管理員」切換 admin。
  - **待核准**（`users:approve`）：核准佇列，由舊到新（`AUTH-054`）。
  - **角色總覽**（`roles:assign`）：全寬的一張表，每個 role 的名稱、說明、權限數與持有人數。點 role 開啟它的頁面
    （`/access/roles/{name}`），由上往下：名稱與說明；伺服器定義的**每一項**權限依 `AUTH-074` 的功能分類分組、標示資源
    範圍與每組已含幾項，可搜尋、可只看已包含的；持有 `roles.permissions:write` 時每項是勾選框，勾選即授予、取消即撤銷
    （授予時一併授予上層權限，撤銷時一併撤銷其下的權限，自己沒有的不能勾；`AUTH-074`、`AUTH-075`），沒有時只標示包含與否；
    最後是已指派的使用者（`GET /admin/users?role=`，需要 `users:read`），點了開啟該帳號，也可在「使用者」分頁以這個 role
    篩選。持有 `roles:write` 時，新增 role（名稱、說明）在頁首，新增後開啟它的頁面；自訂 role 在它的頁面改名、改說明、
    刪除（刪除前確認，說明持有人會失去它、它的授予一併刪除）；`builtin` 的 role 不能改刪。
  - **權限總覽**（`roles:assign`）：比較各 role 用的矩陣，全寬一張表：`GET /admin/permissions` 的每一項，依功能分類，對每個
    role 標示包含與否；功能分類、role 與搜尋在工具列。點一項權限，在它那一列下方展開定義、功能分類、操作、資源範圍、包含它的
    role 與自己／`.any` 的另一半。持有 `roles.permissions:write` 時標記可點選，授予或撤銷該 role 的權限，規則同角色頁。
  - **異動紀錄**（`audit:read`）：稽核中的 `role_granted`／`role_revoked`，可依期間、異動種類、使用者篩選，全寬一張表；
    點一筆在它下方展開說明。OIDC claim 造成的異動以「系統／登入聲明同步」標示；可連到稽核頁（`CN-084`）的同一筆紀錄。
  - 這個區域的每一頁都是單欄：清單是全寬的表，選一項開啟它自己的頁面或在那一列下方展開，不在旁邊另開欄位。- **device key 核准**：CLI 登入時等待核准的那把金鑰，在此核准或拒絕（`AUTH-023`；核准與手動貼上公鑰需
  permission `devicekeys:create`，沒有時頁面說明原因、只留拒絕）。頁面說明將綁定的帳號、
  請求來源與時間，來源與檢視者位址不同時建議拒絕（`AUTH-025`）；帳號要求確認碼時顯示一次確認碼並可取消
  （`AUTH-026`）；金鑰產生後帶到「我的金鑰」，在那裡可當場撤銷（`AUTH-027`）。
- **確認碼設定**：「核准時要求確認碼」（`AUTH-026`）是個人設定，在「設定 / 個人設定 / 登入安全」修改（permission
  `devicekeys:settings`，只接受瀏覽器 session）；「我的金鑰」的 device key 區塊說明它並連到那裡。
- **設定**（`/settings/:scope/:page`，`DESIGN.qalum-settings.md`）：導覽列「管理」區，每個帳號都有。個人設定給每個帳號；
  系統設定的各分頁依權限出現（`settings:write`；Remote 政策是 `remote:manage`）。OIDC 提供者頁（原 `/oidc`）與 Remote 的系統預設、
  帳號設定都在這裡；Remote 頁（`/admin/remote`）只留所有已配對的裝置。

**0.6.0 加入的範圍（2026-11-11）**：

- **每一份清單都分頁**（`CN-042`、`CN-044`）：主控台的每個清單用同一個「載入更多」，即時清單的輪詢保留已經載入的頁數。
- **稽核頁**（`CN-084`、`CN-085`）：依時間、帳號、事件類型篩選，新的在前，一頁一頁讀，並可匯出 JSON Lines。
  CLI 的 `admin audit export`／`verify`／`archive` 照舊由 CLI 提供（`ID-060`…`ID-062`、`ID-063`…`ID-067`）。

**CN-005** — Out of scope for v0.2, each for the same reason as its `ID` counterpart:
organisations, teams, groups; self-service registration; password reset and outbound
email; quota administration (there is no quota column to administer yet)。稽核的瀏覽與匯出原本也列在這裡，
0.6.0 起由稽核頁（`CN-084`）提供。另外，持久前綴宣告（`app`）與自訂網域（`domain`）屬於新功能，
**延後**，見 `DESIGN.qalum-cli.md` §3.4。

---

## 3. Session authentication

The console needs a browser session, which is a different artefact from the credential a CLI holds
(見 `DESIGN.qalum-identity.md` §1)。

### 3.1 Token shape

**CN-010** — Console authentication MUST issue a short-lived **access token** and a long-lived
rotating **refresh token**. The access token TTL default is **5 minutes** and MUST NOT be configured
above 15 minutes.

**CN-011** — The access token is a signed JWT with `aud: "qalum-console"`, `iss` set to the
Control Host URL, and claims limited to `sub` (principal id), `sid` (console session id), `jti`,
`iat`, `exp`. It MUST NOT carry roles, permissions, the user's status, or any other authorisation
decision.

**CN-012** — Authorisation MUST be evaluated per request from the store: the principal's `status` and
`is_admin` are read at the time of use and never taken from the token.

This is the requirement that keeps `ID-036` and `ID-057` true. "Suspension that leaves existing
tunnels running is not suspension" applies equally to a console session: a suspended user holding a
token minted 30 seconds ago must be refused now, not at expiry. Stating it plainly — a JWT here buys
a compact signed envelope and a standard client-side shape, **not** statelessness. The store is
local SQLite, in-process; the lookup that makes revocation immediate costs microseconds, and paying
it is the difference between a revocation model and an eventual-consistency window.

**CN-013** — The refresh token MUST be opaque, carry at least 256 bits of entropy, and be persisted
only as a SHA-256 hash — the same discipline `ID-031` applies to credential secrets. It MUST be
rotated on every use; the presented value is invalid the moment its successor is issued.

**CN-014** — Presenting a refresh token that has already been rotated out MUST revoke the entire
session family and be audited. A replayed refresh token means the value leaked or two tabs raced; the
first is an incident, and the second is cheap to recover from by logging in again.

**CN-015** — The refresh token MUST be delivered as a cookie with `HttpOnly`, `Secure`,
`SameSite=Strict` and a path scoped to the refresh endpoint. The access token is returned in the
response body, and the shipped frontend MUST hold it in memory only — never `localStorage` or
`sessionStorage`.

The split is deliberate. The long-lived value is unreachable from script, so an XSS cannot exfiltrate
a persistent foothold; the short-lived value is not in a cookie, so no cross-site request can carry
it. `Secure` means the console requires HTTPS in any deployment reachable off-host, which `TLS-001`
already assumes of the Control Host; a loopback development server is the documented exception.

**CN-016** — Logout, suspension and deletion MUST take effect on the next request, not at token
expiry: every request resolves `sid` to a live console-session row, and a revoked or expired row is
refused. Logout MUST revoke the session row, not merely clear the cookie.

**CN-017** — The JWT signing key MUST persist across restarts, MUST be generated on first start when
absent, and MUST be referenced by `kid` in the JWT header so it can be rotated without invalidating
every session at once.

A per-process random key would log every user out on each deploy, and — worse for debugging — make
"my session died" indistinguishable from a real revocation. The key comes from the persisted secret
store (§5).

### 3.2 Login paths

**CN-018** — The console MUST support local password login (`ID-020`) and the OIDC authorization code
flow (`ID-044`…`ID-046`: discovery, `iss`/`aud`/`exp`/`nonce`/signature validation, no
hand-configured endpoints). It MUST NOT reuse the CLI's login path: that path exists to register a
device key for a machine, and reusing it would put console session issuance inside code paths built
for a different purpose.

**CN-019** — Console login MUST be rate limited per account and per source address, on the same terms
as `ID-022`, and MUST NOT distinguish an unknown account from a wrong password.

**CN-020** — Console login success, login failure, refresh rotation, refresh reuse detection, logout
and session revocation MUST be audited (`AUD-005`, `AUD-006`).

---

## 4. Authorisation

**CN-021** — Admin endpoints MUST require `is_admin` on the acting principal at the time of use. A
demoted admin loses access on the next request, without needing their session revoked.

**CN-022** — User endpoints MUST resolve the subject from the session, never from a request
parameter. There is no `?principal_id=` on a `/me` route: an identifier the caller can edit is an
authorisation check waiting to be forgotten.

**CN-023** — Administrative actions MUST be recorded with the acting principal as well as the
affected one (`ID-058`), including when an admin acts on their own account through an admin endpoint.

**CN-024** — The server MUST refuse to suspend, delete, or demote the last active admin principal.

Without it the deployment can lock itself out through its own UI, and the only way back is
`cmd/seedadmin` against the database file — which requires filesystem access to the server host, and
is exactly the position the console exists to avoid.

### 4.1 帳號自己的資料，以及管理員代設的密碼

**CN-025** — 帳號 **MUST** 能以 `PATCH /me` 改自己的顯示名稱，只需要 session，不需要任何 permission
（`AUTH-074` 不增加 permission：收回它會讓帳號連自己的名字都改不了）。這個端點 **MUST** 只接受
`display_name`，其他欄位（包括 `is_admin`、`subject`）一律 4xx，不得默默忽略；名稱前後空白會去掉，
空白或超過 128 字元 **MUST** 拒絕——主控台以顯示名稱代表帳號，而 OIDC 帳號沒有 subject 可以替代。
`PATCH /admin/users/{id}` 的 `display_name` 與 `POST /admin/users` 給了的 `display_name` **MUST** 套用同一條規則
（建立時空的或全空白仍代表「用 username」）。

**CN-026** — 本地帳號（`ID-012`：issuer `local`）**MUST** 能以 `POST /me/password` 改自己的密碼，並附上
目前的密碼。目前的密碼 **MUST** 走登入同一套節流檢查（`ID-022`），否則偷到的 session 就成了全速猜密碼的
入口。密碼錯誤 **MUST** 回 403 而不是 401：session 沒問題，401 會讓主控台去 refresh 然後登出。成功後，
這個帳號**其他**的主控台 session 連同 refresh chain **MUST** 全部結束，發出變更的那一個保留；
device key 與 API key 不受影響，密碼本來就開不了通道（`AUTH-001`）。沒有本地密碼的帳號（透過身分提供者
登入）**MUST** 以 409 指名原因拒絕；部署關閉本地帳號時端點回 404。`GET /me` 的 `has_password`
告訴主控台是否提供這個表單。

**CN-027** — 持有 `users:write` 的人 **MUST** 能以 `PUT /admin/users/{id}/password` 為本地帳號設定新密碼，
不需要目前的密碼（給已經登不進去的帳號用）；該帳號所有主控台 session **MUST** 結束，只有呼叫者替自己設定時
保留發出請求的那一個。兩條密碼路徑都 **MUST** 記入稽核（`password_changed`，`self` 區分本人或管理員；
目前密碼錯誤記 `password_change_failure`），細節只有結束的 session 數，**MUST NOT** 含任何密碼
（`CN-081`）。

**CN-028** — 有人選擇密碼的每一條路徑——`POST /admin/users`、`POST /me/password`、`PUT /admin/users/{id}/password`——
**MUST** 套用同一條規則：8 到 256 個字元（以字元計），不設組成規則（依 NIST SP 800-63B，組成規則讓密碼更難記，
卻沒有更難猜）。不符時回 400 並說出界線。自己改密碼時這項檢查 **MUST** 在驗證目前密碼之前，
不符規則的新密碼不消耗節流次數。登入 **MUST NOT** 檢查長度，既有的短密碼照常可用，直到更改。`seed` 是部署沒有人
能登入時的出口，**MUST NOT** 因此拒絕啟動，只記一行警告。

沒有密碼的帳號，其唯一的外部登入身分不能解除（`AUTH-051`）；這種帳號也無法設定密碼或綁定第二個提供者，
所以拒絕訊息 **MUST NOT** 指向這兩條路，主控台也不提供注定失敗的「解除連結」按鈕。

---

## 5. Data model

Migration **V2**, append-only; `V1` is never edited (`internal/db/migrations`).

```text
console_session
├── id                       opaque, the JWT's sid claim
├── principal_id             plain column, NO foreign key (ID-016)
├── created_at
├── last_seen_at             for idle expiry and the session list
├── expires_at               absolute session lifetime
├── revoked_at               NULL while live
├── user_agent               display only, truncated
├── client_address           originating address
└── client_address_trusted   whether it came from a trusted hop (TP-004)

console_refresh
├── id
├── session_id               → console_session.id
├── token_hash               SHA-256 hex, never the token (CN-013)
├── issued_at
├── used_at                  set when rotated
├── replaced_by              successor id; reuse detection reads this (CN-014)
└── revoked_at

server_secret
├── name                     console_jwt_key, oidc_client_key
├── value                    random 32 bytes
└── created_at
```

**CN-030** — `console_session.principal_id` MUST NOT have a foreign key to `principal`, for the
reason `ID-016` gives: deleting a principal must not cascade into the records that describe what
happened.

**CN-031** — The secret store MUST be readable only by the server process (the database file is
already created under a `0700` directory) and MUST NOT be exposed through any API, log line, or audit
detail (`AUD-016`, `CFG-014`).

**CN-032** — V2 MUST add the indexes the new list queries need — at minimum `session(ended_at)`,
`session(started_at)`, `principal(status)` — rather than leaving the console's list endpoints to
table-scan a database that grows one session row per tunnel.

New store operations required, none of which exist today: `ListPrincipals` (filter by status and
role, keyset pagination), `DeletePrincipal`, `ListSessions` (filter by principal, time range,
open or closed), and the console session and refresh operations above.

---

## 6. API surface

All paths are under `/v1/console/` on the Control Host. Errors use the existing envelope
(`internal/server/errors`), never HTML (`CN-073`).

| Method | Path | Who | Purpose |
|---|---|---|---|
| POST | `/auth/login` | anyone | local password → access token + refresh cookie |
| GET | `/auth/oidc/start` · `/auth/oidc/callback` | anyone | OIDC authorization code login; `start?return=<console route>` comes back to that page (`AUTH-028`) |
| POST | `/auth/refresh` | refresh cookie | rotate; returns a new access token |
| POST | `/auth/logout` | session | revoke the session row |
| GET | `/me` | session | own user, roles, status, `has_password` (whether the account page offers a password form, `CN-026`), and `server_version` (the server build, shown in the console navigation) |
| PATCH | `/me` | session | own display name, and nothing else (`CN-025`) |
| POST | `/me/password` | session | own password, given the current one; ends this account's other console sessions and answers `{revoked_sessions}` (`CN-026`) |
| GET | `/me/connections` | `tunnels:read` | own live connections |
| GET | `/events` | session | change notices for the live views (`CN-075`), narrowed to what the caller may read |
| POST | `/me/connections/{session_id}/close` | `tunnels:close` | close one own connection |
| GET | `/me/devicekeys` | `devicekeys:read` | own device keys, each saying whether it holds a live channel (`CN-062`) |
| DELETE | `/me/devicekeys/{key_id}` | `devicekeys:revoke` | revoke one own device key; somebody else's is not found here, whatever the caller may do (`CN-022`) |
| GET | `/me/apikeys` | `apikeys:read` | own API keys, each saying whether it holds a live channel |
| POST | `/me/apikeys` | `apikeys:create` | create one; secret shown once (`AUTH-005`) |
| DELETE | `/me/apikeys/{key_id}` | `apikeys:revoke` | revoke one own API key; same rule as device keys |
| GET | `/me/identities` | session | own external identities |
| POST | `/me/identities/bind` | `identities:bind` | bind an external identity (`AUTH-051`) |
| DELETE | `/me/identities/{id}` | `identities:bind` | unbind one |
| GET | `/device/pending/{handle}` | session | the one registration a login URL names (`AUTH-023`); there is no list (`AUTH-024`); carries its origin, the viewer's address and whether approving asks for a code (`AUTH-025`, `AUTH-026`) |
| POST | `/device/pending/{handle}/approve` | `devicekeys:create` and a browser session | approve one; answers `{device_key}`, or `{confirmation_code, expires_at}` for an account that asks for a code |
| POST | `/device/pending/{handle}/reject` | browser session | reject one; also cancels an approval still awaiting its code |
| GET · PUT | `/settings?scope=user\|global` | session; `scope=global` needs `settings:write` or `remote:manage`; each setting is shown and changed by the permission its definition names; a `scope=user` PUT needs a browser session | the settings and where each value comes from; PUT `{"values": {name: value \| null}}` writes a batch (`SET-008`) |
| POST | `/device/manual` | `devicekeys:create` and a browser session | paste a public key directly (`AUTH-014`) |
| GET | `/admin/users` | `users:read` | list; filter `status` and `role`, search `q` (display name or account, contains, any case); paginated |
| POST | `/admin/users` | `users:create` | create a local account (`ID-012`) |
| GET | `/admin/users/{id}` | `users:read` | show, with how many device keys (`devices`) and API keys (`api_keys`) the user holds and how many of each are revoked (`revoked_devices`, `revoked_api_keys`), live connections and sessions |
| PATCH | `/admin/users/{id}` | `users:write` | display name (non-blank, at most 128 characters, `CN-025`), and `is_admin`, which grants or revokes the `admin` role however it was granted (refused for the last administrator, `CN-024`) — nothing else (`CN-040`); no other role is touched (`AUTH-070`) |
| PUT | `/admin/users/{id}/password` | `users:write` | set a local account's password without the current one (8–256 characters, `CN-028`); ends that account's console sessions and answers `{revoked_sessions}` (`CN-027`) |
| GET | `/admin/users/pending` | `users:approve` | OIDC registrations awaiting approval (`AUTH-054`) |
| POST | `/admin/users/{id}/approve` · `/reject` | `users:approve` | act on one pending registration |
| POST | `/admin/users/{id}/roles` · DELETE `/{role}` | `roles:assign` | grant or revoke a role (`AUTH-070`) |
| POST | `/admin/users/{id}/suspend` · `/resume` | `users:suspend` | `ID-036` / `ID-057`；待核准的帳號兩者都回 409，只能經 `approve` 啟用（`AUTH-054`） |
| DELETE | `/admin/users/{id}` | `users:delete` | `ID-051` / `ID-052` |
| GET | `/admin/users/{id}/devicekeys` | `devicekeys:read.any` | any user's device keys |
| DELETE | `/admin/users/{id}/devicekeys/{key_id}` | `devicekeys:revoke.any` | revoke one of that user's device keys; a key of another user is not found on this path (`CN-063`) |
| GET | `/admin/users/{id}/apikeys` | `apikeys:read.any` | any user's API keys |
| DELETE | `/admin/users/{id}/apikeys/{key_id}` | `apikeys:revoke.any` | revoke one of that user's API keys; same rule |
| GET | `/admin/roles` | `roles:assign` | the roles, the permissions granted to each, and how many accounts hold each (`user_count`) |
| POST | `/admin/roles` | `roles:write` | create a custom role: `{name, description}`; the name is trimmed, non-blank, at most 64 characters and unique ignoring case (else **409**); description at most 256. It starts with no permissions and no holders |
| PATCH | `/admin/roles/{role}` | `roles:write` | rename a custom role and/or change its description; a rename carries its holders and grants to the new name. A built-in role is refused (**409**) |
| DELETE | `/admin/roles/{role}` | `roles:write` | delete a custom role, every account's hold on it and every permission granted to it. A built-in role is refused (**409**), and so is deleting the role that leaves no active account holding `roles:assign` or `roles.permissions:write` (`CN-024`) |
| GET | `/admin/permissions` | `roles:assign` | the permission definitions (`AUTH-074`): `name`, `group`, `scope`, `parent`, `allowed_providers`, `enabled`, in definition order |
| GET · PUT | `/admin/permission-grants?provider=role\|user&key=` | `roles.permissions:write` for `role`, `users.permissions:write` for `user` | every permission the provider may grant, whether the key holds it and through which grants; PUT `{"permissions": [{name, granted}]}` changes the listed ones (`AUTH-075`) |
| GET | `/admin/connections` | `tunnels:read.any` | every live connection on this node |
| POST | `/admin/connections/{session_id}/close` | `tunnels:close.any` | close one connection |
| GET | `/admin/sessions` | `tunnels:read.any` | historical session rows, filtered |
| GET | `/admin/audit/events` | `audit:read` | the trail as the audit page reads it: newest first, paged, `since`／`until`／`principal`／`type`, where `type` may repeat and any of them matches (`CN-085`) |
| GET | `/admin/audit/export` | `audit:export` | JSON Lines, oldest first, the same filters; at most 10000 lines a page, the next page's cursor in `X-Qalum-Next-Cursor` (`AUD-014`, `ID-063`) |
| GET | `/admin/audit/verify` | `audit:read` | recompute the chain; a break is `200` with `intact: false` and `first_broken_id`; with an archive directory the archives are checked too (`ID-061`, `ID-066`) |
| POST | `/admin/audit/archive` | `audit:export` | `{before, dry_run}`: archive the records before `before` to `audit.archive.dir`, then move them out of the trail (`ID-067`) |

清單端點的共同形狀見 `CN-044`：上表每一個 GET 清單都接受 `cursor`、`limit`，回應帶 `next_cursor`。

回應中的每一筆外部身分（`/me`、`/me/identities`、`/admin/users`、`/admin/users/{id}`、`/admin/users/pending`）
除了 `issuer`、`subject` 之外還帶 `provider`：issuer 相同的 OIDC provider 的顯示名稱，也就是登入頁上的名稱（沒有顯示名稱時用
provider id）。綁定只記 issuer，所以名稱在讀取時查，provider 改名後各處跟著變；兩個 provider 共用一個 issuer 時，
以 provider 清單的順序（設定檔在前）第一個為準。沒有任何 provider 用這個 issuer（provider 已刪除），或 provider 清單讀取失敗時，
`provider` 不出現，回應照常成功。綁定頁讀的 `GET /auth/oidc/pending` 也帶 `provider`：這次登入走的 provider 在登入頁上的名稱，
依 link cookie 記下的 provider id 查，不靠 issuer 對照；那個 provider 已不再提供時不出現。主控台以 `provider` 標示登入來源，
沒有時才顯示 issuer；`subject` 超過 20 個字元時只顯示前 8 與後 4 個字元（有些 provider 發的是 64 字元的雜湊），完整的
`subject` 與 `issuer` 放在該元素的 `title`。

**CN-040** — `PATCH /admin/users/{id}` MUST reject any attempt to change `issuer` or `subject`
(`ID-056`) with a 4xx that names the field, rather than silently ignoring it.

**CN-041** — `DELETE /admin/users/{id}` **MUST NOT** 因為對象有存續中的連線而拒絕，也不接受
`cascade` 參數（`ID-051`）。它在一個交易內依 `AUTH-064` 的順序完成：撤銷金鑰 → 關閉並刪除通道
→ 刪除密碼與外部身分 → 刪除 principal（`ID-052`），並 **MUST NOT** 移除 session 或 audit 列
（`ID-059`、`AUD-012`）。

**CN-042** — Every list endpoint MUST paginate with a bounded page size (default 50, maximum 200) and
a stable keyset cursor. An unbounded list endpoint is a denial-of-service path against the server and
a rendering hazard in the browser.

**CN-044** — 每一個清單端點 **MUST** 以同一種形狀回答（2026-11-11）：

- 接受 `cursor` 與 `limit`（1～200，省略為 50，超過 200 以 200 計）；其他不是這個端點的參數一律 `400`，
  說明它有哪些參數。拼錯的篩選條件若被忽略，回答的會是沒篩選的結果，錯誤看起來像成功。
- 回應帶 `next_cursor`，最後一頁是空字串；不是這台 server 發出的 `cursor` 是 `400`。
- 游標是 keyset：在兩次請求之間新增或移除列，下一頁仍從上一頁最後一列之後開始，不會重複也不會漏。
- 會隨使用增長的清單（使用者、待核准、session、稽核）在資料庫分頁；一個帳號的金鑰與外部身分、role、
  OIDC provider、本節點的即時連線，來源本身就小或已在記憶體，讀出後在 handler 分頁，回答的形狀一樣。
- `GET /me/connections`、`GET /admin/connections`、`GET /admin/users/pending` 另帶 `total`：整份清單的筆數。
  主控台的「開著的通道」「等待核准」是計數，一頁的長度會停在頁大小。
- 待核准佇列由舊到新（先來先審）；其餘清單由新到舊，role 依名稱，OIDC provider 依設定檔順序、再依建立時間。

主控台的每個清單用同一個「載入更多」（`LoadMore`）。變更通知或輪詢引起的重讀（`CN-075`），以及異動後的重讀，都會讀回目前已載入的頁數，已經載入的列不會因為重新整理而消失。
少量且由設定決定的清單（role、OIDC provider）在頁面上讀完全部頁：role 是表格的欄，provider 頁要計算啟用中的數量以免關掉最後一種登入方式。

Remote（0.7.0）的端點——配對、我的裝置、開關連線、系統預設與帳號設定——由 `DESIGN.qalum-remote.md` 規範：
權限與檢查見 `RM-060`、`RM-061`，回應形狀見它的附錄 A。

**CN-043** — Suspension MUST close the principal's live Control Channels with the revocation close
reason (`ID-057`, `ID-035`) before returning success. Reporting a suspension whose tunnels are still
serving is the failure `ID-057` exists to forbid.

---

## 7. Live connections

**CN-050** — "Current connections" MUST be derived from the live registry — the channel map, the
tunnel registry and the prefix allocator — and MUST NOT be derived from `session` rows with a NULL
`ended_at`. An open row after an unclean stop is history that has not been reconciled yet
(`AUD-002`), not a connection anyone can close.

**CN-051** — Each live connection MUST report: session id, principal id and display name, the id of
the device key or API key that opened it and that key's label (which device; a device key's hostname
when it has no label, `AUTH-015`), allocated prefix and the public host it serves, client address and
whether that address came from a trusted hop (`TP-004`), start time and elapsed duration, bytes in
and out, and request count. This is `ID-060`'s "who is using it right now", as a table.

**管理員 MUST 看得到別人連線的完整明細，不是彙總數字**（2026-09-06 決定）。理由是這張表要支撐
的判斷是「**要不要立刻切斷**」：來源位址與它是否來自受信任跳板決定這條連線是不是從預期的地方
來的，credential id 與標籤決定是哪一台裝置，用量與已持續時間決定事情已經發生到什麼程度。只給
「這個人有 N 條連線」沒有辦法做這個判斷。

同一組欄位 **MUST** 同時進入稽核紀錄（`AUD-001`），使這個判斷在事後仍然重建得出來——即時檢視
只在連線還活著時存在，而安全事件的調查總是在之後。

**CN-052** — The live view is per-node. A deployment running more than one `qalum-server` MUST NOT
be shown one node's registry as though it were the fleet; the response MUST identify the node it came
from. The registries are in-memory by construction, and a view that silently covers one node reads as
"nobody else is connected".

**CN-053** — Close MUST target one connection identified by its session id. Closing by credential
would close every channel that credential holds, and a credential can hold several.

The channel map is keyed by credential id today (`identity.ChannelMap`), so v0.2 adds a session-id
keyed handle alongside it. Both are needed: revocation acts on a credential (`ID-034`), the console
acts on a connection.

**CN-054** — A console-initiated close MUST use a close reason distinguishable from transport failure
and from revocation, and the client MUST treat it as terminal — `failed`, not `reconnecting`
(`CLI-003`, `CD-021`).

Reusing `revoked` would tell the user their credential is dead when it is not. Reporting a transport
error would be worse: the daemon's backoff (`CLI-002`) would reconnect within seconds and the button
would appear not to work. The new reason is `closed_by_owner`, and both the CLI's terminal
classification and its rendering MUST recognise it.

**`closed_by_owner` 對自動化同樣是終止狀態**（2026-09-06 決定）：不論客戶端是人在操作還是
無人值守的 daemon，收到這個原因都 **MUST NOT** 重連。有人按下關閉，重連就是把那個動作抵銷掉。

要讓通道自動回來是**外層監督者**的職責（systemd、Kubernetes 的重啟策略、CI 的重試），那是
部署方本來就握有的決定，不該由客戶端代為推翻。

**CN-055** — An owner-initiated close MUST release the allocated prefix immediately rather than
holding it for the grace period. `HM-015` exists so an unintended disconnect can reclaim its
hostname; a deliberate close is not one, and holding the prefix would make the console's next
question "why does the URL still return 503".

---

## 8. Device logins

**CN-060** — A "device login" in the console is exactly one device key (`AUTH-002`, `AUTH-003`): the
key `qalum login` made on that machine. The account's API keys (`AUTH-004`) are listed beside its
device keys, never mixed into them. Removing either is revocation (`AUTH-032`, `ID-034`), which closes
the channels it holds with a distinguishable close reason (`ID-035`), and the session row says it was
revoked (`AUD-002`).

This section used to say a device login was a row of the `credential` table, the `pth_` credential of
the model `AUTH-001` replaced. `qalum login` never wrote that table after 2026-09-07, so screens that
read it showed every account with no devices; schema version 12 drops it.

**CN-061** — The console MUST NOT present revocation as deletion. The row survives so audit
attribution survives (`ID-016`, `AUD-012`); the wording and the list state MUST say revoked, and
revoked keys MUST remain visible — collapsed by default is fine, hidden is not.

**CN-062** — The device key list MUST show the key's hostname and key id (`AUTH-015`), its label when
it has one, created time, last used time (`ID-033`), whether the key currently holds a live channel, and
revoked state. Without the last-used and live-channel columns the user cannot tell which entry is the
laptop in front of them. The API key list shows the same, without hostname. The owner's list and an
administrator's view of it are the same list.

**CN-063** — Revoking needs `devicekeys:revoke` or `apikeys:revoke` for one's own keys and the `.any`
form for anybody else's (`AUTH-073`), recorded as an administrative action (`CN-023`). The key is named
on the route of the account it belongs to — `/me/…` for one's own, `/admin/users/{id}/…` for that user's
— and a key of anybody else answers as absent on either route: neither confirms an id somebody guessed.
A revocation MAY say why, as `{"reason": "…"}` in its body: at most 200 characters and no control
characters, or it is refused with 400 and nothing is revoked. The reason is kept as the key's
`revoke_reason` and in the audit record of that revocation; without one both say
`revoked from the console`. It is a body and not a query parameter, because a query string lands in
access logs and a reason may name a person or an incident.

---

## 9. Frontend delivery

**CN-070** — The console frontend is Vue 3 + TypeScript, built by Vite from `web/console/` to
`web/console/dist`, and embedded into the server binary with `go:embed`. No runtime asset directory,
no CDN, no external font or analytics origin.

**CN-071** — `go build ./...` and `go test ./...` MUST succeed on a clean checkout with no Node
toolchain present. A committed placeholder `index.html` satisfies the embed.

A Go module that cannot compile without `npm ci` makes every contributor to an unrelated package pay
for the console. The placeholder keeps the Go build self-contained and the asset pipeline optional.

**CN-072** — A release build MUST fail rather than ship the placeholder. The placeholder carries a
sentinel string; the release check asserts its absence.

This is the failure mode `CN-071` creates: the cheapest way to build is now the way that produces a
binary serving an empty page. Nothing in the repository would catch that today — there is no CI
configuration at all — so the check must be a test, runnable by the same `go test` as the rest of the
gates.

**CN-073** — The SPA is served at `/console/` with history fallback: an unknown `/console/*` path
returns `index.html`, and an unknown `/v1/console/*` path returns the JSON error envelope. A JSON
client MUST NOT receive an HTML page, and a deep link MUST NOT 404 on reload.

**CN-074** — Console responses MUST set `Content-Security-Policy: default-src 'none'; script-src
'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri
'none'`, plus `X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer`. The build MUST
NOT emit inline scripts, so no `unsafe-inline` escape hatch is needed.

**CN-075** — The live views (the overview, own connections, all connections) MUST stay current
without a reload, by server push. `GET /v1/console/events` is a stream of change notices
(`application/x-ndjson`, one JSON object a line) that carries no data, only which view has
changed -- `connections` or `pending_users` -- and the view re-reads it through its ordinary
endpoint, so paging, permissions and the shape of every answer stay as they are. A tunnel opening
or closing on this node is told as it happens; what else a view shows -- a tunnel's counters, the
approval queue, which any node may change -- is compared once an interval and told only when it
moved. A notice goes only to a caller who may read what changed (`CN-022`; the approval queue only
to `users:approve`). The stream opens with `hello` (the node, `CN-052`, and the interval), sends a
`heartbeat` every interval, resolves the session and its permissions again at every interval
(`CN-012`) and ends with `end` once they no longer hold, and ends when the server shuts down. It
belongs to a console session; a device-key request is refused. Without a stream -- no `hello` one
interval after the view read, a stream that broke or went quiet for three intervals, a proxy that
holds the response back (`CN-077`) -- the view MUST poll at the interval and try the stream again
with a growing pause. The interval is bounded: default 5 s, configurable, minimum 1 s. Not a
WebSocket: a streamed response passes the reference proxies (`EP-002`…`EP-005`) as it is, needs
no keepalive of its own beyond the heartbeat, and a proxy that buffers it costs the push, not the
view.

**CN-076** — The console MUST ship the same language set as the CLI (`en`, `zh-TW`, `ja`; see
`internal/cli/i18n/locales`). A management surface in a different set of languages from the tool it
manages is a documentation problem forever after.

**CN-077** — The console MUST work behind the reference edge proxies unchanged, which means it MUST
NOT depend on anything `EP-002`…`EP-005` do not guarantee: same-origin API (no CORS), no
request-buffering assumption, no path rewriting.

### 9.1 Configuration

New keys, all schema-derived so each is settable from file, environment and command line
(`CFG-005`…`CFG-014`) with no per-key work:

| Key | Default | Meaning |
|---|---|---|
| `console.enabled` | `true` | serve the console and its API |
| `console.accessTokenTTL` | `5m` | `CN-010`; rejected above 15m |
| `console.sessionTTL` | `720h` | absolute session lifetime |
| `console.idleTimeout` | `72h` | session expiry after no use |
| `console.pollInterval` | `5s` | `CN-075` interval: how often the event stream compares and sends a heartbeat, and how often a view polls without a stream |

---

## 10. Audit

**CN-080** — Every console mutation MUST be audited with the acting principal and the affected
principal (`ID-058`). Event types reuse the existing constants where they fit
(`credential_revoked`, `principal_created`, `principal_modified`, `principal_suspended`,
`principal_resumed`, `principal_deleted`, `admin_action`) and add `console_login`,
`console_login_failure`, `console_logout`, `console_session_revoked`, `console_refresh_reuse`,
`connection_closed`, `password_changed`, `password_change_failure` (`CN-027`).

**CN-081** — Audit details MUST NOT contain access tokens, refresh tokens, cookie values, password
material, or signing keys (`AUD-016`).

**CN-082** — A console read MUST NOT be audited except where `AUD-015` already requires it (reads of
the audit trail itself: the audit page, the export and verify, `CN-085`) or where `CN-083` requires it.
Recording every list refresh at a five-second poll would bury the events that matter under its own noise.

**CN-083** — 管理員調閱**他人**的連線或 session 明細，這個動作本身 **MUST** 寫入稽核，記錄
操作者、被檢視的對象與時間。

看別人的來源位址、裝置、用量是一個權力，行使它應該留下紀錄——這正是 `CN-051` 讓管理員看得到
完整明細所交換的條件。使用者檢視**自己的**連線不在此列。

**去重是必要的，不是最佳化**：即時檢視收到變更通知就重讀，沒有串流時每五秒輪詢一次（`CN-075`），逐次記錄一小時就是七百多筆，
正是 `CN-082` 要避免的噪音。實作 **MUST** 以「操作者 × 被檢視對象 × 時間窗」去重，窗內只記
第一次。

### 10.1 稽核頁（2026-11-11，0.6.0）

**CN-084** — 主控台 **MUST** 提供稽核頁（`/audit`，需要 `audit:read`，導覽列「管理」區只對有這個 permission 的帳號出現）：

- 依起訖時間、帳號 ID、事件類型篩選，篩選條件就是匯出的條件（`AUD-014`）。時間以瀏覽者當地時間輸入，送出的是那個時刻（RFC3339，UTC）。
  事件類型可以填多個，以逗號分隔，符合其一即列出。網址的 `?since=&until=&principal=&type=`（`type` 可重複）預填篩選，
  讓別的頁面能直接連到一段紀錄。
- 由新到舊，一頁一頁讀（`CN-042`），每列顯示時間、seq、事件類型、受影響的帳號、執行者（detail 的 `actor_id`），
  內容摘要與全部欄位。帳號以顯示名稱呈現，已刪除的帳號（`AUD-012`）以 ID 呈現。
- 有 `audit:export` 的帳號可以把目前篩選的整份紀錄匯出成 JSON Lines：頁面依 `X-Qalum-Next-Cursor` 讀完每一頁再下載，
  不會只拿到第一頁。

**CN-085** — `GET /admin/audit/events` **MUST** 回答 `{events, names, next_cursor}`：`events` 由新到舊（依 seq），
`detail` 是存下的 JSON 物件本身；`names` 是這一頁提到的帳號（受影響者與執行者）的顯示名稱；分頁依 `CN-044`。
每一次請求本身寫一筆 `audit_read`（`AUD-015`），記下篩選條件與是否為接續的頁。

### 10.2 每一個寫入動作的稽核事件

**CN-086** — 每一個會改變狀態的請求 **MUST** 寫入稽核，失敗的認證與成功的一樣（`AUD-005`、`AUD-006`）。
下表是全部的寫入端點與它們寫的事件；新增一個寫入端點而沒有列進這張表，`console/audit_coverage_test.go`
TestEveryWriteRouteHasAnAuditEvent 會失敗。

| 方法 | 路徑 | 事件 |
|---|---|---|
| POST | `/auth/login` | `console_login`；失敗 `console_login_failure` |
| POST | `/auth/refresh` | `console_refresh`；重用已輪替的 token `console_refresh_reuse` |
| POST | `/auth/logout` | `console_logout` |
| GET | `/auth/oidc/callback` | `console_login`；被拒（交易失效、state 不符、token 不被接受、待核准、停用）`console_login_failure`，`method: oidc` |
| POST | `/auth/oidc/create` | `principal_created`，`source: oidc`、`status`（含待核准）；被拒 `console_login_failure`，`method: oidc_create` |
| POST | `/auth/oidc/bind` | `identity_bound`；密碼錯誤等 `console_login_failure`，`method: oidc_bind` |
| PATCH | `/me` | `principal_modified` |
| POST | `/me/password` | `password_changed`；目前密碼錯誤 `password_change_failure` |
| DELETE | `/me/devicekeys/{key_id}` | `credential_revoked` |
| POST | `/me/apikeys` | `api_key_created` |
| DELETE | `/me/apikeys/{key_id}` | `credential_revoked` |
| DELETE | `/me/identities/{id}` | `identity_unbound` |
| POST | `/device/pending/{handle}/approve` | `device_key_approved`；需要確認碼時 `device_key_confirmation_issued` |
| POST | `/device/pending/{handle}/reject` | `device_key_rejected` |
| POST | `/device/manual` | `device_key_approved` |
| PUT | `/settings` | `setting_changed`，每個變更的設定一筆（`SET-008`） |
| POST | `/admin/users` | `principal_created` |
| PATCH | `/admin/users/{id}` | `principal_modified` |
| DELETE | `/admin/users/{id}` | `principal_deleted` |
| PUT | `/admin/users/{id}/password` | `password_changed` |
| POST | `/admin/users/{id}/approve` | `user_approved` |
| POST | `/admin/users/{id}/reject` | `user_rejected` |
| POST | `/admin/users/{id}/roles` | `role_granted` |
| DELETE | `/admin/users/{id}/roles/{role}` | `role_revoked` |
| POST | `/admin/roles` | `role_created` |
| PATCH | `/admin/roles/{role}` | `role_updated`；改名時 detail 有 `new_name` |
| DELETE | `/admin/roles/{role}` | `role_deleted` |
| PUT | `/admin/permission-grants` | `permission_granted`／`permission_revoked`，每項一筆（`AUTH-075`） |
| DELETE | `/admin/users/{id}/devicekeys/{key_id}` | `credential_revoked` |
| DELETE | `/admin/users/{id}/apikeys/{key_id}` | `credential_revoked` |
| POST | `/admin/users/{id}/suspend` | `principal_suspended` |
| POST | `/admin/users/{id}/resume` | `principal_resumed` |
| POST | `/admin/oidc/providers` | `oidc_provider_created` |
| PUT | `/admin/oidc/providers/{id}` | `oidc_provider_updated` |
| DELETE | `/admin/oidc/providers/{id}` | `oidc_provider_deleted` |
| POST | `/me/connections/{session_id}/close` | `connection_closed` |
| POST | `/admin/connections/{session_id}/close` | `connection_closed` |
| POST | `/admin/audit/archive` | `audit_archived`（乾跑為 `audit_read`）（`ID-067`） |
| POST | `/me/remote/pairings` | `remote_pairing_started`（`RM-070`） |
| POST | `/me/remote/pairings/{id}/confirm` | `remote_paired`；代碼錯誤、密碼錯誤、session 太舊、配對已過期 `remote_pairing_failure` |
| DELETE | `/me/remote/devices/{id}` | `remote_pairing_revoked` |
| POST | `/me/remote/devices/{id}/connections/{cid}/open` | `remote_command`：被拒時當下寫（`result: refused`），送出的指令在有結果或結果待確認時寫 |
| POST | `/me/remote/devices/{id}/connections/{cid}/close` | `remote_command`（同上） |
| POST | `/me/remote/devices/{id}/connections` | `remote_command`（同上；`action: create`，`detail` 另有 `connection_name`） |
| PUT | `/me/remote/devices/{id}/connections/{cid}` | `remote_command`（同上；`action: update`） |
| DELETE | `/me/remote/devices/{id}/connections/{cid}` | `remote_command`（同上；`action: delete`） |
| PUT | `/admin/remote/policy` | `remote_policy_changed`，因此撤銷的每組配對另寫 `remote_pairing_revoked` |
| PUT | `/admin/users/{id}/remote` | `remote_access_changed`，因此撤銷的每組配對另寫 `remote_pairing_revoked` |
| DELETE | `/admin/remote/devices/{id}` | `remote_device_deleted` |

主控台以外會改變狀態的路徑也都有事件：控制通道的認證 `auth_success`／`auth_failure`、前綴取得與釋放
`prefix_claimed`／`prefix_released`；CLI 登入核准 `device_key_approved`、確認碼次數用盡 `device_key_confirmation_exhausted`；
啟動時的 seed `seed_admin_applied`；保留作業 `audit_archived`／`audit_purged`（`ID-064`）。讀取稽核的請求寫 `audit_read`，
調閱他人明細寫 `foreign_detail_read`（`CN-083`）。Remote 連線（`RM-020`）的認證與控制通道一樣寫 `auth_success`／`auth_failure`
（`detail.channel: remote`）；停權、刪除帳號與撤銷 device key 連帶撤銷的配對，各寫一筆 `remote_pairing_revoked`。

2026-11-11 的盤點補上了表中原本沒有紀錄的五處：以 provider 建立帳號（含進入待核准）、綁定時密碼錯誤、provider 登入被拒、
以 provider 建立帳號被拒，以及 refresh 輪替（`CN-020` 本來就要求）。

---

## 11. Milestones

Sequenced so nothing ships that cannot be revoked, and the API precedes the UI that consumes it.

**W1 — Session foundation.** V2 migration; persisted secret store; JWT plus rotating refresh; local
login; per-request session and status
resolution; audit events. *Exit:* a suspended principal's console request is refused on the next
request; a replayed refresh token revokes the family; a server restart does not invalidate sessions.

**W2 — Read API.** `/me`, `/me/connections`, `/me/devicekeys`, `/admin/users`, `/admin/connections`,
`/admin/sessions`; store list queries and indexes; pagination. *Exit:* the live view of a running
deployment matches `qalum ps` plus the server registry, and a response identifies its node
(`CN-052`).

**W3 — Mutations.** Suspend and resume, modify, create, delete with cascade refusal; credential
revocation; per-session connection close with `closed_by_owner` carried end to end into the CLI's
terminal classification. *Exit:* closing a connection from the console leaves the daemon in `failed`,
not reconnecting; suspending a user with a live tunnel returns only after the channel is closed.

**W4 — Console UI.** Vue 3 app, embed, placeholder and release check, CSP, i18n, both consoles.
*Exit:* `go test ./...` passes with no Node present; a release build refuses the placeholder; the
admin and user views drive every W2 and W3 endpoint.

Conformance rows are added to `docs/design/CONFORMANCE-CHECKLIST.md` **with** the tests that verify
them, never before: `internal/conformance` fails the build when a name in that document does not
resolve to a real test, which is the property that makes the column worth reading.

---

## 12. Open Questions

| # | Question | Notes |
|:--:|---|---|
| ~~Q-1~~ | ~~Should an admin see another user's session history in detail, or only counts?~~ **已回答：完整明細**（見 `CN-051`） | Full history is the useful answer under pressure; it is also the most personal data the console would surface. `AUD-015` audits audit reads for this reason |
| ~~Q-2~~ | ~~console 要不要自己的 session 列表（「登出我其他瀏覽器」）？~~ **已答：延後**，屬新功能，依 v0.2 範圍原則等 v0.2 結束後再談。原註記：| The data model supports it; the screen is extra surface. Deferred until asked for |
| ~~Q-3~~ | **已決定：要**。機器用的金鑰是使用者在管理介面上建立的 API key（`AUTH-004`）。重新認證、稽核與速率限制的細節待定 |
| ~~Q-4~~ | ~~Is `closed_by_owner` terminal for automation too?~~ | **已回答：是，對自動化也是終止狀態**。重連要由外層監督者決定，見 `CN-054` 一節 |
