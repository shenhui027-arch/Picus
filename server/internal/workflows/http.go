package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
)

// Routes. Reading needs viewer; creating, saving and running by hand need operator; turning a
// trigger on or off, saving a workflow whose trigger is on, and deleting need admin.
//
//	GET    /api/v1/workflows                          {"items": [Workflow], "total"}
//	POST   /api/v1/workflows                          {name, description, definition} -> 201 Workflow (with definition)
//	GET    /api/v1/workflows/catalog                  {"tools": [{name, description, schema}], "actions": [actioncatalog.Action], "channels": [notify.ChannelRef]}
//	GET    /api/v1/workflows/{id}                     Workflow with definition
//	PUT    /api/v1/workflows/{id}                     {name, description, definition} -> Workflow; a changed definition makes a new version
//	DELETE /api/v1/workflows/{id}                     204
//	POST   /api/v1/workflows/{id}/enabled             {enabled} -> Workflow
//	GET    /api/v1/workflows/{id}/versions            {"items": [Version], "total"} newest first
//	GET    /api/v1/workflows/{id}/versions/{version}  Version with definition
//	GET    /api/v1/workflows/{id}/runs                ?limit (default 20, max 100) &offset -> {"items": [Run], "total"} newest first
//	POST   /api/v1/workflows/{id}/runs                {inputs: {name: value}, incident_id} -> 201 Run
//	GET    /api/v1/workflows/{id}/runs/{run}          Run with definition and steps
//
// Error codes (httpapi.WriteErrorCode / WriteErrorParams):
//
//	workflows.not_found (404), workflows.run_not_found (404), workflows.version_not_found (404),
//	workflows.name_required (400), workflows.name_too_long (400, over 80 characters),
//	workflows.invalid (400, params {"issues": [Issue]}),
//	workflows.enabled_needs_admin (403: an operator saving a workflow whose trigger is on),
//	workflows.manual_trigger (400: enabling a workflow whose trigger is manual),
//	workflows.concurrency_limit (409), workflows.input_required (400, params {"name"}),
//	workflows.incident_not_found (400), workflows.builtin_delete (400: built-in examples stay)
func (m *Module) Register(r *httpapi.Router) {
	const base = "/api/v1/workflows"
	r.Handle("GET "+base, "viewer", m.listHTTP)
	r.Handle("POST "+base, "operator", m.createHTTP)
	r.Handle("GET "+base+"/catalog", "viewer", m.catalogHTTP)
	r.Handle("GET "+base+"/{id}", "viewer", m.getHTTP)
	r.Handle("PUT "+base+"/{id}", "operator", m.updateHTTP)
	r.Handle("DELETE "+base+"/{id}", "admin", m.removeHTTP)
	r.Handle("POST "+base+"/{id}/enabled", "admin", m.enabledHTTP)
	r.Handle("GET "+base+"/{id}/versions", "viewer", m.versionsHTTP)
	r.Handle("GET "+base+"/{id}/versions/{version}", "viewer", m.versionHTTP)
	r.Handle("GET "+base+"/{id}/runs", "viewer", m.runsHTTP)
	r.Handle("POST "+base+"/{id}/runs", "operator", m.runHTTP)
	r.Handle("GET "+base+"/{id}/runs/{run}", "viewer", m.runDetailHTTP)
}

// save creates (id 0) or updates a workflow in one transaction: validates the definition against
// the catalog, writes the workflow row and — on create or when the definition differs from the
// current version (compared as normalized JSON) — a new version row, and the audit row
// ("workflow.create" / "workflow.update", target "workflow:<id>", detail name and version).
// When the trigger type or interval changes on an enabled workflow, next_run_at is set again
// (schedule: now + interval; others: NULL).
func (m *Module) save(ctx context.Context, user auth.User, id int64, name, description string, def Definition) (Workflow, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Workflow{}, apiError(http.StatusBadRequest, "name_required", "请填写工作流名称")
	}
	if utf8.RuneCountInString(name) > 80 {
		return Workflow{}, apiError(http.StatusBadRequest, "name_too_long", "工作流名称最多 80 字")
	}
	cat, err := m.catalog(ctx)
	if err != nil {
		return Workflow{}, err
	}
	if issues := Validate(def, cat); len(issues) > 0 {
		return Workflow{}, definitionIssues(issues)
	}
	raw, err := normalizedDefinition(def)
	if err != nil {
		return Workflow{}, fmt.Errorf("encode workflow definition: %w", err)
	}
	var result Workflow
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		version, action, changed := 1, "workflow.create", true
		if id == 0 {
			if err := tx.QueryRow(ctx, `INSERT INTO workflows (name, description, trigger_type, created_by, updated_by)
				VALUES ($1, $2, $3, $4, $4) RETURNING id`, name, description, def.Trigger.Type, user.Username).Scan(&id); err != nil {
				return fmt.Errorf("create workflow: %w", err)
			}
		} else {
			cur, err := getWorkflow(ctx, tx, id, true)
			if err != nil {
				return err
			}
			if cur.Enabled && !user.Can("admin") {
				return apiError(http.StatusForbidden, "enabled_needs_admin", "已启用的工作流需要管理员保存")
			}
			if cur.Enabled && def.Trigger.Type == TriggerManual {
				return apiError(http.StatusBadRequest, "manual_trigger", "手动触发的工作流不能启用自动触发")
			}
			previous, err := normalizedDefinition(*cur.Definition)
			if err != nil {
				return fmt.Errorf("encode current workflow definition: %w", err)
			}
			changed = string(previous) != string(raw)
			version, action = cur.Version, "workflow.update"
			if changed {
				version++
			}
			resetSchedule := cur.Enabled && (cur.Trigger.Type != def.Trigger.Type || cur.Trigger.IntervalMinutes != def.Trigger.IntervalMinutes)
			_, err = tx.Exec(ctx, `UPDATE workflows SET name = $2, description = $3, version = $4,
				trigger_type = $5, updated_by = $6, updated_at = now(),
				next_run_at = CASE WHEN $7 THEN CASE WHEN $5 = 'schedule' THEN now() + make_interval(mins => $8) END ELSE next_run_at END
				WHERE id = $1`, id, name, description, version, def.Trigger.Type, user.Username, resetSchedule, def.Trigger.IntervalMinutes)
			if err != nil {
				return fmt.Errorf("update workflow: %w", err)
			}
		}
		if changed {
			if _, err := tx.Exec(ctx, `INSERT INTO workflow_versions (workflow_id, version, definition, created_by) VALUES ($1, $2, $3, $4)`,
				id, version, raw, user.Username); err != nil {
				return fmt.Errorf("save workflow version: %w", err)
			}
		}
		if err := auth.AuditDetailIn(ctx, tx, user.Username, action, workflowTarget(id), map[string]any{"name": name, "version": version}); err != nil {
			return err
		}
		result, err = getWorkflow(ctx, tx, id, false)
		return err
	})
	return result, err
}

// setEnabled turns the trigger on or off, recording who did (enabled_by, enabled_by_id) and, for a
// schedule, next_run_at = now + interval. Audit "workflow.enable" / "workflow.disable".
func (m *Module) setEnabled(ctx context.Context, user auth.User, id int64, enabled bool) (Workflow, error) {
	if !user.Can("admin") {
		return Workflow{}, apiError(http.StatusForbidden, "enabled_needs_admin", "自动触发需要管理员设置")
	}
	var result Workflow
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		cur, err := getWorkflow(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if enabled && cur.Trigger.Type == TriggerManual {
			return apiError(http.StatusBadRequest, "manual_trigger", "手动触发的工作流不能启用自动触发")
		}
		_, err = tx.Exec(ctx, `UPDATE workflows SET enabled = $2, enabled_by = $3, enabled_by_id = $4,
			updated_by = $3, updated_at = now(), next_run_at = CASE WHEN $2 AND trigger_type = 'schedule' THEN now() + make_interval(mins => $5) END
			WHERE id = $1`, id, enabled, user.Username, userID(user.ID), cur.Trigger.IntervalMinutes)
		if err != nil {
			return fmt.Errorf("set workflow enabled: %w", err)
		}
		action := "workflow.disable"
		if enabled {
			action = "workflow.enable"
		}
		if err := auth.AuditDetailIn(ctx, tx, user.Username, action, workflowTarget(id), map[string]any{"name": cur.Name, "version": cur.Version}); err != nil {
			return err
		}
		result, err = getWorkflow(ctx, tx, id, false)
		return err
	})
	return result, err
}

// remove deletes a workflow with its versions and runs. Audit "workflow.delete".
func (m *Module) remove(ctx context.Context, user auth.User, id int64) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		cur, err := getWorkflow(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.Builtin {
			return apiError(http.StatusBadRequest, "builtin_delete", "内置示例不能删除")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workflows WHERE id = $1`, id); err != nil {
			return fmt.Errorf("delete workflow: %w", err)
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "workflow.delete", workflowTarget(id), map[string]any{"name": cur.Name, "version": cur.Version})
	})
}

// runManually starts a run of the current version for user: every input the trigger names must be
// given (input_required); incident_id, when not 0, is read and put in the payload so references to
// trigger.incident resolve (incident_not_found). Proposals are filed on behalf of user.
func (m *Module) runManually(ctx context.Context, user auth.User, id int64, inputs map[string]string, incidentID int64) (Run, error) {
	var result Run
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		w, err := getWorkflow(ctx, tx, id, true)
		if err != nil {
			return err
		}
		payload := triggerPayload{Type: TriggerManual, By: user.Username, Inputs: map[string]string{}}
		if w.Trigger.Type == TriggerManual {
			for _, name := range w.Trigger.Inputs {
				if strings.TrimSpace(inputs[name]) == "" {
					return &requestError{status: http.StatusBadRequest, code: "input_required", text: "请填写必需的输入", params: map[string]any{"name": name}}
				}
				payload.Inputs[name] = inputs[name]
			}
		}
		if incidentID != 0 {
			if m.deps.Incidents == nil {
				return apiError(http.StatusBadRequest, "incident_not_found", "事件不存在")
			}
			callCtx, cancel := context.WithTimeout(ctx, saveTimeout)
			defer cancel()
			inc, err := m.deps.Incidents.Incident(callCtx, incidentID)
			if errors.Is(err, incidents.ErrNotFound) {
				return apiError(http.StatusBadRequest, "incident_not_found", "事件不存在")
			}
			if err != nil {
				return fmt.Errorf("read workflow incident: %w", err)
			}
			payload.Incident = &inc
		}
		result, _, err = m.createRun(ctx, tx, newRun{workflow: w, def: *w.Definition, trigger: payload,
			triggeredBy: user.Username, onBehalfOf: user.Username, onBehalfOfID: userID(user.ID)})
		return err
	})
	return result, err
}

// onIncidentChange is the incidents hook; it runs inside the transaction of the change and only
// writes rows and queues jobs. For every enabled incident workflow whose current trigger matches
// the change (event in Events; severity and service filters), a run is created with dedupe key
// "incident:<id>:<event>" on behalf of whoever enabled the workflow.
func (m *Module) onIncidentChange(ctx context.Context, tx pgx.Tx, change incidents.Change) error {
	items, err := enabledByTrigger(ctx, tx, TriggerIncident)
	if err != nil {
		return err
	}
	for _, w := range items {
		if !matches(w.Trigger, change) {
			continue
		}
		_, _, err := m.createRun(ctx, tx, newRun{workflow: w, def: *w.Definition,
			trigger:   triggerPayload{Type: TriggerIncident, Event: string(change.Kind), Incident: &change.Incident},
			dedupeKey: fmt.Sprintf("incident:%d:%s", change.Incident.ID, change.Kind), onBehalfOf: w.EnabledBy, onBehalfOfID: w.enabledByID})
		if err != nil {
			return err
		}
	}
	return nil
}

// matches reports whether an incident change starts a run of a workflow with this trigger.
func matches(t Trigger, change incidents.Change) bool {
	return t.Type == TriggerIncident && slices.Contains(t.Events, string(change.Kind)) &&
		(len(t.Severities) == 0 || slices.Contains(t.Severities, change.Incident.Severity)) &&
		(len(t.Services) == 0 || slices.Contains(t.Services, change.Incident.Service))
}

func normalizedDefinition(def Definition) ([]byte, error) {
	raw, err := json.Marshal(def)
	if err != nil {
		return nil, err
	}
	var value any
	if err := decodeJSON(raw, &value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func userID(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}
