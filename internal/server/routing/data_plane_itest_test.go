package routing

import (
	"bytes"
	"io"
)

// IsReservedStub is a simple reserved-label predicate for tests.
var IsReservedStub = func(prefix string) bool {
	return IsReserved(prefix, DefaultReservedLabels())
}

var _ io.Reader = (*bytes.Buffer)(nil)
