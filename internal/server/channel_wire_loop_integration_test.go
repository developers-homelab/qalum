//go:build integration

package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/server/routing"
	"github.com/developers-homelab/qalum/internal/server/routing/wire"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// channel_wire_loop_test.go covers the prefix-registration exchange on a live
// Control Channel: the allocation is the server's to make and must be reported
// back (HM-009), refusals are uniform (HM-013), and closing the channel puts
// an ephemeral prefix into its grace period (HM-015).

type wireFixture struct {
	url      string
	prefixes *routing.PrefixAllocator
	channels *routing.ChannelMux
}

func newWireFixture(t *testing.T, randomFallback bool) *wireFixture {
	t.Helper()
	prefixes := routing.NewPrefixAllocator(
		func(p string) bool { return routing.IsReserved(p, routing.DefaultReservedLabels()) },
		time.Minute, randomFallback,
	)
	channels := routing.NewChannelMux()
	opts := controlOpts(func(o *ControlChannelOptions) {
		o.KeepaliveEvery = time.Hour
		o.WireHandler = NewChannelWireLoop(prefixes, channels, quietLogger())
	})
	srv := httptest.NewServer(newControlChannelHandler(opts))
	t.Cleanup(srv.Close)
	return &wireFixture{
		url:      "ws" + strings.TrimPrefix(srv.URL, "http") + "/connect",
		prefixes: prefixes,
		channels: channels,
	}
}

func dialWire(t *testing.T, f *wireFixture) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, f.url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer good"}},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return c
}

// sendFrame writes f as a client of the given protocol version would; a test
// that never says one is a protocol 2 client, which sends JSON only.
func sendFrame(t *testing.T, c *websocket.Conn, f wire.Frame, version ...int) {
	t.Helper()
	v := 0
	if len(version) > 0 {
		v = version[0]
	}
	isBinary, b, err := protocol.Marshal(f, v)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	typ := websocket.MessageText
	if isBinary {
		typ = websocket.MessageBinary
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Write(ctx, typ, b); err != nil {
		t.Fatalf("Write: %v", err)
	}
}

func readWireFrame(t *testing.T, c *websocket.Conn) (wire.Frame, error) {
	f, _, err := readWireMessage(t, c)
	return f, err
}

// readWireMessage also says whether the frame came as a binary message.
func readWireMessage(t *testing.T, c *websocket.Conn) (wire.Frame, bool, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	typ, b, err := c.Read(ctx)
	if err != nil {
		return wire.Frame{}, false, err
	}
	f, err := protocol.Unmarshal(typ == websocket.MessageBinary, b)
	return f, typ == websocket.MessageBinary, err
}

func TestRegisterAllocatesTheRequestedPrefix(t *testing.T) {
	f := newWireFixture(t, false)
	c := dialWire(t, f)
	defer c.CloseNow()

	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral"})
	got, err := readWireFrame(t, c)
	if err != nil {
		t.Fatalf("read alloc: %v", err)
	}
	if got.T != wire.TypeAlloc {
		t.Fatalf("frame type = %q, want alloc", got.T)
	}
	if got.Allocated != "demo" {
		t.Fatalf("allocated = %q, want demo", got.Allocated)
	}
	if got.Proto != protocol.ProtocolVersion {
		t.Fatalf("alloc proto = %d, want %d: the client refuses a server that does not say", got.Proto, protocol.ProtocolVersion)
	}
}

func TestTheServerAnswersWithTheNewestVersionBothSpeak(t *testing.T) {
	// CD-123: a client naming a range gets the newest version in both, and
	// the server's own newest so the client can see what upgrading would buy.
	for name, c := range map[string]struct {
		reg  wire.Frame
		want int
	}{
		"a client from before negotiation": {wire.Frame{Proto: 2}, 2},
		"a client of this build":           {wire.Frame{Proto: protocol.MinProtocolVersion, ProtoMax: protocol.MaxProtocolVersion}, protocol.MaxProtocolVersion},
		"a client that also speaks newer":  {wire.Frame{Proto: 2, ProtoMax: protocol.MaxProtocolVersion + 5}, protocol.MaxProtocolVersion},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWireFixture(t, false)
			conn := dialWire(t, f)
			defer conn.CloseNow()
			reg := c.reg
			reg.T, reg.Prefix, reg.Mode = wire.TypeRegister, "demo", "ephemeral"
			sendFrame(t, conn, reg)
			got, err := readWireFrame(t, conn)
			if err != nil {
				t.Fatal(err)
			}
			if got.T != wire.TypeAlloc || got.Proto != c.want || got.ProtoMax != protocol.MaxProtocolVersion {
				t.Fatalf("alloc = %+v, want proto %d and protoMax %d", got, c.want, protocol.MaxProtocolVersion)
			}
		})
	}
}

func TestAClientOnAnotherProtocolIsRefusedBeforeAnythingIsAllocated(t *testing.T) {
	// Let through, a client on another wire protocol comes up and then breaks
	// on the first request, because neither end can decode the other's
	// header block -- and a daemon that once connected reconnects to that
	// forever. The refusal is a close, never an err frame: protocol 1 reads an
	// err here as "prefix refused" and sends its user off to pick a new name.
	for name, proto := range map[string]int{
		"no proto (0.4.0 and earlier)": 0,
		"a newer protocol":             protocol.MaxProtocolVersion + 1,
	} {
		t.Run(name, func(t *testing.T) {
			f := newWireFixture(t, false)
			c := dialWire(t, f)
			defer c.CloseNow()

			sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: proto, Prefix: "demo", Mode: "ephemeral"})
			got, err := readWireFrame(t, c)
			var ce websocket.CloseError
			if !errors.As(err, &ce) {
				t.Fatalf("first read = %+v, %v; want the channel closed with no frame first", got, err)
			}
			if ce.Code != websocket.StatusPolicyViolation {
				t.Errorf("close code = %v, want StatusPolicyViolation", ce.Code)
			}
			if want := protocol.ProtocolMismatchReason(protocol.PeerProtocol(proto), protocol.PeerProtocol(proto)); ce.Reason != want {
				t.Errorf("close reason = %q, want %q", ce.Reason, want)
			}
			// Nothing was allocated: the name is still free for someone else.
			if _, err := f.prefixes.Allocate("other-cred", "p2", "demo", routing.PrefixEphemeral, false); err != nil {
				t.Errorf("demo was held for a refused client: %v", err)
			}
		})
	}
}

func TestAllocationReportsRequestedAlongsideAllocated(t *testing.T) {
	// HM-009: a prefix supplied by a Client is a request, not a claim. The
	// server MUST report the allocated prefix, and the client surfaces both.
	f := newWireFixture(t, true)
	// Take "demo" with another credential so the request is substituted.
	if _, err := f.prefixes.Allocate("other-cred", "p2", "demo", routing.PrefixEphemeral, false); err != nil {
		t.Fatalf("seed: %v", err)
	}

	c := dialWire(t, f)
	defer c.CloseNow()
	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral", AcceptRandom: true})

	got, err := readWireFrame(t, c)
	if err != nil {
		t.Fatalf("read alloc: %v", err)
	}
	if got.Prefix != "demo" {
		t.Errorf("requested = %q, want demo carried back (HM-009)", got.Prefix)
	}
	if got.Allocated == "demo" {
		t.Fatal("the taken prefix was allocated to a second credential")
	}
	if !strings.HasPrefix(got.Allocated, "demo-") {
		t.Fatalf("allocated = %q, want a demo-<random> substitution (HM-011)", got.Allocated)
	}
}

func TestEmptyPrefixRequestGetsAPurelyRandomPrefix(t *testing.T) {
	// HM-012: no semantic portion when the client requests nothing.
	f := newWireFixture(t, false)
	c := dialWire(t, f)
	defer c.CloseNow()

	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Mode: "ephemeral"})
	got, err := readWireFrame(t, c)
	if err != nil {
		t.Fatalf("read alloc: %v", err)
	}
	if got.Allocated == "" {
		t.Fatal("no prefix allocated for an empty request")
	}
	if strings.Contains(got.Allocated, "-") {
		t.Fatalf("allocated = %q, want a purely random label (HM-012)", got.Allocated)
	}
	if len(got.Allocated) != 8 {
		t.Fatalf("allocated = %q, want 8 Crockford base32 characters (SEC-004)", got.Allocated)
	}
}

func TestTakenPrefixIsRefusedWithoutFallback(t *testing.T) {
	// HM-011: substitution requires both server support and client acceptance.
	f := newWireFixture(t, false)
	if _, err := f.prefixes.Allocate("other-cred", "p2", "demo", routing.PrefixEphemeral, false); err != nil {
		t.Fatalf("seed: %v", err)
	}

	c := dialWire(t, f)
	defer c.CloseNow()
	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral", AcceptRandom: true})

	got, err := readWireFrame(t, c)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.T != wire.TypeErr {
		t.Fatalf("frame type = %q, want err", got.T)
	}
}

func TestDeclinedFallbackIsRefused(t *testing.T) {
	// HM-011: the Server MUST NOT substitute when the Client has declined.
	f := newWireFixture(t, true)
	if _, err := f.prefixes.Allocate("other-cred", "p2", "demo", routing.PrefixEphemeral, false); err != nil {
		t.Fatalf("seed: %v", err)
	}

	c := dialWire(t, f)
	defer c.CloseNow()
	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral", AcceptRandom: false})

	got, err := readWireFrame(t, c)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.T != wire.TypeErr {
		t.Fatalf("frame type = %q, want err; a declined client got a substitute", got.T)
	}
}

func TestARefusalTellsAClientThatAcceptedASubstituteThatNoneIsMade(t *testing.T) {
	// HM-011: on the wire, the refusal to a client that accepted a substitute
	// says this server makes none; HM-013: it says the same for a taken and a
	// reserved prefix, and a client that declined is not told.
	f := newWireFixture(t, false)
	if _, err := f.prefixes.Allocate("other-cred", "p2", "taken", routing.PrefixEphemeral, false); err != nil {
		t.Fatalf("seed: %v", err)
	}

	refusal := func(prefix string, accept bool) wire.Frame {
		t.Helper()
		c := dialWire(t, f)
		defer c.CloseNow()
		sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: prefix, Mode: "ephemeral", AcceptRandom: accept})
		got, err := readWireFrame(t, c)
		if err != nil {
			t.Fatalf("read for %q: %v", prefix, err)
		}
		if got.T != wire.TypeErr {
			t.Fatalf("%q was allocated; expected a refusal", prefix)
		}
		return got
	}
	taken, reserved := refusal("taken", true), refusal("www", true)
	if !taken.NoSubstitute {
		t.Fatalf("refusal to a client that accepted = %+v, want noSubstitute (HM-011)", taken)
	}
	if taken.Reason != reserved.Reason || taken.NoSubstitute != reserved.NoSubstitute {
		t.Fatalf("refusals differ: taken=%+v reserved=%+v (HM-013)", taken, reserved)
	}
	if declined := refusal("taken", false); declined.NoSubstitute {
		t.Fatalf("refusal to a client that declined = %+v, want no noSubstitute", declined)
	}
}

func TestRefusalsAreIndistinguishable(t *testing.T) {
	// HM-013: distinguishing taken from reserved from policy-refused turns
	// allocation refusals into a prefix enumeration oracle.
	f := newWireFixture(t, false)
	if _, err := f.prefixes.Allocate("other-cred", "p2", "taken", routing.PrefixEphemeral, false); err != nil {
		t.Fatalf("seed: %v", err)
	}

	reasons := map[string]string{}
	for _, prefix := range []string{"taken", "www"} { // taken vs reserved
		c := dialWire(t, f)
		sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: prefix, Mode: "ephemeral"})
		got, err := readWireFrame(t, c)
		if err != nil {
			t.Fatalf("read for %q: %v", prefix, err)
		}
		if got.T != wire.TypeErr {
			t.Fatalf("%q was allocated; expected a refusal", prefix)
		}
		reasons[prefix] = got.Reason
		c.CloseNow()
	}
	if reasons["taken"] != reasons["www"] {
		t.Fatalf("refusal reasons differ: taken=%q reserved=%q (HM-013)",
			reasons["taken"], reasons["www"])
	}
}

func TestClaimedPrefixIsNeverSubstituted(t *testing.T) {
	// HM-010: a claimed prefix is rejected on conflict, never substituted.
	f := newWireFixture(t, true)
	if _, err := f.prefixes.Allocate("other-cred", "p2", "demo", routing.PrefixClaimed, false); err != nil {
		t.Fatalf("seed: %v", err)
	}

	c := dialWire(t, f)
	defer c.CloseNow()
	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "claimed", AcceptRandom: true})

	got, err := readWireFrame(t, c)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.T != wire.TypeErr {
		t.Fatalf("a claimed prefix conflict produced %q; HM-010 requires rejection", got.T)
	}
}

func TestFirstFrameMustBeRegister(t *testing.T) {
	// The channel has no prefix until it registers; accepting data frames
	// first would route traffic nowhere.
	f := newWireFixture(t, false)
	c := dialWire(t, f)
	defer c.CloseNow()

	sendFrame(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1", Data: []byte("x")})
	got, err := readWireFrame(t, c)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.T != wire.TypeErr {
		t.Fatalf("frame type = %q, want err", got.T)
	}
	if !strings.Contains(got.Reason, "register") {
		t.Fatalf("reason = %q, want it to name the register requirement", got.Reason)
	}
}

func TestRegisteredPrefixBecomesServeable(t *testing.T) {
	f := newWireFixture(t, false)
	c := dialWire(t, f)
	defer c.CloseNow()

	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral"})
	if _, err := readWireFrame(t, c); err != nil {
		t.Fatalf("read alloc: %v", err)
	}

	live, exists := f.prefixes.Serveable("demo")
	if !exists {
		t.Fatal("the registered prefix is unknown to the allocator")
	}
	if !live {
		t.Fatal("the registered prefix has no live channel")
	}
	if f.channels.MuxFor("demo") == nil {
		t.Fatal("no mux registered for the allocated prefix")
	}
}

func TestDisconnectReleasesThePrefixIntoGrace(t *testing.T) {
	// HM-015: when a Control Channel closes the server retains its ephemeral
	// prefixes for the grace period. HM-017 then answers 503, not 404.
	f := newWireFixture(t, false)
	c := dialWire(t, f)

	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral"})
	if _, err := readWireFrame(t, c); err != nil {
		t.Fatalf("read alloc: %v", err)
	}
	c.CloseNow()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		live, exists := f.prefixes.Serveable("demo")
		if exists && !live {
			if f.channels.MuxFor("demo") != nil {
				t.Fatal("the mux was left registered after the channel closed")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the prefix was not moved into its grace period after disconnect (HM-015)")
}

func TestSameCredentialReclaimsThePrefixOnReconnect(t *testing.T) {
	// HM-016: during the grace period the prefix is reclaimable by the same
	// credential, so the URL already shared stays valid.
	f := newWireFixture(t, false)
	c := dialWire(t, f)
	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral"})
	if _, err := readWireFrame(t, c); err != nil {
		t.Fatalf("read alloc: %v", err)
	}
	c.CloseNow()

	// Wait for the release to land.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if live, exists := f.prefixes.Serveable("demo"); exists && !live {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	c2 := dialWire(t, f)
	defer c2.CloseNow()
	sendFrame(t, c2, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral"})
	got, err := readWireFrame(t, c2)
	if err != nil {
		t.Fatalf("read alloc on reconnect: %v", err)
	}
	if got.Allocated != "demo" {
		t.Fatalf("reconnect allocated %q, want demo reclaimed (HM-016)", got.Allocated)
	}
}

func TestResponseFramesAreDeliveredIntoTheMux(t *testing.T) {
	// Once registered, the client's resp/body frames must reach the data
	// plane's stream for that request.
	f := newWireFixture(t, false)
	c := dialWire(t, f)
	defer c.CloseNow()

	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral"})
	if _, err := readWireFrame(t, c); err != nil {
		t.Fatalf("read alloc: %v", err)
	}

	m := f.channels.MuxFor("demo")
	if m == nil {
		t.Fatal("no mux for the allocated prefix")
	}
	stream, err := m.OpenStream(context.Background(), "s-1")
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	sendFrame(t, c, wire.Frame{T: wire.TypeResp, SID: "s-1", Status: 200, H: map[string][]string{}})

	select {
	case resp := <-stream.Resp():
		if resp.Status != 200 {
			t.Fatalf("status = %d", resp.Status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the client's response frame never reached the mux")
	}
}

func TestBodiesCrossAsBinaryMessagesOnlyWhenBothEndsSpeakProtocolThree(t *testing.T) {
	// CD-124: a client of this build gets body chunks as binary messages and
	// may send them so; a 0.5.0/0.6.0 client, which knows only protocol 2,
	// still gets every frame as JSON text, because it cannot read anything else.
	for name, c := range map[string]struct {
		reg    wire.Frame
		binary bool
	}{
		"a client of this build":         {wire.Frame{Proto: protocol.MinProtocolVersion, ProtoMax: protocol.MaxProtocolVersion}, true},
		"a client that knows protocol 2": {wire.Frame{Proto: 2}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWireFixture(t, false)
			conn := dialWire(t, f)
			defer conn.CloseNow()
			reg := c.reg
			reg.T, reg.Prefix, reg.Mode = wire.TypeRegister, "demo", "ephemeral"
			sendFrame(t, conn, reg)
			alloc, err := readWireFrame(t, conn)
			if err != nil {
				t.Fatalf("read alloc: %v", err)
			}
			m := f.channels.MuxFor("demo")
			stream, err := m.OpenStream(context.Background(), "s-1")
			if err != nil {
				t.Fatalf("OpenStream: %v", err)
			}

			// Server → client: the req frame is JSON on every version, the body
			// chunk only on protocol 2.
			payload := []byte{0x00, 0xff, '"', '\n'}
			_ = m.Send(wire.Frame{T: wire.TypeReq, SID: "s-1", Method: http.MethodPost, Path: "/"})
			_ = m.Send(wire.Frame{T: wire.TypeBody, SID: "s-1", Data: payload, End: true})
			req, reqBinary, err := readWireMessage(t, conn)
			if err != nil || req.T != wire.TypeReq || reqBinary {
				t.Fatalf("req = %+v, binary %v, %v; want JSON", req, reqBinary, err)
			}
			body, bodyBinary, err := readWireMessage(t, conn)
			if err != nil || body.T != wire.TypeBody || !body.End || !bytes.Equal(body.Data, payload) {
				t.Fatalf("body = %+v, %v", body, err)
			}
			if bodyBinary != c.binary {
				t.Fatalf("body chunk binary = %v, want %v (alloc proto %d)", bodyBinary, c.binary, alloc.Proto)
			}

			// Client → server, at the version the server chose.
			sendFrame(t, conn, wire.Frame{T: wire.TypeResp, SID: "s-1", Status: 200, H: map[string][]string{}}, alloc.Proto)
			sendFrame(t, conn, wire.Frame{T: wire.TypeBody, SID: "s-1", Data: []byte("answer")}, alloc.Proto)
			sendFrame(t, conn, wire.Frame{T: wire.TypeBody, SID: "s-1", End: true}, alloc.Proto)
			select {
			case resp := <-stream.Resp():
				if resp.Status != 200 {
					t.Fatalf("status = %d", resp.Status)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the response frame never reached the mux")
			}
			got, err := io.ReadAll(stream.Body())
			if err != nil || string(got) != "answer" {
				t.Fatalf("response body = %q, %v", got, err)
			}
		})
	}
}

func TestAResponseHalfwayThroughFailsWhenTheChannelDrops(t *testing.T) {
	// Nothing closed the streams of a channel that went away, so a caller
	// halfway through a response was left waiting on it forever. It has to
	// end as a broken response (ERR-006) -- after what had already arrived.
	f := newWireFixture(t, false)
	c := dialWire(t, f)

	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral"})
	if _, err := readWireFrame(t, c); err != nil {
		t.Fatalf("read alloc: %v", err)
	}
	stream, err := f.channels.MuxFor("demo").OpenStream(context.Background(), "s-1")
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	sendFrame(t, c, wire.Frame{T: wire.TypeResp, SID: "s-1", Status: 200, H: map[string][]string{}})
	sendFrame(t, c, wire.Frame{T: wire.TypeBody, SID: "s-1", Data: []byte("partial")})
	c.CloseNow()

	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(stream.Body())
		got <- result{string(b), err}
	}()
	select {
	case r := <-got:
		if r.body != "partial" {
			t.Errorf("body = %q, want what arrived before the drop", r.body)
		}
		if r.err == nil {
			t.Fatal("a response cut off by the channel dropping ended cleanly")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a response halfway through was left waiting after its channel dropped")
	}
}

func TestUnknownFramesAreIgnored(t *testing.T) {
	// Forward compatibility: an unrecognised frame must not tear the channel
	// down.
	f := newWireFixture(t, false)
	c := dialWire(t, f)
	defer c.CloseNow()

	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral"})
	if _, err := readWireFrame(t, c); err != nil {
		t.Fatalf("read alloc: %v", err)
	}
	sendFrame(t, c, wire.Frame{T: wire.FrameType("future"), SID: "s-1"})

	// The channel stays up: a subsequent frame still routes.
	m := f.channels.MuxFor("demo")
	stream, err := m.OpenStream(context.Background(), "s-2")
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	sendFrame(t, c, wire.Frame{T: wire.TypeResp, SID: "s-2", Status: 204, H: map[string][]string{}})
	select {
	case resp := <-stream.Resp():
		if resp.Status != 204 {
			t.Fatalf("status = %d", resp.Status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the channel stopped routing after an unknown frame")
	}
}

func TestWSChannelCloseUsesADistinguishableStatus(t *testing.T) {
	// ID-035: the close code must let the client tell revocation from a
	// transport fault.
	f := newWireFixture(t, false)
	c := dialWire(t, f)
	defer c.CloseNow()

	sendFrame(t, c, wire.Frame{T: wire.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: "demo", Mode: "ephemeral"})
	if _, err := readWireFrame(t, c); err != nil {
		t.Fatalf("read alloc: %v", err)
	}

	ch := f.prefixes.ChannelFor("demo")
	if ch == nil {
		t.Fatal("no channel attached to the prefix")
	}
	if got := ch.CredentialID(); got != "c1" {
		t.Fatalf("CredentialID = %q, want c1", got)
	}
	ch.Close(identity.CloseReasonRevoked)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, err := c.Read(ctx)
	if err == nil {
		t.Fatal("the channel stayed open after Close")
	}
	if status := websocket.CloseStatus(err); status == -1 {
		t.Fatalf("close was not a protocol close: %v", err)
	}
}

func TestNoopWireLoopBlocksUntilContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- noopWireLoop{}.Serve(ctx, nil, nil, nil) }()
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("noopWireLoop did not return after cancellation")
	}
}
