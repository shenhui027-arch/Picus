package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"picus/internal/agent"
	"picus/internal/auth"
)

const maxAgentToolName = 64

// slugOf makes the part of a tool name that stands for the server.
func slugOf(name string, id int64) string {
	var b strings.Builder
	underscore := true // swallows leading and repeated underscores
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			underscore = false
		} else if !underscore {
			b.WriteByte('_')
			underscore = true
		}
	}
	slug := strings.TrimRight(b.String(), "_")
	if len(slug) > 24 {
		slug = strings.TrimRight(slug[:24], "_")
	}
	if slug == "" {
		return fmt.Sprintf("s%d", id)
	}
	return slug
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

// agentToolName builds mcp_<slug>_<tool> from [a-zA-Z0-9_-] only and at most 64 characters. A name
// that had to be cut, or that is already taken, gets a short hash so names stay unique.
func agentToolName(slug, tool string, taken map[string]bool) string {
	var b strings.Builder
	for _, r := range tool {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	full := "mcp_" + slug + "_" + b.String()
	name := full
	if len(name) > maxAgentToolName {
		name = full[:maxAgentToolName-9] + "_" + shortHash(slug+"/"+tool)
	}
	for taken[name] {
		name = full
		if len(name) > maxAgentToolName-9 {
			name = name[:maxAgentToolName-9]
		}
		name += "_" + shortHash(name+"/"+slug+"/"+tool+fmt.Sprint(len(taken)))
	}
	taken[name] = true
	return name
}

// objectSchema keeps a schema that describes an object and replaces anything else with an empty one.
func objectSchema(raw json.RawMessage) json.RawMessage {
	var probe struct {
		Type       string          `json:"type"`
		Properties json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(raw, &probe) == nil && (probe.Type == "object" || probe.Type == "" && probe.Properties != nil) {
		return raw
	}
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

// Tools offers the enabled read-only tools of enabled servers. It reads the database only: a slow
// or dead MCP server must not delay the start of a conversation.
func (m *Module) Tools(ctx context.Context) ([]agent.Tool, string, error) {
	rows, err := m.pool.Query(ctx,
		`SELECT s.id, s.name, t.id, t.name, t.description, t.input_schema
		   FROM mcp_tools t JOIN mcp_servers s ON s.id = t.server_id
		  WHERE s.enabled AND t.enabled AND t.kind = 'read' AND (s.transport = 'http' OR $1)
		  ORDER BY s.id, t.id`, m.opts.AllowStdio)
	if err != nil {
		return nil, "", fmt.Errorf("list mcp tools: %w", err)
	}
	defer rows.Close()
	var tools []agent.Tool
	taken := map[string]bool{}
	for rows.Next() {
		var serverID, toolID int64
		var server, name, description string
		var schema json.RawMessage
		if err := rows.Scan(&serverID, &server, &toolID, &name, &description, &schema); err != nil {
			return nil, "", err
		}
		id := toolID
		tools = append(tools, agent.Tool{
			Name:        agentToolName(slugOf(server, serverID), name, taken),
			Description: fmt.Sprintf("来自外部 MCP 服务「%s」。%s", server, description),
			Schema:      objectSchema(schema),
			MinRole:     "viewer",
			Source:      "mcp:" + server,
			Run: func(ctx context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
				return m.run(ctx, id, args)
			},
		})
	}
	return tools, "", rows.Err()
}

// run makes one call. The state is read again here, so a tool that was disabled or marked write
// after the run started (or a stale agent.Tool someone kept) is still refused.
func (m *Module) run(ctx context.Context, toolID int64, args json.RawMessage) (agent.ToolResult, error) {
	var serverID int64
	var server, tool, kind, transport string
	var serverOn, toolOn bool
	err := m.pool.QueryRow(ctx,
		`SELECT s.id, s.name, s.transport, s.enabled, t.name, t.enabled, t.kind
		   FROM mcp_tools t JOIN mcp_servers s ON s.id = t.server_id WHERE t.id = $1`, toolID).
		Scan(&serverID, &server, &transport, &serverOn, &tool, &toolOn, &kind)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (!serverOn || !toolOn) {
		return agent.ToolResult{}, &agent.UserError{Message: "这个工具已被停用"}
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	if kind != "read" {
		return agent.ToolResult{}, &agent.UserError{Message: "标为写的工具要等审批功能上线后才能调用"}
	}
	var arguments map[string]any
	if len(args) > 0 {
		if err := json.Unmarshal(args, &arguments); err != nil {
			return agent.ToolResult{}, &agent.UserError{Message: "工具参数必须是 JSON 对象"}
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := m.callTool(callCtx, serverID, &sdk.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		if ctx.Err() != nil {
			return agent.ToolResult{}, ctx.Err()
		}
		var ce *connError
		switch rpc := serverAnswer(err); {
		case errors.As(err, &ce):
			return agent.ToolResult{}, &agent.UserError{Message: fmt.Sprintf("MCP 服务「%s」连不上：%s", server, ce.msg)}
		case errors.Is(err, context.DeadlineExceeded):
			return agent.ToolResult{}, &agent.UserError{Message: fmt.Sprintf("MCP 服务「%s」超过 %d 秒没有返回", server, int(callTimeout.Seconds()))}
		case rpc != nil:
			return agent.ToolResult{}, &agent.UserError{Message: fmt.Sprintf("MCP 服务「%s」拒绝了这次调用：%s", server, scrub(rpc.Message, m.secretsOf(serverID)))}
		}
		return agent.ToolResult{}, err
	}
	content := resultText(res)
	if res.IsError {
		if content == "" {
			content = "工具返回了错误，没有附带说明"
		}
		return agent.ToolResult{}, &agent.UserError{Message: content}
	}
	if _, err := m.pool.Exec(ctx,
		`WITH t AS (UPDATE mcp_tools SET last_called_at = now() WHERE id = $1)
		 UPDATE mcp_servers SET last_called_at = now() WHERE id = $2`, toolID, serverID); err != nil {
		m.log.Warn("record mcp call time", "error", err)
	}
	return agent.ToolResult{Content: content, Summary: fmt.Sprintf("%s · %s · %d 字节", server, tool, len(content))}, nil
}

// callTool calls through the cached session; when the connection turns out dead it reconnects and tries once more.
func (m *Module) callTool(ctx context.Context, serverID int64, params *sdk.CallToolParams) (*sdk.CallToolResult, error) {
	var lastErr error
	for range 2 {
		cs, err := m.session(ctx, serverID)
		if err != nil {
			return nil, err
		}
		res, err := cs.CallTool(ctx, params)
		if err == nil {
			return res, nil
		}
		if ctx.Err() != nil || serverAnswer(err) != nil {
			return nil, err // the server answered, or we gave up: the session is fine
		}
		m.drop(serverID, cs)
		lastErr = &connError{describe(err, 0, "", m.secretsOf(serverID))}
	}
	return nil, lastErr
}

func resultText(res *sdk.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if t, ok := c.(*sdk.TextContent); ok {
			parts = append(parts, t.Text)
			continue
		}
		raw, _ := json.Marshal(c)
		var kind struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(raw, &kind)
		parts = append(parts, "[非文本内容："+kind.Type+"]")
	}
	text := strings.Join(parts, "\n")
	hasText := false
	for _, c := range res.Content {
		if _, ok := c.(*sdk.TextContent); ok {
			hasText = true
		}
	}
	if !hasText && res.StructuredContent != nil {
		if raw, err := json.Marshal(res.StructuredContent); err == nil {
			return string(raw)
		}
	}
	return text
}

// codeRejected is the SDK's code for a request its transport could not deliver (connection
// refused, session gone, bad HTTP status); every other JSON-RPC error is an answer from the server.
const codeRejected = -32005

// serverAnswer returns the JSON-RPC error the server itself answered with, if err is one.
func serverAnswer(err error) *jsonrpc.Error {
	var rpc *jsonrpc.Error
	if errors.As(err, &rpc) && rpc.Code != codeRejected {
		return rpc
	}
	return nil
}
