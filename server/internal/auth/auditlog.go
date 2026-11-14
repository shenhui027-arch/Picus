package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// AuditEntry is one row of the audit log.
type AuditEntry struct {
	ID     int64           `json:"id"`
	At     time.Time       `json:"at"`
	Actor  string          `json:"actor"`
	Action string          `json:"action"`
	Target string          `json:"target"`
	Source string          `json:"source"`
	Detail json.RawMessage `json:"detail"`
}

// AuditFilter narrows the log. Actor and Action match as prefixes; a zero From or To is unbounded.
type AuditFilter struct {
	Actor, Action string
	Actions       []string // Exact matches keep callers' allowlists separate from prefix searches.
	TargetPrefix  string   // Keeps the entries whose target starts with it.
	From, To      time.Time
	Limit, Offset int
	NoTotal       bool // Skip the count when callers only need the entries.
}

// likeEscaper makes a literal safe inside a LIKE pattern, so a prefix of "a_b" does not match "axb".
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// AuditLog returns one page of entries, newest first, and a total of zero when NoTotal is set.
func (s *Service) AuditLog(ctx context.Context, f AuditFilter) ([]AuditEntry, int, error) {
	var (
		where []string
		args  []any
	)
	add := func(clause string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(clause, len(args)))
	}
	if f.Actor != "" {
		add(`actor LIKE $%d`, likeEscaper.Replace(f.Actor)+"%")
	}
	if f.Action != "" {
		add(`action LIKE $%d`, likeEscaper.Replace(f.Action)+"%")
	}
	if len(f.Actions) > 0 {
		add(`action = ANY($%d)`, f.Actions)
	}
	if f.TargetPrefix != "" {
		add(`target LIKE $%d`, likeEscaper.Replace(f.TargetPrefix)+"%")
	}
	if !f.From.IsZero() {
		add(`at >= $%d`, f.From)
	}
	if !f.To.IsZero() {
		add(`at <= $%d`, f.To)
	}
	filter := ""
	if len(where) > 0 {
		filter = ` WHERE ` + strings.Join(where, ` AND `)
	}
	var total int
	if !f.NoTotal {
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`+filter, args...).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("count audit log: %w", err)
		}
	}
	args = append(args, f.Limit, f.Offset)
	rows, err := s.pool.Query(ctx,
		`SELECT id, at, actor, action, target, source, detail FROM audit_log`+filter+
			fmt.Sprintf(` ORDER BY at DESC, id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list audit log: %w", err)
	}
	defer rows.Close()
	items := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.At, &e.Actor, &e.Action, &e.Target, &e.Source, &e.Detail); err != nil {
			return nil, 0, err
		}
		items = append(items, e)
	}
	return items, total, rows.Err()
}
