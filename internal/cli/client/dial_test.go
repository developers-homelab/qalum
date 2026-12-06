//go:build integration

package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

// dial_test.go drives DialAndRun against a scripted server so the registration
// handshake (HM-009), the refusal path (HM-013/CD-017), and request forwarding
// to the local upstream can be observed end to end.

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// scriptedServer accepts one Control Channel and hands the connection to fn.
type scriptedServer struct {
	url  string
	done chan struct{}
}

func newScriptedServer(t *testing.T, fn func(t *testing.T, c *websocket.Conn)) *scriptedServer {
	t.Helper()
	s := &scriptedServer{done: make(chan struct{})}
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		fn(t, c)
		once.Do(func() { close(s.done) })
	}))
	t.Cleanup(srv.Close)
	s.url = strings.TrimPrefix(srv.URL, "http://") // DialAndRun adds the scheme
	return s
}

func serverRead(t *testing.T, c *websocket.Conn) (wire.Frame, error) {
	f, _, err := serverReadMessage(t, c)
	return f, err
}

// serverReadMessage also says whether the frame came as a binary message.
func serverReadMessage(t *testing.T, c *websocket.Conn) (wire.Frame, bool, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	typ, b, err := c.Read(ctx)
	if err != nil {
		return wire.Frame{}, false, err
	}
	f, err := wire.Unmarshal(typ == websocket.MessageBinary, b)
	return f, typ == websocket.MessageBinary, err
}

// serverWrite writes f as a server of the given protocol version would; a
// test that never says one is a protocol 2 server, which sends JSON only.
func serverWrite(t *testing.T, c *websocket.Conn, f wire.Frame, version ...int) {
	t.Helper()
	v := 0
	if len(version) > 0 {
		v = version[0]
	}
	isBinary, b, err := wire.Marshal(f, v)
	if err != nil {
		t.Errorf("Marshal: %v", err)
		return
	}
	typ := websocket.MessageText
	if isBinary {
		typ = websocket.MessageBinary
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Write(ctx, typ, b); err != nil {
		t.Errorf("Write: %v", err)
	}
}

func runClient(t *testing.T, s *scriptedServer, opts ConnectOptions) error {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = discardLogger()
	}
	opts.ServerURL = "http://" + s.url
	if opts.Token == "" && opts.DeviceKey == nil {
		// AUTH-001: a connect presents one of the two credentials, and
		// DialAndRun refuses before dialling when it has neither. These tests
		// are about the register handshake, so they carry one.
		opts.Token = "pthk_test"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return DialAndRun(ctx, opts)
}

// --- URL normalisation ---

func TestDialRejectsAnEmptyServerURL(t *testing.T) {
	err := DialAndRun(context.Background(), ConnectOptions{Logger: discardLogger()})
	if err == nil {
		t.Fatal("DialAndRun accepted an empty server URL")
	}
}

func TestDialFailureIsReported(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := DialAndRun(ctx, ConnectOptions{
		ServerURL: "http://127.0.0.1:1/connect",
		Logger:    discardLogger(),
	})
	if err == nil {
		t.Fatal("DialAndRun succeeded against an unreachable server")
	}
}

// --- HM-009: the registration handshake ---

func TestRegisterFrameCarriesTheRequestAndAcceptance(t *testing.T) {
	// HM-009/HM-011: the prefix is a request, and whether a substitution is
	// acceptable is the client's to state.
	var got wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		f, err := serverRead(t, c)
		if err != nil {
			return
		}
		got = f
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: f.Prefix, Allocated: f.Prefix})
	})

	_ = runClient(t, s, ConnectOptions{
		Upstream:        Upstream{Port: 3000},
		RequestedPrefix: "demo",
		AcceptRandom:    true,
	})
	<-s.done

	if got.T != wire.TypeRegister {
		t.Fatalf("first frame = %q, want register", got.T)
	}
	if got.Prefix != "demo" {
		t.Errorf("requested prefix = %q, want demo", got.Prefix)
	}
	if !got.AcceptRandom {
		t.Error("acceptRandom = false; the client's acceptance was not carried (HM-011)")
	}
	if got.Mode != "ephemeral" {
		t.Errorf("mode = %q, want ephemeral", got.Mode)
	}
	if got.Proto != wire.ProtocolVersion {
		t.Errorf("proto = %d, want %d: the server refuses a client that does not say", got.Proto, wire.ProtocolVersion)
	}
}

// --- the wire protocol version ---

func TestAServerThatDoesNotSayItsProtocolIsRefused(t *testing.T) {
	// 0.4.0 and earlier send no proto and speak protocol 1, whose header
	// frames this build cannot read. Carrying on would bring the tunnel up
	// and break it on the first request, every time; the refusal has to come
	// here, and it has to say what to do.
	var closed websocket.CloseError
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		f, err := serverRead(t, c)
		if err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Prefix: f.Prefix, Allocated: f.Prefix})
		if _, err := serverRead(t, c); !errors.As(err, &closed) {
			t.Errorf("after the alloc the server read %v, want the client to close the channel", err)
		}
	})

	err := runClient(t, s, ConnectOptions{Upstream: Upstream{Port: 3000}, RequestedPrefix: "demo"})
	<-s.done

	if !errors.Is(err, ErrProtocolMismatch) {
		t.Fatalf("DialAndRun = %v, want ErrProtocolMismatch", err)
	}
	// CD-123: both versions, and which end to upgrade.
	for _, want := range []string{"server 1", "this CLI 2", "upgrade the server"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	if !wire.IsProtocolMismatch(closed.Reason) {
		t.Errorf("close reason = %q, want a protocol mismatch", closed.Reason)
	}
}

func TestTheRegisterFrameNamesTheRangeThisBuildSpeaks(t *testing.T) {
	// CD-123: Proto is the oldest version, which a server from before
	// negotiation checks alone; ProtoMax the newest.
	var got wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		f, err := serverRead(t, c)
		if err != nil {
			return
		}
		got = f
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Prefix: f.Prefix, Allocated: f.Prefix, Proto: wire.MinProtocolVersion})
		_ = c.Close(websocket.StatusNormalClosure, "")
	})
	_ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: 3000}, RequestedPrefix: "demo"})
	<-s.done
	if got.Proto != wire.MinProtocolVersion || got.ProtoMax != wire.MaxProtocolVersion {
		t.Fatalf("register proto %d-%d, want %d-%d", got.Proto, got.ProtoMax, wire.MinProtocolVersion, wire.MaxProtocolVersion)
	}
}

func TestAServerChoosingAVersionNewerThanThisBuildIsRefused(t *testing.T) {
	// A server cannot choose outside the client's range unless it does not
	// negotiate; whatever it says, a version this build does not speak is
	// refused, and the advice is to upgrade this end.
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		f, err := serverRead(t, c)
		if err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Prefix: f.Prefix, Allocated: f.Prefix, Proto: wire.MaxProtocolVersion + 1})
		_, _ = serverRead(t, c)
	})
	err := runClient(t, s, ConnectOptions{Upstream: Upstream{Port: 3000}, RequestedPrefix: "demo"})
	<-s.done
	if !errors.Is(err, ErrProtocolMismatch) || !strings.Contains(err.Error(), "upgrade this CLI") {
		t.Fatalf("DialAndRun = %v, want a mismatch telling to upgrade this CLI", err)
	}
}

func TestAServerRefusingThisProtocolIsReportedAsAMismatch(t *testing.T) {
	// A server on another protocol closes the channel before it allocates
	// anything. That is a decision, not a dropped connection: reported as one,
	// the daemon would retry it forever.
	reason := wire.ProtocolMismatchReason(wire.ProtocolVersion, wire.ProtocolVersion)
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		_ = c.Close(websocket.StatusPolicyViolation, reason)
	})

	err := runClient(t, s, ConnectOptions{Upstream: Upstream{Port: 3000}, RequestedPrefix: "demo"})
	<-s.done

	if !errors.Is(err, ErrProtocolMismatch) {
		t.Fatalf("DialAndRun = %v, want ErrProtocolMismatch", err)
	}
	if !strings.Contains(err.Error(), reason) {
		t.Errorf("error %q dropped the server's reason %q", err, reason)
	}
}

func TestDeclinedRandomFallbackIsCarried(t *testing.T) {
	var got wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		f, err := serverRead(t, c)
		if err != nil {
			return
		}
		got = f
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: f.Prefix, Allocated: f.Prefix})
	})

	_ = runClient(t, s, ConnectOptions{
		Upstream:        Upstream{Port: 3000},
		RequestedPrefix: "demo",
		AcceptRandom:    false,
	})
	<-s.done

	if got.AcceptRandom {
		t.Fatal("acceptRandom = true for a client that declined substitution (HM-011)")
	}
}

func TestPrefixRefusalIsTerminalAndUnelaborated(t *testing.T) {
	// CD-017: the client MUST NOT interpret or elaborate on an allocation
	// refusal; the server does not distinguish taken from reserved (HM-013).
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeErr, Reason: "prefix not available"})
	})

	err := runClient(t, s, ConnectOptions{
		Upstream:        Upstream{Port: 3000},
		RequestedPrefix: "demo",
	})
	if err == nil {
		t.Fatal("a refused prefix did not fail the connection")
	}
	for _, leak := range []string{"reserved", "taken", "in use", "policy"} {
		if strings.Contains(strings.ToLower(err.Error()), leak) {
			t.Errorf("error %q elaborates on the refusal (CD-017/HM-013)", err)
		}
	}
}

func TestARefusalStatingNoSubstituteIsReportedAsSuch(t *testing.T) {
	// HM-011: the server stated it makes no substitute. The client relays that
	// statement and nothing about the prefix (HM-013), and the error is still
	// a prefix refusal; a refusal without the statement is the plain one.
	for _, stated := range []bool{true, false} {
		s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
			if _, err := serverRead(t, c); err != nil {
				return
			}
			serverWrite(t, c, wire.Frame{T: wire.TypeErr, Reason: "prefix not available", NoSubstitute: stated})
		})
		err := runClient(t, s, ConnectOptions{
			Upstream:        Upstream{Port: 3000},
			RequestedPrefix: "demo",
			AcceptRandom:    true,
		})
		if !errors.Is(err, errPrefixRefused) {
			t.Fatalf("stated=%v: err = %v, want a prefix refusal", stated, err)
		}
		if got := errors.Is(err, ErrNoSubstitute); got != stated {
			t.Errorf("stated=%v: errors.Is(err, ErrNoSubstitute) = %v", stated, got)
		}
		for _, leak := range []string{"reserved", "taken", "in use", "policy"} {
			if strings.Contains(strings.ToLower(err.Error()), leak) {
				t.Errorf("error %q elaborates on the prefix (CD-017/HM-013)", err)
			}
		}
	}
}

func TestUnexpectedFirstServerFrameIsAProtocolError(t *testing.T) {
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1"})
	})

	err := runClient(t, s, ConnectOptions{Upstream: Upstream{Port: 3000}, RequestedPrefix: "demo"})
	if err == nil {
		t.Fatal("an unexpected frame was accepted as the allocation reply")
	}
}

func TestChannelCloseDuringHandshakeIsReported(t *testing.T) {
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		_, _ = serverRead(t, c)
		c.Close(websocket.StatusNormalClosure, "bye")
	})

	if err := runClient(t, s, ConnectOptions{Upstream: Upstream{Port: 3000}, RequestedPrefix: "demo"}); err == nil {
		t.Fatal("a channel closed during the handshake was not reported")
	}
}

// --- request forwarding ---

// upstreamEcho stands in for the user's local application.
func upstreamEcho(t *testing.T, handler http.HandlerFunc) int {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	port := 0
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		for _, ch := range addr[i+1:] {
			port = port*10 + int(ch-'0')
		}
	}
	return port
}

func TestBodiesCrossAsBinaryMessagesOnlyOnProtocolThree(t *testing.T) {
	// CD-124: against a server that chose protocol 3 the client reads body
	// chunks from binary messages and answers with them; against a 0.5.0/0.6.0
	// server, which chose protocol 2, every frame it sends is JSON text.
	for _, version := range []int{2, wire.ProtocolBinaryBodies} {
		t.Run(fmt.Sprintf("protocol %d", version), func(t *testing.T) {
			var uploaded []byte
			port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
				uploaded, _ = io.ReadAll(r.Body)
				_, _ = w.Write(append([]byte("got:"), uploaded...))
			})
			payload := []byte{0x00, 0xff, '"', '\n', 'x'}
			var bodies []wire.Frame
			var binaries []bool
			s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
				if _, err := serverRead(t, c); err != nil {
					return
				}
				serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: version, Prefix: "demo", Allocated: "demo"})
				serverWrite(t, c, wire.Frame{
					T: wire.TypeReq, SID: "s-1", Method: http.MethodPost, Path: "/",
					H: map[string][]string{"Content-Length": {fmt.Sprint(len(payload))}},
				}, version)
				serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1", Data: payload}, version)
				serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1", End: true}, version)
				if resp, isBinary, err := serverReadMessage(t, c); err != nil || resp.T != wire.TypeResp || isBinary {
					t.Errorf("resp = %+v, binary %v, %v; want JSON", resp, isBinary, err)
					return
				}
				for {
					f, isBinary, err := serverReadMessage(t, c)
					if err != nil || f.T != wire.TypeBody {
						t.Errorf("body = %+v, %v", f, err)
						return
					}
					bodies, binaries = append(bodies, f), append(binaries, isBinary)
					if f.End {
						return
					}
				}
			})
			_ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo"})
			<-s.done

			if !bytes.Equal(uploaded, payload) {
				t.Errorf("the application got %v, want %v", uploaded, payload)
			}
			var answer []byte
			for i, f := range bodies {
				answer = append(answer, f.Data...)
				if want := version >= wire.ProtocolBinaryBodies; binaries[i] != want {
					t.Errorf("body chunk %d binary = %v, want %v", i, binaries[i], want)
				}
			}
			if want := append([]byte("got:"), payload...); !bytes.Equal(answer, want) {
				t.Errorf("answer = %q, want %q", answer, want)
			}
		})
	}
}

func TestRequestIsForwardedToTheLocalUpstream(t *testing.T) {
	var gotPath, gotMethod, gotQuery, gotHeader string
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod, gotQuery = r.URL.Path, r.Method, r.URL.RawQuery
		gotHeader = r.Header.Get("X-Test")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("from upstream"))
	})

	var resp, body wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{
			T: wire.TypeReq, SID: "s-1", Method: http.MethodGet,
			Path: "/api/items", Query: "page=2",
			H: map[string][]string{"X-Test": {"value"}},
		})
		resp, _ = serverRead(t, c)
		body, _ = serverRead(t, c)
	})

	_ = runClient(t, s, ConnectOptions{
		Upstream:        Upstream{Port: port},
		RequestedPrefix: "demo",
	})
	<-s.done

	if gotMethod != http.MethodGet || gotPath != "/api/items" || gotQuery != "page=2" {
		t.Errorf("upstream saw %s %s?%s", gotMethod, gotPath, gotQuery)
	}
	if gotHeader != "value" {
		t.Errorf("forwarded header = %q, want value", gotHeader)
	}
	if resp.T != wire.TypeResp || resp.Status != 200 {
		t.Errorf("response frame = %+v", resp)
	}
	if body.T != wire.TypeBody {
		t.Fatalf("body frame = %+v", body)
	}
	if string(body.Data) != "from upstream" {
		t.Errorf("body = %q", body.Data)
	}
}

// --- repeated headers: every value, both directions ---

func TestEveryValueOfARepeatedRequestHeaderReachesTheUpstream(t *testing.T) {
	// The caller's second Cookie or Accept line is as much its request as the
	// first. Protocol 1 carried one string per name and the upstream saw
	// only the first line.
	var got http.Header
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
	})
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{
			T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/",
			H: map[string][]string{
				"Cookie": {"a=1", "b=2"},
				"Accept": {"text/html", "application/json"},
			},
		})
		_, _ = serverRead(t, c)
		_, _ = serverRead(t, c)
	})

	_ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo"})
	<-s.done

	for name, want := range map[string][]string{
		"Cookie": {"a=1", "b=2"},
		"Accept": {"text/html", "application/json"},
	} {
		if !slices.Equal(got.Values(name), want) {
			t.Errorf("upstream saw %s = %q, want %q in that order", name, got.Values(name), want)
		}
	}
}

func TestEveryValueOfARepeatedResponseHeaderGoesBackRewrittenOnItsOwn(t *testing.T) {
	// A login sets a session cookie and a CSRF cookie: two Set-Cookie lines
	// that cannot be joined. CD-003 drops a loopback Domain from each cookie
	// on its own -- here the second, which protocol 1 lost outright instead of
	// rewriting -- and leaves the others, and their order, alone. A comma
	// inside Expires must not split a cookie.
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "sessionid=S1; Path=/; HttpOnly")
		w.Header().Add("Set-Cookie", "pref=dark; Domain=localhost; Path=/")
		w.Header().Add("Set-Cookie", "csrftoken=C1; Expires=Wed, 21 Oct 2026 07:28:00 GMT; Path=/")
		w.Header().Add("Content-Security-Policy", "default-src 'self'")
		w.Header().Add("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Add("Vary", "Accept-Encoding")
		w.Header().Add("Vary", "Origin")
	})
	var resp wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{
			T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo",
			PublicHost: "demo.tunnel.example.com",
		})
		serverWrite(t, c, wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/"})
		resp, _ = serverRead(t, c)
		_, _ = serverRead(t, c)
	})

	_ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo"})
	<-s.done

	h := resp.Header()
	for name, want := range map[string][]string{
		"Set-Cookie": {
			"sessionid=S1; Path=/; HttpOnly",
			"pref=dark; Path=/",
			"csrftoken=C1; Expires=Wed, 21 Oct 2026 07:28:00 GMT; Path=/",
		},
		"Content-Security-Policy": {"default-src 'self'", "frame-ancestors 'none'"},
		"Vary":                    {"Accept-Encoding", "Origin"},
	} {
		if !slices.Equal(h.Values(name), want) {
			t.Errorf("%s = %q, want %q", name, h.Values(name), want)
		}
	}
}

func TestRequestBodyReachesTheLocalUpstream(t *testing.T) {
	// LIM-002 end to end: the server streams the public request body as body
	// frames, and the client must deliver them to the local application. A
	// POST that arrives with an empty body silently breaks every form and API
	// call through the tunnel.
	received := make(chan string, 1)
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		received <- string(b)
		w.WriteHeader(http.StatusOK)
	})

	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{
			T: wire.TypeReq, SID: "s-1", Method: http.MethodPost, Path: "/submit",
			H: map[string][]string{"Content-Type": {"text/plain"}},
		})
		serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1", Data: []byte("form-payload")})
		serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1", End: true})
		_, _ = serverRead(t, c)
		_, _ = serverRead(t, c)
	})

	go func() { _ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo"}) }()

	select {
	case got := <-received:
		if got != "form-payload" {
			t.Fatalf("upstream received %q, want form-payload (LIM-002)", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request body never reached the local upstream (LIM-002)")
	}
}

func TestAnAbortedRequestBodyIsNotDeliveredAsComplete(t *testing.T) {
	// The server sends an err frame when the public caller's body broke off or
	// ran past the configured limit (LIM-001). The client used to
	// ignore it, so the local application sat waiting for the rest of a body
	// that was never coming. It has to see the upload fail instead -- and not
	// as a shorter body that ended cleanly.
	type result struct {
		body string
		err  error
	}
	received := make(chan result, 1)
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		received <- result{string(b), err}
	})

	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{
			T: wire.TypeReq, SID: "s-1", Method: http.MethodPost, Path: "/upload",
			H: map[string][]string{"Content-Type": {"application/octet-stream"}},
		})
		serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1", Data: []byte("partial")})
		serverWrite(t, c, wire.Frame{T: wire.TypeErr, SID: "s-1"})
		_, _ = serverRead(t, c)
		_, _ = serverRead(t, c)
	})

	go func() { _ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo"}) }()

	select {
	case got := <-received:
		if got.err == nil {
			t.Fatalf("upstream read %q as a complete body; the upload broke off and it must see an error", got.body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the local upstream was left waiting for the rest of a body the server abandoned")
	}
}

func TestAnAbortDoesNotCutOffAResponseAlreadyUnderway(t *testing.T) {
	// An application may answer before it has read the body, and the caller
	// is then already receiving that answer when the body breaks off or runs
	// past the limit. On HTTP/1.1 a request body can only be failed by closing
	// the connection, which takes the response with it: measured, a 4 MiB
	// answer reached the caller as 1.1 MiB that ended cleanly.
	finish := make(chan struct{})
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		// Without full duplex net/http reads the body before sending the
		// headers, so nothing could answer early.
		rc := http.NewResponseController(w)
		_ = rc.EnableFullDuplex()
		_, _ = w.Write([]byte("first "))
		_ = rc.Flush()
		select {
		case <-finish:
		case <-time.After(3 * time.Second):
		}
		_, _ = w.Write([]byte("second"))
	})

	got := make(chan string, 1)
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{
			T: wire.TypeReq, SID: "s-1", Method: http.MethodPost, Path: "/early",
			H: map[string][]string{"Content-Type": {"application/octet-stream"}},
		})
		serverWrite(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1", Data: []byte("partial")})
		if f, err := serverRead(t, c); err != nil || f.T != wire.TypeResp {
			t.Errorf("first frame back = %+v, %v; want the response", f, err)
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeErr, SID: "s-1"})
		// Let the client act on the err frame before the rest of the answer
		// is written, as it does when the answer is long; a short one would
		// already be sitting in the client's buffer.
		time.Sleep(200 * time.Millisecond)
		close(finish)
		var body strings.Builder
		for {
			f, err := serverRead(t, c)
			if err != nil {
				break
			}
			body.Write(f.Data)
			if f.End {
				break
			}
		}
		got <- body.String()
	})

	go func() { _ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo"}) }()

	select {
	case b := <-got:
		if b != "first second" {
			t.Fatalf("response body = %q, want the whole of the answer already underway", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the response never finished")
	}
}

func TestABrokenResponseIsNotEndedCleanly(t *testing.T) {
	// The application declared 100 bytes and sent 7. Reporting that as the
	// end of the body let the server finish the caller's response normally,
	// so the caller took 7 bytes for the whole answer (ERR-006). The client
	// has to say the response broke off.
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("partial"))
	})

	var last wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/"})
		for {
			f, err := serverRead(t, c)
			if err != nil {
				return
			}
			last = f
			if f.T == wire.TypeErr || (f.T == wire.TypeBody && f.End) {
				return
			}
		}
	})

	_ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo"})
	<-s.done

	if last.T != wire.TypeErr {
		t.Fatalf("the last frame for a response that broke off was %+v, want an err frame", last)
	}
}

func TestACancelStopsTheRequestToTheApplication(t *testing.T) {
	// The server sends a cancel when it stops serving an exchange before the
	// response is complete -- cut off at the limit, given up on, its caller
	// gone. The client used to read the application's whole answer anyway and
	// push it through the tunnel to be dropped.
	stopped := make(chan time.Duration, 1)
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rc := http.NewResponseController(w)
		for i := 0; i < 100; i++ { // 5 seconds of answer
			if _, err := w.Write([]byte("chunk ")); err != nil {
				break
			}
			_ = rc.Flush()
			select {
			case <-r.Context().Done():
				stopped <- time.Since(start)
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
		stopped <- time.Since(start)
	})

	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/"})
		if f, err := serverRead(t, c); err != nil || f.T != wire.TypeResp {
			t.Errorf("first frame back = %+v, %v; want the response", f, err)
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeErr, SID: "s-1", Reason: wire.ReasonCancel})
		for {
			if _, err := serverRead(t, c); err != nil {
				return
			}
		}
	})

	go func() { _ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo"}) }()

	select {
	case d := <-stopped:
		if d > 2*time.Second {
			t.Fatalf("the application kept answering for %s after the server cancelled", d)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("the application's handler never finished")
	}
}

func TestAnUpstreamNothingListensOnIsAnswered503SayingTheServiceIsNotRunning(t *testing.T) {
	// The tunnel is up and the local service is not running yet: a blank 502
	// read as the tunnel being broken. The caller gets 503 and the reason,
	// without this machine's address (ERR-004).
	var resp, body wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/"})
		resp, _ = serverRead(t, c)
		body, _ = serverRead(t, c)
		_, _ = serverRead(t, c)
	})

	_ = runClient(t, s, ConnectOptions{
		Upstream:        Upstream{Port: 1}, // nothing listening
		RequestedPrefix: "demo",
	})
	<-s.done

	if resp.Status != http.StatusServiceUnavailable || resp.Header().Get("Retry-After") == "" {
		t.Fatalf("response = %d %v, want 503 with Retry-After", resp.Status, resp.H)
	}
	if string(body.Data) != unavailableBody || strings.Contains(string(body.Data), "127.0.0.1") {
		t.Fatalf("body = %q, want %q", body.Data, unavailableBody)
	}
}

func TestNonRequestFramesAreIgnoredAfterRegistration(t *testing.T) {
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	var resp wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		serverWrite(t, c, wire.Frame{T: wire.FrameType("future"), SID: "s-0"})
		serverWrite(t, c, wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/"})
		resp, _ = serverRead(t, c)
		_, _ = serverRead(t, c)
	})

	_ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: port}, RequestedPrefix: "demo"})
	<-s.done

	if resp.Status != http.StatusNoContent {
		t.Fatalf("status = %d; an unknown frame disrupted the channel", resp.Status)
	}
}

func TestMalformedServerFrameEndsTheLoop(t *testing.T) {
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.Write(ctx, websocket.MessageText, []byte("not a frame"))
	})

	err := runClient(t, s, ConnectOptions{Upstream: Upstream{Port: 3000}, RequestedPrefix: "demo"})
	if err == nil {
		t.Fatal("a malformed server frame did not end the forward loop")
	}
}

func TestContextCancellationStopsTheTunnel(t *testing.T) {
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "demo", Allocated: "demo"})
		time.Sleep(2 * time.Second)
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- DialAndRun(ctx, ConnectOptions{
			ServerURL:       "http://" + s.url,
			Token:           "pthk_test",
			Upstream:        Upstream{Port: 3000},
			RequestedPrefix: "demo",
			Logger:          discardLogger(),
		})
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("DialAndRun did not return after cancellation")
	}
}

func TestTunnelLearnsItsPublicHostFromTheAllocFrame(t *testing.T) {
	// CD-003: the client rewrites the application's loopback URLs to the
	// tunnel's public authority. It cannot derive that authority from the
	// control host it dialled, so the server states it in the alloc frame.
	// Without this the rewrite target is never set and every redirect the
	// application emits reaches the caller as a bare path.
	port := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://localhost:3000/dashboard")
		w.WriteHeader(http.StatusFound)
	})

	var resp wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{
			T: wire.TypeAlloc, Prefix: "demo", Allocated: "demo", Proto: wire.ProtocolVersion,
			PublicHost: "demo.tunnel.example.com",
		})
		serverWrite(t, c, wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodGet, Path: "/"})
		resp, _ = serverRead(t, c)
		_, _ = serverRead(t, c)
	})

	_ = runClient(t, s, ConnectOptions{
		Upstream:        Upstream{Port: port},
		RequestedPrefix: "demo",
	})
	<-s.done

	if got := resp.Header().Get("Location"); got != "https://demo.tunnel.example.com/dashboard" {
		t.Fatalf("Location = %q, want the public host from the alloc frame (CD-003)", got)
	}
}

// AUTH-001: a connect with no credential is refused here rather than dialled
// and rejected at the far end. The error names what to do about it, which a
// 401 from the server does not.
func TestDialWithNoCredentialIsRefusedBeforeDialling(t *testing.T) {
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		t.Error("a connect with no credential reached the server")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err := DialAndRun(ctx, ConnectOptions{
		ServerURL: "http://" + s.url,
		Upstream:  Upstream{Port: 3000},
		Logger:    discardLogger(),
	})
	if err == nil {
		t.Fatal("a connect with no credential was attempted")
	}
	if !strings.Contains(err.Error(), "qalum login") {
		t.Errorf("the error does not say what to do: %v", err)
	}
}
