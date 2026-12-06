//go:build integration

package client

import (
	"net/http"
	"testing"

	"github.com/coder/websocket"
	wire "github.com/developers-homelab/qalum/pkg/protocol"
)

func TestAMovingUpstreamIsReadForEachRequest(t *testing.T) {
	// CD-098: one tunnel, one public address; the server behind it moves, and
	// while there is none, nothing is reached at all.
	hits := map[string]int{}
	first := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) { hits["first"]++ })
	second := upstreamEcho(t, func(w http.ResponseWriter, r *http.Request) { hits["second"]++ })
	moving := NewMovingUpstream(Upstream{Port: first})

	var statuses []int
	var paused wire.Frame
	s := newScriptedServer(t, func(t *testing.T, c *websocket.Conn) {
		if _, err := serverRead(t, c); err != nil {
			return
		}
		serverWrite(t, c, wire.Frame{T: wire.TypeAlloc, Proto: wire.ProtocolVersion, Prefix: "web", Allocated: "web"})
		ask := func(sid string) wire.Frame {
			serverWrite(t, c, wire.Frame{T: wire.TypeReq, SID: sid, Method: http.MethodGet, Path: "/"})
			resp, _ := serverRead(t, c)
			for {
				f, err := serverRead(t, c)
				if err != nil || f.End || f.T == wire.TypeErr {
					break
				}
				if sid == "paused" && len(f.Data) > 0 {
					paused = f
				}
			}
			statuses = append(statuses, resp.Status)
			return resp
		}
		ask("one")
		moving.Pause()
		ask("paused")
		moving.Move(Upstream{Port: second})
		ask("two")
	})
	_ = runClient(t, s, ConnectOptions{Upstream: Upstream{Port: first}, Moving: moving, RequestedPrefix: "web"})
	<-s.done

	if len(statuses) != 3 || statuses[0] != 200 || statuses[1] != http.StatusServiceUnavailable || statuses[2] != 200 {
		t.Fatalf("statuses = %v, want 200, 503, 200", statuses)
	}
	if hits["first"] != 1 || hits["second"] != 1 {
		t.Errorf("hits = %v, want one each: none while paused", hits)
	}
	if string(paused.Data) != unavailableBody {
		t.Errorf("paused body = %q", paused.Data)
	}
}
