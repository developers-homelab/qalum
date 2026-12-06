// Package login registers this machine with a server (AUTH-011): the flow
// `qalum login` runs, shared with the daemon's `/logins` endpoint so a client
// without a terminal -- the desktop app -- logs in the same way (plan §3.7, M5).
//
// The flow does everything that is not asking a person: it checks the key this
// machine already holds, generates a new one, registers it, waits for it to be
// approved, stores it, and revokes the key it replaced. Where a person has to
// answer -- the confirmation code the approver was shown (AUTH-026), the name of
// a server logged in to for the first time -- it asks the UI. The CLI answers
// from its terminal, the daemon from `POST /logins/{id}/answer`.
//
// The private key is generated and written in whichever process runs the flow
// and nowhere else: nothing here returns it, and a Result carries only the
// key's id.
package login

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
)

// Options is one login.
type Options struct {
	// Server is the server as given: a saved server's name, or its address
	// written any way that normalizes to the same one, or the address of one
	// that is not saved yet.
	Server string
	// FindLocalServer finds a server the working directory's local config
	// names (CD-092); nil where there is no working directory -- the daemon.
	FindLocalServer func(arg string) (config.ServerEntry, bool, error)
	// Name is what to save a new server under (--name); NameSet says it was
	// given, even empty.
	Name    string
	NameSet bool
	// Label names the device in the console.
	Label string
	// NewKey registers a new key even if the one held still works.
	NewKey bool
	// QR also draws the login URL as a QR code (CD-110).
	QR bool
	// Open opens the login URL in a browser; nil opens nothing.
	Open func(url string) error
	// KeyDir is where keys are kept (CD-019).
	KeyDir string
	// HTTP talks to the server; nil is a client with a 30 s timeout.
	HTTP *http.Client
	// T words a catalogue message in the language of whoever reads it.
	T func(key string, pairs ...any) string
	// SaveServerError words a failure to save a new server's entry; nil
	// returns it as it is.
	SaveServerError func(err error, name, host string) error
}

// UI is the person on the other end of a login.
type UI interface {
	// Out is where results go (the CLI's stdout); Err is where progress and
	// advice go (its stderr).
	Out() io.Writer
	Err() io.Writer
	// Approval is told where the login is approved, once it has been
	// announced on Err.
	Approval(reg *devicekey.Registration)
	// Code returns the next confirmation code entered, or "" when there is
	// nothing to send yet. While it waits it calls watch every interval, and
	// returns watch's error: the approver may call the login off, or the
	// window may close, while nobody is typing.
	Code(ctx context.Context, watch func(context.Context) error, interval time.Duration) (string, error)
	// ServerName names a server logged in to for the first time. def is the
	// answer when there is nobody to ask or nothing is entered; check says
	// why an answer cannot be a new server's name.
	ServerName(ctx context.Context, def string, check func(string) error) (string, error)
}

// Result is a login that succeeded.
type Result struct {
	Server  string
	KeyID   string
	Account *devicekey.Account
	// Kept is set when the key this machine already held still works, and
	// nothing new was registered.
	Kept bool
}

// Error is a login that ended without one, with the CD-036 exit code. Kind
// names it for a client that words it itself.
type Error struct {
	Msg      string
	ExitCode int
	Kind     string
}

func (e *Error) Error() string { return e.Msg }

// Code is the exit code, which is how the CLI picks it up.
func (e *Error) Code() int { return e.ExitCode }

// Kinds of Error.
const (
	KindUsage        = "usage"
	KindRejected     = "rejected"
	KindExpired      = "expired"
	KindFailed       = "failed"
	KindGone         = "gone"
	KindKeyRefused   = "key_refused"
	KindCheckFailed  = "check_failed"
	KindNoInput      = "no_input"
	KindCodesUsedUp  = "codes_used_up"
	KindRegistration = "registration"
	KindNoHost       = "no_host"
)

func usage(msg string) error {
	return &Error{Msg: msg, ExitCode: exitcode.UsageConfigError, Kind: KindUsage}
}

func quoted(s string) string { return fmt.Sprintf("%q", s) }

// Run logs in.
func Run(ctx context.Context, o Options, ui UI) (*Result, error) {
	T := o.T
	wrap := func(key string, err error, pairs ...any) error {
		return fmt.Errorf("%s: %w", T(key, pairs...), err)
	}

	state, err := config.Load()
	if err != nil {
		return nil, wrap("error.loadConfig", err)
	}
	entry, saved := state.FindServer(o.Server)
	if !saved && o.FindLocalServer != nil {
		// CD-092: a server the working directory's local config names is
		// known by that name and address, so `login acme` there works the way
		// it does for a saved server. Once approved it is saved in the user's
		// own config, under the same name, where its key is filed.
		e, ok, err := o.FindLocalServer(o.Server)
		if err != nil {
			return nil, err
		}
		if ok {
			entry, saved = e, true
		}
	}
	if saved && o.NameSet {
		return nil, usage(T("login.nameExisting", "Server", quoted(entry.Name)))
	}
	if !saved {
		host, herr := config.NormalizeServerURL(o.Server)
		if herr != nil {
			return nil, usage(T("error.invalidServerURL", "Value", quoted(o.Server)))
		}
		if o.NameSet {
			if err := CheckNewServerName(state, o.Name, T); err != nil {
				return nil, usage(err.Error())
			}
		}
		// Until the login succeeds the server is known by its address.
		entry = config.ServerEntry{Name: host, Host: host}
	}
	serverName := entry.Name
	if entry.Host == "" {
		return nil, &Error{Msg: T("login.noHost", "Server", quoted(serverName)),
			ExitCode: exitcode.UsageConfigError, Kind: KindNoHost}
	}

	keys := devicekey.NewStore(o.KeyDir)
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	client := &devicekey.Client{HTTP: hc, Host: entry.Host, Out: ui.Err(), QR: o.QR, Open: o.Open}

	// The key this machine already holds for the server, if one was approved.
	// A new key replaces it and revokes it once the new one is stored, so it
	// is kept in hand: the file is about to be overwritten, and a revocation
	// has to be signed by the key it revokes.
	previous, _ := keys.Load(serverName)
	if previous != nil && previous.KeyID == "" {
		previous = nil
	}
	switch {
	case previous != nil && !o.NewKey:
		// Asked first, with a signed request, and kept if the server still
		// accepts it. Registering anew on every run left one more key in the
		// console each time, and let anybody able to run login here swap out a
		// working credential. Only "not accepted" goes on to a new key: a
		// server that cannot answer says nothing about the key, and replacing
		// it would revoke one that works.
		account, err := client.WhoAmI(ctx, previous)
		switch {
		case err == nil:
			if err := selectServer(state, serverName, entry, o, wrap); err != nil {
				return nil, err
			}
			return keepKey(ui, keys, serverName, previous, account, o.Label, T, wrap)
		case !keyNotAccepted(err):
			return nil, &Error{Msg: T("login.checkFailed", "Server", quoted(serverName), "Name", serverName, "Err", err.Error()),
				ExitCode: keyCheckExitCode(err), Kind: KindCheckFailed}
		}
		fmt.Fprintln(ui.Err(), "\n"+T("login.keyNotAccepted",
			"Server", quoted(serverName), "KeyId", ShortKeyID(previous.KeyID)))
	case previous != nil:
		fmt.Fprintln(ui.Err(), "\n"+T("login.existingKey",
			"Server", quoted(serverName), "KeyId", ShortKeyID(previous.KeyID)))
	}

	// In memory. The key reaches the disk in one place, below, once a person
	// has approved it -- so a login that is abandoned, interrupted, rejected
	// or simply not got to yet leaves whatever credential this machine already
	// had exactly where it was.
	key, err := devicekey.NewKey(serverName)
	if err != nil {
		return nil, wrap("login.keyGenFailed", err, "Server", serverName)
	}

	hostname, _ := os.Hostname()
	reg, err := client.Register(ctx, key, hostname, o.Label)
	if err != nil {
		return nil, &Error{Msg: err.Error(), ExitCode: exitcode.AuthFailed, Kind: KindRegistration}
	}
	client.Announce(reg)
	ui.Approval(reg)

	keyID, err := client.Poll(ctx, reg)
	if errors.Is(err, devicekey.ErrConfirmationRequired) {
		keyID, err = confirm(ctx, ui, client, reg, T)
	}
	if err != nil {
		var le *Error
		if errors.As(err, &le) {
			return nil, le
		}
		// A rejection and an expiry are both terminal for this attempt, and
		// both are the user's to act on rather than a transport fault.
		e := &Error{Msg: err.Error(), ExitCode: exitcode.AuthFailed, Kind: KindRegistration}
		switch {
		case errors.Is(err, devicekey.ErrRejected):
			e.Msg, e.Kind = T("login.rejected"), KindRejected
		case errors.Is(err, devicekey.ErrExpired):
			e.Msg, e.Kind = T("login.expired"), KindExpired
		case errors.Is(err, devicekey.ErrFailed):
			e.Msg, e.Kind = T("login.failed"), KindFailed
		case errors.Is(err, devicekey.ErrGone):
			e.Msg, e.Kind = T("login.gone"), KindGone
		}
		return nil, e
	}

	key.KeyID = keyID
	// AUTH-016: ask the server, with the key just approved, whose it is. A
	// signed request rather than a field on the poll: the poll answers anyone
	// holding the login URL, and this answers only the machine with the key.
	// Not knowing is reported and is not a failure -- the key is registered.
	account, accountErr := client.WhoAmI(ctx, key)
	if KeyRefused(accountErr) {
		// The server will not even issue a challenge for the key it just
		// approved: it was revoked on the spot (AUTH-027), most likely by the
		// person who approved it. This machine is not logged in, and the key
		// it already had stays where it was.
		return nil, &Error{Msg: T("login.keyRefused"), ExitCode: exitcode.AuthFailed, Kind: KindKeyRefused}
	}
	// Only now, with the key approved, is a new server given its name.
	if !saved {
		name := o.Name
		if !o.NameSet || name == "" {
			name, err = ui.ServerName(ctx, serverName, func(a string) error { return CheckNewServerName(state, a, T) })
			if err != nil {
				return nil, err
			}
		}
		serverName, entry.Name, key.Server = name, name, name
	}
	key.Account = account
	if err := keys.Save(key); err != nil {
		return nil, wrap("login.storeFailed", err)
	}
	if err := selectServer(state, serverName, entry, o, wrap); err != nil {
		return nil, err
	}

	fmt.Fprintln(ui.Out(), T("login.registered",
		"Host", hostnameOr(hostname, T), "Server", serverName, "KeyId", keyID))
	if account != nil {
		fmt.Fprintln(ui.Out(), T("login.account", "Account", account.String()))
		fmt.Fprintln(ui.Err(), T("login.accountHint", "Server", serverName))
	} else {
		fmt.Fprintln(ui.Err(), T("login.accountUnknown", "Err", accountErr.Error()))
	}
	if previous != nil && previous.KeyID != keyID {
		revokeReplaced(ctx, ui, client, serverName, previous, T)
	}
	if ok, mode, err := keys.CheckMode(serverName); err == nil && !ok {
		fmt.Fprintln(ui.Err(), T("login.keyMode", "Mode", fmt.Sprintf("%04o", mode)))
	}
	return &Result{Server: serverName, KeyID: keyID, Account: account}, nil
}

// selectServer records the server if it is new and makes it the current one.
// AUTH-091: configuration records a reference, never key material. The private
// key is a file of its own, with its own mode (AUTH-097).
func selectServer(state *config.State, serverName string, entry config.ServerEntry, o Options,
	wrap func(string, error, ...any) error) error {
	// Written to the config as it is now, not as it was when the login began
	// (D3): a login waits minutes for an approver, and whatever was saved
	// meanwhile -- by another command or the daemon -- stays.
	var addErr error
	err := config.Update(func(s *config.State) error {
		if _, ok := s.Servers[serverName]; !ok {
			if err := s.AddServer(entry); err != nil {
				addErr = err
				return err
			}
		}
		s.CurrentServer = serverName
		*state = *s
		return nil
	})
	if addErr != nil {
		if o.SaveServerError != nil {
			return o.SaveServerError(addErr, serverName, entry.Host)
		}
		return addErr
	}
	var se *config.StoreError
	if errors.As(err, &se) {
		if se.Op == "load" {
			return wrap("error.loadConfig", se.Err)
		}
		return wrap("error.saveConfig", se.Err)
	}
	return err
}

// keepKey ends a login whose machine already holds a key the server accepts:
// nothing is registered and nothing is revoked. It says which account the key
// acts for and how to replace it, and that a --label, which names a new key,
// was not used.
func keepKey(ui UI, keys *devicekey.Store, serverName string, key *devicekey.Key, account *devicekey.Account,
	label string, T func(string, ...any) string, wrap func(string, error, ...any) error) (*Result, error) {
	// The key file records the account as the server names it now: a key from
	// before accounts were recorded gains one.
	if key.Account == nil || *key.Account != *account {
		key.Account = account
		if err := keys.Save(key); err != nil {
			return nil, wrap("login.storeFailed", err)
		}
	}
	fmt.Fprintln(ui.Out(), T("login.kept", "Server", quoted(serverName), "KeyId", key.KeyID))
	fmt.Fprintln(ui.Out(), T("login.account", "Account", account.String()))
	fmt.Fprintln(ui.Err(), T("login.newKeyHint", "Server", serverName))
	if label != "" {
		fmt.Fprintln(ui.Err(), T("login.labelNotUsed", "Server", serverName))
	}
	return &Result{Server: serverName, KeyID: key.KeyID, Account: account, Kept: true}, nil
}

// keyNotAccepted reports whether checking a key ended in the server saying it
// does not accept it: 401 on the challenge (revoked, or unknown to it) or on
// the signed request (a signature that does not verify, or an account that is
// no longer active). It is the one answer a new key is for.
func keyNotAccepted(err error) bool {
	var re *devicekey.ResponseError
	return errors.As(err, &re) && re.Status == http.StatusUnauthorized
}

// keyCheckExitCode is the exit code of a key check that ended in anything
// else, with the mapping `admin` uses for a signed request (CD-036): no answer,
// or "not now", is retryable; 403 is the account; anything else unexpected.
func keyCheckExitCode(err error) int {
	var re *devicekey.ResponseError
	var ue *url.Error
	switch {
	case errors.As(err, &re) && re.Status == http.StatusForbidden:
		return exitcode.AuthFailed
	case errors.As(err, &re) && devicekey.Transient(re), errors.As(err, &ue):
		return exitcode.ServerUnreachable
	}
	return exitcode.Unspecified
}

// revokeReplaced revokes the key a login has just replaced. Left alone it stays
// live under whichever account approved it, with its private half overwritten
// here -- or not, wherever a copy of the key file went.
//
// It runs after the new key is stored. Revoking closes the channels the old
// key holds (ID-034), and the daemon reconnects them with the key it then
// finds in the file. A key the server no longer accepts has nothing live to
// revoke. Any other failure is a warning: the new key works either way.
func revokeReplaced(ctx context.Context, ui UI, client *devicekey.Client, server string, previous *devicekey.Key,
	T func(string, ...any) string) {
	err := client.Revoke(ctx, previous)
	switch {
	case err == nil && previous.Account != nil:
		fmt.Fprintln(ui.Out(), T("login.revokedPreviousAccount",
			"KeyId", ShortKeyID(previous.KeyID), "Account", previous.Account.String(), "Server", quoted(server)))
	case err == nil:
		fmt.Fprintln(ui.Out(), T("login.revokedPrevious",
			"KeyId", ShortKeyID(previous.KeyID), "Server", quoted(server)))
	case KeyRefused(err):
	default:
		fmt.Fprintln(ui.Err(), T("login.revokePreviousFailed",
			"KeyId", ShortKeyID(previous.KeyID), "Err", err.Error()))
	}
}

// KeyRefused reports whether a signed request failed because the server would
// not issue a challenge for the key -- 401 or 403, an unknown or revoked key. A
// server without the challenge endpoint (404) or one that cannot answer just
// now is not that, and leaves the login standing with only a warning.
func KeyRefused(err error) bool {
	var refused *devicekey.ChallengeError
	var re *devicekey.ResponseError
	if !errors.As(err, &refused) || !errors.As(refused.Err, &re) {
		return false
	}
	return re.Status == http.StatusUnauthorized || re.Status == http.StatusForbidden
}

// confirm sends the confirmation code the approver was shown (AUTH-026). Each
// wrong code costs an attempt; the server rejects the login when they run out.
func confirm(ctx context.Context, ui UI, client *devicekey.Client, reg *devicekey.Registration,
	T func(string, ...any) string) (string, error) {
	// The approver can call the login off while this waits for the code, and
	// the window can close; the UI keeps an eye on both rather than waiting
	// for somebody to type into a login that is already over.
	interval := time.Duration(reg.PollIntervalSec) * time.Second
	if interval < 2*time.Second {
		interval = 2 * time.Second
	}
	watch := func(ctx context.Context) error { return client.Status(ctx, reg) }
	for {
		code, err := ui.Code(ctx, watch, interval)
		if err != nil {
			return "", err
		}
		if code == "" {
			continue
		}
		keyID, err := confirmWhileUnavailable(ctx, client, reg, code)
		var mismatch *devicekey.ConfirmMismatchError
		switch {
		case err == nil:
			return keyID, nil
		case errors.As(err, &mismatch) && mismatch.AttemptsLeft > 0:
			fmt.Fprintln(ui.Err(), T("login.confirm.mismatch", "Left", mismatch.AttemptsLeft))
		case errors.As(err, &mismatch):
			return "", &Error{Msg: T("login.confirm.exhausted"), ExitCode: exitcode.AuthFailed, Kind: KindCodesUsedUp}
		default:
			return "", err
		}
	}
}

// NoInput is the error for a confirmation code nobody can enter.
func NoInput(T func(string, ...any) string) error {
	return &Error{Msg: T("login.confirm.noInput"), ExitCode: exitcode.AuthFailed, Kind: KindNoInput}
}

// confirmWhileUnavailable sends the code, and sends it again while the server
// cannot answer (restarting, or its cache is down). The code is right or wrong
// whenever it is checked; a moment the server cannot check it is not a wrong
// code, and asking the person to type it again would be.
func confirmWhileUnavailable(ctx context.Context, client *devicekey.Client, reg *devicekey.Registration, code string) (string, error) {
	wait := 2 * time.Second
	for {
		keyID, err := client.Confirm(ctx, reg, code)
		if !devicekey.Transient(err) {
			return keyID, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
		if wait *= 2; wait > 30*time.Second {
			wait = 30 * time.Second
		}
	}
}

// CheckNewServerName reports why name cannot be a new server's name, in words
// for the user, or nil.
func CheckNewServerName(state *config.State, name string, T func(string, ...any) string) error {
	if err := config.ValidateServerName(name); err != nil {
		return errors.New(T("login.nameInvalid", "Name", quoted(name)))
	}
	if _, taken := state.Servers[name]; taken {
		return errors.New(T("login.nameTaken", "Name", quoted(name)))
	}
	return nil
}

// ShortKeyID trims a key id to something a person can compare against the
// console without reading 32 hex characters.
func ShortKeyID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func hostnameOr(h string, T func(string, ...any) string) string {
	if h == "" {
		return T("login.thisMachine")
	}
	return h
}
