package edge

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpguts"

	"github.com/developers-homelab/qalum/internal/server/routing/wire"
)

func isUpgrade(r *http.Request) bool {
	if r.Header.Get("Upgrade") == "" {
		return false
	}
	for _, v := range r.Header.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
				return true
			}
		}
	}
	return false
}

func upgradeHeaders(r *http.Request, out http.Header) {
	for name, vs := range r.Header {
		lk := http.CanonicalHeaderKey(name)
		if lk == "Upgrade" || lk == "Connection" || strings.HasPrefix(lk, "Sec-Websocket-") {
			out[lk] = append([]string(nil), vs...)
		}
	}
}

func (d *DataPlane) serveUpgrade(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	mux wireMux,
	stream *wire.Stream,
	sid string,
	resp wire.Frame,
) bool {
	if resp.Status != http.StatusSwitchingProtocols {
		return false
	}

	rc := http.NewResponseController(w)
	conn, buf, err := rc.Hijack()
	if err != nil {
		d.logf(ctx, "hijack for upgrade", err)
		return false
	}
	defer conn.Close()

	h := w.Header().Clone()
	for k, vs := range callerHeader(resp, r.Host) {
		h[k] = vs
	}
	if err := writeUpgradeResponse(buf, resp.Status, h); err != nil {
		d.logf(ctx, "write upgrade response", err)
		return true
	}

	var once sync.Once
	done := make(chan struct{})
	stop := func() { once.Do(func() { close(done) }) }

	go func() {
		defer stop()
		chunk := make([]byte, wire.MaxBodyChunk)
		for {
			n, rerr := buf.Read(chunk)
			if n > 0 {
				if stream.Acquire(ctx, n) != nil {
					return
				}
				if serr := mux.Send(wire.Frame{
					T: wire.TypeBody, SID: sid, Data: chunk[:n],
				}); serr != nil {
					return
				}
			}
			if rerr != nil {
				_ = mux.Send(wire.Frame{T: wire.TypeBody, SID: sid, End: true})
				return
			}
		}
	}()

	go func() {
		defer stop()
		_ = copyWithWriteIdle(conn, stream.Body(), d.bodyIdle())
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}
	return true
}

func copyWithWriteIdle(conn net.Conn, src io.Reader, idle time.Duration) error {
	buf := make([]byte, wire.MaxBodyChunk)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if idle > 0 {
				_ = conn.SetWriteDeadline(time.Now().Add(idle))
			}
			if _, werr := conn.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return nil
			}
			return rerr
		}
	}
}

var headerNewlineToSpace = strings.NewReplacer("\n", " ", "\r", " ")

func writeUpgradeResponse(buf *bufio.ReadWriter, status int, h http.Header) error {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP/1.1 %d %s\r\n", status, http.StatusText(status))
	names := make([]string, 0, len(h))
	for k := range h {
		if httpguts.ValidHeaderFieldName(k) {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		for _, v := range h[k] {
			v = textproto.TrimString(headerNewlineToSpace.Replace(v))
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	b.WriteString("\r\n")
	if _, err := buf.WriteString(b.String()); err != nil {
		return err
	}
	return buf.Flush()
}
