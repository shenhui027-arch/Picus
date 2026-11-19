package skills

import (
	"context"
	"time"

	"picus/internal/auth"
)

type state struct {
	Enabled    bool
	Uses       int64
	LastUsedAt *time.Time
}

// states reads every row; a skill without one is enabled and unused.
func (m *Module) states(ctx context.Context) (map[string]state, error) {
	rows, err := m.pool.Query(ctx, `SELECT name, enabled, uses, last_used_at FROM skill_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := make(map[string]state)
	for rows.Next() {
		var name string
		var s state
		if err := rows.Scan(&name, &s.Enabled, &s.Uses, &s.LastUsedAt); err != nil {
			return nil, err
		}
		states[name] = s
	}
	return states, rows.Err()
}

func stateOf(states map[string]state, name string) state {
	if s, ok := states[name]; ok {
		return s
	}
	return state{Enabled: true}
}

// countUse records one load. Bookkeeping failures never cost the model the skill.
func (m *Module) countUse(ctx context.Context, name string) {
	if _, err := m.pool.Exec(ctx, `
		INSERT INTO skill_state (name, uses, last_used_at) VALUES ($1, 1, now())
		ON CONFLICT (name) DO UPDATE SET uses = skill_state.uses + 1, last_used_at = now()`, name); err != nil {
		m.log.Warn("count skill use", "skill", name, "error", err)
	}
}

func upsertEnabled(ctx context.Context, db auth.Execer, name string, enabled bool) error {
	_, err := db.Exec(ctx, `
		INSERT INTO skill_state (name, enabled) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET enabled = EXCLUDED.enabled`, name, enabled)
	return err
}

func renameState(ctx context.Context, db auth.Execer, oldName, newName string) error {
	if err := deleteState(ctx, db, newName); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `UPDATE skill_state SET name = $2 WHERE name = $1`, oldName, newName); err != nil {
		return err
	}
	_, err := db.Exec(ctx, `UPDATE skill_tool_state SET skill = $2 WHERE skill = $1 AND source = 'user'`, oldName, newName)
	return err
}

func deleteState(ctx context.Context, db auth.Execer, name string) error {
	if _, err := db.Exec(ctx, `DELETE FROM skill_state WHERE name = $1`, name); err != nil {
		return err
	}
	_, err := db.Exec(ctx, `DELETE FROM skill_tool_state WHERE skill = $1 AND source = 'user'`, name)
	return err
}
