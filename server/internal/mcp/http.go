package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/auth"
	"picus/internal/gitfetch"
	"picus/internal/httpapi"
)

// Server is a server as the API shows it: credentials are reduced to a flag.
type Server struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	Transport      string     `json:"transport"`
	URL            string     `json:"url"`
	Command        string     `json:"command"`
	Args           []string   `json:"args"`
	HasCredentials bool       `json:"has_credentials"`
	Enabled        bool       `json:"enabled"`
	Status         string     `json:"status"`
	LastError      string     `json:"last_error"`
	LastCheckedAt  *time.Time `json:"last_checked_at"`
	ToolCount      int        `json:"tool_count"`
	// OmittedTools is how many offered tools of this server were left out by the definition budget
	// (maxToolDefinitionBytes).
	OmittedTools int        `json:"omitted_tools"`
	LastCalledAt *time.Time `json:"last_called_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// Tool is a tool of an external server as the API shows it.
type Tool struct {
	ID           int64      `json:"id"`
	ServerID     int64      `json:"server_id"`
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	Kind         string     `json:"kind"`
	KindSource   string     `json:"kind_source"`
	Enabled      bool       `json:"enabled"`
	Reconfirm    string     `json:"reconfirm"`
	LastCalledAt *time.Time `json:"last_called_at"`
	// Schema is the JSON Schema of the tool's arguments, as the server declared it.
	Schema json.RawMessage `json:"schema"`
}

const (
	maxNameRunes  = 60
	maxEntries    = 20
	maxValueBytes = 4096
	maxArgs       = 32
)

var (
	tokenChars = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
	envName    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// Headers the transport sets itself; a saved value would break the protocol.
	reservedHeaders = map[string]bool{"host": true, "content-length": true, "content-type": true, "accept": true,
		"transfer-encoding": true, "connection": true, "mcp-session-id": true, "mcp-protocol-version": true}
	errNameTaken = errors.New("name taken")
)

// Register adds the admin routes and the public MCP endpoint.
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/mcp/servers", "admin", m.listServers)
	r.Handle("POST /api/v1/mcp/servers", "admin", m.createServer)
	r.Handle("PUT /api/v1/mcp/servers/{id}", "admin", m.updateServer)
	r.Handle("DELETE /api/v1/mcp/servers/{id}", "admin", m.deleteServer)
	r.Handle("POST /api/v1/mcp/servers/{id}/connect", "admin", m.connectServer)
	r.Handle("GET /api/v1/mcp/servers/{id}/tools", "admin", m.listTools)
	r.Handle("PUT /api/v1/mcp/servers/{id}/tools/{toolID}", "admin", m.updateTool)
	r.Handle("GET /api/v1/mcp/endpoint", "admin", m.endpoint)
	r.Handle("GET /api/v1/mcp/tokens", "admin", m.listTokens)
	r.Handle("POST /api/v1/mcp/tokens", "admin", m.createToken)
	r.Handle("DELETE /api/v1/mcp/tokens/{id}", "admin", m.deleteToken)
	m.registerEndpoint(r)
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "mcp.not_found", "记录不存在")
		return 0, false
	}
	return id, true
}

// stateOf shows a stdio server as unusable while the deployment switch is off.
func (m *Module) stateOf(s *Server) {
	if s.Transport == "stdio" && !m.opts.AllowStdio {
		s.Status, s.LastError = "failed", stdioOffMessage
	}
}

const serverColumns = `s.id, s.name, s.transport, s.url, s.command, s.args, s.has_credentials, s.enabled, s.status, s.last_error,
	s.last_checked_at, (SELECT count(*) FROM mcp_tools t WHERE t.server_id = s.id), s.last_called_at, s.created_at, s.updated_at`

func scanServer(row pgx.Row) (Server, error) {
	var s Server
	err := row.Scan(&s.ID, &s.Name, &s.Transport, &s.URL, &s.Command, &s.Args, &s.HasCredentials, &s.Enabled, &s.Status,
		&s.LastError, &s.LastCheckedAt, &s.ToolCount, &s.LastCalledAt, &s.CreatedAt, &s.UpdatedAt)
	if s.Args == nil {
		s.Args = []string{}
	}
	return s, err
}

func (m *Module) server(ctx context.Context, id int64) (Server, error) {
	s, err := scanServer(m.pool.QueryRow(ctx, `SELECT `+serverColumns+` FROM mcp_servers s WHERE s.id = $1`, id))
	m.stateOf(&s)
	return s, err
}

func (m *Module) listServers(w http.ResponseWriter, r *http.Request, _ auth.User) {
	rows, err := m.pool.Query(r.Context(), `SELECT `+serverColumns+` FROM mcp_servers s ORDER BY s.id`)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Server, error) { return scanServer(row) })
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	_, _, omitted, err := m.external(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	for i := range items {
		items[i].OmittedTools = omitted[items[i].ID]
		m.stateOf(&items[i])
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "stdio_allowed": m.opts.AllowStdio})
}

type serverRequest struct {
	Name             string             `json:"name"`
	Transport        string             `json:"transport"`
	URL              string             `json:"url"`
	Command          string             `json:"command"`
	Args             []string           `json:"args"`
	Headers          *map[string]string `json:"headers"`
	Env              *map[string]string `json:"env"`
	ClearCredentials bool               `json:"clear_credentials"`
	Enabled          *bool              `json:"enabled"`
}

// check validates a request once, here; it reports the problem to the caller and says whether the request is fine.
func (m *Module) check(w http.ResponseWriter, b *serverRequest) bool {
	b.Name = strings.TrimSpace(b.Name)
	if n := utf8.RuneCountInString(b.Name); n < 1 || n > maxNameRunes {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "mcp.invalid_name", "名称不能为空，且不超过 60 个字", map[string]any{"max": maxNameRunes})
		return false
	}
	switch b.Transport {
	case "http":
		u, err := url.Parse(b.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(b.URL) > 2048 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.invalid_url", "地址必须是 http 或 https 的完整地址")
			return false
		}
		if u.User != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.url_credentials_forbidden", "地址里不要带用户名和密码，请把令牌填在请求头里")
			return false
		}
		b.Command, b.Args = "", nil
	case "stdio":
		if !m.opts.AllowStdio {
			httpapi.WriteErrorCode(w, http.StatusConflict, "mcp.stdio_disabled", stdioOffMessage)
			return false
		}
		if strings.TrimSpace(b.Command) == "" || len(b.Command) > 1024 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.command_required", "请填写要启动的命令")
			return false
		}
		if len(b.Args) > maxArgs {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, "mcp.too_many_args", "命令参数最多 32 个", map[string]any{"max": maxArgs})
			return false
		}
		b.URL = ""
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.invalid_transport", "接入方式必须是 http 或 stdio")
		return false
	}
	if b.Args == nil {
		b.Args = []string{}
	}
	for _, group := range []struct {
		values      *map[string]string
		name        *regexp.Regexp
		label       string
		tooManyCode string
		invalidCode string
	}{
		{b.Headers, tokenChars, "请求头", "mcp.too_many_headers", "mcp.invalid_header"},
		{b.Env, envName, "环境变量", "mcp.too_many_env", "mcp.invalid_env"},
	} {
		if group.values == nil {
			continue
		}
		if len(*group.values) > maxEntries {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, group.tooManyCode, group.label+"最多 20 个", map[string]any{"max": maxEntries})
			return false
		}
		for k, v := range *group.values {
			validName := group.name.MatchString(k)
			valid := validName && v != "" && len(v) <= maxValueBytes && !strings.ContainsAny(v, "\x00\r\n")
			if group.label == "请求头" && reservedHeaders[strings.ToLower(k)] {
				valid = false
			}
			if !valid {
				name := ""
				if validName {
					name = k
				}
				httpapi.WriteErrorParams(w, http.StatusBadRequest, group.invalidCode,
					fmt.Sprintf("%s的名称或值不合规：%q（值不能为空、不超过 4096 字节、不含换行）", group.label, name),
					map[string]any{"name": name, "maxBytes": maxValueBytes})
				return false
			}
		}
	}
	return true
}

func (m *Module) createServer(w http.ResponseWriter, r *http.Request, user auth.User) {
	var b serverRequest
	if !httpapi.ReadJSON(w, r, &b) || !m.check(w, &b) {
		return
	}
	var creds credentials
	if b.Transport == "http" && b.Headers != nil {
		creds.Headers = *b.Headers
	}
	if b.Transport == "stdio" && b.Env != nil {
		creds.Env = *b.Env
	}
	sealed, has, err := m.seal(creds)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	tx, err := m.pool.Begin(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	var id int64
	err = tx.QueryRow(r.Context(),
		`INSERT INTO mcp_servers (name, transport, url, command, args, credentials, has_credentials, enabled)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, COALESCE($8::boolean, TRUE)) RETURNING id`,
		b.Name, b.Transport, b.URL, b.Command, b.Args, sealed, has, b.Enabled).Scan(&id)
	err = nameTaken(err)
	if err == nil {
		err = auth.AuditIn(r.Context(), tx, user.Username, "mcp.server.create", fmt.Sprintf("mcp_server:%d transport:%s command:%q", id, b.Transport, b.Command))
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	m.write(w, r, http.StatusCreated, id, err)
}

func (m *Module) updateServer(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var b serverRequest
	if !httpapi.ReadJSON(w, r, &b) || !m.check(w, &b) {
		return
	}
	tx, err := m.pool.Begin(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	var sealed []byte
	var oldTransport, oldURL, oldCommand string
	var oldArgs []string
	err = tx.QueryRow(r.Context(), `SELECT credentials, transport, url, command, args FROM mcp_servers WHERE id = $1 FOR UPDATE`, id).
		Scan(&sealed, &oldTransport, &oldURL, &oldCommand, &oldArgs)
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "mcp.not_found", "记录不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	var creds credentials
	var openErr error
	if sealed != nil {
		var plain []byte
		plain, openErr = m.box.Open(secretPurpose, sealed)
		if openErr == nil {
			openErr = json.Unmarshal(plain, &creds)
		}
		if openErr != nil && !b.ClearCredentials && b.Headers == nil && b.Env == nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.credentials_lost", "保存的凭据用当前主密钥解不开，请重新填写")
			return
		}
	}
	oldEnv := maps.Clone(creds.Env)
	if b.ClearCredentials {
		creds = credentials{}
	}
	// Omitted means keep; the credentials of the other transport do not apply any more.
	if b.Transport == "http" {
		creds.Env = nil
		if b.Headers != nil {
			creds.Headers = *b.Headers
		}
	} else {
		creds.Headers = nil
		if b.Env != nil {
			creds.Env = *b.Env
		}
	}
	if !b.ClearCredentials {
		if oldTransport == "http" && b.Transport == "http" && b.Headers == nil && len(creds.Headers) > 0 && !gitfetch.SameOrigin(oldURL, b.URL) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.credentials_required", "接入地址换了服务器，请重新填写请求头或清空凭据")
			return
		}
		if b.Transport == "stdio" && b.Env == nil && len(oldEnv) > 0 && (oldCommand != b.Command || !slices.Equal(oldArgs, b.Args)) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.credentials_required", "启动命令变了，请重新填写环境变量或清空凭据")
			return
		}
	}
	sealed, has, err := m.seal(creds)
	if err == nil {
		_, err = tx.Exec(r.Context(),
			`UPDATE mcp_servers SET name = $2, transport = $3, url = $4, command = $5, args = $6, credentials = $7, has_credentials = $8,
			        enabled = COALESCE($9::boolean, enabled), status = 'unknown', last_error = '', last_checked_at = NULL, updated_at = now()
			  WHERE id = $1`, id, b.Name, b.Transport, b.URL, b.Command, b.Args, sealed, has, b.Enabled)
		err = nameTaken(err)
	}
	var toolsDisabled int64
	if err == nil && (oldTransport != b.Transport || oldURL != b.URL || oldCommand != b.Command || !slices.Equal(oldArgs, b.Args) ||
		openErr != nil || !maps.Equal(oldEnv, creds.Env)) {
		var tag pgconn.CommandTag
		tag, err = tx.Exec(r.Context(), `UPDATE mcp_tools SET enabled = FALSE, reconfirm = 'server' WHERE server_id = $1 AND enabled`, id)
		toolsDisabled = tag.RowsAffected()
	}
	if err == nil {
		err = auth.AuditDetailIn(r.Context(), tx, user.Username, "mcp.server.update", fmt.Sprintf("mcp_server:%d transport:%s command:%q", id, b.Transport, b.Command),
			map[string]any{"tools_disabled": toolsDisabled})
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err == nil {
		m.closeServer(id) // the next call connects with the new settings
	}
	m.write(w, r, http.StatusOK, id, err)
}

func (m *Module) deleteServer(w http.ResponseWriter, r *http.Request, user auth.User) {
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
	tag, err := tx.Exec(r.Context(), `DELETE FROM mcp_servers WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "mcp.not_found", "记录不存在")
		return
	}
	if err == nil {
		err = auth.AuditIn(r.Context(), tx, user.Username, "mcp.server.delete", fmt.Sprintf("mcp_server:%d", id))
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.closeServer(id)
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) connectServer(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	s, err := m.server(r.Context(), id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "mcp.not_found", "记录不存在")
		return
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
		return
	case s.Transport == "stdio" && !m.opts.AllowStdio:
		httpapi.WriteErrorCode(w, http.StatusConflict, "mcp.stdio_disabled", stdioOffMessage)
		return
	case !s.Enabled:
		httpapi.WriteErrorCode(w, http.StatusConflict, "mcp.server_disabled", "服务已停用，请先启用再连接")
		return
	}
	m.write(w, r, http.StatusOK, id, m.connect(r.Context(), user.Username, id))
}

// write answers with the stored server, or for err.
func (m *Module) write(w http.ResponseWriter, r *http.Request, status int, id int64, err error) {
	switch {
	case errors.Is(err, errNameTaken):
		httpapi.WriteErrorCode(w, http.StatusConflict, "mcp.name_taken", "已有同名的 MCP 服务")
		return
	case errors.Is(err, errServerGone):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "mcp.not_found", "记录不存在")
		return
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
		return
	}
	s, err := m.server(r.Context(), id)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, status, s)
}

func (m *Module) seal(c credentials) (sealed []byte, has bool, err error) {
	if len(c.Headers) == 0 && len(c.Env) == 0 {
		return nil, false, nil
	}
	plain, err := json.Marshal(c)
	if err != nil {
		return nil, false, err
	}
	sealed, err = m.box.Seal(secretPurpose, plain)
	return sealed, true, err
}

func nameTaken(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return errNameTaken
	}
	return err
}

func (m *Module) listTools(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	rows, err := m.pool.Query(r.Context(),
		`SELECT id, server_id, name, description, kind, kind_source, enabled, reconfirm, last_called_at, input_schema
		   FROM mcp_tools WHERE server_id = $1 ORDER BY id`, id)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Tool])
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) updateTool(w http.ResponseWriter, r *http.Request, user auth.User) {
	serverID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	toolID, ok := pathID(w, r, "toolID")
	if !ok {
		return
	}
	var b struct {
		Enabled       *bool   `json:"enabled"`
		Kind          string  `json:"kind"`
		SeenKind      string  `json:"seen_kind"`
		SeenReconfirm *string `json:"seen_reconfirm"`
	}
	if !httpapi.ReadJSON(w, r, &b) {
		return
	}
	if b.Enabled != nil && *b.Enabled && (b.SeenKind == "" || b.SeenReconfirm == nil) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.seen_state_required", "启用工具时要带上页面看到的分类和状态")
		return
	}
	if b.Kind != "" && b.Kind != "read" && b.Kind != "write" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.invalid_tool_kind", "kind 必须是 read 或 write")
		return
	}
	tx, err := m.pool.Begin(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	var oldKind, oldReconfirm string
	err = tx.QueryRow(r.Context(), `SELECT kind, reconfirm FROM mcp_tools WHERE id = $1 AND server_id = $2 FOR UPDATE`, toolID, serverID).Scan(&oldKind, &oldReconfirm)
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "mcp.not_found", "记录不存在")
		return
	}
	if err == nil && (b.SeenKind != "" && b.SeenKind != oldKind ||
		b.SeenReconfirm != nil && *b.SeenReconfirm != oldReconfirm) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "mcp.tool_kind_stale", "这个工具的状态刚刚变了，请刷新后再操作")
		return
	}
	newKind := oldKind
	if b.Kind != "" {
		newKind = b.Kind
	}
	if err == nil {
		if oldKind == "read" && newKind == "write" && b.Enabled == nil {
			disabled := false
			b.Enabled = &disabled
		}
		// A changed kind is the administrator's decision and survives every refresh.
		var enabled bool
		err = tx.QueryRow(r.Context(),
			`UPDATE mcp_tools SET enabled = COALESCE($2::boolean, enabled), kind = $3, reconfirm = '',
			        kind_source = CASE WHEN $3 <> $4 THEN 'manual' ELSE kind_source END WHERE id = $1 RETURNING enabled`, toolID, b.Enabled, newKind, oldKind).Scan(&enabled)
		if err == nil {
			err = auth.AuditDetailIn(r.Context(), tx, user.Username, "mcp.tool.update", fmt.Sprintf("mcp_tool:%d kind:%s->%s", toolID, oldKind, newKind),
				map[string]any{"tool_id": toolID, "kind_from": oldKind, "kind_to": newKind, "enabled": enabled})
		}
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	var t Tool
	if err == nil {
		var rows pgx.Rows
		if rows, err = m.pool.Query(r.Context(),
			`SELECT id, server_id, name, description, kind, kind_source, enabled, reconfirm, last_called_at, input_schema FROM mcp_tools WHERE id = $1`, toolID); err == nil {
			t, err = pgx.CollectOneRow(rows, pgx.RowToStructByPos[Tool])
		}
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, t)
}
