package imbot

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/imbot/platforms", "admin", m.listPlatforms)
	r.Handle("PUT /api/v1/imbot/platforms/{platform}", "admin", m.updatePlatform)
	r.Handle("POST /api/v1/imbot/platforms/{platform}/test", "admin", m.testPlatform)
	r.Handle("GET /api/v1/imbot/chats", "admin", m.listChats)
	r.Handle("GET /api/v1/imbot/bindings", "admin", m.listBindings)
	r.Handle("GET /api/v1/imbot/bindings/mine", "viewer", m.myBindings)
	r.Handle("POST /api/v1/imbot/bindings/lookup", "viewer", m.lookupBinding)
	r.Handle("POST /api/v1/imbot/bindings", "viewer", m.confirmBinding)
	r.Handle("DELETE /api/v1/imbot/bindings/{id}", "viewer", m.deleteBinding)
	r.HandlePublic("GET /api/v1/imbot/callback/{platform}", m.callback)
	r.HandlePublic("POST /api/v1/imbot/callback/{platform}", m.callback)
}

type platformView struct {
	Platform string `json:"platform"`
	Enabled  bool   `json:"enabled"`
	Mode     string `json:"mode"`
	AppID    string `json:"app_id"`
	settings
	HasAppSecret     bool   `json:"has_app_secret"`
	HasVerifyToken   bool   `json:"has_verify_token"`
	HasEncryptKey    bool   `json:"has_encrypt_key"`
	CredentialsOK    bool   `json:"credentials_ok"`
	CallbackURL      string `json:"callback_url"`
	SupportsStream   bool   `json:"supports_stream"`
	SupportsCallback bool   `json:"supports_callback"`
	Status           status `json:"status"`
}

func (m *Module) view(cfg config, credentialsOK bool) platformView {
	m.mu.Lock()
	s, ok := m.statuses[cfg.Platform]
	m.mu.Unlock()
	if !ok {
		s = status{State: "disabled"}
	}
	if !credentialsOK {
		s.State, s.Code, s.Detail = "error", reasonCredentials, ""
	}
	callbackURL := ""
	if m.deps.PublicURL != "" {
		callbackURL = m.deps.PublicURL + "/api/v1/imbot/callback/" + cfg.Platform
	}
	return platformView{
		Platform: cfg.Platform, Enabled: cfg.Enabled, Mode: cfg.Mode, AppID: cfg.AppID, settings: cfg.settings,
		HasAppSecret: cfg.AppSecret != "", HasVerifyToken: cfg.VerifyToken != "", HasEncryptKey: cfg.EncryptKey != "",
		CredentialsOK: credentialsOK, CallbackURL: callbackURL, SupportsStream: cfg.Platform != WeCom,
		SupportsCallback: cfg.Platform != DingTalk, Status: s,
	}
}

func (m *Module) listPlatforms(w http.ResponseWriter, r *http.Request, _ auth.User) {
	configs, credentialsOK, err := m.loadConfigs(r.Context())
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	items := make([]platformView, 0, len(platforms))
	for _, platform := range platforms {
		items = append(items, m.view(configs[platform], credentialsOK[platform]))
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

type platformRequest struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
	AppID   string `json:"app_id"`
	settings
	credentials
}

func platformPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	platform := r.PathValue("platform")
	for _, known := range platforms {
		if platform == known {
			return platform, true
		}
	}
	httpapi.WriteErrorCode(w, http.StatusNotFound, "imbot.platform_unknown", "未知的 IM 平台")
	return "", false
}

func (m *Module) updatePlatform(w http.ResponseWriter, r *http.Request, user auth.User) {
	platform, ok := platformPath(w, r)
	if !ok {
		return
	}
	var body platformRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	fields := []*string{&body.Mode, &body.AppID, &body.BaseURL, &body.AgentID, &body.RobotCode,
		&body.CardTemplateID, &body.Language, &body.AppSecret, &body.VerifyToken, &body.EncryptKey}
	for _, value := range fields {
		*value = strings.TrimSpace(*value)
	}
	if platform == WeCom && body.EncryptKey != "" {
		var key []byte
		var err error
		if len(body.EncryptKey) == 43 {
			key, err = base64.StdEncoding.DecodeString(body.EncryptKey + "=")
		}
		if err != nil || len(key) != 32 {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, "imbot.encrypt_key_invalid", "企微 EncodingAESKey 必须是有效的 43 字符密钥",
				map[string]any{"length": 43})
			return
		}
	}
	for _, value := range fields {
		if utf8.RuneCountInString(*value) > 512 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.field_too_long", "字段不能超过 512 个字符")
			return
		}
	}
	if body.Mode != modeStream && body.Mode != modeCallback || platform == WeCom && body.Mode == modeStream ||
		platform == DingTalk && body.Mode == modeCallback {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.mode_invalid", "该平台不支持所选连接模式")
		return
	}
	if body.Language == "" {
		body.Language = "zh-CN"
	}
	if body.Language != "zh-CN" && body.Language != "zh-TW" && body.Language != "en" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.language_invalid", "不支持的机器人语言")
		return
	}
	if body.BaseURL != "" {
		u, err := url.Parse(body.BaseURL)
		if err != nil || (u.Scheme != "https" && !(m.deps.AllowHTTP && u.Scheme == "http")) || u.Hostname() == "" || u.User != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.base_url_invalid", "接口地址必须是 https 的完整地址")
			return
		}
	}
	if !streamAllowed(config{Platform: platform, Mode: body.Mode, settings: body.settings}, m.deps.AllowHTTP) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.stream_official_only", "长连接只能连接飞书官方地址；自定义接口地址请改用 HTTP 回调")
		return
	}
	// Serialize read/merge/save/apply so an older request cannot replace a newer connector.
	m.configMu.Lock()
	defer m.configMu.Unlock()
	ctx := r.Context()
	configs, credentialsOK, err := m.loadConfigs(ctx)
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	previous := configs[platform]
	hadIdentity := previous.AppID != ""
	identityChanged := body.BaseURL != previous.BaseURL || body.AppID != previous.AppID
	hasNewCredentials := body.AppSecret != "" || body.VerifyToken != "" || body.EncryptKey != ""
	keepCredentials := !body.Enabled && !identityChanged && !hasNewCredentials
	if body.Enabled && hadIdentity && !identityChanged && !credentialsOK[platform] && !hasNewCredentials {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.credentials_lost", "原凭据无法解密，请重新填写凭据")
		return
	}
	cfg := config{Platform: platform, Enabled: body.Enabled, Mode: body.Mode, AppID: body.AppID,
		settings: body.settings, credentials: previous.credentials}
	if identityChanged {
		cfg.credentials = credentials{}
	}
	if body.AppSecret != "" {
		cfg.AppSecret = body.AppSecret
	}
	if body.VerifyToken != "" {
		cfg.VerifyToken = body.VerifyToken
	}
	if body.EncryptKey != "" {
		cfg.EncryptKey = body.EncryptKey
	}
	if cfg.Enabled && !completeConfig(cfg) {
		if hadIdentity && identityChanged && !completeCredentials(cfg) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.secret_required", "接口地址或应用 ID 改了，请重新填写密钥")
		} else {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "imbot.incomplete", "请填写启用该平台所需的完整配置")
		}
		return
	}
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	err = m.saveConfig(ctx, tx, cfg, keepCredentials)
	if err == nil && hadIdentity && cfg.AppID != previous.AppID {
		err = clearPlatformBindings(ctx, tx, platform, user.Username)
	}
	if err == nil {
		err = auth.AuditDetailIn(ctx, tx, user.Username, "imbot.platform.update", "imbot_platform:"+platform,
			map[string]any{"enabled": cfg.Enabled, "mode": cfg.Mode, "base_url": cfg.BaseURL, "app_id": cfg.AppID})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	m.apply(cfg)
	httpapi.WriteJSON(w, http.StatusOK, m.view(cfg, !keepCredentials || credentialsOK[platform]))
}

func (m *Module) testPlatform(w http.ResponseWriter, r *http.Request, user auth.User) {
	platform, ok := platformPath(w, r)
	if !ok {
		return
	}
	configs, credentialsOK, err := m.loadConfigs(r.Context())
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	if err := auth.AuditIn(r.Context(), m.pool, user.Username, "imbot.platform.test", "imbot_platform:"+platform); err != nil {
		m.failHTTP(w, r, err)
		return
	}
	cfg := configs[platform]
	switch {
	case !credentialsOK[platform]:
		err = failure(reasonCredentials, "")
	case cfg.AppID == "" || cfg.AppSecret == "":
		err = failure(reasonIncomplete, "")
	default:
		ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
		defer cancel()
		err = newConnector(cfg, m.client).check(ctx)
	}
	code, detail := "", ""
	if err != nil {
		code, detail = reasonOf(err)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"ok": err == nil, "code": code, "detail": detail})
}

func (m *Module) callback(w http.ResponseWriter, r *http.Request) {
	conn, cfg, ok := m.connectorOf(r.PathValue("platform"))
	if !ok || cfg.Mode != modeCallback {
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "imbot.callback_refused", "回调被拒绝")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	conn.callback(w, r, m)
}

func (m *Module) listChats(w http.ResponseWriter, r *http.Request, _ auth.User) {
	rows, err := m.pool.Query(r.Context(), `SELECT platform, chat_id, name, seen_at FROM imbot_chats ORDER BY platform, name, chat_id LIMIT 1000`)
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	defer rows.Close()
	type chatView struct {
		Platform string    `json:"platform"`
		ChatID   string    `json:"chat_id"`
		Name     string    `json:"name"`
		SeenAt   time.Time `json:"seen_at"`
	}
	items := []chatView{}
	for rows.Next() {
		var item chatView
		if err := rows.Scan(&item.Platform, &item.ChatID, &item.Name, &item.SeenAt); err != nil {
			m.failHTTP(w, r, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		m.failHTTP(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) failHTTP(w http.ResponseWriter, r *http.Request, err error) {
	m.logUnexpected("IM bot request failed", err)
	httpapi.WriteErrorCode(w, http.StatusInternalServerError, "imbot.failed", "IM 机器人操作失败，请稍后重试")
}

func (m *Module) logUnexpected(message string, err error) {
	// Errors from a provider or a database can echo a URL or input; log classification only.
	code := ""
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		code = pgErr.Code
	}
	m.log.Error(message, "error_type", fmt.Sprintf("%T", err), "sqlstate", code)
}

func (m *Module) logPlatform(message, platform string, err error) {
	code, detail := reasonOf(err)
	m.log.Warn(message, "platform", platform, "reason", code, "detail", detail)
}
