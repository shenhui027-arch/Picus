package skills

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

var (
	errToolNotFound = errors.New("skill tool not found")
	errToolChanged  = errors.New("skill tool changed")
	errToolUnsafe   = errors.New("skill tool script failed the read-only check")
)

type toolState struct {
	Enabled   bool
	Hash      string
	UpdatedBy string
	UpdatedAt time.Time
}

// toolStates reads every row, keyed by "source/skill/tool".
func (m *Module) toolStates(ctx context.Context) (map[string]toolState, error) {
	rows, err := m.pool.Query(ctx, `SELECT source, skill, tool, enabled, hash, updated_by, updated_at FROM skill_tool_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := make(map[string]toolState)
	for rows.Next() {
		var source, skill, tool string
		var s toolState
		if err := rows.Scan(&source, &skill, &tool, &s.Enabled, &s.Hash, &s.UpdatedBy, &s.UpdatedAt); err != nil {
			return nil, err
		}
		states[source+"/"+skill+"/"+tool] = s
	}
	return states, rows.Err()
}

// toolEnabled applies the source's defaults and checks the hash of a user tool's approval.
func toolEnabled(source string, t declaredTool, s toolState, recorded bool) (enabled, stale bool) {
	safe := len(t.lint) == 0
	if source == SourceBuiltin {
		return safe && (!recorded || s.Enabled), false
	}
	if !recorded || !s.Enabled {
		return false, false
	}
	return safe && s.Hash == t.hash, s.Hash != t.hash
}

// setToolEnabled records the decision and writes the audit entry, in one transaction.
func (m *Module) setToolEnabled(ctx context.Context, user auth.User, skill, tool, hash string, enabled bool) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	e, ok := m.snapshot().skills[skill]
	if !ok {
		return errNotFound
	}
	i := slices.IndexFunc(e.Tools, func(t declaredTool) bool { return t.Name == tool })
	if i < 0 {
		return errToolNotFound
	}
	if enabled && len(e.Tools[i].lint) > 0 {
		return errToolUnsafe
	}
	if e.Tools[i].hash != hash {
		return errToolChanged
	}
	action := "skills.tool_disable"
	if enabled {
		action = "skills.tool_enable"
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO skill_tool_state (source, skill, tool, enabled, hash, updated_by)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (source, skill, tool) DO UPDATE
			SET enabled = EXCLUDED.enabled, hash = EXCLUDED.hash,
			    updated_by = EXCLUDED.updated_by, updated_at = now()`,
			e.source, skill, tool, enabled, hash, user.Username)
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, action, skill+"/"+tool, map[string]any{"source": e.source, "hash": hash})
	})
}

type toolRun struct {
	ID          int64             `json:"id"`
	Host        string            `json:"host"`
	Container   string            `json:"container"`
	Connection  string            `json:"connection"`
	Actor       string            `json:"actor"`
	AgentRunID  *int64            `json:"agent_run_id"`
	Args        map[string]string `json:"args"`
	Status      string            `json:"status"`
	Detail      string            `json:"detail"`
	ExitCode    int               `json:"exit_code"`
	DurationMS  int64             `json:"duration_ms"`
	OutputBytes int               `json:"output_bytes"`
	Truncated   bool              `json:"truncated"`
	CreatedAt   time.Time         `json:"created_at"`
}

// recordToolRun saves an attempt and its audit entry even if the call's context ended.
// recordToolRun keeps one call and its audit entry, in one transaction, and returns the row's id.
func (m *Module) recordToolRun(ctx context.Context, skill, tool string, deviceID int64, run toolRun) (int64, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	target := skill + "/" + tool
	var id int64
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// Serialize inserts and pruning for this tool across concurrent calls.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "skills.tool_run:"+target); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO skill_tool_runs
				(skill, tool, device_id, host, container, connection, actor, agent_run_id, args,
				 status, detail, exit_code, duration_ms, output_bytes, truncated)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) RETURNING id`,
			skill, tool, deviceID, run.Host, run.Container, run.Connection, run.Actor, run.AgentRunID, run.Args,
			run.Status, run.Detail, run.ExitCode, run.DurationMS, run.OutputBytes, run.Truncated).Scan(&id)
		if err != nil {
			return err
		}
		if err := auth.AuditDetailIn(ctx, tx, run.Actor, "skills.tool_run", target, map[string]any{
			"host": run.Host, "container": run.Container, "connection": run.Connection,
			"args": run.Args, "status": run.Status, "exit_code": run.ExitCode, "duration_ms": run.DurationMS,
		}); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			DELETE FROM skill_tool_runs WHERE skill = $1 AND tool = $2 AND id <= (
				SELECT id FROM skill_tool_runs WHERE skill = $1 AND tool = $2
				ORDER BY id DESC LIMIT 1 OFFSET 200
			)`, skill, tool)
		return err
	})
	if err != nil {
		m.log.Warn("record skill tool run", "skill", skill, "tool", tool, "device", deviceID, "error", err)
	}
	return id, err
}

// finishToolRun writes what came back of a call recorded before it was sent.
func (m *Module) finishToolRun(ctx context.Context, id int64, run toolRun) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := m.pool.Exec(ctx, `
		UPDATE skill_tool_runs SET connection = $2, status = $3, detail = $4, exit_code = $5, duration_ms = $6,
			output_bytes = $7, truncated = $8 WHERE id = $1`,
		id, run.Connection, run.Status, run.Detail, run.ExitCode, run.DurationMS, run.OutputBytes, run.Truncated); err != nil {
		m.log.Warn("finish skill tool run", "id", id, "error", err)
	}
}

type toolRunStat struct {
	runs   int
	lastAt *time.Time
}

func (m *Module) toolRunStats(ctx context.Context) (map[string]toolRunStat, error) {
	rows, err := m.pool.Query(ctx, `
		SELECT skill, tool, count(*), max(created_at) FROM skill_tool_runs GROUP BY skill, tool`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stats := make(map[string]toolRunStat)
	for rows.Next() {
		var skill, tool string
		var s toolRunStat
		if err := rows.Scan(&skill, &tool, &s.runs, &s.lastAt); err != nil {
			return nil, err
		}
		stats[skill+"/"+tool] = s
	}
	return stats, rows.Err()
}

func (m *Module) toolRuns(ctx context.Context, skill, tool string, limit int) ([]toolRun, error) {
	rows, err := m.pool.Query(ctx, `
		SELECT id, host, container, connection, actor, agent_run_id, args, status, detail,
		       exit_code, duration_ms, output_bytes, truncated, created_at
		FROM skill_tool_runs WHERE skill = $1 AND tool = $2 ORDER BY id DESC LIMIT $3`, skill, tool, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]toolRun, 0, limit)
	for rows.Next() {
		var r toolRun
		if err := rows.Scan(&r.ID, &r.Host, &r.Container, &r.Connection, &r.Actor,
			&r.AgentRunID, &r.Args, &r.Status, &r.Detail, &r.ExitCode, &r.DurationMS,
			&r.OutputBytes, &r.Truncated, &r.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, r)
	}
	return items, rows.Err()
}
