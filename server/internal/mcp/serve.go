package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/redact"
	"picus/internal/store"
)

const (
	endpointPath   = "/api/v1/mcp/server"
	tokenPrefix    = "picus_mcp_"
	tokenLength    = len(tokenPrefix) + 40
	maxResultBytes = 256 * 1024
	serveCallLimit = 2 * time.Minute

	// ScopeReadOnly allows calling Picus's read-only observability and diagnostic MCP tools.
	ScopeReadOnly = "read_only"
	// ScopeProposeRules additionally allows calling proposal tools that file pending config_proposals
	// requiring human approval; production config is never mutated directly.
	ScopeProposeRules = "propose_rules"
)

type tokenKey struct{}

type tokenIdentity struct {
	user   auth.User
	scopes []string
}

func (id tokenIdentity) hasScope(scope string) bool {
	return slices.Contains(id.scopes, scope)
}

func normalizeScopes(raw []string) ([]string, error) {
	hasPropose := false
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		switch s {
		case ScopeReadOnly:
		case ScopeProposeRules:
			hasPropose = true
		default:
			return nil, fmt.Errorf("invalid scope %q", s)
		}
	}
	if hasPropose {
		return []string{ScopeReadOnly, ScopeProposeRules}, nil
	}
	return []string{ScopeReadOnly}, nil
}

// registerEndpoint serves Picus's own tools over MCP. The route is public for the console's
// session check because callers are programs: authenticate does the checking with access tokens.
func (m *Module) registerEndpoint(r *httpapi.Router) {
	// Stateless: every request stands alone, so there are no sessions to keep or expire. The
	// localhost protection is off because Picus usually sits behind a reverse proxy on the same
	// machine (a localhost peer with a public Host header); callers here use bearer tokens, which a
	// browser holds no ambient copy of, so DNS rebinding gets an attacker nothing.
	handler := sdk.NewStreamableHTTPHandler(func(req *http.Request) *sdk.Server {
		ident, _ := req.Context().Value(tokenKey{}).(tokenIdentity)
		return m.mcpServerFor(ident)
	}, &sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	serve := func(w http.ResponseWriter, req *http.Request) {
		ident, ok := m.authenticate(w, req)
		if !ok {
			return
		}
		req.Body = http.MaxBytesReader(w, req.Body, 1<<20)
		handler.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), tokenKey{}, ident)))
	}
	for _, method := range []string{"POST", "GET", "DELETE"} {
		r.HandlePublic(method+" "+endpointPath, serve)
	}
}

// authenticate checks the bearer token and answers 401 itself when it is not valid.
func (m *Module) authenticate(w http.ResponseWriter, r *http.Request) (tokenIdentity, bool) {
	deny := func() (tokenIdentity, bool) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "mcp.unauthorized", "缺少或不正确的访问令牌")
		return tokenIdentity{}, false
	}
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	if !found || !strings.EqualFold(scheme, "Bearer") || len(token) != tokenLength || !strings.HasPrefix(token, tokenPrefix) {
		return deny()
	}
	hash := sha256.Sum256([]byte(token))
	var id int64
	var name string
	var scopes []string
	var needsTouch bool
	err := m.pool.QueryRow(r.Context(), `SELECT id, name, scopes,
		(last_used_at IS NULL OR last_used_at < now() - interval '60 seconds')
		FROM mcp_tokens WHERE token_hash = $1`, hash[:]).Scan(&id, &name, &scopes, &needsTouch)
	if errors.Is(err, pgx.ErrNoRows) {
		return deny()
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return tokenIdentity{}, false
	}
	if needsTouch {
		m.touch(r.Context(), id)
	}
	if len(scopes) == 0 {
		scopes = []string{ScopeReadOnly}
	}
	return tokenIdentity{
		user:   auth.User{ID: id, Username: "mcp:" + name, DisplayName: "MCP 令牌 " + name, Role: "viewer"},
		scopes: scopes,
	}, true
}

// touch records an authenticated use of a token at most once per 60 seconds so hot MCP clients
// do not write a tuple on every request.
func (m *Module) touch(ctx context.Context, id int64) {
	if _, err := m.pool.Exec(ctx, `UPDATE mcp_tokens SET last_used_at = GREATEST(last_used_at, now())
		WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '60 seconds')`, id); err != nil {
		m.log.Warn("record mcp token use", "error", err)
	}
}

// offered is what Picus gives out over MCP: the exposed read-only tools a viewer may call.
func (m *Module) offered() []agent.Tool {
	m.mu.Lock()
	exposed := slices.Clone(m.exposed)
	m.mu.Unlock()
	var out []agent.Tool
	for _, t := range exposed {
		if (auth.User{Role: "viewer"}).Can(t.MinRole) {
			out = append(out, t)
		}
	}
	return out
}

// offeredProposals returns the proposal tools eligible for tokens with the propose_rules scope.
func (m *Module) offeredProposals() []agent.Tool {
	m.mu.Lock()
	tools := slices.Clone(m.proposalTools)
	m.mu.Unlock()
	var out []agent.Tool
	for _, t := range tools {
		if (auth.User{Role: "viewer"}).Can(t.MinRole) {
			out = append(out, t)
		}
	}
	return out
}

func boolPtr(v bool) *bool { return &v }

func (m *Module) mcpServer(user auth.User) *sdk.Server {
	return m.mcpServerFor(tokenIdentity{user: user, scopes: []string{ScopeReadOnly}})
}

func (m *Module) mcpServerFor(ident tokenIdentity) *sdk.Server {
	user := ident.user
	tokenID := user.ID
	user.ID = 0 // Tools still run as a synthetic viewer.
	canPropose := ident.hasScope(ScopeProposeRules)
	instructions := "Picus 运维平台的工具。这里的工具都是只读的：只查询指标、日志、调用链、设备、事件和知识库，不会修改任何东西。"
	if canPropose {
		instructions = "Picus 运维平台的工具。查询类工具都是只读的；配置提案类工具（propose_*）只向待审批队列提交配置提案，必须由人工在控制台审批后才会生效，绝不会直接修改生产 Prometheus、Alertmanager 或脱敏配置。"
	}
	server := sdk.NewServer(&sdk.Implementation{Name: "picus", Version: m.opts.Version}, &sdk.ServerOptions{
		Instructions: instructions,
	})
	register := func(t agent.Tool, annotations *sdk.ToolAnnotations) {
		schema := t.Schema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		server.AddTool(&sdk.Tool{
			Name: t.Name, Description: t.Description, InputSchema: schema,
			Annotations: annotations,
		}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			args := req.Params.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			checked, problems := agent.CheckArguments(schema, args)
			if len(problems) > 0 {
				return textResult("参数不符合要求："+strings.Join(problems, "；"), true), nil
			}
			args = checked
			ctx, cancel := context.WithTimeout(ctx, serveCallLimit)
			defer cancel()
			switch t.Name {
			case "log_overview", "get_rca_candidates", "log_samples":
				// Keep MCP token scopes apart from persisted run IDs.
				ctx = agent.WithRunID(ctx, -tokenID)
			}
			res, err := t.Run(ctx, user, args)
			var ue *agent.UserError
			switch {
			// An outside model gets what a tool returns masked, as Picus's own does; masked before it
			// is cut, so a quoted value is not cut open first.
			case err == nil:
				content, _ := redact.String(res.Content)
				return textResult(truncate(content), false), nil
			case errors.As(err, &ue):
				message, _ := redact.String(ue.Message)
				return textResult(message, true), nil
			default:
				logged, _ := redact.String(err.Error())
				m.log.Error("mcp tool call failed", "tool", t.Name, "token_user", user.Username, "error", logged)
				return textResult("工具执行失败，请稍后再试", true), nil
			}
		})
	}
	for _, t := range m.offered() {
		register(t, &sdk.ToolAnnotations{ReadOnlyHint: true})
	}
	if canPropose {
		for _, t := range m.offeredProposals() {
			register(t, &sdk.ToolAnnotations{
				ReadOnlyHint:    false,
				DestructiveHint: boolPtr(false),
				IdempotentHint:  false,
			})
		}
	}
	return server
}

func textResult(text string, isError bool) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}, IsError: isError}
}

func truncate(s string) string {
	if len(s) <= maxResultBytes {
		return s
	}
	cut := s[:maxResultBytes]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "\n\n[内容超过 256KB，已截断]"
}

func (m *Module) endpoint(w http.ResponseWriter, r *http.Request, _ auth.User) {
	base := strings.TrimRight(m.opts.PublicURL, "/")
	if base == "" {
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	type item struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Scope       string `json:"scope"`
	}
	tools := []item{}
	for _, t := range m.offered() {
		tools = append(tools, item{Name: t.Name, Description: t.Description, Scope: ScopeReadOnly})
	}
	proposalTools := []item{}
	for _, t := range m.offeredProposals() {
		proposalTools = append(proposalTools, item{Name: t.Name, Description: t.Description, Scope: ScopeProposeRules})
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"url":            base + endpointPath,
		"tools":          tools,
		"proposal_tools": proposalTools,
	})
}

type tokenRow struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (m *Module) listTokens(w http.ResponseWriter, r *http.Request, _ auth.User) {
	rows, err := m.pool.Query(r.Context(), `SELECT id, name, scopes, created_by, created_at, last_used_at FROM mcp_tokens ORDER BY id`)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (tokenRow, error) {
		var t tokenRow
		if err := row.Scan(&t.ID, &t.Name, &t.Scopes, &t.CreatedBy, &t.CreatedAt, &t.LastUsedAt); err != nil {
			return t, err
		}
		if len(t.Scopes) == 0 {
			t.Scopes = []string{ScopeReadOnly}
		}
		return t, nil
	})
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) createToken(w http.ResponseWriter, r *http.Request, user auth.User) {
	var b struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if !httpapi.ReadJSON(w, r, &b) {
		return
	}
	name := strings.TrimSpace(b.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > maxNameRunes {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "mcp.invalid_name", "名称不能为空，且不超过 60 个字", map[string]any{"max": maxNameRunes})
		return
	}
	scopes, err := normalizeScopes(b.Scopes)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.invalid_scope", "权限范围仅支持 read_only 或 propose_rules")
		return
	}
	random := make([]byte, 20)
	if _, err := rand.Read(random); err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	token := tokenPrefix + hex.EncodeToString(random)
	hash := sha256.Sum256([]byte(token))
	tx, err := m.pool.Begin(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	allowed, err := user.CanDelegate(r.Context(), tx, "admin")
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if !allowed {
		httpapi.WriteErrorCode(w, http.StatusForbidden, "auth.forbidden", "没有权限执行这个操作")
		return
	}
	var id int64
	var createdAt time.Time
	err = tx.QueryRow(r.Context(),
		`INSERT INTO mcp_tokens (name, token_hash, scopes, created_by) VALUES ($1, $2, $3, $4) RETURNING id, created_at`,
		name, hash[:], scopes, user.Username).Scan(&id, &createdAt)
	if err = store.UniqueViolation(err, errNameTaken); errors.Is(err, errNameTaken) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "mcp.name_taken", "已有同名的访问令牌")
		return
	}
	if err == nil {
		err = auth.AuditDetailIn(r.Context(), tx, user.Username, "mcp.token.create", fmt.Sprintf("mcp_token:%d", id),
			map[string]any{"scopes": scopes})
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, map[string]any{
		"id":         id,
		"name":       name,
		"token":      token,
		"scopes":     scopes,
		"created_at": createdAt,
	})
}

func (m *Module) deleteToken(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	tx, err := m.pool.Begin(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	tag, err := tx.Exec(r.Context(), `DELETE FROM mcp_tokens WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "mcp.not_found", "记录不存在")
		return
	}
	if err == nil {
		err = auth.AuditIn(r.Context(), tx, user.Username, "mcp.token.delete", fmt.Sprintf("mcp_token:%d", id))
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// RevokeTokensOf deletes the access tokens username created, inside tx, and audits each one.
func RevokeTokensOf(ctx context.Context, tx pgx.Tx, actor, username string) error {
	rows, err := tx.Query(ctx, `DELETE FROM mcp_tokens WHERE created_by = $1 RETURNING id`, username)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := auth.AuditIn(ctx, tx, actor, "mcp.token.delete", fmt.Sprintf("mcp_token:%d", id)); err != nil {
			return err
		}
	}
	return nil
}
