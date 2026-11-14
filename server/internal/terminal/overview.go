package terminal

import (
	"context"
	"fmt"
	"time"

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

// WindowsOn is the terminal windows on one device that started since the given time, newest first,
// as far as user may see them: an administrator all of them, anyone else those they asked for or
// approved (the rule of the windows list).
func (m *Module) WindowsOn(ctx context.Context, user auth.User, deviceID int64, since time.Time, limit int) ([]Window, error) {
	var only int64
	if !user.Can("admin") {
		only = user.ID
	}
	rows, err := m.pool.Query(ctx, `SELECT `+windowColumns+` FROM terminal_windows w
		WHERE w.device_id = $1 AND w.starts_at >= $2 AND ($3::bigint = 0 OR w.user_id = $3 OR w.approved_by_id = $3)
		ORDER BY w.starts_at DESC, w.request_id DESC LIMIT $4`, deviceID, since, only, limit)
	if err != nil {
		return nil, fmt.Errorf("list device terminal windows: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Window, error) { return scanWindow(row) })
	if err != nil {
		return nil, fmt.Errorf("list device terminal windows: %w", err)
	}
	return items, nil
}
