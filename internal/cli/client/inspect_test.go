//go:build integration

package client

import (
	"bufio"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// These tests run a request through the real forwarder (DialAndRun against a
// scripted server) with a store attached, and look at what was recorded
// (CD-100, CD-101, CD-105).

func recordingStore(on bool) *inspect.Store {
	s := inspect.NewStore(inspect.DefaultLimits)
	s.SetEnabled(on)
	return s
}

// forwardOne sends one request with a body through the tunnel and reads the
// response frames back until the body ends.
func forwardOne(t *testing.T, port int, store *inspect.Store, req wire.Frame, body string) (resp wire.Frame) {
	t.Helper()
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo",
			PublicHost: "demo.tunnel.example.com"})
		serverWrite(t, c, req)
		if body != "" {
			serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: req.SID, B: base64.StdEncoding.EncodeToString([]byte(body))})
		}
		if req.Method == http.MethodPost {
			serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: req.SID, End: true})
		}
		resp, _ = serverRead(t, c)
		for {
			f, err := serverRead(t, c)
			if err != nil || f.End || f.T == wire.TypeErr {
				return
			}
		}
	})
	_ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo", Inspect: store})
	<-s.done
	return resp
}

func onlyExchange(t *testing.T, s *inspect.Store) inspect.Exchange {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		list := s.List()
		if len(list) == 1 && list[0].Outcome.Done() {
			return list[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("store holds %d exchanges (%+v), want one finished", len(list), list)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAForwardedRequestIsRecordedAsTheCallerAndTheApplicationSawIt(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Add("Set-Cookie", "a=1")
		w.Header().Add("Set-Cookie", "b=2")
		w.Header().Set("Location", "http://127.0.0.1:3000/done")
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("got " + string(b)))
	}))
	defer app.Close()
	store := recordingStore(true)
	resp := forwardOne(t, app.Listener.Addr().(*net.TCPAddr).Port, store, wire.Frame{
		T: wire.TypeReq, SID: "s-1", Method: http.MethodPost, Path: "/hook", Query: "x=1",
		H: map[string][]string{"Host": {"demo.tunnel.example.com"}, "Content-Type": {"application/json"},
			"Accept": {"a/b", "c/d"}, "X-Forwarded-For": {"203.0.113.9, 10.0.0.1"}},
	}, `{"id":7}`)
	if resp.Status != http.StatusFound {
		t.Fatalf("caller got %d", resp.Status)
	}
	ex := onlyExchange(t, store)
	if ex.Outcome != inspect.OutcomeOK || ex.Method != "POST" || ex.Path != "/hook" || ex.Query != "x=1" {
		t.Fatalf("exchange = %+v", ex)
	}
	if ex.Remote != "10.0.0.1" {
		t.Errorf("remote = %q, want the hop the server appended (the last X-Forwarded-For entry), not what the caller wrote", ex.Remote)
	}
	if got := ex.RequestHeader["Accept"]; len(got) != 2 {
		t.Errorf("Accept recorded as %q, want both values", got)
	}
	if string(ex.RequestBody.Data) != `{"id":7}` || string(ex.ResponseBody.Data) != `got {"id":7}` {
		t.Errorf("bodies = %q / %q", ex.RequestBody.Data, ex.ResponseBody.Data)
	}
	if got := ex.ResponseHeader["Set-Cookie"]; len(got) != 2 {
		t.Errorf("Set-Cookie recorded as %q", got)
	}
	// What the application said and what the caller was sent, both kept.
	if ex.ResponseHeader["Location"][0] != "http://127.0.0.1:3000/done" || ex.SentHeader["Location"][0] != "https://demo.tunnel.example.com/done" {
		t.Errorf("Location app %q, sent %q", ex.ResponseHeader["Location"], ex.SentHeader["Location"])
	}
	if !strings.HasPrefix(ex.Target, "http://127.0.0.1:") {
		t.Errorf("target = %q", ex.Target)
	}
}

func TestATunnelWithInspectionOffRecordsNothing(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer app.Close()
	store := recordingStore(false)
	forwardOne(t, app.Listener.Addr().(*net.TCPAddr).Port, store, wire.Frame{
		T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/"}, "")
	if n := len(store.List()); n != 0 {
		t.Fatalf("store holds %d exchanges with inspection off", n)
	}
}

func TestARequestBodyReachesTheApplicationWithItsDeclaredLength(t *testing.T) {
	// The body arrives as a pipe, whose length net/http cannot know; without
	// the caller's Content-Length it is sent chunked, and an application that
	// does not read chunked request bodies sees none at all.
	seen := make(chan *http.Request, 1)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		seen <- r
	}))
	defer app.Close()
	forwardOne(t, app.Listener.Addr().(*net.TCPAddr).Port, recordingStore(false), wire.Frame{
		T: wire.TypeReq, SID: "s-1", Method: http.MethodPost, Path: "/upload",
		H: map[string][]string{"Content-Length": {"5"}, "Content-Type": {"text/plain"}},
	}, "hello")
	r := <-seen
	if r.ContentLength != 5 || len(r.TransferEncoding) != 0 {
		t.Fatalf("application saw Content-Length %d, Transfer-Encoding %q; want 5 and none", r.ContentLength, r.TransferEncoding)
	}
}

func TestAnApplicationThatIsDownIsRecordedAsUnavailable(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	store := recordingStore(true)
	resp := forwardOne(t, port, store, wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/"}, "")
	if resp.Status != http.StatusServiceUnavailable {
		t.Fatalf("caller got %d", resp.Status)
	}
	ex := onlyExchange(t, store)
	if ex.Outcome != inspect.OutcomeUnavailable || ex.Status != http.StatusServiceUnavailable || ex.Error == "" {
		t.Fatalf("exchange = %+v", ex)
	}
}

func TestAWebSocketConversationIsRecordedMessageByMessage(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		if _, err := http.ReadRequest(br); err != nil {
			return
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		// Read the caller's masked "hi", answer "hello", then close.
		buf := make([]byte, 8)
		_, _ = io.ReadFull(br, buf)
		_, _ = conn.Write([]byte{0x81, 0x05, 'h', 'e', 'l', 'l', 'o'})
		_, _ = conn.Write([]byte{0x88, 0x02, 0x03, 0xe8})
	}()

	store := recordingStore(true)
	clientFrame := []byte{0x81, 0x82, 1, 2, 3, 4, 'h' ^ 1, 'i' ^ 2}
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/ws",
			H: map[string][]string{"Upgrade": {"websocket"}, "Connection": {"Upgrade"}, "Sec-Websocket-Key": {"x"}}})
		if _, err := serverRead(t, c); err != nil { // the 101
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1", B: base64.StdEncoding.EncodeToString(clientFrame)})
		for {
			f, err := serverRead(t, c)
			if err != nil || f.End {
				return
			}
		}
	})
	_ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: ln.Addr().(*net.TCPAddr).Port}, RequestedPrefix: "demo", Inspect: store})
	<-s.done

	ex := onlyExchange(t, store)
	ws := ex.WebSocket
	if ex.Outcome != inspect.OutcomeUpgraded || ex.Status != http.StatusSwitchingProtocols || ws == nil {
		t.Fatalf("exchange = %+v", ex)
	}
	var texts []string
	for _, m := range ws.Messages {
		if m.Type == "text" {
			texts = append(texts, string(m.Data.Data))
		}
	}
	if strings.Join(texts, ",") != "hi,hello" || ws.CloseCode != 1000 {
		t.Fatalf("messages %q, close %d", texts, ws.CloseCode)
	}
}
