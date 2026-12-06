//go:build integration

package bootstrap

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/developers-homelab/qalum/internal/config"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/pkg/protocol"
)

// audit_session_test.go covers §19.4 against the wired server.
//
// The schema, the session store and the audit service all existed, and none of
// them had a caller in the running server: routing.NewSessionStore was invoked
// only from its own tests, and audit.Record only from the local-login handler
// the router never dispatched to. A full live run -- six tunnels, two rejected
// credentials, several allocations and a refusal -- left both tables empty, so
// all thirteen §19.4 items rested on rows that were never inserted.

func countRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func countEvents(t *testing.T, db *sql.DB, event string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_event WHERE event_type = ?`, event).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", event, err)
	}
	return n
}

// issueCredential provisions a principal and returns an API key for it, the
// tunnel credential a bearer token carries (AUTH-004).
func issueCredential(t *testing.T, ls *liveServer, username string) string {
	t.Helper()
	p, err := ls.deps.LocalAccounts.CreateOrUpdateAccount(context.Background(), username, "pw-"+username+"-longenough", username)
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	secret, hash, err := identity.NewAPIKeySecret()
	if err != nil {
		t.Fatalf("NewAPIKeySecret: %v", err)
	}
	if err := ls.deps.Keys.CreateAPIKey(context.Background(),
		&identity.APIKey{ID: "ak-" + username, PrincipalID: p.ID, Label: "test", CreatedAt: time.Now().UTC()}, hash); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	return secret
}

func writeFrame(ctx context.Context, c *websocket.Conn, f protocol.Frame) error {
	b, err := protocol.Encode(f)
	if err != nil {
		return err
	}
	return c.Write(ctx, websocket.MessageText, b)
}

// dialChannel opens an authenticated Control Channel and registers a prefix,
// returning the connection so the caller can close it when done.
func dialChannel(t *testing.T, ls *liveServer, token, prefix string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(ls.base, "http") + "/connect"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("dial control channel: %v", err)
	}
	c.SetReadLimit(protocol.MaxFrameBytes)
	if err := writeFrame(ctx, c, protocol.Frame{T: protocol.TypeRegister, Proto: protocol.ProtocolVersion, Prefix: prefix}); err != nil {
		t.Fatalf("register: %v", err)
	}
	// Wait for the alloc frame, so the session row exists before we look.
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatalf("alloc frame: %v", err)
	}
	return c
}

func TestTunnelSessionIsRecorded(t *testing.T) {
	// AUD-001/AUD-002: a live tunnel has a row, and it identifies the
	// credential rather than only the principal.
	ls := startServer(t, nil)
	token := issueCredential(t, ls, "alice")

	if n := countRows(t, ls.deps.DB.DB, "session"); n != 0 {
		t.Fatalf("session rows before connecting = %d, want 0", n)
	}

	c := dialChannel(t, ls, token, "demo")
	defer c.Close(websocket.StatusNormalClosure, "bye")

	waitFor(t, func() bool { return countRows(t, ls.deps.DB.DB, "session") == 1 },
		"no session row was written for a live tunnel")

	var principalID, credentialID, requested, allocated string
	var endedAt sql.NullString
	err := ls.deps.DB.DB.QueryRow(
		`SELECT principal_id, credential_id, requested_prefix, allocated_prefix, ended_at FROM session`).
		Scan(&principalID, &credentialID, &requested, &allocated, &endedAt)
	if err != nil {
		t.Fatalf("read session: %v", err)
	}
	if credentialID == "" {
		t.Error("credential_id is empty; AUD-001 wants the credential, not only the principal")
	}
	if principalID == "" {
		t.Error("principal_id is empty")
	}
	if requested != "demo" || allocated != "demo" {
		t.Errorf("prefixes = requested %q allocated %q, want demo/demo", requested, allocated)
	}
	if endedAt.Valid && endedAt.String != "" {
		t.Errorf("ended_at = %q while the tunnel is open", endedAt.String)
	}
}

func TestSessionIsClosedWhenTheChannelGoes(t *testing.T) {
	// AUD-001: session duration is answerable by query, which needs an
	// ended_at to answer with.
	ls := startServer(t, nil)
	token := issueCredential(t, ls, "alice")

	c := dialChannel(t, ls, token, "demo")
	waitFor(t, func() bool { return countRows(t, ls.deps.DB.DB, "session") == 1 }, "no session row")
	_ = c.Close(websocket.StatusNormalClosure, "bye")

	waitFor(t, func() bool {
		var ended sql.NullString
		if err := ls.deps.DB.DB.QueryRow(`SELECT ended_at FROM session`).Scan(&ended); err != nil {
			return false
		}
		return ended.Valid && ended.String != ""
	}, "the session row never got an ended_at after the channel closed")

	var reason string
	if err := ls.deps.DB.DB.QueryRow(`SELECT end_reason FROM session`).Scan(&reason); err != nil {
		t.Fatalf("read end_reason: %v", err)
	}
	if reason == "" {
		t.Error("end_reason is empty; AUD-002 distinguishes how a session ended")
	}
}

func TestFailedChannelAuthIsAudited(t *testing.T) {
	// AUD-006: failed attempts belong in the audit record, not only the log.
	// A log line does not survive rotation and is not part of the trail.
	ls := startServer(t, nil)

	url := "ws" + strings.TrimPrefix(ls.base, "http") + "/connect"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer not-a-credential"}},
	}); err == nil {
		t.Fatal("a bad credential upgraded the channel")
	}

	waitFor(t, func() bool { return countEvents(t, ls.deps.DB.DB, "auth_failure") >= 1 },
		"a rejected credential produced no auth_failure audit event")
}

func TestSuccessfulAuthAndPrefixClaimAreAudited(t *testing.T) {
	ls := startServer(t, nil)
	token := issueCredential(t, ls, "alice")

	c := dialChannel(t, ls, token, "demo")
	defer c.Close(websocket.StatusNormalClosure, "bye")

	for _, event := range []string{"auth_success", "prefix_claimed"} {
		waitFor(t, func() bool { return countEvents(t, ls.deps.DB.DB, event) >= 1 },
			"no "+event+" audit event")
	}
}

func TestAuditChainVerifiesAfterARealRun(t *testing.T) {
	// AUD-011: the trail the running server writes must verify, not only one
	// assembled inside a unit test.
	ls := startServer(t, nil)
	token := issueCredential(t, ls, "alice")
	c := dialChannel(t, ls, token, "demo")
	waitFor(t, func() bool { return countRows(t, ls.deps.DB.DB, "audit_event") >= 2 }, "no audit events")
	_ = c.Close(websocket.StatusNormalClosure, "bye")

	broken, err := ls.deps.Audit.VerifyChain(context.Background())
	if err != nil {
		t.Fatalf("verify chain: %v", err)
	}
	if broken != "" {
		t.Fatalf("the audit chain breaks at %s after a real run", broken)
	}
}

func TestOpenSessionsAreReconciledAtStartup(t *testing.T) {
	// AUD-002: a server killed mid-session leaves rows with no ended_at. After
	// a restart an open row must mean a live tunnel and nothing else.
	ls := startServer(t, nil)
	token := issueCredential(t, ls, "alice")
	c := dialChannel(t, ls, token, "demo")
	waitFor(t, func() bool { return countRows(t, ls.deps.DB.DB, "session") == 1 }, "no session row")

	// Simulate an unclean stop by reopening the row the close path stamped.
	_ = c.CloseNow()
	db := ls.deps.DB.DB
	waitFor(t, func() bool {
		_, err := db.Exec(`UPDATE session SET ended_at = NULL, end_reason = ''`)
		return err == nil
	}, "could not reopen the session row")

	if err := ls.deps.Sessions.ReconcileOpenSessions(context.Background(), "server_restart"); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var ended sql.NullString
	var reason string
	if err := db.QueryRow(`SELECT ended_at, end_reason FROM session`).Scan(&ended, &reason); err != nil {
		t.Fatalf("read session: %v", err)
	}
	if !ended.Valid || ended.String == "" {
		t.Fatal("an orphaned session row was left open after reconciliation")
	}
	if reason == "" {
		t.Error("the reconciled row has no end_reason")
	}
}

func TestNoCredentialSecretReachesTheAuditStore(t *testing.T) {
	// AUD-016: the trail records what happened, never the secret it happened
	// with.
	ls := startServer(t, nil)
	token := issueCredential(t, ls, "alice")
	c := dialChannel(t, ls, token, "demo")
	defer c.Close(websocket.StatusNormalClosure, "bye")
	waitFor(t, func() bool { return countRows(t, ls.deps.DB.DB, "audit_event") >= 2 }, "no audit events")

	rows, err := ls.deps.DB.DB.Query(`SELECT detail FROM audit_event`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if strings.Contains(detail, token) {
			t.Fatalf("audit detail carries the credential secret: %s", detail)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
}

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(msg)
}

func TestReclaimUpdatesTheExistingSession(t *testing.T) {
	// AUD-003: a reconnect inside the grace window continues the tunnel, so it
	// continues the session row rather than opening a second one for the same
	// hostname. Two rows would make "how long was demo.tunnel published" a
	// question with two answers.
	ls := startServer(t, func(c *config.Config) {
		c.Tunnels.GracePeriod = 30 * time.Second
	})
	token := issueCredential(t, ls, "alice")

	c1 := dialChannel(t, ls, token, "demo")
	waitFor(t, func() bool { return countRows(t, ls.deps.DB.DB, "session") == 1 }, "no session row")

	var firstID string
	if err := ls.deps.DB.DB.QueryRow(`SELECT id FROM session`).Scan(&firstID); err != nil {
		t.Fatalf("read session id: %v", err)
	}

	// Drop the channel: the prefix goes into grace, the row gets an end time.
	_ = c1.CloseNow()
	waitFor(t, func() bool {
		var ended sql.NullString
		_ = ls.deps.DB.DB.QueryRow(`SELECT ended_at FROM session`).Scan(&ended)
		return ended.Valid && ended.String != ""
	}, "the session row was not closed when the channel dropped")

	// Reconnect on the same credential, inside the window.
	c2 := dialChannel(t, ls, token, "demo")
	defer c2.Close(websocket.StatusNormalClosure, "bye")

	waitFor(t, func() bool {
		var ended sql.NullString
		_ = ls.deps.DB.DB.QueryRow(`SELECT ended_at FROM session`).Scan(&ended)
		return !ended.Valid || ended.String == ""
	}, "the reclaimed session was not reopened")

	if n := countRows(t, ls.deps.DB.DB, "session"); n != 1 {
		t.Fatalf("session rows after a reclaim = %d, want 1", n)
	}
	var secondID string
	if err := ls.deps.DB.DB.QueryRow(`SELECT id FROM session`).Scan(&secondID); err != nil {
		t.Fatalf("read session id: %v", err)
	}
	if secondID != firstID {
		t.Fatalf("session id changed on reclaim: %s then %s", firstID, secondID)
	}
}
