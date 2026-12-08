//go:build integration

package servercontract

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/developers-homelab/qalum/pkg/protocol"
)

// fakeTunnelClient speaks QALUM Control Channel wire protocol v2 or v3 and
// forwards incoming HTTP requests and WebSocket upgrades to an upstream target.
type fakeTunnelClient struct {
	ws        *websocket.Conn
	version   int
	allocated string
	public    string
	upstream  string // host:port of local httptest.Server
	cancel    context.CancelFunc
	done      chan struct{}
	writeMu   sync.Mutex
}

func startFakeTunnelClient(
	t *testing.T,
	srv *contractServer,
	headers http.Header,
	reg protocol.Frame,
	upstreamAddr string,
) *fakeTunnelClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ws, resp, err := srv.dialControlChannel(ctx, headers)
	if err != nil {
		cancel()
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial control channel (status=%d): %v", status, err)
	}
	ws.SetReadLimit(protocol.MaxFrameBytes)

	alloc := registerTunnelFrame(t, ctx, ws, reg)
	fc := &fakeTunnelClient{
		ws:        ws,
		version:   alloc.Proto,
		allocated: alloc.Allocated,
		public:    alloc.PublicHost,
		upstream:  upstreamAddr,
		cancel:    cancel,
		done:      make(chan struct{}),
	}
	go fc.loop(ctx)
	t.Cleanup(func() { fc.close() })
	return fc
}

func (f *fakeTunnelClient) close() {
	f.cancel()
	_ = f.ws.Close(websocket.StatusNormalClosure, "test done")
	<-f.done
}

func (f *fakeTunnelClient) writeFrame(ctx context.Context, fr protocol.Frame) error {
	isBin, msg, err := protocol.Marshal(fr, f.version)
	if err != nil {
		return err
	}
	typ := websocket.MessageText
	if isBin {
		typ = websocket.MessageBinary
	}
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	return f.ws.Write(ctx, typ, msg)
}

func (f *fakeTunnelClient) loop(ctx context.Context) {
	defer close(f.done)
	var mu sync.Mutex
	bodyPipes := map[string]*io.PipeWriter{}

	for {
		typ, data, err := f.ws.Read(ctx)
		if err != nil {
			mu.Lock()
			for _, pw := range bodyPipes {
				_ = pw.Close()
			}
			mu.Unlock()
			return
		}
		fr, err := protocol.Unmarshal(typ == websocket.MessageBinary, data)
		if err != nil {
			return
		}
		switch fr.T {
		case protocol.TypeReq:
			pr, pw := io.Pipe()
			mu.Lock()
			bodyPipes[fr.SID] = pw
			mu.Unlock()
			go f.handleStream(ctx, fr, pr, func() {
				mu.Lock()
				delete(bodyPipes, fr.SID)
				mu.Unlock()
			})
		case protocol.TypeBody:
			mu.Lock()
			pw := bodyPipes[fr.SID]
			mu.Unlock()
			if pw != nil {
				if len(fr.Data) > 0 {
					_, _ = pw.Write(fr.Data)
				}
				if fr.End {
					_ = pw.Close()
				}
			}
		case protocol.TypeErr:
			mu.Lock()
			pw := bodyPipes[fr.SID]
			mu.Unlock()
			if pw != nil {
				_ = pw.CloseWithError(io.ErrUnexpectedEOF)
			}
		}
	}
}

func (f *fakeTunnelClient) handleStream(ctx context.Context, reqFrame protocol.Frame, reqBody *io.PipeReader, cleanup func()) {
	defer cleanup()
	defer func() { _ = reqBody.Close() }()

	hdr := reqFrame.Header()
	if strings.EqualFold(hdr.Get("Upgrade"), "websocket") {
		f.handleUpgrade(ctx, reqFrame, hdr, reqBody)
		return
	}

	targetURL := "http://" + f.upstream + reqFrame.Path
	if reqFrame.Query != "" {
		targetURL += "?" + reqFrame.Query
	}
	httpReq, err := http.NewRequestWithContext(ctx, reqFrame.Method, targetURL, reqBody)
	if err != nil {
		_ = f.writeFrame(ctx, protocol.Frame{T: protocol.TypeErr, SID: reqFrame.SID, Status: http.StatusBadGateway, Reason: err.Error()})
		return
	}
	httpReq.Header = hdr
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		_ = f.writeFrame(ctx, protocol.Frame{T: protocol.TypeErr, SID: reqFrame.SID, Status: http.StatusBadGateway, Reason: err.Error()})
		return
	}
	defer func() { _ = resp.Body.Close() }()

	_ = f.writeFrame(ctx, protocol.Frame{
		T:      protocol.TypeResp,
		SID:    reqFrame.SID,
		Status: resp.StatusCode,
		H:      protocol.HeaderFields(resp.Header),
	})
	buf := make([]byte, 16<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			_ = f.writeFrame(ctx, protocol.Frame{T: protocol.TypeBody, SID: reqFrame.SID, Data: chunk, End: rerr == io.EOF})
		} else if rerr == io.EOF {
			_ = f.writeFrame(ctx, protocol.Frame{T: protocol.TypeBody, SID: reqFrame.SID, End: true})
		}
		if rerr != nil {
			return
		}
	}
}

func (f *fakeTunnelClient) handleUpgrade(ctx context.Context, reqFrame protocol.Frame, hdr http.Header, reqBody *io.PipeReader) {
	conn, err := net.DialTimeout("tcp", f.upstream, 5*time.Second)
	if err != nil {
		_ = f.writeFrame(ctx, protocol.Frame{T: protocol.TypeErr, SID: reqFrame.SID, Status: http.StatusBadGateway, Reason: err.Error()})
		return
	}
	defer func() { _ = conn.Close() }()

	target := reqFrame.Path
	if reqFrame.Query != "" {
		target += "?" + reqFrame.Query
	}
	var rawReq bytes.Buffer
	rawReq.WriteString(reqFrame.Method + " " + target + " HTTP/1.1\r\n")
	rawReq.WriteString("Host: " + f.upstream + "\r\n")
	for k, vs := range hdr {
		if strings.EqualFold(k, "Host") {
			continue
		}
		for _, v := range vs {
			rawReq.WriteString(k + ": " + v + "\r\n")
		}
	}
	rawReq.WriteString("\r\n")
	if _, err := conn.Write(rawReq.Bytes()); err != nil {
		return
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: reqFrame.Method})
	if err != nil {
		_ = f.writeFrame(ctx, protocol.Frame{T: protocol.TypeErr, SID: reqFrame.SID, Status: http.StatusBadGateway, Reason: err.Error()})
		return
	}
	_ = f.writeFrame(ctx, protocol.Frame{
		T:      protocol.TypeResp,
		SID:    reqFrame.SID,
		Status: resp.StatusCode,
		H:      protocol.HeaderFields(resp.Header),
	})

	// Relay client -> upstream in background.
	go func() {
		_, _ = io.Copy(conn, reqBody)
		_ = conn.Close()
	}()
	// Relay upstream -> client.
	buf := make([]byte, 16<<10)
	for {
		n, rerr := br.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			_ = f.writeFrame(ctx, protocol.Frame{T: protocol.TypeBody, SID: reqFrame.SID, Data: chunk, End: rerr != nil})
		} else if rerr != nil {
			_ = f.writeFrame(ctx, protocol.Frame{T: protocol.TypeBody, SID: reqFrame.SID, End: true})
		}
		if rerr != nil {
			return
		}
	}
}

func TestContract_ExposureForwardingQuotasControlHostIsolationAndTelemetry(t *testing.T) {
	// Local upstream supporting HTTP echo + WebSocket echo.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer func() { _ = c.CloseNow() }()
			for {
				typ, msg, err := c.Read(r.Context())
				if err != nil {
					return
				}
				if err := c.Write(r.Context(), typ, append([]byte("echo:"), msg...)); err != nil {
					return
				}
			}
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Add("X-Multi", "v1")
		w.Header().Add("X-Multi", "v2")
		w.Header().Set("X-Upstream-Path", r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(append([]byte("ok:"), body...))
	}))
	defer upstream.Close()
	upstreamAddr := strings.TrimPrefix(upstream.URL, "http://")

	srv := startContractServer(t, serverOptions{
		randomFallback:  false,
		maxTunnelsPerID: 2,
	})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// Create user Grace whose tunnels will test quota, session ledger, and post-delete snapshot preservation.
	resp, body := admin.doJSON(http.MethodPost, "/v1/console/admin/users", map[string]any{
		"username":     "grace",
		"password":     "grace-pass-123",
		"display_name": "Grace Hopper",
		"is_admin":     false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create grace = %d: %s", resp.StatusCode, body)
	}
	var graceCreated struct {
		Principal struct {
			ID string `json:"id"`
		} `json:"principal"`
	}
	mustUnmarshal(t, body, &graceCreated)
	graceID := graceCreated.Principal.ID
	grace := srv.login("grace", "grace-pass-123")
	resp, body = grace.doJSON(http.MethodPost, "/v1/console/me/apikeys", map[string]any{"label": "grace-key"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create grace api key = %d: %s", resp.StatusCode, body)
	}
	var graceKey struct {
		Secret string `json:"secret"`
	}
	mustUnmarshal(t, body, &graceKey)
	graceHeaders := http.Header{"Authorization": {"Bearer " + graceKey.Secret}}

	// 1) Protocol v2 tunnel ("v2demo") + HTTP forwarding + repeated headers + Control Host isolation.
	fcV2 := startFakeTunnelClient(t, srv, graceHeaders, protocol.Frame{
		T:      protocol.TypeRegister,
		Prefix: "v2demo",
		Proto:  2,
	}, upstreamAddr)
	if fcV2.version != 2 || fcV2.allocated != "v2demo" {
		t.Fatalf("expected proto=2 allocated=v2demo, got proto=%d alloc=%s", fcV2.version, fcV2.allocated)
	}

	pubClient := srv.newHTTPClient(false)
	req, _ := http.NewRequest(http.MethodPost, "http://v2demo."+contractTunnelDomain+":"+srv.publicPort+"/hello", strings.NewReader("world-v2"))
	pubResp, err := pubClient.Do(req)
	if err != nil {
		t.Fatalf("public v2 HTTP request: %v", err)
	}
	pubBody, _ := io.ReadAll(pubResp.Body)
	_ = pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusOK || string(pubBody) != "ok:world-v2" {
		t.Fatalf("v2 response = %d %q", pubResp.StatusCode, pubBody)
	}
	if vals := pubResp.Header.Values("X-Multi"); len(vals) != 2 || vals[0] != "v1" || vals[1] != "v2" {
		t.Fatalf("repeated response headers lost on v2: %v", vals)
	}

	// Control Host isolation (CN-003): /v1/console/me on tunnel domain MUST route to upstream, NOT console API!
	isoResp, err := pubClient.Get("http://v2demo." + contractTunnelDomain + ":" + srv.publicPort + "/v1/console/me")
	if err != nil {
		t.Fatalf("isolation request: %v", err)
	}
	isoBody, _ := io.ReadAll(isoResp.Body)
	_ = isoResp.Body.Close()
	if isoResp.StatusCode != http.StatusOK || isoResp.Header.Get("X-Upstream-Path") != "/v1/console/me" || string(isoBody) != "ok:" {
		t.Fatalf("tunnel domain leaked into console API! status=%d hdr=%q body=%q", isoResp.StatusCode, isoResp.Header.Get("X-Upstream-Path"), isoBody)
	}

	// 2) Protocol v3 tunnel ("v3demo") + binary body + WebSocket forwarding.
	fcV3 := startFakeTunnelClient(t, srv, graceHeaders, protocol.Frame{
		T:        protocol.TypeRegister,
		Prefix:   "v3demo",
		Proto:    2,
		ProtoMax: 3,
	}, upstreamAddr)
	if fcV3.version != 3 || fcV3.allocated != "v3demo" {
		t.Fatalf("expected proto=3 allocated=v3demo, got proto=%d alloc=%s", fcV3.version, fcV3.allocated)
	}

	reqV3, _ := http.NewRequest(http.MethodPost, "http://v3demo."+contractTunnelDomain+":"+srv.publicPort+"/bin", strings.NewReader("binary-v3-payload"))
	respV3, err := pubClient.Do(reqV3)
	if err != nil {
		t.Fatalf("public v3 HTTP request: %v", err)
	}
	bodyV3, _ := io.ReadAll(respV3.Body)
	_ = respV3.Body.Close()
	if respV3.StatusCode != http.StatusOK || string(bodyV3) != "ok:binary-v3-payload" {
		t.Fatalf("v3 response = %d %q", respV3.StatusCode, bodyV3)
	}

	// WebSocket echo over v3 tunnel.
	wsCtx, wsCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer wsCancel()
	wsTun, _, err := websocket.Dial(wsCtx, "ws://v3demo."+contractTunnelDomain+":"+srv.publicPort+"/ws", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: srv.transport},
	})
	if err != nil {
		t.Fatalf("dial WS through tunnel: %v", err)
	}
	if err := wsTun.Write(wsCtx, websocket.MessageText, []byte("ping-tunnel")); err != nil {
		t.Fatalf("write WS through tunnel: %v", err)
	}
	_, echoMsg, err := wsTun.Read(wsCtx)
	if err != nil {
		t.Fatalf("read WS echo through tunnel: %v", err)
	}
	if string(echoMsg) != "echo:ping-tunnel" {
		t.Fatalf("expected echo:ping-tunnel, got %q", echoMsg)
	}
	_ = wsTun.Close(websocket.StatusNormalClosure, "done")

	// 3) Quota enforcement (maxTunnelsPerIdentity=2): 3rd tunnel for Grace MUST be refused!
	qCtx, qCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer qCancel()
	wsQuota, _, err := srv.dialControlChannel(qCtx, graceHeaders)
	if err != nil {
		t.Fatalf("dial 3rd channel for quota check: %v", err)
	}
	rawReg, _ := protocol.Encode(protocol.Frame{T: protocol.TypeRegister, Prefix: "third", Proto: 2})
	_ = wsQuota.Write(qCtx, websocket.MessageText, rawReg)
	typ, data, rerr := wsQuota.Read(qCtx)
	if rerr != nil {
		t.Fatalf("expected err frame on quota exceeded, got read err: %v", rerr)
	}
	errFrame, _ := protocol.Unmarshal(typ == websocket.MessageBinary, data)
	if errFrame.T != protocol.TypeErr {
		t.Fatalf("expected TypeErr on quota exceeded, got %+v", errFrame)
	}
	_ = wsQuota.CloseNow()

	// 4) Reserved label ("www") and conflict with acceptRandom + randomFallback:false -> NoSubstitute:true.
	adminKeyResp, adminKeyBody := admin.doJSON(http.MethodPost, "/v1/console/me/apikeys", map[string]any{"label": "admin-key"})
	if adminKeyResp.StatusCode != http.StatusCreated {
		t.Fatalf("create admin api key = %d: %s", adminKeyResp.StatusCode, adminKeyBody)
	}
	var adminKey struct {
		Secret string `json:"secret"`
	}
	mustUnmarshal(t, adminKeyBody, &adminKey)
	adminBearer := http.Header{"Authorization": {"Bearer " + adminKey.Secret}}

	// Reserved label "www" refused.
	wsRes, _, err := srv.dialControlChannel(qCtx, adminBearer)
	if err != nil {
		t.Fatalf("dial for reserved label: %v", err)
	}
	rawRes, _ := protocol.Encode(protocol.Frame{T: protocol.TypeRegister, Prefix: "www", Proto: 2})
	_ = wsRes.Write(qCtx, websocket.MessageText, rawRes)
	typ, data, _ = wsRes.Read(qCtx)
	resErr, _ := protocol.Unmarshal(typ == websocket.MessageBinary, data)
	if resErr.T != protocol.TypeErr {
		t.Fatalf("expected TypeErr for reserved label www, got %+v", resErr)
	}
	_ = wsRes.CloseNow()

	// Conflict on "v2demo" with AcceptRandom:true when randomFallback=false -> TypeErr + NoSubstitute:true.
	wsConf, _, err := srv.dialControlChannel(qCtx, adminBearer)
	if err != nil {
		t.Fatalf("dial for conflict check: %v", err)
	}
	rawConf, _ := protocol.Encode(protocol.Frame{T: protocol.TypeRegister, Prefix: "v2demo", Proto: 2, AcceptRandom: true})
	_ = wsConf.Write(qCtx, websocket.MessageText, rawConf)
	typ, data, _ = wsConf.Read(qCtx)
	confErr, _ := protocol.Unmarshal(typ == websocket.MessageBinary, data)
	if confErr.T != protocol.TypeErr || !confErr.NoSubstitute {
		t.Fatalf("expected TypeErr with NoSubstitute=true, got %+v", confErr)
	}
	_ = wsConf.CloseNow()

	// 5) Admin force-closes Grace's v2demo connection via POST /admin/connections/{session_id}/close.
	resp, body = admin.doJSON(http.MethodGet, "/v1/console/admin/connections", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/connections = %d: %s", resp.StatusCode, body)
	}
	var adminConns struct {
		Connections []struct {
			SessionID string `json:"session_id"`
			Prefix    string `json:"prefix"`
			Requests  int64  `json:"requests"`
			BytesIn   int64  `json:"bytes_in"`
			BytesOut  int64  `json:"bytes_out"`
		} `json:"connections"`
	}
	mustUnmarshal(t, body, &adminConns)
	v2SessionID := ""
	for _, c := range adminConns.Connections {
		if c.Prefix == "v2demo" {
			v2SessionID = c.SessionID
			if c.Requests < 2 || c.BytesIn < 1 || c.BytesOut < 1 {
				t.Fatalf("expected live counters > 0 on v2demo, got %+v", c)
			}
		}
	}
	if v2SessionID == "" {
		t.Fatalf("v2demo not found in /admin/connections: %s", body)
	}

	resp, body = admin.doJSON(http.MethodPost, "/v1/console/admin/connections/"+v2SessionID+"/close", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin force close = %d: %s", resp.StatusCode, body)
	}
	select {
	case <-fcV2.done:
	case <-time.After(5 * time.Second):
		t.Fatal("fcV2 was not disconnected after admin close")
	}
	fcV3.close()

	// 6) Telemetry session ledger persists counters AND principal_label_snapshot survives user deletion (AUD-012).
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/admin/users/"+graceID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete grace = %d: %s", resp.StatusCode, body)
	}

	waitUntil(t, 5*time.Second, "ended session ledger for grace", func() bool {
		resp, body := admin.doJSON(http.MethodGet, "/v1/console/admin/sessions?principal="+graceID, nil)
		if resp.StatusCode != http.StatusOK {
			return false
		}
		var out struct {
			Sessions []struct {
				ID              string `json:"id"`
				PrincipalName   string `json:"principal_name"`
				AllocatedPrefix string `json:"allocated_prefix"`
				EndedAt         string `json:"ended_at"`
				Requests        int64  `json:"requests"`
				BytesIn         int64  `json:"bytes_in"`
				BytesOut        int64  `json:"bytes_out"`
			} `json:"sessions"`
		}
		if json.Unmarshal(body, &out) != nil {
			return false
		}
		for _, s := range out.Sessions {
			if s.ID == v2SessionID && s.EndedAt != "" && s.PrincipalName == "Grace Hopper" && s.Requests >= 2 && s.BytesIn > 0 && s.BytesOut > 0 {
				return true
			}
		}
		return false
	})

	// 7) Admin listener health & metrics endpoints.
	adminHTTP := &http.Client{Timeout: 5 * time.Second}
	for _, ep := range []string{"/healthz", "/readyz", "/metrics"} {
		r, err := adminHTTP.Get("http://" + srv.adminAddr + ep)
		if err != nil {
			t.Fatalf("GET admin %s: %v", ep, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET admin %s = %d, want 200", ep, r.StatusCode)
		}
	}
}

func TestContract_RemotePairingCommandDispatchAndDeviceKeyCascadeRevoke(t *testing.T) {
	srv := startContractServer(t, serverOptions{})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// Enable Remote globally.
	resp, body := admin.doJSON(http.MethodPut, "/v1/console/admin/remote/policy", map[string]any{
		"default": "allow",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /admin/remote/policy = %d: %s", resp.StatusCode, body)
	}

	// Register and approve a device key for admin.
	devKeyID, _, devPriv := srv.registerAndApproveDevice(admin, "remote-host", "Remote Machine")

	// Start Remote pairing signed with the device key.
	remotePub, remotePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen remote key: %v", err)
	}
	resp, body = srv.signedDeviceRequest(http.MethodPost, "/v1/console/me/remote/pairings", map[string]any{
		"remote_public_key": protocol.EncodeKey(remotePub),
		"hostname":          "remote-host",
	}, devKeyID, devPriv)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start remote pairing = %d: %s", resp.StatusCode, body)
	}
	var pairStart struct {
		DeviceID        string `json:"device_id"`
		PairingVersion  int    `json:"pairing_version"`
		Code            string `json:"code"`
		ConfirmURL      string `json:"confirm_url"`
		ServerPublicKey string `json:"server_public_key"`
	}
	mustUnmarshal(t, body, &pairStart)
	if pairStart.DeviceID == "" || pairStart.Code == "" || pairStart.ServerPublicKey == "" || pairStart.PairingVersion < 1 {
		t.Fatalf("unexpected pairing start response: %s", body)
	}
	serverPubRaw, err := protocol.DecodeKey(pairStart.ServerPublicKey)
	if err != nil || len(serverPubRaw) != ed25519.PublicKeySize {
		t.Fatalf("invalid server_public_key: %q", pairStart.ServerPublicKey)
	}
	serverPub := ed25519.PublicKey(serverPubRaw)

	// Confirm pairing from browser session with code + password.
	resp, body = admin.doJSON(http.MethodPost, "/v1/console/me/remote/pairings/"+pairStart.DeviceID+"/confirm", map[string]any{
		"code":     pairStart.Code,
		"password": seedAdminPass,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirm remote pairing = %d: %s", resp.StatusCode, body)
	}

	// Connect Remote channel: POST /v1/remote/challenge -> GET /v1/remote/connect.
	resp, body = srv.anonJSON(http.MethodPost, protocol.RemoteChallengePath, map[string]any{
		"device_id": pairStart.DeviceID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/remote/challenge = %d: %s", resp.StatusCode, body)
	}
	var rc struct {
		Nonce string `json:"nonce"`
	}
	mustUnmarshal(t, body, &rc)
	nonceBytes, err := protocol.DecodeKey(rc.Nonce)
	if err != nil {
		t.Fatalf("decode remote nonce: %v", err)
	}
	sig := protocol.SignRemoteChallenge(remotePriv, protocol.Audience(contractControlHost), pairStart.DeviceID, nonceBytes)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	remoteWS, _, err := websocket.Dial(ctx, "ws://"+contractControlHost+":"+srv.publicPort+protocol.RemoteConnectPath, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: srv.transport},
		HTTPHeader: http.Header{
			protocol.HeaderRemoteDevice: {pairStart.DeviceID},
			protocol.HeaderChallenge:    {rc.Nonce},
			protocol.HeaderSignature:    {sig},
		},
	})
	if err != nil {
		t.Fatalf("dial remote WS: %v", err)
	}
	defer func() { _ = remoteWS.CloseNow() }()

	// Server MUST send RemoteHello first.
	_, helloRaw, err := remoteWS.Read(ctx)
	if err != nil {
		t.Fatalf("read remote hello: %v", err)
	}
	var hello protocol.RemoteMessage
	mustUnmarshal(t, helloRaw, &hello)
	if hello.T != protocol.RemoteHello || hello.DeviceID != pairStart.DeviceID || hello.PairingVersion != pairStart.PairingVersion {
		t.Fatalf("unexpected remote hello: %+v", hello)
	}

	// Device sends valid snapshot with 1 closed connection.
	snapRaw, _ := json.Marshal(protocol.RemoteMessage{
		T:          protocol.RemoteSnapshot,
		Generation: hello.Generation,
		Seq:        1,
		Connections: []protocol.RemoteConnection{{
			ID:      "conn-1",
			Name:    "web",
			Scope:   protocol.RemoteScopeGlobal,
			Version: "v1",
			Target:  "127.0.0.1:3000",
			Prefix:  "remote-web",
			State:   protocol.RemoteStateClosed,
		}},
	})
	if err := remoteWS.Write(ctx, websocket.MessageText, snapRaw); err != nil {
		t.Fatalf("write remote snapshot: %v", err)
	}

	// Wait until /v1/console/me/remote/devices reports online=true && synced=true.
	waitUntil(t, 5*time.Second, "remote device online and synced", func() bool {
		resp, body := admin.doJSON(http.MethodGet, "/v1/console/me/remote/devices", nil)
		if resp.StatusCode != http.StatusOK {
			return false
		}
		var out struct {
			Devices []struct {
				ID     string `json:"id"`
				Online bool   `json:"online"`
				Synced bool   `json:"synced"`
			} `json:"devices"`
		}
		if json.Unmarshal(body, &out) != nil {
			return false
		}
		for _, d := range out.Devices {
			if d.ID == pairStart.DeviceID && d.Online && d.Synced {
				return true
			}
		}
		return false
	})

	// Trigger an open command from console in background; device verifies Ed25519 command signature and replies result.
	openDone := make(chan int, 1)
	var openBody []byte
	go func() {
		r, b := admin.doJSON(http.MethodPost, "/v1/console/me/remote/devices/"+pairStart.DeviceID+"/connections/conn-1/open", map[string]any{
			"op_id":          "op-open-1",
			"config_version": "v1",
		})
		openBody = b
		openDone <- r.StatusCode
	}()

	_, cmdRaw, err := remoteWS.Read(ctx)
	if err != nil {
		t.Fatalf("read remote cmd: %v", err)
	}
	var cmd protocol.RemoteMessage
	mustUnmarshal(t, cmdRaw, &cmd)
	if cmd.T != protocol.RemoteCmd || cmd.Action != protocol.RemoteOpen || cmd.OpID != "op-open-1" {
		t.Fatalf("unexpected remote cmd: %+v", cmd)
	}
	if !protocol.VerifyCommand(serverPub, protocol.Audience(contractControlHost), cmd) {
		t.Fatalf("server command signature failed VerifyCommand!")
	}
	resRaw, _ := json.Marshal(protocol.RemoteMessage{
		T:          protocol.RemoteResult,
		OpID:       cmd.OpID,
		OK:         true,
		InstanceID: "inst-1",
		PublicURL:  "https://remote-web." + contractTunnelDomain,
	})
	if err := remoteWS.Write(ctx, websocket.MessageText, resRaw); err != nil {
		t.Fatalf("write remote result: %v", err)
	}

	status := <-openDone
	if status != http.StatusOK || !strings.Contains(string(openBody), `"inst-1"`) {
		t.Fatalf("remote open HTTP response = %d: %s", status, openBody)
	}

	// RM-013: Revoking the owning device key MUST cascade-revoke the Remote pairing and close the Remote WS.
	resp, body = admin.doJSON(http.MethodDelete, "/v1/console/me/devicekeys/"+devKeyID, map[string]any{
		"reason": "cascade test",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke owning device key = %d: %s", resp.StatusCode, body)
	}

	// Device should receive RemoteRevoke or close within 5s.
	revCtx, revCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer revCancel()
	for {
		_, msg, rerr := remoteWS.Read(revCtx)
		if rerr != nil {
			break
		}
		var m protocol.RemoteMessage
		if json.Unmarshal(msg, &m) == nil && m.T == protocol.RemoteRevoke {
			// Wait for socket close next, or accept revoke notice.
			break
		}
	}

	// Challenge for revoked Remote device MUST return 404.
	resp, body = srv.anonJSON(http.MethodPost, protocol.RemoteChallengePath, map[string]any{
		"device_id": pairStart.DeviceID,
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("challenge after device-key cascade revoke = %d, want 404: %s", resp.StatusCode, body)
	}
}

func TestContract_ConsoleSPAAndEventStream(t *testing.T) {
	srv := startContractServer(t, serverOptions{pollInterval: "1s"})
	admin := srv.login(seedAdminUser, seedAdminPass)

	// 1) GET / on Control Host redirects 302 -> /console/; GET /console/ returns 200 HTML.
	anonClient := srv.newHTTPClient(false)
	rootResp, err := anonClient.Get(srv.controlBase + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = rootResp.Body.Close()
	if rootResp.StatusCode != http.StatusFound || rootResp.Header.Get("Location") != "/console/" {
		t.Fatalf("GET / = %d Location=%q, want 302 /console/", rootResp.StatusCode, rootResp.Header.Get("Location"))
	}

	spaResp, err := anonClient.Get(srv.controlBase + "/console/")
	if err != nil {
		t.Fatalf("GET /console/: %v", err)
	}
	spaBody, _ := io.ReadAll(spaResp.Body)
	_ = spaResp.Body.Close()
	if spaResp.StatusCode != http.StatusOK || !strings.Contains(spaResp.Header.Get("Content-Type"), "text/html") || len(spaBody) == 0 {
		t.Fatalf("GET /console/ = %d ct=%q len=%d", spaResp.StatusCode, spaResp.Header.Get("Content-Type"), len(spaBody))
	}

	// 2) CN-075: GET /v1/console/events streams NDJSON: hello -> connections on tunnel open -> end(session) on logout.
	streamCtx, streamCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer streamCancel()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.controlBase+"/v1/console/events", nil)
	req.Header.Set("Authorization", "Bearer "+admin.accessToken)
	streamClient := &http.Client{Transport: srv.transport}
	evResp, err := streamClient.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/console/events: %v", err)
	}
	defer func() { _ = evResp.Body.Close() }()
	if evResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/console/events = %d", evResp.StatusCode)
	}
	if !strings.HasPrefix(evResp.Header.Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("expected application/x-ndjson, got %q", evResp.Header.Get("Content-Type"))
	}

	eventsCh := make(chan struct {
		Type   string `json:"type"`
		Node   string `json:"node"`
		Reason string `json:"reason"`
	}, 32)
	go func() {
		defer close(eventsCh)
		sc := bufio.NewScanner(evResp.Body)
		for sc.Scan() {
			var ev struct {
				Type   string `json:"type"`
				Node   string `json:"node"`
				Reason string `json:"reason"`
			}
			if json.Unmarshal(sc.Bytes(), &ev) == nil {
				eventsCh <- ev
			}
		}
	}()

	// First event MUST be hello with node name.
	select {
	case ev := <-eventsCh:
		if ev.Type != "hello" || ev.Node != "contract-node" {
			t.Fatalf("expected hello from contract-node, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for hello event")
	}

	// Open a tunnel -> must emit a "connections" event.
	kResp, kBody := admin.doJSON(http.MethodPost, "/v1/console/me/apikeys", map[string]any{"label": "sse-key"})
	if kResp.StatusCode != http.StatusCreated {
		t.Fatalf("create sse api key = %d: %s", kResp.StatusCode, kBody)
	}
	var ak struct {
		Secret string `json:"secret"`
	}
	mustUnmarshal(t, kBody, &ak)
	ws, _, err := srv.dialControlChannel(streamCtx, http.Header{"Authorization": {"Bearer " + ak.Secret}})
	if err != nil {
		t.Fatalf("dial control channel for sse: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()
	_ = registerTunnelFrame(t, streamCtx, ws, protocol.Frame{T: protocol.TypeRegister, Prefix: "sse-live", Proto: 2})

	sawConnections := false
	deadline := time.After(5 * time.Second)
	for !sawConnections {
		select {
		case ev, ok := <-eventsCh:
			if !ok {
				t.Fatal("event stream closed before connections event")
			}
			if ev.Type == "connections" {
				sawConnections = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for connections event")
		}
	}

	// Logout admin session -> next tick re-authorises and emits {"type":"end","reason":"session"}.
	loResp, _ := admin.doJSON(http.MethodPost, "/v1/console/auth/logout", nil)
	if loResp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d, want 204", loResp.StatusCode)
	}

	sawEnd := false
	endDeadline := time.After(5 * time.Second)
	for !sawEnd {
		select {
		case ev, ok := <-eventsCh:
			if !ok {
				t.Fatal("event stream closed without end event")
			}
			if ev.Type == "end" && ev.Reason == "session" {
				sawEnd = true
			}
		case <-endDeadline:
			t.Fatal("timed out waiting for end(session) event")
		}
	}
}
