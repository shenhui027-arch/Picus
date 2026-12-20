// Package accounts is the administrator's view of people: user management and the audit log.
// The rules live in the auth package; this one only exposes them over HTTP.
package accounts

import (
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	maxUsernameBytes    = 64
	maxDisplayNameChars = 64
	defaultAuditLimit   = 50
	maxAuditLimit       = 200
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// reservedNames are the actors the platform writes into records on its own (the audit log, action
// requests): an account with one of these names would be mistaken for the platform, or could pass
// as the requester of what the AI proposed.
var reservedNames = []string{"ai", "system", "picus-investigator", "picus-workflow"}

func reservedUsername(name string) bool {
	for _, reserved := range reservedNames {
		if strings.EqualFold(name, reserved) {
			return true
		}
	}
	return false
}

type Module struct {
	auth          *auth.Service
	log           *slog.Logger
	statsLocation *time.Location
}

// SetStatsLocation sets the calendar for dashboard queries before serving.
func (m *Module) SetStatsLocation(loc *time.Location) { m.statsLocation = loc }

func New(authService *auth.Service, log *slog.Logger) *Module {
	return &Module{auth: authService, log: log}
}

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/users", "admin", m.listUsers)
	r.Handle("POST /api/v1/users", "admin", m.createUser)
	r.Handle("PATCH /api/v1/users/{id}", "admin", m.updateUser)
	r.Handle("POST /api/v1/users/{id}/password", "admin", m.resetPassword)
	r.Handle("GET /api/v1/audit", "admin", m.listAudit)
	r.Handle("GET /api/v1/audit/summary", "admin", m.auditSummary)
	r.Handle("GET /api/v1/api-tokens", "admin", m.listAPITokens)
	r.Handle("POST /api/v1/api-tokens", "admin", m.createAPIToken)
	r.Handle("DELETE /api/v1/api-tokens/{id}", "admin", m.revokeAPIToken)
}

func (m *Module) listUsers(w http.ResponseWriter, r *http.Request, _ auth.User) {
	users, err := m.auth.Users(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": users, "total": len(users)})
}

func (m *Module) createUser(w http.ResponseWriter, r *http.Request, actor auth.User) {
	var body struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Password    string `json:"password"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if len(body.Username) > maxUsernameBytes || !usernamePattern.MatchString(body.Username) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "users.invalid_username", "用户名只能包含字母、数字、点、下划线和连字符，且以字母或数字开头，最长 64 个字符")
		return
	}
	if reservedUsername(body.Username) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "users.reserved_username", "这个用户名由系统保留，请换一个")
		return
	}
	if !validRole(w, body.Role) || !validDisplayName(w, body.DisplayName) || !validPassword(w, body.Password) {
		return
	}
	row, err := m.auth.CreateUser(r.Context(), actor, body.Username, body.DisplayName, body.Role, body.Password)
	if m.failed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, row)
}

func (m *Module) updateUser(w http.ResponseWriter, r *http.Request, actor auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		DisplayName *string `json:"display_name"`
		Role        *string `json:"role"`
		Disabled    *bool   `json:"disabled"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if body.Role != nil && !validRole(w, *body.Role) {
		return
	}
	if body.DisplayName != nil && !validDisplayName(w, *body.DisplayName) {
		return
	}
	row, err := m.auth.UpdateUser(r.Context(), actor, id, auth.UserChange{DisplayName: body.DisplayName, Role: body.Role, Disabled: body.Disabled})
	if m.failed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, row)
}

func (m *Module) resetPassword(w http.ResponseWriter, r *http.Request, actor auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !httpapi.ReadJSON(w, r, &body) || !validPassword(w, body.Password) {
		return
	}
	if m.failed(w, r, m.auth.ResetPassword(r.Context(), actor, id, body.Password)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) listAudit(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	filter := auth.AuditFilter{Actor: q.Get("actor"), Action: q.Get("action"), Limit: defaultAuditLimit}
	for key, into := range map[string]*time.Time{"from": &filter.From, "to": &filter.To} {
		if q.Get(key) == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, q.Get(key))
		if err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "audit.invalid_time", "时间需要是 RFC3339 格式，例如 2026-11-13T08:00:00Z")
			return
		}
		*into = t
	}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		filter.Limit = min(n, maxAuditLimit)
	}
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "audit.invalid_offset", "偏移量必须是非负整数")
			return
		}
		filter.Offset = n
	}
	items, total, err := m.auth.AuditLog(r.Context(), filter)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

// pathID reads {id}; an id that is not a number cannot name a user.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "users.not_found", "用户不存在")
		return 0, false
	}
	return id, true
}

func validRole(w http.ResponseWriter, role string) bool {
	if role == "viewer" || role == "operator" || role == "admin" {
		return true
	}
	httpapi.WriteErrorCode(w, http.StatusBadRequest, "users.invalid_role", "角色必须是 viewer、operator 或 admin")
	return false
}

func validDisplayName(w http.ResponseWriter, name string) bool {
	if utf8.RuneCountInString(name) > maxDisplayNameChars {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "users.display_name_too_long", "显示名不能超过 64 个字符")
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) || r == '\u061c' || r == '\u200e' || r == '\u200f' ||
			(r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "users.invalid_display_name", "显示名不能包含控制字符")
			return false
		}
	}
	return true
}

func validPassword(w http.ResponseWriter, password string) bool {
	code, message := auth.PasswordProblem(password)
	if code == "" {
		return true
	}
	httpapi.WriteErrorCode(w, http.StatusBadRequest, code, message)
	return false
}

// failed answers for a business-rule error from the auth service, or logs an unexpected one.
// It reports whether err was set.
func (m *Module) failed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, auth.ErrUserNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "users.not_found", "用户不存在")
	case errors.Is(err, auth.ErrUsernameTaken):
		httpapi.WriteErrorCode(w, http.StatusConflict, "users.username_taken", "用户名已被使用")
	case errors.Is(err, auth.ErrSelfForbidden):
		httpapi.WriteErrorCode(w, http.StatusConflict, "users.self_forbidden", "不能对自己的账号执行这个操作")
	case errors.Is(err, auth.ErrFactoryPassword):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "users.password_factory", "不能把口令重置为出厂口令")
	case errors.Is(err, auth.ErrLastAdmin):
		httpapi.WriteErrorCode(w, http.StatusConflict, "users.last_admin", "系统至少要保留一个可用的管理员")
	default:
		httpapi.Fail(m.log, w, r, err)
	}
	return true
}
