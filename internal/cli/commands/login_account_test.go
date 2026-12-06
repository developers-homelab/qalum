package commands

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

// answer writes an error envelope with status and message.
func answer(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": http.StatusText(status), "code": status, "message": message})
}

func addServer(t *testing.T, name, host string) {
	t.Helper()
	st := config.DefaultState()
	if err := st.AddServer(config.ServerEntry{Name: name, Host: host}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(st); err != nil {
		t.Fatal(err)
	}
}
