package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/credential"
	"github.com/developers-homelab/qalum/internal/cli/devicekey"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/i18n"
	"github.com/developers-homelab/qalum/internal/cli/login"
)

// logins.go is `/logins` (plan §3.7, M5): `qalum login` for a client with
// no terminal. The daemon runs the same flow the CLI does (internal/cli/login);
// where the CLI asks its terminal, the daemon asks the client, in the stream,
// and takes the answer from `POST /logins/{id}/answer`.
//
// The key is generated and written here, in the daemon, in the same key
// directory the CLI uses (CD-019). Nothing the daemon sends carries it.
//
// Rollback: `qalum login` does not go through the daemon, so removing these
// routes takes the feature away without touching how the CLI logs in.

// LoginRequest is the body of `POST /logins`.
type LoginRequest struct {
	// Server is a saved server's name, or the address of one.
	Server string `json:"server"`
	// Name saves a server that is not saved yet under this name; without it
	// the client is asked once the login has been approved.
	Name string `json:"name,omitempty"`
	// Label names the device in the console.
	Label string `json:"label,omitempty"`
	// NewKey registers a new key even if the one held still works.
	NewKey bool `json:"new_key,omitempty"`
	// TimeoutSeconds bounds the wait for approval; 0 is 15 minutes.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
	// Lang is the language of the messages; empty is the daemon's.
	Lang string `json:"lang,omitempty"`
}

// LoginEvent is one line of a `POST /logins` stream.
type LoginEvent struct {
	Type string `json:"type"`
	// ID names the login, for answer and cancel (started).
	ID string `json:"id,omitempty"`
	// Stream and Text are a line of what the CLI would have printed
	// (message): "out" for results, "err" for progress and advice.
	Stream string `json:"stream,omitempty"`
	Text   string `json:"text,omitempty"`
	// URL is where the login is approved, Fingerprint the key's, and
	// ExpiresInSeconds how long the URL works (approve).
	URL              string `json:"url,omitempty"`
	Fingerprint      string `json:"fingerprint,omitempty"`
	ExpiresInSeconds int    `json:"expires_in_seconds,omitempty"`
	// Question is what is asked (question): LoginQuestionCode, the
	// confirmation code the approver was shown; LoginQuestionName, what to
	// call a server logged in to for the first time, with Default the answer
	// to an empty one.
	Question string `json:"question,omitempty"`
	Default  string `json:"default,omitempty"`
	// The outcome (done): the server, the key's id -- never the key -- the
	// account it acts for, and whether the key already held was kept.
	Server  string             `json:"server,omitempty"`
	KeyID   string             `json:"key_id,omitempty"`
	Account *devicekey.Account `json:"account,omitempty"`
	Kept    bool               `json:"kept,omitempty"`
	// The failure (error), as an APIError has it.
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
	ExitCode  int    `json:"exit_code,omitempty"`
}

// LoginEvent types and questions.
const (
	LoginStarted  = "started"
	LoginMessage  = "message"
	LoginApprove  = "approve"
	LoginQuestion = "question"
	LoginDone     = "done"
	LoginError    = "error"

	LoginQuestionCode = "code"
	LoginQuestionName = "name"
)

// LoginAnswer is the body of `POST /logins/{id}/answer`.
type LoginAnswer struct {
	Answer string `json:"answer"`
}

// Error codes of /logins.
const (
	// ErrorLoginInProgress: one login at a time; two writing the same key
	// file would leave whichever finished last.
	ErrorLoginInProgress = "login_in_progress"
	// ErrorNoSuchLogin: no login in progress has that id.
	ErrorNoSuchLogin = "no_such_login"
	// ErrorNoQuestion: the login is not waiting for an answer.
	ErrorNoQuestion = "no_question"
)

// loginSession is one login in progress.
type loginSession struct {
	id      string
	cancel  context.CancelFunc
	answers chan string

	mu     sync.Mutex
	asking string // the question waiting for an answer, "" for none
	emit   func(LoginEvent)
	outBuf bytes.Buffer
	errBuf bytes.Buffer
}

func newLoginID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "login_" + hex.EncodeToString(b)
}

func (d *Daemon) handleLogin(w http.ResponseWriter, r *http.Request) {
	d.credentialMu.RLock()
	defer d.credentialMu.RUnlock()
	var req LoginRequest
	if e := readBody(r, &req); e != nil {
		writeError(w, e)
		return
	}
	if req.Server == "" {
		writeError(w, badRequest("a login needs a server"))
		return
	}
	timeout := 15 * time.Minute
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(req.TimeoutSeconds) * time.Second
	}
	// The login lives as long as the request: a client that goes away
	// abandons it, as Ctrl-C does in a terminal.
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	sess := &loginSession{id: newLoginID(), cancel: cancel, answers: make(chan string, 1)}
	d.mu.Lock()
	if d.login != nil {
		d.mu.Unlock()
		writeError(w, &APIError{StatusCode: http.StatusConflict,
			Message: "a login is already in progress; finish or cancel it first",
			Code:    ErrorLoginInProgress, ExitCode: exitcode.UsageConfigError})
		return
	}
	d.login = sess
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.login = nil
		d.mu.Unlock()
	}()

	s := startStream(w, http.StatusOK)
	var sendMu sync.Mutex
	sess.emit = func(e LoginEvent) {
		sendMu.Lock()
		defer sendMu.Unlock()
		_ = s.send(e)
	}
	sess.emit(LoginEvent{Type: LoginStarted, ID: sess.id})

	lang := req.Lang
	T := func(key string, pairs ...any) string {
		if lang == "" {
			return i18n.T(key, pairs...)
		}
		data := map[string]any{}
		for i := 0; i+1 < len(pairs); i += 2 {
			if k, ok := pairs[i].(string); ok {
				data[k] = pairs[i+1]
			}
		}
		return i18n.Localize(lang, key, data)
	}
	res, err := login.Run(ctx, login.Options{
		Server: req.Server, Name: req.Name, NameSet: req.Name != "",
		Label: req.Label, NewKey: req.NewKey,
		KeyDir: credential.KeyDir(),
		T:      T,
	}, sess)
	sess.flush()
	// A login writes the config and a key, done or not (a pending key).
	d.watch.check()
	if err != nil {
		e := LoginEvent{Type: LoginError, Error: err.Error(), ErrorCode: "login_failed", ExitCode: exitcode.Unspecified}
		var le *login.Error
		if errors.As(err, &le) {
			e.ErrorCode, e.ExitCode = le.Kind, le.ExitCode
		} else if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			e.ErrorCode, e.ExitCode = "cancelled", exitcode.AuthFailed
		}
		sess.emit(e)
		return
	}
	sess.emit(LoginEvent{Type: LoginDone, Server: res.Server, KeyID: res.KeyID, Account: res.Account, Kept: res.Kept})
}

func (d *Daemon) loginByID(w http.ResponseWriter, id string) (*loginSession, bool) {
	d.mu.Lock()
	sess := d.login
	d.mu.Unlock()
	if sess == nil || sess.id != id {
		writeError(w, &APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("no login %q is in progress", id),
			Code: ErrorNoSuchLogin, ExitCode: exitcode.UsageConfigError})
		return nil, false
	}
	return sess, true
}

func (d *Daemon) handleLoginAnswer(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.loginByID(w, r.PathValue("id"))
	if !ok {
		return
	}
	var a LoginAnswer
	if e := readBody(r, &a); e != nil {
		writeError(w, e)
		return
	}
	sess.mu.Lock()
	asking := sess.asking
	sess.mu.Unlock()
	if asking == "" {
		writeError(w, &APIError{StatusCode: http.StatusConflict, Message: "the login is not waiting for an answer",
			Code: ErrorNoQuestion, ExitCode: exitcode.UsageConfigError})
		return
	}
	select {
	case sess.answers <- a.Answer:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, &APIError{StatusCode: http.StatusConflict, Message: "an answer is already waiting to be read",
			Code: ErrorNoQuestion, ExitCode: exitcode.UsageConfigError})
	}
}

func (d *Daemon) handleLoginCancel(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.loginByID(w, r.PathValue("id"))
	if !ok {
		return
	}
	sess.cancel()
	w.WriteHeader(http.StatusNoContent)
}

// --- login.UI ------------------------------------------------------------------

// lineWriter turns what the flow prints into message events, a line at a time.
type lineWriter struct {
	sess   *loginSession
	stream string
}

func (lw lineWriter) Write(p []byte) (int, error) {
	lw.sess.mu.Lock()
	buf := &lw.sess.outBuf
	if lw.stream == "err" {
		buf = &lw.sess.errBuf
	}
	buf.Write(p)
	var lines []string
	for {
		i := bytes.IndexByte(buf.Bytes(), '\n')
		if i < 0 {
			break
		}
		lines = append(lines, string(buf.Next(i + 1)[:i]))
	}
	lw.sess.mu.Unlock()
	for _, l := range lines {
		if l != "" {
			lw.sess.emit(LoginEvent{Type: LoginMessage, Stream: lw.stream, Text: l})
		}
	}
	return len(p), nil
}

// flush sends what was printed without a final newline.
func (s *loginSession) flush() {
	for _, w := range []struct {
		stream string
		buf    *bytes.Buffer
	}{{"out", &s.outBuf}, {"err", &s.errBuf}} {
		s.mu.Lock()
		rest := w.buf.String()
		w.buf.Reset()
		s.mu.Unlock()
		if rest != "" {
			s.emit(LoginEvent{Type: LoginMessage, Stream: w.stream, Text: rest})
		}
	}
}

func (s *loginSession) Out() io.Writer { return lineWriter{s, "out"} }
func (s *loginSession) Err() io.Writer { return lineWriter{s, "err"} }

func (s *loginSession) Approval(reg *devicekey.Registration) {
	s.emit(LoginEvent{Type: LoginApprove, URL: reg.LoginURL, Fingerprint: reg.Fingerprint,
		ExpiresInSeconds: reg.ExpiresInSec})
}

// ask puts a question to the client unless it is already waiting for an
// answer to it.
func (s *loginSession) ask(question, def string) {
	s.mu.Lock()
	already := s.asking == question
	s.asking = question
	s.mu.Unlock()
	if !already {
		s.emit(LoginEvent{Type: LoginQuestion, Question: question, Default: def})
	}
}

func (s *loginSession) answered() {
	s.mu.Lock()
	s.asking = ""
	s.mu.Unlock()
}

func (s *loginSession) Code(ctx context.Context, watch func(context.Context) error, interval time.Duration) (string, error) {
	s.ask(LoginQuestionCode, "")
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
			if err := watch(ctx); err != nil {
				return "", err
			}
		case a := <-s.answers:
			s.answered()
			return a, nil
		}
	}
}

func (s *loginSession) ServerName(ctx context.Context, def string, check func(string) error) (string, error) {
	for {
		s.ask(LoginQuestionName, def)
		var answer string
		select {
		case <-ctx.Done():
			// The login has succeeded; losing it over a question nobody
			// answered would be the worse outcome.
			return def, nil
		case answer = <-s.answers:
			s.answered()
		}
		if answer == "" {
			answer = def
		}
		if err := check(answer); err != nil {
			s.emit(LoginEvent{Type: LoginMessage, Stream: "err", Text: err.Error()})
			continue
		}
		return answer, nil
	}
}
