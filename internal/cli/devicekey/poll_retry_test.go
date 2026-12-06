package devicekey

import (
	"context"
	"errors"
	"testing"
)

func TestOnlyFailuresToGetAnAnswerAreTransient(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&ResponseError{Status: 503}, true},
		{&ResponseError{Status: 502}, true},
		{&ResponseError{Status: 404}, false},
		{&ResponseError{Status: 400}, false},
		{errors.New("devicekey: response is not JSON"), false},
		{context.Canceled, false},
		{nil, false},
	} {
		if got := Transient(tc.err); got != tc.want {
			t.Errorf("Transient(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestAnAccountIsShownByWhatItsOwnerCannotChoose(t *testing.T) {
	// A display name comes from the IdP's `name` claim: the account's owner
	// picks it. Shown first, or alone, it could pass for somebody else.
	for _, tc := range []struct {
		acct Account
		want string
	}{
		{Account{ID: "p1", DisplayName: "Morgan Chen", Name: "morgan"}, "morgan (Morgan Chen)"},
		{Account{ID: "p2", DisplayName: "alice@corp.example"}, "p2 (alice@corp.example)"},
		{Account{ID: "p3", DisplayName: "Eve\x1b[8m hidden‮"}, "p3 (Eve[8m hidden)"},
		{Account{ID: "p4", Name: "dev"}, "dev"},
	} {
		if got := tc.acct.String(); got != tc.want {
			t.Errorf("%+v.String() = %q, want %q", tc.acct, got, tc.want)
		}
	}
}
