package identity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// users.go owns the part of AUTH-040..AUTH-062 that is about people rather
// than credentials: what happens when an OIDC login resolves to nobody, how a
// new account comes into being, and what suspending or deleting one means.
//
// The shape follows from AUTH-040. qalum keeps its own users; a provider is
// a way to log in that hangs off a user, not the authority for who the user
// is. So an OIDC callback never creates an account as a side effect of
// authenticating -- it resolves to one, or it asks.

// StatusPendingApproval is a user that exists but may not do anything yet: a
// first OIDC login under the approval mode of AUTH-052.
//
// It is a status rather than a separate table because everything else about
// the row is already correct -- the identity is bound, the display name is
// known -- and the only question outstanding is whether an administrator says
// yes. A second table would need the same columns and a migration to merge.
const StatusPendingApproval Status = "pending_approval"

// RegistrationMode is what happens when an OIDC login finds no user
// (AUTH-052). It governs creating a new account and nothing else: binding to
// an existing one works in all three modes (AUTH-053).
type RegistrationMode string

const (
	// RegistrationAuto creates the account and lets it straight in.
	RegistrationAuto RegistrationMode = "auto"
	// RegistrationApproval creates it pending an administrator's decision.
	RegistrationApproval RegistrationMode = "approval"
	// RegistrationDisabled refuses, and says who to ask.
	RegistrationDisabled RegistrationMode = "disabled"
)

// DefaultRegistrationMode is approval.
//
// `auto` hands a tunnel to anybody holding an account at the configured
// provider, which is wrong for a personal deployment. `disabled` leaves a
// genuinely new colleague with no way through at all -- not even a record an
// administrator could act on. Approval is the one that fails safe in both
// directions.
const DefaultRegistrationMode = RegistrationApproval

// ParseRegistrationMode reads the configured value, defaulting when unset.
func ParseRegistrationMode(s string) (RegistrationMode, error) {
	switch RegistrationMode(strings.ToLower(strings.TrimSpace(s))) {
	case "":
		return DefaultRegistrationMode, nil
	case RegistrationAuto:
		return RegistrationAuto, nil
	case RegistrationApproval:
		return RegistrationApproval, nil
	case RegistrationDisabled:
		return RegistrationDisabled, nil
	default:
		return "", fmt.Errorf("identity: registration mode %q is not one of auto, approval, disabled", s)
	}
}

// ParseProviderRegistrationMode reads a provider's own setting. Unset is not
// the default here: it is "no opinion", and the deployment-wide mode applies.
// The empty mode it returns for that is never a mode to act on.
func ParseProviderRegistrationMode(s string) (RegistrationMode, error) {
	if strings.TrimSpace(s) == "" {
		return "", nil
	}
	return ParseRegistrationMode(s)
}

// ProviderRegistration is where the service learns what one OIDC provider says
// about new accounts (AUTH-052). It answers the provider's own setting, with
// the empty mode meaning "none: use the deployment's"; ok is false when no such
// provider is configured any more.
type ProviderRegistration interface {
	RegistrationOf(providerID string) (mode RegistrationMode, ok bool)
}

// ExternalIdentity is one `(issuer, subject)` pair bound to a user (ID-010).
type ExternalIdentity struct {
	ID            string
	PrincipalID   string
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	CreatedAt     time.Time
}

// ExternalIdentityStore persists external identities.
type ExternalIdentityStore interface {
	CreateIdentity(ctx context.Context, e *ExternalIdentity) error
	IdentityByKey(ctx context.Context, issuer, subject string) (*ExternalIdentity, error)
	IdentitiesByPrincipal(ctx context.Context, principalID string) ([]*ExternalIdentity, error)
	DeleteIdentity(ctx context.Context, id string) error
}

// Errors the OIDC callback and the console distinguish.
var (
	// ErrRegistrationDisabled is returned when a login resolves to nobody and
	// the deployment does not create accounts (AUTH-052).
	ErrRegistrationDisabled = errors.New("identity: this deployment does not create accounts for new sign-ins; ask an administrator")
	// ErrAwaitingApproval is returned when the user exists but has not been
	// approved yet (AUTH-054).
	ErrAwaitingApproval = errors.New("identity: this account is waiting for an administrator to approve it")
	// ErrIdentityTaken is returned when an identity is already bound to
	// somebody. Binding it again would let a second person act as the first.
	ErrIdentityTaken = errors.New("identity: that sign-in is already bound to an account")
	// ErrNoLocalPassword is returned when a bind is attempted against an
	// account that has no password to prove ownership with (AUTH-042).
	ErrNoLocalPassword = errors.New("identity: that account has no password, so it cannot be claimed this way")
)

// PasswordChecker proves ownership of a local account during a bind
// (AUTH-051). It is the same rate-limited path the login form uses (ID-022),
// so a bind form cannot be used to get around the limiter.
type PasswordChecker interface {
	Authenticate(ctx context.Context, username, password, sourceAddr string) (*Principal, error)
}

// UserAdminStore is the half of the principal store the account lifecycle
// needs. Deletion is kept off PrincipalStore for the reason DeletePrincipal
// already gives: most holders of that interface authenticate people, and
// widening it would hand deletion to all of them. The approval queue is read
// through the paged listing (PrincipalLister), like every other list.
type UserAdminStore interface {
	PrincipalStore
	DeletePrincipal(ctx context.Context, id string) error
}

// UserService resolves OIDC logins onto users and runs the account lifecycle.
type UserService struct {
	Principals UserAdminStore
	Identities ExternalIdentityStore
	Roles      RoleStore
	Passwords  PasswordChecker
	// Tunnels closes what a suspended or deleted user had open (AUTH-061).
	// Nil skips that, which is right for a console with no live registry and
	// wrong for a server; the wiring supplies it.
	Tunnels *TunnelAuthService

	// Mode is the deployment-wide registration mode: what a provider that sets
	// none of its own gets.
	Mode RegistrationMode
	// ModeFunc, when set, is read at each sign-in in place of Mode: the
	// registration mode is an administrator's setting
	// (DESIGN.qalum-settings.md).
	ModeFunc func() RegistrationMode
	// Providers lets each provider override Mode (AUTH-052). Nil means none
	// does, which is right for a console with no providers and for tests.
	Providers ProviderRegistration
	Now       func() time.Time
	NewID     func() string
}

func (s *UserService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func (s *UserService) newID() string {
	if s.NewID != nil {
		return s.NewID()
	}
	return randomID()
}

// RegistrationMode is what a sign-in through a provider that says nothing
// becomes, as of now (AUTH-052).
func (s *UserService) RegistrationMode() RegistrationMode { return s.mode() }

func (s *UserService) mode() RegistrationMode {
	if s.ModeFunc != nil {
		if m := s.ModeFunc(); m != "" {
			return m
		}
	}
	if s.Mode == "" {
		return DefaultRegistrationMode
	}
	return s.Mode
}

// modeFor is the mode that governs a new account arriving through one provider:
// the provider's own when it sets one, the deployment's otherwise.
//
// A provider that is no longer configured gets disabled. Its sign-in could
// only have been verified a moment ago, so this is an administrator removing or
// disabling it between the callback and the choice; creating an account on the
// strength of a provider nobody trusts now is the wrong way to fail.
func (s *UserService) modeFor(providerID string) RegistrationMode {
	if s.Providers == nil {
		return s.mode()
	}
	own, ok := s.Providers.RegistrationOf(providerID)
	if !ok {
		return RegistrationDisabled
	}
	if own == "" {
		return s.mode()
	}
	return own
}

// Resolution is what an OIDC callback learned. Exactly one of Principal and
// NeedsChoice is meaningful: either the sign-in is somebody, or the caller has
// to offer the two paths of AUTH-050.
type Resolution struct {
	// Principal is the resolved user. Nil when the sign-in is unknown.
	Principal *Principal
	// NeedsChoice is true when `(issuer, subject)` matched nobody and the
	// browser must be offered "create an account" or "bind to an existing
	// one" (AUTH-050).
	NeedsChoice bool
	// CanCreate reports whether the create branch is open in this deployment
	// (AUTH-052), so the page can leave the button off rather than showing one
	// that always fails.
	CanCreate bool
}

// ResolveOIDC looks up a sign-in. It creates nothing: AUTH-040 puts the
// authority for who a user is on this side, so authenticating at a provider
// is evidence about an identity and not an instruction to make an account.
//
// providerID is the provider the sign-in came through; its registration
// setting decides CanCreate.
func (s *UserService) ResolveOIDC(ctx context.Context, providerID, issuer, subject string) (*Resolution, error) {
	e, err := s.Identities.IdentityByKey(ctx, issuer, subject)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		return &Resolution{NeedsChoice: true, CanCreate: s.modeFor(providerID) != RegistrationDisabled}, nil
	}
	p, err := s.Principals.PrincipalByID(ctx, e.PrincipalID)
	if err != nil {
		return nil, err
	}
	switch p.Status {
	case StatusPendingApproval:
		return nil, ErrAwaitingApproval
	case StatusSuspended:
		return nil, ErrSuspended
	}
	return &Resolution{Principal: p}, nil
}

// CreateFromOIDC takes the "create a new account" branch of AUTH-050. The
// registration mode decides whether the account is usable immediately, waits
// for approval, or is refused outright (AUTH-052).
func (s *UserService) CreateFromOIDC(
	ctx context.Context, providerID, issuer, subject, displayName, email string, emailVerified bool,
) (*Principal, error) {
	mode := s.modeFor(providerID)
	if mode == RegistrationDisabled {
		return nil, ErrRegistrationDisabled
	}
	if _, err := s.Identities.IdentityByKey(ctx, issuer, subject); err == nil {
		return nil, ErrIdentityTaken
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	status := StatusActive
	if mode == RegistrationApproval {
		status = StatusPendingApproval
	}
	if displayName == "" {
		displayName = subject
	}

	p := &Principal{
		ID:          s.newID(),
		DisplayName: displayName,
		Status:      status,
		CreatedAt:   s.now(),
	}
	// ID-011: an unverified address is display-only and grants nothing, so it
	// is carried but its flag comes with it.
	p.Email, p.EmailVerified = email, emailVerified
	if err := s.Principals.CreatePrincipal(ctx, p); err != nil {
		return nil, fmt.Errorf("identity: create user: %w", err)
	}
	if err := s.bindIdentity(ctx, p.ID, issuer, subject, email, emailVerified); err != nil {
		return nil, err
	}
	// A new account gets the `user` role and nothing more (AUTH-071).
	if s.Roles != nil {
		if err := s.Roles.GrantRole(ctx, p.ID, RoleUser, ""); err != nil {
			return nil, fmt.Errorf("identity: grant default role: %w", err)
		}
	}
	if status == StatusPendingApproval {
		return p, ErrAwaitingApproval
	}
	return p, nil
}

// BindToExisting takes the "bind to an account I already have" branch of
// AUTH-050. It requires the account's password (AUTH-051), which is what makes
// it self-authorising and therefore available in all three registration modes
// (AUTH-053).
func (s *UserService) BindToExisting(
	ctx context.Context, issuer, subject, username, password, sourceAddr string,
) (*Principal, error) {
	if s.Passwords == nil {
		return nil, ErrNoLocalPassword
	}
	if _, err := s.Identities.IdentityByKey(ctx, issuer, subject); err == nil {
		return nil, ErrIdentityTaken
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	p, err := s.Passwords.Authenticate(ctx, username, password, sourceAddr)
	if err != nil {
		return nil, err
	}
	if p.Status != StatusActive {
		return nil, ErrSuspended
	}
	if err := s.bindIdentity(ctx, p.ID, issuer, subject, "", false); err != nil {
		return nil, err
	}
	return p, nil
}

// BindToSelf binds a sign-in to the user who is already logged in. It is the
// console path -- somebody in their account settings adding a second way in --
// and needs no password because the session already proves who they are.
func (s *UserService) BindToSelf(ctx context.Context, principalID, issuer, subject, email string, emailVerified bool) error {
	if _, err := s.Identities.IdentityByKey(ctx, issuer, subject); err == nil {
		return ErrIdentityTaken
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	return s.bindIdentity(ctx, principalID, issuer, subject, email, emailVerified)
}

func (s *UserService) bindIdentity(ctx context.Context, principalID, issuer, subject, email string, emailVerified bool) error {
	err := s.Identities.CreateIdentity(ctx, &ExternalIdentity{
		ID:            s.newID(),
		PrincipalID:   principalID,
		Issuer:        issuer,
		Subject:       subject,
		Email:         email,
		EmailVerified: emailVerified,
		CreatedAt:     s.now(),
	})
	if errors.Is(err, ErrAlreadyExists) {
		return ErrIdentityTaken
	}
	return err
}

// Unbind removes one of a user's external identities.
//
// It refuses to remove the last one when there is no password, because that
// would leave an account nobody can log into -- an account in that state is
// not "more secure", it is a support ticket.
func (s *UserService) Unbind(ctx context.Context, principalID, identityID string, hasPassword bool) error {
	all, err := s.Identities.IdentitiesByPrincipal(ctx, principalID)
	if err != nil {
		return err
	}
	var found *ExternalIdentity
	for _, e := range all {
		if e.ID == identityID {
			found = e
		}
	}
	if found == nil {
		return ErrNotFound
	}
	if len(all) == 1 && !hasPassword {
		// No "set a password first": an account made through an identity
		// provider has no password and cannot be given one (a password
		// belongs to a local account), and binding another provider needs a
		// local account's password too. Nothing the caller can do unblocks
		// this, so the message says that rather than pointing at a way out
		// that does not exist.
		return errors.New("identity: this is the only way to sign in to this account; removing it would lock the account out")
	}
	return s.Identities.DeleteIdentity(ctx, identityID)
}

// Approve lets a pending account in (AUTH-054).
func (s *UserService) Approve(ctx context.Context, principalID string) (*Principal, error) {
	p, err := s.Principals.PrincipalByID(ctx, principalID)
	if err != nil {
		return nil, err
	}
	if p.Status != StatusPendingApproval {
		return nil, fmt.Errorf("identity: user %q is %s, not awaiting approval", principalID, p.Status)
	}
	if err := s.Principals.SetPrincipalStatus(ctx, principalID, StatusActive); err != nil {
		return nil, err
	}
	p.Status = StatusActive
	return p, nil
}

// Reject removes a pending account, along with the identity that created it.
//
// Rejection deletes rather than suspends: a suspended row would keep the
// `(issuer, subject)` bound, so the same person coming back would be told
// their account is suspended rather than being able to ask again.
func (s *UserService) Reject(ctx context.Context, principalID string) error {
	p, err := s.Principals.PrincipalByID(ctx, principalID)
	if err != nil {
		return err
	}
	if p.Status != StatusPendingApproval {
		return fmt.Errorf("identity: user %q is %s, not awaiting approval", principalID, p.Status)
	}
	return s.Principals.DeletePrincipal(ctx, principalID)
}

// Suspend takes access away and closes what the user had open (AUTH-061).
// Credentials are not revoked: resume has to be able to restore access, and a
// revoked credential cannot be un-revoked.
func (s *UserService) Suspend(ctx context.Context, principalID string) (int, error) {
	if err := s.Principals.SetPrincipalStatus(ctx, principalID, StatusSuspended); err != nil {
		return 0, err
	}
	return s.closeTunnels(ctx, principalID)
}

// Resume restores a suspended account.
func (s *UserService) Resume(ctx context.Context, principalID string) error {
	return s.Principals.SetPrincipalStatus(ctx, principalID, StatusActive)
}

// Delete removes the account and closes what it had open (AUTH-061). The
// order and the transaction are the store's (AUTH-064); what belongs here is
// that the tunnels go first, so nothing is still serving under an account that
// is about to stop existing.
func (s *UserService) Delete(ctx context.Context, principalID string) (int, error) {
	closed, err := s.closeTunnels(ctx, principalID)
	if err != nil {
		return 0, err
	}
	if err := s.Principals.DeletePrincipal(ctx, principalID); err != nil {
		return closed, err
	}
	return closed, nil
}

func (s *UserService) closeTunnels(ctx context.Context, principalID string) (int, error) {
	if s.Tunnels == nil {
		return 0, nil
	}
	return s.Tunnels.CloseTunnelsOf(ctx, principalID, CloseReasonRevoked)
}
