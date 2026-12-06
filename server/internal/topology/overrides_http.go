package topology

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Manual corrections of the component map and saved canvas layouts.
//
//	GET    /api/v1/topology/overrides          -> {"items": [mapOverride]}
//	POST   /api/v1/topology/overrides          {component_key, action, value} -> mapOverride (upsert by key and action)
//	DELETE /api/v1/topology/overrides/{id}
//	GET    /api/v1/topology/layouts/{scope}    -> mapLayout ({"positions": {}} when none is saved)
//	PUT    /api/v1/topology/layouts/{scope}    {positions} -> mapLayout
//	DELETE /api/v1/topology/layouts/{scope}

// mapLayout is a saved canvas: where each component (by key) sits.
type mapLayout struct {
	Scope     string                 `json:"scope"`
	Positions map[string]layoutPoint `json:"positions"`
	UpdatedAt *time.Time             `json:"updated_at,omitempty"`
}

type layoutRequest struct {
	Positions map[string]layoutPoint `json:"positions"`
}

func (m *Module) listOverridesHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := m.store.overrides(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) saveOverrideHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body overrideRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	saved, err := m.store.saveOverride(r.Context(), user.Username, body)
	if bad := (*overrideError)(nil); errors.As(err, &bad) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, bad.code, bad.message)
		return
	} else if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) deleteOverrideHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := m.store.deleteOverride(r.Context(), user.Username, id); errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.override_not_found", "修正不存在，可能已被删除")
		return
	} else if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// layoutScope reads and checks the {scope} path value.
func layoutScope(w http.ResponseWriter, r *http.Request) (string, bool) {
	scope := r.PathValue("scope")
	if !validLayoutScope(scope) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_layout_scope", "布局范围不正确")
		return "", false
	}
	return scope, true
}

func (m *Module) getLayoutHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	scope, ok := layoutScope(w, r)
	if !ok {
		return
	}
	layout, err := m.store.layout(r.Context(), scope)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, layout)
}

func (m *Module) putLayoutHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	scope, ok := layoutScope(w, r)
	if !ok {
		return
	}
	var body layoutRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if bad := checkLayout(body.Positions); bad != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, bad.code, bad.message)
		return
	}
	layout, err := m.store.saveLayout(r.Context(), user.Username, scope, body.Positions)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, layout)
}

func (m *Module) deleteLayoutHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	scope, ok := layoutScope(w, r)
	if !ok {
		return
	}
	if err := m.store.deleteLayout(r.Context(), scope); err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *store) overrides(ctx context.Context) ([]mapOverride, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, component_key, action, value, coalesce(created_by, ''), created_at
		FROM topology_overrides ORDER BY id`)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (mapOverride, error) {
		var o mapOverride
		err := row.Scan(&o.ID, &o.ComponentKey, &o.Action, &o.Value, &o.CreatedBy, &o.CreatedAt)
		return o, err
	})
	if items == nil {
		items = []mapOverride{}
	}
	return items, err
}

// saveOverride checks the request against the stored merges and inserts it, replacing the
// override of the same component and action. The table lock keeps two merges from forming a cycle.
func (s *store) saveOverride(ctx context.Context, actor string, req overrideRequest) (mapOverride, error) {
	var saved mapOverride
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `LOCK TABLE topology_overrides IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		merges := map[string]string{}
		rows, err := tx.Query(ctx, `SELECT component_key, value FROM topology_overrides WHERE action = $1`, OverrideMergeInto)
		if err != nil {
			return err
		}
		for rows.Next() {
			var from, to string
			if err := rows.Scan(&from, &to); err != nil {
				rows.Close()
				return err
			}
			merges[from] = to
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		req, bad := normalizeOverride(req, merges)
		if bad != nil {
			return bad
		}
		saved = mapOverride{ComponentKey: req.ComponentKey, Action: req.Action, Value: req.Value, CreatedBy: actor}
		if err := tx.QueryRow(ctx, `INSERT INTO topology_overrides (component_key, action, value, created_by) VALUES ($1, $2, $3, $4)
			ON CONFLICT (component_key, action) DO UPDATE SET value = EXCLUDED.value, created_by = EXCLUDED.created_by, created_at = now()
			RETURNING id, created_at`, req.ComponentKey, req.Action, req.Value, actor).Scan(&saved.ID, &saved.CreatedAt); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, actor, "topology.override.save",
			fmt.Sprintf("topology_override/%d %s %s %s", saved.ID, req.ComponentKey, req.Action, req.Value))
	})
	return saved, err
}

func (s *store) deleteOverride(ctx context.Context, actor string, id int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var key, action string
		err := tx.QueryRow(ctx, `DELETE FROM topology_overrides WHERE id = $1 RETURNING component_key, action`, id).Scan(&key, &action)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, actor, "topology.override.delete", fmt.Sprintf("topology_override/%d %s %s", id, key, action))
	})
}

func (s *store) layout(ctx context.Context, scope string) (mapLayout, error) {
	layout := mapLayout{Scope: scope}
	var updated time.Time
	err := s.pool.QueryRow(ctx, `SELECT positions, updated_at FROM topology_layouts WHERE scope = $1`, scope).
		Scan(&layout.Positions, &updated)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		layout.Positions = map[string]layoutPoint{}
		return layout, nil
	case err != nil:
		return layout, err
	}
	layout.UpdatedAt = &updated
	if layout.Positions == nil {
		layout.Positions = map[string]layoutPoint{}
	}
	return layout, nil
}

func (s *store) saveLayout(ctx context.Context, actor, scope string, positions map[string]layoutPoint) (mapLayout, error) {
	layout := mapLayout{Scope: scope, Positions: positions}
	var updated time.Time
	err := s.pool.QueryRow(ctx, `INSERT INTO topology_layouts (scope, positions, updated_by) VALUES ($1, $2, $3)
		ON CONFLICT (scope) DO UPDATE SET positions = EXCLUDED.positions, updated_by = EXCLUDED.updated_by, updated_at = now()
		RETURNING updated_at`, scope, positions, actor).Scan(&updated)
	layout.UpdatedAt = &updated
	return layout, err
}

func (s *store) deleteLayout(ctx context.Context, scope string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM topology_layouts WHERE scope = $1`, scope)
	return err
}
