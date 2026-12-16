//go:build integration

// Package servercontract pins the external HTTP and WebSocket behavior of
// qalum-server from a strict black-box perspective. It MUST NOT import any
// package under internal/ so the exact same suite can verify both the legacy
// server and the refactored panGOlin server without modification.
package servercontract

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	jose "github.com/go-jose/go-jose/v4"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

const (
	contractControlHost  = "localhost"
	contractTunnelDomain = "tunnel.example.test"
	seedAdminUser        = "admin"
	seedAdminPass        = "admin-password-123"
	seedAdminName        = "Admin Root"
)

var (
	builtServerBin    string
	builtSeedAdminBin string
)

func TestMain(m *testing.M) {
	tmpDir, err := os.MkdirTemp("", "qalum-servercontract-bins-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "servercontract: mkdirtemp: %v\n", err)
		os.Exit(1)
	}

	root, err := findRepoRoot()
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		fmt.Fprintf(os.Stderr, "servercontract: repo root: %v\n", err)
		os.Exit(1)
	}

	exeSuffix := ""
	if runtime.GOOS == "windows" {
		exeSuffix = ".exe"
	}

	builtServerBin = strings.TrimSpace(os.Getenv("QALUM_CONTRACT_SERVER_BIN"))
	if builtServerBin == "" {
		builtServerBin = filepath.Join(tmpDir, "qalum-server"+exeSuffix)
		if err := buildBinary(root, "./cmd/qalum-server", builtServerBin); err != nil {
			_ = os.RemoveAll(tmpDir)
			fmt.Fprintf(os.Stderr, "servercontract: build qalum-server: %v\n", err)
			os.Exit(1)
		}
	}

	builtSeedAdminBin = strings.TrimSpace(os.Getenv("QALUM_CONTRACT_SEEDADMIN_BIN"))
	if builtSeedAdminBin == "" {
		builtSeedAdminBin = filepath.Join(tmpDir, "seedadmin"+exeSuffix)
		if err := buildBinary(root, "./cmd/seedadmin", builtSeedAdminBin); err != nil {
			_ = os.RemoveAll(tmpDir)
			fmt.Fprintf(os.Stderr, "servercontract: build seedadmin: %v\n", err)
			os.Exit(1)
		}
	}

	code := m.Run()
	_ = os.RemoveAll(tmpDir)
	os.Exit(code)
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found")
		}
		dir = parent
	}
}

func buildBinary(repoRoot, pkg, outPath string) error {
	cmd := exec.Command("go", "build", "-o", outPath, pkg)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return nil
}

func freeLoopbackAddr(t *testing.T) (addr string, port string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral port: %v", err)
	}
	defer func() { _ = ln.Close() }()
	_, port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	return "127.0.0.1:" + port, port
}

type serverOptions struct {
	extraYAML       string
	disableSeed     bool
	dataDir         string
	auditArchiveDir string
	randomFallback  bool
	maxTunnelsPerID int
	localAccounts   *bool
	pollInterval    string
	enableDebug     bool
}

type contractServer struct {
	t           *testing.T
	publicAddr  string
	publicPort  string
	adminAddr   string
	debugAddr   string
	controlBase string
	dataDir     string
	archiveDir  string
	cmd         *exec.Cmd
	logs        *lockedBuffer
	transport   *http.Transport
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startContractServer(t *testing.T, opts serverOptions) *contractServer {
	t.Helper()

	pubAddr, pubPort := freeLoopbackAddr(t)
	adminAddr, _ := freeLoopbackAddr(t)
	debugAddr := ""
	if opts.enableDebug {
		debugAddr, _ = freeLoopbackAddr(t)
	}

	dataDir := opts.dataDir
	if dataDir == "" {
		dataDir = t.TempDir()
	}
	archiveDir := opts.auditArchiveDir
	if archiveDir == "" {
		archiveDir = filepath.Join(dataDir, "audit-archives")
	}
	pollInterval := opts.pollInterval
	if pollInterval == "" {
		pollInterval = "1s"
	}
	maxTunnels := opts.maxTunnelsPerID
	if maxTunnels == 0 {
		maxTunnels = 10
	}

	var cfg strings.Builder
	fmt.Fprintf(&cfg, "server:\n")
	fmt.Fprintf(&cfg, "  listen: %q\n", pubAddr)
	fmt.Fprintf(&cfg, "  adminListen: %q\n", adminAddr)
	fmt.Fprintf(&cfg, "  debugListen: %q\n", debugAddr)
	fmt.Fprintf(&cfg, "  dataDir: %q\n", filepath.ToSlash(dataDir))
	fmt.Fprintf(&cfg, "  drainTimeout: 2s\n")
	fmt.Fprintf(&cfg, "  nodeID: \"contract-node\"\n")
	fmt.Fprintf(&cfg, "control:\n")
	fmt.Fprintf(&cfg, "  host: %q\n", contractControlHost)
	fmt.Fprintf(&cfg, "domains:\n")
	fmt.Fprintf(&cfg, "  - id: \"default\"\n")
	fmt.Fprintf(&cfg, "    host: %q\n", contractTunnelDomain)
	fmt.Fprintf(&cfg, "    default: true\n")
	fmt.Fprintf(&cfg, "    reservedLabels: [\"www\", \"api\"]\n")
	fmt.Fprintf(&cfg, "tunnels:\n")
	fmt.Fprintf(&cfg, "  gracePeriod: 2s\n")
	fmt.Fprintf(&cfg, "  randomFallback: %t\n", opts.randomFallback)
	fmt.Fprintf(&cfg, "limits:\n")
	fmt.Fprintf(&cfg, "  maxTunnelsPerIdentity: %d\n", maxTunnels)
	fmt.Fprintf(&cfg, "console:\n")
	fmt.Fprintf(&cfg, "  enabled: true\n")
	fmt.Fprintf(&cfg, "  pollInterval: %s\n", pollInterval)
	fmt.Fprintf(&cfg, "audit:\n")
	fmt.Fprintf(&cfg, "  retention: 0s\n")
	fmt.Fprintf(&cfg, "  archive:\n")
	fmt.Fprintf(&cfg, "    dir: %q\n", filepath.ToSlash(archiveDir))
	if !opts.disableSeed {
		fmt.Fprintf(&cfg, "seed:\n")
		fmt.Fprintf(&cfg, "  username: %q\n", seedAdminUser)
		fmt.Fprintf(&cfg, "  password: %q\n", seedAdminPass)
		fmt.Fprintf(&cfg, "  name: %q\n", seedAdminName)
	}
	if opts.localAccounts != nil || opts.extraYAML != "" {
		if opts.localAccounts != nil {
			fmt.Fprintf(&cfg, "identity:\n")
			fmt.Fprintf(&cfg, "  localAccounts: %t\n", *opts.localAccounts)
		}
		if opts.extraYAML != "" {
			cfg.WriteString(opts.extraYAML)
			if !strings.HasSuffix(opts.extraYAML, "\n") {
				cfg.WriteByte('\n')
			}
		}
	}
	if dbURL := strings.TrimSpace(os.Getenv("QALUM_CONTRACT_DATABASE_URL")); dbURL != "" {
		fmt.Fprintf(&cfg, "database:\n")
		fmt.Fprintf(&cfg, "  url: %q\n", dbURL)
	}

	cfgPath := filepath.Join(t.TempDir(), "qalum-server.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfg.String()), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	logs := &lockedBuffer{}
	cmd := exec.Command(builtServerBin, "-config", cfgPath)
	cmd.Stdout = logs
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start qalum-server: %v", err)
	}

	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err == nil && (host == contractControlHost || strings.HasSuffix(host, "."+contractTunnelDomain)) {
				return dialer.DialContext(ctx, network, "127.0.0.1:"+port)
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}

	srv := &contractServer{
		t:           t,
		publicAddr:  pubAddr,
		publicPort:  pubPort,
		adminAddr:   adminAddr,
		debugAddr:   debugAddr,
		controlBase: "http://" + contractControlHost + ":" + pubPort,
		dataDir:     dataDir,
		archiveDir:  archiveDir,
		cmd:         cmd,
		logs:        logs,
		transport:   tr,
	}

	t.Cleanup(func() {
		tr.CloseIdleConnections()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
		if t.Failed() {
			t.Logf("qalum-server logs:\n%s", logs.String())
		}
	})

	srv.waitReady(15 * time.Second)
	return srv
}

func (s *contractServer) waitReady(timeout time.Duration) {
	s.t.Helper()
	client := &http.Client{Timeout: 1 * time.Second}
	deadline := time.Now().Add(timeout)
	var lastErr error
	var lastStatus int
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://" + s.adminAddr + "/readyz")
		if err == nil {
			lastStatus = resp.StatusCode
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		} else {
			lastErr = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.t.Fatalf("qalum-server did not become ready within %s (lastStatus=%d lastErr=%v); logs:\n%s", timeout, lastStatus, lastErr, s.logs.String())
}

func (s *contractServer) newHTTPClient(followRedirects bool) *http.Client {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{
		Transport: s.transport,
		Jar:       jar,
		Timeout:   15 * time.Second,
	}
	if !followRedirects {
		c.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return c
}

type browserSession struct {
	s           *contractServer
	client      *http.Client
	accessToken string
	principalID string
}

func (s *contractServer) login(username, password string) *browserSession {
	s.t.Helper()
	bs := &browserSession{s: s, client: s.newHTTPClient(false)}
	resp, body := bs.doJSON(http.MethodPost, "/v1/console/auth/login", map[string]any{
		"username": username,
		"password": password,
	})
	if resp.StatusCode != http.StatusOK {
		s.t.Fatalf("login(%s) = %d: %s", username, resp.StatusCode, body)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		Principal   struct {
			ID string `json:"id"`
		} `json:"principal"`
	}
	mustUnmarshal(s.t, body, &out)
	if out.AccessToken == "" || out.Principal.ID == "" {
		s.t.Fatalf("login response missing token or principal: %s", body)
	}
	bs.accessToken = out.AccessToken
	bs.principalID = out.Principal.ID
	return bs
}

func (b *browserSession) doJSON(method, path string, payload any) (*http.Response, []byte) {
	b.s.t.Helper()
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			b.s.t.Fatalf("marshal payload: %v", err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, b.s.controlBase+path, bodyReader)
	if err != nil {
		b.s.t.Fatalf("new request %s %s: %v", method, path, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.accessToken)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		b.s.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		b.s.t.Fatalf("read %s %s body: %v", method, path, err)
	}
	return resp, data
}

func (s *contractServer) anonJSON(method, path string, payload any) (*http.Response, []byte) {
	s.t.Helper()
	bs := &browserSession{s: s, client: s.newHTTPClient(false)}
	return bs.doJSON(method, path, payload)
}

func (s *contractServer) issueDeviceChallenge(keyID string) []byte {
	s.t.Helper()
	resp, body := s.anonJSON(http.MethodPost, "/v1/auth/devicekey/challenge", map[string]any{"key_id": keyID})
	if resp.StatusCode != http.StatusOK {
		s.t.Fatalf("issue challenge(%s) = %d: %s", keyID, resp.StatusCode, body)
	}
	var out struct {
		Challenge string `json:"challenge"`
	}
	mustUnmarshal(s.t, body, &out)
	nonce, err := base64.RawURLEncoding.DecodeString(out.Challenge)
	if err != nil || len(nonce) != protocol.ChallengeBytes {
		s.t.Fatalf("bad challenge %q: err=%v len=%d", out.Challenge, err, len(nonce))
	}
	return nonce
}

func (s *contractServer) signedDeviceRequest(method, path string, payload any, keyID string, priv ed25519.PrivateKey) (*http.Response, []byte) {
	s.t.Helper()
	var raw []byte
	if payload != nil {
		var err error
		raw, err = json.Marshal(payload)
		if err != nil {
			s.t.Fatalf("marshal signed payload: %v", err)
		}
	}
	nonce := s.issueDeviceChallenge(keyID)
	req, err := http.NewRequest(method, s.controlBase+path, bytes.NewReader(raw))
	if err != nil {
		s.t.Fatalf("new signed request: %v", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	protocol.SignRequest(req, raw, keyID, priv, nonce)
	client := s.newHTTPClient(false)
	resp, err := client.Do(req)
	if err != nil {
		s.t.Fatalf("signed %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func (s *contractServer) dialControlChannel(ctx context.Context, headers http.Header) (*websocket.Conn, *http.Response, error) {
	wsURL := "ws://" + contractControlHost + ":" + s.publicPort + "/connect"
	return websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: s.transport},
		HTTPHeader: headers,
	})
}

func (s *contractServer) dialDeviceControlChannel(ctx context.Context, keyID string, priv ed25519.PrivateKey, padBase64 bool) (*websocket.Conn, *http.Response, error) {
	nonce := s.issueDeviceChallenge(keyID)
	sig := ed25519.Sign(priv, protocol.ChallengeMessage(protocol.Audience(contractControlHost), keyID, nonce))
	enc := base64.RawURLEncoding
	if padBase64 {
		enc = base64.URLEncoding
	}
	headers := http.Header{
		protocol.HeaderDeviceKeyID: {keyID},
		protocol.HeaderChallenge:   {enc.EncodeToString(nonce)},
		protocol.HeaderSignature:   {enc.EncodeToString(sig)},
	}
	return s.dialControlChannel(ctx, headers)
}

func (s *contractServer) registerAndApproveDevice(bs *browserSession, hostname, label string) (keyID string, pub ed25519.PublicKey, priv ed25519.PrivateKey) {
	s.t.Helper()
	var err error
	pub, priv, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		s.t.Fatalf("generate ed25519 key: %v", err)
	}
	resp, body := s.anonJSON(http.MethodPost, "/v1/auth/devicekey/register", map[string]any{
		"public_key": base64.RawURLEncoding.EncodeToString(pub),
		"hostname":   hostname,
		"label":      label,
	})
	if resp.StatusCode != http.StatusOK {
		s.t.Fatalf("register device = %d: %s", resp.StatusCode, body)
	}
	var reg struct {
		Handle string `json:"handle"`
	}
	mustUnmarshal(s.t, body, &reg)

	resp, body = bs.doJSON(http.MethodPost, "/v1/console/device/pending/"+reg.Handle+"/approve", nil)
	if resp.StatusCode != http.StatusOK {
		s.t.Fatalf("approve device = %d: %s", resp.StatusCode, body)
	}
	var approved struct {
		DeviceKey struct {
			ID string `json:"id"`
		} `json:"device_key"`
	}
	mustUnmarshal(s.t, body, &approved)
	if approved.DeviceKey.ID == "" {
		s.t.Fatalf("expected immediate key id on approve: %s", body)
	}
	return approved.DeviceKey.ID, pub, priv
}

func mustUnmarshal(t *testing.T, data []byte, dst any) {
	t.Helper()
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatalf("json.Unmarshal failed: %v\nbody: %s", err, string(data))
	}
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, desc)
}

// --- Self-contained fake OIDC IdP (supports HTTPS self-signed CA + PKCE S256 + groups) ---

type contractFakeIDP struct {
	t            *testing.T
	srv          *httptest.Server
	key          *rsa.PrivateKey
	kid          string
	caPEM        string
	mu           sync.Mutex
	nextSubject  string
	nextEmail    string
	nextName     string
	nextGroups   []string
	issuedByCode map[string]idpIssuedCode
}

type idpIssuedCode struct {
	nonce         string
	codeChallenge string
	subject       string
	email         string
	name          string
	groups        []string
	clientID      string
}

func newContractFakeIDP(t *testing.T, useTLS bool) *contractFakeIDP {
	return newContractFakeIDPWithIssuerSuffix(t, useTLS, "")
}

func newContractFakeIDPWithIssuerSuffix(t *testing.T, useTLS bool, issuerSuffix string) *contractFakeIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	idp := &contractFakeIDP{
		t:            t,
		key:          key,
		kid:          "contract-idp-key-1",
		nextSubject:  "ext-sub-1",
		nextEmail:    "ext@example.test",
		nextName:     "External User",
		issuedByCode: map[string]idpIssuedCode{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                idp.srv.URL + issuerSuffix,
			"authorization_endpoint":                idp.srv.URL + "/authorize",
			"token_endpoint":                        idp.srv.URL + "/token",
			"jwks_uri":                              idp.srv.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{
			Keys: []jose.JSONWebKey{{
				Key:       key.Public(),
				KeyID:     idp.kid,
				Algorithm: string(jose.RS256),
				Use:       "sig",
			}},
		})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		state := q.Get("state")
		redirectURI := q.Get("redirect_uri")
		code := "code-" + randHex(8)
		idp.mu.Lock()
		idp.issuedByCode[code] = idpIssuedCode{
			nonce:         q.Get("nonce"),
			codeChallenge: q.Get("code_challenge"),
			subject:       idp.nextSubject,
			email:         idp.nextEmail,
			name:          idp.nextName,
			groups:        append([]string(nil), idp.nextGroups...),
			clientID:      q.Get("client_id"),
		}
		idp.mu.Unlock()
		u, err := url.Parse(redirectURI)
		if err != nil {
			http.Error(w, "bad redirect_uri", http.StatusBadRequest)
			return
		}
		rq := u.Query()
		rq.Set("code", code)
		rq.Set("state", state)
		u.RawQuery = rq.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		code := r.FormValue("code")
		verifier := r.FormValue("code_verifier")
		idp.mu.Lock()
		issued, ok := idp.issuedByCode[code]
		delete(idp.issuedByCode, code)
		idp.mu.Unlock()
		if !ok {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		if issued.codeChallenge != "" {
			sum := sha256.Sum256([]byte(verifier))
			got := base64.RawURLEncoding.EncodeToString(sum[:])
			if got != issued.codeChallenge {
				http.Error(w, `{"error":"invalid_grant","error_description":"pkce mismatch"}`, http.StatusBadRequest)
				return
			}
		}
		claims := map[string]any{
			"iss":            idp.srv.URL + issuerSuffix,
			"sub":            issued.subject,
			"aud":            issued.clientID,
			"exp":            time.Now().Add(10 * time.Minute).Unix(),
			"iat":            time.Now().Unix(),
			"nonce":          issued.nonce,
			"email":          issued.email,
			"email_verified": true,
			"name":           issued.name,
		}
		if len(issued.groups) > 0 {
			claims["groups"] = issued.groups
		}
		idToken := idp.signClaims(claims)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "fake-access-" + randHex(6),
			"token_type":   "Bearer",
			"expires_in":   600,
			"id_token":     idToken,
		})
	})

	if useTLS {
		idp.srv = httptest.NewTLSServer(mux)
		cert := idp.srv.Certificate()
		idp.caPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	} else {
		idp.srv = httptest.NewServer(mux)
	}
	t.Cleanup(idp.srv.Close)
	return idp
}

func (f *contractFakeIDP) setNextUser(sub, email, name string, groups []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextSubject = sub
	f.nextEmail = email
	f.nextName = name
	f.nextGroups = append([]string(nil), groups...)
}

func (f *contractFakeIDP) signClaims(claims map[string]any) string {
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: f.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", f.kid),
	)
	if err != nil {
		f.t.Fatalf("new jose signer: %v", err)
	}
	raw, _ := json.Marshal(claims)
	obj, err := signer.Sign(raw)
	if err != nil {
		f.t.Fatalf("sign id token: %v", err)
	}
	tok, err := obj.CompactSerialize()
	if err != nil {
		f.t.Fatalf("serialize id token: %v", err)
	}
	return tok
}

func (f *contractFakeIDP) certPool() *x509.CertPool {
	pool := x509.NewCertPool()
	if f.caPEM != "" {
		pool.AppendCertsFromPEM([]byte(f.caPEM))
	}
	return pool
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}
