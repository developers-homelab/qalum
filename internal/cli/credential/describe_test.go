package credential

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/devicekey"
)

func TestCredentialMetadataNeverCarriesKeyMaterial(t *testing.T) {
	key, err := devicekey.NewKey("work")
	if err != nil {
		t.Fatal(err)
	}
	key.KeyID = "dk-approved"
	key.Account = &devicekey.Account{ID: "p-1", Name: "alice"}
	row := DescribeKey("work", "https://example.test", key, nil)
	if !row.Stored || row.State != "approved" || row.KeyID != key.KeyID || row.Account.Name != "alice" || !strings.HasPrefix(row.Fingerprint, "SHA256:") {
		t.Fatalf("unexpected public metadata: %+v", row)
	}
	raw, _ := json.Marshal(row)
	for _, secret := range []string{key.PrivateKey, key.PublicKey, "private_key", "public_key"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("credential metadata contains key material")
		}
	}
	key.KeyID = ""
	if got := DescribeKey("work", "https://example.test", key, nil); got.State != "pending" {
		t.Fatalf("state=%s", got.State)
	}
	if got := DescribeKey("another-server", "https://example.test", key, nil); got.State != "invalid" || got.Fingerprint != "" {
		t.Fatal("a key for another server was reported usable")
	}
}

func TestCredentialMetadataDistinguishesMissingAndUnusable(t *testing.T) {
	for _, item := range []struct {
		err    error
		state  string
		stored bool
	}{
		{devicekey.ErrNoKey, "none", false}, {errors.New("sensitive parse detail"), "invalid", true},
	} {
		row := DescribeKey("work", "https://example.test", nil, item.err)
		if row.State != item.state || row.Stored != item.stored || strings.Contains(row.Problem, "sensitive") {
			t.Fatalf("unexpected metadata: %+v", row)
		}
	}
	key, _ := devicekey.NewKey("work")
	other, _ := devicekey.NewKey("work")
	key.PrivateKey = other.PrivateKey
	if DescribeKey("work", "https://example.test", key, nil).State != "invalid" {
		t.Fatal("mismatched key pair accepted")
	}
}
