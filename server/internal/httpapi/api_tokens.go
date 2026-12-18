package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"picus/internal/auth"
)

type apiTokenUserKey struct{}

// apiTokenAccess checks the route on the real mux before dispatch. Using its matched pattern
// keeps public and session-only routes (including literals that overlap wildcards) out of reach.
func (s *Server) apiTokenAccess(router *Router) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers := r.Header.Values("Authorization")
		for _, header := range headers {
			fields := strings.Fields(header)
			if len(fields) < 2 || !strings.EqualFold(fields[0], "Bearer") || !strings.HasPrefix(fields[1], auth.APITokenPrefix) {
				continue
			}
			if len(headers) != 1 || len(fields) != 2 {
				invalidAPIToken(w)
				return
			}
			_, pattern := router.mux.Handler(r)
			scope := router.tokenScopes[pattern]
			if scope == "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
				WriteErrorCode(w, http.StatusForbidden, "auth.forbidden", "没有权限执行这个操作")
				return
			}
			user, err := s.auth.UseAPIToken(r.Context(), fields[1], scope)
			switch {
			case errors.Is(err, auth.ErrInvalidAPIToken):
				invalidAPIToken(w)
			case errors.Is(err, auth.ErrAPITokenScope):
				WriteErrorCode(w, http.StatusForbidden, "auth.forbidden", "没有权限执行这个操作")
			case err != nil:
				s.fail(w, r, err)
			default:
				ctx := context.WithValue(s.withSource(r), apiTokenUserKey{}, user)
				router.mux.ServeHTTP(w, r.WithContext(ctx))
			}
			return
		}
		router.mux.ServeHTTP(w, r)
	})
}

func invalidAPIToken(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	WriteErrorCode(w, http.StatusUnauthorized, "auth.invalid_api_token", "访问令牌无效或已失效")
}
