---
sidebar_position: 4
title: 帳號、權限與企業 SSO（OIDC）
description: 管理本機帳號、串接公司 OIDC 單一登入（Keycloak、Google 等）、設定新成員審核政策，以及日常權限管理與緊急撤銷演練。
---

# 帳號、權限與企業 SSO（OIDC）

**這頁會幫你完成**：設定公司同仁怎麼登入 Qalum Web 主控台、控制新進成員能不能自動開通帳號，以及當發生筆電遺失或同仁離職時，管理員如何第一時間保護環境。

## 兩種登入方式：本機帳號 vs 公司 SSO（OIDC）

剛架好伺服器時，內建的「本機帳號密碼（`identity.localAccounts: true`）」預設是開啟的，管理員可以直接在 Web 主控台幫同事開帳號。

當團隊超過 5–10 人，建議串接公司的 **OIDC 身分供應商**（如 Keycloak、Microsoft Entra ID、Okta、Google Workspace），這樣同仁離職時從公司帳號系統停權，就會同步擋下 Qalum 登入。

## 串接 OIDC 的兩種方式（網頁即時加 vs 設定檔）

不論選哪種方式，先在公司的 IdP 後台新增一個應用程式，並把 Redirect URL 填為：

```text
https://<你的 control.host>/v1/console/auth/oidc/callback
```

### 方式一：直接在 Web 主控台新增（最方便，免重啟！）

以管理員登入 `/console/`，打開 **「設定 → 系統設定 → OIDC 提供者」**（需 `settings:write` 權限）按下新增，填入 Issuer 網址、Client ID 與 Client Secret（系統會自動透過 `.well-known/openid-configuration` 抓端點並以 AES-256-GCM 加密存放 Secret），存檔後**不用重啟伺服器立刻生效**。若 IdP 用公司私有 CA 簽發，也能直接在表單貼上 PEM 憑證。

### 方式二：寫進 `config.yaml`（適合 IaC 與最高機密等級）

若公司規範要求 Client Secret 絕不進資料庫，可直接寫在設定檔並透過環境變數注入 Secret（同 ID 時設定檔優先，主控台上會顯示為唯讀）：

```yaml title="config.yaml（identity 區段範例）"
identity:
  localAccounts: true              # 確定 SSO 運作無誤且有管理員後，才考慮改成 false
  registration: approval           # 全域預設：新成員須等管理員核准
  providers:
    - id: corp-sso
      issuer: https://sso.example.com/realms/corp
      clientID: qalum
      # 建議用環境變數 QALUM__IDENTITY__PROVIDERS__0__CLIENT_SECRET 注入
      registration: auto           # 信任公司內部 IdP：自動建立帳號
      scopes: ["openid", "profile", "email", "groups"]
      groupsClaim: "realm_access.roles"   # 支援點號讀取巢狀 claim
      allowedGroups: ["engineering", "sre"]
      adminGroups: ["qalum-admins"]
      labels:
        display: "公司 SSO 登入"
    - id: google
      issuer: https://accounts.google.com
      clientID: "xxxx.apps.googleusercontent.com"
      # 沒寫 registration 時，沿用上面的全域預設 approval
      labels:
        display: "Google 帳號"
```

## 控制誰能進來、誰是管理員

### 1. 新帳號審核策略（`registration`）
可以設全域預設，也可以針對每個 OIDC 供應商分開設定：
- **`auto`**：通過公司 IdP 認證且符合群組條件就直接建立帳號進來（適合公司內部 IdP）。
- **`approval`（預設）**：先建立一筆待審申請，等管理員在主控台「使用者與權限 → 待核准」點核准才能用（適合外部帳號或合作夥伴）。
- **`disabled`**：不開放自助建新帳號（但已經有本機帳號的同仁，仍可在登入頁輸入舊密碼把自己的公司 SSO 綁定上去）。

### 2. 群組同步與自動收回管理權
- `allowedGroups` / `allowedClaims` 每次登入都會重新檢查——把某人移出允許群組，他下次就進不來。
- `adminGroups` / `adminClaim` 符合時自動賦予 `admin` 角色，離開群組後下次登入**自動收回**（管理員在主控台手動指派的則不受影響）。

:::info 防鎖死保護
如果你關掉了本機密碼登入（`localAccounts: false`），主控台會自動擋下「停用或刪除最後一個 OIDC 供應商」，也禁止拔除「最後一位能指派角色的管理員」，避免把自己鎖在門外。
:::

## 內建角色與權限分工

系統出廠內建兩個角色，也支援在主控台「使用者與權限 → 角色總覽」建立自訂角色（例如只能看稽核的 `auditor`）：

- **`user`（一般開發者）**：只能管理**自己**的裝置金鑰、API key、外部身分與開啟中的通道。
- **`admin`（系統管理員）**：可管理所有使用者、核准新註冊、撤銷任何人的金鑰、強制關閉通道、調整系統設定，以及匯出／封存／驗證稽核軌跡。

所有權限都在**每一次請求時即時從資料庫驗證**（Access Token 短命 5 分鐘且不快取權限），所以你一按下停權或移除角色，對方的下一個操作立刻失效！

---

## 實戰演練：萬一同事筆電掉了或突然離職怎麼處理？

你可以在網頁主控台點選操作，或直接在自己的終端機用 `qalum admin` 秒速處理：

### 情境 A：同事筆電弄丟了（只撤銷那一台裝置，不影響他其他電腦）
```bash
# 1. 查出他的使用者 ID 與這台筆電的金鑰 ID
qalum admin user list
qalum admin devicekey list <user-id>

# 2. 撤銷該把金鑰並留下稽核理由（該筆電開著的通道會立刻斷開）
qalum admin devicekey revoke <user-id> <key-id> --reason "筆電遺失，緊急撤銷"
```

### 情境 B：同仁離職或帳號異常（立刻凍結所有存取）
```bash
# 停權：立即切斷他名下所有活著的通道，但保留金鑰記錄供日後查核或復權
qalum admin user suspend <user-id>

# 或確認永久移除帳號（通道一併關閉，歷史稽核紀錄與金鑰撤銷記錄完整保留）
qalum admin user delete <user-id>
```

> 小提醒：管理員在主控台檢視他人的連線來源 IP 或歷史明細時，系統也會把「誰在什麼時候查了誰」寫入稽核軌跡，保障組織內部透明合規。
