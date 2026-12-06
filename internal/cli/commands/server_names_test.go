package commands

import (
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// server_names_test.go: a server address has one stored form, and a server
// can be named by any writing of it.

func TestServerAddRefusesWhatIsNotAnAddressAndSavesTheNormalizedForm(t *testing.T) {
	isolatedHome(t)
	for _, host := range []string{"  not a url !! ", "ftp://a.example.com", "https://a.example.com/v1", "https://u:p@a.example.com"} {
		_, err := runCmd(t, "config", "server", "add", "bad", "--host", host)
		if err == nil {
			t.Errorf("--host %q was accepted", host)
			continue
		}
		assertExitCode(t, err, exitcode.UsageConfigError)
	}
	if n := len(loadState(t).Servers); n != 0 {
		t.Fatalf("%d servers were saved from refused input", n)
	}

	if _, err := runCmd(t, "config", "server", "add", "a", "--host", "HTTPS://A.example.com:443/"); err != nil {
		t.Fatal(err)
	}
	if got := loadState(t).Servers["a"].Host; got != "https://a.example.com" {
		t.Errorf("saved host = %q, want the normalized form", got)
	}
}

func TestServerAddRefusesAnAddressThatIsAlreadySaved(t *testing.T) {
	isolatedHome(t)
	addServer(t, "a", "https://a.example.com")
	_, err := runCmd(t, "config", "server", "add", "b", "--host", "a.example.com/")
	if err == nil || !strings.Contains(err.Error(), `"a"`) {
		t.Fatalf("err = %v, want it to name the existing server a", err)
	}
	assertExitCode(t, err, exitcode.UsageConfigError)
	if _, ok := loadState(t).Servers["b"]; ok {
		t.Error("the duplicate was saved")
	}
}

func TestServerCommandsTakeAnyWritingOfTheAddress(t *testing.T) {
	isolatedHome(t)
	st := config.DefaultState()
	_ = st.AddServer(config.ServerEntry{Name: "https://a.example.com", Host: "a.example.com"})
	_ = st.AddServer(config.ServerEntry{Name: "other", Host: "o.example.com"})
	saveState(t, st)

	if _, err := runCmd(t, "config", "server", "use", "HTTPS://A.example.com/"); err != nil {
		t.Fatalf("use: %v", err)
	}
	if got := loadState(t).CurrentServer; got != "https://a.example.com" {
		t.Errorf("current = %q, want the saved name", got)
	}
	if _, err := runCmd(t, "config", "server", "modify", "a.example.com", "--host", "a2.example.com"); err != nil {
		t.Fatalf("modify: %v", err)
	}
	if got := loadState(t).Servers["https://a.example.com"].Host; got != "https://a2.example.com" {
		t.Errorf("host = %q", got)
	}
	if _, err := runCmd(t, "config", "server", "remove", "https://a2.example.com/", "--force"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, ok := loadState(t).Servers["https://a.example.com"]; ok {
		t.Error("remove by address left the server")
	}
}

func TestLoginRefusesABadAddressBeforeAnythingIsSent(t *testing.T) {
	isolatedHome(t)
	for _, arg := range []string{"not a url", "ftp://a.example.com", "https://a.example.com/path"} {
		_, err := runCmd(t, "login", arg, "--no-browser")
		if err == nil {
			t.Errorf("login %q went ahead", arg)
			continue
		}
		assertExitCode(t, err, exitcode.UsageConfigError)
	}
	if n := len(loadState(t).Servers); n != 0 {
		t.Errorf("%d servers saved from a refused login", n)
	}
}

func TestLogoutOfOneSpellingDoesNotTouchAnotherServersKey(t *testing.T) {
	// The collision this exists for: two names of one shape shared a key file,
	// so logging out of one removed the credential of the other.
	isolatedHome(t)
	store := devicekey.NewStore(deviceKeyDir())
	for name, id := range map[string]string{"https://a.example.com": "key-a", "HTTPS://A.example.com": "key-b"} {
		k, err := store.Generate(name)
		if err != nil {
			t.Fatal(err)
		}
		k.KeyID = id
		if err := store.Save(k); err != nil {
			t.Fatal(err)
		}
	}
	st := config.DefaultState()
	st.Servers["https://a.example.com"] = config.ServerEntry{Name: "https://a.example.com", Host: "https://a.example.com"}
	st.Servers["HTTPS://A.example.com"] = config.ServerEntry{Name: "HTTPS://A.example.com", Host: "https://b.example.com"}
	saveState(t, st)

	if _, err := runCmd(t, "logout", "HTTPS://A.example.com"); err != nil {
		t.Fatal(err)
	}
	if k, err := store.Load("https://a.example.com"); err != nil || k.KeyID != "key-a" {
		t.Errorf("the key of the other server is gone: %+v, %v", k, err)
	}
	if _, err := store.Load("HTTPS://A.example.com"); err == nil {
		t.Error("the key logout was asked to remove is still there")
	}
}
