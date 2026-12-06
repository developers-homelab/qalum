package sqlitestore

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
)

func TestTwoMintedSecretsDiffer(t *testing.T) {
	a, ah, err := identity.NewAPIKeySecret()
	if err != nil {
		t.Fatalf("NewAPIKeySecret: %v", err)
	}
	b, bh, err := identity.NewAPIKeySecret()
	if err != nil {
		t.Fatalf("NewAPIKeySecret: %v", err)
	}
	if a == b || ah == bh {
		t.Fatal("two mints produced the same secret")
	}
}
