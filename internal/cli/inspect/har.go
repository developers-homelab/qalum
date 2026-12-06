package inspect

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// HAR writes exchanges as an HTTP Archive 1.2 document, which browser
// developer tools, Postman and Insomnia import (CD-109).
//
// Each request's URL is the public one the caller used, built from its Host
// and X-Forwarded-Proto. A replay has no caller, so its URL is the
// application address it went to.
func HAR(exchanges []Exchange, version string) ([]byte, error) {
	entries := make([]harEntry, 0, len(exchanges))
	for _, e := range exchanges {
		entries = append(entries, harEntryOf(e))
	}
	doc := harDoc{Log: harLog{
		Version: "1.2",
		Creator: harCreator{Name: "qalum", Version: version},
		Entries: entries,
	}}
	return json.MarshalIndent(doc, "", "  ")
}

type harDoc struct {
	Log harLog `json:"log"`
}

type harLog struct {
	Version string     `json:"version"`
	Creator harCreator `json:"creator"`
	Entries []harEntry `json:"entries"`
}

type harCreator struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type harNV struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type harEntry struct {
	StartedDateTime string      `json:"startedDateTime"`
	Time            int64       `json:"time"`
	Request         harRequest  `json:"request"`
	Response        harResponse `json:"response"`
	Cache           struct{}    `json:"cache"`
	Timings         harTimings  `json:"timings"`
	Comment         string      `json:"comment,omitempty"`
}

type harRequest struct {
	Method      string       `json:"method"`
	URL         string       `json:"url"`
	HTTPVersion string       `json:"httpVersion"`
	Headers     []harNV      `json:"headers"`
	QueryString []harNV      `json:"queryString"`
	Cookies     []harNV      `json:"cookies"`
	HeadersSize int          `json:"headersSize"`
	BodySize    int64        `json:"bodySize"`
	PostData    *harPostData `json:"postData,omitempty"`
}

type harPostData struct {
	MimeType string `json:"mimeType"`
	Text     string `json:"text"`
	Encoding string `json:"encoding,omitempty"`
}

type harResponse struct {
	Status      int        `json:"status"`
	StatusText  string     `json:"statusText"`
	HTTPVersion string     `json:"httpVersion"`
	Headers     []harNV    `json:"headers"`
	Cookies     []harNV    `json:"cookies"`
	Content     harContent `json:"content"`
	RedirectURL string     `json:"redirectURL"`
	HeadersSize int        `json:"headersSize"`
	BodySize    int64      `json:"bodySize"`
}

type harContent struct {
	Size     int64  `json:"size"`
	MimeType string `json:"mimeType"`
	Text     string `json:"text,omitempty"`
	Encoding string `json:"encoding,omitempty"`
}

type harTimings struct {
	Send    int64 `json:"send"`
	Wait    int64 `json:"wait"`
	Receive int64 `json:"receive"`
}

func harHeaders(h map[string][]string) []harNV {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []harNV{}
	for _, k := range keys {
		for _, v := range h[k] {
			out = append(out, harNV{Name: k, Value: v})
		}
	}
	return out
}

func harText(b []byte) (text, encoding string) {
	if utf8.Valid(b) {
		return string(b), ""
	}
	return base64.StdEncoding.EncodeToString(b), "base64"
}

// PublicURL is the address the caller used for e, or the application address
// for a replay.
func PublicURL(e Exchange) string {
	h := http.Header(e.RequestHeader)
	host := h.Get("Host")
	path := e.Path
	if path == "" {
		path = "/"
	}
	if e.Query != "" {
		path += "?" + e.Query
	}
	if host == "" || e.ReplayOf != 0 {
		return strings.TrimSuffix(e.Target, "/") + path
	}
	scheme := strings.ToLower(strings.TrimSpace(strings.Split(h.Get("X-Forwarded-Proto"), ",")[0]))
	if scheme != "http" {
		scheme = "https"
	}
	return scheme + "://" + host + path
}

func harEntryOf(e Exchange) harEntry {
	reqH := http.Header(e.RequestHeader)
	out := harEntry{
		StartedDateTime: e.Start.UTC().Format(time.RFC3339Nano),
		Time:            e.DurationMs,
		Timings:         harTimings{Wait: e.DurationMs},
		Request: harRequest{
			Method: e.Method, URL: PublicURL(e), HTTPVersion: "HTTP/1.1",
			Headers: harHeaders(e.RequestHeader), QueryString: []harNV{}, Cookies: []harNV{},
			HeadersSize: -1, BodySize: e.RequestBody.Size,
		},
		Response: harResponse{
			Status: e.Status, StatusText: http.StatusText(e.Status), HTTPVersion: "HTTP/1.1",
			Headers: harHeaders(e.ResponseHeader), Cookies: []harNV{},
			RedirectURL: http.Header(e.ResponseHeader).Get("Location"),
			HeadersSize: -1, BodySize: e.ResponseBody.Size,
			Content: harContent{
				Size:     e.ResponseBody.Size,
				MimeType: http.Header(e.ResponseHeader).Get("Content-Type"),
			},
		},
	}
	if q, err := url.ParseQuery(e.Query); err == nil {
		keys := make([]string, 0, len(q))
		for k := range q {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			for _, v := range q[k] {
				out.Request.QueryString = append(out.Request.QueryString, harNV{Name: k, Value: v})
			}
		}
	}
	if e.RequestBody.Size > 0 {
		text, enc := harText(e.RequestBody.Data)
		out.Request.PostData = &harPostData{MimeType: reqH.Get("Content-Type"), Text: text, Encoding: enc}
	}
	if len(e.ResponseBody.Data) > 0 {
		// HAR's content.text is the body as delivered; a compressed one goes
		// as base64 of the bytes that crossed the tunnel.
		data := e.ResponseBody.Data
		if http.Header(e.ResponseHeader).Get("Content-Encoding") != "" {
			out.Response.Content.Text, out.Response.Content.Encoding = base64.StdEncoding.EncodeToString(data), "base64"
		} else {
			out.Response.Content.Text, out.Response.Content.Encoding = harText(data)
		}
	}
	var notes []string
	if e.ReplayOf != 0 {
		notes = append(notes, "qalum replay of #"+itoa(e.ReplayOf))
	}
	if e.RequestBody.Truncated || e.ResponseBody.Truncated {
		notes = append(notes, "body truncated by qalum")
	}
	if e.Outcome != OutcomeOK {
		notes = append(notes, "outcome: "+string(e.Outcome))
	}
	out.Comment = strings.Join(notes, "; ")
	return out
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
