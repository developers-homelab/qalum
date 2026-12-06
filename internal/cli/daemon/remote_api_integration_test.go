//go:build integration

package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/remote"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// desktopPairConsole checks the actual AUTH-100 signature and request paths;
// it is a local fake, never a configured external server or user's account.
type desktopPairConsole struct {
	srv             *httptest.Server
	mu              sync.Mutex
	public          ed25519.PublicKey
	serverPublic    ed25519.PublicKey
	remotePublic    string
	state           string
	started, signed int
	badStart        bool
	refuse          int
}

func desktopPairHome(t *testing.T, state string) (*desktopPairConsole, *devicekey.Key) {
	t.Helper()
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	serverPublic, _, _ := ed25519.GenerateKey(rand.Reader)
	f := &desktopPairConsole{state: state, serverPublic: serverPublic}
	challenge := make([]byte, protocol.ChallengeBytes)
	_, _ = rand.Read(challenge)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/auth/devicekey/challenge", func(w http.ResponseWriter, r *http.Request) {
		fakeJSON(w, http.StatusOK, map[string]any{"challenge": protocol.EncodeKey(challenge), "expires_in_seconds": 60})
	})
	verify := func(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
		body, _ := io.ReadAll(r.Body)
		signature, _ := protocol.DecodeKey(r.Header.Get(protocol.HeaderSignature))
		if r.Header.Get(protocol.HeaderDeviceKeyID) != "key_original" || r.Header.Get(protocol.HeaderChallenge) != protocol.EncodeKey(challenge) || !ed25519.Verify(f.public, protocol.RequestMessage(protocol.Audience(f.srv.URL), "key_original", challenge, r.Method, r.URL.RequestURI(), body), signature) {
			t.Errorf("pairing request did not carry the saved device identity signature: %s %s", r.Method, r.URL.Path)
			fakeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return nil, false
		}
		f.mu.Lock()
		f.signed++
		f.mu.Unlock()
		return body, true
	}
	mux.HandleFunc("POST /v1/console/me/remote/pairings", func(w http.ResponseWriter, r *http.Request) {
		body, ok := verify(w, r)
		if !ok {
			return
		}
		var payload map[string]string
		_ = json.Unmarshal(body, &payload)
		f.mu.Lock()
		f.started++
		f.remotePublic = payload["remote_public_key"]
		bad, refuse := f.badStart, f.refuse
		f.mu.Unlock()
		if refuse != 0 {
			fakeJSON(w, refuse, map[string]string{"error": "refused"})
			return
		}
		public := protocol.EncodeKey(f.serverPublic)
		if bad {
			public = "invalid-public-key"
		}
		fakeJSON(w, http.StatusCreated, map[string]any{"device_id": "rd_desktop", "pairing_version": 1, "code": "ABCD-EFGH", "confirm_url": f.srv.URL + "/console/remote/pair/rd_desktop", "expires_at": time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339), "server_public_key": public})
	})
	mux.HandleFunc("GET /v1/console/me/remote/pairings/rd_desktop", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := verify(w, r); !ok {
			return
		}
		f.mu.Lock()
		state := f.state
		f.mu.Unlock()
		fakeJSON(w, http.StatusOK, map[string]any{"pairing": map[string]any{"status": state, "pairing_version": 2}})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	cfg := config.DefaultState()
	if err := cfg.AddServer(config.ServerEntry{Name: "work", Host: f.srv.URL}); err != nil {
		t.Fatal(err)
	}
	cfg.CurrentServer = "work"
	cfg.Connections["web"] = config.ConnectionEntry{Name: "web", ServicePort: 3000, ServiceProtocol: "http"}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	key := approvedKey(t, devicekey.NewStore(credential.KeyDir()), "work", "key_original")
	f.public, _, _ = key.Pair()
	return f, key
}

func TestDesktopRemotePairingSignsWithSavedKeyAndKeepsSecretsInDaemon(t *testing.T) {
	f, key := desktopPairHome(t, "active")
	d, sock := startDaemon(t, Config{RemotePairPoll: time.Millisecond})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/remote/work/pairings", strings.NewReader(`{}`)))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pair = %d %s", resp.StatusCode, body)
	}
	var events []RemotePairingEvent
	decoder := json.NewDecoder(bytes.NewReader(body))
	for {
		var e RemotePairingEvent
		err := decoder.Decode(&e)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	if len(events) != 2 || events[0].Type != "approve" || events[0].Code != "ABCD-EFGH" || events[1].Type != "done" {
		t.Fatalf("events = %+v", events)
	}
	p, err := remote.LoadPairing(credential.KeyDir(), f.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	priv, serverPub, err := p.Keys()
	if err != nil || p.DeviceID != "rd_desktop" || p.DeviceKeyID != key.KeyID || p.PairingVersion != 2 || !serverPub.Equal(f.serverPublic) {
		t.Fatalf("saved pairing identity does not match signed flow: %v", err)
	}
	f.mu.Lock()
	remotePublic, started, signed := f.remotePublic, f.started, f.signed
	f.mu.Unlock()
	pub, _ := protocol.DecodeKey(remotePublic)
	if !bytes.Equal(priv.Public().(ed25519.PublicKey), pub) || started != 1 || signed != 2 {
		t.Fatal("the persisted Remote key is not the one offered in the signed pairing")
	}
	for _, forbidden := range []string{`"private_key"`, key.PrivateKey, p.PrivateKey, `server_public_key`} {
		if strings.Contains(string(body), forbidden) {
			t.Fatalf("pairing stream leaked secret field/material %q", forbidden)
		}
	}
	if status := d.remote.status("work"); !status.Paired || status.Enabled {
		t.Fatalf("pairing should not implicitly enable Remote: %+v", status)
	}
	_, again := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/remote/work/pairings", nil))
	if strings.Contains(string(again), `approve`) || !strings.Contains(string(again), `"type":"done"`) {
		t.Fatalf("already paired = %s", again)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.started != 1 {
		t.Fatal("a current valid pairing was replaced")
	}
}

func openDesktopPairStream(t *testing.T, sock string) (*http.Response, *json.Decoder, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(testCtx(t))
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dialIPC(ctx, sock) }}
	t.Cleanup(transport.CloseIdleConnections)
	hc := &http.Client{Transport: transport}
	resp, err := hc.Do(newRawRequest(t, http.MethodPost, "/v1.0/remote/work/pairings", nil).WithContext(ctx))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = resp.Body.Close() })
	return resp, json.NewDecoder(bufio.NewReader(resp.Body)), cancel
}

func TestDesktopRemotePendingPairingCancelsAndExcludesConcurrentFlows(t *testing.T) {
	f, _ := desktopPairHome(t, "pending")
	cfg, _ := config.Load()
	cfg.Servers["alias"] = config.ServerEntry{Name: "alias", Host: f.srv.URL}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	approvedKey(t, devicekey.NewStore(credential.KeyDir()), "alias", "alias_key")
	d, sock := startDaemon(t, Config{RemotePairPoll: 5 * time.Millisecond})
	resp, decoder, cancel := openDesktopPairStream(t, sock)
	var approve RemotePairingEvent
	if err := decoder.Decode(&approve); err != nil || approve.Type != "approve" {
		t.Fatalf("approval = %+v, %v", approve, err)
	}
	conflict, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/remote/work/pairings", nil))
	if e := rawRefusal(t, conflict, body, http.StatusConflict); e.Code != ErrorPairingInProgress {
		t.Fatalf("concurrent pair = %+v", e)
	}
	conflict, body = rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/remote/alias/pairings", nil))
	if e := rawRefusal(t, conflict, body, http.StatusConflict); e.Code != ErrorPairingInProgress {
		t.Fatalf("same audience through alias = %+v", e)
	}
	logout, body := rawRequest(t, sock, newRawRequest(t, http.MethodDelete, "/v1.0/credentials/work", nil))
	if e := rawRefusal(t, logout, body, http.StatusConflict); e.Code != ErrorCredentialBusy {
		t.Fatalf("concurrent logout = %+v", e)
	}
	cancel()
	_ = resp.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		d.remote.mu.Lock()
		count := len(d.remote.pairings)
		d.remote.mu.Unlock()
		if count == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("disconnect did not cancel pairing")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := remote.LoadPairing(credential.KeyDir(), f.srv.URL); !errors.Is(err, remote.ErrNotPaired) {
		t.Fatalf("cancelled pending pairing was saved: %v", err)
	}
}

func TestDesktopRemoteStalePairingCannotBeEnabledAfterNewLogin(t *testing.T) {
	f, _ := desktopPairHome(t, "active")
	d, sock := startDaemon(t, Config{RemotePairPoll: time.Millisecond})
	_, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/remote/work/pairings", nil))
	if !strings.Contains(string(body), `"type":"done"`) {
		t.Fatalf("initial pairing = %s", body)
	}
	approvedKey(t, devicekey.NewStore(credential.KeyDir()), "work", "replacement_key")
	if d.remote.status("work").Paired {
		t.Fatal("a pairing bound to a replaced device key was reported as current")
	}
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPut, "/v1.0/remote/work", strings.NewReader(`{"enabled":true}`)))
	if e := rawRefusal(t, resp, body, http.StatusUnprocessableEntity); e.Code != ErrorNotPaired {
		t.Fatalf("stale pairing enable = %+v", e)
	}
	if _, err := remote.LoadPairing(credential.KeyDir(), f.srv.URL); err != nil {
		t.Fatal("stale pairing was unexpectedly destroyed", err)
	}
}

func TestDesktopRemotePairingCannotCommitAfterDeviceIdentityChanges(t *testing.T) {
	f, _ := desktopPairHome(t, "pending")
	_, sock := startDaemon(t, Config{RemotePairPoll: 5 * time.Millisecond})
	_, decoder, _ := openDesktopPairStream(t, sock)
	var event RemotePairingEvent
	if err := decoder.Decode(&event); err != nil || event.Type != "approve" {
		t.Fatalf("approval = %+v, %v", event, err)
	}
	approvedKey(t, devicekey.NewStore(credential.KeyDir()), "work", "replacement_key")
	f.mu.Lock()
	f.state = "active"
	f.mu.Unlock()
	if err := decoder.Decode(&event); err != nil || event.Type != "error" || event.ErrorCode != "key_changed" {
		t.Fatalf("changed key = %+v, %v", event, err)
	}
	if _, err := remote.LoadPairing(credential.KeyDir(), f.srv.URL); !errors.Is(err, remote.ErrNotPaired) {
		t.Fatalf("superseded identity pairing was saved: %v", err)
	}
}

func TestDesktopRemotePairingRefusalsAndInvalidServerKeysStoreNothing(t *testing.T) {
	for _, tc := range []struct {
		name, state, code string
		bad               bool
		refuse            int
	}{
		{"expired", "expired", "expired", false, 0},
		{"revoked", "revoked", "revoked", false, 0},
		{"bad key", "active", "bad_answer", true, 0},
		{"unknown state", "unexpected", "bad_answer", false, 0},
		{"not allowed", "active", "permission_denied", false, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := desktopPairHome(t, tc.state)
			f.badStart, f.refuse = tc.bad, tc.refuse
			_, sock := startDaemon(t, Config{RemotePairPoll: time.Millisecond})
			_, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/remote/work/pairings", nil))
			if !strings.Contains(string(body), `"error_code":"`+tc.code+`"`) {
				t.Fatalf("failure = %s", body)
			}
			if _, err := remote.LoadPairing(credential.KeyDir(), f.srv.URL); !errors.Is(err, remote.ErrNotPaired) {
				t.Fatalf("refused pairing was saved: %v", err)
			}
		})
	}
}

func TestDesktopRemotePairingPrerequisitesAreRegularAPIErrors(t *testing.T) {
	_, key := desktopPairHome(t, "pending")
	_, sock := startDaemon(t, Config{})
	for _, tc := range []struct {
		name, server, body string
		prepare            func()
		status             int
		code               string
	}{
		{"unknown server", "missing", `{}`, func() {}, 404, ErrorServerNotFound},
		{"malformed", "work", `{"invalid":`, func() {}, 400, ErrorBadRequest},
		{"pending key", "work", `{}`, func() { key.KeyID = ""; _ = devicekey.NewStore(credential.KeyDir()).Save(key) }, 422, ErrorNotLoggedIn},
		{"invalid key", "work", `{}`, func() {
			key.KeyID = "key_original"
			key.PrivateKey = "unusable"
			_ = devicekey.NewStore(credential.KeyDir()).Save(key)
		}, 422, ErrorInvalidCredential},
		{"no key", "work", `{}`, func() { _, _ = devicekey.NewStore(credential.KeyDir()).Delete("work") }, 422, ErrorNoCredential},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.prepare()
			resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/remote/"+tc.server+"/pairings", strings.NewReader(tc.body)))
			if e := rawRefusal(t, resp, body, tc.status); e.Code != tc.code {
				t.Fatalf("refusal = %+v", e)
			}
		})
	}
}

func TestDesktopRemotePermissionsAreGlobalOnlyAndPersistPerServer(t *testing.T) {
	_, _ = desktopPairHome(t, "pending")
	cfg, _ := config.Load()
	cfg.Servers["other"] = config.ServerEntry{Name: "other", Host: "https://other.example.com"}
	cfg.Connections["automatic"] = config.ConnectionEntry{Name: "automatic", ServiceAuto: true}
	cfg.Connections["metadata"] = config.ConnectionEntry{Name: "metadata", ServiceHost: "169.254.169.254", ServicePort: 80}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	root := localConfig(t, config.ConnectionEntry{Name: "project-only", ServicePort: 8080})
	allowLocal(t, "project-only", root)
	_, sock := startDaemon(t, Config{})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodGet, "/v1.0/remote/work/connections", nil))
	var rows []RemoteConnectionPermission
	if err := json.Unmarshal(body, &rows); err != nil || resp.StatusCode != 200 || len(rows) != 3 {
		t.Fatalf("global rows = %s, %v", body, err)
	}
	if rows[0].Name != "automatic" || rows[0].Available || rows[1].Name != "metadata" || rows[1].Available || rows[2].Name != "web" || !rows[2].Available {
		t.Fatalf("target eligibility = %+v", rows)
	}
	for _, allowed := range []bool{false, true} {
		payload := `{"allowed":false}`
		if allowed {
			payload = `{"allowed":true}`
		}
		resp, body = rawRequest(t, sock, newRawRequest(t, http.MethodPut, "/v1.0/remote/work/connections/web", strings.NewReader(payload)))
		var row RemoteConnectionPermission
		if err := json.Unmarshal(body, &row); err != nil || resp.StatusCode != 200 || row.Allowed != allowed {
			t.Fatalf("set policy = %s, %v", body, err)
		}
		f, err := remote.Load()
		if err != nil || f.IsExcluded("web", "work") == allowed || f.IsExcluded("web", "other") || len(f.Approvals) != 1 {
			t.Fatalf("global update changed unrelated approvals/exclusions: %v", err)
		}
	}
	for _, name := range []string{"automatic", "metadata"} {
		resp, body = rawRequest(t, sock, newRawRequest(t, http.MethodPut, "/v1.0/remote/work/connections/"+name, strings.NewReader(`{"allowed":true}`)))
		if e := rawRefusal(t, resp, body, 422); e.Code != ErrorRemoteTarget {
			t.Fatalf("unsafe target = %+v", e)
		}
	}
	for _, bodyText := range []string{`{}`, `{"allowed":null}`, `{"allowed":"yes"}`} {
		resp, body = rawRequest(t, sock, newRawRequest(t, http.MethodPut, "/v1.0/remote/work/connections/web", strings.NewReader(bodyText)))
		rawRefusal(t, resp, body, 400)
	}
	resp, body = rawRequest(t, sock, newRawRequest(t, http.MethodPut, "/v1.0/remote/work/connections/project-only", strings.NewReader(`{"allowed":true}`)))
	if e := rawRefusal(t, resp, body, 404); e.Code != ErrorConnectionNotFound {
		t.Fatalf("project-local grant through desktop = %+v", e)
	}
}

func TestDesktopRemoteDisallowReapsItsRemoteRunAndWakesSnapshot(t *testing.T) {
	x := newRemoteFixture(t, Config{})
	x.open(t)
	resp, body := rawRequest(t, x.sock, newRawRequest(t, http.MethodPut, "/v1.0/remote/work/connections/web", strings.NewReader(`{"allowed":false}`)))
	if resp.StatusCode != 200 {
		t.Fatalf("disallow = %d %s", resp.StatusCode, body)
	}
	if _, ok := tunnelNamed(t, x.c, "web"); ok {
		t.Fatal("a disallowed remotely opened run was left open")
	}
	x.f.waitSnapshot(t, "excluded web is absent", func(s protocol.RemoteMessage) bool { _, ok := entry(s, "web"); return !ok })
	if _, err := x.c.SetRemote(testCtx(t), "work", false); err != nil {
		t.Fatal(err)
	}
	// A local CLI-opened tunnel of the same connection survives policy changes.
	if err := remote.Save(&remote.File{}); err != nil {
		t.Fatal(err)
	}
	spec := testSpec("web")
	spec.Detach = true
	mustOpen(t, x.c, spec)
	resp, body = rawRequest(t, x.sock, newRawRequest(t, http.MethodPut, "/v1.0/remote/work/connections/web", strings.NewReader(`{"allowed":false}`)))
	if resp.StatusCode != 200 {
		t.Fatalf("disallow local run = %d %s", resp.StatusCode, body)
	}
	if _, ok := tunnelNamed(t, x.c, "web"); !ok {
		t.Fatal("Remote policy closed a local CLI-opened run")
	}
}
