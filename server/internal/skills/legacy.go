package skills

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ExportLegacy moves the skills an earlier version kept in the database into the write directory
// and drops their table. Without the table there is nothing to do. Call it after the first Reload.
func (m *Module) ExportLegacy(ctx context.Context) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	var exists bool
	if err := m.pool.QueryRow(ctx, `SELECT to_regclass('public.skills') IS NOT NULL`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return nil
	}

	rows, err := m.pool.Query(ctx, `
		SELECT id, name, description, category, instructions, tools, builtin, enabled, uses, last_used_at
		FROM public.skills ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type oldSkill struct {
		id                          int64
		name, description, category string
		instructions                string
		tools                       []string
		builtin                     bool
		state
	}
	var old []oldSkill
	for rows.Next() {
		var s oldSkill
		if err := rows.Scan(&s.id, &s.name, &s.description, &s.category, &s.instructions, &s.tools,
			&s.builtin, &s.Enabled, &s.Uses, &s.LastUsedAt); err != nil {
			return err
		}
		old = append(old, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	dir := m.writeDir()
	c := m.snapshot()
	names := slices.Sorted(maps.Keys(c.skills))
	used := make(map[string]bool)
	var retained []struct {
		name string
		state
	}
	exported := 0
	for _, s := range old {
		var name string
		if s.builtin {
			for _, candidate := range names {
				if slices.Contains(c.skills[candidate].Meta.titles(), s.name) {
					name = candidate
					break
				}
			}
			if name == "" {
				continue
			}
		} else {
			if dir == "" {
				return errNoUserDir
			}
			name = legacyName(s.name)
			if name == "" || used[name] {
				name = fmt.Sprintf("skill-%d", s.id)
				base := name
				for n := 2; used[name]; n++ {
					name = fmt.Sprintf("%s-%d", base, n)
				}
			}
			used[name] = true
			meta := Meta{
				Name: name, Description: s.description, Metadata: make(map[string]string),
			}
			if s.name != "" {
				meta.Metadata[metaTitle] = s.name
			}
			if s.category != "" {
				meta.Metadata[metaCategory] = s.category
			}
			if tools := strings.Join(s.tools, " "); tools != "" {
				meta.Metadata[metaTools] = tools
			}
			wrote, err := m.exportLegacySkill(dir, meta, s.instructions)
			if err != nil {
				return fmt.Errorf("export legacy skill %d: %w", s.id, err)
			}
			if wrote {
				exported++
			}
		}
		retained = append(retained, struct {
			name string
			state
		}{name, s.state})
	}

	if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		for _, s := range retained {
			if _, err := tx.Exec(ctx, `
				INSERT INTO skill_state (name, enabled, uses, last_used_at) VALUES ($1, $2, $3, $4)
				ON CONFLICT (name) DO NOTHING`, s.name, s.Enabled, s.Uses, s.LastUsedAt); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DROP TABLE public.skills`)
		return err
	}); err != nil {
		return err
	}
	m.log.Info("exported legacy skills", "exported", exported, "states", len(retained))
	return m.reload()
}

func (m *Module) exportLegacySkill(dir string, meta Meta, instructions string) (bool, error) {
	info, err := os.Stat(filepath.Join(dir, meta.Name))
	if err == nil {
		if !info.IsDir() {
			return false, errNameTaken
		}
		return false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	staged, err := stageSkill(dir, renderSkill(meta, instructions))
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(staged)
	if err := m.place(staged, meta.Name, false); err != nil {
		return false, err
	}
	return true, nil
}

func legacyName(name string) string {
	var out strings.Builder
	var separator bool
	for _, r := range name {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if separator {
				out.WriteByte('-')
				separator = false
			}
			out.WriteRune(r)
			if out.Len() >= maxName {
				break
			}
		} else {
			separator = out.Len() != 0
		}
	}
	slug := out.String()
	return strings.TrimRight(slug[:min(len(slug), maxName)], "-")
}
