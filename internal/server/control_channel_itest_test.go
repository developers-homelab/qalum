//go:build integration

package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

func goodControlOpts() ControlChannelOptions {
	cred := &identity.Credential{ID: "c1", PrincipalID: "p1"}
	return ControlChannelOptions{
		Auth:           &stubAuth{cred: cred},
		AllowedOrigins: []string{"https://control.example.com"},
		KeepaliveEvery: time.Second, // exercise a ping within the test window
		PongTimeout:    200 * time.Millisecond,
		MissedPongsMax: 3,
		ChannelMap:     identity.NewMemoryChannelMap(),
	}
}

func TestIntegrationControlChannelAuthedUpgradeSucceeds(t *testing.T) {
	// WS-001 + WS-007: an authenticated upgrade with no Origin succeeds.
	h := newControlChannelHandler(goodControlOpts())
	srv := httptest.NewServer(h)
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/connect"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer good"}},
	})
	if err != nil {
		t.Fatalf("dial good token: %v", err)
	}
	defer c.Close(websocket.StatusNormalClosure, "bye")
	// Connection established; allow the ping loop to fire briefly, then close.
	// We don't assert messages here (data plane is S2), only that the upgrade
	// completed without error.
}

func TestIntegrationControlChannelRejectsUnauth(t *testing.T) {
	// WS-002 at the protocol layer: a dial without a good token does NOT
	// upgrade; coder/websocket surfaces the HTTP status.
	h := newControlChannelHandler(goodControlOpts())
	srv := httptest.NewServer(h)
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/connect"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, err := websocket.Dial(ctx, url, nil) // no auth header
	if err == nil {
		t.Fatal("unauth dial succeeded — WS-002 broken")
	}
}

func TestIntegrationControlChannelRejectsForeignOrigin(t *testing.T) {
	// WS-006: an authed dial with a foreign Origin is rejected at the HTTP
	// layer (403), not upgraded.
	h := newControlChannelHandler(goodControlOpts())
	srv := httptest.NewServer(h)
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/connect"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer good"}, "Origin": {"https://evil.example.com"}},
	})
	if err == nil {
		t.Fatal("foreign origin dial succeeded — WS-006 broken")
	}
}

// readingWireLoop is the minimal WireHandler a read-limit test needs: the
// limit is only enforced while something is reading, so a channel with no
// frame loop never notices an oversized message.
type readingWireLoop struct {
	got  chan []byte
	fail chan error
}

func (l *readingWireLoop) Serve(ctx context.Context, conn *websocket.Conn, _ *identity.Credential, _ *slog.Logger) error {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			select {
			case l.fail <- err:
			default:
			}
			return err
		}
		select {
		case l.got <- data:
		default:
		}
	}
}

func TestControlChannelAcceptsAFullBodyFrame(t *testing.T) {
	// A body frame carries its payload base64-encoded inside a JSON envelope,
	// so a full MaxBodyChunk arrives ~4/3 larger than it left. Neither end set
	// a read limit, so both inherited the library's 32 KiB default and any
	// body over roughly 24 KiB produced an oversized frame -- which is not a
	// failed request but a StatusMessageTooBig close that takes every tunnel
	// on the channel with it.
	loop := &readingWireLoop{got: make(chan []byte, 1), fail: make(chan error, 1)}
	opts := goodControlOpts()
	opts.WireHandler = loop

	h := newControlChannelHandler(opts)
	srv := httptest.NewServer(h)
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/connect"
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer good"}},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close(websocket.StatusNormalClosure, "bye")
	c.SetReadLimit(protocol.MaxFrameBytes)

	frame := protocol.Frame{
		T:   protocol.TypeBody,
		SID: "s1",
		B:   protocol.EncodeBodyB64(bytes.Repeat([]byte("x"), protocol.MaxBodyChunk)),
	}
	encoded, err := protocol.Encode(frame)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(encoded) <= 32<<10 {
		t.Fatalf("encoded frame is %d bytes; the test no longer exceeds the old default limit", len(encoded))
	}
	if err := c.Write(ctx, websocket.MessageText, encoded); err != nil {
		t.Fatalf("write full-size frame: %v", err)
	}

	select {
	case got := <-loop.got:
		if len(got) != len(encoded) {
			t.Fatalf("server read %d bytes of a %d byte frame", len(got), len(encoded))
		}
	case err := <-loop.fail:
		t.Fatalf("server read failed on a full-size body frame: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("server never read the full-size body frame")
	}
}
