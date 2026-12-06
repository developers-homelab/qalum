package daemon

import (
	"testing"
)

// --- version negotiation -----------------------------------------------------------

func TestNegotiatePicksTheNewestVersionBothSidesSpeak(t *testing.T) {
	v := mustAPIVersion
	for _, tc := range []struct {
		name       string
		cmin, cmax apiVersion
		dmin, dmax apiVersion
		want       string
		overlap    bool
	}{
		{"same range", v("1.0"), v("1.0"), v("1.0"), v("1.0"), "1.0", true},
		{"daemon older", v("1.0"), v("1.2"), v("1.0"), v("1.1"), "1.1", true},
		{"client older", v("1.0"), v("1.1"), v("1.0"), v("1.3"), "1.1", true},
		{"ranges overlap partly", v("1.2"), v("1.4"), v("1.0"), v("1.3"), "1.3", true},
		{"ranges touch at one version", v("1.0"), v("1.2"), v("1.2"), v("1.4"), "1.2", true},
		{"minor compared as a number", v("1.0"), v("1.10"), v("1.0"), v("1.9"), "1.9", true},
		{"major outranks minor", v("1.0"), v("2.0"), v("1.0"), v("1.99"), "1.99", true},
		{"client entirely newer", v("2.0"), v("2.1"), v("1.0"), v("1.5"), "", false},
		{"daemon entirely newer", v("1.0"), v("1.1"), v("1.2"), v("1.3"), "", false},
	} {
		got, ok := negotiate(tc.cmin, tc.cmax, tc.dmin, tc.dmax)
		if ok != tc.overlap {
			t.Errorf("%s: negotiate overlap = %v, want %v", tc.name, ok, tc.overlap)
			continue
		}
		if ok && got.String() != tc.want {
			t.Errorf("%s: negotiate = %s, want %s", tc.name, got, tc.want)
		}
	}
}
