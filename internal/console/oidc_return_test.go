package console

import (
	"testing"
)

func TestConsoleReturnPathKeepsTheRouteAndNothingElse(t *testing.T) {
	for in, want := range map[string]string{
		"/devices/approve?handle=abc": "/devices/approve?handle=abc",
		"/credentials":                "/credentials",
		"/credentials#section":        "/credentials",
		"":                            "",
		"/":                           "/",
		"//evil.example":              "",
		"/\\evil":                     "",
		"http://evil.example":         "",
		"/a/../b":                     "",
	} {
		if got := consoleReturnPath(in); got != want {
			t.Errorf("consoleReturnPath(%q) = %q, want %q", in, got, want)
		}
	}
}
