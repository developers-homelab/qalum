//go:build integration

package console

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/migrations"
	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/sqlitestore"
)

// discardLogger keeps test output about the code under test, not about the
// warnings it logs on purpose.
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// service_test.go drives the session lifecycle against the real store and the
// real principal store, because the properties under test are about what the
// database says at the moment of a request. A fake store could be made to
// agree with any of them.

const (
	testAccessTTL  = 5 * time.Minute
	testSessionTTL = 24 * time.Hour
	testIdle       = time.Hour
)

// clock is a settable time source. Tests advance it rather than sleeping.
type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

// recordedEvent is one audit row as the fake recorder saw it.
type recordedEvent struct {
	principalID string
	eventType   string
	detail      map[string]interface{}
}

type fakeAudit struct{ events []recordedEvent }

func (f *fakeAudit) Record(_ context.Context, principalID, _, eventType string, detail map[string]interface{}) error {
	f.events = append(f.events, recordedEvent{principalID: principalID, eventType: eventType, detail: detail})
	return nil
}

func (f *fakeAudit) countOf(eventType string) int {
	n := 0
	for _, e := range f.events {
		if e.eventType == eventType {
			n++
		}
	}
	return n
}

type harness struct {
	svc        *Service
	store      *EntStore
	principals *sqlitestore.PrincipalStore
	audit      *fakeAudit
	clock      *clock
	db         *db.Store
	key        []byte
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	return newHarnessOn(t, dbtest.Open(t, schema))
}

// newHarnessAt opens the SQLite database at path, for a test that reopens it.
func newHarnessAt(t *testing.T, path string) *harness {
	t.Helper()
	schema, err := migrations.Schema()
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	store, err := db.Open(context.Background(), path, schema)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return newHarnessOn(t, store)
}

func newHarnessOn(t *testing.T, store *db.Store) *harness {
	t.Helper()
	ctx := context.Background()
	key, err := store.SecretKey(ctx, db.SecretConsoleJWTKey)
	if err != nil {
		t.Fatalf("SecretKey: %v", err)
	}
	clk := &clock{t: time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)}
	issuer, err := NewTokenIssuer(key, "https://control.example.com", testAccessTTL, clk.now)
	if err != nil {
		t.Fatalf("NewTokenIssuer: %v", err)
	}
	ps := sqlitestore.NewPrincipalStore(store.Ent)
	rec := &fakeAudit{}
	cs := NewEntStore(store.Ent)
	svc, err := NewService(cs, ps, issuer, rec, discardLogger(), Options{
		SessionTTL:  testSessionTTL,
		IdleTimeout: testIdle,
	}, clk.now)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return &harness{svc: svc, store: cs, principals: ps, audit: rec, clock: clk, db: store, key: key}
}

// principal inserts an active principal to open sessions for.
func (h *harness) principal(t *testing.T, subject string) *identity.Principal {
	t.Helper()
	p := &identity.Principal{
		ID:        "pr-" + subject,
		Issuer:    "local",
		Subject:   subject,
		Status:    identity.StatusActive,
		CreatedAt: h.clock.now(),
	}
	if err := h.principals.CreatePrincipal(context.Background(), p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	return p
}

func (h *harness) login(t *testing.T, p *identity.Principal) *Issued {
	t.Helper()
	issued, err := h.svc.Login(context.Background(), p, SessionMeta{
		UserAgent:     "test-agent",
		ClientAddress: "203.0.113.7",
	})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	return issued
}

// --- login ---

func TestLoginIssuesAnAccessTokenAndARefreshToken(t *testing.T) {
	h := newHarness(t)
	p := h.principal(t, "alice")
	issued := h.login(t, p)

	if issued.AccessToken == "" || issued.RefreshToken == "" {
		t.Fatal("login returned an empty token")
	}
	if issued.ExpiresIn != testAccessTTL {
		t.Fatalf("expires_in = %s, want %s", issued.ExpiresIn, testAccessTTL)
	}
	got, sess, err := h.svc.Resolve(context.Background(), issued.AccessToken)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.ID != p.ID || sess.ID != issued.Session.ID {
		t.Fatalf("resolved principal %q session %q, want %q / %q", got.ID, sess.ID, p.ID, issued.Session.ID)
	}
	if h.audit.countOf("console_login") != 1 {
		t.Fatalf("console_login events = %d, want 1 (CN-020)", h.audit.countOf("console_login"))
	}
}

// CN-013: the refresh token is persisted only as a SHA-256 hash. A database
// copy must not be usable as a set of logins.
func TestTheRefreshTokenIsNeverStored(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))

	var stored string
	if err := h.db.DB.QueryRow(`SELECT token_hash FROM console_refresh`).Scan(&stored); err != nil {
		t.Fatalf("read token_hash: %v", err)
	}
	if stored == issued.RefreshToken {
		t.Fatal("the refresh token itself is in the database (CN-013)")
	}
	if stored != HashRefreshToken(issued.RefreshToken) {
		t.Fatal("stored hash does not match the issued token")
	}
	// And nothing else in the row carries it either.
	var row string
	if err := h.db.DB.QueryRow(`SELECT id || ' ' || session_id || ' ' || token_hash FROM console_refresh`).Scan(&row); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if strings.Contains(row, issued.RefreshToken) {
		t.Fatal("the refresh token appears in the stored row")
	}
}

func TestLoginRefusesASuspendedPrincipal(t *testing.T) {
	h := newHarness(t)
	p := h.principal(t, "alice")
	if err := h.principals.SetPrincipalStatus(context.Background(), p.ID, identity.StatusSuspended); err != nil {
		t.Fatalf("SetPrincipalStatus: %v", err)
	}
	p.Status = identity.StatusSuspended

	if _, err := h.svc.Login(context.Background(), p, SessionMeta{}); !errors.Is(err, ErrSuspended) {
		t.Fatalf("Login error = %v, want ErrSuspended", err)
	}
}

// --- W1 exit criterion: suspension takes effect on the next request ---

// CN-012 with ID-036 and ID-057: authority is read from the store at the time
// of use. A token minted seconds ago must stop working the moment the account
// is suspended, not when it expires.
func TestSuspensionTakesEffectOnTheNextRequest(t *testing.T) {
	h := newHarness(t)
	p := h.principal(t, "alice")
	issued := h.login(t, p)

	if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); err != nil {
		t.Fatalf("Resolve before suspension: %v", err)
	}
	if err := h.principals.SetPrincipalStatus(context.Background(), p.ID, identity.StatusSuspended); err != nil {
		t.Fatalf("SetPrincipalStatus: %v", err)
	}

	// No clock movement: the same still-valid token, one request later.
	if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); !errors.Is(err, ErrSuspended) {
		t.Fatalf("Resolve after suspension = %v, want ErrSuspended -- a suspended account is still acting", err)
	}
	// And it cannot refresh its way back in either.
	if _, err := h.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{}); !errors.Is(err, ErrSuspended) {
		t.Fatalf("Refresh after suspension = %v, want ErrSuspended", err)
	}
}

func TestRevokeByPrincipalEndsEverySession(t *testing.T) {
	h := newHarness(t)
	p := h.principal(t, "alice")
	first := h.login(t, p)
	second := h.login(t, p)

	n, err := h.svc.RevokeByPrincipal(context.Background(), p.ID, "suspended")
	if err != nil {
		t.Fatalf("RevokeByPrincipal: %v", err)
	}
	if n != 2 {
		t.Fatalf("revoked %d sessions, want 2", n)
	}
	for name, tok := range map[string]string{"first": first.AccessToken, "second": second.AccessToken} {
		if _, _, err := h.svc.Resolve(context.Background(), tok); !errors.Is(err, ErrSessionEnded) {
			t.Errorf("%s session: Resolve = %v, want ErrSessionEnded", name, err)
		}
	}
	// The refresh chains went too, or a revoked session could be rotated back
	// into a working access token.
	if _, err := h.svc.Refresh(context.Background(), first.RefreshToken, SessionMeta{}); err == nil {
		t.Fatal("a revoked session could still be refreshed")
	}
}

// --- W1 exit criterion: refresh rotation and reuse ---

func TestRefreshRotatesTheToken(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))

	h.clock.add(time.Minute)
	next, err := h.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{})
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if next.RefreshToken == issued.RefreshToken {
		t.Fatal("the refresh token did not rotate (CN-013)")
	}
	if next.Session.ID != issued.Session.ID {
		t.Fatal("rotation opened a new session instead of continuing the existing one")
	}
	if _, _, err := h.svc.Resolve(context.Background(), next.AccessToken); err != nil {
		t.Fatalf("Resolve with the rotated access token: %v", err)
	}
}

// CN-020 names refresh rotation among the audited session events. Only the
// reuse of a rotated token was recorded; a rotation itself left no row.
func TestARefreshRotationIsAudited(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))
	before := h.audit.countOf(auditConsoleRefresh)
	h.clock.add(time.Minute)
	if _, err := h.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{ClientAddress: "192.0.2.7"}); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := h.audit.countOf(auditConsoleRefresh); got != before+1 {
		t.Fatalf("console_refresh rows = %d, want %d", got, before+1)
	}
}

// CN-014: a replayed refresh token revokes the whole family. The rotated-out
// value is the only thing an attacker who copied the cookie would have.
func TestReplayedRefreshTokenRevokesTheFamily(t *testing.T) {
	h := newHarness(t)
	p := h.principal(t, "alice")
	issued := h.login(t, p)

	h.clock.add(time.Minute)
	next, err := h.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{})
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	// The spent token comes back.
	if _, err := h.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{}); !errors.Is(err, ErrRefreshReuse) {
		t.Fatalf("replayed refresh = %v, want ErrRefreshReuse", err)
	}
	// Everything the session had is now dead: the successor refresh token,
	if _, err := h.svc.Refresh(context.Background(), next.RefreshToken, SessionMeta{}); err == nil {
		t.Fatal("the successor refresh token still works after a replay was detected")
	}
	// and the access token it already handed out.
	if _, _, err := h.svc.Resolve(context.Background(), next.AccessToken); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("Resolve after replay = %v, want ErrSessionEnded", err)
	}
	if h.audit.countOf("console_refresh_reuse") != 1 {
		t.Fatalf("console_refresh_reuse events = %d, want 1 (CN-014/CN-020)", h.audit.countOf("console_refresh_reuse"))
	}
	// Two mechanisms detect a spent token: the explicit check on the row, and
	// the store's compare-and-set for the case where two requests arrive
	// together. They mean different things to whoever reads the trail -- a
	// replay is an incident, a race is two tabs -- so the event says which
	// fired. A sequential replay must be reported as a replay.
	for _, e := range h.audit.events {
		if e.eventType != "console_refresh_reuse" {
			continue
		}
		if raced, ok := e.detail["raced"]; ok && raced == true {
			t.Fatal("a sequential replay was recorded as a race; the explicit reuse check did not fire")
		}
	}
}

// The other half of CN-014: when two requests present the same live token at
// once, only one may win. The store settles it with a compare-and-set, so the
// guarantee does not depend on the read-then-write above being atomic.
func TestSpendingARefreshTokenTwiceIsRefusedByTheStore(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))

	row, err := h.store.RefreshByHash(context.Background(), HashRefreshToken(issued.RefreshToken))
	if err != nil {
		t.Fatalf("RefreshByHash: %v", err)
	}
	if err := h.store.MarkRefreshUsed(context.Background(), row.ID, "next-1", h.clock.now()); err != nil {
		t.Fatalf("first spend: %v", err)
	}
	err = h.store.MarkRefreshUsed(context.Background(), row.ID, "next-2", h.clock.now())
	if !errors.Is(err, ErrRefreshReuse) {
		t.Fatalf("second spend = %v, want ErrRefreshReuse", err)
	}
	// The winner keeps the chain: the loser must not have overwritten it.
	after, err := h.store.RefreshByHash(context.Background(), HashRefreshToken(issued.RefreshToken))
	if err != nil {
		t.Fatalf("RefreshByHash: %v", err)
	}
	if after.ReplacedBy != "next-1" {
		t.Fatalf("replaced_by = %q, want next-1; the losing writer changed the chain", after.ReplacedBy)
	}
}

func TestUnknownRefreshTokenIsNotFound(t *testing.T) {
	h := newHarness(t)
	h.login(t, h.principal(t, "alice"))

	if _, err := h.svc.Refresh(context.Background(), "not-a-token", SessionMeta{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Refresh with an unknown token = %v, want ErrNotFound", err)
	}
	if _, err := h.svc.Refresh(context.Background(), "", SessionMeta{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Refresh with an empty token = %v, want ErrNotFound", err)
	}
}

// --- session lifetimes ---

func TestLogoutRevokesTheSession(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))

	if err := h.svc.Logout(context.Background(), issued.Session); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("Resolve after logout = %v, want ErrSessionEnded (CN-016)", err)
	}
	if _, err := h.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{}); err == nil {
		t.Fatal("the refresh token survived logout; clearing the cookie is not revocation")
	}
	if h.audit.countOf("console_logout") != 1 {
		t.Fatalf("console_logout events = %d, want 1", h.audit.countOf("console_logout"))
	}
}

func TestSessionExpiresAtItsAbsoluteLifetime(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))

	// Keep it warm so the idle timeout is not what ends it.
	for elapsed := time.Duration(0); elapsed < testSessionTTL; elapsed += testIdle / 2 {
		h.clock.add(testIdle / 2)
		if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); err != nil {
			if !errors.Is(err, ErrInvalidToken) {
				t.Fatalf("Resolve at %s: %v", elapsed, err)
			}
			// The access token expired long before the session; refresh and
			// carry on, which is what a browser does.
			next, rerr := h.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{})
			if rerr != nil {
				t.Fatalf("Refresh at %s: %v", elapsed, rerr)
			}
			issued = next
		}
	}
	h.clock.add(time.Minute)
	if _, err := h.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{}); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("Refresh past sessionTTL = %v, want ErrSessionEnded", err)
	}
}

func TestIdleSessionIsRefused(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))

	h.clock.add(testIdle + time.Minute) // inside sessionTTL, past idleTimeout
	if _, err := h.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{}); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("Refresh after the idle window = %v, want ErrSessionEnded", err)
	}
}

// last_seen_at is written at most once per touchInterval. At the console's
// five-second poll an unthrottled touch is a write every five seconds per tab,
// for a field whose only consumer is a timeout measured in days.
func TestLastSeenIsThrottled(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))
	first := h.readLastSeen(t, issued.Session.ID)

	h.clock.add(touchInterval / 2)
	if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := h.readLastSeen(t, issued.Session.ID); !got.Equal(first) {
		t.Fatalf("last_seen_at moved after %s; the touch is not throttled", touchInterval/2)
	}

	h.clock.add(touchInterval)
	if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := h.readLastSeen(t, issued.Session.ID); got.Equal(first) {
		t.Fatal("last_seen_at never moved; an active session would idle out")
	}
}

func (h *harness) readLastSeen(t *testing.T, sessionID string) time.Time {
	t.Helper()
	sess, err := h.store.SessionByID(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("SessionByID: %v", err)
	}
	return sess.LastSeenAt
}

// --- W1 exit criterion: a restart does not invalidate sessions ---

// CN-017: the signing key is persisted, so a token minted before a restart
// still verifies after it. The previous per-process key made every deploy look
// like a mass revocation.
func TestSessionsSurviveARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qalum.db")
	first := newHarnessAt(t, path)
	p := first.principal(t, "alice")
	issued := first.login(t, p)
	if err := first.db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	second := newHarnessAt(t, path)
	if string(second.key) != string(first.key) {
		t.Fatal("the console signing key changed across a restart (CN-017)")
	}
	got, sess, err := second.svc.Resolve(context.Background(), issued.AccessToken)
	if err != nil {
		t.Fatalf("Resolve after restart: %v", err)
	}
	if got.ID != p.ID || sess.ID != issued.Session.ID {
		t.Fatal("the session resolved to a different principal after restart")
	}
	if _, err := second.svc.Refresh(context.Background(), issued.RefreshToken, SessionMeta{}); err != nil {
		t.Fatalf("Refresh after restart: %v", err)
	}
}

// --- access token verification ---

func TestExpiredAccessTokenIsRefused(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))

	h.clock.add(testAccessTTL + time.Second)
	if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("Resolve with an expired token = %v, want ErrInvalidToken", err)
	}
}

// The default one-minute leeway in the JWT library would make a five-minute
// token last six. The signer and the verifier are the same process, so there is
// no skew to absorb and CN-010 means what it says.
func TestAccessTokenExpiryHasNoLeeway(t *testing.T) {
	h := newHarness(t)
	issued := h.login(t, h.principal(t, "alice"))

	h.clock.add(testAccessTTL + 2*time.Second)
	if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); err == nil {
		t.Fatal("a token two seconds past expiry was accepted; the library leeway is still in effect")
	}
}

func TestATokenSignedWithAnotherKeyIsRefused(t *testing.T) {
	h := newHarness(t)
	p := h.principal(t, "alice")
	issued := h.login(t, p)

	other := make([]byte, 32)
	for i := range other {
		other[i] = byte(i + 1)
	}
	foreign, err := NewTokenIssuer(other, "https://control.example.com", testAccessTTL, h.clock.now)
	if err != nil {
		t.Fatalf("NewTokenIssuer: %v", err)
	}
	forged, err := foreign.Issue(p.ID, issued.Session.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, _, err := h.svc.Resolve(context.Background(), forged); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("Resolve with a foreign-signed token = %v, want ErrInvalidToken", err)
	}
}

func TestATokenFromAnotherIssuerIsRefused(t *testing.T) {
	h := newHarness(t)
	p := h.principal(t, "alice")
	issued := h.login(t, p)

	// Same key, different issuer: one deployment's token must not be another's.
	elsewhere, err := NewTokenIssuer(h.key, "https://control.other.example", testAccessTTL, h.clock.now)
	if err != nil {
		t.Fatalf("NewTokenIssuer: %v", err)
	}
	foreign, err := elsewhere.Issue(p.ID, issued.Session.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, _, err := h.svc.Resolve(context.Background(), foreign); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("Resolve with a foreign issuer = %v, want ErrInvalidToken", err)
	}
}

func TestGarbageAndEmptyTokensAreRefused(t *testing.T) {
	h := newHarness(t)
	h.login(t, h.principal(t, "alice"))

	for name, tok := range map[string]string{
		"empty":             "",
		"not a jwt":         "hello",
		"two segments":      "aGVhZGVy.cGF5bG9hZA",
		"tunnel credential": "pthk_" + strings.Repeat("f", 43),
	} {
		if _, _, err := h.svc.Resolve(context.Background(), tok); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: Resolve = %v, want ErrInvalidToken", name, err)
		}
	}
}

// CN-002 from the console side: a token whose sid belongs to a different
// session than its sub cannot have been issued here.
func TestATokenWhoseSessionAndSubjectDisagreeIsRefused(t *testing.T) {
	h := newHarness(t)
	alice := h.principal(t, "alice")
	bob := h.principal(t, "bob")
	aliceSession := h.login(t, alice)
	h.login(t, bob)

	// Bob's identity carried on Alice's session, signed with the real key.
	crossed, err := h.svc.tokens.Issue(bob.ID, aliceSession.Session.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, _, err := h.svc.Resolve(context.Background(), crossed); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("Resolve with a crossed token = %v, want ErrInvalidToken", err)
	}
}

func TestDeletedPrincipalEndsTheSession(t *testing.T) {
	h := newHarness(t)
	p := h.principal(t, "alice")
	issued := h.login(t, p)

	// ID-059 keeps the audit rows when a principal goes; the session must not
	// keep working.
	if err := h.db.Ent.Principal.DeleteOneID(p.ID).Exec(context.Background()); err != nil {
		t.Fatalf("delete principal: %v", err)
	}
	if _, _, err := h.svc.Resolve(context.Background(), issued.AccessToken); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("Resolve after the principal was deleted = %v, want ErrSessionEnded", err)
	}
}

func TestServiceRefusesIncompleteDependencies(t *testing.T) {
	h := newHarness(t)
	if _, err := NewService(nil, h.principals, h.svc.tokens, nil, nil, Options{SessionTTL: time.Hour}, nil); err == nil {
		t.Error("a service was built with no store")
	}
	if _, err := NewService(h.store, nil, h.svc.tokens, nil, nil, Options{SessionTTL: time.Hour}, nil); err == nil {
		t.Error("a service was built with no principal reader")
	}
	if _, err := NewService(h.store, h.principals, h.svc.tokens, nil, nil, Options{}, nil); err == nil {
		t.Error("a service was built with a zero session lifetime")
	}
}
