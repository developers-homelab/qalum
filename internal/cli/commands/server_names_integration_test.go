//go:build integration

package commands

import (
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// --- login names a new server once it has succeeded ---

func TestLoginSavesANewServerUnderItsAddressWhenNobodyIsAsked(t *testing.T) {
	isolatedHome(t)
	srv := newRegistrationServer(t, "approved", "k-1")

	if _, err := runCmd(t, "login", srv.URL+"/", "--no-browser"); err != nil {
		t.Fatal(err)
	}
	st := loadState(t)
	if _, ok := st.Servers[srv.URL]; !ok || len(st.Servers) != 1 {
		t.Fatalf("servers = %v, want one named %q (the address, without the trailing slash)", st.Servers, srv.URL)
	}
	if st.CurrentServer != srv.URL {
		t.Errorf("current = %q", st.CurrentServer)
	}
	if _, err := devicekey.NewStore(deviceKeyDir()).Load(srv.URL); err != nil {
		t.Errorf("no key under that name: %v", err)
	}
}

func TestLoginNameFlagNamesTheServer(t *testing.T) {
	isolatedHome(t)
	srv := newRegistrationServer(t, "approved", "k-1")
	if _, err := runCmd(t, "login", srv.URL, "--no-browser", "--name", "qa"); err != nil {
		t.Fatal(err)
	}
	st := loadState(t)
	if e, ok := st.Servers["qa"]; !ok || e.Host != srv.URL || st.CurrentServer != "qa" {
		t.Fatalf("servers = %v, current %q", st.Servers, st.CurrentServer)
	}
	if k, err := devicekey.NewStore(deviceKeyDir()).Load("qa"); err != nil || k.KeyID != "k-1" || k.Server != "qa" {
		t.Errorf("key = %+v, %v", k, err)
	}
}

func TestLoginAsksForTheNameAfterApprovalAndOffersTheAddress(t *testing.T) {
	isolatedHome(t)
	srv := newRegistrationServer(t, "approved", "k-1")

	_, stderr, err := runLoginWithInput(t, "my box\nqa\n", "--interactive", "login", srv.URL, "--no-browser")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "["+srv.URL+"]") {
		t.Errorf("the prompt does not offer the address as the default:\n%s", stderr)
	}
	if !strings.Contains(stderr, "cannot be used as a server name") {
		t.Errorf("a name with a space was not refused:\n%s", stderr)
	}
	if _, ok := loadState(t).Servers["qa"]; !ok {
		t.Fatalf("servers = %v, want the one typed second", loadState(t).Servers)
	}
}

func TestLoginEmptyAnswerTakesTheAddressAndNoAnswerDoesNotLoseTheLogin(t *testing.T) {
	for name, input := range map[string]string{"empty line": "\n", "input ends": ""} {
		t.Run(name, func(t *testing.T) {
			isolatedHome(t)
			srv := newRegistrationServer(t, "approved", "k-1")
			if _, _, err := runLoginWithInput(t, input, "--interactive", "login", srv.URL, "--no-browser"); err != nil {
				t.Fatal(err)
			}
			if _, ok := loadState(t).Servers[srv.URL]; !ok {
				t.Fatalf("servers = %v, want one named by its address", loadState(t).Servers)
			}
			if k, err := devicekey.NewStore(deviceKeyDir()).Load(srv.URL); err != nil || k.KeyID != "k-1" {
				t.Errorf("the approved key was lost: %+v, %v", k, err)
			}
		})
	}
}

func TestLoginAsksAgainForANameThatIsTaken(t *testing.T) {
	isolatedHome(t)
	addServer(t, "qa", "https://other.example.com")
	srv := newRegistrationServer(t, "approved", "k-1")
	_, stderr, err := runLoginWithInput(t, "qa\nstaging\n", "--interactive", "login", srv.URL, "--no-browser")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "already saved") {
		t.Errorf("a taken name was not refused:\n%s", stderr)
	}
	st := loadState(t)
	if _, ok := st.Servers["staging"]; !ok || st.Servers["qa"].Host != "https://other.example.com" {
		t.Fatalf("servers = %v", st.Servers)
	}
}

func TestLoginTakesASavedServerByAnyWritingOfItsAddress(t *testing.T) {
	isolatedHome(t)
	srv := newRegistrationServer(t, "approved", "k-1")
	addServer(t, "qa", srv.URL)

	if _, err := runCmd(t, "login", srv.URL+"/", "--no-browser"); err != nil {
		t.Fatal(err)
	}
	st := loadState(t)
	if len(st.Servers) != 1 || st.CurrentServer != "qa" {
		t.Fatalf("servers = %v, current %q; want the saved qa and no second entry", st.Servers, st.CurrentServer)
	}
	if _, err := devicekey.NewStore(deviceKeyDir()).Load("qa"); err != nil {
		t.Errorf("the key was not filed under the saved name: %v", err)
	}

	_, err := runCmd(t, "login", srv.URL, "--no-browser", "--name", "other")
	if err == nil {
		t.Fatal("--name was accepted for a server that is already saved")
	}
	assertExitCode(t, err, exitcode.UsageConfigError)
}
