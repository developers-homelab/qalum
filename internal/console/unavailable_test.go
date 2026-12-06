//go:build integration

package console

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// unreachableCache answers every signed request the way the device-key path
// does when the cache holding challenges has gone away.
type unreachableCache struct{}

func (unreachableCache) AuthenticateDeviceKeyRequest(context.Context, string, []byte, []byte,
	string, string, []byte) (*identity.Credential, error) {
	return nil, fmt.Errorf("consume challenge: %w: connection refused", identity.ErrUnavailable)
}

func TestASignedRequestTheServerCannotCheckIsA503NotALoginAgain(t *testing.T) {
	a := newAPIHarness(t)
	handler := &Handler{
		Sessions:     a.svc,
		Logger:       discardLogger(),
		PollInterval: 5 * time.Second,
		Admin:        a.principals,
		DeviceAuth:   unreachableCache{},
	}
	srv := httptest.NewServer(handler.Routes())
	t.Cleanup(srv.Close)

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/console/me", nil)
	req.Header.Set(protocol.HeaderDeviceKeyID, "dk-1")
	req.Header.Set(protocol.HeaderChallenge, "AAAA")
	req.Header.Set(protocol.HeaderSignature, "AAAA")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: a 401 tells the CLI to log in again, and its key is fine", resp.StatusCode)
	}
	var doc struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&doc)
	if doc.Error != "unavailable" {
		t.Errorf("error = %q, want unavailable", doc.Error)
	}
}
