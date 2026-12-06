---
sidebar_position: 8
title: CLI 速查表（指令、補全、管理與檔案位置）
description: 給熟悉 Qalum 的使用者快速查詢：全指令索引、全域旗標、Tab 補全、三語介面、qalum admin 管理指令、離開狀態碼與本機檔案位置。
---

# CLI 速查表

這頁專為「已經會用 Qalum，只想在 10 秒內查到某個指令、參數、離開狀態碼或設定檔路徑」的讀者設計。

## 常用個人化設定：Tab 補全與顯示語言

### 開啟終端機 Tab 自動補全

```bash
qalum completion install               # 自動偵測目前的 shell（bash / zsh / fish / powershell）
qalum completion install zsh           # 或明確指定 shell
qalum completion install --uninstall   # 乾淨移除補全設定
```

重開終端機視窗後，輸入 `qalum` 再按 Tab 就會自動補全子命令與旗標（重複執行安全覆寫，不會重複貼上多段設定）。

### 切換終端機顯示語言（支援 `en`、`zh-TW`、`ja`）

```bash
qalum config lang zh-TW                # 永久改成正體中文
qalum config lang                      # 查看目前生效語言
qalum --lang ja ps                     # 僅這一次以日文顯示
```

優先順序：`--lang` → 環境變數 `QALUM_LANG` → 設定檔 → 系統語系 → `en`（`--json` 欄位鍵值一律維持英文不翻譯）。

---

## 全域旗標（所有指令與 plugin 通用）

| 旗標 | 作用 |
|---|---|
| `--lang <en\|zh-TW\|ja>` | 單次覆蓋顯示語言 |
| `--interactive` | 即使 stdin 非終端機也強制開啟互動（可用管線逐行餵入輸入） |
| `--no-interactive` | 停用所有互動詢問；缺參數或破壞性操作缺 `--force` 直接以 exit `2` 失敗 |

---

## 全指令速查

| 類別 | 指令 | 常用旗標 |
|---|---|---|
| **登入與金鑰** | `qalum login <server>`<br/>`qalum whoami`<br/>`qalum logout [<server>]` | `--name`、`--label`、`--no-browser`、`--qrcode`、`--new-key`、`--timeout`、`--json` |
| **伺服器設定** | `qalum config server add\|list\|use\|modify\|remove` | `--host`、`--global`、`--local`、`--force`、`--json`、`--no-header` |
| **連線設定** | `qalum config init [<name>]`<br/>`qalum config connection add\|list\|modify\|rename\|remove` | `--app`、`--service-host`、`--service-port <埠\|auto>`、`--service-dir`、`--service-port-range`、`--service-protocol`、`--service-sni`、`--service-tls-verify`、`--detach`、`--restart <no\|always\|unless-stopped>`、`--inspect`、`--inspect-max-entries`、`--inspect-max-mb`、`--global`、`--local`、`--force` |
| **通道操作** | `qalum connect [<name>]`<br/>`qalum ps`<br/>`qalum logs <name>`<br/>`qalum disconnect <name> \| --all` | `-d`/`--detach`、`--server`、`--no-check`、`--random`、`--no-random`、`--save`、`--no-save`、`-f`（logs）、`--json`、`--no-header` |
| **檢視與重播** | `qalum inspect [<name> [<id>]]`<br/>`qalum replay <name> <id>` | `--status`、`--path`、`-n`、`-f`、`--enable`、`--disable`、`--clear`、`--body req\|resp`、`--raw`、`--curl`、`--web`、`--port`、`--no-open`、`--revoke`、`--yes`、`--method`、`-H`、`--remove-header`、`--body-file` |
| **遠端控制** | `qalum remote on\|off\|allow\|disallow\|manage\|status` | `--server`、`--global`、`--local`、`--yes`、`--json` |
| **背景與診斷** | `qalum daemon status\|start\|stop\|restart`<br/>`qalum daemon autostart enable\|disable\|status`<br/>`qalum doctor` | `--dry-run`、`--json` |
| **工具與 Plugin** | `qalum version`<br/>`qalum completion install`<br/>`qalum compose ...` / `qalum desktop` | 見 [Compose 指令](../compose/commands) 與 [桌面版](../desktop/getting-started) |

---

## 系統管理員指令（`qalum admin`）

管理員可以直接用本機已核准的裝置金鑰在終端機管理伺服器（不需另外發管理金鑰；支援 `--server`、`--json`，破壞性指令於腳本中須加 `--force`）：

```bash
# 使用者管理與註冊審核
qalum admin user list [--status active|pending|suspended]
qalum admin user show <id>
qalum admin user modify <id> --display-name "新名字"
qalum admin user set-password <id>         # 終端機隱藏輸入兩次，或由 stdin 餵入一行加 --force
qalum admin user suspend <id>              # 停權並立即關閉該帳號所有通道
qalum admin user resume <id>
qalum admin user delete <id>
qalum admin user pending | approve <id> | reject <id>

# 角色與權限管理
qalum admin role list
qalum admin role create <name> [--description "..."]
qalum admin role update <role> [--name "..."] [--description "..."]
qalum admin role delete <role>
qalum admin role grant <user-id> <role>
qalum admin role revoke <user-id> <role>

# 金鑰查詢與緊急撤銷（--reason 上限 200 字元，寫入稽核）
qalum admin devicekey list <user-id>
qalum admin devicekey revoke <user-id> <key-id> [--reason "筆電遺失"]
qalum admin apikey list <user-id>
qalum admin apikey revoke <user-id> <key-id> [--reason "金鑰輪換"]

# Session 與稽核軌跡
qalum admin session list --active
qalum admin session list --user <user-id> --since 2026-09-01T00:00:00Z
qalum admin audit export [--since ...] [--until ...] [--type ...] [--principal ...] > audit.jsonl
qalum admin audit verify                   # 重算整條雜湊鏈（含封存檔）
qalum admin audit archive [--before ...] [--dry-run]

# Remote 治理
qalum admin remote default [allow|deny]
qalum admin user remote <user-id> <follow|allow|deny>
qalum admin remote devices [--seen-before ...]
qalum admin remote revoke <device-id>
```

---

## 離開狀態碼（Exit Codes）

| 狀態碼 | 代表意義 |
|---|---|
| `0` | 成功 |
| `1` | 一般執行期錯誤 |
| `2` | 指令參數錯誤、設定檔損毀／衝突、非互動模式下缺少必填或 `--force`、自動 Port 有多個候選無法詢問 |
| `3` | 身分驗證失敗（金鑰被拒、撤銷、未登入或確認碼失敗） |
| `4` | 連不上伺服器（可重試） |
| `5` | 通道建立失敗（例如公開名稱被拒絕） |
| `6` | 本機服務沒有在監聽（或重播時本機服務無回應） |
| `130` | 被 `Ctrl-C` 中斷 |

---

## 本機設定資料夾與環境變數

三個作業系統的個人設定都在 **`~/.qalum/`**（Windows 為 `C:\Users\<你>\.qalum`；刪掉這個資料夾就等於清空這台電腦上的所有 Qalum 狀態）：

- `~/.qalum/config`：伺服器、個人連線、顯示語言與偏好設定
- `~/.qalum/keys/`：裝置金鑰私鑰與 Remote 配對檔（POSIX 權限 `0600`）
- `~/.qalum/remote.json`：Remote 允許與排除規則
- `~/.qalum/daemon-state.json`：daemon 跨重啟狀態（重啟政策與 Remote 開關）
- `~/.qalum/stacks.json`：已登記的連線組清單
- `~/.qalum/cli-plugins/`：個人自行放置的 CLI plugin

| 環境變數 | 用途 |
|---|---|
| `QALUM_CONFIG_HOME` | 改用另一個隔離的設定目錄（同時獨立出另一個 daemon） |
| `QALUM_HOST` / `QALUM_TOKEN` | CI／自動化專用的伺服器位址與 API key（必須成對設定） |
| `QALUM_LANG` | 覆寫顯示語言 |
| `QALUM_NO_INTERACTIVE` | 設為 `1` 或 `true` 時完全停用互動提示 |
| `QALUM_DAEMON_IDLE` | 調整無通道時的 daemon 自動休眠時間（如 `5m`） |
| `NO_COLOR` | 停用終端機彩色輸出 |
