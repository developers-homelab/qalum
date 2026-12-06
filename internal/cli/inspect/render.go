package inspect

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"
)

// render.go turns recorded bodies into something a person can read: undoing
// the content encoding, laying out JSON and forms, and telling text from
// binary. Exporting and replaying never go through here -- they use the
// bytes exactly as they crossed the tunnel (CD-108).

// Decoding says what DecodeBody did.
type Decoding string

const (
	// DecodedNone: the body was not encoded.
	DecodedNone Decoding = ""
	// Decoded: the body was decompressed.
	Decoded Decoding = "decoded"
	// DecodeUnsupported: an encoding this build cannot undo (br, zstd), or a
	// body cut off before its end, which no decompressor can finish.
	DecodeUnsupported Decoding = "unsupported"
)

// DecodeBody undoes the Content-Encoding in header, when it can.
func DecodeBody(b Body, header map[string][]string) ([]byte, Decoding, string) {
	enc := strings.ToLower(strings.TrimSpace(http.Header(header).Get("Content-Encoding")))
	if enc == "" || enc == "identity" || len(b.Data) == 0 {
		return b.Data, DecodedNone, enc
	}
	if b.Truncated {
		return b.Data, DecodeUnsupported, enc
	}
	var r io.Reader
	var err error
	switch enc {
	case "gzip", "x-gzip":
		r, err = gzip.NewReader(bytes.NewReader(b.Data))
	case "deflate":
		// "deflate" is zlib by the RFC and raw deflate by common practice;
		// take whichever the bytes are.
		if len(b.Data) >= 2 && (uint16(b.Data[0])<<8|uint16(b.Data[1]))%31 == 0 && b.Data[0]&0x0f == 8 {
			r, err = zlib.NewReader(bytes.NewReader(b.Data))
		} else {
			r = flate.NewReader(bytes.NewReader(b.Data))
		}
	default:
		return b.Data, DecodeUnsupported, enc
	}
	if err != nil {
		return b.Data, DecodeUnsupported, enc
	}
	out, err := io.ReadAll(io.LimitReader(r, 16<<20))
	if err != nil {
		return b.Data, DecodeUnsupported, enc
	}
	return out, Decoded, enc
}

// Kind is what a body looks like.
type Kind string

const (
	KindEmpty  Kind = ""
	KindJSON   Kind = "json"
	KindForm   Kind = "form"
	KindText   Kind = "text"
	KindBinary Kind = "binary"
)

// IsText reports whether data reads as text: valid UTF-8 with no NULs.
func IsText(data []byte) bool {
	return utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
}

// Pretty lays data out for reading, by what contentType says it is and what
// it turns out to be.
func Pretty(data []byte, contentType string) (string, Kind) {
	if len(data) == 0 {
		return "", KindEmpty
	}
	if !IsText(data) {
		return "", KindBinary
	}
	ct := strings.ToLower(contentType)
	trimmed := bytes.TrimSpace(data)
	if strings.Contains(ct, "json") || (len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[')) {
		var buf bytes.Buffer
		if json.Indent(&buf, trimmed, "", "  ") == nil {
			return buf.String(), KindJSON
		}
	}
	if strings.Contains(ct, "application/x-www-form-urlencoded") {
		if q, err := url.ParseQuery(string(trimmed)); err == nil {
			keys := make([]string, 0, len(q))
			for k := range q {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			var lines []string
			for _, k := range keys {
				for _, v := range q[k] {
					lines = append(lines, k+" = "+v)
				}
			}
			return strings.Join(lines, "\n"), KindForm
		}
	}
	return string(data), KindText
}

// Curl is a curl command that sends e to the application again, the way a
// replay does: to the address it went to, with the caller's headers and
// Host, and the body as recorded. ok is false when the body cannot be put on
// a command line (binary, or cut off).
func Curl(e Exchange) (cmd string, ok bool) {
	target := strings.TrimSuffix(e.Target, "/") + e.Path
	if e.Query != "" {
		target += "?" + e.Query
	}
	parts := []string{"curl", "-sS", "-i", "-X", e.Method, shellQuote(target)}
	keys := make([]string, 0, len(e.RequestHeader))
	for k := range e.RequestHeader {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Transfer-Encoding") {
			continue
		}
		for _, v := range e.RequestHeader[k] {
			parts = append(parts, "-H", shellQuote(k+": "+v))
		}
	}
	ok = true
	if e.RequestBody.Size > 0 {
		if e.RequestBody.Truncated || !IsText(e.RequestBody.Data) {
			ok = false
		} else {
			parts = append(parts, "--data-binary", shellQuote(string(e.RequestBody.Data)))
		}
	}
	return strings.Join(parts, " "), ok
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
