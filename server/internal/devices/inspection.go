package devices

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
)

// InspectionTarget is the small snapshot shared by the picker and job planning.
type InspectionTarget struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

const inspectionTargetColumns = `id, name, CASE WHEN ` + onlineSQL + ` THEN 'online' ELSE 'offline' END`

type targetReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func inspectionTargetPage(ctx context.Context, q targetReader, after int64, limit int, search string) ([]InspectionTarget, error) {
	query := `SELECT ` + inspectionTargetColumns + ` FROM devices WHERE id > $2`
	args := []any{edgeproto.OfflineAfter.Seconds(), after, limit}
	if search != "" {
		id, err := strconv.ParseInt(search, 10, 64)
		if err != nil {
			id = 0
		}
		query += ` AND (id = $4 OR strpos(lower(name), lower($5)) > 0)`
		args = append(args, id, search)
	}
	rows, err := q.Query(ctx, query+` ORDER BY id LIMIT $3`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[InspectionTarget])
}

func (m *Module) listInspectionTargets(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	limit, ok := httpapi.PositiveInt(q.Get("limit"), 100)
	var after int64
	var err error
	if raw := q.Get("after"); raw != "" {
		after, err = strconv.ParseInt(raw, 10, 64)
	}
	if !ok || limit > 500 || err != nil || after < 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.invalid_page", "after 须为非负整数，limit 须为 1 到 500")
		return
	}
	items, err := inspectionTargetPage(r.Context(), m.store.pool, after, limit+1, strings.TrimSpace(q.Get("q")))
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	var next *int64
	if len(items) > limit {
		items = items[:limit]
		next = &items[limit-1].ID
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_after": next})
}

// InspectionTargets returns the requested IDs still enrolled, or a stable snapshot
// of all devices when ids is empty. Never fetch agent facts or console health here.
func (m *Module) InspectionTargets(ctx context.Context, ids []int64) ([]InspectionTarget, error) {
	if len(ids) != 0 {
		rows, err := m.store.pool.Query(ctx, `SELECT `+inspectionTargetColumns+` FROM devices WHERE id = ANY($2) ORDER BY id`,
			edgeproto.OfflineAfter.Seconds(), ids)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[InspectionTarget])
	}
	const pageSize = 512
	var targets []InspectionTarget
	err := pgx.BeginTxFunc(ctx, m.store.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var after int64
		for {
			page, err := inspectionTargetPage(ctx, tx, after, pageSize, "")
			if err != nil {
				return err
			}
			targets = append(targets, page...)
			if len(page) < pageSize {
				return nil
			}
			after = page[len(page)-1].ID
		}
	})
	return targets, err
}

// InspectionDevice refreshes just this job's identity and connectivity at execution time.
func (m *Module) InspectionDevice(ctx context.Context, id int64) (Device, error) {
	var d Device
	err := m.store.pool.QueryRow(ctx, `SELECT `+inspectionTargetColumns+` FROM devices WHERE id = $2`,
		edgeproto.OfflineAfter.Seconds(), id).Scan(&d.ID, &d.Name, &d.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, err
	}
	return d, nil
}
