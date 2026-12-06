//go:build integration

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// api_test.go covers what the REST API added over the line protocol: the
// checks every request passes, the version in the path, the answers a client
// reads before it sends anything else, and how a daemon from before the change
// is recognised (it is told nothing in its own protocol).
//
// That closing an Attachment closes its tunnel is TestAnAttachedTunnelDiesWithItsClient
// (tunnel_test.go): the stream is the only thing it closes.

// --- the Host and Origin checks ----------------------------------------------

func TestARequestNamingAnotherHostIsRefused(t *testing.T) {
	// The pipe is never resolved, so a Host other than APIHost means the
	// request was relayed from somewhere it should not come from.
	_, sock := startDaemon(t, Config{})
	req := newRawRequest(t, http.MethodGet, "/v"+APIVersion+"/info", nil)
	req.Host = "localhost"
	resp, body := rawRequest(t, sock, req)
	if refused := rawRefusal(t, resp, body, http.StatusForbidden); refused.Code != ErrorForbidden {
		t.Fatalf("Host localhost = %+v, want %q", refused, ErrorForbidden)
	}
}

func TestARequestFromAWebPageIsRefused(t *testing.T) {
	// A browser cannot reach a pipe or a socket; one that reached a forwarded
	// socket says so with Origin or Referer, and is refused.
	_, sock := startDaemon(t, Config{})
	for _, header := range []string{"Origin", "Referer"} {
		req := newRawRequest(t, http.MethodGet, "/v"+APIVersion+"/info", nil)
		req.Header.Set(header, "https://evil.example.com")
		resp, body := rawRequest(t, sock, req)
		if refused := rawRefusal(t, resp, body, http.StatusForbidden); refused.Code != ErrorForbidden {
			t.Fatalf("a request with %s = %+v, want %q", header, refused, ErrorForbidden)
		}
	}
}

// --- the version in the path ---------------------------------------------------

func TestAVersionedAndAnUnversionedPathAreBothServed(t *testing.T) {
	// A path without a version is served as the current one, as Docker does:
	// handy with curl, and never what the Client sends.
	_, sock := startDaemon(t, Config{})
	for _, path := range []string{"/v" + APIVersion + "/info", "/info"} {
		resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodGet, path, nil))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d (%s), want 200", path, resp.StatusCode, body)
		}
		var st Status
		if err := json.Unmarshal(body, &st); err != nil {
			t.Fatalf("GET %s: not a Status: %v (%s)", path, err, body)
		}
		if st.Pid != os.Getpid() || st.Socket != sock {
			t.Fatalf("GET %s = %+v, want this daemon's status", path, st)
		}
	}
}

func TestAVersionTheDaemonDoesNotSpeakIsRefused(t *testing.T) {
	_, sock := startDaemon(t, Config{})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodGet, "/v9.9/info", nil))
	if refused := rawRefusal(t, resp, body, http.StatusBadRequest); refused.Code != ErrorAPIVersion {
		t.Fatalf("GET /v9.9/info = %+v, want %q", refused, ErrorAPIVersion)
	}
}

// --- methods -------------------------------------------------------------------

func TestAWrongMethodIsAJSONRefusalThatSaysWhatIsAllowed(t *testing.T) {
	// The mux's own 405 is plain text; every refusal from this API is JSON.
	_, sock := startDaemon(t, Config{})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodPut, "/v"+APIVersion+"/tunnels", nil))
	rawRefusal(t, resp, body, http.StatusMethodNotAllowed)
	if got, want := resp.Header.Get("Allow"), "DELETE, GET, POST"; got != want {
		t.Fatalf("Allow = %q, want %q", got, want)
	}
}

// --- /_ping ----------------------------------------------------------------------

func TestPingSaysWhichVersionsTheDaemonSpeaks(t *testing.T) {
	// A client chooses a version from these two headers before it sends
	// anything that depends on one.
	_, sock := startDaemon(t, Config{})
	resp, body := rawRequest(t, sock, newRawRequest(t, http.MethodGet, "/_ping", nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_ping = %d (%s), want 200", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderAPIVersion); got != APIVersion {
		t.Errorf("%s = %q, want %q", HeaderAPIVersion, got, APIVersion)
	}
	if got := resp.Header.Get(HeaderMinAPIVersion); got != MinAPIVersion {
		t.Errorf("%s = %q, want %q", HeaderMinAPIVersion, got, MinAPIVersion)
	}
}

// --- a daemon from before the API ---------------------------------------------------

// fakeLegacyDaemon listens where a daemon would and answers the first line it
// reads with reply, the way a 0.6.0 daemon answered anything: one JSON line.
// It hands back everything the client sent.
//
// It closes once the client has hung up rather than straight after the
// reply: a server that closes a named pipe first can take unread data with
// it, and then the test would be about the pipe, not the client.
func fakeLegacyDaemon(t *testing.T, reply string) (string, <-chan string) {
	t.Helper()
	sock := testSocketPath(t)
	ln, err := listenIPC(sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			got <- "accept: " + err.Error()
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		br := bufio.NewReader(conn)
		line, _ := br.ReadString('\n')
		_, _ = io.WriteString(conn, reply)
		rest, _ := io.ReadAll(br)
		got <- line + string(rest)
	}()
	return sock, got
}

func TestConnectRecognisesADaemonFromBeforeTheAPI(t *testing.T) {
	// An upgrade replaces the binary, not the daemon already running from the
	// old one. That daemon answers an HTTP request with its own error line,
	// and the Client has to say what it is talking to rather than fail to
	// parse it.
	sock, _ := fakeLegacyDaemon(t, `{"final":true,"ok":false,"error":"malformed request: x","exit_code":1}`+"\n")
	c, err := Connect(testCtx(t), sock)
	if err == nil {
		_ = c.Close()
		t.Fatal("Connect accepted a daemon that speaks the line protocol")
	}
	if !errors.Is(err, ErrLegacyDaemon) {
		t.Fatalf("Connect to a line-protocol daemon = %v, want ErrLegacyDaemon", err)
	}
}

// lineProtocolDaemon serves the way the 0.6.0 daemon did, line for line: a
// json.Decoder reads the request, anything it cannot parse gets one error line
// back, and the connection is closed on return.
//
// The fake above reads a whole line first; the real one did not, and that is
// the difference that mattered. A Windows pipe holds 64 bytes. The real daemon
// read the first 64 bytes of the HTTP ping, failed on the "G", and wrote its
// 122-byte error line -- which waits for the client to read it, while a client
// that writes before it reads waits for the daemon to take its last 13 bytes.
// Each waited for the other until the ping timed out, and every command
// reported a busy daemon instead of an old one.
func lineProtocolDaemon(t *testing.T) string {
	t.Helper()
	sock := testSocketPath(t)
	ln, err := listenIPC(sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				var req map[string]any
				if err := json.NewDecoder(conn).Decode(&req); err != nil {
					_ = json.NewEncoder(conn).Encode(map[string]any{"final": true, "ok": false,
						"error": "malformed request: " + err.Error(), "exit_code": 1})
					return
				}
				_ = json.NewEncoder(conn).Encode(map[string]any{"final": true, "ok": true})
			}()
		}
	}()
	return sock
}

func TestConnectRecognisesTheLineProtocolDaemonAsItReallyAnswered(t *testing.T) {
	sock := lineProtocolDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	start := time.Now()
	c, err := Connect(ctx, sock)
	if err == nil {
		_ = c.Close()
		t.Fatal("Connect accepted a daemon that speaks the line protocol")
	}
	if !errors.Is(err, ErrLegacyDaemon) {
		t.Fatalf("Connect = %v after %s, want ErrLegacyDaemon", err, time.Since(start).Round(time.Millisecond))
	}
}

func TestAnAttachedClientIsToldTheDaemonStoppedNotThatItsTunnelFailed(t *testing.T) {
	// Stop cancels the tunnels before it closes the stopped channel, so the
	// stream sees its tunnel end first. Read as a failure, `connect` exited 5
	// and said the tunnel had ended, for a daemon that was asked to stop.
	for i := 0; i < 10; i++ {
		d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.tunnel.example.com")})
		c := dialTest(t, sock)
		spec := testSpec("demo")
		spec.Detach = false
		_, att := openAttached(t, c, spec)
		d.Stop()
		for {
			m, err := att.Next()
			if err != nil {
				t.Fatalf("round %d: the stream ended without an end line: %v", i, err)
			}
			if m.End != nil {
				if !m.End.Shutdown {
					t.Fatalf("round %d: end = %+v, want the daemon shutting down", i, *m.End)
				}
				break
			}
		}
		_ = att.Close()
	}
}

func TestADaemonFromBeforeTheAPIIsSentOnlyThePing(t *testing.T) {
	// 0.8.0 dropped the line-protocol stop that 0.7.0 kept for the upgrade
	// (ROADMAP 0.8.0 B): an old daemon is recognised and reported, and never
	// told anything in its own protocol.
	sock, got := fakeLegacyDaemon(t, `{"final":true,"ok":false,"error":"malformed request: x","exit_code":1}`+"\n")
	c, err := Connect(testCtx(t), sock)
	if err == nil {
		_ = c.Close()
		t.Fatal("Connect accepted a daemon that speaks the line protocol")
	}
	if !errors.Is(err, ErrLegacyDaemon) {
		t.Fatalf("Connect = %v, want ErrLegacyDaemon", err)
	}
	select {
	case sent := <-got:
		if !strings.HasPrefix(sent, "GET /_ping HTTP/1.1\r\n") {
			t.Fatalf("the old daemon was sent %q, want only the HTTP ping", sent)
		}
		if strings.Contains(sent, `"op"`) {
			t.Fatalf("the old daemon was sent a line-protocol request: %q", sent)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the fake daemon never finished reading")
	}
}
