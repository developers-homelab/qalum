package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
)

// The contract tests hold docs/api/qalum-daemon.yaml and the daemon to each
// other. The document is what the desktop app and plugins are written against,
// so a route or a field that exists in only one of them is a broken client
// waiting to happen.

type openAPIDoc struct {
	Info struct {
		Version string `yaml:"version"`
	} `yaml:"info"`
	Paths      map[string]map[string]any `yaml:"paths"`
	Components struct {
		Schemas map[string]map[string]any `yaml:"schemas"`
	} `yaml:"components"`
}

func loadAPIDoc(t *testing.T) openAPIDoc {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(here), "..", "..", "..", "docs", "api", "qalum-daemon.yaml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the API document: %v", err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return doc
}

var httpMethods = map[string]bool{"get": true, "put": true, "post": true, "delete": true,
	"patch": true, "head": true, "options": true, "trace": true}

func TestEveryRouteIsInTheAPIDocumentAndNoOther(t *testing.T) {
	doc := loadAPIDoc(t)
	var documented []string
	for path, item := range doc.Paths {
		for method := range item {
			if httpMethods[method] {
				documented = append(documented, strings.ToUpper(method)+" "+path)
			}
		}
	}
	var served []string
	for _, rt := range (&Daemon{}).routes() {
		served = append(served, rt.method+" "+rt.pattern)
	}
	sort.Strings(documented)
	sort.Strings(served)
	if !reflect.DeepEqual(documented, served) {
		t.Fatalf("routes and the API document disagree\n  only served:     %v\n  only documented: %v",
			missingFrom(served, documented), missingFrom(documented, served))
	}
}

func missingFrom(have, other []string) []string {
	in := map[string]bool{}
	for _, s := range other {
		in[s] = true
	}
	var out []string
	for _, s := range have {
		if !in[s] {
			out = append(out, s)
		}
	}
	return out
}

func TestTheAPIDocumentIsForThisAPIVersion(t *testing.T) {
	if v := loadAPIDoc(t).Info.Version; v != APIVersion {
		t.Fatalf("the document says version %q, the daemon speaks %q", v, APIVersion)
	}
}

// schemaTypes maps every schema in the document to the Go type that carries
// it on the wire.
var schemaTypes = map[string]func() any{
	"APIError":                          func() any { return &APIError{} },
	"VersionInfo":                       func() any { return &VersionInfo{} },
	"Status":                            func() any { return &Status{} },
	"DaemonEvent":                       func() any { return &Event{} },
	"TunnelSpec":                        func() any { return &TunnelSpec{} },
	"CredentialSpec":                    func() any { return &CredentialSpec{} },
	"ServerInfo":                        func() any { return &ServerInfo{} },
	"LoginRequest":                      func() any { return &LoginRequest{} },
	"LoginEvent":                        func() any { return &LoginEvent{} },
	"LoginAnswer":                       func() any { return &LoginAnswer{} },
	"Account":                           func() any { return &devicekey.Account{} },
	"Connection":                        func() any { return &Connection{} },
	"ConnectRequest":                    func() any { return &ConnectRequest{} },
	"AutoSpec":                          func() any { return &AutoSpec{} },
	"InspectSpec":                       func() any { return &InspectSpec{} },
	"TunnelInfo":                        func() any { return &TunnelInfo{} },
	"LogLine":                           func() any { return &LogLine{} },
	"ConnectMessage":                    func() any { return &ConnectMessage{} },
	"ConnectEnd":                        func() any { return &ConnectEnd{} },
	"ExchangeList":                      func() any { return &ExchangeList{} },
	"ExchangeMessage":                   func() any { return &ExchangeMessage{} },
	"ExchangeDetail":                    func() any { return &ExchangeDetail{} },
	"Summary":                           func() any { return &inspect.Summary{} },
	"Outcome":                           func() any { return new(inspect.Outcome) },
	"Exchange":                          func() any { return &inspect.Exchange{} },
	"Header":                            func() any { return &map[string][]string{} },
	"Body":                              func() any { return &inspect.Body{} },
	"WebSocket":                         func() any { return &inspect.WebSocket{} },
	"Event":                             func() any { return &inspect.Event{} },
	"Stats":                             func() any { return &inspect.Stats{} },
	"RecordingRequest":                  func() any { return &RecordingRequest{} },
	"ReplaySpec":                        func() any { return &ReplaySpec{} },
	"InspectorSessionRequest":           func() any { return &InspectorSessionRequest{} },
	"WebInfo":                           func() any { return &WebInfo{} },
	"RemoteStatus":                      func() any { return &RemoteStatus{} },
	"RemoteRequest":                     func() any { return &RemoteRequest{} },
	"RemotePairingEvent":                func() any { return &RemotePairingEvent{} },
	"RemoteConnectionPermission":        func() any { return &RemoteConnectionPermission{} },
	"RemoteConnectionPermissionRequest": func() any { return &RemoteConnectionPermissionRequest{} },
	"CredentialInfo":                    func() any { return &CredentialInfo{} },
	"CredentialLogoutResult":            func() any { return &CredentialLogoutResult{} },
	"ConnectionRequest":                 func() any { return &ConnectionRequest{} },
	"ServerRequest":                     func() any { return &ServerRequest{} },
	"CurrentServerRequest":              func() any { return &CurrentServerRequest{} },
	"DiagnosticResult":                  func() any { return &DiagnosticResult{} },
	"ConnectionRenameRequest":           func() any { return &ConnectionRenameRequest{} },
	"ConnectionOverrides":               func() any { return &ConnectionOverrides{} },
	"AutoCandidate":                     func() any { return &AutoCandidate{} },
	"LocalConfigInfo":                   func() any { return &LocalConfigInfo{} },
	"LocalConfigInitRequest":            func() any { return &LocalConfigInitRequest{} },
	"StackRequest":                      func() any { return &StackRequest{} },
	"StackInfo":                         func() any { return &StackInfo{} },
	"StackConnection":                   func() any { return &StackConnection{} },
	"StackUpRequest":                    func() any { return &StackUpRequest{} },
	"StackDownRequest":                  func() any { return &StackDownRequest{} },
	"StackMessage":                      func() any { return &StackMessage{} },
	"StackEnd":                          func() any { return &StackEnd{} },
	"ShutdownRequest":                   func() any { return &ShutdownRequest{} },
	"ShutdownResult":                    func() any { return &ShutdownResult{} },
	"ShutdownNotRestored":               func() any { return &ShutdownNotRestored{} },
}

// TestEverySchemaExampleIsWhatTheGoTypeSays decodes each example into its Go
// type refusing unknown fields, encodes it again, and requires the same
// document back: a field the document names and Go does not fails the decode,
// and one Go writes and the document leaves out fails the comparison.
func TestEverySchemaExampleIsWhatTheGoTypeSays(t *testing.T) {
	doc := loadAPIDoc(t)
	for name := range schemaTypes {
		if _, ok := doc.Components.Schemas[name]; !ok {
			t.Errorf("schema %s is mapped to a Go type but not in the document", name)
		}
	}
	for name, schema := range doc.Components.Schemas {
		t.Run(name, func(t *testing.T) {
			newValue, ok := schemaTypes[name]
			if !ok {
				t.Fatalf("schema %s has no Go type in schemaTypes", name)
			}
			example, ok := schema["example"]
			if !ok {
				t.Fatalf("schema %s has no example", name)
			}
			want, err := json.Marshal(example)
			if err != nil {
				t.Fatalf("example as JSON: %v", err)
			}
			dec := json.NewDecoder(bytes.NewReader(want))
			dec.DisallowUnknownFields()
			v := newValue()
			if err := dec.Decode(v); err != nil {
				t.Fatalf("the example does not decode into %T: %v\n%s", v, err, want)
			}
			got, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("encode %T: %v", v, err)
			}
			var a, b any
			_ = json.Unmarshal(want, &a)
			_ = json.Unmarshal(got, &b)
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("%T does not write the example back\n  document: %s\n  Go:       %s", v, want, got)
			}
		})
	}
}
