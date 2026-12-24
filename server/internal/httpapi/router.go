package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"picus/internal/auth"
)

// Module is one feature area (devices, telemetry, knowledge, ...) that adds its own routes.
// Each module lives in its own package under internal/ and is listed once in cmd/picus/main.go.
type Module interface {
	Register(r *Router)
}

// Stopper is implemented by modules that hold work outside ordinary requests (long-lived
// connections, background loops). Stop is called once at shutdown, after the grace period for
// requests has passed; it must end that work and return before ctx expires.
type Stopper interface {
	Stop(ctx context.Context)
}

// Router is what a Module registers its routes on.
type Router struct {
	mux *http.ServeMux
	// authenticate finds out who is calling and passes that user on, or answers 401.
	authenticate func(next func(http.ResponseWriter, *http.Request, auth.User)) http.Handler
	// public says whether HandlePublic routes are served; the in-process read-only API leaves them out.
	public   bool
	clientIP func(*http.Request) string
	// tokenScopes names the exact registered patterns that admit a read-only API token.
	tokenScopes map[string]string
}

// HandleAPIRead exposes a GET pattern to viewers and API tokens of the named scope.
func (r *Router) HandleAPIRead(path, scope string, handler func(http.ResponseWriter, *http.Request, auth.User)) {
	pattern := "GET " + path
	r.Handle(pattern, "viewer", handler)
	if r.tokenScopes != nil {
		r.tokenScopes[pattern] = scope
	}
}

// Handle registers a route for signed-in users holding at least minRole ("viewer", "operator" or
// "admin"). The pattern is a net/http pattern such as "GET /api/v1/devices/{id}".
func (r *Router) Handle(pattern, minRole string, handler func(http.ResponseWriter, *http.Request, auth.User)) {
	r.mux.Handle(pattern, r.authenticate(func(w http.ResponseWriter, req *http.Request, user auth.User) {
		if !user.Can(minRole) {
			WriteErrorCode(w, http.StatusForbidden, "auth.forbidden", "没有权限执行这个操作")
			return
		}
		handler(w, req, user)
	}))
}

// HandleInternal registers a route only for the in-process read-only API.
func (r *Router) HandleInternal(pattern, minRole string, handler func(http.ResponseWriter, *http.Request, auth.User)) {
	if !r.public {
		r.Handle(pattern, minRole, handler)
	}
}

// HandlePublic registers a route without a session check, for callers that are not browsers
// (webhooks, Edge enrollment). The module must authenticate the caller itself.
func (r *Router) HandlePublic(pattern string, handler http.HandlerFunc) {
	if r.public {
		r.mux.HandleFunc(pattern, handler)
	}
}

// HandlePublicFrom shares the login source resolution with public routes
// that rate-limit or audit individual clients behind trusted proxies.
func (r *Router) HandlePublicFrom(pattern string, handler func(http.ResponseWriter, *http.Request, string)) {
	r.HandlePublic(pattern, func(w http.ResponseWriter, req *http.Request) {
		host := r.clientIP(req)
		handler(w, req.WithContext(auth.WithSource(req.Context(), host)), host)
	})
}

// Fail logs an unexpected error and answers 500 without leaking its text to the client.
// Normal client disconnects (context.Canceled) are ignored without logging or writing a 500.
func Fail(log *slog.Logger, w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	WriteErrorCode(w, http.StatusInternalServerError, "server.internal", "服务器内部错误")
}
