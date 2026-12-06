package protocol

import (
	"reflect"
	"strings"
	"testing"
)

// RM-080: a Remote command acts on one connection and never on the device's
// servers. A server able to add, change or remove servers, or to choose which
// one is current, could rewrite the trust its own Remote rests on.
func TestRemoteActionsActOnlyOnConnections(t *testing.T) {
	for _, a := range []string{RemoteOpen, RemoteClose, RemoteCreate, RemoteUpdate, RemoteDelete} {
		if !IsRemoteAction(a) {
			t.Errorf("IsRemoteAction(%q) = false, want true", a)
		}
	}
	for _, a := range []string{"", "server", "add_server", "create_server", "update_server", "delete_server",
		"remove_server", "use_server", "current_server", "set_current_server", "OPEN", "revoke"} {
		if IsRemoteAction(a) {
			t.Errorf("IsRemoteAction(%q) = true; a Remote command must not act on servers or carry other actions", a)
		}
	}
}

func TestRemoteSettingsCarryNoServer(t *testing.T) {
	typ := reflect.TypeOf(RemoteSettings{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		if strings.Contains(strings.ToLower(f.Name), "server") || strings.Contains(strings.ToLower(tag), "server") {
			t.Errorf("RemoteSettings.%s (json %q): a connection set from Remote names no server (RM-080, CD-126)", f.Name, tag)
		}
	}
}
