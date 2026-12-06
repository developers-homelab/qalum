package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTheAPIHasNoDeviceKeyIDOrKeyDir(t *testing.T) {
	// CD-118: the client says which credential, never where the daemon's own
	// key is or what it is called.
	b, err := json.Marshal(TunnelSpec{Name: "demo", Server: "work",
		ServerHost: "h", Token: "t", DeviceKeyID: "k", KeyDir: "d"})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"device_key_id", "key_dir", `"token"`, `"server_host"`} {
		if bytes.Contains(b, []byte(field)) {
			t.Errorf("a TunnelSpec on the wire carries %s: %s", field, b)
		}
	}
	doc, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "api", "qalum-daemon.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"device_key_id", "key_dir"} {
		if bytes.Contains(doc, []byte(field)) {
			t.Errorf("the API document still names %s", field)
		}
	}
}

func TestWhichConnectionsCheckTheirServicePort(t *testing.T) {
	for _, c := range []struct {
		fromLocal, noCheck, want bool
	}{
		{fromLocal: true, want: true},                 // a local config's: checked
		{fromLocal: true, noCheck: true, want: false}, // connect --no-check
		{fromLocal: false, want: false},               // the user config's: never
		{fromLocal: false, noCheck: true, want: false},
	} {
		if got := ChecksServicePort(c.fromLocal, c.noCheck); got != c.want {
			t.Errorf("ChecksServicePort(local=%v, noCheck=%v) = %v, want %v", c.fromLocal, c.noCheck, got, c.want)
		}
	}
}
