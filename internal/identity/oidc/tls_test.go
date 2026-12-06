package oidc

import (
	"errors"
	"reflect"
	"testing"
)

func TestParseScopes(t *testing.T) {
	got := ParseScopes("groups, offline_access  openid\ngroups")
	if want := []string{"groups", "offline_access", "openid"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseScopes = %v, want %v", got, want)
	}
	if got := ParseScopes("  "); len(got) != 0 {
		t.Fatalf("blank must give no scopes, got %v", got)
	}
}

func TestValidateRejectsUnparsableCA(t *testing.T) {
	in := Input{ID: "p", ClientID: "c", Issuer: "https://idp.example.com", CAPEM: "not a certificate"}
	if err := validate(in, true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("validate = %v, want ErrInvalid", err)
	}
}
