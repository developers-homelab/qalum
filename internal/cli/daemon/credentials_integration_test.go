//go:build integration

package daemon

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

func TestDesktopCredentialListUsesOnlySavedDeviceMetadata(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	t.Setenv("QALUM_TOKEN", "never-include-this-token")
	state := config.DefaultState()
	state.Servers = map[string]config.ServerEntry{"work": {Host: "https://work.example.test"}, "empty": {Host: "https://empty.example.test"}}
	if err := config.Save(state); err != nil {
		t.Fatal(err)
	}
	key, _ := devicekey.NewKey("work")
	key.KeyID = "dk-1"
	if err := devicekey.NewStore(credential.KeyDir()).Save(key); err != nil {
		t.Fatal(err)
	}
	_, sock := startDaemon(t, Config{})
	response, body := rawRequest(t, sock, newRawRequest(t, http.MethodGet, "/v1.0/credentials", nil))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list: %d", response.StatusCode)
	}
	var rows []CredentialInfo
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Server != "empty" || rows[0].State != "none" || rows[1].KeyID != key.KeyID || rows[1].State != "approved" {
		t.Fatalf("unexpected list: %+v", rows)
	}
	for _, value := range []string{key.PrivateKey, key.PublicKey, "never-include-this-token", "private_key"} {
		if bytes.Contains(body, []byte(value)) {
			t.Fatal("credential list exposed secret material")
		}
	}
}

func TestDesktopLogoutRevokesBeforeRemovingAndIsIdempotent(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	store := devicekey.NewStore(credential.KeyDir())
	key, _ := devicekey.NewKey("work")
	key.KeyID = "dk-1"
	pub, _, _ := key.Pair()
	nonce := bytes.Repeat([]byte{7}, 32)
	revoked := false
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/devicekey/challenge", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"challenge": base64.RawURLEncoding.EncodeToString(nonce), "expires_in_seconds": 60})
	})
	mux.HandleFunc("DELETE /v1/console/me/devicekeys/dk-1", func(w http.ResponseWriter, r *http.Request) {
		if _, err := store.Load("work"); err != nil {
			t.Error("local key removed before revocation")
		}
		signature, _ := wire.DecodeKey(r.Header.Get(wire.HeaderSignature))
		message := wire.RequestMessage(wire.Audience(r.Host), key.KeyID, nonce, r.Method, r.URL.RequestURI(), nil)
		if !ed25519.Verify(pub, message, signature) {
			t.Error("logout request lacks correct device signature")
			w.WriteHeader(401)
			return
		}
		revoked = true
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	state := config.DefaultState()
	state.Servers = map[string]config.ServerEntry{"work": {Host: server.URL}}
	if err := config.Save(state); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(key); err != nil {
		t.Fatal(err)
	}
	_, sock := startDaemon(t, Config{})
	for index := range 2 {
		response, body := rawRequest(t, sock, newRawRequest(t, http.MethodDelete, "/v1.0/credentials/work", nil))
		if response.StatusCode != http.StatusOK {
			t.Fatalf("logout: %d %s", response.StatusCode, body)
		}
		var result CredentialLogoutResult
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}
		if index == 0 && (!revoked || !result.Revoked || !result.ServerClear || !result.Removed || result.Warning != "") {
			t.Fatalf("unexpected result: %+v", result)
		}
		if index == 1 && result.Removed {
			t.Fatal("second logout claimed another removal")
		}
	}
	if _, err := store.Load("work"); !errors.Is(err, devicekey.ErrNoKey) {
		t.Fatalf("local key remains: %v", err)
	}
}

func TestDesktopLogoutOfflineWarnsAndBusyOperationKeepsTheKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer server.Close()
	state := config.DefaultState()
	state.Servers = map[string]config.ServerEntry{"work": {Host: server.URL}}
	if err := config.Save(state); err != nil {
		t.Fatal(err)
	}
	key, _ := devicekey.NewKey("work")
	key.KeyID = "dk-1"
	store := devicekey.NewStore(credential.KeyDir())
	if err := store.Save(key); err != nil {
		t.Fatal(err)
	}
	d, sock := startDaemon(t, Config{})
	d.credentialMu.RLock()
	response, body := rawRequest(t, sock, newRawRequest(t, http.MethodDelete, "/v1.0/credentials/work", nil))
	d.credentialMu.RUnlock()
	if response.StatusCode != http.StatusConflict || !bytes.Contains(body, []byte(ErrorCredentialBusy)) {
		t.Fatalf("busy logout=%d %s", response.StatusCode, body)
	}
	if _, err := store.Load("work"); err != nil {
		t.Fatal("busy logout removed the key")
	}
	response, body = rawRequest(t, sock, newRawRequest(t, http.MethodDelete, "/v1.0/credentials/work", nil))
	var result CredentialLogoutResult
	_ = json.Unmarshal(body, &result)
	if response.StatusCode != http.StatusOK || !result.Removed || result.ServerClear || result.Warning == "" {
		t.Fatalf("offline result=%d %+v", response.StatusCode, result)
	}
	if _, err := os.Stat(filepath.Join(home, "keys", "work.json")); !os.IsNotExist(err) {
		t.Fatal("offline logout kept local key")
	}
	response, _ = rawRequest(t, sock, newRawRequest(t, http.MethodDelete, "/v1.0/credentials/unknown", nil))
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown server logout=%d", response.StatusCode)
	}
}
