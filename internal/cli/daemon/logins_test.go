//go:build integration

package daemon

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// loginServer is a registration server: register, poll (approved, or waiting
// for a confirmation code), confirm, and the signed "who am I".
type loginServer struct {
	*httptest.Server
	mu      sync.Mutex
	poll    string
	code    string
	offered map[string]string
	nonce   []byte
}

func newLoginServer(t *testing.T, poll string) *loginServer {
	t.Helper()
	ls := &loginServer{poll: poll, code: "ABCD-EFGH"}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/devicekey/register", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		ls.mu.Lock()
		_ = json.Unmarshal(raw, &ls.offered)
		ls.mu.Unlock()
		_, _ = w.Write([]byte(`{"handle":"h-1","login_url":"https://qalum.example.com/console/devices/approve?handle=h-1",
			"fingerprint":"SHA256:test","poll_interval_seconds":0,"expires_in_seconds":60}`))
	})
	mux.HandleFunc("/v1/auth/devicekey/poll", func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		if ls.poll == "approved" {
			_, _ = w.Write([]byte(`{"status":"approved","key_id":"k-1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"` + ls.poll + `","poll_interval_seconds":1}`))
	})
	mux.HandleFunc("/v1/auth/devicekey/confirm", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Handle, Code string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Code != ls.code {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "bad_request", "code": 400,
				"message": "that confirmation code does not match", "attempts_left": 4})
			return
		}
		_, _ = w.Write([]byte(`{"status":"approved","key_id":"k-1"}`))
	})
	mux.HandleFunc("/v1/auth/devicekey/challenge", func(w http.ResponseWriter, r *http.Request) {
		nonce := make([]byte, 32)
		_, _ = rand.Read(nonce)
		ls.mu.Lock()
		ls.nonce = nonce
		ls.mu.Unlock()
		_, _ = w.Write([]byte(`{"challenge":"` + base64.RawURLEncoding.EncodeToString(nonce) + `","expires_in_seconds":60}`))
	})
	mux.HandleFunc("/v1/console/me", func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		pub, _ := base64.RawURLEncoding.DecodeString(ls.offered["public_key"])
		sig, _ := base64.RawURLEncoding.DecodeString(r.Header.Get(wire.HeaderSignature))
		msg := wire.RequestMessage(wire.Audience(r.Host), r.Header.Get(wire.HeaderDeviceKeyID), ls.nonce,
			r.Method, r.URL.RequestURI(), nil)
		if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, msg, sig) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"principal":{"id":"p-1","issuer":"local","subject":"morgan","display_name":"Morgan Chen","status":"active"}}`))
	})
	ls.Server = httptest.NewServer(mux)
	t.Cleanup(ls.Server.Close)
	return ls
}

// loginStream is a `POST /logins` in progress.
type loginStream struct {
	t    *testing.T
	sock string
	body io.ReadCloser
	dec  *json.Decoder
	raw  bytes.Buffer
}

func startLogin(t *testing.T, sock string, req LoginRequest) *loginStream {
	t.Helper()
	b, _ := json.Marshal(req)
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialIPC(ctx, sock)
	}}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	hr, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+APIHost+"/v1.0/logins", bytes.NewReader(b))
	resp, err := hc.Do(hr)
	if err != nil {
		t.Fatalf("POST /logins: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	ls := &loginStream{t: t, sock: sock, body: resp.Body}
	ls.dec = json.NewDecoder(io.TeeReader(resp.Body, &ls.raw))
	return ls
}

func (ls *loginStream) next() LoginEvent {
	ls.t.Helper()
	var e LoginEvent
	if err := ls.dec.Decode(&e); err != nil {
		ls.t.Fatalf("login stream ended: %v\n%s", err, ls.raw.String())
	}
	return e
}

// until reads events until one of type typ, and returns it.
func (ls *loginStream) until(typ string) LoginEvent {
	ls.t.Helper()
	for {
		if e := ls.next(); e.Type == typ {
			return e
		} else if e.Type == LoginError && typ != LoginError {
			ls.t.Fatalf("login failed: %+v", e)
		}
	}
}

func answerLogin(t *testing.T, sock, id, answer string) *http.Response {
	t.Helper()
	b, _ := json.Marshal(LoginAnswer{Answer: answer})
	resp, _ := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/logins/"+id+"/answer", bytes.NewReader(b)))
	return resp
}

func TestADaemonLoginStoresTheKeyWhereTheCLIWould(t *testing.T) {
	// M5: logging in through the daemon writes the key in the config home's
	// key directory, as `qalum login` does, so the CLI and the stored
	// credential (CD-118) find it.
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	srv := newLoginServer(t, "approved")
	_, sock := startDaemon(t, Config{})

	ls := startLogin(t, sock, LoginRequest{Server: srv.URL, Name: "work"})
	started := ls.next()
	if started.Type != LoginStarted || !strings.HasPrefix(started.ID, "login_") {
		t.Fatalf("first event = %+v, want started with an id", started)
	}
	approve := ls.until(LoginApprove)
	if !strings.Contains(approve.URL, "handle=h-1") || approve.Fingerprint != "SHA256:test" {
		t.Fatalf("approve = %+v", approve)
	}
	done := ls.until(LoginDone)
	if done.Server != "work" || done.KeyID != "k-1" || done.Account == nil || done.Account.ID != "p-1" {
		t.Fatalf("done = %+v", done)
	}
	if id, err := credential.StoredKey(credential.KeyDir(), "work"); err != nil || id != "k-1" {
		t.Fatalf("stored key = %q, %v; want k-1 in the config home's key directory", id, err)
	}
	st, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := st.Servers["work"]; !ok || s.Host != srv.URL || st.CurrentServer != "work" {
		t.Fatalf("config = %+v, want work saved and current", st)
	}
}

func TestADaemonLoginAsksForTheCodeAndTheNameAndTakesTheAnswers(t *testing.T) {
	// AUTH-026 and the name of a new server: what the CLI asks its terminal,
	// the daemon asks its client.
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	srv := newLoginServer(t, "awaiting_confirmation")
	_, sock := startDaemon(t, Config{})

	ls := startLogin(t, sock, LoginRequest{Server: srv.URL})
	id := ls.next().ID
	q := ls.until(LoginQuestion)
	if q.Question != LoginQuestionCode {
		t.Fatalf("question = %+v, want the code", q)
	}
	if resp := answerLogin(t, sock, id, "WRONG"); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("answer = %d", resp.StatusCode)
	}
	mismatch := ls.until(LoginMessage)
	for !strings.Contains(mismatch.Text, "4") {
		mismatch = ls.until(LoginMessage)
	}
	q = ls.until(LoginQuestion)
	if q.Question != LoginQuestionCode {
		t.Fatalf("after a wrong code: %+v, want the code asked again", q)
	}
	answerLogin(t, sock, id, "ABCD-EFGH")
	q = ls.until(LoginQuestion)
	if q.Question != LoginQuestionName || q.Default != srv.URL {
		t.Fatalf("question = %+v, want the name with the address as default", q)
	}
	answerLogin(t, sock, id, "not a valid name!")
	q = ls.until(LoginQuestion) // asked again after the refusal
	answerLogin(t, sock, id, "qa")
	done := ls.until(LoginDone)
	if done.Server != "qa" || done.KeyID != "k-1" {
		t.Fatalf("done = %+v", done)
	}
}

func TestNothingADaemonLoginSendsCarriesThePrivateKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	srv := newLoginServer(t, "approved")
	_, sock := startDaemon(t, Config{})
	ls := startLogin(t, sock, LoginRequest{Server: srv.URL, Name: "work"})
	ls.until(LoginDone)
	_, _ = io.Copy(&ls.raw, ls.body)

	keyFile, err := os.ReadFile(filepath.Join(home, "keys", "work.json"))
	if err != nil {
		t.Fatalf("the key was not written where the CLI keeps it: %v", err)
	}
	var k map[string]any
	_ = json.Unmarshal(keyFile, &k)
	private, _ := k["private_key"].(string)
	if private == "" {
		t.Fatalf("no private_key in %s", keyFile)
	}
	if strings.Contains(ls.raw.String(), private) {
		t.Fatal("the login stream carried the private key")
	}
	// The public half is not secret, but nothing about the key's material
	// belongs in the stream either.
	if strings.Contains(ls.raw.String(), "private_key") {
		t.Fatal("the login stream names private_key")
	}
}

func TestADaemonLoginAbandonedByItsClientStoresNothing(t *testing.T) {
	// A client that goes away is Ctrl-C: the login ends, and the key this
	// machine had stays where it was.
	home := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", home)
	srv := newLoginServer(t, "pending")
	_, sock := startDaemon(t, Config{})
	ls := startLogin(t, sock, LoginRequest{Server: srv.URL, Name: "work"})
	ls.until(LoginApprove)
	_ = ls.body.Close()

	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/logins",
			strings.NewReader(`{"server":"`+srv.URL+`","name":"work","timeout_seconds":1}`)))
		if resp.StatusCode == http.StatusOK || !bytes.Contains(body, []byte(ErrorLoginInProgress)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the abandoned login was still in progress 5s after its client left")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(home, "keys", "work.json")); !os.IsNotExist(err) {
		t.Fatalf("an abandoned login wrote a key: %v", err)
	}
}

func TestOnlyOneDaemonLoginAtATime(t *testing.T) {
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	srv := newLoginServer(t, "pending")
	_, sock := startDaemon(t, Config{})
	first := startLogin(t, sock, LoginRequest{Server: srv.URL})
	id := first.next().ID

	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/logins",
		strings.NewReader(`{"server":"`+srv.URL+`"}`)))
	if e := rawRefusal(t, resp, body, http.StatusConflict); e.Code != ErrorLoginInProgress {
		t.Fatalf("second login = %+v, want %s", e, ErrorLoginInProgress)
	}
	// Cancelling is how a client that cannot just close the stream ends it.
	resp, _ = rawRequest(t, sock, newRawRequest(t, http.MethodDelete, "/v1.0/logins/"+id, nil))
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("cancel = %d", resp.StatusCode)
	}
	if e := first.until(LoginError); e.ErrorCode == "" || e.ExitCode == 0 {
		t.Fatalf("a cancelled login ended with %+v", e)
	}
	resp, body = rawRequest(t, sock, newRawRequest(t, http.MethodPost, "/v1.0/logins/"+id+"/answer",
		strings.NewReader(`{"answer":"x"}`)))
	if e := rawRefusal(t, resp, body, http.StatusNotFound); e.Code != ErrorNoSuchLogin {
		t.Fatalf("answer to a finished login = %+v", e)
	}
}
