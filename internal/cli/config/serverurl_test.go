package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeServerURL(t *testing.T) {
	for in, want := range map[string]string{
		"a.example.com":               "https://a.example.com",
		"https://a.example.com":       "https://a.example.com",
		"https://a.example.com/":      "https://a.example.com",
		"  HTTPS://A.Example.COM/  ":  "https://a.example.com",
		"https://a.example.com:443":   "https://a.example.com",
		"http://a.example.com:80/":    "http://a.example.com",
		"https://a.example.com:8443/": "https://a.example.com:8443",
		"a.example.com:8443":          "https://a.example.com:8443",
		"http://127.0.0.1:18080":      "http://127.0.0.1:18080",
		"http://[::1]:18080/":         "http://[::1]:18080",
		"https://[2001:db8::1]":       "https://[2001:db8::1]",
		"http://localhost":            "http://localhost",
		"https://a.example.com:80":    "https://a.example.com:80", // only the scheme's own default goes
	} {
		got, err := NormalizeServerURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeServerURL(%q) = %q, %v; want %q", in, got, err, want)
		}
		if again, err := NormalizeServerURL(got); err != nil || again != got {
			t.Errorf("not idempotent: %q -> %q, %v", got, again, err)
		}
	}
}

func TestNormalizeServerURLRefusesWhatIsNotAServerAddress(t *testing.T) {
	for _, in := range []string{
		"", "   ", "  not a url !! ", "ftp://a.example.com", "ws://a.example.com",
		"https://", "https://a.example.com/v1", "https://a.example.com?x=1", "https://a.example.com/#f",
		"https://user:pw@a.example.com", "https://a.example.com:notaport",
	} {
		if got, err := NormalizeServerURL(in); !errors.Is(err, ErrInvalidServerURL) {
			t.Errorf("NormalizeServerURL(%q) = %q, %v; want ErrInvalidServerURL", in, got, err)
		}
	}
}

func TestValidateServerName(t *testing.T) {
	for _, ok := range []string{"qa", "https://a.example.com", "work-1", "中文"} {
		if err := ValidateServerName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", " qa", "qa ", "a b", "a\tb", "a\nb"} {
		if err := ValidateServerName(bad); !errors.Is(err, ErrInvalidServerName) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAddServerStoresTheNormalizedAddressAndRefusesTheSameServerTwice(t *testing.T) {
	st := DefaultState()
	if err := st.AddServer(ServerEntry{Name: "a", Host: "HTTPS://A.example.com/"}); err != nil {
		t.Fatal(err)
	}
	if got := st.Servers["a"].Host; got != "https://a.example.com" {
		t.Errorf("host = %q", got)
	}
	err := st.AddServer(ServerEntry{Name: "b", Host: "a.example.com:443"})
	var dup *DuplicateHostError
	if !errors.As(err, &dup) || dup.Existing != "a" {
		t.Fatalf("err = %v, want a DuplicateHostError naming \"a\"", err)
	}
	if _, ok := st.Servers["b"]; ok {
		t.Error("the duplicate was saved anyway")
	}
	if err := st.AddServer(ServerEntry{Name: "c", Host: "not a url"}); !errors.Is(err, ErrInvalidServerURL) {
		t.Errorf("err = %v, want ErrInvalidServerURL", err)
	}
}

func TestSetServerHost(t *testing.T) {
	st := DefaultState()
	_ = st.AddServer(ServerEntry{Name: "a", Host: "a.example.com"})
	_ = st.AddServer(ServerEntry{Name: "b", Host: "b.example.com"})
	if err := st.SetServerHost("a", "https://A2.example.com/"); err != nil || st.Servers["a"].Host != "https://a2.example.com" {
		t.Fatalf("SetServerHost = %v, host %q", err, st.Servers["a"].Host)
	}
	if err := st.SetServerHost("a", "b.example.com"); err == nil {
		t.Error("took the address another server has")
	}
	if err := st.SetServerHost("a", "a2.example.com/"); err != nil {
		t.Errorf("keeping its own address, spelled differently, was refused: %v", err)
	}
	if err := st.SetServerHost("nope", "x.example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestFindServerResolvesAnyWritingOfTheSameAddress(t *testing.T) {
	st := DefaultState()
	_ = st.AddServer(ServerEntry{Name: "https://a.example.com", Host: "a.example.com"})
	_ = st.AddServer(ServerEntry{Name: "qa", Host: "http://127.0.0.1:18480"})
	for arg, want := range map[string]string{
		"https://a.example.com":     "https://a.example.com", // the name itself
		"https://a.example.com/":    "https://a.example.com",
		"A.example.com":             "https://a.example.com",
		"https://A.example.com:443": "https://a.example.com",
		"qa":                        "qa",
		"http://127.0.0.1:18480/":   "qa",
		"127.0.0.1:18480":           "", // https, not the http it was saved as
		"nothere":                   "",
		"not a url":                 "",
	} {
		e, ok := st.FindServer(arg)
		if want == "" {
			if ok {
				t.Errorf("FindServer(%q) found %q, want nothing", arg, e.Name)
			}
			continue
		}
		if !ok || e.Name != want {
			t.Errorf("FindServer(%q) = %q, %v; want %q", arg, e.Name, ok, want)
		}
	}
}

func TestFindServerDoesNotGuessBetweenTwoServersWithOneAddress(t *testing.T) {
	st := DefaultState()
	// A configuration from before duplicates were refused.
	st.Servers["one"] = ServerEntry{Name: "one", Host: "https://a.example.com"}
	st.Servers["two"] = ServerEntry{Name: "two", Host: "https://a.example.com/"}
	if _, ok := st.FindServer("a.example.com"); ok {
		t.Error("guessed which of two servers was meant")
	}
	if e, ok := st.FindServer("two"); !ok || e.Name != "two" {
		t.Error("a name must still work")
	}
}

func TestLoadReadsSavedAddressesInTheNormalizedForm(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QALUM_CONFIG_HOME", dir)
	body := `{"currentServer":"a","servers":{"a":{"name":"a","host":"HTTPS://A.example.com/"},"junk":{"name":"junk","host":"  not a url !! "}}}`
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Servers["a"].Host; got != "https://a.example.com" {
		t.Errorf("host = %q", got)
	}
	if got := st.Servers["junk"].Host; got != "  not a url !! " {
		t.Errorf("an address that cannot be normalized was rewritten to %q", got)
	}
}
