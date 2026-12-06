//go:build integration

package commands

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// login_cmds_test.go covers `login` after the 2026-09-06 redesign
// (AUTH-010..AUTH-015): a key pair made here, a public half offered, a URL
// printed as well as opened, and polling until somebody approves.
//
// There is no user code and nothing typed, so there is nothing here about
// entering one.

// registrationServer scripts the server side of the flow.
type registrationServer struct {
	*httptest.Server
	// offered is the public key the client sent, so a test can assert that
	// the private half stayed here (AUTH-090).
	offered map[string]string
	polls   int
	// decision is what the poll eventually reports.
	decision string
	keyID    string
}

func newRegistrationServer(t *testing.T, decision, keyID string) *registrationServer {
	t.Helper()
	rs := &registrationServer{decision: decision, keyID: keyID}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/devicekey/register", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &rs.offered)
		_, _ = w.Write([]byte(`{"handle":"h-1",
			"login_url":"https://qalum.example.com/console/#/devices/approve?handle=h-1",
			"fingerprint":"SHA256:test","poll_interval_seconds":0,"expires_in_seconds":60}`))
	})
	mux.HandleFunc("/v1/auth/devicekey/poll", func(w http.ResponseWriter, r *http.Request) {
		rs.polls++
		body := `{"status":"` + rs.decision + `"`
		if rs.decision == "approved" {
			body += `,"key_id":"` + rs.keyID + `"`
		}
		_, _ = w.Write([]byte(body + `}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	rs.Server = srv
	return rs
}

// hostOf keeps the scheme. A bare host is https everywhere in the CLI, which
// is right for a deployment and wrong for a test server on loopback -- the
// same reason a development server is written out in full in the quick start.
func hostOf(t *testing.T, srv *registrationServer) string {
	t.Helper()
	return srv.URL
}

func TestLoginRegistersThisMachineAndKeepsThePrivateKey(t *testing.T) {
	// AUTH-002 and AUTH-090: the key pair is made here, the public half is
	// offered, and the private half never leaves.
	isolatedHome(t)
	srv := newRegistrationServer(t, "approved", "k-1")

	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: hostOf(t, srv)}); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	if err := config.Save(st); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if _, err := runCmd(t, "login", "work", "--no-browser"); err != nil {
		t.Fatalf("login: %v", err)
	}

	key, err := devicekey.NewStore(deviceKeyDir()).Load("work")
	if err != nil {
		t.Fatalf("no key was stored: %v", err)
	}
	if key.KeyID != "k-1" {
		t.Errorf("key id = %q, want the one the server approved", key.KeyID)
	}
	if srv.offered["public_key"] != key.PublicKey {
		t.Errorf("offered %q, want the public half", srv.offered["public_key"])
	}
	for field, value := range srv.offered {
		if value == key.PrivateKey {
			t.Fatalf("the private key was sent in field %q", field)
		}
	}
	// A 32-byte Ed25519 public key, and not something longer that would mean
	// the private half went out under another name.
	raw, err := base64.RawURLEncoding.DecodeString(srv.offered["public_key"])
	if err != nil || len(raw) != 32 {
		t.Errorf("offered key is %d bytes (%v), want 32", len(raw), err)
	}
}

func TestLoginPrintsTheURLItOpens(t *testing.T) {
	// AUTH-012: the URL goes to the terminal as well, because the person who
	// approves may be at another machine entirely.
	isolatedHome(t)
	srv := newRegistrationServer(t, "approved", "k-1")

	out, err := runCmd(t, "login", srv.URL, "--no-browser")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if !strings.Contains(out, "/console/#/devices/approve?handle=h-1") {
		t.Fatalf("the login URL was not printed: %q", out)
	}
	if !strings.Contains(out, "SHA256:test") {
		t.Errorf("the fingerprint was not printed; the approver cannot tell which machine this is: %q", out)
	}
}

func TestLoginSelectsTheServerAndRecordsOnlyAReference(t *testing.T) {
	// AUTH-091: configuration records a reference, never key material.
	isolatedHome(t)
	srv := newRegistrationServer(t, "approved", "k-1")
	host := hostOf(t, srv)

	if _, err := runCmd(t, "login", host, "--no-browser"); err != nil {
		t.Fatalf("login: %v", err)
	}

	st, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st.CurrentServer != host {
		t.Errorf("current server = %q, want %q", st.CurrentServer, host)
	}
	if _, ok := st.Servers[host]; !ok {
		t.Fatalf("the server was not registered from a bare host: %v", st.Servers)
	}

	key, err := devicekey.NewStore(deviceKeyDir()).Load(host)
	if err != nil {
		t.Fatalf("Load key: %v", err)
	}
	path, err := config.ConfigHomeFile()
	if err != nil {
		t.Fatalf("ConfigHomeFile: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if strings.Contains(string(body), key.PrivateKey) {
		t.Fatal("the private key was written into the configuration file (AUTH-091)")
	}
}

func TestLoginRejectionIsTerminalAuth(t *testing.T) {
	// The user clicked reject. That is terminal for this attempt and it is
	// their decision, not a transport fault -- exit code 3, not a retry.
	isolatedHome(t)
	srv := newRegistrationServer(t, "rejected", "")

	_, err := runCmd(t, "login", hostOf(t, srv), "--no-browser")
	if err == nil {
		t.Fatal("a rejected registration reported success")
	}
	assertExitCode(t, err, exitcode.AuthFailed)
}

func TestLoginExpiryIsTerminalAuthAndSaysToRunAgain(t *testing.T) {
	isolatedHome(t)
	srv := newRegistrationServer(t, "expired", "")

	_, err := runCmd(t, "login", hostOf(t, srv), "--no-browser")
	if err == nil {
		t.Fatal("an expired registration reported success")
	}
	assertExitCode(t, err, exitcode.AuthFailed)
	if !strings.Contains(err.Error(), "login again") {
		t.Errorf("the error does not say what to do: %v", err)
	}
}

func TestLoginQRCodeShowsTheCodeAndOpensNoBrowser(t *testing.T) {
	// CD-110: --qrcode is for a screen seen through a remote desktop. The
	// login is approved on the phone that reads the code, so nothing is
	// opened on this machine; the URL and the code go to stderr.
	srv := newRegistrationServer(t, "approved", "k-1")
	var opened []string
	prev := openBrowser
	openBrowser = func(u string) error { opened = append(opened, u); return nil }
	t.Cleanup(func() { openBrowser = prev })

	isolatedHome(t)
	addServer(t, "work", hostOf(t, srv))
	stdout, stderr, err := runLoginWithInput(t, "", "login", "work", "--qrcode")
	if err != nil {
		t.Fatalf("login --qrcode: %v", err)
	}
	if len(opened) != 0 {
		t.Errorf("--qrcode opened a browser at %v", opened)
	}
	if !strings.Contains(stderr, "/approve?handle=") || !strings.ContainsAny(stderr, "█▀▄") {
		t.Errorf("stderr lacks the URL or the code:\n%s", stderr)
	}
	if strings.ContainsAny(stdout, "█▀▄") {
		t.Errorf("the code went to stdout:\n%s", stdout)
	}

	// The same login without the flag opens the browser through that seam, so
	// the check above is not vacuous.
	isolatedHome(t)
	addServer(t, "work", hostOf(t, srv))
	_, stderr, err = runLoginWithInput(t, "", "login", "work")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if len(opened) != 1 {
		t.Errorf("login without --qrcode opened %d browsers, want 1", len(opened))
	}
	if strings.ContainsAny(stderr, "█▀▄") {
		t.Errorf("a code was drawn without --qrcode:\n%s", stderr)
	}
}
