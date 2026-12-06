// Package protocol is the QALUM wire surface shared between the client and
// the server. CD-070 makes it the only cross-binary package: CD-071 keeps the
// client binary free of the server implementation, and the two ends still have
// to agree on the frames they exchange, so the frames live here rather than
// under either side's internal tree.
//
// Frame shape: JSON text frames, except that from protocol 3 on a body chunk
// is a binary message (Marshal, CD-124):
//
//	handshake:
//	  client→server {"t":"register","prefix":"demo","proto":2,...}
//	  server→client {"t":"alloc","allocated":"demo","proto":2,...}
//	server→client request:
//	  {"t":"req","sid":"<id>","method":"GET","path":"/","query":"","h":{"Accept":["text/html"]}}
//	  {"t":"body","sid":"<id>","b":"<base64>","end":true}      (zero or more;
//	                             a binary message from protocol 3, Marshal)
//	  {"t":"err","sid":"<id>"}   in place of the end: the body broke off or
//	                             exceeded the limit; the client fails it
//	  {"t":"err","sid":"<id>","reason":"cancel"}
//	                             at any point: the server stopped serving the
//	                             exchange; the client drops the request
//	client→server response:
//	  {"t":"resp","sid":"<id>","status":200,"h":{"Set-Cookie":["a=1","b=2"]}}
//	  {"t":"body","sid":"<id>","b":"<base64>","end":true}      (zero or more;
//	                             a binary message from protocol 3, Marshal)
//	control:
//	  {"t":"err","sid":"<id>","code":502,"reason":"upstream refused"}
//	  {"t":"window","sid":"<id>","n":1048576}   either way, protocol 3: credit
//	                             for n more body bytes on the stream (CD-125)
//
// Streams are identified by a server-assigned sid. On protocol 2 bodies are
// base64 in JSON; protocol 3 sends them as binary messages, and the two ends
// pick the version on the handshake (CD-123). Both are this package's: the
// rest of the code reads and writes Frame.Data.
//
// NOTE: this minimal wire is a v0.1 internal decision because the edge-proxy
// specification (§1.2) puts the tunnel wire protocol out of scope, deferring
// it to a later document. Revisit when that document lands.
package protocol

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"

	"golang.org/x/net/idna"
)

// Body chunking and the Control Channel read limit are one decision, so they
// live together.
//
// A body frame carries its payload base64-encoded inside a JSON envelope, which
// inflates it by 4/3. Neither end used to set a read limit, so both inherited
// the websocket library's 32 KiB default -- while the sender chunked at 32 KiB
// raw, i.e. ~43.7 KB encoded. Any request or response body over roughly 24 KiB
// therefore produced an oversized frame, and an oversized frame is not a failed
// request: the peer closes with StatusMessageTooBig and every tunnel on that
// Control Channel dies with it.
const (
	// MaxBodyChunk is the largest raw payload a single body frame carries.
	MaxBodyChunk = 32 << 10

	// MaxFrameBytes is the read limit both ends MUST set. It has to clear the
	// largest frame either end can legitimately send: a body frame is
	// MaxBodyChunk expanded by base64, and a req frame carries the request's
	// headers, which the server bounds at 64 KiB before JSON escaping. 256 KiB
	// clears both with room to spare while still bounding per-frame memory.
	MaxFrameBytes = 256 << 10
)

// FrameType enumerates the wire frame kinds.
type FrameType string

const (
	TypeReq      FrameType = "req"
	TypeResp     FrameType = "resp"
	TypeBody     FrameType = "body"
	TypeErr      FrameType = "err"
	TypeRegister FrameType = "register" // C3: client → server prefix-request
	TypeAlloc    FrameType = "alloc"    // C3: server → client allocated-prefix
	// TypeWindow returns flow-control credit for one stream (CD-125): the
	// receiver has passed on Window more bytes of its body, and the sender
	// may send that many more. Protocol 3 only.
	TypeWindow FrameType = "window"
)

// ReasonCancel on a server→client err frame means the server has stopped
// serving the exchange before its response was complete -- cut off at the
// limit, given up on, its caller gone -- and the client should stop it too
// rather than forward the rest of the application's answer to be dropped. An
// err frame without it is about the request body only.
const ReasonCancel = "cancel"

// Frame is one wire message.
type Frame struct {
	T      FrameType `json:"t"`
	SID    string    `json:"sid"`
	Method string    `json:"method,omitempty"`
	Path   string    `json:"path,omitempty"`
	Query  string    `json:"query,omitempty"`
	Status int       `json:"status,omitempty"`
	// H is the header block of a req or resp frame, every value of every
	// field in the order it arrived. HTTP repeats a field for good reason --
	// two cookies are two Set-Cookie lines and cannot be joined -- and protocol
	// 1 carried one string per name, so every value after the first was lost
	// in both directions. Read it with Header, which canonicalises the names.
	H map[string][]string `json:"h,omitempty"`
	B string              `json:"b,omitempty"` // base64 body chunk (protocol 2)
	// Data is a body chunk in memory, however it crossed the wire: as base64
	// in B on protocol 2, as the payload of a binary message on protocol 3
	// (CD-124). Marshal and Unmarshal move it between the two, so a caller of
	// those reads and writes Data and never B.
	Data         []byte `json:"-"`
	End          bool   `json:"end,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Prefix       string `json:"prefix,omitempty"`
	Allocated    string `json:"allocated,omitempty"`
	Mode         string `json:"mode,omitempty"` // ephemeral|claimed
	AcceptRandom bool   `json:"acceptRandom,omitempty"`
	// Proto is a wire protocol version, carried on the register and alloc
	// frames. On register it is the oldest version the client speaks -- the
	// one every server it can talk to understands -- and on alloc the version
	// the server chose. A build that predates the field sends nothing, which
	// reads as 0 and means protocol 1 (PeerProtocol).
	Proto int `json:"proto,omitempty"`
	// ProtoMax is the newest version the sender speaks (CD-123): with Proto
	// on register it is the client's range, and the server picks the newest
	// version in both ranges. A build that predates it sends none, and its
	// range is Proto alone; a build that predates it also never reads it, so
	// sending it costs an older peer nothing.
	ProtoMax int `json:"protoMax,omitempty"`
	// Window is the credit a window frame returns, in body bytes (CD-125).
	Window int64 `json:"n,omitempty"`
	// PublicHost is set on an alloc frame: the authority the tunnel is
	// reachable at. The client needs it for CD-003 response rewriting, which
	// it cannot derive from the control host alone.
	PublicHost string `json:"publicHost,omitempty"`
	// NoSubstitute is set on the err frame that refuses a register frame
	// carrying AcceptRandom, when the server has random fallback disabled
	// (HM-011): accepting a substitute has no effect on this server. It is a
	// setting of the server, the same for every prefix, so it tells the client
	// nothing about the prefix it asked for (HM-013).
	NoSubstitute bool `json:"noSubstitute,omitempty"`
}

// Encode marshals a frame to JSON text, as it is: a body chunk is whatever
// is in B. Marshal is the call that also handles Data.
func Encode(f Frame) ([]byte, error) {
	return json.Marshal(f)
}

// Decode unmarshals a JSON text frame, as it is: a body chunk stays in B.
// Unmarshal is the call that also fills Data.
func Decode(b []byte) (Frame, error) {
	var f Frame
	err := json.Unmarshal(b, &f)
	return f, err
}

// ProtocolBinaryBodies is the first version that sends body chunks as binary
// messages (CD-124). Every other frame is JSON text on every version.
const ProtocolBinaryBodies = 3

// Flow control (CD-125, LIM-003). From protocol 3 each stream has a window in
// each direction: a sender may have at most StreamWindow body bytes that the
// receiver has not yet passed on, and waits for window frames when it has
// used them up -- that stream waits, not the channel. The receiver returns
// credit once it has passed on WindowGrant bytes, so a stream that keeps up
// is never held back for long. Protocol 2 has none of this.
const (
	ProtocolFlowControl = 3
	StreamWindow        = 4 << 20
	WindowGrant         = 1 << 20
)

// binaryBody tags a binary message as a body chunk; the tag leaves room for
// other binary messages a later version may add.
const binaryBody byte = 0x01

// A binary body message:
//
//	byte 0      binaryBody
//	byte 1      flags: 0x01 is End
//	bytes 2..3  the length of the stream id, big-endian
//	the stream id
//	the body bytes, as they are
//
// Four bytes of header in place of the JSON envelope, and no base64: the body
// crosses the wire at its own size, and neither end scans or transcodes it.
const binaryHeader = 4

// Marshal turns f into one WebSocket message for a channel speaking version:
// a body chunk is a binary message from ProtocolBinaryBodies on, and
// everything else is JSON text. A body chunk is read from Data, and goes in B
// as base64 below ProtocolBinaryBodies.
func Marshal(f Frame, version int) (isBinary bool, msg []byte, err error) {
	if f.T != TypeBody || version < ProtocolBinaryBodies {
		if f.T == TypeBody && len(f.Data) > 0 {
			f.B = EncodeBodyB64(f.Data)
		}
		msg, err = Encode(f)
		return false, msg, err
	}
	if len(f.SID) > 0xFFFF {
		return false, nil, errors.New("protocol: stream id too long for a binary body message")
	}
	msg = make([]byte, binaryHeader+len(f.SID)+len(f.Data))
	msg[0] = binaryBody
	if f.End {
		msg[1] = 0x01
	}
	binary.BigEndian.PutUint16(msg[2:4], uint16(len(f.SID)))
	copy(msg[binaryHeader:], f.SID)
	copy(msg[binaryHeader+len(f.SID):], f.Data)
	return true, msg, nil
}

// Unmarshal reads one WebSocket message: a binary body message, or a JSON
// text frame. A body chunk comes back in Data, however it crossed the wire,
// so a reader never has to know which protocol carried it.
//
// A JSON body chunk whose B does not decode is that body breaking off, and
// reads as an err frame for its stream: the exchange fails (ERR-006) and the
// channel, with every other exchange on it, carries on.
func Unmarshal(isBinary bool, msg []byte) (Frame, error) {
	if !isBinary {
		f, err := Decode(msg)
		if err != nil || f.T != TypeBody || f.B == "" {
			return f, err
		}
		d, err := DecodeBodyB64(f.B)
		if err != nil {
			return Frame{T: TypeErr, SID: f.SID}, nil
		}
		f.Data, f.B = d, ""
		return f, nil
	}
	if len(msg) < binaryHeader || msg[0] != binaryBody {
		return Frame{}, errors.New("protocol: a binary message that is not a body chunk")
	}
	n := int(binary.BigEndian.Uint16(msg[2:4]))
	if len(msg) < binaryHeader+n {
		return Frame{}, errors.New("protocol: a binary body message shorter than its stream id")
	}
	return Frame{
		T:    TypeBody,
		SID:  string(msg[binaryHeader : binaryHeader+n]),
		End:  msg[1]&0x01 != 0,
		Data: msg[binaryHeader+n:],
	}, nil
}

// Header returns a frame's header block as an http.Header.
//
// The names are canonicalised on the way in, because the peer is another
// binary: a field it sent as "set-cookie" must still be found, and filtered, as
// Set-Cookie. Names are taken in sorted order so that two spellings of one name
// merge the same way every time. The result is a copy; changing it does not
// change the frame.
func (f Frame) Header() http.Header {
	h := http.Header{}
	names := make([]string, 0, len(f.H))
	for k := range f.H {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		for _, v := range f.H[k] {
			h.Add(k, v)
		}
	}
	return h
}

// HeaderFields copies h into the shape the H field carries. Names without a
// value are left out: an empty field line is not something either end sends.
func HeaderFields(h http.Header) map[string][]string {
	out := make(map[string][]string, len(h))
	for k, vs := range h {
		if len(vs) == 0 {
			continue
		}
		out[k] = append([]string(nil), vs...)
	}
	return out
}

// EncodeBodyB64 base64-encodes a body chunk for the B field.
func EncodeBodyB64(p []byte) string { return base64.StdEncoding.EncodeToString(p) }

// DecodeBodyB64 decodes a B field back to bytes.
func DecodeBodyB64(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) }

// BodyLen reports how many bytes a base64 body payload carries, without
// decoding it.
func BodyLen(b64 string) int {
	n := len(b64)
	if n == 0 {
		return 0
	}
	pad := 0
	if b64[n-1] == '=' {
		pad++
		if n > 1 && b64[n-2] == '=' {
			pad++
		}
	}
	return n/4*3 - pad
}

// Control Channel close reasons (ID-035, CN-054).
//
// The server sends one of these as the WebSocket close reason, and the client
// decides from it whether the failure is terminal or worth retrying. That makes
// the strings protocol rather than implementation detail, so they live here --
// the one package CD-071 lets both binaries import -- instead of being spelled
// separately on each side and drifting.
const (
	// CloseReasonRevoked: the credential was revoked or its principal
	// suspended. Terminal; retrying with the same credential cannot work.
	CloseReasonRevoked = "revoked"
	// CloseReasonShutdown: the server is draining (SC-005). Retryable once it
	// is back.
	CloseReasonShutdown = "shutdown"
	// CloseReasonError: an unexpected transport fault.
	CloseReasonError = "error"
	// CloseReasonClosedByOwner: a human closed this tunnel from the console
	// (CN-054). Terminal, and distinguishable from revocation because the
	// credential is still perfectly valid -- reporting it as revoked would tell
	// the user their credential is dead when it is not, and reporting it as a
	// transport error would have the daemon reconnect within seconds and make
	// the console button look broken.
	CloseReasonClosedByOwner = "closed_by_owner"
	// CloseReasonProtocolMismatch begins the close reason of a channel whose
	// two ends speak different wire protocols. Terminal: no retry makes them
	// agree. The rest of the reason is a sentence for a person, because a build
	// that predates this constant can only print the reason, not classify it
	// (ProtocolMismatchReason).
	CloseReasonProtocolMismatch = "protocol mismatch"
)

// The wire protocol versions (CD-123):
//
//	1  every release up to 0.4.0: one string per header name
//	2  0.5.0 on: every value of a repeated header (Frame.H), and Proto
//	   itself; 0.7.0 adds ProtoMax, which changes nothing a version-2 peer
//	   reads
//	3  0.7.0 on: body chunks as binary messages (Marshal), everything else
//	   as on 2
//
// A build speaks MinProtocolVersion through MaxProtocolVersion. The client
// names its range on register (Proto, ProtoMax), the server picks the newest
// version both speak and says it on alloc, and a pair with nothing in common
// is refused on the handshake rather than left to fail on the first request:
// a channel that comes up and then breaks on every request looks like a
// tunnel that works, and a daemon that once connected keeps reconnecting.
//
// Support: a release speaks every version the previous minor release did, so
// either end can be upgraded first. MinProtocolVersion is raised only in a
// minor release whose CHANGELOG said so the release before.
const (
	MinProtocolVersion = 2
	MaxProtocolVersion = 3
)

// ProtocolVersion is what a register frame names in Proto: the oldest version
// this build speaks, which is what a server from before negotiation checks.
const ProtocolVersion = MinProtocolVersion

// PeerProtocol reads the Proto a peer sent. A build that predates the field
// sends none, and that build speaks protocol 1.
func PeerProtocol(sent int) int {
	if sent == 0 {
		return 1
	}
	return sent
}

// PeerRange is the range a register frame names: Proto through ProtoMax, or
// Proto alone from a build that predates ProtoMax.
func PeerRange(f Frame) (min, max int) {
	min = PeerProtocol(f.Proto)
	max = min
	if f.ProtoMax > max {
		max = f.ProtoMax
	}
	return min, max
}

// Negotiate picks the newest version both ranges hold.
func Negotiate(aMin, aMax, bMin, bMax int) (int, bool) {
	v := aMax
	if bMax < v {
		v = bMax
	}
	floor := aMin
	if bMin > floor {
		floor = bMin
	}
	return v, v >= floor
}

func versionRange(min, max int) string {
	if min == max {
		return fmt.Sprint(min)
	}
	return fmt.Sprintf("%d-%d", min, max)
}

// ProtocolMismatchReason is the close reason a server sends to a client whose
// range, min through max, has nothing in common with its own. It names both
// ranges and which end to upgrade -- the one whose newest version is older
// than the other's oldest -- and stays inside the 123 bytes a WebSocket close
// reason may carry.
func ProtocolMismatchReason(min, max int) string {
	upgrade := "the CLI"
	if min > MaxProtocolVersion {
		upgrade = "the server"
	}
	return fmt.Sprintf("%s: client speaks wire protocol %s, server %s; upgrade %s",
		CloseReasonProtocolMismatch, versionRange(min, max), versionRange(MinProtocolVersion, MaxProtocolVersion), upgrade)
}

// IsProtocolMismatch reports whether a close reason is a protocol refusal.
func IsProtocolMismatch(reason string) bool {
	return strings.HasPrefix(reason, CloseReasonProtocolMismatch)
}

// Control Channel authentication headers (AUTH-001, AUTH-030).
//
// A control channel is opened by one of two credentials and by nothing else.
// An API key rides in the standard Authorization header, because it is an
// ordinary bearer secret. A device key cannot: the secret never leaves the
// machine, so what crosses the wire is a signature over a nonce the server
// issued, and that needs three values rather than one.
//
// They live here for the same reason the close reasons do -- both binaries
// import this package, so the names cannot be spelled differently on the two
// sides and drift.
const (
	// HeaderDeviceKeyID names the device key being presented.
	HeaderDeviceKeyID = "Qalum-Device-Key-Id"
	// HeaderChallenge carries the nonce, base64url without padding. It is
	// echoed back rather than remembered by the server per connection: the
	// server holds it in its outstanding set and spends it on use.
	HeaderChallenge = "Qalum-Challenge"
	// HeaderSignature carries the Ed25519 signature over the challenge
	// message, base64url without padding.
	HeaderSignature = "Qalum-Signature"
)

// ChallengeMessage is what a device key signs to open a control channel
// (AUTH-030).
//
// It lives here for the reason the close reasons do: both binaries compute it,
// and CD-071 makes this the one package they may share. A signer and a
// verifier that disagreed about the bytes would fail in a way that reads as a
// bad key.
//
// The nonce alone would be a bare blob whose signature could be replayed into
// any other protocol the key signs for. The domain separator binds it to this
// exchange, the key id binds it to this key -- so a response captured for one
// key cannot be presented as a response for another -- and the audience binds
// it to the server the client meant to reach, so a server the client was
// pointed at cannot relay the response to one it was not.
func ChallengeMessage(audience, keyID string, nonce []byte) []byte {
	return signedMessage(challengeDomain, nonce, audience, keyID)
}

// RequestMessage is what a device key signs to authorise one management
// request (AUTH-100).
//
// The control channel's message would prove only that the key holder asked for
// a nonce: anyone on the path -- a plaintext hop, or the edge proxy, which the
// specification places outside QALUM's trust boundary -- could lift the
// headers off a read and put them on a write. So the request is signed: its
// method, its request target and a hash of its body. The separate domain keeps
// a channel handshake and a request from standing in for each other.
func RequestMessage(audience, keyID string, nonce []byte, method, requestURI string, body []byte) []byte {
	sum := sha256.Sum256(body)
	return signedMessage(requestDomain, nonce, audience, keyID, method, requestURI, hex.EncodeToString(sum[:]))
}

// signedMessage joins the domain and the text fields with NUL and puts the
// nonce, the one binary field, last. No text field can hold a NUL -- a host, a
// key id, a method and a request target all reject control characters before
// they get here -- so the layout is unambiguous.
func signedMessage(domain string, nonce []byte, fields ...string) []byte {
	msg := append([]byte(domain), 0)
	for _, f := range fields {
		msg = append(msg, f...)
		msg = append(msg, 0)
	}
	return append(msg, nonce...)
}

// The domain separators. Versioned, so that changing what is signed is a
// visible change rather than a silent incompatibility: v1 of the challenge
// carried no audience.
const (
	challengeDomain = "qalum-device-key-challenge-v2"
	requestDomain   = "qalum-device-key-request-v1"
)

// Audience is the name a device-key signature is bound to: the host part of
// the server address, lower-cased, without port, scheme, path or trailing dot,
// and in its ASCII (punycode) form.
//
// The client takes it from the address it dials; the server takes it from its
// own Control Host. It ignores the port for the same reason the server's host
// routing does: behind an edge proxy the server cannot know which port the
// client dialled, and it serves its authentication endpoints on the Control
// Host whatever the port.
func Audience(server string) string {
	h := strings.TrimSpace(server)
	if i := strings.Index(h, "://"); i >= 0 {
		h = h[i+3:]
	}
	if i := strings.IndexAny(h, "/?#"); i >= 0 {
		h = h[:i]
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
	if ascii, err := idna.ToASCII(h); err == nil {
		h = ascii
	}
	return h
}

// SignRequest signs a management request for the server it is addressed to
// and puts the three device-key headers on it (AUTH-100). body is the exact
// bytes req will carry; req.Body is left alone.
func SignRequest(req *http.Request, body []byte, keyID string, priv ed25519.PrivateKey, nonce []byte) {
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	msg := RequestMessage(Audience(host), keyID, nonce, method, req.URL.RequestURI(), body)
	req.Header.Set(HeaderDeviceKeyID, keyID)
	req.Header.Set(HeaderChallenge, base64.RawURLEncoding.EncodeToString(nonce))
	req.Header.Set(HeaderSignature, base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, msg)))
}

// ChallengeBytes is the size of the nonce the server issues. It matches the
// hash the signature is computed over; fewer bytes would not make the
// signature cheaper and would make a collision search conceivable.
const ChallengeBytes = 32
