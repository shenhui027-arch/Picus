// Package httpapi is the HTTP surface: the JSON API under /api/v1 and the embedded console.
package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/sync/singleflight"

	"picus/internal/auth"
	"picus/internal/config"
)

const sessionCookie = "picus_session"
const sessionGenerationHeader = "X-Picus-Session-Generation"

const maxUsernameBytes = 64

// The release build sets these via linker flags, even without .git in the build context.
var buildCommit, buildTime string

type Server struct {
	auth        *auth.Service
	cfg         config.Config
	version     string
	console     fs.FS // built console files
	consoleGzip consoleGzipCache
	log         *slog.Logger

	pingDatabase    func(context.Context) error
	probeClient     *http.Client
	componentSource ComponentSource
	trustedProxies  []netip.Prefix

	compMu     sync.Mutex
	compCached []ComponentStatus
	compAt     time.Time
	compFlight singleflight.Group

	// Only the "readyz" flight accesses this optional-source snapshot.
	degraded   bool
	degradedAt time.Time
}

func parseTrustedProxies(raw []string) []netip.Prefix {
	var prefixes []netip.Prefix
	for _, item := range raw {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if p, err := netip.ParsePrefix(item); err == nil {
			prefixes = append(prefixes, p)
		} else if a, err := netip.ParseAddr(item); err == nil {
			a = a.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	return prefixes
}

// New builds the handler. pingDatabase checks database readiness for /readyz and the component list.
func New(authService *auth.Service, cfg config.Config, version string, console fs.FS, log *slog.Logger, pingDatabase func(context.Context) error, modules ...Module) http.Handler {
	s := &Server{
		auth:           authService,
		cfg:            cfg,
		version:        version,
		console:        console,
		log:            log,
		pingDatabase:   pingDatabase,
		probeClient:    NewSafeClient(0),
		trustedProxies: parseTrustedProxies(cfg.Server.TrustedProxies),
	}
	s.consoleGzip.initIndex(s.console)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", s.readiness)
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
	// Logout, me and the password change stay open to an account that must change its password
	// first; every other route goes through requireUser, which refuses it.
	mux.Handle("GET /api/v1/auth/me", s.requireSession(s.me))
	mux.Handle("POST /api/v1/auth/password", s.requireSession(s.changePassword))
	mux.HandleFunc("GET /api/v1/system/public", s.systemPublic)
	mux.Handle("GET /api/v1/system/info", s.requireUser(s.systemInfo))
	mux.Handle("GET /api/v1/system/components", s.requireUser(s.components))
	router := &Router{mux: mux, authenticate: s.requireUser, public: true, clientIP: s.clientIP, tokenScopes: make(map[string]string)}
	for _, module := range modules {
		if source, ok := module.(ComponentSource); ok {
			s.componentSource = source
		}
		module.Register(router)
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		WriteErrorCode(w, http.StatusNotFound, "api.not_found", "接口不存在")
	})
	mux.HandleFunc("/", s.serveConsole)
	csp := buildConsoleCSP(s.console)
	return gzipMiddleware(securityHeadersWithCSP(csp, sameOriginFetchMiddleware(s.apiTokenAccess(router))))
}

// themeBootstrapScriptHash is the SHA-256 hash of the inline theme bootstrap script in web/index.html.
const themeBootstrapScriptHash = "'sha256-LZD+lqBqrxDeLKT8WXek/ei/IKIXWfIffdFwjXDymOQ='"

const consoleCSPPrefix = "default-src 'self'; script-src 'self' "
const consoleCSPSuffix = "; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' ws: wss:; worker-src 'self' blob:; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'"

const consoleCSP = consoleCSPPrefix + themeBootstrapScriptHash + consoleCSPSuffix

// canvasSandboxPath is the dedicated sandboxed VisualCanvas host document. Serving it with its
// own HTTP CSP prevents Chromium/Firefox from intersecting the console's strict SHA-256 script-src
// into srcdoc frames while keeping the console itself free of 'unsafe-inline' and isolating the
// canvas in an opaque origin via <iframe sandbox="allow-scripts"> (no allow-same-origin).
const canvasSandboxPath = "/canvas-sandbox.html"
const canvasSandboxCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

func buildConsoleCSP(console fs.FS) string {
	if console != nil {
		if raw, err := fs.ReadFile(console, "index.html"); err == nil {
			if hashes := extractInlineScriptHashes(raw); len(hashes) > 0 {
				return consoleCSPPrefix + strings.Join(hashes, " ") + consoleCSPSuffix
			}
		}
	}
	return consoleCSP
}

// extractInlineScriptHashes returns CSP 'sha256-...' tokens for every non-empty inline <script>
// block (without a src attribute) in html.
func extractInlineScriptHashes(html []byte) []string {
	lower := strings.ToLower(string(html))
	var hashes []string
	for pos := 0; pos < len(lower); {
		open := strings.Index(lower[pos:], "<script")
		if open < 0 {
			break
		}
		open += pos
		after := open + len("<script")
		if after >= len(lower) {
			break
		}
		c := lower[after]
		if c != '>' && c != ' ' && c != '\t' && c != '\r' && c != '\n' && c != '/' {
			pos = after
			continue
		}
		gt := strings.IndexByte(lower[after:], '>')
		if gt < 0 {
			break
		}
		tagEnd := after + gt
		attrs := lower[after:tagEnd]
		closeRel := strings.Index(lower[tagEnd+1:], "</script")
		if closeRel < 0 {
			break
		}
		bodyStart := tagEnd + 1
		bodyEnd := bodyStart + closeRel
		pos = bodyEnd + len("</script")
		if hasScriptSrcAttr(attrs) {
			continue
		}
		body := html[bodyStart:bodyEnd]
		if len(body) == 0 {
			continue
		}
		sum := sha256.Sum256(body)
		hashes = append(hashes, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return hashes
}

func hasScriptSrcAttr(attrs string) bool {
	for i := 0; i < len(attrs); i++ {
		if !strings.HasPrefix(attrs[i:], "src") {
			continue
		}
		if i > 0 {
			prev := attrs[i-1]
			if prev != ' ' && prev != '\t' && prev != '\r' && prev != '\n' {
				continue
			}
		}
		j := i + 3
		for j < len(attrs) && (attrs[j] == ' ' || attrs[j] == '\t' || attrs[j] == '\r' || attrs[j] == '\n') {
			j++
		}
		if j < len(attrs) && attrs[j] == '=' {
			return true
		}
	}
	return false
}

// securityHeaders sets the headers every response carries. Nothing embeds the console in a frame,
// so framing is refused. API answers are per user and live, so they are not stored unless a handler
// says otherwise; the console's files keep the caching serveConsole gives them.
func securityHeaders(next http.Handler) http.Handler {
	return securityHeadersWithCSP(consoleCSP, next)
}

func securityHeadersWithCSP(csp string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		if r.URL.Path == canvasSandboxPath {
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("X-Frame-Options", "SAMEORIGIN")
			h.Set("Content-Security-Policy", canvasSandboxCSP)
		} else {
			h.Set("Referrer-Policy", "same-origin")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Content-Security-Policy", csp)
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func sameOriginFetchMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			switch r.Method {
			case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
				if site := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); site != "" {
					if !strings.EqualFold(site, "same-origin") {
						WriteErrorCode(w, http.StatusForbidden, "request.cross_site", "禁止跨站发起变更请求")
						return
					}
				} else if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
					if !sameOriginHost(origin, r) {
						WriteErrorCode(w, http.StatusForbidden, "request.cross_site", "禁止跨站发起变更请求")
						return
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func sameOriginHost(origin string, r *http.Request) bool {
	if strings.EqualFold(origin, "null") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if r.TLS != nil && u.Scheme != "https" {
		return false
	}
	reqHost := strings.TrimSpace(r.Host)
	if reqHost == "" {
		return false
	}
	defaultPort := "80"
	if u.Scheme == "https" {
		defaultPort = "443"
	}
	originHost, ok1 := canonicalOriginHost(u.Host, defaultPort)
	targetHost, ok2 := canonicalOriginHost(reqHost, defaultPort)
	return ok1 && ok2 && originHost == targetHost
}

func canonicalOriginHost(hostPort, defaultPort string) (string, bool) {
	if hostPort == "" {
		return "", false
	}
	if h, p, err := net.SplitHostPort(hostPort); err == nil {
		if h == "" || p == "" {
			return "", false
		}
		return net.JoinHostPort(strings.ToLower(h), p), true
	}
	host := strings.TrimSuffix(strings.TrimPrefix(hostPort, "["), "]")
	if host == "" {
		return "", false
	}
	return net.JoinHostPort(strings.ToLower(host), defaultPort), true
}

type userKey struct{}

// A precondition for a console request, never an authentication credential. Separate the
// digest from the session lookup hash. A new login or a role change invalidates old drafts.
func sessionGeneration(token string, user auth.User) string {
	sum := sha256.Sum256([]byte("picus-console\x00" + token + "\x00" + strconv.FormatInt(user.ID, 10) + "\x00" + user.Role))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func writeSessionUser(w http.ResponseWriter, token string, user auth.User) {
	WriteJSON(w, http.StatusOK, struct {
		auth.User
		Generation string `json:"session_generation"`
	}{user, sessionGeneration(token, user)})
}

func matchesSession(w http.ResponseWriter, r *http.Request, token string, user auth.User) bool {
	expected := r.Header.Get(sessionGenerationHeader)
	// Browser WebSocket handshakes cannot set custom headers.
	if expected == "" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		expected = r.URL.Query().Get("session_generation")
	}
	// Older clients do not send a precondition. The cookie and all role checks still apply.
	if expected == "" || expected == sessionGeneration(token, user) {
		return true
	}
	WriteErrorCode(w, http.StatusConflict, "auth.session_changed", "登录账号或权限已变更，请刷新页面后重新操作。")
	return false
}

// requireUser resolves the session cookie and passes the user to the handler, or answers 401. An
// account whose password an administrator set gets 403 auth.password_change_required until the
// user changes it, before any role check, so the console can send them to the change.
func (s *Server) requireUser(next func(http.ResponseWriter, *http.Request, auth.User)) http.Handler {
	session := s.requireSession(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		if user.MustChangePassword {
			WriteErrorCode(w, http.StatusForbidden, "auth.password_change_required", "请先修改密码")
			return
		}
		next(w, r, user)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, ok := r.Context().Value(apiTokenUserKey{}).(auth.User); ok {
			next(w, r, user)
			return
		}
		session.ServeHTTP(w, r)
	})
}

// requireSession is requireUser without the password change check, for the few routes an account
// that must change its password still needs.
func (s *Server) requireSession(next func(http.ResponseWriter, *http.Request, auth.User)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			WriteErrorCode(w, http.StatusUnauthorized, "auth.required", "请先登录")
			return
		}
		user, err := s.auth.UserByToken(r.Context(), cookie.Value)
		if errors.Is(err, auth.ErrNoSession) {
			WriteErrorCode(w, http.StatusUnauthorized, "auth.session_expired", "登录已过期，请重新登录")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !matchesSession(w, r, cookie.Value, user) {
			return
		}
		ctx := context.WithValue(s.withSource(r), userKey{}, user)
		next(w, r.WithContext(ctx), user)
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !ReadJSON(w, r, &body) {
		return
	}
	if body.Username == "" || body.Password == "" {
		WriteErrorCode(w, http.StatusBadRequest, "auth.missing_credentials", "请输入用户名和密码")
		return
	}
	// The username of a failed attempt goes into the audit log, and anyone can send one.
	if len(body.Username) > maxUsernameBytes || strings.ContainsFunc(body.Username, unicode.IsControl) {
		WriteErrorCode(w, http.StatusUnauthorized, "auth.invalid_credentials", "用户名或密码不正确")
		return
	}
	source := s.clientIP(r)
	token, user, err := s.auth.Login(r.Context(), body.Username, body.Password, source)
	if errors.Is(err, auth.ErrTooManyAttempts) {
		s.audit(r, body.Username, "login.failed")
		WriteErrorCode(w, http.StatusTooManyRequests, "auth.too_many_attempts", "尝试次数过多，请 5 分钟后再试")
		return
	}
	if errors.Is(err, auth.ErrInvalidCredentials) {
		s.audit(r, body.Username, "login.failed")
		WriteErrorCode(w, http.StatusUnauthorized, "auth.invalid_credentials", "用户名或密码不正确")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, user.Username, "login")
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, Secure: s.cfg.Server.CookieSecure,
		SameSite: http.SameSiteLaxMode, MaxAge: int(auth.SessionTTL().Seconds()),
	})
	writeSessionUser(w, token, user)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	// A form any site can post does not get here: the console sends JSON.
	var body struct{}
	if !ReadJSON(w, r, &body) {
		return
	}
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		if user, err := s.auth.UserByToken(r.Context(), cookie.Value); err == nil {
			if !matchesSession(w, r, cookie.Value, user) {
				return
			}
			s.audit(r, user.Username, "logout")
		} else if !errors.Is(err, auth.ErrNoSession) {
			s.fail(w, r, err)
			return
		}
		if err := s.auth.Logout(r.Context(), cookie.Value); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: s.cfg.Server.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, user auth.User) {
	cookie, _ := r.Cookie(sessionCookie) // requireSession already authenticated it.
	writeSessionUser(w, cookie.Value, user)
}

// changePassword checks the rules for the new password here, once; ChangePassword verifies the
// current password itself.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !ReadJSON(w, r, &body) {
		return
	}
	code, message := auth.PasswordProblem(body.NewPassword)
	if code == "" && body.NewPassword == body.CurrentPassword {
		code, message = "auth.password_unchanged", "新密码不能与当前密码相同"
	}
	if code != "" {
		WriteErrorCode(w, http.StatusBadRequest, code, message)
		return
	}
	cookie, _ := r.Cookie(sessionCookie) // requireSession has just read it
	err := s.auth.ChangePassword(r.Context(), user, cookie.Value, body.CurrentPassword, body.NewPassword)
	if errors.Is(err, auth.ErrWrongPassword) {
		s.audit(r, user.Username, "password.change.failed")
		WriteErrorCode(w, http.StatusBadRequest, "auth.wrong_current_password", "当前密码不正确")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// systemPublic is what the login page shows before anyone is signed in: which site this is, and
// nothing that helps someone who has no account (the version stays behind the login).
func (s *Server) systemPublic(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]any{"site": map[string]string{"name": s.cfg.Server.SiteName}})
}

func (s *Server) systemInfo(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	info := map[string]any{
		"name":       "Picus",
		"version":    s.version,
		"site":       map[string]string{"name": s.cfg.Server.SiteName, "timezone": s.cfg.Server.Timezone},
		"public_url": s.cfg.Server.PublicURL,
	}
	if buildCommit != "" && buildTime != "" {
		info["build"] = map[string]string{"commit": buildCommit, "time": buildTime}
	}
	WriteJSON(w, http.StatusOK, info)
}

// serveConsole serves built files and falls back to index.html for console routes.
func (s *Server) serveConsole(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		WriteErrorCode(w, http.StatusMethodNotAllowed, "request.method_not_allowed", "不支持的请求方法")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	info, err := fs.Stat(s.console, name)
	if err != nil || info.IsDir() {
		if strings.HasPrefix(name, "assets/") && name != "assets/" {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		if name != "index.html" {
			name = "index.html"
			info, err = fs.Stat(s.console, name)
		}
	}
	if err != nil {
		http.Error(w, "控制台尚未构建：请先构建 web/ 再编译服务端。", http.StatusServiceUnavailable)
		return
	}
	if name == "index.html" {
		w.Header().Set("Cache-Control", "no-cache")
		lang := ""
		if cfgLang := s.cfg.Server.DefaultLanguage; (cfgLang == "en" || cfgLang == "zh-TW") && !strings.HasSuffix(r.URL.Path, "/index.html") {
			lang = cfgLang
		}
		entry, err := s.consoleGzip.getIndex(s.console, lang)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("ETag", entry.etag)
		addVaryAcceptEncoding(h)
		if etagMatches(r.Header.Get("If-None-Match"), entry.etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if len(entry.gz) > 0 &&
			r.Header.Get("Range") == "" &&
			r.Header.Get("If-Match") == "" &&
			r.Header.Get("If-Unmodified-Since") == "" &&
			acceptsGzip(r.Header.Values("Accept-Encoding")) {
			h.Set("Content-Encoding", "gzip")
			h.Set("Content-Length", strconv.Itoa(len(entry.gz)))
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(entry.gz))
			return
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(entry.raw))
		return
	} else if strings.HasPrefix(name, "assets/") {
		// Vite puts a content hash in every asset name, so they can be cached for good.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		if s.serveGzipAsset(w, r, name, info) {
			return
		}
	}
	http.ServeFileFS(w, r, s.console, name)
}

func (s *Server) isTrustedProxy(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	for _, p := range s.trustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	peerAddr, addrErr := netip.ParseAddr(host)
	if addrErr == nil {
		peerAddr = peerAddr.Unmap()
		host = peerAddr.String()
	}
	if addrErr != nil || !s.isTrustedProxy(peerAddr) {
		return host
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			candidate, parseErr := netip.ParseAddr(strings.TrimSpace(parts[i]))
			if parseErr != nil {
				break
			}
			candidate = candidate.Unmap()
			if !s.isTrustedProxy(candidate) {
				return candidate.String()
			}
		}
	}
	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		if addr, parseErr := netip.ParseAddr(realIP); parseErr == nil {
			addr = addr.Unmap()
			if !s.isTrustedProxy(addr) {
				return addr.String()
			}
		}
	}
	return host
}

// withSource returns the request context carrying the caller's host, which audit rows record.
func (s *Server) withSource(r *http.Request) context.Context {
	if host := s.clientIP(r); host != "" {
		return auth.WithSource(r.Context(), host)
	}
	return r.Context()
}

// audit records an event of a caller who may not be signed in; the address goes in as the source, not the target.
func (s *Server) audit(r *http.Request, actor, action string) {
	if err := s.auth.Audit(s.withSource(r), actor, action, ""); err != nil {
		s.log.Error("write audit log", "action", action, "error", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	Fail(s.log, w, r, err)
}

// ReadJSON decodes a JSON body of at most 1 MiB. Requiring the JSON content type also keeps
// plain HTML forms on other sites from posting to the API with the user's cookie.
func ReadJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		WriteErrorCode(w, http.StatusUnsupportedMediaType, "request.unsupported_media_type", "请求体必须是 JSON")
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		WriteErrorCode(w, http.StatusBadRequest, "request.invalid_json", "请求体不是合法的 JSON")
		return false
	}
	return true
}

// WriteJSON answers with a JSON body.
func WriteJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// WriteError answers with {"error": message}; the message is shown to the user as is.
func WriteError(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, map[string]string{"error": message})
}

// WriteErrorParams is WriteErrorCode for a message built from values: params carries those values, so
// the console can build the same sentence in the user's language.
func WriteErrorParams(w http.ResponseWriter, status int, code, message string, params map[string]any) {
	WriteJSON(w, status, map[string]any{"error": message, "code": code, "params": params})
}

// WriteErrorCode answers with {"error": message, "code": code}. The code is stable and the console
// translates it; the message is the fallback shown as is.
func WriteErrorCode(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, map[string]string{"error": message, "code": code})
}

// PathID reads the path value name as a positive id; anything else names nothing and answers 404 with code and message.
func PathID(w http.ResponseWriter, r *http.Request, name, code, message string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		WriteErrorCode(w, http.StatusNotFound, code, message)
		return 0, false
	}
	return id, true
}

// PositiveInt parses a query value that must be a positive integer; empty means fallback.
func PositiveInt(raw string, fallback int) (int, bool) {
	if raw == "" {
		return fallback, true
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n > 0
}
