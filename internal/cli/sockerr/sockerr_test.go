package sockerr

import (
	"errors"
	"net"
	"testing"
)

func TestOtherErrorsAreNeither(t *testing.T) {
	for _, err := range []error{
		nil,
		errors.New("connection reset by peer"), // text alone says nothing
		&net.DNSError{Err: "no such host", Name: "nosuch.invalid", IsNotFound: true},
	} {
		if Refused(err) || Dropped(err) {
			t.Errorf("%v: Refused %v, Dropped %v; want neither", err, Refused(err), Dropped(err))
		}
	}
}
