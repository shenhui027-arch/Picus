package hostsec

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/hostrules"
	"picus/internal/httpapi"
	"picus/internal/topology"
	"picus/internal/topology/discover"
)

// Register adds the host security routes.
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/host-security/rules", "viewer", m.listRules)
	r.Handle("PUT /api/v1/host-security/rules", "operator", m.putRules)
	r.Handle("POST /api/v1/host-security/rules/reset", "operator", m.resetRules)
	r.Handle("GET /api/v1/host-security/tasks", "viewer", m.listTasks)
	r.Handle("POST /api/v1/host-security/tasks", "operator", m.saveTask)
	r.Handle("PUT /api/v1/host-security/tasks/{id}", "operator", m.saveTask)
	r.Handle("DELETE /api/v1/host-security/tasks/{id}", "operator", m.deleteTask)
	r.Handle("POST /api/v1/host-security/tasks/{id}/run", "operator", m.runTask)
	r.Handle("GET /api/v1/host-security/runs", "viewer", m.listRuns)
	r.Handle("GET /api/v1/host-security/runs/{id}", "viewer", m.runDetail)
	r.Handle("POST /api/v1/host-security/scans", "operator", m.scanNow)
	r.Handle("GET /api/v1/host-security/overview", "viewer", m.overview)
	r.Handle("GET /api/v1/host-security/findings", "viewer", m.listFindings)
	r.Handle("GET /api/v1/host-security/findings/{id}", "viewer", m.findingDetail)
	r.Handle("POST /api/v1/host-security/findings/{id}/accept", "operator", func(w http.ResponseWriter, r *http.Request, user auth.User) {
		m.closeFinding(w, r, user, "accepted", "host_security.accept")
	})
	r.Handle("POST /api/v1/host-security/findings/{id}/ignore", "operator", func(w http.ResponseWriter, r *http.Request, user auth.User) {
		m.closeFinding(w, r, user, "ignored", "host_security.ignore")
	})
	r.Handle("POST /api/v1/host-security/findings/{id}/reopen", "operator", m.reopenFinding)
	r.Handle("POST /api/v1/host-security/findings/{id}/recheck", "operator", m.recheckFinding)
	r.Handle("GET /api/v1/host-security/devices/{id}", "viewer", m.deviceDetail)
	r.Handle("GET /api/v1/host-security/devices/{id}/baseline", "viewer", m.listBaseline)
	r.Handle("DELETE /api/v1/host-security/baseline/{id}", "operator", m.deleteBaseline)
}

func (m *Module) listRules(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := m.rules(r.Context())
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"enabled": m.opts.Config.Enabled, "items": items})
}

func (m *Module) putRules(w http.ResponseWriter, r *http.Request, user auth.User) {
	var in struct {
		IDs     []string `json:"ids"`
		Enabled *bool    `json:"enabled"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	if in.Enabled == nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_rule", "请指定规则的启停状态")
		return
	}
	for _, id := range in.IDs {
		rule, ok := hostrules.Lookup(id)
		if !ok || rule.CoveredBy != "" {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_rule", "规则不存在或由告警规则覆盖")
			return
		}
		if *in.Enabled && rule.SiteDisabled {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.site_disabled", "现场目录已停用该检查，不能在界面开启")
			return
		}
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO host_security_rules (rule_id, enabled, updated_by)
			SELECT DISTINCT rule_id, $2::boolean, $3::text FROM unnest($1::text[]) AS ids(rule_id) ORDER BY rule_id
			ON CONFLICT (rule_id) DO UPDATE SET enabled = EXCLUDED.enabled, updated_by = EXCLUDED.updated_by,
			updated_at = now()`, in.IDs, *in.Enabled, user.Username); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "host_security.rules", "host_security_rule:"+strings.Join(in.IDs, ","))
	})
	if err != nil {
		m.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) resetRules(w http.ResponseWriter, r *http.Request, user auth.User) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	if len(in.IDs) == 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_rule", "请指定要恢复默认的规则")
		return
	}
	for _, id := range in.IDs {
		rule, ok := hostrules.Lookup(id)
		if !ok || rule.CoveredBy != "" {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_rule", "规则不存在或由告警规则覆盖")
			return
		}
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM host_security_rules WHERE rule_id = ANY($1::text[])`, in.IDs); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "host_security.rules_reset", "host_security_rule:"+strings.Join(in.IDs, ","))
	})
	if err != nil {
		m.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) listTasks(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := m.tasks(r.Context(), m.pool, 0)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) saveTask(w http.ResponseWriter, r *http.Request, user auth.User) {
	var id int64
	if r.Method == http.MethodPut {
		var ok bool
		id, ok = pathID(w, r)
		if !ok {
			return
		}
	}
	var in struct {
		Name     string   `json:"name"`
		Enabled  bool     `json:"enabled"`
		Interval int      `json:"interval_minutes"`
		Devices  []int64  `json:"device_ids"`
		Rules    []string `json:"rule_ids"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if size := utf8.RuneCountInString(in.Name); size < 1 || size > 100 ||
		(in.Interval != 0 && (in.Interval < 5 || in.Interval > 10080)) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_task", "任务名称须为 1 至 100 个字符，周期须为 0 或 5 至 10080 分钟")
		return
	}

	ctx := r.Context()
	var item task
	status, action := http.StatusCreated, "host_security.task_create"
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := validateScope(ctx, tx, in.Devices, in.Rules); err != nil {
			return err
		}
		if id == 0 {
			err := tx.QueryRow(ctx, `INSERT INTO host_security_tasks
				(name, enabled, interval_minutes, device_ids, rule_ids, next_run_at, created_by)
				VALUES ($1, $2, $3, COALESCE($4::bigint[], '{}'), COALESCE($5::text[], '{}'),
					CASE WHEN $2 AND $3 > 0 THEN now() + make_interval(mins => $3) END, $6)
				RETURNING id`, in.Name, in.Enabled, in.Interval, in.Devices, in.Rules, user.Username).Scan(&id)
			if err != nil {
				return err
			}
		} else {
			status, action = http.StatusOK, "host_security.task_update"
			tag, err := tx.Exec(ctx, `UPDATE host_security_tasks SET name = $2, enabled = $3,
				interval_minutes = $4, device_ids = COALESCE($5::bigint[], '{}'), rule_ids = COALESCE($6::text[], '{}'),
				next_run_at = CASE
					WHEN NOT $3 OR $4 = 0 THEN NULL
					WHEN enabled AND interval_minutes = $4 AND next_run_at IS NOT NULL THEN next_run_at
					ELSE now() + make_interval(mins => $4)
				END, updated_at = now() WHERE id = $1`,
				id, in.Name, in.Enabled, in.Interval, in.Devices, in.Rules)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return pgx.ErrNoRows
			}
		}
		if err := auth.AuditIn(ctx, tx, user.Username, action, fmt.Sprintf("host_security_task:%d", id)); err != nil {
			return err
		}
		items, err := m.tasks(ctx, tx, id)
		if err != nil {
			return err
		}
		item = items[0]
		return nil
	})
	if errors.Is(err, errBadScope) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_task", "任务范围包含不存在的设备或规则")
		return
	}
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, status, item)
}

func validateScope(ctx context.Context, tx pgx.Tx, deviceIDs []int64, ruleIDs []string) error {
	for _, id := range ruleIDs {
		if _, ok := hostrules.Lookup(id); !ok {
			return errBadScope
		}
	}
	if len(deviceIDs) > 0 {
		var valid bool
		err := tx.QueryRow(ctx, `SELECT NOT EXISTS (
			SELECT 1 FROM unnest($1::bigint[]) AS requested(id)
			LEFT JOIN devices ON devices.id = requested.id WHERE devices.id IS NULL
		)`, deviceIDs).Scan(&valid)
		if err != nil {
			return err
		}
		if !valid {
			return errBadScope
		}
	}
	return nil
}

func (m *Module) deleteTask(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM host_security_tasks WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return auth.AuditIn(ctx, tx, user.Username, "host_security.task_delete", fmt.Sprintf("host_security_task:%d", id))
	})
	if err != nil {
		m.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) runTask(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if !m.opts.Config.Enabled {
		m.fail(w, r, errDisabled)
		return
	}
	ctx := r.Context()
	var runID int64
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var name string
		var devices []int64
		var rules []string
		if err := tx.QueryRow(ctx, `SELECT name, device_ids, rule_ids FROM host_security_tasks WHERE id = $1 FOR UPDATE`,
			id).Scan(&name, &devices, &rules); err != nil {
			return err
		}
		var ok bool
		var err error
		runID, ok, err = m.createRun(ctx, tx, &id, name, "manual", user.Username, devices, rules)
		if err != nil {
			return err
		}
		if !ok {
			return errRunning
		}
		return auth.AuditIn(ctx, tx, user.Username, "host_security.task_run", fmt.Sprintf("host_security_task:%d", id))
	})
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusAccepted, map[string]int64{"run_id": runID})
}

func (m *Module) listRuns(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	var taskID int64
	limit := 20
	if q.Has("task_id") {
		var err error
		taskID, err = strconv.ParseInt(q.Get("task_id"), 10, 64)
		if err != nil || taskID <= 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "task_id 必须是正整数")
			return
		}
	}
	if q.Has("limit") {
		var err error
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > 100 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "limit 必须是 1 到 100 的整数")
			return
		}
	}
	items, err := m.runs(r.Context(), taskID, limit)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) runDetail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	item, err := m.runDetails(r.Context(), id)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, item)
}

func (m *Module) scanNow(w http.ResponseWriter, r *http.Request, user auth.User) {
	if !m.opts.Config.Enabled {
		m.fail(w, r, errDisabled)
		return
	}
	var in struct {
		Devices []int64  `json:"device_ids"`
		Rules   []string `json:"rule_ids"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	var runID int64
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := validateScope(ctx, tx, in.Devices, in.Rules); err != nil {
			return err
		}
		var err error
		runID, _, err = m.createRun(ctx, tx, nil, "", "manual", user.Username, in.Devices, in.Rules)
		if err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "host_security.scan", fmt.Sprintf("host_security_run:%d", runID))
	})
	if errors.Is(err, errBadScope) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "扫描范围包含不存在的设备或规则")
		return
	}
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusAccepted, map[string]int64{"run_id": runID})
}

func (m *Module) overview(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx := r.Context()
	list, err := m.devs.Devices(ctx)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	items, total, err := m.deviceOverviews(ctx, list)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	overrides, err := m.ruleOverrides(ctx, m.pool)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	rules := hostrules.All()
	var enabled, covered int
	for _, rule := range rules {
		if rule.CoveredBy != "" {
			covered++
			continue
		}
		if ruleEnabled(rule, overrides[rule.ID]) {
			enabled++
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled": m.opts.Config.Enabled, "open": total, "devices": items,
		"rules": map[string]int{"total": len(rules), "enabled": enabled, "covered": covered},
	})
}

func (m *Module) listFindings(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	in := findingQuery{status: "open", level: q.Get("level"), category: q.Get("category"),
		rule: q.Get("rule"), q: q.Get("q"), limit: 50}
	if q.Has("device_id") {
		id, err := strconv.ParseInt(q.Get("device_id"), 10, 64)
		if err != nil || id <= 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "device_id 必须是正整数")
			return
		}
		in.deviceID = id
	}
	if q.Has("status") {
		in.status = q.Get("status")
	}
	switch in.status {
	case "open", "accepted", "ignored", "fixed", "all":
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "无效的隐患状态")
		return
	}
	if q.Has("level") && !slices.Contains(hostrules.LevelOrder, in.level) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "无效的隐患级别")
		return
	}
	if q.Has("category") && !slices.Contains(hostrules.Categories, in.category) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "无效的规则类别")
		return
	}
	if _, ok := hostrules.Lookup(in.rule); q.Has("rule") && !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "无效的规则")
		return
	}
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > 500 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "limit 必须是 1 到 500 的整数")
			return
		}
		in.limit = n
	}
	if q.Has("offset") {
		n, err := strconv.Atoi(q.Get("offset"))
		if err != nil || n < 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "offset 必须是非负整数")
			return
		}
		in.offset = n
	}
	items, total, counts, err := m.findings(r.Context(), in)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"total": total, "items": items, "counts": counts})
}

func (m *Module) findingDetail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var detail findingDetails
	if err := m.pool.QueryRow(r.Context(), findingDetailSQL, id).Scan(&detail); err != nil {
		m.fail(w, r, err)
		return
	}
	m.writeFinding(w, r, detail)
}

func (m *Module) writeFinding(w http.ResponseWriter, r *http.Request, detail findingDetails) {
	rule, _ := hostrules.Lookup(detail.RuleID)
	detail.Category = rule.Category
	if m.topo != nil {
		ref := topology.NodeRef{Kind: string(discover.KindHost), Key: discover.DeviceKey(detail.DeviceID)}
		if nodes, err := m.topo.ResolveNodes(r.Context(), []topology.NodeRef{ref}); err == nil {
			if nodeID, ok := nodes[ref]; ok {
				detail.TopologyNodeID = &nodeID
			}
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, detail)
}

func (m *Module) closeFinding(w http.ResponseWriter, r *http.Request, user auth.User, status, action string) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Note string `json:"note"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	if utf8.RuneCountInString(in.Note) > 500 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "备注不能超过 500 个字符")
		return
	}
	ctx := r.Context()
	var f findingDetails
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var deviceID int64
		if err := tx.QueryRow(ctx, `SELECT device_id FROM host_security_findings WHERE id = $1`, id).Scan(&deviceID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, lockDeviceSQL, strconv.FormatInt(deviceID, 10)); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, findingDetailSQL+` FOR UPDATE OF f`, id).Scan(&f); err != nil {
			return err
		}
		if f.Status != "open" {
			return errNotOpen
		}
		fingerprint := f.Fingerprint
		if status == "ignored" {
			fingerprint = ""
		}
		if _, err := tx.Exec(ctx, `INSERT INTO host_security_baseline
			(device_id, rule_id, item_key, fingerprint, summary, source, accepted_by, note)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (device_id, rule_id, item_key) DO UPDATE
			SET fingerprint = EXCLUDED.fingerprint, summary = EXCLUDED.summary, source = EXCLUDED.source,
				accepted_by = EXCLUDED.accepted_by, note = EXCLUDED.note`,
			f.DeviceID, f.RuleID, f.ItemKey, fingerprint, f.Summary, status, user.Username, in.Note); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE host_security_findings SET status = $2, closed_at = statement_timestamp(),
			closed_by = $3, note = $4 WHERE id = $1`, id, status, user.Username, in.Note); err != nil {
			return err
		}
		if rule, ok := hostrules.Lookup(f.RuleID); ok {
			if err := m.syncIncident(ctx, tx, devices.Device{ID: f.DeviceID, Name: f.DeviceName}, rule); err != nil {
				return err
			}
		}
		if err := auth.AuditIn(ctx, tx, user.Username, action, fmt.Sprintf("host_security_finding:%d", id)); err != nil {
			return err
		}
		return tx.QueryRow(ctx, findingDetailSQL, id).Scan(&f)
	})
	if err != nil {
		m.fail(w, r, err)
		return
	}
	m.writeFinding(w, r, f)
}

func (m *Module) reopenFinding(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var f findingDetails
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var deviceID int64
		if err := tx.QueryRow(ctx, `SELECT device_id FROM host_security_findings WHERE id = $1`, id).Scan(&deviceID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, lockDeviceSQL, strconv.FormatInt(deviceID, 10)); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, findingDetailSQL+` FOR UPDATE OF f`, id).Scan(&f); err != nil {
			return err
		}
		if f.Status != "accepted" && f.Status != "ignored" {
			return errNotClosed
		}
		var open bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM host_security_findings
			WHERE device_id = $1 AND rule_id = $2 AND item_key = $3 AND status = 'open')`,
			f.DeviceID, f.RuleID, f.ItemKey).Scan(&open); err != nil {
			return err
		}
		if open || f.Baseline == nil || f.Baseline.Source != f.Status ||
			(f.Status == "accepted" && f.Baseline.Fingerprint != f.Fingerprint) {
			return errNotClosed
		}
		if _, err := tx.Exec(ctx, `DELETE FROM host_security_baseline WHERE id = $1`, f.Baseline.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE host_security_findings f SET status = 'open', closed_at = NULL, closed_by = '', note = '',
			incident_id = (SELECT id FROM incidents WHERE id = f.incident_id AND status IN ('firing', 'acknowledged'))
			WHERE f.id = $1`, id); err != nil {
			return err
		}
		if rule, ok := hostrules.Lookup(f.RuleID); ok {
			if err := m.syncIncident(ctx, tx, devices.Device{ID: f.DeviceID, Name: f.DeviceName}, rule); err != nil {
				return err
			}
		}
		if err := auth.AuditIn(ctx, tx, user.Username, "host_security.reopen", fmt.Sprintf("host_security_finding:%d", id)); err != nil {
			return err
		}
		return tx.QueryRow(ctx, findingDetailSQL, id).Scan(&f)
	})
	if err != nil {
		m.fail(w, r, err)
		return
	}
	m.writeFinding(w, r, f)
}

func (m *Module) recheckFinding(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if !m.opts.Config.Enabled {
		m.fail(w, r, errDisabled)
		return
	}
	ctx := r.Context()
	var deviceID int64
	var ruleID string
	if err := m.pool.QueryRow(ctx, `SELECT device_id, rule_id FROM host_security_findings WHERE id = $1`, id).
		Scan(&deviceID, &ruleID); err != nil {
		m.fail(w, r, err)
		return
	}
	d, err := m.device(ctx, deviceID)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	if d.Status != "online" {
		m.fail(w, r, errOffline)
		return
	}
	var runID int64
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		runID, _, err = m.createRun(ctx, tx, nil, "", "manual", user.Username, []int64{deviceID}, []string{ruleID})
		if err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "host_security.recheck", fmt.Sprintf("host_security_finding:%d", id))
	})
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusAccepted, map[string]int64{"run_id": runID})
}

func (m *Module) deviceDetail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	d, err := m.device(ctx, id)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	scan, rules, err := m.scanStatus(ctx, id)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, struct {
		deviceScan
		DeviceID   int64        `json:"device_id"`
		DeviceName string       `json:"device_name"`
		Rules      []ruleStatus `json:"rules"`
	}{scan, id, d.Name, rules})
}

func (m *Module) listBaseline(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	rule, ok := hostrules.Lookup(r.URL.Query().Get("rule"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "请指定有效的规则")
		return
	}
	ctx := r.Context()
	if _, err := m.device(ctx, id); err != nil {
		m.fail(w, r, err)
		return
	}
	items, err := m.baseline(ctx, id, rule.ID)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) deleteBaseline(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var deviceID int64
		if err := tx.QueryRow(ctx, `SELECT device_id FROM host_security_baseline WHERE id = $1`, id).Scan(&deviceID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, lockDeviceSQL, strconv.FormatInt(deviceID, 10)); err != nil {
			return err
		}
		var source, ruleID, itemKey, deviceName string
		if err := tx.QueryRow(ctx, `SELECT b.source, b.rule_id, b.item_key, d.name
			FROM host_security_baseline b JOIN devices d ON d.id = b.device_id WHERE b.id = $1 FOR UPDATE OF b`, id).
			Scan(&source, &ruleID, &itemKey, &deviceName); err != nil {
			return err
		}
		if source != "accepted" && source != "ignored" {
			return errNotAccepted
		}
		if _, err := tx.Exec(ctx, `DELETE FROM host_security_baseline WHERE id = $1`, id); err != nil {
			return err
		}
		// If this key has no open finding, reopen only the latest one whose status matches the baseline source.
		tag, err := tx.Exec(ctx, `UPDATE host_security_findings f SET status = 'open', closed_at = NULL, closed_by = '', note = '',
			incident_id = (SELECT id FROM incidents WHERE id = f.incident_id AND status IN ('firing', 'acknowledged'))
			WHERE f.id = (SELECT id FROM host_security_findings
				WHERE device_id = $1 AND rule_id = $2 AND item_key = $3 AND status = $4
				ORDER BY closed_at DESC NULLS LAST, id DESC LIMIT 1)
			AND NOT EXISTS (SELECT 1 FROM host_security_findings WHERE device_id = $1 AND rule_id = $2
				AND item_key = $3 AND status = 'open')`, deviceID, ruleID, itemKey, source)
		if err != nil {
			return err
		}
		if rule, ok := hostrules.Lookup(ruleID); ok && tag.RowsAffected() > 0 {
			if err := m.syncIncident(ctx, tx, devices.Device{ID: deviceID, Name: deviceName}, rule); err != nil {
				return err
			}
		}
		return auth.AuditIn(ctx, tx, user.Username, "host_security.baseline_delete", fmt.Sprintf("host_security_baseline:%d", id))
	})
	if err != nil {
		m.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) device(ctx context.Context, id int64) (devices.Device, error) {
	list, err := m.devs.Devices(ctx)
	if err != nil {
		return devices.Device{}, err
	}
	for _, d := range list {
		if d.ID == id {
			return d, nil
		}
	}
	return devices.Device{}, pgx.ErrNoRows
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return httpapi.PathID(w, r, "id", "host_security.not_found", "记录不存在")
}

var (
	errBadScope    = errors.New("scan scope contains an unknown device or rule")
	errDisabled    = errors.New("host security is disabled")
	errOffline     = errors.New("device is offline")
	errRunning     = errors.New("task already has an unfinished run")
	errNotOpen     = errors.New("finding is not open")
	errNotClosed   = errors.New("finding cannot be reopened")
	errNotAccepted = errors.New("baseline entry was not accepted or ignored")
)

func (m *Module) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "host_security.not_found", "记录不存在")
	case errors.Is(err, errDisabled):
		httpapi.WriteErrorCode(w, http.StatusConflict, "host_security.disabled", "主机安全扫描未启用")
	case errors.Is(err, errOffline):
		httpapi.WriteErrorCode(w, http.StatusConflict, "host_security.offline", "设备离线")
	case errors.Is(err, errRunning):
		httpapi.WriteErrorCode(w, http.StatusConflict, "host_security.running", "任务已有未完成的扫描")
	case errors.Is(err, errNotOpen):
		httpapi.WriteErrorCode(w, http.StatusConflict, "host_security.not_open", "隐患已处理")
	case errors.Is(err, errNotClosed):
		httpapi.WriteErrorCode(w, http.StatusConflict, "host_security.not_closed", "无法撤回此隐患的处理")
	case errors.Is(err, errNotAccepted):
		httpapi.WriteErrorCode(w, http.StatusConflict, "host_security.not_accepted", "只能撤回人工处理的基线项")
	default:
		httpapi.Fail(m.log, w, r, err)
	}
}
