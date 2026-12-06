//go:build integration

package commands

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// login_account_test.go covers the end of `login`: which account the machine
// now acts for (AUTH-016), and the confirmation code an approving account may
// ask for (AUTH-026).

// accountServer is a registration server that also answers the signed
// "who am I" request and the confirmation endpoint.
type accountServer struct {
	*httptest.Server
	mu        sync.Mutex
	offered   map[string]string
	poll      string // what the poll reports
	code      string // the right confirmation code
	attempts  int
	confirmed bool
	// unavailable is how many confirm requests answer 503 before the
	// server can check a code, as when its cache is down.
	unavailable int
	nonce       []byte
	// signedMe records that /v1/console/me arrived with a valid signature
	// from the key that was registered.
	signedMe bool
	// prior holds keys this server approved before the test began, by id;
	// revoked records each one revoked with a request signed by that key.
	// revokeStatus, when set, is what a revocation answers instead.
	prior        map[string]ed25519.PublicKey
	revoked      []string
	revokeStatus int
	// registered counts registrations. challengeStatus and meStatus, when
	// set, are what a challenge and /v1/console/me answer instead. Like the
	// real server, a challenge for a key id this server does not know is a
	// 401.
	registered      int
	challengeStatus int
	meStatus        int
}

// trust stores an approved key for server on this machine, acting for
// account when it is not nil, and makes this server know it.
func (as *accountServer) trust(t *testing.T, server, keyID string, account *devicekey.Account) {
	t.Helper()
	withDeviceKey(t, server, keyID)
	store := devicekey.NewStore(deviceKeyDir())
	key, err := store.Load(server)
	if err != nil {
		t.Fatal(err)
	}
	key.Account = account
	if err := store.Save(key); err != nil {
		t.Fatal(err)
	}
	pub, _, err := key.Pair()
	if err != nil {
		t.Fatal(err)
	}
	as.mu.Lock()
	as.prior[keyID] = pub
	as.mu.Unlock()
}

func (as *accountServer) revokedKeys() []string {
	as.mu.Lock()
	defer as.mu.Unlock()
	return append([]string(nil), as.revoked...)
}

func newAccountServer(t *testing.T, poll string) *accountServer {
	t.Helper()
	as := &accountServer{poll: poll, code: "ABCD-EFGH", attempts: 5, prior: map[string]ed25519.PublicKey{}}
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /v1/console/me/devicekeys/{key_id}", func(w http.ResponseWriter, r *http.Request) {
		as.mu.Lock()
		defer as.mu.Unlock()
		id := r.PathValue("key_id")
		pub := as.prior[id]
		sig, _ := base64.RawURLEncoding.DecodeString(r.Header.Get(wire.HeaderSignature))
		msg := wire.RequestMessage(wire.Audience(r.Host), r.Header.Get(wire.HeaderDeviceKeyID), as.nonce,
			r.Method, r.URL.RequestURI(), nil)
		if r.Header.Get(wire.HeaderDeviceKeyID) != id || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, msg, sig) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if as.revokeStatus != 0 {
			w.WriteHeader(as.revokeStatus)
			_, _ = w.Write([]byte(`{"error":"forbidden","code":403,"message":"this account may not revoke device keys"}`))
			return
		}
		as.revoked = append(as.revoked, id)
		_, _ = w.Write([]byte(`{"revoked":"` + id + `"}`))
	})
	mux.HandleFunc("/v1/auth/devicekey/register", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		as.mu.Lock()
		_ = json.Unmarshal(raw, &as.offered)
		as.registered++
		as.mu.Unlock()
		_, _ = w.Write([]byte(`{"handle":"h-1","login_url":"https://qalum.example.com/console/devices/approve?handle=h-1",
			"fingerprint":"SHA256:test","poll_interval_seconds":0,"expires_in_seconds":60}`))
	})
	mux.HandleFunc("/v1/auth/devicekey/poll", func(w http.ResponseWriter, r *http.Request) {
		as.mu.Lock()
		defer as.mu.Unlock()
		if as.poll == "approved" {
			_, _ = w.Write([]byte(`{"status":"approved","key_id":"k-1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"` + as.poll + `","poll_interval_seconds":1}`))
	})
	mux.HandleFunc("/v1/auth/devicekey/confirm", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Handle, Code string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		as.mu.Lock()
		defer as.mu.Unlock()
		if as.unavailable > 0 {
			as.unavailable--
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"unavailable","code":503,"message":"the server cannot reach a service it needs; try again shortly"}`))
			return
		}
		if req.Code != as.code {
			as.attempts--
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": "bad_request", "code": 400, "message": "that confirmation code does not match",
				"attempts_left": as.attempts,
			})
			return
		}
		as.confirmed = true
		_, _ = w.Write([]byte(`{"status":"approved","key_id":"k-1"}`))
	})
	mux.HandleFunc("/v1/auth/devicekey/challenge", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			KeyID string `json:"key_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		as.mu.Lock()
		defer as.mu.Unlock()
		switch {
		case as.challengeStatus != 0:
			answer(w, as.challengeStatus, "the server cannot reach a service it needs; try again shortly")
			return
		case req.KeyID != "k-1" && as.prior[req.KeyID] == nil:
			answer(w, http.StatusUnauthorized, "this device key is not registered or has been revoked; run qalum login again")
			return
		}
		nonce := make([]byte, 32)
		_, _ = rand.Read(nonce)
		as.nonce = nonce
		_, _ = w.Write([]byte(`{"challenge":"` + base64.RawURLEncoding.EncodeToString(nonce) + `","expires_in_seconds":60}`))
	})
	mux.HandleFunc("/v1/console/me", func(w http.ResponseWriter, r *http.Request) {
		as.mu.Lock()
		defer as.mu.Unlock()
		pub := as.prior[r.Header.Get(wire.HeaderDeviceKeyID)]
		if pub == nil {
			pub, _ = base64.RawURLEncoding.DecodeString(as.offered["public_key"])
		}
		sig, _ := base64.RawURLEncoding.DecodeString(r.Header.Get(wire.HeaderSignature))
		msg := wire.RequestMessage(wire.Audience(r.Host), r.Header.Get(wire.HeaderDeviceKeyID), as.nonce,
			r.Method, r.URL.RequestURI(), nil)
		if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, msg, sig) {
			answer(w, http.StatusUnauthorized, "this device key could not be verified; run qalum login")
			return
		}
		switch as.meStatus {
		case 0:
		case http.StatusForbidden:
			answer(w, as.meStatus, "this account is not active")
			return
		default:
			answer(w, as.meStatus, "something went wrong on the server")
			return
		}
		as.signedMe = true
		_, _ = w.Write([]byte(`{"principal":{"id":"p-1","issuer":"local","subject":"morgan","display_name":"Morgan Chen","status":"active"}}`))
	})
	as.Server = httptest.NewServer(mux)
	t.Cleanup(as.Server.Close)
	return as
}

// runLoginWithInput runs `login` with stdin set, capturing both streams.
func runLoginWithInput(t *testing.T, input string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := New()
	t.Cleanup(func() { setResolvedLang("") })
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetIn(strings.NewReader(input))
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), errBuf.String(), err
}

func TestLoginSaysWhichAccountTheMachineNowActsFor(t *testing.T) {
	// AUTH-016: approving in a browser signed in as somebody else bound the
	// machine to them, and nothing here said so.
	isolatedHome(t)
	srv := newAccountServer(t, "approved")
	addServer(t, "work", srv.URL)

	stdout, stderr, err := runLoginWithInput(t, "", "login", "work", "--no-browser")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, stderr)
	}
	if !srv.signedMe {
		t.Fatal("login did not ask the server who it is with a signed request")
	}
	if !strings.Contains(stdout, "This machine acts as morgan (Morgan Chen)") {
		t.Errorf("stdout does not name the account:\n%s", stdout)
	}
	if !strings.Contains(stderr, "Not your account?") {
		t.Errorf("stderr does not say what to do if it is the wrong account:\n%s", stderr)
	}
	key, err := devicekey.NewStore(deviceKeyDir()).Load("work")
	if err != nil {
		t.Fatal(err)
	}
	if key.Account == nil || key.Account.Name != "morgan" || key.Account.ID != "p-1" {
		t.Fatalf("key file account = %+v, want morgan / p-1", key.Account)
	}

	out, _, err := runCLI(t, "whoami")
	if err != nil {
		t.Fatalf("whoami: %v", err)
	}
	if !strings.Contains(out, "morgan (Morgan Chen)") {
		t.Errorf("whoami does not name the account:\n%s", out)
	}
	out, _, err = runCLI(t, "whoami", "--json")
	if err != nil {
		t.Fatalf("whoami --json: %v", err)
	}
	var rows []struct {
		Account *devicekey.Account `json:"account"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 1 || rows[0].Account == nil || rows[0].Account.Name != "morgan" {
		t.Errorf("whoami --json account = %v (%v):\n%s", rows, err, out)
	}
}

func TestLoginStillSucceedsWhenTheAccountCannotBeRead(t *testing.T) {
	// The key is registered whatever /me says; not knowing the account is
	// reported, not a failure.
	isolatedHome(t)
	srv := newRegistrationServer(t, "approved", "k-1")
	addServer(t, "work", srv.URL)

	_, stderr, err := runLoginWithInput(t, "", "login", "work", "--no-browser")
	if err != nil {
		t.Fatalf("login failed because the account could not be read: %v", err)
	}
	if !strings.Contains(stderr, "could not confirm which account") {
		t.Errorf("stderr does not say the account is unknown:\n%s", stderr)
	}
}

func TestLoginReadsTheConfirmationCodeTheApproverWasShown(t *testing.T) {
	// AUTH-026: a wrong code costs an attempt and asks again; the right one
	// finishes the login.
	isolatedHome(t)
	srv := newAccountServer(t, "awaiting_confirmation")
	addServer(t, "work", srv.URL)

	stdout, stderr, err := runLoginWithInput(t, "WRONG-CODE\n\nABCD-EFGH\n", "login", "work", "--no-browser")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, stderr)
	}
	if !srv.confirmed {
		t.Fatal("the right code was never sent")
	}
	if !strings.Contains(stderr, "asks for a confirmation code") {
		t.Errorf("no prompt:\n%s", stderr)
	}
	if !strings.Contains(stderr, "does not match. Attempts left: 4") {
		t.Errorf("a wrong code was not reported with what is left:\n%s", stderr)
	}
	if !strings.Contains(stdout, "as device key k-1") {
		t.Errorf("stdout:\n%s", stdout)
	}
}

func TestLoginStopsWhenTheCodesRunOut(t *testing.T) {
	isolatedHome(t)
	srv := newAccountServer(t, "awaiting_confirmation")
	addServer(t, "work", srv.URL)

	_, _, err := runLoginWithInput(t, strings.Repeat("WRONG\n", 5), "login", "work", "--no-browser")
	assertExitCode(t, err, exitcode.AuthFailed)
	if !strings.Contains(err.Error(), "no attempts left") {
		t.Errorf("err = %v", err)
	}
	if _, lerr := devicekey.NewStore(deviceKeyDir()).Load("work"); lerr == nil {
		t.Error("a key was stored for a login that was rejected")
	}
}

func TestLoginWithNoCodeToReadStops(t *testing.T) {
	isolatedHome(t)
	srv := newAccountServer(t, "awaiting_confirmation")
	addServer(t, "work", srv.URL)

	_, _, err := runLoginWithInput(t, "", "login", "work", "--no-browser")
	assertExitCode(t, err, exitcode.AuthFailed)
	if !strings.Contains(err.Error(), "no confirmation code was entered") {
		t.Errorf("err = %v", err)
	}
}

func TestLoginStopsWaitingForTheCodeWhenTheApproverCancels(t *testing.T) {
	// The approver cancelled on the page; nobody is going to type a code.
	// The prompt has to notice rather than wait for input that will not come.
	isolatedHome(t)
	srv := newAccountServer(t, "awaiting_confirmation")
	addServer(t, "work", srv.URL)
	go func() {
		time.Sleep(500 * time.Millisecond)
		srv.mu.Lock()
		srv.poll = "rejected"
		srv.mu.Unlock()
	}()

	stdin, hold := io.Pipe() // never written: a person who walked away
	t.Cleanup(func() { _ = hold.Close() })
	root := New()
	t.Cleanup(func() { setResolvedLang("") })
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetIn(stdin)
	root.SetArgs([]string{"login", "work", "--no-browser", "--timeout", "30s"})

	done := make(chan error, 1)
	go func() { done <- root.Execute() }()
	select {
	case err := <-done:
		assertExitCode(t, err, exitcode.AuthFailed)
		if !strings.Contains(err.Error(), "rejected") {
			t.Errorf("err = %v, want the rejection", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("login kept waiting for a code after the approver cancelled")
	}
}

func TestACodeTheServerCannotCheckYetIsSentAgainNotAskedAgain(t *testing.T) {
	// A 503 is not a wrong code: the person typed it once, and the CLI keeps
	// it until the server can check it.
	isolatedHome(t)
	srv := newAccountServer(t, "awaiting_confirmation")
	srv.unavailable = 1
	addServer(t, "work", srv.URL)

	_, stderr, err := runLoginWithInput(t, "ABCD-EFGH\n", "login", "work", "--no-browser")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, stderr)
	}
	if !srv.confirmed {
		t.Fatal("the code was not sent again once the server could check it")
	}
	if strings.Contains(stderr, "does not match") {
		t.Errorf("a 503 was reported as a wrong code:\n%s", stderr)
	}
}

func TestALoginTheServerForgotSaysToRunLoginAgain(t *testing.T) {
	isolatedHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/devicekey/register" {
			_, _ = w.Write([]byte(`{"handle":"h-1","login_url":"https://p.example/console/devices/approve?handle=h-1","fingerprint":"SHA256:x","poll_interval_seconds":0,"expires_in_seconds":60}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not_found","code":404,"message":"no such registration"}`))
	}))
	t.Cleanup(srv.Close)
	addServer(t, "work", srv.URL)

	_, _, err := runLoginWithInput(t, "", "login", "work", "--no-browser")
	assertExitCode(t, err, exitcode.AuthFailed)
	if !strings.Contains(err.Error(), "may have restarted") {
		t.Errorf("err = %v, want the advice for a forgotten login", err)
	}
}

func TestAKeyRevokedTheMomentItWasApprovedIsNotALogin(t *testing.T) {
	// The approver pressed "revoke now" before this machine asked who it
	// is. Saving that key would replace a working one with a dead one.
	isolatedHome(t)
	srv := newAccountServer(t, "approved")
	revoked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/devicekey/challenge" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized","code":401,"message":"this device key is not registered or has been revoked; run qalum login again"}`))
			return
		}
		srv.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(revoked.Close)
	addServer(t, "work", revoked.URL)
	withDeviceKey(t, "work", "the-old-key")

	_, _, err := runLoginWithInput(t, "", "login", "work", "--no-browser")
	assertExitCode(t, err, exitcode.AuthFailed)
	key, lerr := devicekey.NewStore(deviceKeyDir()).Load("work")
	if lerr != nil || key.KeyID != "the-old-key" {
		t.Fatalf("key file = %+v, %v; the working key must stay", key, lerr)
	}
}

func TestLoginRevokesTheKeyItReplaces(t *testing.T) {
	// The key a login replaces would stay live under the account that
	// approved it, its private half overwritten here -- or not, wherever a
	// copy of the key file went. login revokes it once the new key is
	// stored, with a request signed by the old key: that acts as the old
	// key's account, whichever account approved the new one.
	isolatedHome(t)
	srv := newAccountServer(t, "approved")
	addServer(t, "work", srv.URL)
	srv.trust(t, "work", "k-0", &devicekey.Account{ID: "p-0", Name: "alice"})

	stdout, stderr, err := runLoginWithInput(t, "", "login", "work", "--no-browser", "--new-key")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, stderr)
	}
	if got := srv.revokedKeys(); len(got) != 1 || got[0] != "k-0" {
		t.Fatalf("revoked on the server = %v, want [k-0]", got)
	}
	if !strings.Contains(stdout, "Revoked the key this one replaces (k-0, which acted for alice)") {
		t.Errorf("stdout does not say the replaced key was revoked:\n%s", stdout)
	}
	key, err := devicekey.NewStore(deviceKeyDir()).Load("work")
	if err != nil || key.KeyID != "k-1" {
		t.Fatalf("key file = %+v, %v; want the new key k-1", key, err)
	}
}

func TestLoginStillSucceedsWhenTheKeyItReplacesCannotBeRevoked(t *testing.T) {
	// The new key is stored and works; the old one still being live is
	// reported with what to do about it, not turned into a failed login.
	isolatedHome(t)
	srv := newAccountServer(t, "approved")
	srv.revokeStatus = http.StatusForbidden
	addServer(t, "work", srv.URL)
	srv.trust(t, "work", "k-0", nil)

	stdout, stderr, err := runLoginWithInput(t, "", "login", "work", "--no-browser", "--new-key")
	if err != nil {
		t.Fatalf("login failed because the old key could not be revoked: %v\n%s", err, stderr)
	}
	if strings.Contains(stdout, "Revoked the key") {
		t.Errorf("stdout claims a revocation that was refused:\n%s", stdout)
	}
	if !strings.Contains(stderr, "could not revoke the key this one replaces (k-0)") || !strings.Contains(stderr, "revoke it in the console") {
		t.Errorf("stderr does not say the old key is still live and what to do:\n%s", stderr)
	}
	key, err := devicekey.NewStore(deviceKeyDir()).Load("work")
	if err != nil || key.KeyID != "k-1" {
		t.Fatalf("key file = %+v, %v; want the new key k-1", key, err)
	}
}

func TestLogoutRevokesTheKeyOnTheServer(t *testing.T) {
	// Removing the key file left the key live on the server. logout revokes
	// it first, while the key is still here to sign with.
	isolatedHome(t)
	srv := newAccountServer(t, "approved")
	addServer(t, "work", srv.URL)
	srv.trust(t, "work", "k-0", nil)

	_, errOut, err := runCLI(t, "logout", "work")
	if err != nil {
		t.Fatalf("logout: %v\n%s", err, errOut)
	}
	if got := srv.revokedKeys(); len(got) != 1 || got[0] != "k-0" {
		t.Fatalf("revoked on the server = %v, want [k-0]", got)
	}
	if _, lerr := devicekey.NewStore(deviceKeyDir()).Load("work"); lerr != devicekey.ErrNoKey {
		t.Fatalf("the key file is still there after logout (%v)", lerr)
	}
	if !strings.Contains(errOut, `revoked the device key for "work" on the server`) {
		t.Errorf("logout does not say the key was revoked:\n%s", errOut)
	}
	if strings.Contains(errOut, "revoke it in the console") {
		t.Errorf("logout sends the user to revoke a key it revoked:\n%s", errOut)
	}
}

func TestLoginKeepsAKeyTheServerStillAccepts(t *testing.T) {
	// Running login again used to register a new key every time: one more
	// key in the console per run, and anybody able to run login here could
	// replace a working credential. A key the server still accepts is kept,
	// and login says which account it acts for and how to replace it.
	isolatedHome(t)
	srv := newAccountServer(t, "approved")
	addServer(t, "work", srv.URL)
	srv.trust(t, "work", "k-0", nil)

	stdout, stderr, err := runLoginWithInput(t, "", "login", "work", "--no-browser")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, stderr)
	}
	if srv.registered != 0 || len(srv.revokedKeys()) != 0 {
		t.Fatalf("login registered %d keys and revoked %v; a working key must be kept", srv.registered, srv.revokedKeys())
	}
	if !strings.Contains(stdout, `already registered with "work" as device key k-0`) {
		t.Errorf("stdout does not say the key was kept:\n%s", stdout)
	}
	if !strings.Contains(stdout, "This machine acts as morgan (Morgan Chen)") {
		t.Errorf("stdout does not name the account:\n%s", stdout)
	}
	if !strings.Contains(stderr, "qalum login work --new-key") {
		t.Errorf("stderr does not say how to replace the key:\n%s", stderr)
	}
	key, err := devicekey.NewStore(deviceKeyDir()).Load("work")
	if err != nil || key.KeyID != "k-0" {
		t.Fatalf("key file = %+v, %v; want k-0 kept", key, err)
	}
	if key.Account == nil || key.Account.Name != "morgan" {
		t.Errorf("key file account = %+v, want the account the server named", key.Account)
	}
}

func TestLoginSelectsTheServerWhenItKeepsTheKey(t *testing.T) {
	// Keeping the key skips the registration, not the rest of login: the
	// server still becomes the current one.
	isolatedHome(t)
	srv := newAccountServer(t, "approved")
	st := config.DefaultState()
	for _, e := range []config.ServerEntry{{Name: "work", Host: srv.URL}, {Name: "home", Host: "https://home.example.com"}} {
		if err := st.AddServer(e); err != nil {
			t.Fatal(err)
		}
	}
	st.CurrentServer = "home"
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	srv.trust(t, "work", "k-0", nil)

	if _, stderr, err := runLoginWithInput(t, "", "login", "work", "--no-browser"); err != nil {
		t.Fatalf("login: %v\n%s", err, stderr)
	}
	got, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentServer != "work" {
		t.Fatalf("current server = %q, want work", got.CurrentServer)
	}
}

func TestLoginSaysALabelWasNotAppliedToAKeptKey(t *testing.T) {
	// --label names a new key. Accepting it in silence would leave the user
	// believing the console shows it.
	isolatedHome(t)
	srv := newAccountServer(t, "approved")
	addServer(t, "work", srv.URL)
	srv.trust(t, "work", "k-0", nil)

	_, stderr, err := runLoginWithInput(t, "", "login", "work", "--no-browser", "--label", "CI box")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "--label") || !strings.Contains(stderr, "was not used") {
		t.Errorf("stderr does not say the label was not applied:\n%s", stderr)
	}
}

func TestLoginRegistersANewKeyWhenTheServerNoLongerAcceptsTheOldOne(t *testing.T) {
	// 401 on the challenge: the key is revoked or unknown to this server.
	// That, and a signed request answered 401, is what a new key is for.
	isolatedHome(t)
	srv := newAccountServer(t, "approved")
	addServer(t, "work", srv.URL)
	withDeviceKey(t, "work", "k-0") // not a key this server knows

	_, stderr, err := runLoginWithInput(t, "", "login", "work", "--no-browser")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, stderr)
	}
	if srv.registered != 1 {
		t.Fatalf("registrations = %d, want 1", srv.registered)
	}
	if !strings.Contains(stderr, "is no longer accepted") {
		t.Errorf("stderr does not say why a new key is being registered:\n%s", stderr)
	}
	key, err := devicekey.NewStore(deviceKeyDir()).Load("work")
	if err != nil || key.KeyID != "k-1" {
		t.Fatalf("key file = %+v, %v; want the new key k-1", key, err)
	}
}

func TestLoginStopsWhenItCannotTellWhetherTheKeyWorks(t *testing.T) {
	// Only "not accepted" is a reason to replace the key. A server that is
	// down, an account that is not active, or an answer nobody expected says
	// nothing of the kind, and replacing the key would revoke one that works.
	cases := []struct {
		name            string
		challengeStatus int
		meStatus        int
		want            int
	}{
		{"challenge unavailable", http.StatusServiceUnavailable, 0, exitcode.ServerUnreachable},
		{"account not active", 0, http.StatusForbidden, exitcode.AuthFailed},
		{"server error", 0, http.StatusInternalServerError, exitcode.Unspecified},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolatedHome(t)
			srv := newAccountServer(t, "approved")
			addServer(t, "work", srv.URL)
			srv.trust(t, "work", "k-0", nil)
			srv.challengeStatus, srv.meStatus = tc.challengeStatus, tc.meStatus

			_, stderr, err := runLoginWithInput(t, "", "login", "work", "--no-browser")
			assertExitCode(t, err, tc.want)
			if srv.registered != 0 {
				t.Fatalf("login registered a new key: %s", stderr)
			}
			if !strings.Contains(err.Error(), "--new-key") {
				t.Errorf("the error does not say how to replace the key anyway: %v", err)
			}
			key, lerr := devicekey.NewStore(deviceKeyDir()).Load("work")
			if lerr != nil || key.KeyID != "k-0" {
				t.Fatalf("key file = %+v, %v; want k-0 untouched", key, lerr)
			}
		})
	}
}
