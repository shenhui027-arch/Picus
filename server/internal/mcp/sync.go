package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"picus/internal/auth"
)

const (
	maxToolsPerServer = 200
	maxToolName       = 128
	maxDescription    = 1000
	maxSchemaBytes    = 32 * 1024
	maxListPages      = 20
)

type remoteTool struct {
	Name, Description, Kind, KindSource string
	Schema                              json.RawMessage
}

// classify treats a tool as read-only only when its annotations declare ReadOnlyHint.
// Missing annotations default to write; an administrator may override the stored kind.
func classify(a *sdk.ToolAnnotations) (kind, source string) {
	switch {
	case a != nil && a.ReadOnlyHint:
		return "read", "annotation"
	case a == nil:
		return "write", "default"
	}
	return "write", "annotation"
}

func validToolName(name string) bool {
	if name == "" || utf8.RuneCountInString(name) > maxToolName {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// fetchTools lists every page of tools and drops the ones that cannot be offered.
func (m *Module) fetchTools(ctx context.Context, cs *sdk.ClientSession) ([]remoteTool, error) {
	var out []remoteTool
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < maxListPages; page++ {
		res, err := cs.ListTools(ctx, &sdk.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, t := range res.Tools {
			if t == nil || seen[t.Name] {
				continue
			}
			schema := json.RawMessage(`{"type":"object"}`)
			if t.InputSchema != nil {
				raw, err := json.Marshal(t.InputSchema)
				if err != nil {
					continue
				}
				schema = raw
			}
			if !validToolName(t.Name) || len(schema) > maxSchemaBytes {
				m.log.Warn("mcp tool skipped", "tool", fmt.Sprintf("%.60q", t.Name), "schema_bytes", len(schema))
				continue
			}
			if len(out) >= maxToolsPerServer {
				return nil, fmt.Errorf("工具数量超过 %d 个上限", maxToolsPerServer)
			}
			seen[t.Name] = true
			description := t.Description
			if description == "" {
				description = t.Title
			}
			if r := []rune(description); len(r) > maxDescription {
				description = string(r[:maxDescription])
			}
			kind, source := classify(t.Annotations)
			out = append(out, remoteTool{Name: t.Name, Description: description, Schema: schema, Kind: kind, KindSource: source})
		}
		if res.NextCursor == "" {
			return out, nil
		}
		if res.NextCursor == cursor {
			return nil, errors.New("工具目录分页游标重复")
		}
		cursor = res.NextCursor
	}
	return nil, fmt.Errorf("工具目录超过 %d 页", maxListPages)
}

// refreshTools publishes the catalog only while the dialed settings still match.
func (m *Module) refreshTools(ctx context.Context, id int64, cs *sdk.ClientSession, secrets []string, fingerprint string) error {
	listCtx, cancel := context.WithTimeout(ctx, 2*connectTimeout)
	tools, err := m.fetchTools(listCtx, cs)
	cancel()
	if err != nil {
		return &connError{describe(err, 0, "", secrets)}
	}
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	cfg, err := m.scanConfig(tx.QueryRow(ctx, configSelect+` FOR UPDATE`, id))
	if err != nil {
		return err
	}
	if cfg.fingerprint() != fingerprint {
		return &connError{"服务配置刚被修改，请重试"}
	}
	if err := syncTools(ctx, tx, id, tools); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// connect reconnects a server from scratch and records the outcome with its audit row.
func (m *Module) connect(ctx context.Context, actor string, id int64) error {
	m.closeServer(id)
	_, _, err := m.session(ctx, id)
	if errors.Is(err, errServerGone) {
		return err
	}
	status, lastErr := "connected", ""
	if err != nil {
		var ce *connError
		if !errors.As(err, &ce) {
			return err // a database failure, not the server's
		}
		status, lastErr = "failed", ce.msg
	}
	tx, txErr := m.pool.Begin(ctx)
	if txErr != nil {
		return txErr
	}
	defer tx.Rollback(ctx)
	var transport, command string
	txErr = tx.QueryRow(ctx,
		`UPDATE mcp_servers SET status = $2, last_error = $3, last_checked_at = now() WHERE id = $1 RETURNING transport, command`,
		id, status, redactURLs(lastErr)).Scan(&transport, &command)
	if errors.Is(txErr, pgx.ErrNoRows) {
		return errServerGone
	}
	if txErr != nil {
		return txErr
	}
	if txErr := auth.AuditIn(ctx, tx, actor, "mcp.server.connect", fmt.Sprintf("mcp_server:%d status:%s transport:%s command:%q", id, status, transport, command)); txErr != nil {
		return txErr
	}
	return tx.Commit(ctx)
}

// syncTools keeps manual kinds and disables enabled tools when the inferred kind changes,
// a read tool's definition changes, or a manual read tool is classified as write.
func syncTools(ctx context.Context, tx pgx.Tx, serverID int64, tools []remoteTool) error {
	rows, err := tx.Query(ctx, `SELECT id, name, kind_source FROM mcp_tools WHERE server_id = $1 FOR UPDATE`, serverID)
	if err != nil {
		return err
	}
	type stored struct {
		id     int64
		source string
	}
	existing := map[string]stored{}
	for rows.Next() {
		var s stored
		var name string
		if err := rows.Scan(&s.id, &name, &s.source); err != nil {
			return err
		}
		existing[name] = s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	keep := map[int64]bool{}
	for _, t := range tools {
		if s, ok := existing[t.Name]; ok {
			keep[s.id] = true
			if s.source == "manual" {
				_, err = tx.Exec(ctx, `UPDATE mcp_tools SET description = $2, input_schema = $3::jsonb,
					enabled = CASE WHEN enabled AND kind = 'read' AND ($4 = 'write' OR description <> $2 OR input_schema <> $3::jsonb)
						THEN FALSE ELSE enabled END,
					reconfirm = CASE WHEN enabled AND kind = 'read' AND ($4 = 'write' OR description <> $2 OR input_schema <> $3::jsonb)
						THEN 'kind' ELSE reconfirm END
					WHERE id = $1`, s.id, t.Description, t.Schema, t.Kind)
			} else {
				_, err = tx.Exec(ctx, `UPDATE mcp_tools SET description = $2, input_schema = $3::jsonb,
					enabled = CASE WHEN enabled AND (kind <> $4 OR (kind = 'read' AND (description <> $2 OR input_schema <> $3::jsonb)))
						THEN FALSE ELSE enabled END,
					reconfirm = CASE WHEN enabled AND (kind <> $4 OR (kind = 'read' AND (description <> $2 OR input_schema <> $3::jsonb)))
						THEN 'kind' ELSE reconfirm END,
					kind = $4, kind_source = $5 WHERE id = $1`,
					s.id, t.Description, t.Schema, t.Kind, t.KindSource)
			}
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO mcp_tools (server_id, name, description, input_schema, kind, kind_source, enabled) VALUES ($1, $2, $3, $4, $5, $6, FALSE)`,
				serverID, t.Name, t.Description, t.Schema, t.Kind, t.KindSource)
		}
		if err != nil {
			return err
		}
	}
	for _, s := range existing {
		if !keep[s.id] {
			if _, err := tx.Exec(ctx, `DELETE FROM mcp_tools WHERE id = $1`, s.id); err != nil {
				return err
			}
		}
	}
	return nil
}
