package httpapi

import (
	"log/slog"
	"net/http"

	"picus/internal/auth"
)

// Module is one feature area (devices, telemetry, knowledge, ...) that adds its own routes.
// Each module lives in its own package under internal/ and is listed once in cmd/picus/main.go.
type Module interface {
	Register(r *Router)
}

// Router is what a Module registers its routes on.
type Router struct {
	server *Server
	mux    *http.ServeMux
}

// Handle registers a route for signed-in users holding at least minRole ("viewer", "operator" or
// "admin"). The pattern is a net/http pattern such as "GET /api/v1/devices/{id}".
func (r *Router) Handle(pattern, minRole string, handler func(http.ResponseWriter, *http.Request, auth.User)) {
	r.mux.Handle(pattern, r.server.requireUser(func(w http.ResponseWriter, req *http.Request, user auth.User) {
		if !user.Can(minRole) {
			WriteError(w, http.StatusForbidden, "没有权限执行这个操作")
			return
		}
		handler(w, req, user)
	}))
}

// HandlePublic registers a route without a session check, for callers that are not browsers
// (webhooks, Edge enrollment). The module must authenticate the caller itself.
func (r *Router) HandlePublic(pattern string, handler http.HandlerFunc) {
	r.mux.HandleFunc(pattern, handler)
}

// Fail logs an unexpected error and answers 500 without leaking its text to the client.
func Fail(log *slog.Logger, w http.ResponseWriter, r *http.Request, err error) {
	log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	WriteError(w, http.StatusInternalServerError, "服务器内部错误")
}
