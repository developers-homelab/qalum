package inspect

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"time"
)

// ws.go reads a WebSocket conversation as it is relayed (RFC 6455), without
// taking part in it: the relay copies bytes, and a copy of each piece is fed
// here. Nothing that goes wrong here reaches the relay; a conversation that
// stops parsing stops being recorded, and the bytes keep flowing (CD-105).

// maxMessagesKept is how many messages one connection keeps; older ones are
// dropped and counted.
const maxMessagesKept = 1000

// deflateWindow is the LZ77 window permessage-deflate shares between messages
// when context takeover is in effect (RFC 7692 §7.1.1).
const deflateWindow = 32 << 10

// Upgraded records the 101 and starts reading the conversation that follows.
// protocol is the Upgrade header; extensions the response's
// Sec-WebSocket-Extensions, which says whether messages are compressed.
func (c *Capture) Upgraded(protocol, extensions string) {
	if c == nil {
		return
	}
	isWS := strings.EqualFold(strings.TrimSpace(protocol), "websocket")
	ws := &WebSocket{Protocol: strings.ToLower(strings.TrimSpace(protocol))}
	c.s.mu.Lock()
	c.r.ex.WebSocket = ws
	if isWS {
		deflate := strings.Contains(strings.ToLower(extensions), "permessage-deflate")
		c.wsIn = &wsParser{fromClient: true, deflate: deflate}
		c.wsOut = &wsParser{fromClient: false, deflate: deflate}
	}
	c.s.mu.Unlock()
}

// ClientBytes records bytes the caller sent after the upgrade.
func (c *Capture) ClientBytes(p []byte) { c.wsBytes(true, p) }

// ServerBytes records bytes the application sent after the upgrade.
func (c *Capture) ServerBytes(p []byte) { c.wsBytes(false, p) }

func (c *Capture) wsBytes(fromClient bool, p []byte) {
	if c == nil || len(p) == 0 {
		return
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	ws := c.r.ex.WebSocket
	if ws == nil {
		return
	}
	parser := c.wsOut
	if fromClient {
		ws.BytesIn += int64(len(p))
		parser = c.wsIn
	} else {
		ws.BytesOut += int64(len(p))
	}
	if parser == nil || ws.ParseError != "" {
		return
	}
	msgs, err := parser.feed(p, c.limit)
	for _, m := range msgs {
		c.keepMessageLocked(ws, m)
	}
	if err != nil {
		ws.ParseError = err.Error()
	}
}

// keepMessageLocked adds m, dropping the oldest messages past the count, or
// past half the store's byte budget, so one long conversation cannot push
// every other exchange out.
func (c *Capture) keepMessageLocked(ws *WebSocket, m Message) {
	if m.Type == "close" && ws.CloseCode == 0 && len(m.Data.Data) >= 2 {
		ws.CloseCode = int(binary.BigEndian.Uint16(m.Data.Data[:2]))
		ws.CloseReason = string(m.Data.Data[2:])
	}
	ws.Total++
	ws.Messages = append(ws.Messages, m)
	c.s.growLocked(c.r, int64(len(m.Data.Data)))
	budget := c.s.limits.MaxBytes / 2
	for len(ws.Messages) > 1 && (len(ws.Messages) > maxMessagesKept || c.wsBytesLocked(ws) > budget) {
		dropped := int64(len(ws.Messages[0].Data.Data))
		ws.Messages = ws.Messages[1:]
		ws.Dropped++
		if !c.r.evicted {
			c.r.size -= dropped
			c.s.bytes -= dropped
		}
	}
}

func (c *Capture) wsBytesLocked(ws *WebSocket) int64 {
	var n int64
	for _, m := range ws.Messages {
		n += int64(len(m.Data.Data))
	}
	return n
}

// wsParser reassembles one direction's frames into messages. It is fed the
// stream in whatever pieces the relay read it in, and keeps no more than the
// body limit of any one message.
type wsParser struct {
	fromClient bool
	deflate    bool

	hdr []byte // a frame header not yet complete

	// The frame being read.
	inFrame   bool
	fin       bool
	opcode    byte
	masked    bool
	mask      [4]byte
	remaining uint64
	offset    uint64 // payload bytes of this frame read so far

	// The data message being assembled from a frame and its continuations.
	msgType       string
	msgCompressed bool
	msg           Body
	msgStart      time.Time

	// The control frame being read: they cannot be fragmented, and may sit
	// between the frames of a data message.
	ctl Body

	window []byte
	broken bool // a compressed message was lost; later ones cannot be read
}

func (p *wsParser) feed(b []byte, limit int64) ([]Message, error) {
	var out []Message
	for len(b) > 0 {
		if !p.inFrame {
			need, err := p.headerLen()
			if err != nil {
				return out, err
			}
			take := need - len(p.hdr)
			if take > len(b) {
				p.hdr = append(p.hdr, b...)
				return out, nil
			}
			p.hdr = append(p.hdr, b[:take]...)
			b = b[take:]
			if full, _ := p.headerLen(); full > len(p.hdr) {
				continue // the length field said more header follows
			}
			if err := p.startFrame(); err != nil {
				return out, err
			}
			if p.remaining == 0 {
				if m, ok := p.endFrame(limit); ok {
					out = append(out, m)
				}
			}
			continue
		}
		n := uint64(len(b))
		if n > p.remaining {
			n = p.remaining
		}
		chunk := b[:n]
		b = b[n:]
		dst := &p.msg
		if p.opcode >= 0x8 {
			dst = &p.ctl
		}
		dst.Size += int64(n)
		room := limit - int64(len(dst.Data))
		if room > 0 {
			keep := chunk
			if int64(len(keep)) > room {
				keep = keep[:room]
				dst.Truncated = true
			}
			start := len(dst.Data)
			dst.Data = append(dst.Data, keep...)
			if p.masked {
				for i := range keep {
					dst.Data[start+i] ^= p.mask[(p.offset+uint64(i))%4]
				}
			}
		} else {
			dst.Truncated = true
		}
		p.offset += n
		p.remaining -= n
		if p.remaining == 0 {
			if m, ok := p.endFrame(limit); ok {
				out = append(out, m)
			}
		}
	}
	return out, nil
}

// headerLen is how long the frame header in p.hdr will be, given what of it
// has arrived.
func (p *wsParser) headerLen() (int, error) {
	if len(p.hdr) < 2 {
		return 2, nil
	}
	n := 2
	switch p.hdr[1] & 0x7f {
	case 126:
		n += 2
	case 127:
		n += 8
	}
	if p.hdr[1]&0x80 != 0 {
		n += 4
	}
	return n, nil
}

func (p *wsParser) startFrame() error {
	h := p.hdr
	p.hdr = p.hdr[:0]
	p.fin = h[0]&0x80 != 0
	rsv1 := h[0]&0x40 != 0
	p.opcode = h[0] & 0x0f
	p.masked = h[1]&0x80 != 0
	length := uint64(h[1] & 0x7f)
	i := 2
	switch length {
	case 126:
		length = uint64(binary.BigEndian.Uint16(h[2:4]))
		i = 4
	case 127:
		length = binary.BigEndian.Uint64(h[2:10])
		i = 10
	}
	if p.masked {
		copy(p.mask[:], h[i:i+4])
	}
	p.remaining, p.offset, p.inFrame = length, 0, true

	switch p.opcode {
	case 0x0: // continuation
		if p.msgType == "" {
			return fmt.Errorf("continuation frame with no message to continue")
		}
	case 0x1, 0x2:
		if p.msgType != "" {
			return fmt.Errorf("new message before the last one finished")
		}
		p.msgType = map[byte]string{0x1: "text", 0x2: "binary"}[p.opcode]
		p.msgCompressed = rsv1 && p.deflate
		p.msg = Body{}
		p.msgStart = time.Now()
	case 0x8, 0x9, 0xA:
		if !p.fin || length > 125 {
			return fmt.Errorf("malformed control frame")
		}
		p.ctl = Body{}
	default:
		return fmt.Errorf("unknown opcode %#x", p.opcode)
	}
	return nil
}

// endFrame closes the frame just read, returning the message it completed,
// if it completed one.
func (p *wsParser) endFrame(limit int64) (Message, bool) {
	p.inFrame = false
	if p.opcode >= 0x8 {
		t := map[byte]string{0x8: "close", 0x9: "ping", 0xA: "pong"}[p.opcode]
		return Message{At: time.Now(), FromClient: p.fromClient, Type: t, Data: p.ctl}, true
	}
	if !p.fin {
		return Message{}, false
	}
	m := Message{At: p.msgStart, FromClient: p.fromClient, Type: p.msgType, Data: p.msg,
		Compressed: p.msgCompressed}
	p.msgType = ""
	if m.Compressed {
		if data, ok := p.inflate(m.Data, limit); ok {
			m.Data = data
		} else {
			m.StillCompressed = true
		}
	}
	return m, true
}

// inflate decompresses one permessage-deflate message (RFC 7692 §7.2.2).
//
// With context takeover, a message may refer back into the ones before it,
// so the last 32 KiB of decompressed output is kept and handed to the next
// message as its dictionary. A message that was cut off breaks that chain:
// from there on, compressed messages are kept as they were sent.
func (p *wsParser) inflate(b Body, limit int64) (Body, bool) {
	if b.Truncated || p.broken {
		p.broken = true
		return b, false
	}
	src := append(append([]byte(nil), b.Data...), 0x00, 0x00, 0xff, 0xff, 0x01, 0x00, 0x00, 0xff, 0xff)
	r := flate.NewReaderDict(bytes.NewReader(src), p.window)
	defer r.Close()
	out, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		p.broken = true
		return b, false
	}
	res := Body{Data: out, Size: int64(len(out))}
	if int64(len(out)) > limit {
		res.Data, res.Truncated = out[:limit], true
		p.broken = true
		return res, true
	}
	p.window = append(p.window, out...)
	if len(p.window) > deflateWindow {
		p.window = append([]byte(nil), p.window[len(p.window)-deflateWindow:]...)
	}
	return res, true
}
