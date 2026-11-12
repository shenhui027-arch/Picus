// Package httpapi is the HTTP surface: the JSON API under /api/v1 and the embedded console.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"unicode"

	"picus/internal/auth"
	"picus/internal/config"
)

const sessionCookie = "picus_session"

const maxUsernameBytes = 64

type Server struct {
	auth    *auth.Service
	cfg     config.Config
	version string
	console fs.FS // built console files; index.html is served for any unknown path
	log     *slog.Logger

	pingDatabase func(context.Context) error
	probeClient  *http.Client
}

// New builds the handler. pingDatabase reports whether the database answers; it backs the component status list.
func New(authService *auth.Service, cfg config.Config, version string, console fs.FS, log *slog.Logger, pingDatabase func(context.Context) error, modules ...Module) http.Handler {
	s := &Server{auth: authService, cfg: cfg, version: version, console: console, log: log, pingDatabase: pingDatabase, probeClient: &http.Client{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
	mux.Handle("GET /api/v1/auth/me", s.requireUser(s.me))
	mux.Handle("GET /api/v1/system/info", s.requireUser(s.systemInfo))
	mux.Handle("GET /api/v1/system/components", s.requireUser(s.components))
	for _, module := range modules {
		module.Register(&Router{mux: mux, authenticate: s.requireUser, public: true})
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { WriteError(w, http.StatusNotFound, "接口不存在") })
	mux.HandleFunc("/", s.serveConsole)
	return mux
}

type userKey struct{}

// requireUser resolves the session cookie and passes the user to the handler, or answers 401.
func (s *Server) requireUser(next func(http.ResponseWriter, *http.Request, auth.User)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			WriteError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		user, err := s.auth.UserByToken(r.Context(), cookie.Value)
		if errors.Is(err, auth.ErrNoSession) {
			WriteError(w, http.StatusUnauthorized, "登录已过期，请重新登录")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey{}, user)), user)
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
		WriteError(w, http.StatusBadRequest, "请输入用户名和密码")
		return
	}
	// The username of a failed attempt goes into the audit log, and anyone can send one.
	if len(body.Username) > maxUsernameBytes || strings.ContainsFunc(body.Username, unicode.IsControl) {
		WriteError(w, http.StatusUnauthorized, "用户名或密码不正确")
		return
	}
	token, user, err := s.auth.Login(r.Context(), body.Username, body.Password)
	if errors.Is(err, auth.ErrInvalidCredentials) {
		s.audit(r, body.Username, "login.failed")
		WriteError(w, http.StatusUnauthorized, "用户名或密码不正确")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, user.Username, "login")
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, Secure: s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode, MaxAge: int(auth.SessionTTL().Seconds()),
	})
	WriteJSON(w, http.StatusOK, user)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		if user, err := s.auth.UserByToken(r.Context(), cookie.Value); err == nil {
			s.audit(r, user.Username, "logout")
		}
		if err := s.auth.Logout(r.Context(), cookie.Value); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, user auth.User) {
	WriteJSON(w, http.StatusOK, user)
}

func (s *Server) systemInfo(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	WriteJSON(w, http.StatusOK, map[string]any{
		"name":    "Picus",
		"version": s.version,
		"site":    map[string]string{"name": s.cfg.SiteName, "timezone": s.cfg.SiteTimezone},
	})
}

// serveConsole serves a built file when the path names one and index.html otherwise,
// so the console's own routes survive a page reload.
func (s *Server) serveConsole(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		WriteError(w, http.StatusMethodNotAllowed, "不支持的请求方法")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	if info, err := fs.Stat(s.console, name); err != nil || info.IsDir() {
		name = "index.html"
	}
	if _, err := fs.Stat(s.console, name); err != nil {
		http.Error(w, "控制台尚未构建：请先构建 web/ 再编译服务端。", http.StatusServiceUnavailable)
		return
	}
	if name == "index.html" {
		w.Header().Set("Cache-Control", "no-cache")
	} else if strings.HasPrefix(name, "assets/") {
		// Vite puts a content hash in every asset name, so they can be cached for good.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeFileFS(w, r, s.console, name)
}

func (s *Server) audit(r *http.Request, actor, action string) {
	if err := s.auth.Audit(r.Context(), actor, action, r.RemoteAddr); err != nil {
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
		WriteError(w, http.StatusUnsupportedMediaType, "请求体必须是 JSON")
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		WriteError(w, http.StatusBadRequest, "请求体不是合法的 JSON")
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
