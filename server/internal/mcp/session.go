package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// credentials is what is sealed per server: request headers for http, environment for stdio.
type credentials struct {
	Headers map[string]string `json:"headers,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// values lists every secret string, so error text can be scrubbed of them.
func (c credentials) values() []string {
	var out []string
	for _, group := range []map[string]string{c.Headers, c.Env} {
		for _, v := range group {
			out = append(out, v)
			// "Bearer abc" may be echoed back as just "abc".
			if _, rest, ok := strings.Cut(v, " "); ok && rest != "" {
				out = append(out, rest)
			}
		}
	}
	return out
}

// authValues limits argument redaction to authentication values of at least six characters.
func (c credentials) authValues() []string {
	var out []string
	for _, group := range []map[string]string{c.Headers, c.Env} {
		for name, value := range group {
			name = strings.ToLower(name)
			isAuth := name == "authorization" || name == "proxy-authorization" || name == "cookie"
			for _, part := range []string{"token", "secret", "password", "passwd", "api-key", "api_key", "apikey", "auth", "credential", "session", "private-key", "private_key"} {
				if strings.Contains(name, part) {
					isAuth = true
					break
				}
			}
			if !isAuth || utf8.RuneCountInString(value) < 6 {
				continue
			}
			out = append(out, value)
			if _, rest, ok := strings.Cut(value, " "); ok && utf8.RuneCountInString(rest) >= 6 {
				out = append(out, rest)
			}
		}
	}
	return out
}

// scrub prioritizes removing actual secrets over preserving ordinary words.
func scrub(text string, secretValues []string) string {
	values := slices.Clone(secretValues)
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, v := range values {
		if v != "" {
			text = strings.ReplaceAll(text, v, "***")
		}
	}
	return text
}

// serverConfig is a server row with its credentials opened.
type serverConfig struct {
	ID        int64
	Name      string
	Transport string
	URL       string
	Command   string
	Args      []string
	Enabled   bool
	Creds     credentials
}

// fingerprint binds calls to connection settings. Rotating a token invalidates pending approvals,
// so those calls must be proposed again.
func (c serverConfig) fingerprint() string {
	headers := c.Creds.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	encodedHeaders, _ := json.Marshal(headers) // JSON sorts map keys.
	headerSum := sha256.Sum256(encodedHeaders)
	settings := map[string]any{
		"transport": c.Transport, "url": c.URL, "command": c.Command, "args": c.Args, "env": c.Creds.Env,
		"headers": hex.EncodeToString(headerSum[:]),
	}
	canonical, _ := json.Marshal(settings)
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

// connError is a failure to reach a server; the text is for people and holds no credential.
type connError struct{ msg string }

func (e *connError) Error() string { return e.msg }

var errServerGone = errors.New("mcp server not found")

// entry is the cached session of one server. Its lock also serializes connecting, so concurrent
// callers share one handshake.
type entry struct {
	mu          sync.Mutex
	cs          *sdk.ClientSession
	secrets     []string
	fingerprint string
}

func (m *Module) entryFor(id int64) (*entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, &connError{"平台正在停止"}
	}
	e := m.sessions[id]
	if e == nil {
		e = &entry{}
		m.sessions[id] = e
	}
	return e, nil
}

// session returns a session and its credential snapshot, connecting when there is none.
func (m *Module) session(ctx context.Context, id int64) (*sdk.ClientSession, []string, error) {
	cs, secrets, _, err := m.sessionFor(ctx, id)
	return cs, secrets, err
}

// sessionFor also returns the fingerprint of the configuration used to dial the session.
func (m *Module) sessionFor(ctx context.Context, id int64) (*sdk.ClientSession, []string, string, error) {
	e, err := m.entryFor(id)
	if err != nil {
		return nil, nil, "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cs != nil {
		return e.cs, e.secrets, e.fingerprint, nil
	}
	cfg, err := m.loadConfig(ctx, id)
	if err != nil {
		return nil, nil, "", err
	}
	secrets := cfg.Creds.values()
	if cfg.Transport == "stdio" && !m.opts.AllowStdio {
		return nil, secrets, "", &connError{stdioOffMessage}
	}
	fingerprint := cfg.fingerprint()
	cs, err := m.dial(ctx, cfg, secrets, fingerprint)
	if err != nil {
		return nil, secrets, "", err
	}
	if err := m.refreshTools(ctx, id, cs, secrets, fingerprint); err != nil {
		go cs.Close()
		return nil, secrets, "", err
	}
	e.cs, e.secrets, e.fingerprint = cs, secrets, fingerprint
	return cs, secrets, fingerprint, nil
}

// drop forgets cs after it failed, unless a newer session already replaced it.
func (m *Module) drop(id int64, cs *sdk.ClientSession) {
	m.mu.Lock()
	e := m.sessions[id]
	m.mu.Unlock()
	if e == nil {
		return
	}
	e.mu.Lock()
	if e.cs == cs {
		e.cs = nil
	}
	e.mu.Unlock()
	go cs.Close()
}

// closeServer detaches a session and returns a channel to wait for its close, if any.
func (m *Module) closeServer(id int64) <-chan struct{} {
	m.mu.Lock()
	e := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if e == nil {
		return nil
	}
	e.mu.Lock()
	cs := e.cs
	e.cs = nil
	e.mu.Unlock()
	if cs == nil {
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cs.Close()
	}()
	return done
}

// Stop closes every session and child process.
func (m *Module) Stop(ctx context.Context) {
	m.mu.Lock()
	m.stopped = true
	ids := make([]int64, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if closed := m.closeServer(id); closed != nil {
				<-closed
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

const configSelect = `SELECT id, name, transport, url, command, args, enabled, credentials FROM mcp_servers WHERE id = $1`

func (m *Module) loadConfig(ctx context.Context, id int64) (serverConfig, error) {
	return m.scanConfig(m.pool.QueryRow(ctx, configSelect, id))
}

func (m *Module) scanConfig(row pgx.Row) (serverConfig, error) {
	var cfg serverConfig
	var sealed []byte
	err := row.Scan(&cfg.ID, &cfg.Name, &cfg.Transport, &cfg.URL, &cfg.Command, &cfg.Args, &cfg.Enabled, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return cfg, errServerGone
	}
	if err != nil {
		return cfg, err
	}
	if sealed != nil {
		plain, err := m.box.Open(secretPurpose, sealed)
		if err != nil {
			return cfg, &connError{"保存的凭据用当前主密钥解不开，请重新填写"}
		}
		if err := json.Unmarshal(plain, &cfg.Creds); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// headerTransport adds the saved headers to every request and remembers the last error status, so
// a refusal can be explained without parsing the SDK's error text.
type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
	status  atomic.Int32
}

func (t *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	resp, err := t.base.RoundTrip(req)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, maxResponseBytes)
		if resp.StatusCode >= 300 {
			t.status.Store(int32(resp.StatusCode))
		}
	}
	return resp, err
}

// maxResponseBytes caps the body of one HTTP response or one stdio JSON-RPC message from an external server.
const (
	maxResponseBytes = 8 << 20
	httpCallTimeout  = 2 * time.Minute
)

// checkDialAddr is the Control of the dialer of external servers: it sees the IP actually dialed
// (after resolution) and refuses link-local/multicast/unspecified addresses and cloud metadata addresses.
func checkDialAddr(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := ap.Addr().Unmap(); ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || metadataAddrs[ip] {
		return fmt.Errorf("地址 %s 是链路本地、未指定或云元数据地址，平台不连接", ip)
	}
	return nil
}

var (
	metadataAddrs = map[netip.Addr]bool{netip.MustParseAddr("100.100.100.200"): true, netip.MustParseAddr("fd00:ec2::254"): true}
	urlPattern    = regexp.MustCompile(`https?://[^\s<>"']+`)
)

// redactURLs replaces every http(s) URL in text with its scheme://host, dropping path, query and fragment.
func redactURLs(text string) string {
	return urlPattern.ReplaceAllStringFunc(text, func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			return raw
		}
		return u.Scheme + "://" + u.Host
	})
}

// newHTTPClient never follows redirects: one would carry the headers (the credentials) to another host.
func newHTTPClient(headers map[string]string) (*http.Client, *headerTransport) {
	ht := &headerTransport{headers: headers, base: &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second, Control: checkDialAddr}).DialContext,
		TLSHandshakeTimeout: connectTimeout,
		MaxIdleConns:        4,
		IdleConnTimeout:     90 * time.Second,
	}}
	return &http.Client{
		Timeout:       httpCallTimeout,
		Transport:     ht,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, ht
}

// tail keeps the last bytes written to it: the start-up complaints of a child process.
type tail struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.buf.Len() < 4096 {
		t.buf.Write(p)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}

func (m *Module) dial(ctx context.Context, cfg serverConfig, secrets []string, fingerprint string) (*sdk.ClientSession, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	var transport sdk.Transport
	var ht *headerTransport
	var cmd *exec.Cmd
	stderr := &tail{}
	switch cfg.Transport {
	case "http":
		var client *http.Client
		client, ht = newHTTPClient(cfg.Creds.Headers)
		transport = &sdk.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: 2}
	default:
		cmd = exec.Command(cfg.Command, cfg.Args...)
		// The platform's own environment holds the database password and the master key, so the
		// child gets only a minimal base plus what the administrator configured.
		cmd.Env = []string{"PATH=" + envOr("PATH", "/usr/local/bin:/usr/bin:/bin"), "HOME=" + envOr("HOME", "/tmp")}
		for k, v := range cfg.Creds.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		cmd.Stderr = stderr
		transport = &cappedCommandTransport{cmd: cmd, terminateDuration: 3 * time.Second, maxLineBytes: maxResponseBytes}
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "picus", Version: m.opts.Version}, &sdk.ClientOptions{
		ToolListChangedHandler: func(_ context.Context, req *sdk.ToolListChangedRequest) {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*connectTimeout)
				defer cancel()
				if err := m.refreshTools(ctx, cfg.ID, req.Session, secrets, fingerprint); err != nil {
					m.log.Warn("refresh mcp tools after list change", "server_id", cfg.ID, "error", scrub(err.Error(), secrets))
				}
			}()
		},
	})
	var initializing *sdk.ClientSession
	if cmd != nil {
		// Keep the session available on handshake failure so the transport owns Wait.
		client.AddSendingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
			return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
				if init, ok := req.(*sdk.InitializeRequest); ok {
					initializing = init.Session
				}
				return next(ctx, method, req)
			}
		})
	}
	cs, err := client.Connect(ctx, transport, nil)
	if err != nil {
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
			if initializing != nil {
				go initializing.Close()
			} else {
				go cmd.Wait()
			}
		}
		status := 0
		if ht != nil {
			status = int(ht.status.Load())
		}
		return nil, &connError{describe(err, status, stderr.String(), secrets)}
	}
	return cs, nil
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

var errStdioResponseTooLarge = fmt.Errorf("MCP 进程单条响应超过 %d 字节", maxResponseBytes)

// lineLimitReader caps each newline-delimited JSON-RPC frame from a child process so an
// unbounded line cannot exhaust memory before decoding completes.
type lineLimitReader struct {
	r         io.Reader
	max       int64
	lineBytes int64
}

func (r *lineLimitReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	b := p[:n]
	for len(b) > 0 {
		if nl := bytes.IndexByte(b, '\n'); nl >= 0 {
			if r.lineBytes+int64(nl+1) > r.max {
				return 0, errStdioResponseTooLarge
			}
			r.lineBytes = 0
			b = b[nl+1:]
			continue
		}
		r.lineBytes += int64(len(b))
		if r.lineBytes > r.max {
			return 0, errStdioResponseTooLarge
		}
		break
	}
	return n, err
}

type cappedCommandTransport struct {
	cmd               *exec.Cmd
	terminateDuration time.Duration
	maxLineBytes      int64
}

func (t *cappedCommandTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	stdout, err := t.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stdin, err := t.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := t.cmd.Start(); err != nil {
		return nil, err
	}
	td := t.terminateDuration
	if td <= 0 {
		td = 5 * time.Second
	}
	return (&sdk.IOTransport{
		Reader: io.NopCloser(&lineLimitReader{r: stdout, max: t.maxLineBytes}),
		Writer: &cmdPipeCloser{cmd: t.cmd, stdin: stdin, terminateDuration: td},
	}).Connect(ctx)
}

type cmdPipeCloser struct {
	cmd               *exec.Cmd
	stdin             io.WriteCloser
	terminateDuration time.Duration
}

func (c *cmdPipeCloser) Write(p []byte) (int, error) { return c.stdin.Write(p) }

func (c *cmdPipeCloser) Close() error {
	if err := c.stdin.Close(); err != nil {
		return fmt.Errorf("closing stdin: %w", err)
	}
	resChan := make(chan error, 1)
	go func() {
		resChan <- c.cmd.Wait()
	}()
	wait := func() (error, bool) {
		select {
		case err := <-resChan:
			return err, true
		case <-time.After(c.terminateDuration):
			return nil, false
		}
	}
	if err, ok := wait(); ok {
		return err
	}
	if err := c.cmd.Process.Signal(syscall.SIGTERM); err == nil {
		if err, ok := wait(); ok {
			return err
		}
	}
	if err := c.cmd.Process.Kill(); err != nil {
		return err
	}
	if err, ok := wait(); ok {
		return err
	}
	return errors.New("unresponsive subprocess")
}

// describe gives the reason in plain words followed by the shortened raw text, with secrets removed.
func describe(err error, status int, stderr string, secretValues []string) string {
	raw := err.Error()
	if s := strings.TrimSpace(stderr); s != "" {
		raw += "；进程输出：" + s
	}
	raw = scrub(raw, secretValues)
	if r := []rune(raw); len(r) > 300 {
		raw = string(r[:300]) + "…"
	}
	var reason string
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		reason = fmt.Sprintf("服务拒绝了凭据（HTTP %d），请检查请求头里的令牌", status)
	case status >= 300 && status < 400:
		reason = fmt.Sprintf("服务返回了重定向（HTTP %d），平台不跟随重定向，请填写最终地址", status)
	case status != 0:
		reason = fmt.Sprintf("服务返回了 HTTP %d", status)
	case errors.Is(err, context.DeadlineExceeded):
		reason = fmt.Sprintf("连接超时（%d 秒内没有完成握手）", int(connectTimeout.Seconds()))
	case strings.Contains(raw, "connection refused"):
		reason = "连接被拒绝，这个地址上没有服务在监听"
	case strings.Contains(raw, "no such host"):
		reason = "域名无法解析"
	case strings.Contains(raw, "executable file not found") || strings.Contains(raw, "no such file"):
		reason = "找不到要启动的命令"
	default:
		reason = "无法完成与服务的握手"
	}
	return reason + "（" + raw + "）"
}
