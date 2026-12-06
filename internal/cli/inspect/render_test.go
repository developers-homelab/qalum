package inspect

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAGzippedBodyIsShownDecompressed(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(`{"id":7}`))
	_ = zw.Close()
	b := Body{Data: buf.Bytes(), Size: int64(buf.Len())}
	h := map[string][]string{"Content-Encoding": {"gzip"}}
	data, how, enc := DecodeBody(b, h)
	if how != Decoded || enc != "gzip" || string(data) != `{"id":7}` {
		t.Fatalf("DecodeBody = %q %q %q", data, how, enc)
	}
	// Cut off, it cannot be finished; it is shown as it came.
	b.Truncated = true
	if _, how, _ := DecodeBody(b, h); how != DecodeUnsupported {
		t.Fatalf("a cut-off gzip body decoded: %q", how)
	}
	if _, how, _ := DecodeBody(Body{Data: []byte("x"), Size: 1}, map[string][]string{"Content-Encoding": {"br"}}); how != DecodeUnsupported {
		t.Fatal("br claimed to decode")
	}
}

func TestBodiesAreLaidOutByWhatTheyAre(t *testing.T) {
	text, kind := Pretty([]byte(`{"b":[1,2],"a":"x"}`), "application/json")
	if kind != KindJSON || !strings.Contains(text, "\n  \"b\": [") {
		t.Fatalf("json = %q %q", text, kind)
	}
	text, kind = Pretty([]byte("b=2&a=hello+world"), "application/x-www-form-urlencoded")
	if kind != KindForm || text != "a = hello world\nb = 2" {
		t.Fatalf("form = %q %q", text, kind)
	}
	if _, kind := Pretty([]byte{0x89, 'P', 'N', 'G', 0}, "image/png"); kind != KindBinary {
		t.Fatalf("png = %q", kind)
	}
	if _, kind := Pretty([]byte("{not json"), "text/plain"); kind != KindText {
		t.Fatalf("broken json = %q", kind)
	}
}

func TestCurlSendsWhatAReplayWould(t *testing.T) {
	e := Exchange{
		Method: "POST", Path: "/hook", Query: "a=1", Target: "http://127.0.0.1:3000",
		RequestHeader: map[string][]string{"Host": {"shop.example.com"}, "Content-Length": {"9"}, "X-Sig": {"it's"}},
		RequestBody:   Body{Data: []byte(`{"id":1}`), Size: 8},
	}
	cmd, ok := Curl(e)
	if !ok {
		t.Fatal("a text body was left out")
	}
	for _, want := range []string{"-X POST", "'http://127.0.0.1:3000/hook?a=1'", "'Host: shop.example.com'", `'X-Sig: it'\''s'`, `--data-binary '{"id":1}'`} {
		if !strings.Contains(cmd, want) {
			t.Errorf("curl %q lacks %q", cmd, want)
		}
	}
	if strings.Contains(cmd, "Content-Length") {
		t.Error("curl repeats a length curl computes itself")
	}
	e.RequestBody.Truncated = true
	if _, ok := Curl(e); ok {
		t.Error("a cut-off body was put on the command line")
	}
}

func TestHARCarriesThePublicURLAndEveryHeaderValue(t *testing.T) {
	start := time.Date(2026, 11, 10, 14, 3, 21, 0, time.UTC)
	ex := []Exchange{{
		ID: 1, Start: start, DurationMs: 312, Outcome: OutcomeOK,
		Method: "POST", Path: "/hook", Query: "x=1",
		RequestHeader: map[string][]string{"Host": {"shop.example.com"}, "X-Forwarded-Proto": {"https"},
			"Accept": {"a/b", "c/d"}, "Content-Type": {"application/json"}},
		RequestBody:    Body{Data: []byte(`{"a":1}`), Size: 7},
		Status:         500,
		ResponseHeader: map[string][]string{"Content-Type": {"text/plain"}},
		ResponseBody:   Body{Data: []byte("boom"), Size: 4},
	}, {
		ID: 2, ReplayOf: 1, Start: start, Method: "POST", Path: "/hook", Target: "http://127.0.0.1:3000",
		Outcome: OutcomeOK, Status: 200,
	}}
	b, err := HAR(ex, "v0.5.0")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Log struct {
			Version string
			Entries []struct {
				Request struct {
					URL      string
					Headers  []struct{ Name, Value string }
					PostData *struct{ Text string }
				}
				Response struct {
					Status  int
					Content struct{ Text string }
				}
				Comment string
			}
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	e := doc.Log.Entries[0]
	if doc.Log.Version != "1.2" || e.Request.URL != "https://shop.example.com/hook?x=1" {
		t.Fatalf("version %q url %q", doc.Log.Version, e.Request.URL)
	}
	accepts := 0
	for _, h := range e.Request.Headers {
		if h.Name == "Accept" {
			accepts++
		}
	}
	if accepts != 2 || e.Request.PostData == nil || e.Request.PostData.Text != `{"a":1}` || e.Response.Content.Text != "boom" {
		t.Fatalf("entry = %+v", e)
	}
	if r := doc.Log.Entries[1]; r.Request.URL != "http://127.0.0.1:3000/hook" || !strings.Contains(r.Comment, "replay of #1") {
		t.Fatalf("replay entry = %+v", r)
	}
}
