package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// wire_test.go covers the CD-070 cross-binary surface. This package is the one
// thing the client and the server both import, so its encoding is a contract
// between two binaries that may be different builds: a field that silently
// stops round-tripping breaks tunnels rather than a test.

func TestFrameRoundTripsEveryField(t *testing.T) {
	in := Frame{
		T:            TypeReq,
		SID:          "s-1",
		Method:       "POST",
		Path:         "/api/items",
		Query:        "page=2",
		Status:       201,
		H:            map[string][]string{"Content-Type": {"application/json"}},
		B:            EncodeBodyB64([]byte("payload")),
		End:          true,
		Reason:       "because",
		Prefix:       "demo",
		Allocated:    "demo-2",
		Mode:         "ephemeral",
		AcceptRandom: true,
		PublicHost:   "demo-2.tunnel.example.com",
		Proto:        ProtocolVersion,
	}
	encoded, err := Encode(in)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	out, err := Decode(encoded)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	// Frame carries a map, so compare by re-encoding rather than with ==.
	again, err := Encode(out)
	if err != nil {
		t.Fatalf("re-Encode: %v", err)
	}
	if !bytes.Equal(encoded, again) {
		t.Fatalf("frame did not round trip:\n in: %s\nout: %s", encoded, again)
	}
}

func TestFrameOmitsEmptyOptionalFields(t *testing.T) {
	// Every frame goes over the wire; carrying a dozen empty fields on each
	// one is pure overhead on a hot path.
	encoded, err := Encode(Frame{T: TypeBody, SID: "s-1"})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	for _, key := range []string{"method", "path", "query", "status", "h", "b",
		"end", "reason", "prefix", "allocated", "mode", "acceptRandom", "publicHost", "proto"} {
		if strings.Contains(string(encoded), `"`+key+`"`) {
			t.Errorf("empty field %q was encoded: %s", key, encoded)
		}
	}
}

func TestFrameAlwaysCarriesTypeAndStream(t *testing.T) {
	// The receiver dispatches on these two; omitting either makes a frame
	// unroutable.
	encoded, _ := Encode(Frame{})
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	for _, key := range []string{"t", "sid"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("field %q was omitted: %s", key, encoded)
		}
	}
}

func TestPublicHostSurvivesAnAllocFrame(t *testing.T) {
	// CD-003: the client cannot derive its public authority from the control
	// host it dialled, so this is how it learns one.
	encoded, err := Encode(Frame{
		T: TypeAlloc, Prefix: "demo", Allocated: "demo",
		PublicHost: "demo.tunnel.example.com",
	})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	out, err := Decode(encoded)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if out.PublicHost != "demo.tunnel.example.com" {
		t.Fatalf("PublicHost = %q, want it carried on the alloc frame", out.PublicHost)
	}
}

func TestDecodeRejectsMalformedInput(t *testing.T) {
	for name, in := range map[string]string{
		"empty":     "",
		"not json":  "not json",
		"truncated": `{"t":"req"`,
		"array":     `["req"]`,
	} {
		if _, err := Decode([]byte(in)); err == nil {
			t.Errorf("%s: Decode(%q) succeeded, want an error", name, in)
		}
	}
}

func TestDecodeIgnoresUnknownFields(t *testing.T) {
	// The two binaries may be different builds. A newer peer sending a field
	// this one does not know must not take the connection down.
	out, err := Decode([]byte(`{"t":"req","sid":"s-1","somethingNew":42}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if out.T != TypeReq || out.SID != "s-1" {
		t.Fatalf("frame = %+v, want the known fields preserved", out)
	}
}

// --- header blocks (protocol 2) ---

func TestEveryValueOfARepeatedHeaderRoundTripsInOrder(t *testing.T) {
	// Two cookies are two Set-Cookie lines; their order is the application's.
	in := Frame{T: TypeResp, SID: "s-1", Status: 200, H: map[string][]string{
		"Set-Cookie": {"sessionid=S1; Path=/", "csrftoken=C1; Expires=Wed, 21 Oct 2026 07:28:00 GMT"},
		"Vary":       {"Accept-Encoding", "Origin"},
	}}
	encoded, err := Encode(in)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	out, err := Decode(encoded)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	h := out.Header()
	for name, want := range in.H {
		if got := h.Values(name); !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestAProtocolOneHeaderBlockDoesNotDecode(t *testing.T) {
	// The reason the handshake checks Proto: a protocol-1 peer sends one
	// string per name, which this build cannot read. Were the handshake to
	// let such a peer through, its first req or resp frame would fail here
	// and take the whole channel down with it.
	if _, err := Decode([]byte(`{"t":"resp","sid":"s-1","status":200,"h":{"Content-Type":"text/plain"}}`)); err == nil {
		t.Fatal("a protocol-1 header block decoded; the handshake check would be guarding nothing")
	}
}

func TestHeaderCanonicalisesNamesTheSameWayEveryTime(t *testing.T) {
	// The peer is another binary. A field it spelled in lower case must still
	// be found -- and filtered -- under its canonical name, and two
	// spellings of one name must merge in an order that does not depend on
	// map iteration.
	f := Frame{H: map[string][]string{"set-cookie": {"lower=1"}, "Set-Cookie": {"canonical=1"}}}
	want := []string{"canonical=1", "lower=1"}
	for i := 0; i < 50; i++ {
		if got := f.Header().Values("Set-Cookie"); !slices.Equal(got, want) {
			t.Fatalf("run %d: Set-Cookie = %q, want %q", i, got, want)
		}
	}
	if _, ok := f.Header()["set-cookie"]; ok {
		t.Fatal("a non-canonical name survived Header")
	}
}

func TestHeaderAndHeaderFieldsCopy(t *testing.T) {
	// Filtering the caller-facing header must never edit the frame, or the
	// frame a test inspects afterwards, behind anyone's back.
	f := Frame{H: map[string][]string{"Vary": {"Origin"}}}
	h := f.Header()
	h.Add("Vary", "Accept-Encoding")
	if len(f.H["Vary"]) != 1 {
		t.Fatalf("frame H changed through Header(): %q", f.H["Vary"])
	}

	src := http.Header{"Vary": {"Origin"}, "Empty": {}}
	fields := HeaderFields(src)
	fields["Vary"][0] = "changed"
	if src.Get("Vary") != "Origin" {
		t.Fatal("HeaderFields shares its slices with the header it copied")
	}
	if _, ok := fields["Empty"]; ok {
		t.Fatal("a name with no value was carried")
	}
}

func TestAFullHeaderBlockOfRepeatedLinesFitsAFrame(t *testing.T) {
	// The server bounds a request's headers at 64 KiB; repeated lines must not
	// push the req frame carrying them past the read limit both ends set.
	h := http.Header{}
	line := strings.Repeat("v", 56) // "Cookie: " + 56 + CRLF = 66 bytes on the wire
	for size := 0; size < 64<<10; size += len("Cookie: ") + len(line) + 2 {
		h.Add("Cookie", line)
	}
	encoded, err := Encode(Frame{T: TypeReq, SID: "s-1", Method: "GET", Path: "/", H: HeaderFields(h)})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(encoded) > MaxFrameBytes {
		t.Fatalf("req frame is %d bytes, over the %d-byte read limit", len(encoded), MaxFrameBytes)
	}
}

// --- the protocol version ---

func TestAMissingProtoIsProtocolOne(t *testing.T) {
	// 0.4.0 and earlier send no proto at all.
	if got := PeerProtocol(0); got != 1 {
		t.Fatalf("PeerProtocol(0) = %d, want 1", got)
	}
	if got := PeerProtocol(ProtocolVersion); got != ProtocolVersion {
		t.Fatalf("PeerProtocol(%d) = %d", ProtocolVersion, got)
	}
}

func TestNegotiationPicksTheNewestVersionBothRangesHold(t *testing.T) {
	// CD-123, and the four combinations of plan §3.9: an end from before
	// negotiation names one version, which reads as a range of one.
	for _, c := range []struct {
		name                   string
		aMin, aMax, bMin, bMax int
		want                   int
		ok                     bool
	}{
		{"new client, old server", 2, 3, 2, 2, 2, true},
		{"old client, new server", 2, 2, 2, 3, 2, true},
		{"new and new", 2, 3, 2, 3, 3, true},
		{"old and old", 2, 2, 2, 2, 2, true},
		{"client newer than any server version", 4, 5, 2, 3, 0, false},
		{"client older than any server version", 1, 1, 2, 3, 0, false},
		{"overlap of one", 3, 5, 1, 3, 3, true},
	} {
		got, ok := Negotiate(c.aMin, c.aMax, c.bMin, c.bMax)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%s: Negotiate(%d-%d, %d-%d) = %d, %v; want %d, %v",
				c.name, c.aMin, c.aMax, c.bMin, c.bMax, got, ok, c.want, c.ok)
		}
	}
}

func TestARegisterFrameFromBeforeNegotiationIsARangeOfOne(t *testing.T) {
	for _, c := range []struct {
		f        Frame
		min, max int
	}{
		{Frame{}, 1, 1},
		{Frame{Proto: 2}, 2, 2},
		{Frame{Proto: 2, ProtoMax: 3}, 2, 3},
		{Frame{Proto: 3, ProtoMax: 2}, 3, 3}, // a max below the min says nothing
	} {
		if min, max := PeerRange(c.f); min != c.min || max != c.max {
			t.Errorf("PeerRange(%+v) = %d-%d, want %d-%d", c.f, min, max, c.min, c.max)
		}
	}
	// An older peer decodes protoMax as an unknown field and ignores it
	// (TestDecodeIgnoresUnknownFields), so sending it costs it nothing.
	b, _ := Encode(Frame{T: TypeRegister, Proto: 2, ProtoMax: 3})
	if !strings.Contains(string(b), `"protoMax":3`) || !strings.Contains(string(b), `"proto":2`) {
		t.Fatalf("register = %s", b)
	}
}

func TestTheMismatchReasonFitsACloseFrameAndNamesTheFix(t *testing.T) {
	// A protocol-1 client cannot classify the refusal; all it can do is print
	// the reason, so the reason has to say what to do -- and a WebSocket close
	// reason that runs past 123 bytes is not sent at all.
	for _, peer := range [][2]int{{1, 1}, {MaxProtocolVersion + 1, MaxProtocolVersion + 3}, {99999, 999999}} {
		r := ProtocolMismatchReason(peer[0], peer[1])
		if len(r) > 123 {
			t.Errorf("reason for %v is %d bytes, over the 123 a close frame carries: %q", peer, len(r), r)
		}
		if !IsProtocolMismatch(r) {
			t.Errorf("IsProtocolMismatch(%q) = false", r)
		}
		// CD-123: both ranges, and which end to upgrade.
		want := "upgrade the CLI"
		if peer[0] > MaxProtocolVersion {
			want = "upgrade the server"
		}
		if !strings.Contains(r, want) || !strings.Contains(r, fmt.Sprintf("server %d", MinProtocolVersion)) {
			t.Errorf("reason %q does not name both ranges and %q", r, want)
		}
	}
	if IsProtocolMismatch(CloseReasonRevoked) {
		t.Error("a revocation reads as a protocol mismatch")
	}
}

func TestBodyBase64RoundTripsBinary(t *testing.T) {
	// Bodies are base64 because the frames are JSON text; the point is that
	// arbitrary bytes survive, not just text.
	in := []byte{0x00, 0xff, 0x7f, 0x80, '\n', '"', '\\'}
	out, err := DecodeBodyB64(EncodeBodyB64(in))
	if err != nil {
		t.Fatalf("DecodeBodyB64: %v", err)
	}
	if !bytes.Equal(in, out) {
		t.Fatalf("body = %v, want %v", out, in)
	}
}

func TestBodyBase64RoundTripsEmpty(t *testing.T) {
	out, err := DecodeBodyB64(EncodeBodyB64(nil))
	if err != nil {
		t.Fatalf("DecodeBodyB64: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("body = %v, want empty", out)
	}
}

func TestDecodeBodyB64RejectsGarbage(t *testing.T) {
	if _, err := DecodeBodyB64("!!!not base64!!!"); err == nil {
		t.Fatal("DecodeBodyB64 accepted input that is not base64")
	}
}

// --- body chunks on the wire (CD-124) ---

func TestEncodeAndDecodeLeaveABodyChunkInB(t *testing.T) {
	// pkg/protocol is for other clients too (CD-070): one that reads B after
	// Decode, or sets it before Encode, sees what it always did. Data is
	// Marshal's and Unmarshal's.
	b, err := Encode(Frame{T: TypeBody, SID: "s-1", B: EncodeBodyB64([]byte("x")), Data: []byte("ignored")})
	if err != nil || !strings.Contains(string(b), `"b":"eA=="`) || strings.Contains(string(b), "ignored") {
		t.Fatalf("Encode = %s, %v", b, err)
	}
	f, err := Decode(b)
	if err != nil || f.B != "eA==" || f.Data != nil {
		t.Fatalf("Decode = %+v, %v; want B as sent and no Data", f, err)
	}
}

func TestABodyChunkSurvivesEitherVersion(t *testing.T) {
	// Arbitrary bytes, not just text, and the End flag, on the version that
	// carries them as base64 in JSON and on the one that sends them as they are.
	data := []byte{0x00, 0xff, 0x7f, 0x80, '\n', '"', '\\', 0x01}
	for _, version := range []int{2, ProtocolBinaryBodies} {
		for _, end := range []bool{false, true} {
			for _, d := range [][]byte{data, nil} {
				in := Frame{T: TypeBody, SID: "s-1", Data: d, End: end}
				isBinary, msg, err := Marshal(in, version)
				if err != nil {
					t.Fatalf("v%d: Marshal: %v", version, err)
				}
				if want := version >= ProtocolBinaryBodies; isBinary != want {
					t.Fatalf("v%d: binary = %v, want %v", version, isBinary, want)
				}
				out, err := Unmarshal(isBinary, msg)
				if err != nil {
					t.Fatalf("v%d: Unmarshal: %v", version, err)
				}
				if out.T != TypeBody || out.SID != "s-1" || out.End != end || !bytes.Equal(out.Data, d) || out.B != "" {
					t.Fatalf("v%d end=%v: %+v, want the chunk %v back in Data", version, end, out, d)
				}
			}
		}
	}
}

func TestABinaryBodyChunkCarriesItsBytesAtTheirOwnSize(t *testing.T) {
	data := bytes.Repeat([]byte{0xAB}, MaxBodyChunk)
	_, msg, err := Marshal(Frame{T: TypeBody, SID: "s-1", Data: data}, ProtocolBinaryBodies)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if want := binaryHeader + len("s-1") + len(data); len(msg) != want {
		t.Fatalf("message is %d bytes, want %d: four of header, the stream id and the body", len(msg), want)
	}
	if len(msg) > MaxFrameBytes {
		t.Fatalf("a full chunk is %d bytes, over the %d-byte read limit", len(msg), MaxFrameBytes)
	}
	// The same chunk in JSON is a third larger, which is why it went.
	_, text, _ := Marshal(Frame{T: TypeBody, SID: "s-1", Data: data}, 2)
	if len(text) < len(data)*4/3 {
		t.Fatalf("protocol 2 chunk is %d bytes, expected base64 inflation", len(text))
	}
}

func TestOnlyBodyChunksAreBinary(t *testing.T) {
	// Every other frame stays JSON on every version: a peer reads the
	// handshake before it knows the version, and the rest are small.
	for _, ft := range []FrameType{TypeReq, TypeResp, TypeErr, TypeRegister, TypeAlloc} {
		isBinary, msg, err := Marshal(Frame{T: ft, SID: "s-1", Status: 200}, ProtocolBinaryBodies)
		if err != nil || isBinary {
			t.Fatalf("%s: binary = %v, err = %v", ft, isBinary, err)
		}
		out, err := Unmarshal(false, msg)
		if err != nil || out.T != ft {
			t.Fatalf("%s: Unmarshal = %+v, %v", ft, out, err)
		}
	}
}

func TestUnmarshalRejectsAMalformedBinaryMessage(t *testing.T) {
	for name, msg := range map[string][]byte{
		"empty":                   {},
		"shorter than the header": {binaryBody, 0, 0},
		"not a body chunk":        {0x02, 0, 0, 1, 's'},
		"stream id past the end":  {binaryBody, 0, 0, 9, 's'},
	} {
		if _, err := Unmarshal(true, msg); err == nil {
			t.Errorf("%s: Unmarshal(%v) succeeded, want an error", name, msg)
		}
	}
	// On protocol 2 the envelope is fine and only the body is broken: that
	// exchange fails, the channel stays (Decode).
	f, err := Unmarshal(false, []byte(`{"t":"body","sid":"s-1","b":"!!!not base64!!!","end":true}`))
	if err != nil || f.T != TypeErr || f.SID != "s-1" || f.Reason != "" {
		t.Errorf("a body chunk that is not base64 = %+v, %v; want an err frame for s-1", f, err)
	}
	if _, _, err := Marshal(Frame{T: TypeBody, SID: strings.Repeat("s", 0x10000)}, ProtocolBinaryBodies); err == nil {
		t.Error("a stream id longer than the length field holds was marshalled")
	}
}

func TestFrameTypesAreDistinct(t *testing.T) {
	seen := map[FrameType]bool{}
	for _, ft := range []FrameType{TypeReq, TypeResp, TypeBody, TypeErr, TypeRegister, TypeAlloc} {
		if ft == "" {
			t.Error("a frame type is the empty string, which collides with an unset field")
		}
		if seen[ft] {
			t.Errorf("frame type %q is declared twice", ft)
		}
		seen[ft] = true
	}
}
