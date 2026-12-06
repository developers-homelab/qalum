//go:build integration

package commands

import (
	"net/http"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// admin_audit_test.go covers `admin audit archive` (ID-067) and what
// `admin audit verify` says about archives (ID-066).

func TestArchiveDryRunAsksNothingAndSaysSo(t *testing.T) {
	isolatedHome(t)
	got := recordingAdminServer(t)
	if _, _, err := runCLI(t, "admin", "audit", "archive", "--dry-run", "--server", "work"); err != nil {
		t.Fatalf("archive --dry-run: %v", err)
	}
	want := `POST /v1/console/admin/audit/archive {"before":"","dry_run":true}`
	if len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("sent %v, want %q", *got, want)
	}
}

func TestArchiveWithoutForceIsRefusedWhenNobodyCanConfirm(t *testing.T) {
	// It moves records out of the trail: CD-032, like every command that
	// removes something.
	isolatedHome(t)
	got := recordingAdminServer(t)
	_, _, err := runCLI(t, "admin", "audit", "archive", "--before", "2026-01-01T00:00:00Z", "--server", "work")
	assertExitCode(t, err, exitcode.UsageConfigError)
	if len(*got) != 0 {
		t.Fatalf("sent %v before anybody confirmed", *got)
	}
}

func TestArchiveWithForceSendsTheDate(t *testing.T) {
	isolatedHome(t)
	got := recordingAdminServer(t)
	if _, _, err := runCLI(t, "admin", "audit", "archive", "--before", "2026-01-01T00:00:00Z", "--force", "--server", "work"); err != nil {
		t.Fatalf("archive --force: %v", err)
	}
	want := `POST /v1/console/admin/audit/archive {"before":"2026-01-01T00:00:00Z","dry_run":false}`
	if len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("sent %v, want %q", *got, want)
	}
}

func TestVerifyReportsTheArchivesAndTheBoundary(t *testing.T) {
	for _, tc := range []struct {
		body     string
		want     []string
		exitCode int
	}{
		{`{"intact":true,"starts_at_seq":41,"archived_through_seq":40,"archives":{"files":2,"intact":true}}`,
			[]string{"intact (it starts at seq 41, after records archived through seq 40)", "the archives check out (2 files)"}, 0},
		{`{"intact":false,"starts_at_seq":41,"archived_through_seq":40,"archives":{"files":2,"intact":false,"first_broken_file":"audit-000000000001-000000000020.jsonl","reason":"the file's SHA-256 is not the manifest's"}}`,
			[]string{"the archive audit-000000000001-000000000020.jsonl does not check out: the file's SHA-256 is not the manifest's"}, exitcode.Unspecified},
	} {
		isolatedHome(t)
		pagingServer(t, func(*http.Request) (http.Header, string) { return nil, tc.body })
		out, _, err := runCLI(t, "admin", "audit", "verify", "--server", "work")
		if tc.exitCode == 0 && err != nil {
			t.Fatalf("verify: %v", err)
		}
		if tc.exitCode != 0 {
			assertExitCode(t, err, tc.exitCode)
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("verify printed %q, want it to contain %q", out, w)
			}
		}
	}
}
