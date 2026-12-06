//go:build integration

package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/stack"
)

// A real daemon on its socket, with the tunnel dial stubbed (dialConnects):
// a stack added, opened, read, closed and removed through the API, and an
// attached up whose stream closing closes only what it opened (ST-022).

// stackHome is a home with the user's server work (an approved key) and
// <home>/shop/qalum-compose.yaml naming api and web (web after api), each
// forwarding to a port something listens on.
func stackHome(t *testing.T) (home, file string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("QALUM_CONFIG_HOME", filepath.Join(home, config.DirName))
	st := config.DefaultState()
	st.CurrentServer = "work"
	if err := st.AddServer(config.ServerEntry{Name: "work", Host: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
	approvedKey(t, devicekey.NewStore(credential.KeyDir()), "work", "k1")
	port := func() int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		return ln.Addr().(*net.TCPAddr).Port
	}
	file = filepath.Join(home, "shop", stack.FileName)
	writeTestFile(t, file, fmt.Sprintf("name: shop\nconnections:\n  web:\n    app: shop\n    servicePort: %d\n    dependsOn: [api]\n"+
		"  api:\n    app: shop-api\n    servicePort: %d\n", port(), port()))
	return home, file
}

func stackCall(t *testing.T, sock, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	return rawRequest(t, sock, newRawRequest(t, method, path, bytes.NewReader(b)))
}

func TestAStackGoesUpIsReadGoesDownAndIsRemoved(t *testing.T) {
	_, file := stackHome(t)
	d, sock := startDaemon(t, Config{Dial: dialConnects("shop", "shop.tunnel.example.com")})

	resp, body := stackCall(t, sock, http.MethodPost, "/v1.2/stacks", StackRequest{Dir: filepath.Dir(file)})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add = %d %s", resp.StatusCode, body)
	}
	resp, body = stackCall(t, sock, http.MethodPost, "/v1.2/stacks/shop/up", StackUpRequest{})
	var up StackInfo
	_ = json.Unmarshal(body, &up)
	if resp.StatusCode != http.StatusOK || len(up.Connections) != 2 || up.Connections[0].Name != "api" ||
		up.Connections[0].State != string(StateConnected) || up.Connections[1].State != string(StateConnected) {
		t.Fatalf("up = %d %s", resp.StatusCode, body)
	}

	ps := d.snapshot()
	if len(ps) != 2 || ps[0].Name != "shop-api" || ps[1].Name != "shop-web" {
		t.Fatalf("ps = %+v", ps)
	}
	for _, ti := range ps {
		if ti.Stack != "shop" || ti.Dir != filepath.Dir(file) || ti.Scope != "" || ti.Credential != CredentialDeviceKey || !ti.Detached {
			t.Fatalf("tunnel = %+v", ti)
		}
	}

	resp, body = stackCall(t, sock, http.MethodGet, "/v1.2/stacks/shop", nil)
	var got StackInfo
	_ = json.Unmarshal(body, &got)
	if resp.StatusCode != http.StatusOK || got.Connections[1].Tunnel == nil || got.Connections[1].Tunnel.StackConnection != "web" {
		t.Fatalf("GET = %d %s", resp.StatusCode, body)
	}

	resp, body = stackCall(t, sock, http.MethodPost, "/v1.2/stacks/shop/down", StackDownRequest{})
	if resp.StatusCode != http.StatusOK || len(d.snapshot()) != 0 {
		t.Fatalf("down = %d %s, tunnels %+v", resp.StatusCode, body, d.snapshot())
	}
	resp, body = stackCall(t, sock, http.MethodDelete, "/v1.2/stacks/shop", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove = %d %s", resp.StatusCode, body)
	}
	resp, body = stackCall(t, sock, http.MethodGet, "/v1.2/stacks/shop", nil)
	if r := rawRefusal(t, resp, body, http.StatusNotFound); r.Code != ErrorStackNotFound {
		t.Fatalf("GET after remove = %s", body)
	}
}

func TestClosingAnAttachedUpClosesOnlyWhatItOpened(t *testing.T) {
	_, file := stackHome(t)
	d, sock := startDaemon(t, Config{Dial: dialConnects("shop", "shop.tunnel.example.com")})
	if resp, body := stackCall(t, sock, http.MethodPost, "/v1.2/stacks", StackRequest{File: file}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("add = %d %s", resp.StatusCode, body)
	}
	// api is up before the attached run: it is not the run's to close.
	if resp, body := stackCall(t, sock, http.MethodPost, "/v1.2/stacks/shop/up", StackUpRequest{Connections: []string{"api"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("up api = %d %s", resp.StatusCode, body)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	detach := false
	b, _ := json.Marshal(StackUpRequest{Detach: &detach})
	req := newRawRequest(t, http.MethodPost, "/v1.2/stacks/shop/up", bytes.NewReader(b)).WithContext(ctx)
	hc := &http.Client{Transport: &http.Transport{
		DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return dialIPC(ctx, sock) },
		DisableKeepAlives: true,
	}}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("attached up = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	sc := bufio.NewScanner(resp.Body)
	seen := map[string]State{}
	for len(seen) < 2 && sc.Scan() {
		var m StackMessage
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		if m.End != nil {
			t.Fatalf("the run ended: %+v", m.End)
		}
		if m.Tunnel != nil {
			if m.Tunnel.StackConnection != m.Connection {
				t.Fatalf("line about %q carries %+v", m.Connection, m.Tunnel)
			}
			seen[m.Connection] = m.Tunnel.State
		}
	}
	if seen["api"] != StateConnected || seen["web"] != StateConnected {
		t.Fatalf("seen = %v", seen)
	}
	if ti := stackTunnelNamed(d, "shop-web"); ti == nil || ti.Detached {
		t.Fatalf("web while attached = %+v", ti)
	}

	// Ctrl-C: the client goes.
	cancel()
	_ = resp.Body.Close()
	for stackTunnelNamed(d, "shop-web") != nil {
		time.Sleep(10 * time.Millisecond)
	}
	if ti := stackTunnelNamed(d, "shop-api"); ti == nil || ti.State != StateConnected {
		t.Fatalf("api after the attached run = %+v, want it left open", ti)
	}
}

func stackTunnelNamed(d *Daemon, name string) *TunnelInfo {
	for _, ti := range d.snapshot() {
		if ti.Name == name {
			return &ti
		}
	}
	return nil
}
