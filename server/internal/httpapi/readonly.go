package httpapi

import (
	"context"
	"net/http"

	"picus/internal/auth"
)

// ReadOnly serves the modules' own read routes to callers inside the server (the agent's tools),
// which have no browser session. The caller names the user with WithUser and each route's role
// check applies as usual. Only GET is answered and routes registered with HandlePublic (webhooks,
// Edge) are left out, so nothing reached through this handler can change data.
func ReadOnly(modules ...Module) http.Handler {
	mux := http.NewServeMux()
	router := &Router{mux: mux, authenticate: userFromContext}
	for _, module := range modules {
		module.Register(router)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			WriteErrorCode(w, http.StatusMethodNotAllowed, "request.method_not_allowed", "内部只读接口只接受 GET")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// WithUser names the user a ReadOnly call is made for.
func WithUser(ctx context.Context, user auth.User) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

// HasUser reports whether the request has a signed-in or internal user.
// A scoped API token alone does not grant access to session-only routes.
func HasUser(ctx context.Context) bool {
	_, ok := ctx.Value(userKey{}).(auth.User)
	return ok
}

func userFromContext(next func(http.ResponseWriter, *http.Request, auth.User)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := r.Context().Value(userKey{}).(auth.User)
		if !ok {
			WriteErrorCode(w, http.StatusUnauthorized, "auth.required", "内部调用没有指明用户")
			return
		}
		// The same refusal requireUser makes, in case a caller names such an account.
		if user.MustChangePassword {
			WriteErrorCode(w, http.StatusForbidden, "auth.password_change_required", "请先修改密码")
			return
		}
		next(w, r, user)
	})
}
