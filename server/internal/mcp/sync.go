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

// classify decides read or write from a tool's annotations. Only an explicit statement counts as
// write: a tool with no annotations is taken as read-only, which is why an administrator can
// override either way and why Run checks the stored kind again.
func classify(a *sdk.ToolAnnotations) (kind, source string) {
	switch {
	case a == nil:
		return "read", "default"
	case a.DestructiveHint != nil && *a.DestructiveHint:
		return "write", "annotation"
	case a.ReadOnlyHint:
		return "read", "annotation"
	case a.DestructiveHint != nil || a.IdempotentHint || a.OpenWorldHint != nil:
		// readOnlyHint is false (it cannot be told apart from absent) yet other hints were given:
		// the server is describing a tool that is not read-only.
		return "write", "annotation"
	}
	return "read", "default"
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
				m.log.Warn("mcp server offers too many tools, the rest are ignored", "limit", maxToolsPerServer)
				return out, nil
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
		if cursor = res.NextCursor; cursor == "" {
			break
		}
	}
	return out, nil
}

// connect reconnects a server from scratch and refreshes its tool list; the outcome, whichever it
// is, is stored together with its audit row.
func (m *Module) connect(ctx context.Context, actor string, id int64) error {
	m.closeServer(id)
	cs, err := m.session(ctx, id)
	var tools []remoteTool
	if err == nil {
		listCtx, cancel := context.WithTimeout(ctx, 2*connectTimeout)
		tools, err = m.fetchTools(listCtx, cs)
		cancel()
		if err != nil {
			err = &connError{describe(err, 0, "", m.secretsOf(id))}
			m.drop(id, cs)
		}
	}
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
	if status == "connected" {
		if err := syncTools(ctx, tx, id, tools); err != nil {
			return err
		}
	}
	tag, txErr := tx.Exec(ctx,
		`UPDATE mcp_servers SET status = $2, last_error = $3, last_checked_at = now() WHERE id = $1`, id, status, lastErr)
	if txErr != nil {
		return txErr
	}
	if tag.RowsAffected() == 0 {
		return errServerGone
	}
	if txErr := auth.AuditIn(ctx, tx, actor, "mcp.server.connect", fmt.Sprintf("mcp_server:%d status:%s", id, status)); txErr != nil {
		return txErr
	}
	return tx.Commit(ctx)
}

// secretsOf gives the secrets of a cached session, for scrubbing error text.
func (m *Module) secretsOf(id int64) []string {
	m.mu.Lock()
	e := m.sessions[id]
	m.mu.Unlock()
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.secrets
}

// syncTools makes the stored tools match the server's list. The kind and enabled flag an
// administrator set are kept; a kind that came from annotations follows the server.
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
				_, err = tx.Exec(ctx, `UPDATE mcp_tools SET description = $2, input_schema = $3 WHERE id = $1`, s.id, t.Description, t.Schema)
			} else {
				_, err = tx.Exec(ctx, `UPDATE mcp_tools SET description = $2, input_schema = $3, kind = $4, kind_source = $5 WHERE id = $1`,
					s.id, t.Description, t.Schema, t.Kind, t.KindSource)
			}
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO mcp_tools (server_id, name, description, input_schema, kind, kind_source) VALUES ($1, $2, $3, $4, $5, $6)`,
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
