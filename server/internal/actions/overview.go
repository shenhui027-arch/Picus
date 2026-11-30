package actions

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

func (m *Module) Awaiting(ctx context.Context, user auth.User, limit int) (items []Request, total int, err error) {
	if !user.Can("operator") {
		return []Request{}, 0, nil
	}
	f := listFilter{canDecide: true, canManage: user.Can("admin"), selfApproval: m.selfApproval}
	where := f.where("todo")
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM approval_requests WHERE `+where,
		user.Username, user.ID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count awaiting requests: %w", err)
	}
	if limit == 0 {
		return nil, total, nil
	}
	items, err = m.overviewRequests(ctx, `SELECT `+approvalColumns(false)+` FROM approval_requests WHERE `+where+
		` ORDER BY created_at, id LIMIT $3`, user.Username, user.ID, limit)
	return items, total, err
}

func (m *Module) Turned(ctx context.Context, user auth.User, since time.Time, limit int) ([]Request, error) {
	// Zero lets callers group the window before applying per-kind limits.
	return m.overviewRequests(ctx, `SELECT `+approvalColumns(false)+` FROM approval_requests
		WHERE (requested_by_id = $1 OR requested_by = $2)
		AND ($5::boolean OR source <> 'managed')
		AND ((status = 'rejected' AND decided_at >= $3)
		  OR (status = 'expired' AND COALESCE(finished_at, expires_at) >= $3))
		ORDER BY CASE WHEN status = 'rejected' THEN decided_at ELSE COALESCE(finished_at, expires_at) END DESC, id DESC
		LIMIT NULLIF($4, 0)`, user.ID, user.Username, since, limit, user.Can("admin"))
}

const recentApprovalActivity = ` FROM approval_requests WHERE (
	(source = 'managed' AND decided_at >= $1) OR
	(source <> 'managed' AND status IN ('succeeded', 'failed', 'unknown') AND finished_at >= $1 AND action <> 'terminal.open'))`

const recentApprovalOrder = ` ORDER BY CASE WHEN source = 'managed' THEN decided_at ELSE finished_at END DESC, id DESC LIMIT $2`

// Executed lists finished actions and managed delivery decisions for the recent changes feed.
func (m *Module) Executed(ctx context.Context, since time.Time, limit int) ([]Request, error) {
	return m.overviewRequests(ctx, `SELECT `+approvalColumns(false)+recentApprovalActivity+recentApprovalOrder, since, limit)
}

func (m *Module) overviewRequests(ctx context.Context, sql string, args ...any) ([]Request, error) {
	rows, err := m.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list overview requests: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanApproval)
	if err != nil {
		return nil, fmt.Errorf("list overview requests: %w", err)
	}
	if items == nil {
		items = []Request{}
	}
	return items, nil
}

// ExecutedOn is Executed for one device.
func (m *Module) ExecutedOn(ctx context.Context, deviceID int64, since time.Time, limit int) ([]Request, error) {
	return m.overviewRequests(ctx, `SELECT `+approvalColumns(false)+recentApprovalActivity+` AND device_id = $3`+recentApprovalOrder,
		since, limit, deviceID)
}
