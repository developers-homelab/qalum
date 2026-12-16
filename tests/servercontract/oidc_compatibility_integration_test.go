//go:build integration

package servercontract

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestContractOIDCExactIssuerAndSubjectCompatibility(t *testing.T) {
	for _, source := range []string{"config", "ui"} {
		for _, suffix := range []string{"", "/"} {
			t.Run(source+"/trailing-slash="+fmt.Sprint(suffix != ""), func(t *testing.T) {
				idp := newContractFakeIDPWithIssuerSuffix(t, false, suffix)
				issuer := idp.srv.URL + suffix
				const providerID = "compat-idp"
				const subject = "Existing Case Sensitive 使用者"
				idp.setNextUser(subject, "compat@example.test", "Compatibility User", nil)
				dataDir := t.TempDir()
				extraYAML := ""
				if source == "config" {
					extraYAML = fmt.Sprintf("identity:\n  providers:\n    - id: %s\n      issuer: %q\n      clientID: compat-client\n      clientSecret: compat-secret\n", providerID, issuer)
				}
				srv := startContractServer(t, serverOptions{dataDir: dataDir, extraYAML: extraYAML})
				admin := srv.login(seedAdminUser, seedAdminPass)
				accountID := admin.principalID
				if source == "ui" {
					resp, body := admin.doJSON(http.MethodPost, "/v1/console/admin/oidc/providers", map[string]any{
						"id": providerID, "issuer": issuer, "client_id": "compat-client", "client_secret": "compat-secret",
					})
					if resp.StatusCode != http.StatusCreated {
						t.Fatalf("create provider: %d: %s", resp.StatusCode, body)
					}
					resp, body = admin.doJSON(http.MethodPut, "/v1/console/admin/oidc/providers/"+providerID, map[string]any{
						"issuer": issuer, "client_id": "compat-client",
					})
					if resp.StatusCode != http.StatusOK {
						t.Fatalf("update same issuer: %d: %s", resp.StatusCode, body)
					}
					otherIssuer := idp.srv.URL
					if suffix == "" {
						otherIssuer += "/"
					}
					resp, body = admin.doJSON(http.MethodPut, "/v1/console/admin/oidc/providers/"+providerID, map[string]any{
						"issuer": otherIssuer, "client_id": "compat-client",
					})
					if resp.StatusCode != http.StatusBadRequest {
						t.Fatalf("different issuer accepted as the same provider: %d: %s", resp.StatusCode, body)
					}
				}
				login := func() (*http.Client, *http.Response) {
					t.Helper()
					browser := srv.newHTTPClient(false)
					next := srv.controlBase + "/v1/console/auth/oidc/start?provider=" + providerID
					for hop := 0; hop < 3; hop++ {
						resp, err := browser.Get(next)
						if err != nil {
							t.Fatal(err)
						}
						_, _ = io.Copy(io.Discard, resp.Body)
						_ = resp.Body.Close()
						if hop == 2 {
							return browser, resp
						}
						if resp.StatusCode != http.StatusFound {
							t.Fatalf("OIDC redirect %d: status %d", hop, resp.StatusCode)
						}
						next = resp.Header.Get("Location")
					}
					panic("unreachable")
				}
				browser, callback := login()
				if callback.Header.Get("Location") != "/console/link" {
					t.Fatalf("new identity callback: %d, %q", callback.StatusCode, callback.Header.Get("Location"))
				}
				bind, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/oidc/bind",
					strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, seedAdminUser, seedAdminPass)))
				bind.Header.Set("Content-Type", "application/json")
				bound, err := browser.Do(bind)
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(bound.Body)
				_ = bound.Body.Close()
				if bound.StatusCode != http.StatusOK {
					t.Fatalf("bind identity: %d: %s", bound.StatusCode, body)
				}
				_, original := admin.doJSON(http.MethodGet, "/v1/console/me/identities", nil)
				var links struct {
					Identities []struct{ ID, Issuer, Subject string } `json:"identities"`
				}
				mustUnmarshal(t, original, &links)
				if len(links.Identities) != 1 || links.Identities[0].Issuer != issuer || links.Identities[0].Subject != subject {
					t.Fatalf("identity key changed: %s", original)
				}
				// Reopen the persisted database; existing links must authenticate the same account.
				srv.transport.CloseIdleConnections()
				_ = srv.cmd.Process.Kill()
				_, _ = srv.cmd.Process.Wait()
				srv = startContractServer(t, serverOptions{dataDir: dataDir, extraYAML: extraYAML, disableSeed: true})
				admin = srv.login(seedAdminUser, seedAdminPass)
				if admin.principalID != accountID {
					t.Fatal("persisted local account changed")
				}
				browser, callback = login()
				if callback.StatusCode != http.StatusFound || callback.Header.Get("Location") != "/console/" {
					t.Fatalf("persisted identity callback: %d, %q", callback.StatusCode, callback.Header.Get("Location"))
				}
				refresh, _ := http.NewRequest(http.MethodPost, srv.controlBase+"/v1/console/auth/refresh", nil)
				refreshed, err := browser.Do(refresh)
				if err != nil {
					t.Fatal(err)
				}
				body, _ = io.ReadAll(refreshed.Body)
				_ = refreshed.Body.Close()
				if refreshed.StatusCode != http.StatusOK || !strings.Contains(string(body), accountID) {
					t.Fatalf("persisted identity used another account: %d: %s", refreshed.StatusCode, body)
				}
				for _, invalid := range []string{" " + subject, subject + " ", "bad\nsubject", strings.Repeat("s", 256)} {
					idp.setNextUser(invalid, "compat@example.test", "Compatibility User", nil)
					_, rejected := login()
					if location := rejected.Header.Get("Location"); location == "/console/" || location == "/console/link" {
						t.Fatalf("invalid subject accepted: %q", invalid)
					}
				}
				badLink := url.PathEscape(providerID + ": " + subject + " ")
				idp.setNextUser(strings.ToLower(subject), "compat@example.test", "Compatibility User", nil)
				_, differentSubject := login()
				if differentSubject.Header.Get("Location") != "/console/link" {
					t.Fatal("case-distinct subject authenticated an existing identity")
				}
				resp, body := admin.doJSON(http.MethodDelete, "/v1/console/me/identities/"+badLink, nil)
				if resp.StatusCode != http.StatusBadRequest {
					t.Fatalf("padded unlink subject: %d: %s", resp.StatusCode, body)
				}
				_, persisted := admin.doJSON(http.MethodGet, "/v1/console/me/identities", nil)
				if string(persisted) != string(original) {
					t.Fatalf("existing identity was rewritten or removed: %s -> %s", original, persisted)
				}
				resp, body = admin.doJSON(http.MethodDelete, "/v1/console/me/identities/"+url.PathEscape(links.Identities[0].ID), nil)
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("exact subject unlink: %d: %s", resp.StatusCode, body)
				}
			})
		}
	}
}
