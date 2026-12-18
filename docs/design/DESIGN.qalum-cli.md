# DESIGN — QALUM Client CLI

**Status:** Design draft
**Applies to:** `qalum` (client CLI and daemon)
**Related:** QALUM — Edge Proxy & Deployment Specification v0.1 (requirements `CLI-001` … `CLI-003`, `SEC-005`, `SEC-006`)

---

## 0. Purpose

This document defines the command surface, process model, and naming rules for the QALUM client. It is a design document, not a conformance specification: the normative Client-class requirements live in the specification. Where this document adds a requirement that third-party clients must satisfy, it is marked and should be migrated into the specification before v1.0.

Requirements here are identified `CD-NNN`.

---

## 1. Design Constraints

| # | Constraint | Consequence |
|---|---|---|
| C-1 | A connection is long-lived and must survive the invoking shell | Requires a daemon; the CLI cannot own the tunnel |
| C-2 | The server allocates the public hostname and may not honour the requested prefix | The prefix is a request, not a claim; output must show both |
| C-3 | Authentication failure is terminal and must not be retried (`CLI-003`) | The state model needs a terminal state visually distinct from retrying |
| C-4 | Three persistent object classes exist, with state in two different places | Command shape must signal local vs remote ownership |
| C-5 | The CLI is used both interactively and in automation | Interactivity must degrade safely without the script author opting out |
| C-6 | The upstream may speak TLS on a self-signed local certificate | Upstream protocol must be configurable, and verification off by default |

---

## 2. Core Invariants

An implementation MUST maintain all of the following.

1. **`connect` is a verb and never takes a subcommand.** It accepts a connection name, flags, or nothing (interactive). `connect list` must not exist — listing configured connections is `config connection list`, listing running tunnels is `ps`.
2. **`config <noun>` manages local state; top-level nouns manage server state.** `config server` and `config connection` are local. `app` and `domain` call the server API. The shape of the command tells the user where the state lives.
3. **No runtime alias is ever registered as a command.** Server names, connection names, and app names are data. The command tree is static, so `--help` and shell completion never depend on configuration. CLI plugins (CD-129) are programs, not data, and are not added to the tree either: completion never lists them, and only `qalum --help` names the installed ones: the valid ones in its command list, marked `*`, and the invalid ones in a section of their own.
4. **The CLI process never holds a tunnel** *(amended in v0.2 — see §14)*. `connect` hands the request to the daemon in both modes; only the CLI's own lifetime differs. With `-d` it reports the first outcome and exits, and killing the CLI must not close that tunnel. Without `-d` it stays attached, and the tunnel lives exactly as long as that connection — Ctrl-C, a closed terminal and a killed process all end it. The daemon owns the tunnel either way, which is what makes both visible to `ps`.
5. **At most one daemon per config home.** Concurrent `connect` invocations converge on a single daemon without a spawn race.
6. **The daemon owns reconnect policy.** Backoff (`CLI-002`) and terminal-failure determination (`CLI-003`) live in the daemon. The CLI only queries state; it never decides whether something is retryable.
7. **A requested prefix is not a claim.** Any output that shows a requested prefix must also show what was actually assigned.
8. **Terminal failure must be visually distinct from retrying.** A state that will never recover must not render like one that is counting down.
9. **Non-TTY disables interactivity automatically.** Automation is safe by default, without the script author knowing a flag exists.
10. **Missing required input without interactivity is an error.** Never silently substitute a default — a script that "succeeds" while doing the wrong thing is worse than one that fails.
11. **`config connection remove` never touches the server registry.** Removing a local shortcut must not release a hostname, and the confirmation must say so.
12. **Command metadata has one source of truth.** Names, aliases, and reserved words come from a single registry consumed by both the parser and any validation.

---

## 3. Designs Deliberately Not Adopted

### 3.1 `<tool> <target> <command>` positional syntax

Rejected. The pattern suits tools where the user switches frequently between many equivalent endpoints. QALUM has three runtime namespaces (servers, connections, apps) and users work against one server almost always. Putting a runtime alias in the leading positional slot would reintroduce a disambiguation problem for no benefit.

Instead: a current server, with per-invocation override.

```bash
qalum config server use work
qalum connect demo
qalum connect demo --server staging
```

A consequence worth noting: no argv rewriting or normalizer layer is needed, and the parser's static command tree is used directly.

### 3.2 `up <port>` ad-hoc tunnels as the primary interface

Rejected as the primary form. Named connections are the interface; the connection is the unit users name, share, and script.

An ad-hoc form exists *inside* `connect <name>` rather than beside it (amended 2026-11-07, after users reported that saving a connection before the first tunnel was a chore): `connect <name> --service-port <port> [--app <prefix> ...]`.

- The name is **required**. The daemon keys every tunnel by name, so without one `ps` and `disconnect` would have nothing to point at.
- A saved `<name>`: the flags override it for this run and are never written back.
- An unsaved `<name>` with `--service-port`: the tunnel opens from the flags, and **once it is established** the user is asked whether to keep it. Saving is never silent: it needs a `y`, or an explicit `--save`. Where nobody can be asked (non-interactive, `--json`) it is not offered and not done. It is saved where `config connection add` would write it: the local config under one, the user config with `--global` or where there is none (`CD-093`).
- An unsaved `<name>` without `--service-port` stays "not configured", exit 2, so a mistyped name never becomes a tunnel.

Because it is the same command, invariant 1 still holds: `connect` takes a connection name, flags, or nothing, and never a subcommand.

### 3.2a Server addresses and names

A server is saved as `{name, host}`. `host` has one stored form, `scheme://host[:port]` (bare host is https; lower case; the scheme's default port and any trailing slash dropped; no path, query, fragment or credentials, which are refused rather than discarded), produced by one function that `config server add|modify`, `login` and `Load` all use. An address another saved server already has is refused.

A server can be addressed by its name or by any writing of its address that normalizes to the same one; the name wins when both fit, and an address that fits two servers (a configuration from before duplicates were refused) resolves to none.

`login <address>` for a server that is not saved saves it only after the key is approved, under a name taken from the user (the normalized address is the default, and what is used when nobody can be asked or `--name` is absent). Device key files are filed by name; a name that sanitising for the filesystem would alter carries a short hash of the name, so two names never share a file, and a key filed under the old bare name is still read for the server it records.

### 3.3 `config connect`

Rejected on grammar. `config connect add` reads verb-on-verb. The configured object is a **connection** (a noun); `connect` is the act of using one. Keeping the parts of speech distinct removes the ambiguity structurally rather than by documentation.

### 3.4 A single binary serving both roles

Rejected. The specification defines Server and Client as distinct conformance classes (§2.3). One binary blurs claims of the form "this deployment conforms to the Client class", and puts server attack surface on developer laptops. Two binaries, one module.

### 3.5 Automatic remediation in `doctor`

Rejected. `doctor` touches tokens and daemon state, where a failed automatic fix is materially worse than a clear diagnosis. It reports and suggests the exact corrective command; it does not act.

---

### 3.3 偵測上游是否需要認證（原 `CD-023`）

**不採用。** 原本要求：客戶端若能判斷上游不需認證，就明確說出來，而不是發 `CD-022` 的通用警告。

要做到就得**主動對使用者自己的服務發一個未認證的請求**，看它回什麼。qalum 不應該替使用者
戳他自己的服務——那是一個未被要求的副作用，而且判斷本身只能是啟發式的：回 200 可能是首頁本來
就公開，回 401 也可能只是那一條路徑要認證。

`CD-022` 的固定警告保留：`connect` 一律說明上游現在公開可達。

### 3.4 持久前綴宣告（`app`）與自訂網域（`domain`）— 延後

**不在 v0.2 範圍內，但保留在規範中，日後實作。**

`app` 是把前綴從臨時（`HM-010` ephemeral，通道關閉即釋出）變成**宣告佔用**（claimed，持續到
刪除為止，衝突時直接拒絕而非替換）。沒有它，使用者不在線上時前綴可被他人取得——網址無法寫進
webhook 設定或文件。相關條文：`HM-010`、`CD-016`。

`domain` 是把使用者自有的網域綁到 app 上，取代 `<prefix>.<tunnel domain>`。需要網域所有權驗證
（`TLS-006`）與憑證簽發（`TLS-005`，`_acme-challenge` CNAME 委派）。

**延後的理由**：兩者都是新功能，而 v0.2 的範圍是修正 v0.1 走錯方向或漏做的東西。

在實作之前，`qalum app` 與 `qalum domain` 維持為說明主題，不提供操作。

### 3.6 自動 port：由 qalum 代為啟動 dev server（模型 B）— 不採用

2026-11-09 與 §4.5 採用的模型 A（看行程的工作目錄）一起評估過，記錄在此，以免日後重提時重做一次。

**模型**：`qalum connect web -- npm run dev`。qalum 啟動指令，只認自己子行程樹開的 port
（Windows 用 Job Object 列出子行程，Linux 走 `/proc`，macOS 用 `lsof`），再把通道開到那個 port。

**優點**：證據直接——子行程就是 qalum 自己啟動的，不會把同一目錄下不相干的行程誤認進來，也不用
讀別的行程的工作目錄。

**不採用的理由**：

- dev server 一定要經由 qalum 啟動。IDE 的執行按鈕、turbo 之類的工具、已經在跑的 server 都接
  不上——這些正是一般前端開發的啟動方式。
- 子行程的 stdin／stdout、Ctrl-C 轉送、qalum 被結束時清理子行程，全都綁在 CLI 上，實際上只能
  前景執行。這和連線的 `detach` 設定（`CD-083`）衝突：設成背景的連線不能用這個模式，`-d` 也不行。
- 使用者自己重啟 dev server（最常見的情況）就等於結束 qalum 與通道，公開網址也可能跟著換。
- 它根本不需要目錄層的根目錄。需求是動態綁定只對目前目錄的目錄層設定有效，根目錄是用來判斷
  「這個目錄的 server」的依據；模型 B 用不到它，和這個需求無關。

兩種模型遇到 Docker 或 WSL 裡的 dev server（listen 的是轉發行程）都偵測不到。

### 3.7 自動 port：在 port 範圍內挑第一個有在 listen 的 — 不採用

最直覺的做法，也是最危險的。dev server 會換 port，正是因為原本的 port 被**別的服務**占用；「範圍
內第一個有在 listen 的」偏偏就會挑中那個服務，把使用者沒打算公開的東西放到網路上。

§4.5 的 `servicePortRange` 只是縮小候選的範圍，範圍內的 port 仍然必須屬於工作目錄在目錄層根目錄之內的行程。

## 4. Command Surface

```text
qalum
├── login <server> [--label <text>] [--no-browser] [--qrcode] [--new-key] | logout [<server>] | whoami
│
├── config
│   ├── init        [<name>] [--server] [--app] [--service-port <port>|auto] [--service-dir] [--service-port-range]
│   ├── server      add | list(ls) | use | modify | remove(rm)      [--global | --local]
│   ├── connection  add | list(ls) | modify | rename | remove(rm)   [--global | --local]
│   └── lang        <en|zh-TW|ja>
│
├── connect <name> [-d|--detach] [--json] [--random | --no-random] [--no-check] [--server|--app|--service-*] [--save | --no-save] [--global | --local]
├── disconnect <name> | --all
├── ps
├── logs <name> [-f]
├── inspect [<name> [<id>]] [-f] [--json] [--status] [--path] [-n] [--body req|resp] [--raw] [--curl]
│           [--enable | --disable | --clear] | --web [--port] [--no-open] [--revoke]
├── replay <name> <id> [--yes] [--json] [--method] [--path] [-H "Name: value"]… [--remove-header]… [--body-file]
│
├── app             list | show | create | delete      → server API
├── domain          list | add | verify | remove       → server API
│
├── daemon          status | stop | restart
├── doctor
├── version
│
└── <plugin> …      → qalum-<plugin>, when no built-in command has the name (CD-129)
```

### 4.0 Authentication

```bash
qalum login <server>              # register this machine's public key
qalum logout [<server>]
qalum whoami
```

`login` is the AUTH-010..015 flow: generate a key pair, register the public
half, print a URL, and wait for a person to approve it. There is no method to
choose in the terminal, so the requirements that existed to keep that choice
honest are gone with it.

A machine that already holds an approved key for the server is asked about
first: `login` sends `GET /v1/console/me` signed with it. If the server
accepts it, nothing is registered and nothing is revoked -- `login` makes the
server the current one, prints that the machine is already registered and
which account the key acts for, says on stderr that `--new-key` replaces it,
and exits 0; a `--label` given then is reported as not used. Registering anew
on every run left one more key in the console each time, and let anybody able
to run `login` on the machine swap out a working credential. Only a 401 -- on
the challenge (revoked, or unknown to the server) or on the signed request (a
signature that does not verify, or an account no longer active) -- goes on to
a new key, with a line on stderr saying why. Any other outcome says nothing
about the key, and replacing it would revoke one that works: `login` changes
nothing and exits 4 when the server was not reached or answered 502/503/504, 3
on a 403, and 1 otherwise, naming `--new-key` as the way to replace the key
anyway. `--new-key` skips the question and always registers a new key.

Three things can follow the approval (`DESIGN.qalum-identity.md` §1.2–1.3):

- If the account that approved asks for a confirmation code (`AUTH-026`), the
  poll says `awaiting_confirmation` and `login` prompts on stderr and reads the
  code from stdin -- a terminal or a pipe. A wrong code says how many attempts
  are left; with none left, or with nothing to read, `login` exits 3. This is
  device-key login only: `QALUM_TOKEN` and API keys never involve a code.
- `login` then asks the server, with the key just approved, which account it
  belongs to, and prints it on stdout after the `Registered … as device key …`
  line, with a hint on stderr for the case where it is the wrong account
  (`AUTH-016`). It is printed as the part its owner cannot choose -- the local
  username, a verified email, or the account id -- with the display name after
  it in brackets, control and bidi characters removed. The account is stored in
  the key file; `whoami` shows it on the device-key row and as `account` in
  `--json`. Not being able to read it is a warning on stderr, not a failure:
  the key is registered either way -- unless the server refuses a challenge for
  the key it just approved (401/403: revoked on the spot), in which case
  `login` exits 3 and leaves the existing key file untouched.
- If the machine already held an approved key for the server -- replaced with
  `--new-key`, or one the server no longer accepted -- `login` revokes
  it once the new key is stored, with `DELETE /v1/console/me/devicekeys/{id}`
  signed by that old key -- so the request acts as the old key's account,
  whichever account approved the new one. Left alone, the old key stayed live
  under its account with its private half overwritten here, or not, wherever a
  copy of the key file went. Success is a line on stdout naming the old key and
  the account it acted for. A key the server no longer accepts (401/403 on the
  challenge) has nothing to revoke and is passed over in silence; any other
  failure is a warning on stderr, and `login` still exits 0.

Revoking a key closes the channels it holds (`ID-034`) with a reason the
daemon treats as terminal (`ID-035`). A tunnel whose key was revoked because a
later `login` replaced it is the one exception: when the key file holds an
approved key other than the one the tunnel last presented, the daemon
reconnects with it. Its reconnects always take the key id and the private key
from the same file, never the id the tunnel started with. Like any drop of a
tunnel that was up, that reconnect starts `CLI-002`'s backoff over: the count
measures one outage, not every outage since the tunnel was opened.

`logout` revokes the key the same way before it removes the key file, and the
channels it holds close as revoked. A server that cannot be reached does not
keep the key here: the file is removed, and `logout` says the key is still live
on the server.

**CD-004** — The client MUST query the server for its supported authentication
methods before prompting, and MUST NOT hardcode knowledge of any identity
provider. Adding a provider server-side must require no client change.

**CD-007** — The client MUST NOT retain identity-provider tokens. An IdP
refresh token is a full identity credential, and keeping one on every device
that has ever run `login` spreads the blast radius of a lost laptop well beyond
QALUM.

**CD-110** — `login --qrcode` MUST also draw the login URL as a QR code, on
stderr after the URL and before the fingerprint line, and MUST NOT open a
browser. It is for a terminal seen through a remote desktop (AnyDesk,
NoMachine): the URL cannot be copied out of it, and the login is approved on
the phone that reads the code, so a browser opened on the machine would only be
in the way. The URL is still printed (`AUTH-012`). The code is drawn with
half-block characters, two rows of modules to a line, quiet zone included;
light modules are the drawn glyphs and dark ones are left blank, so it reads
right on a terminal with a dark background. A URL that cannot be encoded is a
warning on stderr, and the login goes on. A login that keeps the machine's
existing key prints no URL, and so no code.

See `DESIGN.qalum-identity.md` §1 for the server side.

### 4.1 Connections

```bash
qalum config connection add <name> \
  --app <prefix> \
  --service-port <port>|auto \
  [--service-protocol http|https] \
  [--service-sni <name>] \
  [--service-tls-verify] \
  [--service-dir <dir>] [--service-port-range <lo-hi>] \
  [--global | --local]

qalum config connection list [--global | --local]
qalum config connection modify <name> [...] [--global | --local]
qalum config connection rename <name> <new-name> [--global | --local]
qalum config connection remove <name> [--force] [--global | --local]
```

`--app` is the **requested** public prefix (C-2). A connection names no server (`CD-126`). Under a local config the connection is written to the local config, and `--global` writes the user config instead, as with `git config` (`CD-093`); `auto`, `--service-dir` and `--service-port-range` are valid only in a local config (§4.5).

**CD-126** — 連線不指定 server。存起來的連線只描述要公開什麼：本機服務、要求的公開名稱、協定與選項；開在哪台
server 是**每一次執行**的選擇。每個會開通道或要指定 server 的命令都用同一個順序決定：`--server` → 目錄層的
`currentServer` → 使用者層的 `currentServer`（`CD-091`）。三者都沒有時，可以互動就從已存的 server 選一台，
不能互動就 exit 2，說明加 `--server` 或用 `config server use` 選一台。

- `config connection add|modify` 沒有 `--server`；`connect` 快速啟動存下的連線不記這次的 server。
- `config init <名稱> --server` 只把那台 server 設為目錄層的 `currentServer`（§4.4），連線本身不記。
- 舊版寫在連線裡的 `server` 讀取時忽略，寫回時不再寫出。
- `config connection list` 沒有 SERVER 欄，`--json` 沒有 `server`；執行中的通道開在哪台看 `ps`。
- daemon 開已存連線（`CD-119`、`CD-121`）與 Remote 開啟（`RM-041`）也照這條：server 屬於那一次執行。

2026-11-24 修訂：原本新增連線時把當下的預設 server 寫進連線，之後換預設 server 不影響已存的連線，
`connect --server` 卻又能覆蓋它；Remote 也因此只能允許連線「綁定」的那台 server，互動清單還會列出允許不了的連線。

**CD-128** — `config connection rename <名稱> <新名稱> [--global | --local]` 改一條連線的名稱，其他設定照舊。
它是獨立的命令，不是 `modify --name`：改名不是多一個設定值。別的檔案以名稱記著這條連線，要跟著搬；以舊名稱
執行中的通道也得先關，否則它會掛在一個已經沒有任何連線叫這個名字的名稱下。

- 寫哪一份照 `CD-093`；要改的名稱只在另一份設定時，說明它在哪個檔案（同 `modify`）。缺參數時可以互動就問
  （先從要寫入的那一份選連線，再問新名稱），不能互動 exit 2（`CD-031`）。
- 拒絕（exit 2，什麼都不寫）：新名稱是空的或只有空白（同 daemon API `POST /connections` 的名稱規則）；新名稱在
  同一份設定已經存在（與舊名稱相同也算）；以舊名稱的通道正在執行（連線中、已連線、重新連線中），提示先
  `qalum disconnect <名稱>`。檢查通道只問已經在跑的 daemon，**MUST NOT** 為此啟動 daemon（`CD-015`）：沒有
  daemon 就沒有通道。daemon 在、卻問不到（忙碌、舊版）時是錯誤，不猜。
- 警告（stderr，照樣改名）：新名稱和另一份設定的連線同名。在目錄層之下，目錄層的那一條取代使用者層的那一條
  （`CD-091`）。
- 跟著搬的狀態，各自在自己的鎖內讀改寫：`remote.json` 的排除（使用者層的連線，依名稱、每台 server）與允許
  （目錄層的連線，依根目錄＋名稱；id 與核准時的目標不變）；`daemon-state.json` 的停止紀錄（`stopped`）與上次
  server（`lastServer`，`CD-121`）——只有使用者層的連線有，daemon 只讀使用者層。`daemon-state.json` 的讀改寫
  因此和 `config.lock` 一樣持有 `daemon-state.lock`：改名的 CLI 與執行中的 daemon 可能同時寫它。
- 順序：先驗證全部前提，再寫。`remote.json` 先只收緊——新名稱加上舊名稱的每一筆排除、刪掉新名稱在同一個
  根目錄留下的舊允許——然後改設定，再移除舊名稱的排除、把允許搬到新名稱，最後改 `daemon-state.json`。daemon
  每 3 秒重讀設定與 `remote.json`（`RM-030`），任何一次都不會讀到少了排除的新名稱。新名稱原本就有的排除保留：
  排除不因改名而消失。
- 任何一步失敗都是錯誤，並說明哪些已經改了：`remote.json` 一開始就寫不了時什麼都沒改（exit 1）；設定已經
  改名之後，`remote.json` 或 `daemon-state.json` 寫不了也是錯誤（exit 1），說明新名稱已經被排除在舊名稱被排除的
  每台 server 之外、哪些紀錄還留在舊名稱下。
- daemon API `POST /connections/{name}/rename` `{"name": "<新名稱>"}` 是 `config connection rename --global`，
  同一份 Go 實作（`daemon.RenameConnection`）：200 `Connection`；400 `bad_request`；404 `connection_not_found`；
  409 `connection_exists`、`tunnel_running`；設定改名之後的寫入失敗是 500 `config_unwritable`，`error` 說明哪些已改。
  設定有變就送 `config` `connections` 事件（`CD-117`）。
- Remote：使用者層連線的 id 由名稱導出（`RM-031`），改名後主控台看到的是另一條連線。主控台不能改名（`RM-080`）。

2026-11-28 加入。

### 4.1.1 Prefix requests and random fallback

**CD-008** — `--app` is a request. The client MUST display the allocated prefix alongside the requested one wherever both exist (HM-009).

**CD-009** — Substitution requires both server support and client acceptance:

| Flag | Behaviour when the prefix is taken |
|---|---|
| `--random` | Accept `<requested>-<random>` |
| `--no-random` | Fail rather than accept a substitute |

The default comes from `randomFallback` in config, **defaulting to `reject`**. A random URL has little value for the main use — sending a colleague a link — and an explicit failure is more useful than a working tunnel at an address the user did not expect. Where the server has random fallback disabled, `--random` has no effect and the request fails regardless; the server says so in the refusal (HM-011), and the client tells the user that this server does not assign substitute names.

**CD-016** — `app create` MUST NOT apply random fallback. Claiming a persistent prefix is a request for *that* name; substituting another is never the intent (HM-010).

**CD-017** — The client MUST NOT interpret or elaborate on an allocation refusal. The server does not distinguish "taken" from "reserved" from "refused by policy" (HM-013), and the client must not invent a distinction:

```text
✗ prefix "demo" is not available

  try another name, or use --random to accept an assigned one
```

A request refused with a substitute already acceptable (`--random`, or `randomFallback: accept`) is never advised to use `--random`: the same request again is refused the same way. Where the server's refusal states that it does not substitute (HM-011), the client says so:

```text
✗ client: prefix refused by server; this server does not assign substitute names

  this server does not assign substitute names, so --random has no effect here; try another name
```

That is a setting of the server, the same for every prefix, so relaying it is not the elaboration this requirement forbids (HM-013). Where the refusal does not state it (a server that predates the statement), the advice is only `try another name`. The `ps` row of such a tunnel gives the same advice in place of `qalum connect <name> --random`. The daemon reports the request's acceptance as `accept_random` and the server's statement as `no_substitute`, because the `ps` rendering the row is not the command that opened the tunnel.

### 4.2 The `--service-*` group

All flags describing the local upstream share a prefix, so the topology segment each flag addresses is visible at a glance: `--service-*` is the local upstream, `--app` is the public prefix, `--server` is the control host.

| Flag | Default | Notes |
|---|---|---|
| `--service-port` | — | Required. A local config may say `"auto"` instead (§4.5), and `config connection add|modify` accepts `auto` when writing one |
| `--service-protocol` | `http` | `https` when the local port speaks TLS |
| `--service-sni` | `localhost` | Local certificates are usually issued for `localhost`, not `127.0.0.1` |
| `--service-tls-verify` | off | See below |

**CD-001** — With `--service-protocol https`, the client MUST NOT verify the upstream certificate unless `--service-tls-verify` is given.

The upstream is `127.0.0.1`; there is no meaningful man-in-the-middle to defend against, and local certificates are self-signed as a matter of course. Verifying by default would make nearly every first attempt fail, sending users to search for how to disable it — a path that tends to disable more than necessary.

**CD-002** — The client MUST connect to `127.0.0.1`, not `localhost`, to avoid IPv6 resolution ambiguity, while sending `--service-sni` as the TLS server name.

### 4.3 Upstream response rewriting

**CD-003** — The client MUST rewrite upstream response headers that leak the local origin, before forwarding into the tunnel:

| Header | Rewrite |
|---|---|
| `Location` | `http(s)://(localhost\|127.0.0.1)(:port)?/…` → `https://<public-host>/…` |
| `Refresh` | Same, in the URL portion |
| `Set-Cookie` | Drop a `Domain=` attribute naming `localhost` or `127.0.0.1` |

Each value is rewritten on its own, and every value is forwarded: a response that sets three cookies sends three `Set-Cookie` lines, and each is one cookie, never split on commas (an `Expires` date contains one).

Rewriting is placed on the client because it is closest to the upstream and knows the real local address; the public hostname is available from the `Host` the server forwards under `HH-003`. **The server MUST NOT also rewrite** — doing it in both places produces double-rewrites that are hard to diagnose.

This requirement should migrate into the specification, since a third-party client that omits it produces broken redirects.

### 4.4 目錄層設定

2026-11-09 加入。公司的 repo 要能在和客戶討論時快速提供原型：連線的設定應該跟著 repo 走，clone 下來、
把服務跑起來、`qalum connect web` 就好，不必每個人各自 `config connection add`。名詞照
[`GLOSSARY.md`](GLOSSARY.md)：這一層叫**目錄層**（local config），`~/.qalum/config` 叫**使用者層**
（user config）；project 是保留字，不用來指這一層。

**CD-090** — 除了使用者層的 `~/.qalum/config`（`CD-018`），CLI **MUST** 從目前目錄往上找
`.qalum/config`，找到**最近的一個**就停，當作目錄層；`.qalum` 所在的目錄是目錄層的**根目錄**。
往上找 **MUST NOT** 越過使用者的家目錄，家目錄本身不算（那裡的 `.qalum` 是使用者層）；起點不在家目錄
底下時一路找到該磁碟的根目錄。與使用者層同一路徑的檔案（`QALUM_CONFIG_HOME` 可能把它放在路徑上）
**MUST NOT** 當作目錄層。目錄層的檔案存在卻無法讀取或解析時是錯誤（exit 2，指出檔案），**MUST NOT**
默默退回只用使用者層：那會開出和目錄層描述不同的通道。

**CD-091** — 合併規則：`servers`、`connections` 以名稱合併，同名時**整筆**以目錄層為準，不做欄位
級合併。`currentServer`、`randomFallback` 目錄層有設就覆蓋。`language`、`interactive`、`daemonIdle`、
`cliPluginsExtraDirs`（`CD-129`）是個人設定，**只看使用者層**，目錄層裡寫了也不採用。讀取名稱的命令（`connect`、`ps`、`doctor`、
`whoami`、`admin`、`login` 的名稱解析、`config server|connection list`、互動選單）用合併後的結果；
有目錄層時 `config … list` 多一欄 SOURCE（`user` 或目錄層的檔案路徑），沒有目錄層時表格維持原樣，
`--json` 一律多一個 `source` 欄位。`config … list --global|--local` 只列其中一份（`CD-093`）。

**CD-092** — 目錄層屬於外來輸入：clone 下來的 repo 等於陌生人定義了你的 server 與連線。

- 目錄層的 server 與使用者層**同名但位址不同** **MUST** 報錯（exit 2，指出兩個位址與檔案）。device
  key 依 server 名稱存放，照用就等於拿使用者核准給 A 位址的金鑰去對目錄層指定的 B 位址簽章。
- 目錄層的 server 與使用者層某個 server **位址相同、名稱不同**時，它就是使用者那一台：目錄層的
  `currentServer` 指到它時改用使用者的名稱。同一個 repo 的成員不必取一樣的名字。
- 目錄層新增的 server 沒有金鑰，要先 `qalum login <名稱>`；成功後以同名、同位址存進使用者層，
  金鑰仍然只放在 `~/.qalum/keys/`（`CD-019`）。

**CD-093** — 寫到哪一份設定，照 `git config` 的規則決定。目錄層由 `qalum config init` 建立，
如同 `git init` 建立 repository 的 `.git/config`：

- 寫入命令（`config server|connection add|modify|remove|use`、`config connection rename`、`connect` 快速啟動的儲存）預設寫
  **目前目錄往上找到的目錄層**（`CD-090`），如同 `git config` 預設寫 repository 的
  local 設定。找不到目錄層時寫使用者層，那裡只有這一份。
- `--global` 寫使用者層 `~/.qalum/config`。`--local` 寫目錄層，在目錄層之下它就是預設（同 git）。
  兩個同時給是 usage error。
- 沒加 `--local`、也找不到目錄層：寫使用者層。
- 加了 `--local` 卻找不到目錄層：非互動模式 exit 2，說明從哪個目錄往上找、請先 `config init`；
  互動模式改問是否在目前目錄 `config init`，回答 yes 就建立（同 `config init` 不帶參數）後照常寫入，
  其他回答同非互動模式報錯。**MUST NOT** 改寫使用者層代替。`connect --local` 在開通道之前就處理。
  `config … list --local` 只讀不建檔，兩種模式都報錯。
- `config server|connection list` 預設列合併後的結果（`CD-091`）；`--global`、`--local` 只列那一份，
  如同 `git config --list --global|--local`。只列使用者層時不加 SOURCE 欄。
- `login`（server 與它的金鑰屬於個人，`CD-092`）與 `config lang` 等個人設定（`CD-091`）一律只寫
  使用者層，沒有這兩個旗標。

2026-11-11 修訂：原本寫入命令一律只寫使用者層，目錄層建立後只能手動編輯，CLI 無法決定設定寫到
哪裡。改照 `git config` 之後，在目錄層之下執行寫入命令，原本寫使用者層，現在寫目錄層，是破壞性
變更（CHANGELOG 有遷移方式）。與 git 不同的一點：git 在 repository 外不加 `--global` 寫入會失敗，
qalum 在沒有目錄層的地方只有使用者層一份，照舊寫它。

寫入目錄層時：

- 命令只讀、只改要寫的那一份，不經過合併後的結果：經過合併會把另一份的項目一起寫進去。
- 寫回時只寫目錄層有的欄位（`currentServer`、`randomFallback`、`servers`、`connections`），順序同
  `config init`；檔案裡其他的鍵原樣保留，個人設定不會被寫進去，檔案權限不變。
- 寫回之前先依 `CD-091`、`CD-092` 合併一次。結果會讓這個目錄的命令全部報錯時（目錄層的 server 與
  使用者層同名、位址不同），拒絕（exit 2），檔案不動。
- `config server use` 指到只在使用者層的 server 時，和 `config init --server`
  一樣把它的 `{name, host}` 整筆寫進目錄層。目錄層已有同一個位址的 server 時就是那一台，用目錄層裡的
  名稱。
- `config connection add|modify` 的 `--service-port` 接受 `auto`，並接受 `--service-dir`、
  `--service-port-range`。`connect` 會拒絕的設定（`CD-094`、`CD-096`）在寫入當下就拒絕（exit 2），
  所以寫使用者層時給 `auto` 會被拒絕。`modify` 把自動 port 改成固定 port 時，同一次沒有重新指定的
  `serviceDir`、`servicePortRange` 一併移除，和 `connect` 臨時覆蓋時一樣。
- 存進目錄層的快速啟動連線用目錄層的 `randomFallback`，不用使用者層的。`connect` 的 `--global`、
  `--local` 只決定快速啟動的連線存到哪裡：名稱已經存過、或給了 `--no-save` 時沒有東西可存，exit 2。
- 互動選單只列要寫入那一份的項目；寫目錄層的 `config server use` 另外列出使用者層的 server。

`config init`：

- 在目前目錄建立 `.qalum/config`。已經存在、目前目錄是使用者家目錄、或目標就是使用者層時，
  拒絕（exit 2）。寫入用 `O_EXCL`，兩個 init 同時跑也不會互相覆蓋。
- `config init [<name>] [--app] [--server] [--service-port <port>|auto] [--service-dir] [--service-port-range]`：
  給了 `<name>` 就同時寫入一條連線，`--service-port` 預設 `auto`、`--app` 預設等於名稱；描述連線的
  旗標沒有 `<name>` 時是 usage error。`connect` 會拒絕的設定（§4.5）在 init 當下就拒絕。
- `--server` 指到使用者層已存的 server 時，把它的 `{name, host}` 整筆寫進目錄層並設為目錄層的
  `currentServer`，同事 clone 後就知道位址；金鑰各自 `login`。
- 上層目錄已有目錄層時仍可建立，並提示從這裡往下改用新的那一份。
- 檔案權限 0644：它要跟著 repo commit，裡面只有名稱與位址，沒有任何金鑰。
- 要改的項目只在另一份設定裡時，`config … modify|remove|use` 說明它在哪個檔案，以及拿掉（或加上）
  `--global` 就能改到，而不是回答「沒有這個名稱」。加 `--global` 的 `config server use` 存好之後，
  若這個目錄的目錄層指定了別的 server，提示這次的設定在這裡不會生效，不加 `--global` 才是改目錄層的選擇。

**daemon 依目錄解析**（2026-11-30，daemon API 1.2）。`CD-090`～`CD-099` 的規則只有一份實作：`internal/cli/config`
（`FindLocal`、`LoadEffectiveAt`、`OpenTarget`、`LoadForList`、`Overrides`）與 `internal/cli/localport`。CLI 從目前目錄呼叫，
daemon API 從 client 給的 `dir` 呼叫：

- `dir` 是往上找目錄層的起點，必須是絕對路徑、存在的目錄（否則 `400`）；daemon 不用自己的工作目錄，也不猜。沒帶
  `dir` 時只讀寫使用者層。`scope=local|global` 對應 `--local`／`--global`。
- 讀取（`GET /servers`、`/connections`）是合併後的結果，每筆帶 `source`（`user` 或目錄層檔案路徑），同
  `config … list --json`；寫入照 `CD-093` 寫目錄層或使用者層，寫回目錄層之前同樣先依 `CD-091`、`CD-092` 合併檢查。
  `POST /local-config` 就是 `config init`；`GET /diagnostics?dir=` 就是在該目錄執行 `doctor`（含自動 port 偵測，不開任何東西）；
  `remote allow|disallow --local` 對應 `PUT /remote/{server}/connections/{name}?dir=&scope=local`。
- `connect <已存名稱>` 用已存金鑰開啟時，改請 daemon 依名稱開啟：`POST /connections/{name}/connect?dir=<目前目錄>`，
  帶這次的 `--server`、`--app`／`--service-*`／`--random`／`--inspect`（`overrides`）、`--no-check` 與自動 port 選定的
  `pid`。daemon 用同一份程式再解析一次，開啟的就是它解析出的通道；CLI 自己仍先解析一次，以使用者的語言說明拒絕、
  在可以互動時發問、印出 §6.2 的區塊，所以使用者看到的訊息與 exit code 不變。daemon 回 `409 auto_port_ambiguous`
  （候選在兩次偵測之間變了）時，可以互動就讓使用者選、帶 `pid` 再送一次，不能互動就照 `CD-095` 的訊息以 exit 2 結束。
  快速啟動（名稱沒存過、全由旗標描述）與 `QALUM_TOKEN` 的 API key（`CD-118`：屬於這個命令的環境）仍以
  `POST /tunnels` 送出完整的通道。daemon 的 API 版本低於 1.2 時也走 `POST /tunnels`。

### 4.5 自動 port

2026-11-09 加入。很多前端 dev server（Vite 等）啟動時遇到 port 衝突會自動改用下一個 port，固定的
`servicePort` 在那之後就指錯了——而且指向的正是占用原 port 的那個服務。

**CD-094** — 目錄層的連線 **MAY** 寫 `"servicePort": "auto"`，意思是「在目錄層根目錄裡啟動的 server
現在 listen 的 port」。使用者層的連線寫 `"auto"` **MUST** 被拒絕（exit 2）：那裡沒有根目錄可以當依據。
`servicePort` 是 `"auto"` 以外的字串時，設定檔解析失敗，不得當成 0。命令列明確給了
`--service-port <port>` 時，這一次用固定 port、不做偵測（旗標只覆蓋這一次，§3.2）。`serviceHost`
指向非 loopback 位址的自動連線拒絕：自動 port 只在這台機器上找。

**CD-095** — 候選規則：

1. 只看 LISTEN 狀態、綁在 loopback 或 wildcard 位址的 TCP socket；同一行程同一個 port 同時 listen
   IPv4 與 IPv6 算一個。
2. 擁有者行程的**工作目錄**必須在目錄層的根目錄（或 `serviceDir`，`CD-096`）之內。比對的是檔案系統上
   的同一個目錄，不是字串：junction、symlink、macOS 的 `/tmp` 與 `/private/tmp`、Windows 的大小寫都
   視為同一個。
3. 有 `servicePortRange` 時只取範圍內的 port。
4. **剛好一個**：綁定它。**零個**：exit 6（`LocalPortNotListen`），訊息寫明搜尋的目錄；有行程因為
   權限讀不到工作目錄時，說明有幾個無法檢查。**多個**：可以互動時（互動模式開啟，而且不是
   `--json`）列出候選（port、位址、PID、行程名稱、工作目錄）讓使用者選一個，只用於這一次；不能
   互動或沒有回答時 exit 2，列出同樣的資訊，並提示用 `serviceDir`／`servicePortRange` 縮小範圍。

工作目錄只是間接證據：同一目錄下啟動的不相干行程（例如 `--inspect` 開的 Node 除錯 port 9229）也會
成為候選。規則因此是「多個就不猜」——把根目錄裡哪個 server 公開出去，猜錯的代價是把除錯介面或
管理介面放上網路。

各平台的取得方式：Windows 用 `GetExtendedTcpTable` 取得每個 listener 的擁有者，再讀該行程 PEB 的
`ProcessParameters.CurrentDirectory`（32 位元行程視為無法檢查）；Linux 走 `/proc/net/tcp{,6}`、
`/proc/<pid>/fd`、`/proc/<pid>/cwd`；macOS 的發行版沒有 cgo，用 `/usr/sbin/lsof`。其他系統以 exit 2
說明不支援。

**CD-096** — 自動連線 **MAY** 用 `serviceDir`（相對於目錄層根目錄的子目錄，預設根目錄）與
`servicePortRange`（`"lo-hi"`，1–65535）縮小候選。`serviceDir` 是絕對路徑、或用 `..` 離開根目錄
時 **MUST** 被拒絕：目錄層是別人寫的，能指到根目錄外就能讓自動 port 挑中這台機器上的任何 server。
這兩個欄位只在 `"auto"` 時有效，寫在固定 port 的連線上是 usage error，而不是默默忽略。

**CD-097** — 自動 port 轉發到 loopback 的**字面位址**：server 接受 IPv4（`127.0.0.1` 或 `0.0.0.0`）時
用 `127.0.0.1`，只 listen IPv6 時用 `::1`。這修訂了 `CD-002` 對自動 port 的適用方式：`CD-002` 要避免
的是 `localhost` 解析成哪一個的歧義，連線到偵測到的字面位址沒有這個歧義；而 Node 17 以後，dev
server 的 `localhost` 可能只綁在 `::1`。

**CD-098** — 自動 port 在通道的整個生命週期內 **MUST** 保持正確，公開網址不變：

- daemon 監看目前轉發的行程。它一結束就**立刻停止轉發**：請求一律回 503（附說明與
  `Retry-After`），不碰任何 port——它放掉的 port 下一個被誰拿走都不是根目錄裡的 server，常常正是 dev
  server 當初讓開的那個服務。Windows 用 `WaitForSingleObject`，Linux 用 pidfd（核心太舊退回輪詢），
  macOS 每 100ms 確認一次。
- 每秒重新套用 `CD-095`：目前轉發的行程仍在它的 port 上就保留（即使出現了其他候選——它是使用者
  選的那一個；短暫放掉 port 又回來時恢復轉發）；否則剛好一個候選就改轉發過去並寫進日誌；零個或多個
  時進入等待，沒有人可以問該選哪個。
- 剩餘風險：server 沒有結束行程、只關掉 listener，而別的行程在一秒內占用同一個 port，最多會轉發到它
  一秒。固定 port 的同一個風險是無限期的。

**CD-099** — `ps` 的 LOCAL 欄對自動 port 顯示 `5174 auto`，等待時顯示 `auto`，STATUS 顯示「已連線 ·
等待本機服務」。`ps --json` 加上 `local_auto`、`waiting`、`service_dir`、`service_pid`（加法；
`local` 是目前的 port，等待時為 0）。`connect` 的 §6.2 區塊在 forward 一行註明找到的行程與它的
工作目錄（`auto: pid 1234 node, <工作目錄>`；monorepo 裡這一欄分得出 `apps/web` 與 `apps/api`）。
「無法檢查」的數量不計作業系統本身的行程（Windows 上程式位於 Windows 目錄、或連名稱都讀不到的受保護
行程）：它們不會是根目錄裡的 server，算進去只會讓每一台機器都顯示一串無關的數字。`doctor` 對自動連線實際跑一次偵測，回報找到的 port 或失敗原因。

---

## 5. Daemon

### 5.1 Model

CLI and daemon are the **same binary**: `connect` starts the daemon by re-executing itself. They talk over the daemon API, a versioned REST API on the owner-only IPC endpoint (CD-012, CD-113), so a daemon left running by an earlier release is recognised rather than misread, and other clients — the desktop app, plugins — use the same API.

```text
qalum connect demo
  │
  ├─ dial the daemon socket
  │    ├─ success ────────────────────────────┐
  │    ├─ ECONNREFUSED + socket file exists → remove stale socket, continue
  │    └─ no socket ──────────────────────────┤
  │                                           │
  ├─ re-exec self as `qalum __daemon` ─────┤   (hidden; absent from help)
  │    └─ wait for socket readiness, 5s timeout
  │                                           │
  ├─ GET /_ping: agree on an API version ─────┘   (a pre-0.7 daemon: ask for `daemon restart`)
  ├─ POST /v1.0/tunnels
  ├─ wait for first outcome: connected | terminal failure
  ├─ print result
  └─ exit — the tunnel remains in the daemon (detached), or
     hold the response stream until Ctrl-C (attached)
```

### 5.2 Requirements

**CD-010** — Exactly one daemon per config home. Mutual exclusion MUST come from exclusive creation of the listening socket, not from reading a PID file and then binding — the latter has a window between check and create.

**CD-011** — On `ECONNREFUSED` against an existing socket path, the client MUST remove the stale socket and retry once before reporting an error. Daemon crashes and reboots both leave stale sockets, and neither should require manual cleanup.

**CD-012** — The endpoint MUST be derived from the config home alone (`QALUM_CONFIG_HOME` or `~/.qalum`, absolute and cleaned), an input every client has. The daemon serves only its local owner, one per config home, so nothing overrides the endpoint: reaching another daemon means another `QALUM_CONFIG_HOME`, and `QALUM_HOST` is only the server an API key belongs to (AUTH-092), never an endpoint. Unix: `<config home>/run/daemon.sock`, created with mode `0600` in a `0700` directory; a path longer than the platform's socket limit is an error that suggests a shorter `QALUM_CONFIG_HOME`. Windows: the named pipe `\\.\pipe\qalum-daemon-<scope>`, `<scope>` the first 8 hex digits of the SHA-256 of the config home's path, with a DACL equivalent to `0600`. The CLI, a daemon it starts, a daemon started at boot and the desktop app arrive at the same endpoint without asking one another; nothing about the session asking (`$TMPDIR`, `$XDG_RUNTIME_DIR`) changes the answer. The endpoint carries authenticated tunnel control. (Before 0.8 the Unix socket was under the per-session runtime directory, moved by `QALUM_RUNTIME_DIR` or the config's `runtimeDir`; both are gone.)

**CD-013** — The daemon MUST shut down after all tunnels have been closed for a configurable idle period (default 5 minutes). A new connection during the countdown cancels it. A client following `GET /events` keeps the daemon up as an open tunnel does: no countdown runs while any is subscribed, and it starts over when the last one leaves. The desktop app follows events to show the tunnels; a daemon that shut itself down underneath it because nothing happened to be open would look like a crash. A daemon started with `__daemon --no-idle-shutdown` — what the boot entry runs (CD-122) — never counts down: it was started for the machine, not for a command, and `daemon status` says so (`idle_paused` `disabled`).

**CD-014** — `daemon status` MUST show the remaining idle countdown when one is running, and when none is, why: it was started with idle shutdown off (CD-013), tunnels are live, or clients are following its events (with how many). A daemon that disappears without warning reads as a bug, and one that stays up for no visible reason reads as a leak.

**CD-015** — No read-only command may start a daemon. `ps`, `logs`, and `daemon status` against a stopped daemon report "not running" and exit `0` — producing a process to answer a question about processes is surprising, and it would turn a habit of running `ps` into a way to accumulate daemons.

`connect`, `daemon start` and `daemon restart` are not read-only; each starts a daemon, because each is an explicit instruction to do so. An earlier implementation read this requirement as forbidding `daemon restart` from starting one, which left a command that stops and calls itself restart. The prohibition is on *implicit* starts.

"Not running" is said as such. `ps` names the config home it asked about, because the daemon is found by that path: a shell with a different `QALUM_CONFIG_HOME` reaches a different daemon, and "no tunnels are running" made that look like a daemon that had lost its tunnels.

A daemon that holds the socket but does not answer in time is **not** a stopped daemon. On Windows a pipe exists only while its server holds it, so a dial that times out on a busy pipe means the daemon is there; on Unix the same holds for a timeout or a full backlog (`EAGAIN`). Read-only commands report it as an error (exit `1`) that names the socket and points to `qalum doctor`, rather than "not running"; `connect` keeps dialling it for as long as it would have waited for a new daemon to come up, rather than starting one that cannot bind. An earlier Windows build counted the timeout as "not running": `ps` printed an empty table and exit `0` while the daemon held a live tunnel, and `connect` reached the same daemon and refused to reopen it.

**CD-113** — CLI and daemon MUST talk over the daemon API: HTTP on the CD-012 endpoint, paths prefixed with the API version (`/v1.0/...`), errors as `{error, error_code, exit_code}`, streams as chunked NDJSON. `GET /_ping` MUST answer with `API-Version` and `Min-API-Version`, and a client MUST use the newest version both sides speak. `docs/api/qalum-daemon.yaml` is the API's one definition: every route the daemon serves is in it and nothing else is, and every schema's example decodes into the Go type that carries it and encodes back unchanged. Adding a field does not change the version; removing one or changing its meaning does. A version outside the daemon's range is refused with `api_version_unsupported` and `qalum daemon restart` named as the fix.

**CD-114** — The daemon MUST refuse, with `403`, a request whose `Host` is not `qalum-daemon` and a request carrying `Origin` or `Referer`. A browser cannot reach a pipe or a socket; the checks are for a socket forwarded somewhere a page can reach it.

**CD-115** — Upgrading replaces the binary but not a daemon already running from the old one. A daemon from 0.6.0 or earlier spoke a line protocol, and nothing is said to it in that protocol: every command against it, `daemon stop` and `daemon restart` included, MUST fail with exit `1`, say that the running daemon is from an older release, and tell the user to end the `qalum` process by hand (Task Manager on Windows, `kill` on Linux and macOS), because this CLI cannot stop it. `doctor` MUST warn with the same instruction. `connect` MUST NOT start a second daemon beside it. (0.7.0 kept a line-protocol `{"op":"stop"}` for `daemon stop` and `daemon restart` through the upgrade; 0.8.0 removed it, as the 0.7.0 CHANGELOG announced.)

**CD-116** — `qalum daemon start` MUST start a daemon when none is running and exit `0` when one already is, without starting another; `--json` says `{"running": true, "started": …, "socket": …}`. Against a daemon from another release it fails as every other command does (CD-115) rather than replacing it, because replacing it closes its tunnels, which is `daemon restart`. `daemon status --json` MUST include `socket` even when nothing is running, so a client in another language finds the daemon from it instead of re-deriving the config-home hash.

**CD-117** — `GET /events` MUST stream, as they happen, a tunnel registered (`created`), changing state or where an automatic port forwards (`state`), and removed (`removed`), each with the tunnel as it is (`removed`: as it was), a `warning` about a connection the daemon opened by name (CD-119), `daemon` `stopping` before the daemon stops, and `changed` for the user config's servers or connections (`config`, with `resource`), the stored credentials (`credentials`) and Remote's settings (`remote`) — once per change, whoever made it: at once after the daemon's own write, and after a write it did not make (the CLI's, CD-127, or a hand edit) when it next looks, every 2 seconds. A subscriber that falls more than 256 events behind MUST be disconnected rather than skipped: a stream with a hole in it leaves a client showing a state that is no longer true, while a closed stream makes it reconnect and list `/tunnels` again.

**CD-118** — A tunnel's credential MUST be one of two, named in `POST /tunnels` (`credential.kind`). `stored`, the default: the client names a server, and the daemon finds its address in the user config and presents the approved device key stored for it; only a server in the user config qualifies (`404` `server_not_found` otherwise, exit `2`, naming the user's servers and `qalum login <name>`), because a server reaches the user's config, with its key, by logging in (CD-092). A stored key never approved is `not_logged_in` (exit `3`) and says the login was not finished, not to set `QALUM_TOKEN`; no key at all is `no_credential` (exit `3`). `token`: the client supplies an API key and the address it belongs to. The daemon MUST NOT read `QALUM_TOKEN` or `QALUM_HOST` from its own environment — that is whichever command started it — so `connect` sends `token` when its own environment holds an API key for the server (AUTH-095), and `stored` otherwise. No response, event or log line may carry a token or a private key; a tunnel says only which kind it presents. The API has no field naming the daemon's key or where it is kept.

**CD-119** — `GET /servers` MUST list the servers of the user config with, for each, whether this machine holds an approved device key (`approved`, `pending` for a login not finished, `none`), never the key. `GET /connections` MUST list the saved connections of the user config (a connection names no server, CD-126), and `POST /connections/{name}/connect` MUST open one with the stored credential through the same path as `POST /tunnels`, giving the tunnel `connect <name>` gives (detached unless the request says otherwise), on the `server` the request names, else the user config's current server; with neither it is refused (`server_not_found`, exit `2`). What `connect` warns about in a terminal is said there too: an upstream on another machine or at a cloud metadata address (CD-025..CD-027) is reported as a `warning` event. A closed upstream port is not refused: the connection is one of the user config, which `connect` opens before its service is up as well (CD-041). Only the user config is read: a local config belongs to a working directory, which the daemon does not have; a connection with an automatic port is refused (`auto_port_needs_local_config`).

**CD-120** — `POST /logins` MUST log this machine in the way `qalum login` does — the same flow, one implementation (`internal/cli/login`) — and stream what happens: `started` with an id, the lines the CLI would print as `message`, `approve` with the URL, a `question` where the CLI asks its terminal (the confirmation code, AUTH-026; a new server's name), and `done` (server, key id, account) or `error` (with the CD-036 exit code). Answers come from `POST /logins/{id}/answer`. The key MUST be generated and written by the daemon, in the config home's key directory (CD-019) — the one the CLI and the stored credential (CD-118) use — and nothing the daemon sends may carry it. A client that closes the stream, or `DELETE /logins/{id}`, abandons the login, and nothing is stored. One login runs at a time. `qalum login` itself does not go through the daemon, and keeps its behaviour; removing these routes rolls the feature back without touching it.

**CD-121** — A saved connection in the user config MAY carry a restart policy, named after Docker's (`config connection add|modify --restart`): `no` (the default), `always`, `unless-stopped`. When the daemon starts — however it was started — it MUST open, detached and with the stored credential (CD-118), every connection whose policy is `always`, and every `unless-stopped` one that did not last end on purpose: the user disconnected it or left an attached `connect`, or the server closed it from the console or revoked its credential. That is remembered in the config home (`daemon-state.json`) and forgotten when the connection is opened again. Each opens on the server it was last opened on from this machine (`connect`, with `--server` or not; also remembered in `daemon-state.json`), or on the user config's current server when it never was: a connection names no server (CD-126), and a restart must not move a tunnel to wherever the current server points by then. A run Remote opened is not remembered; it lives on Remote's lease (RM-044). While the daemon runs nothing changes: a tunnel that drops is reconnected under every policy, as it always was, and one the server closes stays closed. A policy in a local config is refused: the daemon reads only the user config. A connection with an automatic port is skipped. After a `daemon restart` the tunnels it handed over open first (CD-130), and a policy leaves alone every name the handoff names, the attached ones included.

**CD-122** — `qalum daemon autostart enable` MUST install a boot entry that starts this config home's daemon when the machine starts, before anybody logs in, running as the user (never SYSTEM or root: the IPC admits only its owner, CD-012, and the keys are the user's) and naming the config home outright with idle shutdown off (`__daemon --config-home <home> --no-idle-shutdown`, CD-013; an entry made before 0.8 lacks the flag and is replaced by running `enable` again); `disable` removes it, `status` says whether it is there, and `--dry-run` shows what would be written and run without changing anything. Windows: a scheduled task with a boot trigger, S4U (whether or not the user is logged on, no stored password), least privilege, no time limit; creating it needs an elevated terminal, and a refusal says so. Linux: a systemd user unit, enabled, with lingering on (`loginctl enable-linger`); disabling leaves lingering alone, since other user services may need it. macOS: a LaunchDaemon with `UserName`, whose installation needs root and is printed for the user to run; it sets no environment, since the socket is in the config home (CD-012).

**CD-130** — `qalum daemon restart` sends `POST /shutdown` with `{"restart": true}`. The daemon MUST save a one-time handoff in `daemon-state.json` before stopping. If the write fails it MUST return HTTP 500 with `state_unwritable` and keep running. The next daemon consumes the handoff before applying CD-121 and skips all handed-over names when applying policies.

- The new daemon reopens detached device-key tunnels on the same server and app, preserving the current automatic port, inspection settings and stack membership.
- After closing its listener, the old daemon ends attached `connect` streams with `shutdown` and `restarting`. Each client waits up to five seconds for the replacement before starting one itself. It reopens its tunnel with the original credentials, including an API key held in memory.
- The CLI reports exclusions from `ShutdownResult` with a reason for each. Detached API keys stay off disk (`token_not_kept`), Remote controls its own leases (`remote_lease`, RM-044), and foreground Compose ends with its stream (`attached_stack`).

In-flight requests and inspection history end with the old process. Ordinary stops, crashes, idle shutdowns and reboots use CD-121 alone. A legacy daemon returning HTTP 204 performs a plain stop, so the CLI lists the closed tunnels.

**CD-127** — The daemon API (1.1) MUST also do, for the user config, what the CLI's commands do, through the same Go code, so a client that runs no CLI (the desktop app) gets the same rules and the same answers: `POST /servers`, `GET|PATCH|DELETE /servers/{name}` and `PUT /current-server` are `config server add|modify|remove|use --global`; `POST /connections`, `GET|PUT|DELETE /connections/{name}` are `config connection add|modify|remove --global` (an empty field takes that command's flag default; the same refusals: restart policy, inspect limits, port range, protocol), and `POST /connections/{name}/rename` is `config connection rename --global` (CD-128); `GET /credentials` and `DELETE /credentials/{server}` are `whoami` and `logout <server>` less `QALUM_TOKEN` (CD-118); `POST /remote/{server}/pairings`, `GET /remote/{server}/connections` and `PUT /remote/{server}/connections/{name}` are `remote on`'s pairing and `remote status|allow|disallow --global`; `GET /diagnostics` is `doctor --json` less what needs a working directory or the CLI's environment. Refusals are `400` `bad_request`, `404` `server_not_found`/`connection_not_found`, `409` `server_exists`/`server_host_taken`/`connection_exists`, each with exit code `2`. The CLI keeps writing the config itself, with no daemon needed. Every read-change-write of the user config, by the CLI or the daemon, MUST hold an exclusive lock on `<config home>/config.lock` (a reader holds it shared) and MUST replace the file through a temporary file and a rename, so neither loses the other's change and nobody reads a half-written file.

### 5.3 Why re-exec, and why a versioned API

A separate daemon binary needs discovery on `PATH`, version negotiation, and packaging as a second artefact. Re-exec of `os.Args[0]` requires none of that, and the daemon a `connect` starts is the version of the CLI that started it.

That does not make version skew impossible, and the API is versioned for the cases that remain: a daemon keeps running across an upgrade of the binary that started it, and the desktop app and plugins are separate programs, written in other languages against `docs/api/qalum-daemon.yaml`, that reach whatever daemon is running. The line protocol this replaced was justified by there being no second implementation to keep in step with; there now is.

---

## 6. State Model

**CD-018** — 設定檔的位置是 `~/.qalum/config`，**三個平台一模一樣**，一個字元都不差。
**MUST NOT** 使用 `os.UserConfigDir()` 或任何依平台而異的目錄。

那個函式回答的是另一個問題——「這個作業系統把應用程式設定放在哪」——所以它給三個答案
（Windows `%AppData%\qalum`、macOS `~/Library/Application Support/qalum`、
Linux `~/.config/qalum`），而且每一個都把 `qalum` 埋在系統目錄底下，順序是反的。
一條使用者背得起來、在任何一台機器上寫出來的 runbook 都讀得通的路徑，比遵循各平台慣例更有價值。

`QALUM_CONFIG_HOME` 覆寫整個目錄，其他檔案跟著走。

**CD-019** — CLI 寫到磁碟的每一樣東西都在這個目錄底下：設定 (`config`)、daemon 登記的連線組 (`stacks.json`，`ST-010`)、device key 的私鑰
(`keys/`)。CLI 不儲存任何 token：API key 只由 `QALUM_TOKEN` 提供（`AUTH-004`）。一個目錄就是全部足跡——使用者刪掉它，就等於把這台
機器上的 qalum 狀態清乾淨，不會留下一把還能連上 server 的金鑰。

這條規則的範圍是**寫到磁碟的狀態**。daemon 的 IPC socket 不在內，它依平台而異是本來就無法避免的
（Unix domain socket 與 Windows named pipe 是兩種不同的東西），規則見 `CD-012`。

**CD-020** — A connection is in exactly one of:

| State | Meaning | Recovers on its own |
|---|---|---|
| `connecting` | First attempt in flight | — |
| `connected` | Control Channel established | — |
| `reconnecting` | Backoff in progress (`CLI-002`) | Yes |
| `failed` | Terminal; will not retry (`CLI-003`) | **No** |
| `stopped` | Closed by user | No |

**CD-021** — `failed` MUST render differently in kind from `reconnecting`, not merely with different text. `reconnecting` shows an attempt count and a countdown; `failed` shows neither, shows a failure marker, and states the corrective command.

This is the invariant most likely to be lost in a later UI refactor. Without it a user sees a row that looks like it is working on the problem, and the tunnel is silently dead.

### 6.1 `ps`

```text
NAME   SERVER   REQUESTED  PUBLIC                             LOCAL  MODE      STATUS
demo   work     demo       https://demo-2.tunnel.example.com  3000   detached  connected · 14 reqs
api    work     api        https://api.tunnel.example.com     8080   detached  reconnecting · #3 · 8s
tmp    work     tmp        https://tmp.tunnel.example.com     5000   attached  connected
old    staging  old        —                                  3001   detached  ✗ auth rejected · qalum login staging
```

Separate `REQUESTED` and `PUBLIC` columns are required by invariant 7. Collapsing them would hide that `demo` became `demo-2`.

A `failed` row shows `—` under `PUBLIC` even when the tunnel once had an address: that URL no longer leads anywhere, and printing it makes a dead row look like a live tunnel. Its `STATUS` names the failure and the corrective command `CD-021` requires — a command, not the daemon's sentence, which does not fit the column; the full reason is in `qalum logs <name>`. `--json` keeps `public`, `reason` and `reason_code` as they were.

For a credential the server refused or revoked, the fix depends on what the tunnel presented, which the daemon reports as `credential` (`device_key` or `token`, the words `whoami --json` uses): `qalum login <server>` for a device key; for an API key, which no command creates (`AUTH-004`) and which `login` would not replace (`AUTH-095`), the cell says to put a new one in `QALUM_TOKEN`.

`MODE` is required by `CD-087`. `tmp` above disappears when the terminal holding it closes, and nothing in `STATUS` says so.

### 6.2 `connect` output

```text
  server    work (qalum.example.com)
  app       demo → demo-2          ⚠ demo already taken
  public    https://demo-2.tunnel.example.com
  forward   → http://127.0.0.1:3000

  ⚠  demo-2 has no authentication of its own; anyone with the URL can reach it

  connected · detached · qalum ps
```

Attached, the closing line says so instead, and names what ends the tunnel
(`CD-088`):

```text
  connected · attached · Ctrl-C closes the tunnel
```

**CD-022** — `connect` MUST state that the upstream is now publicly reachable (`SEC-006`), as a fixed part of the output rather than a confirmation prompt. A prompt trains users to dismiss it; a permanent line does not interrupt and remains true.

**CD-024** — 上游位址 **MUST** 可設定（`--service-host`），**預設 `127.0.0.1`**。允許指向非
loopback 的位址，讓一台跳板機可以曝露內網其他服務。

**CD-025** — **不拒絕任何位址。** 上游是 link-local（IPv4 `169.254.0.0/16`、IPv6 `fe80::/10`）
時，客戶端 **MUST** 發出**專門的**警告，與一般非 loopback 的提示分開——這一段涵蓋各家雲端的
metadata endpoint（`169.254.169.254`），而那個位址不需要認證就會交出這台機器的 IAM 認證資訊。

```text
  ⚠  169.254.169.254 is a cloud metadata endpoint; exposing it publishes this
     machine's instance credentials to anyone with the URL
```

這是 `SEC-005` 點名的風險。

**CD-026** — 判定 **MUST 對實際連線的位址進行**，不是對使用者輸入的字串。
`--service-host metadata.google.internal` 解析出來就是 `169.254.169.254`；只比對字串的過濾器
一行就能繞過。

**CD-027** — 上游不是 loopback 時，`connect` 的輸出 **MUST** 明確標示，並與 `CD-022` 的一般
公開可達警告分開陳述：

```text
  ⚠  the upstream is now publicly reachable; anyone with the URL can reach it
  ⚠  forwarding to 192.168.1.50 — a host other than this machine
```

使用者需要知道他曝露的不只是自己這台。


---

## 7. Automation

### 7.1 Interactivity resolution

**CD-030** — Interactivity is resolved in order:

```text
--no-interactive / --interactive=false     per invocation
QALUM_NO_INTERACTIVE                    environment
config.interactive: false                  persistent
stdin is not a TTY                         automatic
otherwise                                  enabled
```

The TTY check matters most: CI, pipes, and cron are covered without the script author knowing the option exists.

**CD-031** — With interactivity disabled, missing required input MUST fail with exit code `2` and name what is missing. It MUST NOT substitute defaults.

```text
✗ missing required options: --service-port

  qalum config connection add demo --app demo --service-port <port>
```

**CD-032** — With interactivity disabled, a destructive operation without `--force` MUST fail rather than proceed. Same rule as CD-031: the absence of a confirmation channel is not consent.

### 7.2 Machine-readable output

**CD-033** — `--json` on a query command (`ps`, `config … list`, `app list`, `doctor`) emits a single JSON document.

**CD-034** — `--json` on `connect` emits NDJSON events, one per line, flushed immediately. It applies in both modes: attached, the stream continues for the life of the tunnel; with `-d` it ends at the first outcome:

```json
{"event":"connected","name":"demo","requested":"demo","public":"https://demo-2.tunnel.example.com","local":3000,"ts":"2026-08-24T10:00:00Z"}
{"event":"reconnecting","name":"demo","attempt":3,"next_in_ms":8000}
{"event":"failed","name":"demo","reason":"auth_rejected","retryable":false}
```

**CD-035** — Every event describing a failure MUST carry `retryable`. It is the field CI uses to decide whether re-running could help; without it a pipeline either gives up on transient failures or retries permanent ones until quota is exhausted.

**CD-111** — `qalum admin` 的查詢命令 **MUST** 印出整份清單，不是第一頁（2026-11-11，0.6.0）。server 的每個清單都分頁
（console `CN-044`）；命令以最大頁（200）依 `next_cursor` 讀完每一頁，印出的形狀與「一頁剛好裝下全部」相同：
清單是全部的項目，`next_cursor` 是空字串，`--json` 也一樣。涵蓋 `admin user list`、`user pending`、`role list`、
`devicekey list`、`apikey list`、`session list`（含 `--active`）。

- `admin audit export` 依回應標頭 `X-Qalum-Next-Cursor` 讀完每一頁，邊讀邊寫到 stdout。server 標示截斷
  （`X-Qalum-Truncated: true`）卻沒有給游標（早於分頁匯出的 server）時，已收到的部分照寫，命令以 exit 1 失敗並說明，
  腳本不會把一部分當成全部。
- server 連續兩次給出同一個游標時以 exit 1 失敗並說明，不會無限迴圈。
- 旗標照 Identity §6 的寫法：`user list --status pending` 送出 server 的 `pending_approval`，`session list --user <id>`
  送出 server 的 `principal`。

### 7.3 Exit codes

**CD-036** — Exit codes MUST distinguish retryable from terminal conditions:

| Code | Meaning | Retry helps |
|:--:|---|:--:|
| 0 | Success | — |
| 1 | Unspecified error | — |
| 2 | Usage or configuration error | No |
| 3 | Authentication failed (`CLI-003`) | **No** |
| 4 | Server unreachable | Yes |
| 5 | Tunnel establishment failed | Maybe |
| 6 | Local service port not listening | No |
| 7 | Daemon could not be started | No |
| 130 | SIGINT | — |

A server that answers "not yet" is in the retryable row with an unreachable one (exit 4), because
neither has said anything about the credential: a **503** (`unavailable` -- its login-state cache is
down, `ID-081`) on the challenge or on the upgrade, and a **409** `challenge_expired` on the upgrade
(the server no longer holds the nonce this attempt signed, typically because it restarted between
issuing and checking it). The daemon backs off and dials again, and every dial fetches a fresh
challenge, so a first attempt made while the server restarts recovers instead of failing for good.
The challenge endpoint's **401** stays an authentication failure (exit 3): that is the key being
unknown or revoked.

`login` waits out the same conditions while it polls: a dropped connection or a 502/503/504 is
retried with backoff (from the poll interval, doubling, at most 30 seconds) until the registration's
own deadline, with one line on stderr saying so. A confirmation code sent while the server cannot
check it is sent again rather than reported as wrong. A **404** for the registration -- a server
that keeps login state in memory and restarted -- ends the login with the advice to run it again.

---

## 8. `doctor`

**CD-040** — `doctor` answers *"is this environment sound"*, not *"why did that operation fail"*. Per-operation diagnosis belongs to the operation. A command that fails with a bare transport error and refers the user to `doctor` has pushed its diagnostic burden onto the user.

| In scope | Out of scope |
|---|---|
| Runtime: config home readable and writable | Why a specific connection cannot reach its server — `connect` must say |
| Daemon: can start, socket permissions, stale socket present | Live tunnel state — that is `ps` |
| Per server: control host reachable, TLS valid, which credential applies (device key or `QALUM_TOKEN`) | Why a prefix was reassigned — `connect` shows it at the time |
| Per connection, **static only**: local port listening, `--service-protocol` matches what the port actually speaks | Server-side registry contents — that is `app list` |

**CD-041** — Connection checks MUST NOT establish a tunnel. Probing the local port and detecting a protocol mismatch requires no server contact.

The probe calls a port "not listening" (CD-036 exit 6) only when the connection is refused -- `ECONNREFUSED`,
or `WSAECONNREFUSED` on Windows. A host that does not resolve, or does not answer within the probe's time, is not
demonstrably closed: `connect` and the daemon's open by name go on and say so in the CD-027 warning, and `doctor`
fails the check with that reason instead of "nothing is listening".

Which opens refuse a closed port depends on where the connection is saved. A connection of a local config, and
one given by flags on the spot, is refused with exit 6 unless `connect --no-check` is given. A connection of the
user config is never refused for it: it is opened from anywhere, often before its service starts, and the tunnel
answers once the service does. The daemon's open by name follows the same rule: with `dir`, a connection of that
directory's local config is refused unless `no_check`, and without `dir` it reads only the user config, so it does
not refuse (§4.4, daemon API 1.2); a Remote open follows the approved connection's layer (RM-042). `doctor` checks every connection regardless.

**CD-042** — On a protocol mismatch, `doctor` and the first `connect` attempt MUST name the mismatch and the corrective command. The raw symptom — a TLS handshake failure, or HTTP parsing binary data — is not interpretable by most users.

```text
✗ 127.0.0.1:8443 requires TLS, but connection "demo" is configured as http

  qalum config connection modify demo --service-protocol https
```

**CD-043** — `doctor` supports `--json` and exits non-zero when any check fails, so it can serve as a CI pre-flight.

---

## 9. Secrets

客戶端手上有兩種東西，處置不同。條號用 `AUTH-` 前綴，認證流程本身見
`DESIGN.qalum-identity.md` §1。

### 9.1 device key 的私鑰

**AUTH-090** — 私鑰是本機的一個檔案，由 CLI 產生，**MUST NOT** 透過網路送出。註冊時送出的是
公鑰。

**AUTH-091** — 設定檔 **MUST NOT** 存放私鑰或任何等價的秘密，只存參照。

**AUTH-097** — 私鑰檔在 POSIX 上 **MUST** 以 `0600` 建立；Windows 上依父目錄的 ACL，與設定
目錄相同。**預設不加 passphrase**，與 `ssh-keygen` 和 Ollama 的預設一致——CLI 指令執行頻繁，
每次要求輸入密語不可行。要加 passphrase 的使用者可以自行對該檔加密，代價是每次使用都要解鎖。

私鑰的處境等同 `~/.ssh/id_ed25519`。同一個使用者身分下能讀到檔案的程式，本來就能直接執行
`qalum`，所以檔案權限（而非加密）才是這一層真正的保護。

### 9.2 API key 與環境變數

**AUTH-092** — `QALUM_TOKEN` 攜帶使用者在管理介面上建立的 **API key**，並且 **MUST** 與
`QALUM_HOST` **成對** 使用：後者指定這把 key 屬於哪一台伺服器。

沒有 server 維度的金鑰會被送給任何一台已設定的伺服器。實測過：設定三台、只匯出一個 token，
三台都宣稱有金鑰，而其中一台**完整收到了整串 token**。為 CI 匯出開發環境的金鑰、之後手動連
一下正式環境，就足以把它送出去。

**AUTH-093** — 只設 `QALUM_TOKEN`、未設 `QALUM_HOST` 時，**MUST** 在真的要動用該金鑰時
報錯，訊息指出缺少哪一個變數。不需要金鑰的指令不受影響。

安靜地退回「目前 server」等於把金鑰送到使用者沒有指名的那一台——那正是這條要防的事；視同沒設
則是 CI 突然沒帶金鑰而沒有人知道原因。

**AUTH-094** — 比對以正規化後的 host 進行：去除尾端斜線、host 轉小寫、補上該 scheme 的預設
埠。`QALUM_HOST` 指向的 host **不需要**存在於設定檔中。

**AUTH-095** — `QALUM_HOST` 同時就是「目前 server」，並且**蓋過**設定檔中儲存的
`currentServer`。環境變數蓋過存檔狀態是通則，CI 也只有這樣才是可決定的。

**AUTH-096** — 這是破壞性變更：既有腳本只設 `QALUM_TOKEN` 即可運作。發布前 **MUST** 事先
通知，並在 `CHANGELOG.md` 記錄與說明遷移方式。

## 10. Internationalisation

Languages: `en`, `zh-TW`, `ja`.

**CD-060** — Resolution order:

```text
--lang > QALUM_LANG > config.language > system locale > en
```

**CD-061** — Message catalogues use `nicksnyder/go-i18n`, embedded with `//go:embed`. The binary stays single-file with no runtime message path.

**CD-062** — Message keys follow `<area>.<command>.<detail>`, for example `connection.add.missingPort`. Keys are the stable identifier; English text is not, and MUST NOT be used as the lookup key even though go-i18n permits it. Using English as the key means every wording fix silently invalidates translations.

**CD-063** — Message files are TOML, one per language, named by tag: `en.toml`, `zh-TW.toml`, `ja.toml`.

**CD-064** — A missing key MUST fall back to `en` for that individual message, not for the whole catalogue, so a partially translated language degrades message by message rather than reverting wholesale.

**CD-065** — CI MUST fail on a key present in `en.toml` and absent from another catalogue. Without this check, translations drift silently and the gap is discovered by users.

**CD-066** — Messages carrying counts MUST use go-i18n's plural forms rather than string concatenation. This is the main reason for taking the dependency: `zh-TW` and `ja` have one plural form while `en` has two, and hand-rolled pluralisation encodes the English shape into the message structure.

---

## 11. Repository Layout

Single module, two binaries.

```text
qalum/
├── go.mod                     module github.com/<owner>/qalum
├── cmd/
│   ├── qalum/              client CLI and daemon (one binary)
│   └── qalum-server/       server
├── pkg/
│   └── protocol/              wire types, exported
├── internal/
│   ├── cli/                   command tree, flags, output
│   ├── daemon/                supervision, backoff, IPC
│   ├── connection/            upstream dialling, rewriting
│   ├── config/                config home, schema, migration
│   ├── secret/                QALUM_TOKEN + QALUM_HOST (AUTH-092..095)
│   ├── i18n/                  catalogues
│   └── server/                server implementation
├── deployments/
└── docs/
    └── api/qalum-daemon.yaml   the daemon API (OpenAPI 3.1, CD-113)
```

**CD-070** — `pkg/protocol` is exported because the specification anticipates third-party Client implementations (§2.3). Everything else stays `internal/`.

**CD-071** — `internal/server` MUST NOT be imported by `cmd/qalum`. Enforce with a lint rule; the boundary is the design intent of §3.4 and is easy to erode by convenience.

**CD-123** — The tunnel protocol (`pkg/protocol`) has versions — 1 up to 0.4.0, 2 from 0.5.0 — and the two ends MUST negotiate one. A build speaks `MinProtocolVersion` through `MaxProtocolVersion`. The client's `register` frame names its range: `proto` the oldest, which is all a server from before negotiation reads, and `protoMax` the newest; a frame without `protoMax` is a range of one. The server MUST pick the newest version both ranges hold and name it in `alloc` (`proto`, with its own newest in `protoMax`); with nothing in common it MUST refuse before allocating anything, closing with `1008` and a reason that names both ranges and which end to upgrade — the one whose newest is older than the other's oldest. The client MUST accept any version in its own range, and refuse one outside it with both versions and which end to upgrade. A release MUST speak every version the previous minor release did, so either end can be upgraded first; `MinProtocolVersion` is raised only in a minor release whose CHANGELOG announced it the release before. 0.7.0 speaks 2 through 3 (CD-124); adding negotiation changes nothing a version-2 peer reads, since both ends ignore fields they do not know. A new kind of tunnel or a new frame format is a new version, not a change to an existing one.

**CD-124** — From protocol 3 a body chunk crosses the Control Channel as a WebSocket binary message instead of a JSON `body` frame with base64 in `b`: byte 0 is `0x01` (a body chunk), byte 1 holds flags (`0x01` is the end of the body), bytes 2–3 the length of the stream id, big-endian, then the stream id, then the body bytes as they are. Every other frame is JSON text on every version, the handshake included, since neither end knows the version before `alloc`. Each end MUST send body chunks in the form the negotiated version uses, so a channel on protocol 2 — one end from 0.5.0 or 0.6.0 — never carries a binary message. A binary message that is not a body chunk, or is shorter than its stream id, is a broken peer and ends the channel, as malformed JSON does; a protocol-2 body whose base64 does not decode fails that exchange alone (ERR-006). Body chunks stay at most `MaxBodyChunk` and every message within `MaxFrameBytes`. `pkg/protocol` keeps `Encode`/`Decode` as they were — a body chunk stays in `b` — and adds `Marshal`/`Unmarshal`, which carry it in `Frame.Data` on either version. Why: JSON with base64 cost a third more bytes and a scan and transcode of every one, and set the server's CPU per transferred byte (`docs/qc/2026-11-22-throughput.md`).

**CD-125** — From protocol 3 each stream has a flow-control window in each direction (LIM-003). A sender MUST NOT have more than `StreamWindow` (4 MiB) of a stream's body sent that the receiver has not yet passed on, and waits for credit when it has used it up; the wait holds up that stream only. The receiver returns credit with a JSON frame `{"t":"window","sid":<id>,"n":<bytes>}` once it has passed on `WindowGrant` (1 MiB) more -- the server once the bytes are written toward the caller, the client once the application has read them. The client feeds each request body to the application from its own goroutine, so an application slow to read one upload holds up no other request on the tunnel. A peer that sends past twice its window is broken and that stream fails. On sustained backpressure the server fails the individual stream: a write to the caller that makes no progress for `limits.requestBodyIdleTimeout` ends that response abnormally (ERR-006), and the channel and its other streams carry on. A channel on protocol 2 -- one end from 0.5.0 or 0.6.0 -- has no windows: no window frames, no waiting, and the server keeps its 8 MiB per-stream queue bound, past which it fails the stream. Why: without it the server could only end a response once the caller fell 8 MiB behind, and a download larger than that to a caller slower than the tunnel broke part way behind any proxy that does not buffer whole responses (`docs/qc/2026-11-22-runestone.md`).

### 11.1 Toolchain

Pin explicitly rather than tracking latest:

```go
go 1.xx
toolchain go1.xx.y
```

> The current Go release is not known to this document. Fill in the version in use and treat bumps as deliberate changes.

Suggested dependencies, all replaceable:

| Concern | Choice | Note |
|---|---|---|
| Command tree | `spf13/cobra` | Static tree only; no argv rewriting needed given §3.1 |
| Interactive prompts | `yarlson/tap` | Go port of `@clack/prompts`; terminal only, gated by CD-030; piped input is read as lines |
| i18n | `nicksnyder/go-i18n` | Decided; see §10 |
| TTY detection | `golang.org/x/term` | |
| Logging | `log/slog` | Standard library |

---

## 12. Specification Impact

Items this design surfaces that belong in the specification rather than here:

| Item | Reason |
|---|---|
| `CD-003` upstream response rewriting | A third-party client omitting it produces broken redirects; also fixes the responsibility split so the server does not rewrite as well |
| `CLI-001` … `CLI-003` | Currently in the edge-proxy specification, which is the wrong home. Move to a Client CLI specification when one exists |
| "Connect Profiles" in §20 | Too narrow. The client manages **connections** (local shortcuts) and interacts with **apps** (server-side registered resources); the current wording conflates them, and the distinction is exactly what invariant 11 protects |
| Exit code taxonomy (CD-036) | Third-party clients used in CI need the same retryable/terminal distinction |

---

## 13. Open Questions

| # | Question | Notes |
|:--:|---|---|
| ~~Q-1~~ | ~~同一筆連線連兩次？~~ **已答：拒絕**（`CD-086`：兩種模式都算執行中）。原註記：| Rejecting is simpler. Allow only if the server supports multiple tunnels per prefix for load sharing, which would also require `ps` to render duplicate names |
| ~~Q-4~~ | ~~Does the client accept a non-loopback upstream?~~ | **已回答：接受，但加防護並明確告知**（`CD-024`…`CD-027`） |
| ~~Q-5~~ | ~~`logs` 走記憶體還是檔案？~~ **已答：daemon 記憶體**。daemon 閒置關閉時歷史一併消失是可接受的——需要長期保存的是伺服器端的稽核，不是客戶端的除錯輸出。原註記：| Memory is simpler and loses history on daemon idle-shutdown (CD-013); a file needs rotation |
| ~~Q-6~~ | ~~`ps` 表頭要不要翻譯？~~ **已答：不翻**。原因：| `ps.header` 語言鍵曾存在於三份語言檔但沒有任何程式路徑使用，加入 `MODE` 欄後內容也已過時，驗收時移除。翻譯表頭會弄壞以欄位位置解析輸出的腳本，中日文的雙寬字元也會讓固定寬度欄位對不齊。要加回來就得一併改成以顯示寬度計算 |

---

## 14. v0.2 amendment — attached and detached tunnels

This section is normative and supersedes anything above that contradicts it.

v0.1 specified `connect` as detaching: hand the tunnel to the daemon, report the
outcome, exit. That shape has a cost the original design did not weigh. A
tunnel opened for a debugging session, a demo or a CI step exists for the length
of one activity, and making the caller run a second command to end it turns the
common case into two steps and leaves forgotten tunnels behind. `docker compose
up` and `docker compose up -d` split the same problem the same way.

### 14.1 Modes

**CD-080** — `connect` runs **attached** by default and **detached** with `-d`
(`--detach`).

**CD-081** — Both modes MUST hand the tunnel to the daemon. The CLI never owns
a tunnel in either mode. This is not an implementation preference: it is what
makes CD-083 possible, and without it two terminals could each believe they
hold the same connection.

**CD-082** — An attached tunnel's lifetime is exactly the lifetime of the
connection that opened it. When that connection ends, the daemon closes the
tunnel. Ctrl-C, a closed terminal window and a killed process MUST be handled
identically, because they are the same event from the daemon's side — three
teardown paths would differ in whichever case nobody tested.

A detached tunnel outlives every client (`C-1`).

### 14.2 The mode belongs to the connection

**CD-083** — A saved connection carries a `detach` setting. A connection with
it set runs detached with no flag; `-d` on such a connection changes nothing.

**CD-084** — There is no way to attach to a connection configured to detach.
The setting states that this tunnel is meant to outlive a terminal, and a flag
that quietly made it mortal again would remove the reason for having the
setting. This is deliberately *not* the `--random` / `--no-random` pair of
`CD-009`: that pair resolves a question the server answers differently each
time, while this one is a standing decision about the connection.

**CD-085** — `config connection add` and `config connection modify` MUST accept
`--detach`. A documented setting with no way to set it is the defect `CD-042`
was written against.

### 14.3 Visibility

**CD-086** — `ps` MUST list tunnels in both modes. An attached tunnel is a
running instance in every sense: it holds a public hostname, it forwards
traffic, and a second `connect` for the same connection MUST be refused against
it exactly as against a detached one (`Q-1`).

**CD-087** — `ps` MUST distinguish attached from detached. The two differ in
something `STATUS` cannot express — whether the tunnel survives closing this
terminal — so it is a column of its own rather than a word inside the status
text.

**CD-088** — The `§6.2` block MUST say which mode it is reporting. "connected"
alone leaves the reader unable to tell whether closing the terminal closes the
tunnel, and the answer differs between the two.

### 14.4 Removed

**CD-089** — `--foreground` is removed. v0.1 accepted it and defaulted it true,
but v0.1 never implemented the detached path it was distinguishing itself from,
so no working configuration depended on it. Keeping it as a no-op alongside `-d`
would invite guessing at how the two relate.

### 14.5 Conflicts with v0.1

Where this section and v0.1 disagree, this section governs.

| v0.1 | v0.2 |
|---|---|
| `connect` detaches and exits | `connect` attaches; `-d` detaches |
| Invariant 4: killing the CLI must not close a tunnel | Holds for `-d`; an attached tunnel closes with its client (`CD-082`) |
| `--foreground` selects the foreground path | Removed (`CD-089`); foreground is the default |
| `CD-034` names `connect --foreground --json` | `--json` applies to `connect` in both modes |
| Whether a tunnel detaches is per-invocation | A property of the connection, with `-d` as an additive override (`CD-083`, `CD-084`) |

---

## 15. 請求檢視與重播（`inspect`、`replay`）

2026-11-10 加入。開發 webhook 時最常做的兩件事：看剛才打進來的請求長什麼樣子，以及修好程式後把同一筆
請求再送一次。這兩件事做在 CLI 端（daemon），不做在 server：請求與回應的內容只留在開發者本機，不集中到
server，也不進 server 的稽核；重播本來就該打本機服務，不必再繞一次通道。wire 協定不變。

### 15.1 開關

**CD-100** — 請求檢視預設**關閉**。連線設定 `inspect: true`（`config connection add|modify --inspect`，或寫在
目錄層 `.qalum/config`）開啟；`connect --inspect` 只對這一次開啟；執行中的通道用
`qalum inspect <name> --enable` 開始記錄（之前的請求自然看不到），`--disable` 停止（已記錄的保留）。
關閉時 **MUST NOT** 記錄任何東西，轉送路徑與未實作此功能時相同。`ps --json` 每列多一個 `inspect` 欄位
（加法），表格不加欄。

理由：這是開發輔助功能，大多數通道只需要轉送；預設開會讓只做內網穿透的使用者無端付出記憶體。開啟後從
通道建立就開始記，不採「執行 `inspect` 才開始記」的晚期繫結：webhook 打進來、程式回 500、這時才想看——
晚期繫結剛好看不到最需要看的那一筆。

### 15.2 記錄什麼、留多少

**CD-102** — 每一筆記錄：方法、路徑、query、呼叫端位址（`X-Forwarded-For` 最後一段，即 server 自己加上、實際看到的那一跳；前面各段是呼叫端可以自己寫的）、轉送目標、請求標頭
（多值，依原順序）、請求 body、狀態碼、本機服務回的標頭、轉送給呼叫端的標頭（只在 CD-003 改寫了什麼時另存）、
回應 body、開始時間、耗時、結局（`in_flight`、`ok`、`upstream_error`、`unavailable`、`cancelled`、`aborted`、
`upgraded`）。

- `Authorization`、`Cookie`、`Set-Cookie` 等標頭**完整記錄，不遮蔽**：遮蔽了就無法原樣重播帶認證的請求。
  這個取捨的代價由 CD-103（不落地）與 CD-108（網頁的存取控制）承擔。
- body 每個方向保留前 1 MB，超過的部分只計數，標記 `truncated`。
- 每條通道預設保留 100 筆、總量 32 MB，哪個先到就丟最舊的；最新的一筆無論多大都保留。連線設定
  `inspectMaxEntries`、`inspectMaxMB` 可改。

### 15.3 生命週期

**CD-103** — 紀錄只在 daemon 記憶體裡，**MUST NOT** 寫入磁碟。通道關閉後紀錄保留到 daemon 結束（含 CD-013
的閒置關閉）；同名通道重開時接續同一份紀錄，編號延續。`inspect <name> --clear` 清空，編號仍延續，所以看過
的編號不會變成另一筆請求。從未開啟記錄的通道關閉後不留下任何東西。需要留存時用 `inspect --json` 或網頁的
匯出（CD-109）。

**CD-104** — 由目錄層設定開啟的記錄不另外詢問（資料只在本機、只有使用者本人看得到），但 §6.2 的連線區塊
**MUST** 多一行說明它開著，且註明來自目錄層設定。clone 下來的 repo 可以替使用者打開記錄，這一行讓它不會在不知情
下開著。

### 15.4 `inspect`

**CD-101** — `qalum inspect <name>` 列出紀錄，最新的在上：`# / 時間 / 方法 / 路徑 / 狀態 / 耗時 / 大小`，
上方一行是通道、公開網址 → 本機位址、筆數與用量、是否記錄中。狀態依類別上色（輸出不是終端機或設了
`NO_COLOR` 時不上色）；沒有回應的請求在狀態欄寫出原因；重播的那一筆路徑前標 `↻<原編號>`。`--status 5xx,404`、
`--path`、`-n` 篩選。`--json` 是單一 JSON 文件（CD-033），內容是含 body 的完整紀錄，同時就是 CLI 的匯出格式。

- `inspect <name> <id>`：詳情。依 `Content-Encoding` 解壓 gzip／deflate 顯示並註明；JSON 縮排、表單拆欄、
  二進位只標類型與大小；body 超過 40 行只顯示前 40 行並說明怎麼看全部。`--body req|resp` 只輸出那個 body
  （解壓後；加 `--raw` 則原樣），`--curl` 印出把這筆送往本機服務的 curl 指令。
- `-f` 跟隨：新的請求完成時往下長一行；超過 2 秒還沒完成的（串流、長輪詢）先出一行「進行中」。`-f --json`
  是 NDJSON 事件。
- daemon 沒在執行時說明並以 0 結束（CD-015）。

### 15.5 WebSocket

**CD-105** — 升級成 WebSocket 的連線記錄握手、時長、雙向位元組數，以及**每一則訊息**：daemon 在轉送的同時
被動解析 RFC 6455 訊框（含分段、遮罩、控制訊框、permessage-deflate 與 context takeover），訊息逐則保留，
單則上限 1 MB，每條連線最多 1000 則、且不超過該通道總量的一半，超過時丟最舊的並計數。解析出錯時只停止記錄
並記下原因，**MUST NOT** 影響轉送。升級成其他協定的連線只計位元組數。

### 15.6 `replay`

**CD-106** — `qalum replay <name> <id>` 由 daemon 把記錄的請求再送一次：打**現在的**本機服務（自動 port
跟著 CD-098 搬動），沿用通道的 `--service-protocol`、`--service-sni`、`--service-tls-verify`，Host 與每一個
標頭值照原樣，不套用 CD-003（回應不經過通道）。結果記成新的一筆，帶 `replay_of`，CLI 並排顯示原本與重播的
狀態、耗時、回應第一行。

- `--method`、`--path`、`-H "Name: value"`（取代該標頭所有值）、`--remove-header`、`--body-file` 修改後再送。
- GET／HEAD／OPTIONS／TRACE 直接送；其他方法可互動時先確認（顯示目標位址與大小），`--yes` 略過；不可互動或
  `--json` 時沒有 `--yes` 以 exit 2 結束（CD-031），**MUST NOT** 送出。
- body 記錄時被截斷的請求 **MUST NOT** 原樣重播（送出殘缺的 body 等於靜默送錯資料），除非用 `--body-file`
  換掉 body；升級連線不可重播。
- 連不到本機服務以 exit 6 結束（CD-036 的「本機服務沒有在 listen」）。
- 重播即使通道已關閉記錄也會記下（使用者明確要求的動作）。

### 15.7 本機檢視網頁

**CD-107** — `qalum inspect --web` 在 daemon 裡開一個只綁 `127.0.0.1` 的網頁，一個 daemon 一個網頁，
網頁內切換通道。第一次執行時才開，開到 daemon 結束。預設 port 4653（手機九宮格的 HOLE；IANA 4647-4657 未分配），
`--port` 或使用者層設定 `inspectPort` 可改（個人設定，同 `language`，目錄層寫了也不採用）。port 被佔用時，
可互動就問要不要改用附近一個可用的 port；不可互動時不自行換，只說明並以 exit 1 結束，通道與記錄不受影響。
網頁以 SSE 即時更新，可清除、修改後重播（送出前顯示與原本的差異）、匯出；語言跟 CLI 的 `language` 相同。
`daemon` 不會因為 `inspect` 而被啟動（CD-015）。

**CD-108** — 網頁顯示的內容含完整認證資訊（CD-102），因此：

- 只綁 `127.0.0.1`；`Host` 不是 `127.0.0.1:<port>` 或 `localhost:<port>` 的請求一律 421，擋 DNS rebinding。
- 沒有 session 什麼都不給（含靜態檔）。session 只能由 `inspect --web` 經 owner-only 的 IPC（CD-012）向 daemon
  取得的一次性登入連結換取：連結 60 秒內有效、只能用一次，換成 `HttpOnly`、`SameSite=Strict` 的 cookie。
  cookie 名稱帶 port（`qalum_<port>`），因為 cookie 不分 port，兩個 daemon（不同 config home）會互相蓋掉。
- session 閒置 8 小時失效，使用中延長；daemon 結束時全部失效；`inspect --web --revoke` 立即撤銷全部。
- 會改變狀態的請求（清除、重播）必須是 POST、帶自訂標頭 `X-Qalum-Inspector: 1`，且 `Origin`（有送時）
  必須是網頁自己，擋 CSRF。
- 回應帶 `Cache-Control: no-store`、`X-Frame-Options: DENY`、`Content-Security-Policy: default-src 'self'`、
  `Referrer-Policy: no-referrer`。頁面內容來自公開網路的呼叫者，只以 `textContent` 插入，從不當 HTML。

**CD-112** — 網頁的請求清單 **MUST** 分頁（2026-11-12，0.6.0；與主控台的清單同一個原則，console `CN-042`、`CN-044`）：

- `GET /api/tunnels/{name}/exchanges` 接受 `limit`（1～200，省略為 50）、`cursor`、`q`，回 `{exchanges, next_cursor}`，
  由新到舊；最後一頁 `next_cursor` 是空字串。其他參數與不是這個網頁發出的游標回 `400`。
- 游標是請求編號（只增不減）：兩次讀取之間有新請求進來，下一頁仍從上一頁最後一筆之後開始。
- 篩選（路徑或 query 含這段文字、方法相同、狀態碼開頭相符，例如 `5xx`）由 daemon 在分頁之前做，涵蓋所有紀錄；
  在頁面裡篩選只會找到已經載入的那幾頁。
- 清單底部有「載入更多」；新請求進來（SSE）或清除之後重讀時，讀回目前已載入的頁數。

### 15.8 匯出與顯示

**CD-109** — 網頁的匯出提供 qalum JSON（與 `inspect --json` 相同）與 HAR 1.2（瀏覽器開發者工具、Postman、
Insomnia 可匯入；URL 用呼叫端的公開網址，重播用本機目標）。顯示時解壓與排版只影響顯示，匯出與重播一律用
通過通道的原始位元組。

### 15.9 與既有設計的關係

| 既有 | 這一節 |
|---|---|
| Q-5：`logs` 只放 daemon 記憶體 | 請求紀錄同樣只放 daemon 記憶體，理由相同 |
| CD-012：IPC 只限本人 | 檢視網頁的登入連結只能經由 IPC 取得 |
| CD-015：唯讀命令不啟動 daemon | `inspect`（含 `--web`）不啟動 daemon |
| CD-033：查詢命令的 `--json` 是單一文件 | `inspect --json` 同；`-f --json` 是 NDJSON |
| §3.4 一個 binary | 網頁資源以 `embed` 打包在 `qalum` 裡，約增加 1 MB |

---

## 16. CLI plugin（`qalum <名稱>`）

2026-11-28 加入。名詞照 [`GLOSSARY.md`](GLOSSARY.md)：plugin。Desktop 是第一個 plugin（`qalum desktop`）。
做法逐項對照 Docker CLI 的 plugin 機制（docker/cli 的 `cli-plugins/manager`、`cli-plugins/metadata`，說明的呈現
是 `cli/cobra.go`），依 qalum
的用途取捨；下面「不採用」的項目是刻意不做，不是還沒做。

**CD-129** — 內建命令找不到的名稱，CLI **MUST** 交給同名的有效 plugin 執行；沒有有效的 plugin 時就是原本的
未知命令（exit 2，`CD-036`）。

- **檔名與名稱**：plugin 是名為 `qalum-<名稱>` 的執行檔，Windows 必須是 `qalum-<名稱>.exe`（只認 `.exe`，
  大小寫照寫；其他副檔名不是 plugin）。名稱 **MUST** 符合 `^[a-z][a-z0-9]*$`。
- **搜尋目錄**，依序：
  1. 使用者層設定的 `cliPluginsExtraDirs`（字串陣列，Docker 同名設定），只收絕對路徑。它是個人設定：目錄層裡
     寫了也不採用（`CD-091`）——目錄層是陌生人的檔案（`CD-092`），它指定的目錄等於讓別人決定 `qalum` 執行
     哪個程式。相對路徑略過，並列在 `qalum --help` 的無效清單（見下）。
  2. `<設定目錄>/cli-plugins`（設定目錄 = `QALUM_CONFIG_HOME` 或 `~/.qalum`）：使用者自己放的 plugin。
  3. `<CLI 執行檔實際所在目錄>/cli-plugins`：`os.Executable` 再解析 symlink 之後的目錄。plugin 是程式，隨產品
     安裝在 CLI 旁邊（安裝腳本把 Desktop 裝到 `<CLI 安裝目錄>/cli-plugins/qalum-desktop(.exe)`），不跟著設定
     目錄走：換一個 `QALUM_CONFIG_HOME` 不該讓已安裝的 plugin 消失。解析 symlink 是因為套件管理員常把一個
     symlink 放進 `bin` 目錄，plugin 卻在 symlink 指向的安裝目錄旁邊。解析由 `internal/cli/realpath` 負責：Windows
     向系統取開啟中檔案的最終路徑（`GetFinalPathNameByHandle`），不用 `filepath.EvalSymlinks`——Go 1.23 起
     （`winsymlink=1`）它遇到路徑中經過 directory junction 的情況會失敗，例如 symlink 指向 `C:\projects\…`、
     `C:\projects` 是指向 `D:\projects` 的 junction。

  **MUST NOT** 找 `PATH`，也沒有固定的系統目錄：只有使用者自己放、或隨 CLI 安裝的程式會被當成 plugin，
  `PATH` 上碰巧叫 `qalum-x` 的程式不會。不存在的目錄略過；存在卻讀不了的目錄列在無效清單。同一個目錄出現
  兩次只找一次。
- **候選檔案**：一般檔案，或指向一般檔案的 symlink。目錄、壞掉的 symlink、指向目錄的 symlink 都不是。
- **遮蔽**：同名時，依上面的順序先找到的那一個生效，其餘的被遮蔽、不使用。生效的那一個無效時，**MUST NOT**
  改用被遮蔽的同名檔案：要執行哪個檔案只由順序決定。開發時用 `cliPluginsExtraDirs` 指向建置輸出目錄，就能
  蓋過已安裝的同名 plugin。
- **metadata**：CLI 以單一參數 `qalum-cli-plugin-metadata` 直接執行 plugin（不經 shell，沒有 stdin，環境照舊，
  Windows 不開主控台視窗），plugin **MUST** 在 stdout 印出一份 JSON 並以 0 結束：

  ```json
  {"SchemaVersion": "0.1.0", "Version": "0.8.0", "ShortDescription": "Open Qalum Desktop",
   "ShortDescriptions": {"en": "Open Qalum Desktop", "zh-TW": "開啟 Qalum Desktop", "ja": "Qalum Desktop を開く"},
   "Hidden": false}
  ```

  `SchemaVersion` 必填，現在是 `0.1.0`；`主.次.修`、主版號 0 或 1 的都接受（日後加欄位不必換掉舊 plugin），其他
  （空的、`2.0.0`、`v0.1.0`、`0.1`、帶預發行標記）拒絕。`Version`、`ShortDescription`、`ShortDescriptions`、`Hidden`
  選填；`ShortDescription` 是 `qalum --help` 的說明，寫英文；`Hidden` 為 true 時不列在說明裡，照樣能執行。
  其他欄位忽略。等 metadata 最多 10 秒（單一檔案的 .NET 執行檔第一次啟動要解壓），逾時就是取不到。

  `ShortDescriptions` 是同一句說明的各語言版本：物件，鍵是 CLI 的語言標籤 `en`、`zh-TW`、`ja`（大小寫照寫），
  值是字串。CLI 依 `CD-060` 解析出的語言，照訊息目錄的比對方式（go-i18n：`ja-JP` 用 `ja`，沒有目錄的語言用
  `en`）決定用哪個鍵；沒有那個鍵或值是空字串時用 `ShortDescription`。plugin 讀不到 CLI 的語言設定，所以由
  plugin 交出全部語言、CLI 挑，而不是要 plugin 自己判斷。`ShortDescriptions` 不是物件、或有任何值不是字串
  （含 `null`）時，CLI 忽略整個欄位、照樣用 `ShortDescription`，plugin **MUST NOT** 因此變成無效：說明的翻譯
  不影響 plugin 能不能用。Docker 沒有這個欄位（docker CLI 只有英文），這是 qalum 三語（`CD-060`～`CD-066`）
  加的。
- **無效**：名稱不合規則、與內建命令或其別名同名（含 cobra 的 `help`、`completion`）、metadata 取不到（無法
  執行、結束碼非 0、逾時）、不是 JSON、`SchemaVersion` 不接受。名稱不合規則或與內建命令同名時不執行它（連
  metadata 都不問）。執行無效的 plugin 等同未知命令。
- **內建命令優先**：先依全域旗標（`--lang`、`--interactive`、`--no-interactive`）之後的第一個參數判斷，它是內建
  命令或別名時一律走內建命令，plugin 不能取代或攔截內建命令。全域旗標以外的東西（`-h`、命令自己的旗標、
  `--` 之後的參數）不判斷 plugin，照原本的解析。`completion`、`__complete` 與 shell 補全不受影響：plugin 不加進
  命令樹（不變量 3），補全不列 plugin。
- **執行**：以 CLI 收到的原始參數 `os.Args[1:]` 執行（plugin 名稱在其中，全域旗標也原樣在前面），直接執行、
  不經 shell，繼承 stdin／stdout／stderr 與環境。`qalum <plugin> --help` 交給 plugin 自己回答。
- **exit code**：plugin 的結束碼原樣轉交；被訊號結束時回 128＋訊號（shell 的慣例，例如 SIGKILL 是 137）。
  plugin 執行期間 CLI 不因 Ctrl-C 先結束：終端機把 SIGINT／SIGQUIT／SIGHUP（Windows 的 Ctrl-C 與關閉主控台）
  送給整個前景程序群組，plugin 自己會收到，CLI 只等它結束；只寄給 CLI 的 SIGTERM 轉給 plugin。plugin 無法
  啟動時 exit 1 並說明。
- **不提供讓 plugin 回頭執行 CLI 的環境變數**（不採用 Docker 的 `DOCKER_CLI_PLUGIN_ORIGINAL_CLI_COMMAND`）：plugin
  只透過 daemon API 與主程式溝通，不執行 CLI、不讀寫主程式的檔案（Desktop 的 D1）。給它 CLI 的路徑等於邀請它
  執行 CLI。
- **說明**：依 docker/cli `cli/cobra.go`：
  - 有效、非 `Hidden` 的 plugin **不另分區**，依名稱的字母順序併入 `qalum --help` 的命令清單（三語的
    「Available Commands:」／「可用的指令:」／「使用できるコマンド:」），名稱後加 `*`。對齊同 Docker 的
    `decoratedName`：每個名稱後面多一個字元（內建命令是空白、plugin 是 `*`），說明從同一欄開始；plugin 的名稱
    比所有內建命令都長時整個清單一起變寬。說明文字見上面的 `ShortDescriptions`。
  - 清單後空一行，加一行說明 `*` 代表 plugin（en「`* marks a plugin: a separate program, not a built-in command`」、
    zh-TW「`標 * 的是 plugin：獨立的程式，不是內建指令`」、ja 對應句，訊息鍵 `help.tpl.pluginMark`）。這行
    Docker 沒有：docker CLI 只有英文、使用者熟悉這個慣例；qalum 三語，只有一個符號看不懂是什麼意思。
  - 無效的 plugin 另列一區，同 Docker 的「Invalid Plugins:」（三語標題：「Invalid Plugins:」／「無效的 plugin:」／
    「無効なプラグイン:」），列名稱、原因、檔案路徑，以及無法搜尋的目錄（`cliPluginsExtraDirs` 的相對路徑、讀不了
    的目錄、找不到 CLI 執行檔所在目錄）。原因的固定文字三語；夾帶的系統錯誤原文（例如 metadata 命令的錯誤、
    JSON 解析錯誤）照原文。這一區在 `*` 說明行之後、旗標之前，與命令清單同欄對齊。
  - 沒有要列的 plugin（沒有 plugin，或全部 `Hidden`）時，命令清單與以前逐字相同，`*` 說明行也不出現；沒有無效
    plugin 也沒有目錄問題時無效區不出現。只有根命令的說明列 plugin（子命令的說明不變）；列的時候會執行每個
    plugin 的 metadata 命令（並行）。
- **設定讀不到**：使用者層設定無法讀取時不知道 `cliPluginsExtraDirs`，搜尋順序也就不確定；CLI **MUST NOT** 猜
  （可能執行到另一個同名檔案），以設定錯誤結束（exit 2），`qalum --help` 則在無效清單說明。
- **不採用**（docker/cli 有、qalum 不做）：找 `PATH` 與系統目錄；metadata 的 `Vendor`、`URL`、`Features`、
  hooks；讓 plugin 回頭執行 CLI 的環境變數；把 plugin 加進命令樹與補全。
- **開發慣例**：每個 plugin 的建置把 `qalum-<名稱>(.exe)` 輸出到 repo 的 `bin/cli-plugins/`；`bin/qalum(.exe)`
  執行時就會找到它（第 3 個目錄），不必設定。要用別處的建置結果時設 `cliPluginsExtraDirs`。

實作：`internal/cli/plugin`（探索、metadata、執行）與 `internal/cli/commands/plugins.go`（分派、說明）。
