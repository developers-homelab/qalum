package config

import (
	"strings"
	"testing"
)

func TestTheDatabaseURLIsAKeyEverySourceCanSet(t *testing.T) {
	found := false
	for _, k := range Keys() {
		if k == "database.url" {
			found = true
		}
	}
	if !found {
		t.Fatal("Keys() does not list database.url, so the environment and the command line cannot set it")
	}
	if got, want := EnvName("database.url"), "QALUM__DATABASE__URL"; got != want {
		t.Errorf("EnvName(database.url) = %q, want %q", got, want)
	}
}

func TestAnEmptyDatabaseURLKeepsTheEmbeddedDatabase(t *testing.T) {
	cfg := Default()
	if cfg.Database.URL != "" {
		t.Fatalf("default database.url = %q, want empty", cfg.Database.URL)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestTheDatabaseURLFormsAreAccepted(t *testing.T) {
	for _, u := range []string{
		"postgres://qalum:secret@db.example.com:5432/qalum",
		"postgresql://qalum@127.0.0.1/qalum?sslmode=require",
		"mysql://qalum:secret@db.example.com:3306/qalum?tls=true",
	} {
		cfg := Default()
		cfg.Database.URL = u
		if err := cfg.Validate(); err != nil {
			t.Errorf("Validate(%q): %v", u, err)
		}
	}
}

func TestADatabaseURLWithAnotherSchemeIsRefusedWithoutItsPassword(t *testing.T) {
	for _, u := range []string{
		"http://qalum:hunter2@db.example.com:3306/qalum",
		"postgres://qalum:hunter2@",
		"postgres://qalum:hunter2@[::1",
	} {
		cfg := Default()
		cfg.Database.URL = u
		err := cfg.Validate()
		if err == nil {
			t.Errorf("Validate accepted %q", u)
			continue
		}
		if !strings.Contains(err.Error(), "database.url") {
			t.Errorf("err = %v, want it to name database.url", err)
		}
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("err = %v, echoes the password", err)
		}
	}
}

func TestTheDatabaseURLIsShownWithoutUserInformationOrQuery(t *testing.T) {
	for in, want := range map[string]string{
		"postgres://qalum:hunter2@db.example.com:5432/qalum?sslmode=require&password=hunter2": "postgres://db.example.com:5432/qalum",
		"postgresql://hunter2@db.example.com/qalum":                                           "postgresql://db.example.com/qalum",
		"hunter2":                             "(not a database URL)",
		"http://u:hunter2@h:3306/d":           "(not a database URL)",
		"mysql://u:hunter2@h:3306/d?tls=true": "mysql://h:3306/d",
		"postgres://qalum:hunter2@":           "(not a database URL)",
	} {
		got := RedactedDatabaseURL(in)
		if got != want {
			t.Errorf("RedactedDatabaseURL(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(got, "hunter2") {
			t.Errorf("RedactedDatabaseURL(%q) = %q, echoes the password", in, got)
		}
	}
}
