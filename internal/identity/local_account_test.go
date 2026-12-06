package identity

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

// local_account_test.go covers ID-020..023: Argon2id password hashing, the
// per-account and per-source throttle with exponential backoff, and the
// absence of a wrong-password / unknown-account oracle.

func TestLocalAccountCreateAuthenticateRateLimit(t *testing.T) {
	// ID-020/021/022: local account create + auth, rate-limited.
	ps := newFakePrincipalStore()
	pws := newFakePasswordStore()
	la := NewLocalAccountService(ps, pws)
	ctx := context.Background()

	p, err := la.CreateOrUpdateAccount(ctx, "alice", "correct horse battery", "Alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if p.Issuer != "local" || p.Subject != "alice" {
		t.Fatalf("principal = %+v", p)
	}

	// Correct password authenticates.
	if _, err := la.Authenticate(ctx, "alice", "correct horse battery", "10.0.0.1"); err != nil {
		t.Fatalf("Authenticate good: %v", err)
	}
	// Wrong password fails (no oracle: same error class).
	if _, err := la.Authenticate(ctx, "alice", "wrong", "10.0.0.1"); err != ErrInvalidCredentials {
		t.Fatalf("Authenticate wrong = %v, want ErrInvalidCredentials", err)
	}
	// Unknown account fails the same way.
	if _, err := la.Authenticate(ctx, "bob", "whatever", "10.0.0.1"); err != ErrInvalidCredentials {
		t.Fatalf("Authenticate unknown = %v, want ErrInvalidCredentials (no oracle)", err)
	}

	// Throttle: hammer the account until a wait is imposed (ID-022).
	blocked := false
	for i := 0; i < 200; i++ {
		if _, err := la.Authenticate(ctx, "alice", "wrong", "127.0.0.1"); errors.Is(err, ErrRateLimited) {
			blocked = true
			break
		}
	}
	if !blocked {
		t.Fatal("per-account rate limit never tripped (ID-022)")
	}
}

// --- ID-021: Argon2id ---

func TestArgon2idMatchesReferenceParameters(t *testing.T) {
	// ID-021 requires a memory-hard function for low-entropy input. Pin the
	// parameters so a later "optimisation" cannot quietly weaken them.
	password := []byte("hunter2")
	salt := []byte("0123456789abcdef")

	want := argon2.IDKey(password, salt, 3, 64*1024, 4, 32)
	got := argon2id(password, salt)
	if got != hex.EncodeToString(want) {
		t.Fatal("argon2id does not use time=3, memory=64MiB, threads=4, keyLen=32")
	}
}

func TestArgon2idIsDeterministicForSameSaltAndPassword(t *testing.T) {
	salt := []byte("0123456789abcdef")
	if argon2id([]byte("pw"), salt) != argon2id([]byte("pw"), salt) {
		t.Fatal("argon2id is not deterministic")
	}
}

func TestArgon2idDiffersBySalt(t *testing.T) {
	// Per-account salts are what stop one rainbow table covering every user.
	a := argon2id([]byte("pw"), []byte("salt-aaaaaaaaaaa"))
	b := argon2id([]byte("pw"), []byte("salt-bbbbbbbbbbb"))
	if a == b {
		t.Fatal("same password under different salts produced the same hash")
	}
}

func TestArgon2idDiffersByPassword(t *testing.T) {
	salt := []byte("0123456789abcdef")
	if argon2id([]byte("pw-a"), salt) == argon2id([]byte("pw-b"), salt) {
		t.Fatal("different passwords produced the same hash")
	}
}

func TestArgon2idOutputIs32Bytes(t *testing.T) {
	got := argon2id([]byte("pw"), []byte("0123456789abcdef"))
	if len(got) != 64 { // 32 bytes hex-encoded
		t.Fatalf("hash length = %d hex chars, want 64", len(got))
	}
	if _, err := hex.DecodeString(got); err != nil {
		t.Fatalf("hash is not hex: %v", err)
	}
}

// --- account creation ---

func TestCreateAccountStoresHashNotPassword(t *testing.T) {
	svc, _, pw := newLocalSvc()
	p, err := svc.CreateOrUpdateAccount(context.Background(), "dev", "hunter2", "Dev User")
	if err != nil {
		t.Fatalf("CreateOrUpdateAccount: %v", err)
	}
	stored, salt, err := pw.PasswordHash(context.Background(), p.ID)
	if err != nil {
		t.Fatalf("PasswordHash: %v", err)
	}
	if stored == "hunter2" {
		t.Fatal("password stored in cleartext")
	}
	if len(salt) != 16 {
		t.Fatalf("salt length = %d, want 16", len(salt))
	}
	if stored != argon2id([]byte("hunter2"), salt) {
		t.Fatal("stored hash is not the Argon2id of the password with the stored salt")
	}
}

func TestCreateAccountUsesFreshSaltPerCall(t *testing.T) {
	svc, _, pw := newLocalSvc()
	a, err := svc.CreateOrUpdateAccount(context.Background(), "dev-a", "same-password", "A")
	if err != nil {
		t.Fatalf("create a: %v", err)
	}
	b, err := svc.CreateOrUpdateAccount(context.Background(), "dev-b", "same-password", "B")
	if err != nil {
		t.Fatalf("create b: %v", err)
	}
	_, saltA, _ := pw.PasswordHash(context.Background(), a.ID)
	_, saltB, _ := pw.PasswordHash(context.Background(), b.ID)
	if bytes.Equal(saltA, saltB) {
		t.Fatal("two accounts share a salt")
	}
}

func TestCreateAccountUsesLocalIssuer(t *testing.T) {
	// ID-012: local accounts occupy the same table with issuer="local" and
	// subject=username, so authorization and audit have one code path.
	svc, _, _ := newLocalSvc()
	p, err := svc.CreateOrUpdateAccount(context.Background(), "dev", "pw", "Dev")
	if err != nil {
		t.Fatalf("CreateOrUpdateAccount: %v", err)
	}
	if p.Issuer != "local" {
		t.Fatalf("issuer = %q, want local", p.Issuer)
	}
	if p.Subject != "dev" {
		t.Fatalf("subject = %q, want dev", p.Subject)
	}
	if p.Status != StatusActive {
		t.Fatalf("status = %q, want active", p.Status)
	}
}

func TestCreateAccountRequiresUsernameAndPassword(t *testing.T) {
	svc, _, _ := newLocalSvc()
	for _, tc := range []struct{ user, pass string }{
		{"", "pw"}, {"dev", ""}, {"", ""},
	} {
		if _, err := svc.CreateOrUpdateAccount(context.Background(), tc.user, tc.pass, "x"); err == nil {
			t.Errorf("CreateOrUpdateAccount(%q,%q) succeeded, want error", tc.user, tc.pass)
		}
	}
}

func TestCreateAccountTwiceUpdatesPasswordNotIdentity(t *testing.T) {
	svc, _, _ := newLocalSvc()
	first, err := svc.CreateOrUpdateAccount(context.Background(), "dev", "old-pw", "Dev")
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	second, err := svc.CreateOrUpdateAccount(context.Background(), "dev", "new-pw", "Dev")
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if first.ID != second.ID {
		t.Fatal("re-creating an account changed the principal id; owned resources would be reassigned")
	}
	if _, err := svc.Authenticate(context.Background(), "dev", "new-pw", ""); err != nil {
		t.Fatalf("new password rejected: %v", err)
	}
	if _, err := svc.Authenticate(context.Background(), "dev", "old-pw", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password still accepted: %v", err)
	}
}

// --- authentication ---

func TestAuthenticateAcceptsCorrectPassword(t *testing.T) {
	svc, _, _ := newLocalSvc()
	created, err := svc.CreateOrUpdateAccount(context.Background(), "dev", "hunter2", "Dev")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := svc.Authenticate(context.Background(), "dev", "hunter2", "203.0.113.7")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if got.ID != created.ID {
		t.Fatalf("principal = %q, want %q", got.ID, created.ID)
	}
}

func TestAuthenticateRejectsWrongPassword(t *testing.T) {
	svc, _, _ := newLocalSvc()
	if _, err := svc.CreateOrUpdateAccount(context.Background(), "dev", "hunter2", "Dev"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.Authenticate(context.Background(), "dev", "wrong", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Authenticate = %v, want ErrInvalidCredentials", err)
	}
}

func TestAuthenticateGivesNoAccountExistenceOracle(t *testing.T) {
	// An unknown account and a wrong password must be indistinguishable, or
	// the endpoint enumerates usernames.
	svc, _, _ := newLocalSvc()
	if _, err := svc.CreateOrUpdateAccount(context.Background(), "dev", "hunter2", "Dev"); err != nil {
		t.Fatalf("create: %v", err)
	}
	_, errUnknown := svc.Authenticate(context.Background(), "no-such-user", "hunter2", "")
	_, errWrongPW := svc.Authenticate(context.Background(), "dev", "wrong", "")

	if !errors.Is(errUnknown, ErrInvalidCredentials) || !errors.Is(errWrongPW, ErrInvalidCredentials) {
		t.Fatalf("unknown=%v wrongpw=%v, want both ErrInvalidCredentials", errUnknown, errWrongPW)
	}
	if errUnknown.Error() != errWrongPW.Error() {
		t.Fatalf("distinguishable errors: unknown=%q wrongpw=%q", errUnknown, errWrongPW)
	}
}

func TestAuthenticateRejectsSuspendedPrincipal(t *testing.T) {
	// ID-036: suspension takes effect immediately across every credential,
	// including the password path.
	svc, principals, _ := newLocalSvc()
	p, err := svc.CreateOrUpdateAccount(context.Background(), "dev", "hunter2", "Dev")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := principals.SetPrincipalStatus(context.Background(), p.ID, StatusSuspended); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if _, err := svc.Authenticate(context.Background(), "dev", "hunter2", ""); !errors.Is(err, ErrSuspended) {
		t.Fatalf("Authenticate = %v, want ErrSuspended", err)
	}
}

func TestAuthenticateRejectsAccountWithNoPasswordSet(t *testing.T) {
	// A principal provisioned through OIDC has no password hash; the password
	// path must refuse rather than accept an empty comparison.
	principals := newFakePrincipalStore()
	pw := newFakePasswordStore()
	svc := NewLocalAccountService(principals, pw)
	_ = principals.CreatePrincipal(context.Background(), &Principal{
		ID: "p1", Issuer: "local", Subject: "oidc-user", Status: StatusActive,
	})
	if _, err := svc.Authenticate(context.Background(), "oidc-user", "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Authenticate = %v, want ErrInvalidCredentials", err)
	}
	if _, err := svc.Authenticate(context.Background(), "oidc-user", "guess", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("Authenticate = %v, want ErrInvalidCredentials", err)
	}
}

// --- ID-022: throttling with exponential backoff ---

// clocked returns the service with a clock the test moves.
func clocked(t *testing.T) (*LocalAccountService, *time.Time) {
	t.Helper()
	svc, _, _ := newLocalSvc()
	clock := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return clock }
	if _, err := svc.CreateOrUpdateAccount(context.Background(), "dev", "hunter2", "Dev"); err != nil {
		t.Fatalf("create: %v", err)
	}
	return svc, &clock
}

func TestAFewWrongPasswordsCostNothing(t *testing.T) {
	svc, _ := clocked(t)
	for i := 0; i < PairThrottle.Free; i++ {
		if _, err := svc.Authenticate(context.Background(), "dev", "wrong", ""); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d = %v, want ErrInvalidCredentials; a person mistyping is not throttled", i+1, err)
		}
	}
}

func TestEachFurtherFailureDoublesTheWait(t *testing.T) {
	// ID-022 says exponential backoff. The token bucket this replaced
	// refilled at a constant rate, which is not.
	svc, clock := clocked(t)
	ctx := context.Background()
	for i := 0; i <= PairThrottle.Free; i++ {
		_, _ = svc.Authenticate(ctx, "dev", "wrong", "")
	}
	for _, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second} {
		_, err := svc.Authenticate(ctx, "dev", "hunter2", "")
		if got := RetryAfterOf(err); got != want {
			t.Fatalf("wait = %v (%v), want %v", got, err, want)
		}
		// Even the right password waits: otherwise a guesser learns it is
		// right from the refusal being different.
		*clock = clock.Add(want)
		if _, err := svc.Authenticate(ctx, "dev", "wrong", ""); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("after waiting %v: %v, want the attempt to be judged", want, err)
		}
	}
}

func TestTheWaitIsCapped(t *testing.T) {
	// Slowed, not locked out for good by somebody else's guessing.
	if d := PairThrottle.Delay(1000); d != PairThrottle.Max {
		t.Fatalf("Delay(1000) = %v, want the cap %v", d, PairThrottle.Max)
	}
}

func TestASuccessClearsThePair(t *testing.T) {
	svc, clock := clocked(t)
	ctx := context.Background()
	for i := 0; i <= PairThrottle.Free; i++ {
		_, _ = svc.Authenticate(ctx, "dev", "wrong", "")
	}
	*clock = clock.Add(time.Second)
	if _, err := svc.Authenticate(ctx, "dev", "hunter2", ""); err != nil {
		t.Fatalf("right password after the wait: %v", err)
	}
	for i := 0; i < PairThrottle.Free; i++ {
		if _, err := svc.Authenticate(ctx, "dev", "wrong", ""); errors.Is(err, ErrRateLimited) {
			t.Fatalf("attempt %d after a success was throttled; the success should have cleared the count", i+1)
		}
	}
}

func TestSuccessfulLoginsAreNotCounted(t *testing.T) {
	// The token bucket counted every attempt, so somebody logging in often
	// was throttled for doing nothing wrong.
	svc, _ := clocked(t)
	for i := 0; i < 50; i++ {
		if _, err := svc.Authenticate(context.Background(), "dev", "hunter2", "198.51.100.9"); err != nil {
			t.Fatalf("login %d: %v", i+1, err)
		}
	}
}

func TestGuessingAtOneAccountDoesNotThrottleAnother(t *testing.T) {
	svc, _ := clocked(t)
	ctx := context.Background()
	if _, err := svc.CreateOrUpdateAccount(ctx, "other", "pw", "Other"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < PairThrottle.Free+3; i++ {
		_, _ = svc.Authenticate(ctx, "dev", "wrong", "")
	}
	if _, err := svc.Authenticate(ctx, "other", "pw", ""); err != nil {
		t.Fatalf("guessing at dev throttled other: %v", err)
	}
}

func TestASourceGuessingAcrossAccountsIsThrottled(t *testing.T) {
	// A different username each time never trips the account throttle; the
	// source one is what stops it. Unknown accounts count too, so the wait
	// says nothing about which accounts exist.
	svc, _ := clocked(t)
	ctx := context.Background()
	for i := 0; i <= SourceThrottle.Free; i++ {
		_, _ = svc.Authenticate(ctx, fmt.Sprintf("u%d", i), "pw", "198.51.100.9")
	}
	_, err := svc.Authenticate(ctx, "someone-new", "pw", "198.51.100.9")
	if RetryAfterOf(err) != time.Second {
		t.Fatalf("next attempt from the guessing source = %v, want a 1s wait", err)
	}
	if _, err := svc.Authenticate(ctx, "dev", "hunter2", "203.0.113.4"); err != nil {
		t.Fatalf("another source was throttled: %v", err)
	}
	// And a success elsewhere does not clean the guessing source.
	if _, err := svc.Authenticate(ctx, "dev", "hunter2", "198.51.100.9"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("a success from the guessing source got through its wait: %v", err)
	}
}

func TestNoSourceAddressSkipsTheSourceThrottle(t *testing.T) {
	svc, _ := clocked(t)
	for i := 0; i <= SourceThrottle.Free+2; i++ {
		_, err := svc.Authenticate(context.Background(), fmt.Sprintf("u%d", i), "pw", "")
		if errors.Is(err, ErrRateLimited) {
			t.Fatalf("attempt %d with no source address was source-throttled", i+1)
		}
	}
}

func TestAQuietHourForgetsTheFailures(t *testing.T) {
	svc, clock := clocked(t)
	ctx := context.Background()
	for i := 0; i < PairThrottle.Free+4; i++ {
		_, _ = svc.Authenticate(ctx, "dev", "wrong", "")
		*clock = clock.Add(PairThrottle.Delay(i + 1))
	}
	*clock = clock.Add(PairThrottle.Forget + time.Second)
	for i := 0; i < PairThrottle.Free; i++ {
		if _, err := svc.Authenticate(ctx, "dev", "wrong", ""); errors.Is(err, ErrRateLimited) {
			t.Fatalf("attempt %d after a quiet hour was throttled", i+1)
		}
	}
}

func TestSomebodyElsesGuessingDoesNotKeepTheOwnerWaiting(t *testing.T) {
	// The cost of counting the account across every source: anybody who knew
	// a username kept its owner waiting with a wrong password every quarter
	// of an hour. The steep backoff is now the guessing source's own.
	svc, _ := clocked(t)
	ctx := context.Background()
	for i := 0; i < PairThrottle.Free+3; i++ {
		_, _ = svc.Authenticate(ctx, "dev", "wrong", "203.0.113.66")
	}
	if _, err := svc.Authenticate(ctx, "dev", "hunter2", "203.0.113.66"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("the guessing source = %v, want it to wait", err)
	}
	if _, err := svc.Authenticate(ctx, "dev", "hunter2", "198.51.100.9"); err != nil {
		t.Fatalf("the owner from their own address: %v", err)
	}
}

func TestSpreadOutGuessingDoesNotKeepTheOwnerOutOfTheirUsualSource(t *testing.T) {
	// Guessing from many addresses is what the account as a whole counts,
	// and once it is over its allowance every new source waits. A source the
	// owner has logged in from lately does not.
	svc, _ := clocked(t)
	ctx := context.Background()
	if _, err := svc.Authenticate(ctx, "dev", "hunter2", "198.51.100.9"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= AccountThrottle.Free; i++ {
		src := fmt.Sprintf("203.0.113.%d", i/(PairThrottle.Free-1))
		_, _ = svc.Authenticate(ctx, "dev", "wrong", src)
	}
	if _, err := svc.Authenticate(ctx, "dev", "hunter2", "192.0.2.200"); RetryAfterOf(err) != AccountThrottle.Base {
		t.Fatalf("a new source after %d spread-out failures = %v, want the account's %v wait", AccountThrottle.Free+1, err, AccountThrottle.Base)
	}
	if _, err := svc.Authenticate(ctx, "dev", "hunter2", "198.51.100.9"); err != nil {
		t.Fatalf("the owner from their usual address: %v", err)
	}
}

func TestATransportPortDoesNotMakeANewSource(t *testing.T) {
	// A caller handing over the transport peer as it stands would make every
	// connection a new pair, and the steep backoff would never start.
	if a, b := ThrottlePairKey("dev", "198.51.100.9:50123"), ThrottlePairKey("dev", "198.51.100.9:50124"); a != b {
		t.Fatalf("pair keys differ by port: %s, %s", a, b)
	}
	if a, b := ThrottleSourceKey("[2001:db8::1]:443"), ThrottleSourceKey("2001:db8::2"); a != b {
		t.Fatalf("source keys = %s, %s; want the same /64", a, b)
	}
	if got := ThrottleSourceKey("::ffff:198.51.100.9"); got != "s:198.51.100.9" {
		t.Fatalf("an IPv4-mapped address = %s, want it counted as the IPv4 address", got)
	}
}

// downThrottle is a throttle that cannot be reached.
type downThrottle struct{}

func (downThrottle) Reserve(context.Context, string, string, time.Time) (time.Duration, error) {
	return 0, errors.New("dial tcp: connection refused")
}
func (downThrottle) Succeed(context.Context, string, string, time.Time) error {
	return errors.New("dial tcp: connection refused")
}

func TestAThrottleThatCannotBeReachedRefusesTheAttempt(t *testing.T) {
	// An unthrottled password check is the thing ID-022 exists to prevent.
	svc, _ := clocked(t)
	svc.UseThrottle(downThrottle{})
	_, err := svc.Authenticate(context.Background(), "dev", "hunter2", "")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Authenticate with the throttle down = %v, want ErrUnavailable", err)
	}
}

func TestTheMemoryThrottleStaysWithinItsBound(t *testing.T) {
	m := NewMemoryThrottle()
	m.setMax(3)
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		_, _ = m.Reserve(context.Background(), fmt.Sprintf("u%d", i), "", now.Add(time.Duration(i)*time.Second))
	}
	if n := m.Len(); n > 3 {
		t.Fatalf("throttle holds %d entries, bound is 3", n)
	}
	// The newest are the ones kept: the last name counted still has its
	// count, the first has been forgotten.
	if w, _ := m.Reserve(context.Background(), "u9", "", now.Add(9*time.Second)); w != 0 {
		t.Fatalf("u9 waits %v after one failure", w)
	}
}

func TestTheMemoryThrottleForgetsLapsedEntriesOnItsOwn(t *testing.T) {
	m := NewMemoryThrottle()
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		_, _ = m.Reserve(context.Background(), fmt.Sprintf("u%d", i), "198.51.100.9", now)
	}
	_, _ = m.Reserve(context.Background(), "late", "", now.Add(PairThrottle.Forget+time.Second))
	// What is left is late's own: its pair and its account.
	if n := m.Len(); n != 2 {
		t.Fatalf("throttle holds %d entries after the others lapsed, want 2", n)
	}
}

func TestTheFamiliarMarksStayWithinTheirBound(t *testing.T) {
	m := NewMemoryThrottle()
	m.setMax(3)
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		_ = m.Succeed(context.Background(), fmt.Sprintf("u%d", i), "198.51.100.9", now)
	}
	if n := m.Len(); n > 3 {
		t.Fatalf("throttle holds %d entries, bound is 3 per part", n)
	}
}

func TestRandomIDIsHexAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		id := randomID()
		if len(id) != 32 {
			t.Fatalf("randomID length = %d, want 32", len(id))
		}
		if _, err := hex.DecodeString(id); err != nil {
			t.Fatalf("randomID is not hex: %v", err)
		}
		if seen[id] {
			t.Fatal("randomID collided")
		}
		seen[id] = true
	}
}

func newLocalSvc() (*LocalAccountService, *fakePrincipalStore, *fakePasswordStore) {
	principals := newFakePrincipalStore()
	pw := newFakePasswordStore()
	return NewLocalAccountService(principals, pw), principals, pw
}
