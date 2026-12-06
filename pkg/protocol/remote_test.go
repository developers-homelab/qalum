package protocol

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
)

// remote_test.go covers the Remote channel's shared contract: what each side
// signs, and which snapshots the server may take whole (RM-020, RM-030, RM-040).

func remoteKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func TestACommandSignatureCoversEveryFieldTheDeviceActsOn(t *testing.T) {
	pub, priv := remoteKey(t)
	cmd := RemoteMessage{
		T: RemoteCmd, OpID: "op-1", Action: RemoteOpen, DeviceID: "rd_a", PairingVersion: 1,
		ConnectionID: "c1", ConfigVersion: "v1", ExpiresAt: "2026-11-22T12:00:30Z",
	}
	SignCommand(priv, "qalum.example.test", &cmd)
	if !VerifyCommand(pub, "qalum.example.test", cmd) {
		t.Fatal("a command does not verify with the key that signed it")
	}
	// RM-063's isolation: a command for A must not run on B, an old pairing,
	// another connection or version, after its time, or as another action.
	for name, change := range map[string]func(*RemoteMessage){
		"device":          func(m *RemoteMessage) { m.DeviceID = "rd_b" },
		"pairing version": func(m *RemoteMessage) { m.PairingVersion = 2 },
		"connection":      func(m *RemoteMessage) { m.ConnectionID = "c2" },
		"config version":  func(m *RemoteMessage) { m.ConfigVersion = "v2" },
		"action":          func(m *RemoteMessage) { m.Action = RemoteClose },
		"instance":        func(m *RemoteMessage) { m.InstanceID = "i-9" },
		"expiry":          func(m *RemoteMessage) { m.ExpiresAt = "2026-11-22T13:00:30Z" },
		"operation":       func(m *RemoteMessage) { m.OpID = "op-2" },
	} {
		changed := cmd
		change(&changed)
		if VerifyCommand(pub, "qalum.example.test", changed) {
			t.Errorf("changing the %s kept the signature valid", name)
		}
	}
	if VerifyCommand(pub, "other.example.test", cmd) {
		t.Error("a command signed for one server verifies for another")
	}
	other, _ := remoteKey(t)
	if VerifyCommand(other, "qalum.example.test", cmd) {
		t.Error("a command verifies with a key that did not sign it")
	}
	cmd.Sig = "!!!"
	if VerifyCommand(pub, "qalum.example.test", cmd) {
		t.Error("a malformed signature verified")
	}
}

func TestARemoteChallengeIsBoundToTheDeviceAndServer(t *testing.T) {
	pub, priv := remoteKey(t)
	nonce := []byte("0123456789abcdef0123456789abcdef")
	sig := SignRemoteChallenge(priv, "qalum.example.test", "rd_a", nonce)
	if !VerifyRemoteChallenge(pub, "qalum.example.test", "rd_a", nonce, sig) {
		t.Fatal("the challenge does not verify")
	}
	if VerifyRemoteChallenge(pub, "qalum.example.test", "rd_b", nonce, sig) {
		t.Error("a response for one device verifies for another")
	}
	if VerifyRemoteChallenge(pub, "other.example.test", "rd_a", nonce, sig) {
		t.Error("a response for one server verifies for another")
	}
	// A device key's control-channel signature must not open the Remote
	// channel, and the other way round: the domains differ.
	if VerifyRemoteChallenge(pub, "qalum.example.test", "rd_a", nonce,
		EncodeKey(ed25519.Sign(priv, ChallengeMessage("qalum.example.test", "rd_a", nonce)))) {
		t.Error("a control-channel signature opened the Remote channel")
	}
}

func TestASnapshotIsTakenWholeOrNotAtAll(t *testing.T) {
	ok := RemoteConnection{ID: "c1", Name: "web", Scope: RemoteScopeLocal, Dir: "shop", Version: "v1",
		Target: "127.0.0.1:3000", State: RemoteStateClosed}
	if err := ValidateRemoteSnapshot([]RemoteConnection{ok}); err != nil {
		t.Fatalf("a valid snapshot: %v", err)
	}
	if err := ValidateRemoteSnapshot(nil); err != nil {
		t.Fatalf("an empty snapshot clears the list and is valid: %v", err)
	}
	for name, bad := range map[string]func(*RemoteConnection){
		"no id":         func(c *RemoteConnection) { c.ID = "" },
		"long id":       func(c *RemoteConnection) { c.ID = strings.Repeat("x", RemoteMaxIDLen+1) },
		"no name":       func(c *RemoteConnection) { c.Name = "" },
		"unknown scope": func(c *RemoteConnection) { c.Scope = "team" },
		"unknown state": func(c *RemoteConnection) { c.State = "paused" },
		"unknown origin": func(c *RemoteConnection) {
			c.State, c.Origin = RemoteStateRunning, "cloud"
		},
		"no version":  func(c *RemoteConnection) { c.Version = "" },
		"long target": func(c *RemoteConnection) { c.Target = strings.Repeat("x", RemoteMaxFieldLen+1) },
	} {
		c := ok
		bad(&c)
		if ValidateRemoteSnapshot([]RemoteConnection{c}) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if ValidateRemoteSnapshot([]RemoteConnection{ok, ok}) == nil {
		t.Error("two entries with one id were accepted")
	}
	many := make([]RemoteConnection, RemoteMaxConnections+1)
	for i := range many {
		many[i] = ok
		many[i].ID = "c" + strings.Repeat("x", i%50) + string(rune('a'+i%26)) + string(rune('a'+i/26%26))
	}
	if ValidateRemoteSnapshot(many) == nil {
		t.Error("a snapshot over the limit was accepted")
	}
}

// RM-081: a create or update's settings are signed with the rest; an open or
// close, which carries none, signs exactly what it always has.
func TestACommandSignatureCoversTheSettingsItCarries(t *testing.T) {
	pub, priv := remoteKey(t)
	base := RemoteMessage{T: RemoteCmd, OpID: "op-1", Action: RemoteOpen, DeviceID: "rd_a", PairingVersion: 1,
		ConnectionID: "c1", ConfigVersion: "v1", ExpiresAt: "2026-11-22T12:00:30Z"}
	open := string(CommandMessage("a.example.test", base))
	want := "qalum-remote-command-v1\x00a.example.test\x00op-1\x00open\x00rd_a\x001\x00c1\x00v1\x00\x002026-11-22T12:00:30Z\x00"
	if open != want {
		t.Fatalf("an open signs %q, want %q", open, want)
	}

	cmd := base
	cmd.Action, cmd.ConnectionID, cmd.ConfigVersion = RemoteCreate, "", ""
	cmd.Settings = &RemoteSettings{Name: "api", ServiceHost: "127.0.0.1", ServicePort: 5000}
	SignCommand(priv, "a.example.test", &cmd)
	if !VerifyCommand(pub, "a.example.test", cmd) {
		t.Fatal("a create does not verify")
	}
	for name, change := range map[string]func(*RemoteSettings){
		"host":     func(s *RemoteSettings) { s.ServiceHost = "10.0.0.5" },
		"port":     func(s *RemoteSettings) { s.ServicePort = 22 },
		"name":     func(s *RemoteSettings) { s.Name = "web" },
		"restart":  func(s *RemoteSettings) { s.Restart = "always" },
		"inspect":  func(s *RemoteSettings) { s.Inspect = true },
		"protocol": func(s *RemoteSettings) { s.ServiceProtocol = "https" },
	} {
		changed := cmd
		s := *cmd.Settings
		change(&s)
		changed.Settings = &s
		if VerifyCommand(pub, "a.example.test", changed) {
			t.Errorf("changing the settings' %s kept the signature valid", name)
		}
	}
	dropped := cmd
	dropped.Settings = nil
	if VerifyCommand(pub, "a.example.test", dropped) {
		t.Error("dropping the settings kept the signature valid")
	}
	if !RemoteChangesConfig(RemoteCreate) || !RemoteChangesConfig(RemoteUpdate) || !RemoteChangesConfig(RemoteDelete) ||
		RemoteChangesConfig(RemoteOpen) || RemoteChangesConfig(RemoteClose) {
		t.Error("RemoteChangesConfig names the wrong actions")
	}
}

// RM-082: a snapshot entry's settings are the user config's only, for the
// entry they sit on, within the protocol's bounds.
func TestSettingsInASnapshotAreBoundedAndBelongToTheirEntry(t *testing.T) {
	ok := RemoteConnection{ID: "c1", Name: "web", Scope: RemoteScopeGlobal, Version: "v1",
		Target: "127.0.0.1:3000", State: RemoteStateClosed,
		Settings: &RemoteSettings{Name: "web", ServiceHost: "127.0.0.1", ServicePort: 3000}}
	if err := ValidateRemoteSnapshot([]RemoteConnection{ok}); err != nil {
		t.Fatalf("a valid entry with settings: %v", err)
	}
	for name, bad := range map[string]func(*RemoteConnection){
		"a local config's": func(c *RemoteConnection) { c.Scope, c.Dir = RemoteScopeLocal, "shop" },
		"another name":     func(c *RemoteConnection) { c.Settings.Name = "api" },
		"a long host":      func(c *RemoteConnection) { c.Settings.ServiceHost = strings.Repeat("h", RemoteMaxFieldLen+1) },
		"a long app":       func(c *RemoteConnection) { c.Settings.App = strings.Repeat("a", RemoteMaxNameLen+1) },
		"a long restart":   func(c *RemoteConnection) { c.Settings.Restart = strings.Repeat("r", RemoteMaxIDLen+1) },
		"a long protocol":  func(c *RemoteConnection) { c.Settings.ServiceProtocol = strings.Repeat("p", RemoteMaxIDLen+1) },
		"a long SNI":       func(c *RemoteConnection) { c.Settings.ServiceSNI = strings.Repeat("s", RemoteMaxFieldLen+1) },
	} {
		c := ok
		s := *ok.Settings
		c.Settings = &s
		bad(&c)
		if ValidateRemoteSnapshot([]RemoteConnection{c}) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if ValidateRemoteSettings(RemoteSettings{}) == nil {
		t.Error("settings with no name were accepted")
	}
	// Every field is always on the wire, so a form sent back unchanged saves
	// what was there.
	b, _ := json.Marshal(RemoteSettings{Name: "web"})
	for _, field := range []string{"app", "service_host", "service_port", "service_protocol", "service_sni",
		"service_tls_verify", "detach", "inspect", "inspect_max_entries", "inspect_max_mb", "restart"} {
		if !strings.Contains(string(b), `"`+field+`":`) {
			t.Errorf("%s is left out of %s", field, b)
		}
	}
}

func TestRemoteMessagesCarryOnlyTheFieldsTheyUse(t *testing.T) {
	b, err := json.Marshal(RemoteMessage{T: RemoteRevoke, Reason: "not_allowed"})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"t":"revoke","reason":"not_allowed"}` {
		t.Fatalf("revoke = %s", b)
	}
}
