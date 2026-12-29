package accounts

import (
	"errors"
	"net/http"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

func (m *Module) listAPITokens(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := m.auth.APITokens(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) createAPIToken(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var body struct {
		Name      string    `json:"name"`
		Scopes    []string  `json:"scopes"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	row, token, err := m.auth.CreateAPIToken(r.Context(), actor, body.Name, body.Scopes, body.ExpiresAt)
	switch {
	case errors.Is(err, auth.ErrInvalidAPITokenName):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "settings.api_token_name", "名称须为 1 到 60 个字符，且不能包含控制字符")
	case errors.Is(err, auth.ErrInvalidAPITokenScope):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "settings.api_token_scope", "请至少选择一个有效的资源范围，且不能重复")
	case errors.Is(err, auth.ErrInvalidAPITokenExpiry):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "settings.api_token_expiry", "过期时间须在未来 365 天内")
	case errors.Is(err, auth.ErrAPITokenIssuer):
		httpapi.WriteErrorCode(w, http.StatusForbidden, "auth.forbidden", "没有权限执行这个操作")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusCreated, struct {
			auth.APIToken
			Token string `json:"token"`
		}{row, token})
	}
}

func (m *Module) revokeAPIToken(w http.ResponseWriter, r *http.Request, actor auth.User) {
	const code, message = "settings.api_token_not_found", "令牌不存在或已吊销"
	id, ok := httpapi.PathID(w, r, "id", code, message)
	if !ok {
		return
	}
	err := m.auth.RevokeAPIToken(r.Context(), actor, id)
	switch {
	case errors.Is(err, auth.ErrAPITokenNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, code, message)
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
