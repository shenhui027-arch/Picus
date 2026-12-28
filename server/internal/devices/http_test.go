package devices_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edge"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/jobs"
)

const (
	adminName  = "devtest-admin"
	viewerName = "devtest-viewer"
	password   = "devtest-password"
)

type env struct {
	t            *testing.T
	pool         *pgxpool.Pool
	mod          *devices.Module
	srv          *httptest.Server
	adminCookie  string
	viewerCookie string
}

// setup connects to the test database, resets the device tables and starts a server. It skips the
// test when PICUS_TEST_DATABASE_URL is not set.
func setup(t *testing.T, edgeDir string) *env {
	t.Helper()
	ctx := context.Background()
	pool := devices.DatabaseForTest(t)
	mustExec(t, pool, `DELETE FROM devices`)
	mustExec(t, pool, `DELETE FROM edge_enrollment_tokens`)
	mustExec(t, pool, `DELETE FROM edge_revoked_credentials`)
	mustExec(t, pool, `DELETE FROM audit_log WHERE action LIKE 'device.%'`)
	mustExec(t, pool, `DELETE FROM users WHERE username IN ($1, $2)`, adminName, viewerName)

	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, `INSERT INTO users (username, password_hash, role) VALUES ($1, $3, 'admin'), ($2, $3, 'viewer')`, adminName, viewerName, string(hashed))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE username IN ($1, $2)`, adminName, viewerName)
		_, _ = pool.Exec(bg, `DELETE FROM devices`)
		_, _ = pool.Exec(bg, `DELETE FROM edge_enrollment_tokens`)
		_, _ = pool.Exec(bg, `DELETE FROM edge_revoked_credentials`)
	})

	authService := auth.NewService(pool)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mod := devices.New(pool, jobs.New(pool, log), authService, edgeDir, "https://picus.example.com", "registry.example.com/picus-edge:1.0", log, "9.9.9")
	cfg := config.Config{Server: config.Server{SiteName: "测试", Timezone: "Asia/Shanghai"}}
	srv := httptest.NewServer(httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, pool.Ping, mod))
	t.Cleanup(srv.Close)

	e := &env{t: t, pool: pool, mod: mod, srv: srv}
	for name, dst := range map[string]*string{adminName: &e.adminCookie, viewerName: &e.viewerCookie} {
		token, _, err := authService.Login(ctx, name, password, "test")
		if err != nil {
			t.Fatalf("login %s: %v", name, err)
		}
		*dst = "picus_session=" + token
	}
	return e
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// do sends a request; a non-nil body is sent as JSON. cookie may be empty.
func (e *env) do(method, path, cookie string, body any) (int, []byte) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, data
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (e *env) newToken() string {
	e.t.Helper()
	status, body := e.do("POST", "/api/v1/devices/enrollment-tokens", e.adminCookie, struct{}{})
	if status != http.StatusCreated {
		e.t.Fatalf("create token: %d %s", status, body)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Token == "" {
		e.t.Fatalf("token response %s: %v", body, err)
	}
	return out.Token
}

func facts(hostname string) edgeproto.HostFacts {
	return edgeproto.HostFacts{
		Hostname: hostname, OS: "linux", Platform: "ubuntu", PlatformVersion: "24.04", Arch: "x86_64", CPUCores: 4,
		Interfaces: []edgeproto.Interface{
			{Name: "lo", Addrs: []string{"127.0.0.1/8"}, Up: true},
			{Name: "eth0", MAC: "02:00:00:00:00:01", Addrs: []string{"fe80::1/64", "10.20.30.40/24"}, Up: true},
		},
	}
}

type enrolled struct {
	ID         int64
	Credential string
}

func (e *env) enroll(hostname string) enrolled {
	return e.enrollAs(hostname, "", "", "")
}

func (e *env) enrollAs(hostname, runtime, machineID, bootID string) enrolled {
	e.t.Helper()
	f := facts(hostname)
	f.EdgeRuntime, f.MachineID, f.BootID = runtime, machineID, bootID
	status, body := e.do("POST", "/api/v1/devices/enroll", "", edgeproto.EnrollRequest{Token: e.newToken(), Facts: f})
	if status != http.StatusCreated {
		e.t.Fatalf("enroll: %d %s", status, body)
	}
	var out edgeproto.EnrollResponse
	if err := json.Unmarshal(body, &out); err != nil {
		e.t.Fatal(err)
	}
	return enrolled{ID: out.DeviceID, Credential: out.Credential}
}

func (e *env) getDevice(id int64) devices.Device {
	e.t.Helper()
	status, body := e.do("GET", "/api/v1/devices/"+itoa(id), e.viewerCookie, nil)
	if status != http.StatusOK {
		e.t.Fatalf("get device %d: %d %s", id, status, body)
	}
	var out struct {
		Device devices.Device `json:"device"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		e.t.Fatal(err)
	}
	return out.Device
}

func (e *env) listDevices() []devices.Device {
	e.t.Helper()
	status, body := e.do("GET", "/api/v1/devices", e.viewerCookie, nil)
	if status != http.StatusOK {
		e.t.Fatalf("list devices: %d %s", status, body)
	}
	var out struct {
		Items []devices.Device `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		e.t.Fatal(err)
	}
	if out.Total != len(out.Items) {
		e.t.Fatalf("total %d != %d items", out.Total, len(out.Items))
	}
	return out.Items
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// eventually polls until cond holds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (e *env) dial(credential string) (*websocket.Conn, *http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	header := http.Header{}
	if credential != "" {
		header.Set("Authorization", "Bearer "+credential)
	}
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/api/v1/devices/tunnel", &websocket.DialOptions{HTTPHeader: header})
}

func (e *env) connect(credential string) *websocket.Conn {
	e.t.Helper()
	conn, res, err := e.dial(credential)
	if err != nil {
		e.t.Fatalf("dial tunnel: %v (response %v)", err, res)
	}
	e.t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func send(t *testing.T, conn *websocket.Conn, messageType, id string, payload any) {
	t.Helper()
	frame, err := edgeproto.Encode(messageType, id, payload)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Fatalf("send %s: %v", messageType, err)
	}
}

// hello sends the current Edge hello and reads the server's hello_ack.
func hello(t *testing.T, conn *websocket.Conn, version string) edgeproto.HelloAck {
	t.Helper()
	return helloWith(t, conn, edgeproto.Hello{
		EdgeVersion: version,
		Protocol:    &edgeproto.ProtocolRange{Min: edgeproto.ProtocolMin, Max: edgeproto.ProtocolMax},
		Features:    edgeproto.Features,
	})
}

func helloWith(t *testing.T, conn *websocket.Conn, h edgeproto.Hello) edgeproto.HelloAck {
	t.Helper()
	send(t, conn, edgeproto.TypeHello, "", h)
	frame := readEnvelope(t, conn)
	var ack edgeproto.HelloAck
	if frame.Type != edgeproto.TypeHelloAck || json.Unmarshal(frame.Payload, &ack) != nil {
		t.Fatalf("frame after hello = %+v", frame)
	}
	return ack
}

func readEnvelope(t *testing.T, conn *websocket.Conn) edgeproto.Envelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var envelope edgeproto.Envelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope
}

// watchClose reads until the connection ends and reports that on the returned channel.
func watchClose(conn *websocket.Conn) <-chan error {
	done := make(chan error, 1)
	go func() {
		for {
			if _, _, err := conn.Read(context.Background()); err != nil {
				done <- err
				return
			}
		}
	}()
	return done
}

func waitClosed(t *testing.T, done <-chan error, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: connection was not closed by the server", what)
	}
}

// bringOnline connects the device and sends hello, so the server has registered the tunnel.
func (e *env) bringOnline(d enrolled, version string) *websocket.Conn {
	e.t.Helper()
	conn := e.connect(d.Credential)
	hello(e.t, conn, version)
	eventually(e.t, "device online", func() bool { return e.getDevice(d.ID).Status == "online" })
	return conn
}

func TestCreateEnrollmentToken(t *testing.T) {
	e := setup(t, t.TempDir())

	if status, _ := e.do("POST", "/api/v1/devices/enrollment-tokens", "", struct{}{}); status != http.StatusUnauthorized {
		t.Errorf("anonymous: %d, want 401", status)
	}
	if status, _ := e.do("POST", "/api/v1/devices/enrollment-tokens", e.viewerCookie, struct{}{}); status != http.StatusForbidden {
		t.Errorf("viewer: %d, want 403", status)
	}
	if n := e.count(`SELECT count(*) FROM edge_enrollment_tokens`); n != 0 {
		t.Fatalf("refused requests created %d tokens", n)
	}

	status, body := e.do("POST", "/api/v1/devices/enrollment-tokens", e.adminCookie, struct{}{})
	if status != http.StatusCreated {
		t.Fatalf("admin: %d %s", status, body)
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Token == "" {
		t.Fatal("no token returned")
	}
	if d := time.Until(out.ExpiresAt); d < 55*time.Minute || d > 61*time.Minute {
		t.Errorf("expires in %v, want about 1h", d)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'device.enrollment_token.create' AND actor = $1`, adminName); n != 1 {
		t.Errorf("audit rows = %d, want 1", n)
	}

	// Only the SHA-256 is stored.
	sum := sha256.Sum256([]byte(out.Token))
	if n := e.count(`SELECT count(*) FROM edge_enrollment_tokens WHERE token_hash = $1`, sum[:]); n != 1 {
		t.Errorf("rows with sha256(token) = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM edge_enrollment_tokens WHERE token_hash = $1`, []byte(out.Token)); n != 0 {
		t.Errorf("the plaintext token is stored")
	}
}

func TestEnroll(t *testing.T) {
	e := setup(t, t.TempDir())
	enrollBody := func(token, host string) edgeproto.EnrollRequest {
		return edgeproto.EnrollRequest{Token: token, Facts: facts(host)}
	}

	token := e.newToken()
	status, body := e.do("POST", "/api/v1/devices/enroll", "", enrollBody(token, "web-01"))
	if status != http.StatusCreated {
		t.Fatalf("enroll: %d %s", status, body)
	}
	var out edgeproto.EnrollResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.DeviceID <= 0 || out.Credential == "" {
		t.Fatalf("incomplete response: %s", body)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'device.enroll'`); n != 1 {
		t.Errorf("enroll audit rows = %d, want 1", n)
	}
	// The credential is stored only as its hash.
	sum := sha256.Sum256([]byte(out.Credential))
	if n := e.count(`SELECT count(*) FROM edge_credentials c JOIN edge_agents a ON a.id = c.agent_id WHERE c.secret_hash = $1 AND a.device_id = $2`, sum[:], out.DeviceID); n != 1 {
		t.Errorf("credential hash rows = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM edge_credentials WHERE secret_hash = $1`, []byte(out.Credential)); n != 0 {
		t.Errorf("the plaintext credential is stored")
	}
	if strings.Contains(string(body), token) {
		t.Errorf("the response repeats the enrollment token")
	}
	device := e.getDevice(out.DeviceID)
	if device.Name != "web-01" || device.Facts.Hostname != "web-01" || device.PrimaryIP != "10.20.30.40" {
		t.Errorf("stored device wrong: %+v", device)
	}

	// The token is single use.
	if status, _ := e.do("POST", "/api/v1/devices/enroll", "", enrollBody(token, "web-02")); status != http.StatusUnauthorized {
		t.Errorf("reused token: %d, want 401", status)
	}
	if status, _ := e.do("POST", "/api/v1/devices/enroll", "", enrollBody("0123456789abcdef", "web-02")); status != http.StatusUnauthorized {
		t.Errorf("made-up token: %d, want 401", status)
	}

	// Expired token.
	expired := e.newToken()
	hashed := sha256.Sum256([]byte(expired))
	mustExec(t, e.pool, `UPDATE edge_enrollment_tokens SET expires_at = now() - interval '1 minute' WHERE token_hash = $1`, hashed[:])
	if status, _ := e.do("POST", "/api/v1/devices/enroll", "", enrollBody(expired, "web-03")); status != http.StatusUnauthorized {
		t.Errorf("expired token: %d, want 401", status)
	}

	// Missing hostname or token is a bad request, and does not spend the token.
	fresh := e.newToken()
	if status, _ := e.do("POST", "/api/v1/devices/enroll", "", enrollBody(fresh, "")); status != http.StatusBadRequest {
		t.Errorf("no hostname: %d, want 400", status)
	}
	if status, _ := e.do("POST", "/api/v1/devices/enroll", "", enrollBody("", "web-04")); status != http.StatusBadRequest {
		t.Errorf("no token: %d, want 400", status)
	}
	if status, _ := e.do("POST", "/api/v1/devices/enroll", "", enrollBody(fresh, "web-04")); status != http.StatusCreated {
		t.Errorf("token spent by a rejected request: %d", status)
	}

	// Failed and invalid attempts create no devices.
	if n := e.count(`SELECT count(*) FROM devices`); n != 2 {
		t.Errorf("devices = %d, want 2 (web-01, web-04)", n)
	}
}

func TestEnrollConcurrentSameToken(t *testing.T) {
	e := setup(t, t.TempDir())
	token := e.newToken()

	const attempts = 12
	statuses := make([]int, attempts)
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i], _ = e.do("POST", "/api/v1/devices/enroll", "", edgeproto.EnrollRequest{Token: token, Facts: facts("race-" + itoa(int64(i)))})
		}()
	}
	wg.Wait()

	created := 0
	for _, s := range statuses {
		switch s {
		case http.StatusCreated:
			created++
		case http.StatusUnauthorized:
		default:
			t.Errorf("unexpected status %d", s)
		}
	}
	if created != 1 {
		t.Errorf("%d enrollments succeeded with one token, want 1", created)
	}
	if n := e.count(`SELECT count(*) FROM devices`); n != 1 {
		t.Errorf("devices = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM edge_credentials`); n != 1 {
		t.Errorf("credentials = %d, want 1", n)
	}
}

func TestTunnelRejectsBadCredentials(t *testing.T) {
	e := setup(t, t.TempDir())
	e.enroll("web-01")

	for name, credential := range map[string]string{"missing": "", "wrong": "not-the-credential"} {
		conn, res, err := e.dial(credential)
		if err == nil {
			_ = conn.CloseNow()
			t.Fatalf("%s credential: connected", name)
		}
		if res == nil || res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s credential: response %v, want 401", name, res)
			continue
		}
		if got := res.Header.Get(edgeproto.RevokedHeader); got != "" {
			t.Errorf("%s credential: unexpected revoked header %q", name, got)
		}
		wantUnknown := ""
		if name == "wrong" {
			wantUnknown = "1"
		}
		if got := res.Header.Get(edgeproto.UnknownCredentialHeader); got != wantUnknown {
			t.Errorf("%s credential: unknown header = %q, want %q", name, got, wantUnknown)
		}
	}
}

func TestTunnelRevokedAfterRemoval(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	if status, _ := e.do("DELETE", "/api/v1/devices/"+itoa(d.ID), e.adminCookie, nil); status != http.StatusNoContent {
		t.Fatalf("remove: %d", status)
	}
	_, res, err := e.dial(d.Credential)
	if err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("dial after removal: err %v, response %v, want 401", err, res)
	}
	if res.Header.Get(edgeproto.RevokedHeader) != "1" {
		t.Errorf("401 for a removed device lacks %s", edgeproto.RevokedHeader)
	}
	if got := res.Header.Get(edgeproto.UnknownCredentialHeader); got != "" {
		t.Errorf("401 for a removed device has unexpected unknown header %q", got)
	}
	sum := sha256.Sum256([]byte(d.Credential))
	if n := e.count(`SELECT count(*) FROM edge_revoked_credentials WHERE secret_hash = $1 AND device_id = $2`, sum[:], d.ID); n != 1 {
		t.Errorf("revoked credential hash rows = %d, want 1", n)
	}
}

func TestTunnelUnknownUntilRestored(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	var name string
	var agentID int64
	var deviceFacts, secretHash []byte
	if err := e.pool.QueryRow(context.Background(), `SELECT d.name, d.facts, c.secret_hash, a.id
		FROM devices d JOIN edge_agents a ON a.device_id = d.id JOIN edge_credentials c ON c.agent_id = a.id WHERE d.id = $1`, d.ID,
	).Scan(&name, &deviceFacts, &secretHash, &agentID); err != nil {
		t.Fatalf("save device for restore: %v", err)
	}
	// An empty database has neither the device's credential nor a record of its revocation.
	mustExec(t, e.pool, `DELETE FROM devices`)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	firstResponse := make(chan struct{})
	var responseOnce sync.Once
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotFirstResponseByte: func() { responseOnce.Do(func() { close(firstResponse) }) },
	})
	a := &edge.Agent{
		Server: e.srv.URL, Insecure: true, Credential: d.Credential, Version: "test",
		Log:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		HeartbeatInterval: 50 * time.Millisecond, FactsInterval: time.Hour,
		MinBackoff: 10 * time.Millisecond, MaxBackoff: 40 * time.Millisecond, StableAfter: time.Hour,
	}
	done := make(chan struct{})
	var runErr error
	go func() {
		runErr = a.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case <-firstResponse:
	case <-done:
		t.Fatalf("Run returned %v before getting a tunnel response", runErr)
	case <-ctx.Done():
		t.Fatal("Edge did not get a tunnel response while the database lacked the credential")
	}
	select {
	case <-done:
		t.Fatalf("Run returned %v while the database lacked the credential", runErr)
	case <-time.After(300 * time.Millisecond):
	}

	mustExec(t, e.pool, `INSERT INTO devices (id, name, facts) OVERRIDING SYSTEM VALUE VALUES ($1, $2, $3)`, d.ID, name, deviceFacts)
	mustExec(t, e.pool, `INSERT INTO edge_agents (id, device_id, hostname, facts) VALUES ($1, $2, $3, $4)`, agentID, d.ID, name, deviceFacts)
	mustExec(t, e.pool, `INSERT INTO edge_credentials (secret_hash, agent_id) VALUES ($1, $2)`, secretHash, agentID)
	eventually(t, "restored device online", func() bool {
		select {
		case <-done:
			t.Fatalf("Run returned %v before the restored device came online", runErr)
		default:
		}
		return e.getDevice(d.ID).Status == "online"
	})
	cancel()
	<-done
	if runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
}

func pct(v float64) *float64 { return &v }

// rawEnroll posts an arbitrary body to the enroll endpoint.
func (e *env) rawEnroll(contentType string, body []byte) (int, []byte) {
	e.t.Helper()
	req, err := http.NewRequest("POST", e.srv.URL+"/api/v1/devices/enroll", bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, data
}

func TestEnrollSanitizesHostname(t *testing.T) {
	e := setup(t, t.TempDir())
	enrollAs := func(hostname string) (int, enrolled) {
		status, body := e.do("POST", "/api/v1/devices/enroll", "", edgeproto.EnrollRequest{Token: e.newToken(), Facts: facts(hostname)})
		var out edgeproto.EnrollResponse
		_ = json.Unmarshal(body, &out)
		return status, enrolled{ID: out.DeviceID, Credential: out.Credential}
	}

	t.Run("a long name is cut to 253 bytes", func(t *testing.T) {
		status, d := enrollAs(strings.Repeat("h", 5000))
		if status != http.StatusCreated {
			t.Fatalf("status %d", status)
		}
		got := e.getDevice(d.ID)
		if len(got.Name) != 253 || len(got.Facts.Hostname) != 253 {
			t.Fatalf("stored name %d bytes, facts hostname %d bytes, want 253", len(got.Name), len(got.Facts.Hostname))
		}
		var inJSON string
		if err := e.pool.QueryRow(context.Background(), `SELECT facts->>'hostname' FROM devices WHERE id = $1`, d.ID).Scan(&inJSON); err != nil || len(inJSON) != 253 {
			t.Fatalf("hostname in the JSONB column: %d bytes, err %v", len(inJSON), err)
		}
	})

	t.Run("control characters are removed", func(t *testing.T) {
		status, d := enrollAs("  web\n01\x1b[2J\t ")
		if status != http.StatusCreated {
			t.Fatalf("status %d", status)
		}
		got := e.getDevice(d.ID)
		if got.Name != "web01[2J" || got.Facts.Hostname != "web01[2J" {
			t.Fatalf("name %q, facts hostname %q", got.Name, got.Facts.Hostname)
		}
		if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'device.enroll' AND actor = 'edge:web01[2J' AND target NOT LIKE '%' || chr(10) || '%'`); n != 1 {
			t.Errorf("audit rows with the cleaned actor = %d, want 1", n)
		}
	})

	t.Run("only control characters is a missing hostname", func(t *testing.T) {
		before := e.count(`SELECT count(*) FROM devices`)
		token := e.newToken()
		body := edgeproto.EnrollRequest{Token: token, Facts: facts("\n\t\x1b")}
		if status, _ := e.do("POST", "/api/v1/devices/enroll", "", body); status != http.StatusBadRequest {
			t.Errorf("status %d, want 400", status)
		}
		if e.count(`SELECT count(*) FROM devices`) != before {
			t.Error("a device was created")
		}
		// The token was not spent.
		if status, _ := e.do("POST", "/api/v1/devices/enroll", "", edgeproto.EnrollRequest{Token: token, Facts: facts("ok-host")}); status != http.StatusCreated {
			t.Errorf("token spent by a rejected request: %d", status)
		}
	})

	t.Run("a failed attempt is audited without anything the client sent", func(t *testing.T) {
		mustExec(t, e.pool, `DELETE FROM audit_log WHERE action LIKE 'device.%'`)
		status, _ := e.do("POST", "/api/v1/devices/enroll", "", edgeproto.EnrollRequest{Token: "made-up-token", Facts: facts("attacker-chosen-name")})
		if status != http.StatusUnauthorized {
			t.Fatalf("status %d, want 401", status)
		}
		var actor, target string
		if err := e.pool.QueryRow(context.Background(), `SELECT actor, target FROM audit_log WHERE action = 'device.enroll.failed'`).Scan(&actor, &target); err != nil {
			t.Fatalf("audit row: %v", err)
		}
		if actor != "edge" {
			t.Errorf("actor = %q, want edge", actor)
		}
		if strings.Contains(actor+target, "attacker-chosen-name") || strings.Contains(actor+target, "made-up-token") {
			t.Errorf("audit row repeats client input: %q %q", actor, target)
		}
		if target != "127.0.0.1" {
			t.Errorf("target = %q, want the source address 127.0.0.1", target)
		}
	})
}

func TestEnrollBodyDecoding(t *testing.T) {
	e := setup(t, t.TempDir())

	t.Run("unknown fields are accepted", func(t *testing.T) {
		body := fmt.Sprintf(`{"token": %q, "future_field": {"a": 1}, "facts": {"hostname": "new-edge", "gpu": "none", "cpu_cores": 2}}`, e.newToken())
		status, out := e.rawEnroll("application/json", []byte(body))
		if status != http.StatusCreated {
			t.Fatalf("status %d: %s", status, out)
		}
		if n := e.count(`SELECT count(*) FROM devices WHERE name = 'new-edge'`); n != 1 {
			t.Errorf("devices named new-edge = %d, want 1", n)
		}
	})
	t.Run("content type is still required", func(t *testing.T) {
		body := fmt.Sprintf(`{"token": %q, "facts": {"hostname": "x"}}`, e.newToken())
		if status, _ := e.rawEnroll("text/plain", []byte(body)); status != http.StatusUnsupportedMediaType {
			t.Errorf("text/plain: %d, want 415", status)
		}
		if status, _ := e.rawEnroll("", []byte(body)); status != http.StatusUnsupportedMediaType {
			t.Errorf("no content type: %d, want 415", status)
		}
		if status, _ := e.rawEnroll("application/json; charset=utf-8", []byte(body)); status != http.StatusCreated {
			t.Errorf("json with charset: %d, want 201", status)
		}
	})
	t.Run("garbage and oversized bodies are bad requests", func(t *testing.T) {
		if status, _ := e.rawEnroll("application/json", []byte("{not json")); status != http.StatusBadRequest {
			t.Errorf("garbage: %d, want 400", status)
		}
		huge := `{"token": "x", "facts": {"hostname": "` + strings.Repeat("a", 2<<20) + `"}}`
		if status, _ := e.rawEnroll("application/json", []byte(huge)); status != http.StatusBadRequest {
			t.Errorf("over 1 MiB: %d, want 400", status)
		}
	})
}

func TestTunnelFactsHostnameIsSanitized(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	conn := e.bringOnline(d, "0.1.0")

	send(t, conn, edgeproto.TypeFacts, "", facts("  db\n-02\x1b  "))
	eventually(t, "cleaned name stored", func() bool { return e.getDevice(d.ID).Name == "db-02" })
	if got := e.getDevice(d.ID); got.Facts.Hostname != "db-02" {
		t.Errorf("facts hostname = %q, want db-02", got.Facts.Hostname)
	}
	var inJSON string
	if err := e.pool.QueryRow(context.Background(), `SELECT facts->>'hostname' FROM devices WHERE id = $1`, d.ID).Scan(&inJSON); err != nil || inJSON != "db-02" {
		t.Errorf("hostname in the JSONB column = %q, err %v", inJSON, err)
	}

	// A hostname that is nothing but control characters is a protocol error.
	done := watchClose(conn)
	send(t, conn, edgeproto.TypeFacts, "", facts("\n\x1b"))
	waitClosed(t, done, "facts without a usable hostname")
}

func TestUnreadableMetricsStayMissing(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	conn := e.bringOnline(d, "0.1.0")

	// Memory could be read, CPU and disk could not.
	send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: time.Now(), MemoryPercent: pct(40)}})
	eventually(t, "heartbeat stored", func() bool { return e.getDevice(d.ID).Metrics != nil })

	got := e.getDevice(d.ID)
	if got.Status != "online" || got.MetricsStatus != "fresh" || got.Health != "unknown" || len(got.Warnings) != 0 {
		t.Errorf("status/health/warnings = %s/%s/%v", got.Status, got.Health, got.Warnings)
	}
	if got.Metrics.CPUPercent != nil || got.Metrics.DiskPercent != nil || got.Metrics.MemoryPercent == nil {
		t.Errorf("metrics = %+v", got.Metrics)
	}
	_, body := e.do("GET", "/api/v1/devices/"+itoa(d.ID), e.viewerCookie, nil)
	for _, want := range []string{`"cpu_percent":null`, `"disk_percent":null`, `"memory_percent":40`} {
		if !bytes.Contains(body, []byte(want)) {
			t.Errorf("response lacks %s: %s", want, body)
		}
	}
}

func TestHeartbeatLivenessDoesNotRefreshSamples(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	conn := e.bringOnline(d, "1.0")
	got := e.getDevice(d.ID)
	at := *got.LastSeenAt
	pulse := func(sample edgeproto.Metrics) {
		t.Helper()
		before := *got.LastSeenAt
		send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: sample})
		eventually(t, "connection advanced", func() bool {
			got = e.getDevice(d.ID)
			return got.LastSeenAt.After(before)
		})
	}
	for _, sample := range []edgeproto.Metrics{
		{}, {At: at}, {CPUPercent: pct(30)}, {At: at.Add(time.Hour), CPUPercent: pct(99)},
	} {
		pulse(sample)
		if got.Status != "online" || got.Health != "unknown" || got.MetricsStatus != "missing" || got.Metrics != nil {
			t.Fatalf("heartbeat without usable sample: %+v", got)
		}
	}
	// An older server could store a timestamp with three nulls. It cannot outrank a
	// real measurement or establish health while the new server waits for one.
	mustExec(t, e.pool, `WITH seeded AS (
		UPDATE edge_agents SET metrics = jsonb_build_object('at', now(), 'cpu_percent', null,
			'memory_percent', null, 'disk_percent', null) WHERE device_id = $1 RETURNING metrics)
		UPDATE devices SET metrics = seeded.metrics FROM seeded WHERE id = $1`, d.ID)
	if got = e.getDevice(d.ID); got.MetricsStatus != "missing" || got.Health != "unknown" || got.Metrics != nil {
		t.Fatalf("legacy empty sample: %+v", got)
	}
	old := at.Add(-edgeproto.OfflineAfter)
	pulse(edgeproto.Metrics{At: old, DiskPercent: pct(98)})
	pulse(edgeproto.Metrics{At: at})
	if got.MetricsStatus != "stale" || got.Metrics == nil || !got.Metrics.At.Equal(old) ||
		got.CurrentMetrics() != nil || got.Health != "unknown" || len(got.WarningCodes) != 0 {
		t.Fatalf("keepalive refreshed or lost old sample: %+v", got)
	}
	pulse(edgeproto.Metrics{At: at, MemoryPercent: pct(devices.WarnPercent)})
	pulse(edgeproto.Metrics{At: at.Add(-time.Second), CPUPercent: pct(1), MemoryPercent: pct(2), DiskPercent: pct(3)})
	pulse(edgeproto.Metrics{At: at, MemoryPercent: pct(0)})
	pulse(edgeproto.Metrics{})
	for _, item := range []devices.Device{got, e.listDevices()[0]} {
		m := item.CurrentMetrics()
		if m == nil || !m.At.Equal(at) || m.CPUPercent != nil || m.DiskPercent != nil ||
			m.MemoryPercent == nil || *m.MemoryPercent != devices.WarnPercent ||
			item.Health != "warn" || len(item.WarningCodes) != 1 || item.WarningCodes[0] != "memory" {
			t.Fatalf("late, duplicate or empty frame changed a warning: %+v", item)
		}
	}
}

func TestOnlineJudgedByDatabaseClock(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")

	setSeen := func(offset time.Duration) {
		mustExec(t, e.pool, `UPDATE devices SET last_seen_at = now() - make_interval(secs => $2) WHERE id = $1`, d.ID, offset.Seconds())
	}
	setSeen(edgeproto.OfflineAfter - 10*time.Second)
	if got := e.getDevice(d.ID); got.Status != "online" {
		t.Errorf("seen just inside the window: %s", got.Status)
	}
	setSeen(edgeproto.OfflineAfter + 10*time.Second)
	if got := e.getDevice(d.ID); got.Status != "offline" {
		t.Errorf("seen just outside the window: %s", got.Status)
	}

	// Both endpoints report the database's time as "now".
	var dbNow time.Time
	if err := e.pool.QueryRow(context.Background(), `SELECT now()`).Scan(&dbNow); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/devices", "/api/v1/devices/" + itoa(d.ID)} {
		_, body := e.do("GET", path, e.viewerCookie, nil)
		var out struct {
			Now time.Time `json:"now"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.Now.IsZero() {
			t.Fatalf("%s: now missing in %s (%v)", path, body, err)
		}
		if diff := out.Now.Sub(dbNow); diff < -time.Second || diff > 5*time.Second {
			t.Errorf("%s: now is %v away from the database clock", path, diff)
		}
	}
	// An empty list still carries the database time.
	mustExec(t, e.pool, `DELETE FROM devices`)
	_, body := e.do("GET", "/api/v1/devices", e.viewerCookie, nil)
	var empty struct {
		Now time.Time `json:"now"`
	}
	if err := json.Unmarshal(body, &empty); err != nil || empty.Now.IsZero() {
		t.Errorf("empty list lacks now: %s", body)
	}
}

func TestTunnelClosesWhenDeviceVanishes(t *testing.T) {
	// The device row disappears behind the server's back, as it does when a DELETE lands between
	// the credential check and the tunnel being registered.
	for name, frame := range map[string]func(*testing.T, *websocket.Conn){
		"heartbeat": func(t *testing.T, c *websocket.Conn) {
			send(t, c, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: time.Now(), CPUPercent: pct(1)}})
		},
		"facts": func(t *testing.T, c *websocket.Conn) { send(t, c, edgeproto.TypeFacts, "", facts("web-01")) },
		"unknown frame type": func(t *testing.T, c *websocket.Conn) {
			send(t, c, "from-the-future", "", struct{}{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, t.TempDir())
			d := e.enroll("web-01")
			conn := e.bringOnline(d, "0.1.0")
			done := watchClose(conn)

			mustExec(t, e.pool, `DELETE FROM devices WHERE id = $1`, d.ID)
			frame(t, conn)
			select {
			case err := <-done:
				if status := websocket.CloseStatus(err); status != websocket.StatusPolicyViolation {
					t.Errorf("close status = %v (%v), want policy violation", status, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the tunnel of a removed device stayed open")
			}
			eventually(t, "session removed", func() bool {
				_, err := e.mod.Call(context.Background(), d.ID, edgeproto.MethodPing, nil)
				return errors.Is(err, devices.ErrNotConnected)
			})
		})
	}
}

func TestTunnelReportsDeviceState(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("placeholder")

	// Before the first frame the device is offline and has never been seen.
	if got := e.getDevice(d.ID); got.Status != "offline" || got.Health != "offline" || got.LastSeenAt != nil || got.Metrics != nil {
		t.Fatalf("fresh device: %+v", got)
	}

	conn := e.connect(d.Credential)
	reported := facts("web-01")
	reported.CPUModel = "Test CPU"
	hello(t, conn, "0.1.0")
	send(t, conn, edgeproto.TypeFacts, "", reported)
	send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{
		At: time.Now(), CPUPercent: pct(12.5), MemoryPercent: pct(40), DiskPercent: pct(55), DiskMountpoint: "/",
	}})
	eventually(t, "heartbeat stored", func() bool { return e.getDevice(d.ID).Metrics != nil })

	got := e.getDevice(d.ID)
	if got.Status != "online" || got.Health != "ok" || len(got.Warnings) != 0 {
		t.Errorf("status/health/warnings = %s/%s/%v", got.Status, got.Health, got.Warnings)
	}
	if got.EdgeVersion != "0.1.0" || got.Name != "web-01" || got.Facts.CPUModel != "Test CPU" || got.PrimaryIP != "10.20.30.40" {
		t.Errorf("device = %+v", got)
	}
	if *got.Metrics.CPUPercent != 12.5 || *got.Metrics.MemoryPercent != 40 || *got.Metrics.DiskPercent != 55 || got.Metrics.DiskMountpoint != "/" {
		t.Errorf("metrics = %+v", got.Metrics)
	}
	if got.LastSeenAt == nil || time.Since(*got.LastSeenAt) > 10*time.Second {
		t.Errorf("last_seen_at = %v", got.LastSeenAt)
	}

	// It shows in the list too.
	items := e.listDevices()
	if len(items) != 1 || items[0].ID != d.ID || items[0].Status != "online" || items[0].EdgeVersion != "0.1.0" {
		t.Errorf("list = %+v", items)
	}

	// A heartbeat at or over the threshold marks the device as needing attention.
	send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: time.Now(), CPUPercent: pct(95), MemoryPercent: pct(10), DiskPercent: pct(90)}})
	eventually(t, "warn health", func() bool { return e.getDevice(d.ID).Health == "warn" })
	warned := e.getDevice(d.ID)
	if warned.Status != "online" || len(warned.Warnings) != 2 || warned.Warnings[0] != "CPU" || warned.Warnings[1] != "磁盘" {
		t.Errorf("warnings = %v (status %s)", warned.Warnings, warned.Status)
	}

	if status, _ := e.do("GET", "/api/v1/devices/999999999", e.viewerCookie, nil); status != http.StatusNotFound {
		t.Errorf("unknown id: %d, want 404", status)
	}
	if status, _ := e.do("GET", "/api/v1/devices/abc", e.viewerCookie, nil); status != http.StatusNotFound {
		t.Errorf("non-numeric id: %d, want 404", status)
	}
	if status, _ := e.do("GET", "/api/v1/devices", "", nil); status != http.StatusUnauthorized {
		t.Errorf("anonymous list: %d, want 401", status)
	}
}

func TestTunnelRejectsMalformedFrame(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	conn := e.connect(d.Credential)
	done := watchClose(conn)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, []byte("this is not json")); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, done, "malformed frame")
}

func TestOfflineDetection(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")

	conn := e.connect(d.Credential)
	hello(t, conn, "0.1.0")
	send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: time.Now(), CPUPercent: pct(33)}})
	eventually(t, "heartbeat stored", func() bool { return e.getDevice(d.ID).Metrics != nil })
	_ = conn.CloseNow()
	eventually(t, "tunnel gone", func() bool {
		_, err := e.mod.Call(context.Background(), d.ID, edgeproto.MethodPing, nil)
		return errors.Is(err, devices.ErrNotConnected)
	})

	stale := time.Now().Add(-edgeproto.OfflineAfter - time.Minute)
	mustExec(t, e.pool, `UPDATE devices SET last_seen_at = $2 WHERE id = $1`, d.ID, stale)

	for _, got := range []devices.Device{e.getDevice(d.ID), e.listDevices()[0]} {
		if got.Status != "offline" || got.Health != "offline" || len(got.Warnings) != 0 {
			t.Errorf("stale device: %s/%s/%v", got.Status, got.Health, got.Warnings)
		}
		if got.Metrics == nil || got.Metrics.CPUPercent == nil || *got.Metrics.CPUPercent != 33 {
			t.Errorf("last snapshot lost: %+v", got.Metrics)
		}
		if got.LastSeenAt == nil || got.LastSeenAt.Sub(stale).Abs() > time.Second {
			t.Errorf("last_seen_at = %v, want about %v", got.LastSeenAt, stale)
		}
	}

	// Never connected: no last seen at all.
	fresh := e.enroll("web-02")
	got := e.getDevice(fresh.ID)
	if got.Status != "offline" || got.Health != "offline" || got.LastSeenAt != nil {
		t.Errorf("never connected: %+v", got)
	}
	_, body := e.do("GET", "/api/v1/devices/"+itoa(fresh.ID), e.viewerCookie, nil)
	if !bytes.Contains(body, []byte(`"last_seen_at":null`)) {
		t.Errorf("last_seen_at is not null in %s", body)
	}
}

func TestActionOpWireFeaturesAndFacts(t *testing.T) {
	const opID = "op-00000000000000000000000000000001"
	for _, name := range []string{"legacy", "action.op"} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, t.TempDir())
			d := e.enroll("web-01")
			conn := e.connect(d.Credential)
			features := []string{edgeproto.FeatureAction}
			wantOp := ""
			if name == "action.op" {
				features = append(features, edgeproto.FeatureActionOp)
				wantOp = opID
			}
			helloWith(t, conn, edgeproto.Hello{Protocol: &edgeproto.ProtocolRange{Min: 1, Max: 1}, Features: features})
			report := facts("web-01")
			if wantOp != "" {
				report.Truncated = map[string]int{"interfaces": 1747, "disks": 1249}
			}
			send(t, conn, edgeproto.TypeFacts, "", report)
			eventually(t, "facts available in device detail", func() bool {
				got := e.getDevice(d.ID)
				return got.Status == "online" && got.Facts.Truncated["interfaces"] == report.Truncated["interfaces"] &&
					got.Facts.Truncated["disks"] == report.Truncated["disks"]
			})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if wantOp == "" {
				if _, err := e.mod.Call(ctx, d.ID, edgeproto.MethodActionOp, edgeproto.ActionOpParams{OpID: opID}); !errors.Is(err, devices.ErrEdgeOutdated) {
					t.Fatalf("legacy action.op call = %v", err)
				}
			} else {
				expectCall(t, e, d, conn, edgeproto.MethodActionOp, edgeproto.ActionOpParams{OpID: opID})
			}

			done := make(chan error, 1)
			go func() {
				_, err := e.mod.Call(ctx, d.ID, edgeproto.MethodActionRun, edgeproto.ActionRunParams{OpID: opID})
				done <- err
			}()
			frame := readEnvelope(t, conn)
			var r edgeproto.Request
			var p map[string]json.RawMessage
			if frame.Type != edgeproto.TypeRequest || json.Unmarshal(frame.Payload, &r) != nil ||
				r.Method != edgeproto.MethodActionRun || json.Unmarshal(r.Params, &p) != nil {
				t.Fatalf("expected action.run, got %s %s", frame.Type, frame.Payload)
			}
			if op, present := p["op_id"]; (wantOp == "" && present) || (wantOp != "" && string(op) != strconv.Quote(wantOp)) {
				t.Fatalf("wire op_id = %s, want %q", op, wantOp)
			}
			send(t, conn, edgeproto.TypeResponse, frame.ID, edgeproto.Response{Result: json.RawMessage(`{}`)})
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCall(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")

	if _, err := e.mod.Call(context.Background(), d.ID, edgeproto.MethodPing, nil); !errors.Is(err, devices.ErrNotConnected) {
		t.Fatalf("device never connected: %v, want ErrNotConnected", err)
	}

	conn := e.bringOnline(d, "0.1.0")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	t.Run("result", func(t *testing.T) {
		type outcome struct {
			result json.RawMessage
			err    error
		}
		out := make(chan outcome, 1)
		go func() {
			r, err := e.mod.Call(ctx, d.ID, edgeproto.MethodPing, nil)
			out <- outcome{r, err}
		}()
		request := readEnvelope(t, conn)
		if request.Type != edgeproto.TypeRequest || request.ID == "" {
			t.Fatalf("frame = %+v", request)
		}
		var body edgeproto.Request
		if err := json.Unmarshal(request.Payload, &body); err != nil || body.Method != edgeproto.MethodPing {
			t.Fatalf("request body %s: %v", request.Payload, err)
		}
		send(t, conn, edgeproto.TypeResponse, request.ID, edgeproto.Response{Result: json.RawMessage(`{"pong":true}`)})
		got := <-out
		if got.err != nil || string(got.result) != `{"pong":true}` {
			t.Fatalf("result = %s, err = %v", got.result, got.err)
		}
	})

	t.Run("error from the edge", func(t *testing.T) {
		out := make(chan error, 1)
		go func() {
			_, err := e.mod.Call(ctx, d.ID, edgeproto.MethodActionRun, map[string]int{"x": 1})
			out <- err
		}()
		request := readEnvelope(t, conn)
		send(t, conn, edgeproto.TypeResponse, request.ID, edgeproto.Response{Error: "unit_not_allowed"})
		var edgeErr *devices.EdgeError
		if err := <-out; !errors.As(err, &edgeErr) || edgeErr.Message != "unit_not_allowed" || errors.Is(err, devices.ErrEdgeOutdated) {
			t.Fatalf("err = %v", err)
		}
	})

	// An Edge that has no such method says so with a code, not with text the server must match.
	t.Run("unimplemented", func(t *testing.T) {
		out := make(chan error, 1)
		go func() {
			_, err := e.mod.Call(ctx, d.ID, edgeproto.MethodKubeGet, map[string]int{"x": 1})
			out <- err
		}()
		request := readEnvelope(t, conn)
		send(t, conn, edgeproto.TypeResponse, request.ID, edgeproto.Response{Error: "unsupported method: kube.get", Code: edgeproto.CodeUnimplemented})
		if err := <-out; !errors.Is(err, devices.ErrEdgeOutdated) {
			t.Fatalf("err = %v, want ErrEdgeOutdated", err)
		}
	})

	t.Run("concurrent calls are matched by id", func(t *testing.T) {
		const n = 8
		results := make([]string, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, err := e.mod.Call(ctx, d.ID, edgeproto.MethodPing, map[string]int{"i": i})
				if err != nil {
					t.Errorf("call %d: %v", i, err)
					return
				}
				results[i] = string(r)
			}()
		}
		for range n {
			request := readEnvelope(t, conn)
			var body edgeproto.Request
			_ = json.Unmarshal(request.Payload, &body)
			// Answer with the parameters, so each caller can check it got its own answer.
			send(t, conn, edgeproto.TypeResponse, request.ID, edgeproto.Response{Result: body.Params})
		}
		wg.Wait()
		for i, r := range results {
			if r != `{"i":`+itoa(int64(i))+`}` {
				t.Errorf("call %d got %q", i, r)
			}
		}
	})

	t.Run("context timeout", func(t *testing.T) {
		short, cancelShort := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancelShort()
		start := time.Now()
		_, err := e.mod.Call(short, d.ID, edgeproto.MethodPing, nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want deadline exceeded", err)
		}
		if time.Since(start) > 3*time.Second {
			t.Fatalf("returned after %v", time.Since(start))
		}
		readEnvelope(t, conn) // drain the unanswered request
	})

	t.Run("tunnel drops while waiting", func(t *testing.T) {
		out := make(chan error, 1)
		go func() {
			_, err := e.mod.Call(ctx, d.ID, edgeproto.MethodPing, nil)
			out <- err
		}()
		readEnvelope(t, conn)
		_ = conn.CloseNow()
		select {
		case err := <-out:
			if !errors.Is(err, devices.ErrDisconnected) {
				t.Fatalf("err = %v, want ErrDisconnected", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Call still waiting after the tunnel dropped")
		}
	})

	t.Run("not connected afterwards", func(t *testing.T) {
		eventually(t, "session removed", func() bool {
			_, err := e.mod.Call(ctx, d.ID, edgeproto.MethodPing, nil)
			return errors.Is(err, devices.ErrNotConnected)
		})
	})
}

func TestRemoveDevice(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	conn := e.bringOnline(d, "0.1.0")
	done := watchClose(conn)

	path := "/api/v1/devices/" + itoa(d.ID)
	if status, _ := e.do("DELETE", path, "", nil); status != http.StatusUnauthorized {
		t.Errorf("anonymous: %d, want 401", status)
	}
	if status, _ := e.do("DELETE", path, e.viewerCookie, nil); status != http.StatusForbidden {
		t.Errorf("viewer: %d, want 403", status)
	}
	if len(e.listDevices()) != 1 {
		t.Fatal("refused requests removed the device")
	}

	start := time.Now()
	if status, body := e.do("DELETE", path, e.adminCookie, nil); status != http.StatusNoContent {
		t.Fatalf("admin: %d %s", status, body)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("DELETE took %v; it must not wait for the tunnel to finish closing", time.Since(start))
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'device.remove' AND actor = $1`, adminName); n != 1 {
		t.Errorf("audit rows = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM devices`); n != 0 {
		t.Errorf("devices left: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM edge_credentials`); n != 0 {
		t.Errorf("credentials left: %d", n)
	}
	if got := e.listDevices(); len(got) != 0 {
		t.Errorf("list after remove = %+v", got)
	}
	if status, _ := e.do("GET", path, e.viewerCookie, nil); status != http.StatusNotFound {
		t.Errorf("get after remove: %d, want 404", status)
	}
	if status, _ := e.do("DELETE", path, e.adminCookie, nil); status != http.StatusNotFound {
		t.Errorf("second delete: %d, want 404", status)
	}

	waitClosed(t, done, "removed device")
	if _, res, err := e.dial(d.Credential); err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Errorf("old credential after removal: err %v, response %v, want 401", err, res)
	}
}

func TestSecondTunnelReplacesFirst(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")

	first := e.bringOnline(d, "0.1.0")
	firstDone := watchClose(first)

	second := e.connect(d.Credential)
	hello(t, second, "0.1.1")
	waitClosed(t, firstDone, "first tunnel")
	eventually(t, "second hello stored", func() bool { return e.getDevice(d.ID).EdgeVersion == "0.1.1" })

	// The first session's clean-up must not have dropped the second one.
	out := make(chan error, 1)
	go func() {
		_, err := e.mod.Call(context.Background(), d.ID, edgeproto.MethodPing, nil)
		out <- err
	}()
	request := readEnvelope(t, second)
	send(t, second, edgeproto.TypeResponse, request.ID, edgeproto.Response{})
	select {
	case err := <-out:
		if err != nil {
			t.Fatalf("call over the second tunnel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call over the second tunnel hung")
	}
}

func TestSecondHelloClosesTunnel(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	conn := e.bringOnline(d, "0.1.0")

	done := watchClose(conn)
	send(t, conn, edgeproto.TypeHello, "", edgeproto.Hello{
		EdgeVersion: "0.1.0",
		Protocol:    &edgeproto.ProtocolRange{Min: edgeproto.ProtocolMin, Max: edgeproto.ProtocolMax},
		Features:    edgeproto.Features,
	})
	waitClosed(t, done, "second hello")
}

func TestHelloWithoutProtocolIsOutdated(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	conn := e.connect(d.Credential)
	ack := helloWith(t, conn, edgeproto.Hello{EdgeVersion: "0.1.0", Features: edgeproto.Features})
	if ack.Protocol != 0 || ack.Status != edgeproto.LinkEdgeOutdated {
		t.Fatalf("ack = %+v", ack)
	}
	if got := e.getDevice(d.ID); got.Status != "online" || got.EdgeVersion != "0.1.0" {
		t.Fatalf("device status = %q, version = %q", got.Status, got.EdgeVersion)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, method := range []string{edgeproto.MethodTopologyObserve, edgeproto.MethodRestartsList} {
		if _, err := e.mod.Call(ctx, d.ID, method, nil); !errors.Is(err, devices.ErrEdgeOutdated) {
			t.Fatalf("%s: %v, want ErrEdgeOutdated", method, err)
		}
	}
	if link, ok := e.mod.Link(context.Background(), d.ID); !ok || link.Protocol != 0 || link.Status != edgeproto.LinkEdgeOutdated || len(link.Features) != 0 {
		t.Fatalf("link = %+v, %v", link, ok)
	}
	readCtx, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if _, data, err := conn.Read(readCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected no request frame, got %s, err = %v", data, err)
	}
}

// The server answers hello with the version both speak, and sends nothing an Edge cannot do: a
// feature it did not declare, or anything at all when the versions do not meet. Such a device
// stays online and only ping still goes through.
func TestNegotiation(t *testing.T) {
	e := setup(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	d := e.enroll("web-01")
	conn := e.connect(d.Credential)
	ack := helloWith(t, conn, edgeproto.Hello{EdgeVersion: "0.1.0", Protocol: &edgeproto.ProtocolRange{Min: 1, Max: 3}, Features: []string{edgeproto.FeatureTopology}})
	if ack.Protocol != edgeproto.ProtocolMax || ack.Status != edgeproto.LinkOK || ack.ServerVersion != "9.9.9" {
		t.Fatalf("ack = %+v", ack)
	}
	if _, err := e.mod.Call(ctx, d.ID, edgeproto.MethodKubeGet, nil); !errors.Is(err, devices.ErrEdgeOutdated) {
		t.Fatalf("undeclared feature: %v, want ErrEdgeOutdated", err)
	}
	if _, _, err := e.mod.OpenTerminal(ctx, d.ID, edgeproto.TermOpen{}); !errors.Is(err, devices.ErrEdgeOutdated) {
		t.Fatalf("terminal without the feature: %v, want ErrEdgeOutdated", err)
	}
	if link, ok := e.mod.Link(context.Background(), d.ID); !ok || link.Protocol != edgeproto.ProtocolMax || len(link.Features) != 1 {
		t.Fatalf("link = %+v, %v", link, ok)
	}

	newer := e.enroll("web-02")
	conn2 := e.connect(newer.Credential)
	if ack := helloWith(t, conn2, edgeproto.Hello{EdgeVersion: "9.0.0", Protocol: &edgeproto.ProtocolRange{Min: edgeproto.ProtocolMax + 1, Max: edgeproto.ProtocolMax + 2}}); ack.Status != edgeproto.LinkServerOutdated || ack.Protocol != 0 {
		t.Fatalf("ack = %+v", ack)
	}
	if _, err := e.mod.Call(ctx, newer.ID, edgeproto.MethodTopologyObserve, nil); !errors.Is(err, devices.ErrServerOutdated) {
		t.Fatalf("no common version: %v, want ErrServerOutdated", err)
	}
	eventually(t, "device online", func() bool { return e.getDevice(newer.ID).Status == "online" })
	out := make(chan error, 1)
	go func() {
		_, err := e.mod.Call(ctx, newer.ID, edgeproto.MethodPing, nil)
		out <- err
	}()
	request := readEnvelope(t, conn2)
	send(t, conn2, edgeproto.TypeResponse, request.ID, edgeproto.Response{})
	if err := <-out; err != nil {
		t.Fatalf("ping: %v", err)
	}
}

func TestInstallScriptAndDownload(t *testing.T) {
	dir := t.TempDir()
	content := []byte("\x7fELF fake edge binary")
	if err := os.WriteFile(filepath.Join(dir, "picus-edge-linux-amd64"), content, 0o755); err != nil {
		t.Fatal(err)
	}
	e := setup(t, dir)

	status, body := e.do("GET", "/api/v1/devices/edge/install.sh", "", nil)
	if status != http.StatusOK || !bytes.HasPrefix(body, []byte("#!/bin/sh")) {
		t.Errorf("install.sh: %d, starts %q", status, firstBytes(body))
	}
	// The installer looks for container sockets where the Edge does: the one list in edgeproto.
	if bytes.Contains(body, []byte("__SHA256_")) || bytes.Contains(body, []byte("__CONTAINER_SOCKETS__")) ||
		!bytes.Contains(body, []byte("for sock in "+strings.Join(edgeproto.ContainerSockets, " ")+"; do")) {
		t.Errorf("install.sh still has a placeholder")
	}

	status, body = e.do("GET", "/api/v1/devices/edge/download/amd64", "", nil)
	if status != http.StatusOK || !bytes.Equal(body, content) {
		t.Errorf("amd64 download: %d, %q", status, firstBytes(body))
	}
	if status, _ := e.do("GET", "/api/v1/devices/edge/download/arm64", "", nil); status != http.StatusNotFound {
		t.Errorf("arm64 not shipped: %d, want 404", status)
	}
	if status, _ := e.do("GET", "/api/v1/devices/edge/download/mips", "", nil); status != http.StatusNotFound {
		t.Errorf("mips: %d, want 404", status)
	}
	if status, _ := e.do("GET", "/api/v1/devices/edge/download/..%2F..%2Fetc%2Fpasswd", "", nil); status == http.StatusOK {
		t.Errorf("path traversal answered 200")
	}
}

func firstBytes(b []byte) []byte {
	if len(b) > 40 {
		return b[:40]
	}
	return b
}
