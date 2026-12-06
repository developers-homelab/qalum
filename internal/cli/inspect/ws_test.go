package inspect

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"strings"
	"testing"
)

// frame builds one WebSocket frame (RFC 6455 §5.2).
func frame(fin bool, rsv1 bool, opcode byte, payload []byte, mask bool) []byte {
	var b bytes.Buffer
	first := opcode
	if fin {
		first |= 0x80
	}
	if rsv1 {
		first |= 0x40
	}
	b.WriteByte(first)
	maskBit := byte(0)
	if mask {
		maskBit = 0x80
	}
	switch n := len(payload); {
	case n < 126:
		b.WriteByte(maskBit | byte(n))
	case n < 1<<16:
		b.WriteByte(maskBit | 126)
		_ = binary.Write(&b, binary.BigEndian, uint16(n))
	default:
		b.WriteByte(maskBit | 127)
		_ = binary.Write(&b, binary.BigEndian, uint64(n))
	}
	if mask {
		key := []byte{0x12, 0x34, 0x56, 0x78}
		b.Write(key)
		for i, c := range payload {
			b.WriteByte(c ^ key[i%4])
		}
	} else {
		b.Write(payload)
	}
	return b.Bytes()
}

func wsCapture(t *testing.T, extensions string, limit int64) (*Store, *Capture) {
	t.Helper()
	s := newOn(Limits{MaxEntries: 10, MaxBytes: 64 << 20, BodyLimit: limit})
	c := s.Begin(Request{Method: "GET", Path: "/ws"})
	c.Response(101, map[string][]string{"Upgrade": {"websocket"}}, nil)
	c.Upgraded("websocket", extensions)
	return s, c
}

// feedInPieces hands b to f a few bytes at a time, the way a relay reads it.
func feedInPieces(f func([]byte), b []byte, size int) {
	for len(b) > 0 {
		n := size
		if n > len(b) {
			n = len(b)
		}
		f(b[:n])
		b = b[n:]
	}
}

func messages(t *testing.T, s *Store, c *Capture) *WebSocket {
	t.Helper()
	c.Finish(OutcomeUpgraded, "")
	ex, err := s.Get(c.ID())
	if err != nil {
		t.Fatal(err)
	}
	return ex.WebSocket
}

func TestTextAndBinaryMessagesAreReadInBothDirections(t *testing.T) {
	s, c := wsCapture(t, "", 1<<20)
	var in, out []byte
	in = append(in, frame(true, false, 0x1, []byte("hello"), true)...)
	in = append(in, frame(true, false, 0x2, []byte{0, 1, 2}, true)...)
	out = append(out, frame(true, false, 0x1, []byte(`{"ok":true}`), false)...)
	feedInPieces(c.ClientBytes, in, 3) // headers split across reads too
	feedInPieces(c.ServerBytes, out, 1)
	ws := messages(t, s, c)
	if ws.Total != 3 || len(ws.Messages) != 3 {
		t.Fatalf("total %d, kept %d, want 3", ws.Total, len(ws.Messages))
	}
	got := map[string]string{}
	for _, m := range ws.Messages {
		dir := "out"
		if m.FromClient {
			dir = "in"
		}
		got[dir+"-"+m.Type] = string(m.Data.Data)
	}
	if got["in-text"] != "hello" || got["in-binary"] != "\x00\x01\x02" || got["out-text"] != `{"ok":true}` {
		t.Fatalf("messages = %q", got)
	}
	if ws.BytesIn != int64(len(in)) || ws.BytesOut != int64(len(out)) {
		t.Fatalf("bytes in/out = %d/%d, want %d/%d", ws.BytesIn, ws.BytesOut, len(in), len(out))
	}
}

func TestAFragmentedMessageIsReassembledAroundAPing(t *testing.T) {
	s, c := wsCapture(t, "", 1<<20)
	var b []byte
	b = append(b, frame(false, false, 0x1, []byte("hel"), true)...)
	b = append(b, frame(true, false, 0x9, []byte("p"), true)...) // ping between fragments
	b = append(b, frame(false, false, 0x0, []byte("lo "), true)...)
	b = append(b, frame(true, false, 0x0, []byte("world"), true)...)
	c.ClientBytes(b)
	ws := messages(t, s, c)
	if len(ws.Messages) != 2 || ws.Messages[0].Type != "ping" || string(ws.Messages[1].Data.Data) != "hello world" {
		t.Fatalf("messages = %+v", ws.Messages)
	}
}

func TestTheCloseCodeIsRecorded(t *testing.T) {
	s, c := wsCapture(t, "", 1<<20)
	payload := append([]byte{0x03, 0xe8}, []byte("bye")...) // 1000
	c.ServerBytes(frame(true, false, 0x8, payload, false))
	ws := messages(t, s, c)
	if ws.CloseCode != 1000 || ws.CloseReason != "bye" {
		t.Fatalf("close = %d %q", ws.CloseCode, ws.CloseReason)
	}
}

func deflateMessages(msgs ...string) [][]byte {
	// One compressor across messages: context takeover, as browsers do it.
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.BestCompression)
	var out [][]byte
	for _, m := range msgs {
		buf.Reset()
		_, _ = w.Write([]byte(m))
		_ = w.Flush()
		b := append([]byte(nil), buf.Bytes()...)
		out = append(out, bytes.TrimSuffix(b, []byte{0x00, 0x00, 0xff, 0xff}))
	}
	return out
}

func TestCompressedMessagesAreDecompressedAcrossContextTakeover(t *testing.T) {
	s, c := wsCapture(t, "permessage-deflate; client_max_window_bits", 1<<20)
	text := strings.Repeat("the same words again and again ", 20)
	var b []byte
	for _, p := range deflateMessages(text, text, "short") {
		b = append(b, frame(true, true, 0x1, p, false)...)
	}
	c.ServerBytes(b)
	ws := messages(t, s, c)
	if len(ws.Messages) != 3 {
		t.Fatalf("got %d messages", len(ws.Messages))
	}
	for i, want := range []string{text, text, "short"} {
		m := ws.Messages[i]
		if !m.Compressed || m.StillCompressed || string(m.Data.Data) != want {
			t.Fatalf("message %d = compressed %v still %v %q", i, m.Compressed, m.StillCompressed, m.Data.Data)
		}
	}
}

func TestACutOffCompressedMessageStopsDecompressionButNotRecording(t *testing.T) {
	s, c := wsCapture(t, "permessage-deflate", 16)
	// Text that does not compress, so the compressed message itself is
	// longer than the 16 bytes kept and is cut off.
	var noisy strings.Builder
	x := uint32(7)
	for i := 0; i < 400; i++ {
		x = x*1103515245 + 12345
		noisy.WriteByte(byte('!' + (x>>16)%90))
	}
	parts := deflateMessages(noisy.String(), "next")
	var b []byte
	for _, p := range parts {
		b = append(b, frame(true, true, 0x1, p, false)...)
	}
	c.ServerBytes(b)
	ws := messages(t, s, c)
	if len(ws.Messages) != 2 {
		t.Fatalf("got %d messages, want 2", len(ws.Messages))
	}
	for i, m := range ws.Messages {
		if !m.StillCompressed {
			t.Fatalf("message %d claims to be decompressed after the chain broke", i)
		}
	}
}

func TestGarbageStopsRecordingAndSaysWhy(t *testing.T) {
	s, c := wsCapture(t, "", 1<<20)
	c.ClientBytes([]byte{0x83, 0x00}) // opcode 3 is reserved
	c.ClientBytes(frame(true, false, 0x1, []byte("later"), true))
	ws := messages(t, s, c)
	if ws.ParseError == "" || len(ws.Messages) != 0 {
		t.Fatalf("parse error %q, %d messages", ws.ParseError, len(ws.Messages))
	}
	if ws.BytesIn == 0 {
		t.Fatal("bytes stopped being counted with the parse")
	}
}

func TestAnUpgradeToSomethingElseIsOnlyCounted(t *testing.T) {
	s := newOn(DefaultLimits)
	c := s.Begin(Request{Method: "GET", Path: "/"})
	c.Upgraded("h2c", "")
	c.ClientBytes([]byte("PRI * HTTP/2.0"))
	c.Finish(OutcomeUpgraded, "")
	ex, _ := s.Get(c.ID())
	if ex.WebSocket.Protocol != "h2c" || ex.WebSocket.BytesIn != 14 || ex.WebSocket.Total != 0 {
		t.Fatalf("upgrade = %+v", ex.WebSocket)
	}
}

func TestALongConversationKeepsItsNewestMessages(t *testing.T) {
	s, c := wsCapture(t, "", 1<<20)
	for i := 0; i < maxMessagesKept+5; i++ {
		c.ServerBytes(frame(true, false, 0x1, []byte("m"), false))
	}
	ws := messages(t, s, c)
	if len(ws.Messages) != maxMessagesKept || ws.Dropped != 5 || ws.Total != maxMessagesKept+5 {
		t.Fatalf("kept %d dropped %d total %d", len(ws.Messages), ws.Dropped, ws.Total)
	}
}
