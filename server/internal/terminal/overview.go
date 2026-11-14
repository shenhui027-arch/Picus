package terminal

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

func (m *Module) OpenWindows(ctx context.Context, user auth.User) ([]Window, error) {
	rows, err := m.pool.Query(ctx, `SELECT `+windowColumns+` FROM terminal_windows w
		WHERE w.user_id = $1 AND `+windowActive+` ORDER BY w.starts_at DESC, w.request_id DESC`, user.ID)
	if err != nil {
		return nil, fmt.Errorf("list open terminal windows: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Window, error) { return scanWindow(row) })
	if err != nil {
		return nil, fmt.Errorf("list open terminal windows: %w", err)
	}
	if items == nil {
		items = []Window{}
	}
	return items, nil
}
