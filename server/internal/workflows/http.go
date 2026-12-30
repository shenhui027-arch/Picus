package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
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
//	GET    /api/v1/workflows/templates                ?lang=zh-CN|zh-TW|en -> {"items": [Template], "total"}
//	POST   /api/v1/workflows/templates/{key}/enable   -> 201 for a new preset, 200 with the existing Workflow
//	GET    /api/v1/workflows/{id}                     Workflow with definition
//	PUT    /api/v1/workflows/{id}                     {name, description, definition, keep_enabled?, version, updated_at} -> Workflow; behavior changes make a new version
//	DELETE /api/v1/workflows/{id}                     204
//	POST   /api/v1/workflows/{id}/enabled             {enabled, version} -> Workflow
//	GET    /api/v1/workflows/{id}/versions            {"items": [Version], "total"} newest first
//	GET    /api/v1/workflows/{id}/versions/{version}  Version with definition
//	GET    /api/v1/workflows/{id}/runs                ?limit (default 20, max 100) &offset -> {"items": [Run], "total"} newest first
//	POST   /api/v1/workflows/{id}/runs                {version, inputs: {name: value}, incident_id} -> 201 Run
//	GET    /api/v1/workflows/{id}/runs/{run}          Run with definition and steps
//	POST   /api/v1/workflows/{id}/runs/{run}/cancel   Run (operator)
//	GET    /api/v1/workflow-runs/{run}                Run without definition or steps
//
// Error codes (httpapi.WriteErrorCode / WriteErrorParams):
//
//	workflows.not_found (404), workflows.run_not_found (404), workflows.version_not_found (404),
//	workflows.name_required (400), workflows.name_too_long (400, over 80 characters),
//	workflows.invalid (400, params {"issues": [Issue]}),
//	workflows.enabled_needs_admin (403: an operator saving a workflow whose trigger is on),
//	workflows.manual_trigger (400: enabling a workflow whose trigger is manual),
//	workflows.edit_revision_required (400), workflows.version_required (400), workflows.version_conflict (409, params {version, updated_at} on save),
//	workflows.confirm_enabled_required (409),
//	workflows.run_not_cancellable (409), workflows.concurrency_limit (409),
//	workflows.input_required (400, params {"name"}), workflows.input_too_long (400, params {"name"}),
//	workflows.incident_not_found (400)
func (m *Module) Register(r *httpapi.Router) {
	const base = "/api/v1/workflows"
	r.Handle("GET "+base, "viewer", m.listHTTP)
	r.Handle("POST "+base, "operator", m.createHTTP)
	r.Handle("GET "+base+"/catalog", "viewer", m.catalogHTTP)
	r.Handle("GET "+base+"/stats", "viewer", m.statsHTTP)
	r.Handle("GET "+base+"/templates", "viewer", m.templatesHTTP)
	r.Handle("POST "+base+"/templates/{key}/enable", "admin", m.enableTemplateHTTP)
	r.Handle("POST "+base+"/cron/preview", "viewer", m.cronPreviewHTTP)
	r.Handle("POST "+base+"/test-step", "operator", m.testStepHTTP)
	r.Handle("POST "+base+"/copilot", "operator", m.copilotHTTP)
	r.Handle("GET "+base+"/{id}", "viewer", m.getHTTP)
	r.Handle("PUT "+base+"/{id}", "operator", m.updateHTTP)
	r.Handle("DELETE "+base+"/{id}", "admin", m.removeHTTP)
	r.Handle("POST "+base+"/{id}/enabled", "admin", m.enabledHTTP)
	r.Handle("GET "+base+"/{id}/versions", "viewer", m.versionsHTTP)
	r.Handle("GET "+base+"/{id}/versions/{version}", "viewer", m.versionHTTP)
	r.Handle("GET "+base+"/{id}/runs", "viewer", m.runsHTTP)
	r.Handle("POST "+base+"/{id}/runs", "operator", m.runHTTP)
	r.Handle("GET "+base+"/{id}/runs/{run}", "viewer", m.runDetailHTTP)
	r.Handle("POST "+base+"/{id}/runs/{run}/cancel", "operator", m.cancelRunHTTP)
	r.Handle("GET /api/v1/workflow-runs/{run}", "viewer", m.runLookupHTTP)
}

// save validates against today's catalog and creates or updates a workflow with its audit row.
// Behavior changes create a version with the saver's identity; position-only changes update the
// current definition in place. Saving an enabled workflow requires admin. Changing its behavior
// also requires keepEnabled: true confirms the new version as the saver, false disables it and
// records workflow.disable. A changed schedule is reset to now + interval when kept enabled.
func (m *Module) save(ctx context.Context, user auth.User, id int64, name, description string, def Definition, keepEnabled *bool, baseVersion int, baseUpdatedAt *time.Time) (Workflow, error) {
	item, _, err := m.saveWorkflow(ctx, user, id, name, description, def, keepEnabled, baseVersion, baseUpdatedAt, "")
	return item, err
}

func (m *Module) saveCatalog(ctx context.Context, def Definition) (Catalog, error) {
	cat := m.definitionCatalog()
	if m.deps.MCPWriteTools != nil && slices.ContainsFunc(def.Steps, func(s Step) bool {
		var cfg ProposeConfig
		return s.Type == StepPropose && json.Unmarshal(s.Config, &cfg) == nil && cfg.Action == actions.ActionMCPCall
	}) {
		if err := m.loadMCPWriteTools(ctx, &cat); err != nil {
			return cat, err
		}
	}
	return cat, nil
}

func (m *Module) saveWorkflow(ctx context.Context, user auth.User, id int64, name, description string, def Definition, keepEnabled *bool, baseVersion int, baseUpdatedAt *time.Time, presetKey string) (Workflow, bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Workflow{}, false, apiError(http.StatusBadRequest, "name_required", "请填写工作流名称")
	}
	if utf8.RuneCountInString(name) > 80 {
		return Workflow{}, false, apiError(http.StatusBadRequest, "name_too_long", "工作流名称最多 80 字")
	}
	baseCat, err := m.saveCatalog(ctx, def)
	if err != nil {
		return Workflow{}, false, err
	}
	var result Workflow
	created := false
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := lockActor(ctx, tx, user, user.Role); err != nil {
			return err
		}
		cat := baseCat
		version, action, changed := 1, "workflow.create", true
		enableNew := id == 0 && keepEnabled != nil && *keepEnabled
		if enableNew && !user.Can("admin") {
			return apiError(http.StatusForbidden, "enabled_needs_admin", "自动触发需要管理员设置")
		}
		if enableNew && def.Trigger.Type == TriggerManual {
			return apiError(http.StatusBadRequest, "manual_trigger", "手动触发的工作流不能启用自动触发")
		}
		if presetKey != "" {
			// Serialize one-click creation across users, locales and server processes.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "workflow.preset:"+presetKey); err != nil {
				return err
			}
			var existingID int64
			err := tx.QueryRow(ctx, `SELECT id FROM workflows WHERE preset_key = $1
				ORDER BY enabled DESC, id LIMIT 1 FOR KEY SHARE`, presetKey).Scan(&existingID)
			if err == nil {
				result, err = getWorkflow(ctx, tx, existingID, false)
				return err
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		cat.requireEnabledChannels = enableNew
		var cur Workflow
		if id != 0 {
			// Read the definition in a fresh snapshot after the row lock, since a writer may
			// have committed a new version while we waited.
			err := tx.QueryRow(ctx, `SELECT w.version, w.updated_at FROM workflows w WHERE w.id = $1 FOR UPDATE OF w`, id).
				Scan(&cur.Version, &cur.UpdatedAt)
			if errors.Is(err, pgx.ErrNoRows) {
				return errNotFound
			}
			if err != nil {
				return fmt.Errorf("lock workflow for save: %w", err)
			}
			if baseVersion <= 0 || baseUpdatedAt == nil {
				return apiError(http.StatusBadRequest, "edit_revision_required", "请提供读取时的工作流版本和更新时间")
			}
			if baseVersion != cur.Version || !cur.UpdatedAt.Equal(*baseUpdatedAt) {
				return &requestError{status: http.StatusConflict, code: "version_conflict", text: "工作流已更新，请重新读取后再保存",
					params: map[string]any{"version": cur.Version, "updated_at": cur.UpdatedAt}}
			}
			cur, err = getWorkflow(ctx, tx, id, false)
			if err != nil {
				return err
			}
			if cur.Enabled && !user.Can("admin") {
				return apiError(http.StatusForbidden, "enabled_needs_admin", "已启用的工作流需要管理员保存")
			}
			cat.requireEnabledChannels = cur.Enabled && keepEnabled != nil && *keepEnabled
		}
		if err := m.loadSaveChannels(ctx, tx, &cat, def); err != nil {
			return err
		}
		ownerID := user.ID
		if id != 0 {
			previous, err := behaviorDefinition(*cur.Definition)
			if err != nil {
				return err
			}
			current, err := behaviorDefinition(def)
			if err != nil {
				return err
			}
			changed = string(previous) != string(current)
			if !changed {
				v, err := getVersion(ctx, tx, id, cur.Version)
				if err != nil {
					return err
				}
				ownerID = templateOwner(v.createdByID)
			}
		}
		if err := m.loadPersonalTemplates(ctx, tx, &cat, def, ownerID); err != nil {
			return err
		}
		if issues := Validate(def, cat); len(issues) > 0 {
			return definitionIssues(issues)
		}
		raw, err := normalizedDefinition(def)
		if err != nil {
			return fmt.Errorf("encode workflow definition: %w", err)
		}
		if id == 0 {
			var nextRunAt *time.Time
			if enableNew && def.Trigger.Type == TriggerSchedule {
				nextRunAt, err = m.nextScheduleTime(def.Trigger, time.Now())
				if err != nil {
					return fmt.Errorf("compute workflow next run: %w", err)
				}
			}
			if err := tx.QueryRow(ctx, `INSERT INTO workflows (name, description, trigger_type, created_by, updated_by, enabled, enabled_by, enabled_by_id, next_run_at, preset_key)
				VALUES ($1, $2, $3, $4, $4, $5, CASE WHEN $5 THEN $4 ELSE '' END,
				CASE WHEN $5 THEN $6::bigint END, $7::timestamptz, NULLIF($8, ''))
				RETURNING id`, name, description, def.Trigger.Type, user.Username, enableNew, userID(user.ID),
				nextRunAt, presetKey).Scan(&id); err != nil {
				return fmt.Errorf("create workflow: %w", err)
			}
			created = true
		} else {
			version, action = cur.Version, "workflow.update"
			enabled := cur.Enabled
			if changed {
				version++
				if cur.Enabled {
					if keepEnabled == nil {
						return apiError(http.StatusConflict, "confirm_enabled_required", "请选择新版本是否继续启用自动触发")
					}
					enabled = *keepEnabled
				}
			}
			if enabled && def.Trigger.Type == TriggerManual {
				return apiError(http.StatusBadRequest, "manual_trigger", "手动触发的工作流不能启用自动触发")
			}
			scheduleChanged := cur.Trigger.Type != def.Trigger.Type ||
				cur.Trigger.IntervalMinutes != def.Trigger.IntervalMinutes ||
				strings.TrimSpace(cur.Trigger.Cron) != strings.TrimSpace(def.Trigger.Cron) ||
				strings.TrimSpace(cur.Trigger.Timezone) != strings.TrimSpace(def.Trigger.Timezone)
			resetSchedule := enabled && scheduleChanged
			var nextRunAt *time.Time
			if resetSchedule && def.Trigger.Type == TriggerSchedule {
				nextRunAt, err = m.nextScheduleTime(def.Trigger, time.Now())
				if err != nil {
					return fmt.Errorf("compute workflow next run: %w", err)
				}
			}
			confirmed := cur.Enabled && changed && enabled
			_, err = tx.Exec(ctx, `UPDATE workflows SET name = $2, description = $3, version = $4,
				trigger_type = $5, updated_by = $6, updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond'),
				enabled = $9, enabled_by = CASE WHEN $10 THEN $6 ELSE enabled_by END,
				enabled_by_id = CASE WHEN $10 THEN $11::bigint ELSE enabled_by_id END,
				next_run_at = CASE WHEN NOT $9 THEN NULL WHEN $7 THEN $8::timestamptz ELSE next_run_at END
				WHERE id = $1`, id, name, description, version, def.Trigger.Type, user.Username,
				resetSchedule, nextRunAt, enabled, confirmed, userID(user.ID))
			if err != nil {
				return fmt.Errorf("update workflow: %w", err)
			}
			if cur.Enabled && !enabled {
				if err := auth.AuditDetailIn(ctx, tx, user.Username, "workflow.disable", workflowTarget(id),
					map[string]any{"name": name, "version": version}); err != nil {
					return err
				}
			}
		}
		if changed {
			if _, err := tx.Exec(ctx, `INSERT INTO workflow_versions (workflow_id, version, definition, created_by, created_by_id) VALUES ($1, $2, $3, $4, $5)`,
				id, version, raw, user.Username, userID(user.ID)); err != nil {
				return fmt.Errorf("save workflow version: %w", err)
			}
		} else {
			if _, err := tx.Exec(ctx, `UPDATE workflow_versions SET definition = $3 WHERE workflow_id = $1 AND version = $2`, id, version, raw); err != nil {
				return fmt.Errorf("save workflow positions: %w", err)
			}
		}
		if err := auth.AuditDetailIn(ctx, tx, user.Username, action, workflowTarget(id), map[string]any{"name": name, "version": version}); err != nil {
			return err
		}
		if enableNew {
			if err := auth.AuditDetailIn(ctx, tx, user.Username, "workflow.enable", workflowTarget(id), map[string]any{"name": name, "version": version}); err != nil {
				return err
			}
		}
		result, err = getWorkflow(ctx, tx, id, false)
		return err
	})
	return result, created && err == nil, err
}

func (m *Module) loadSaveChannels(ctx context.Context, tx pgx.Tx, cat *Catalog, def Definition) error {
	if m.deps.Notifier == nil {
		return nil
	}
	var ids []int64
	for _, step := range def.Steps {
		var config NotifyConfig
		if step.Type == StepNotify && json.Unmarshal(step.Config, &config) == nil && config.ChannelID > 0 {
			ids = append(ids, config.ChannelID)
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	states, err := m.deps.Notifier.LockChannelStates(callCtx, tx, ids)
	if err != nil {
		return err
	}
	cat.Channels = states
	return nil
}

// setEnabled turns the trigger on or off, recording who did (enabled_by, enabled_by_id) and, for a
// schedule, next_run_at = now + interval. Enabling requires the version the admin reviewed and a
// definition valid against today's catalog. Audit "workflow.enable" / "workflow.disable".
func (m *Module) setEnabled(ctx context.Context, user auth.User, id int64, enabled bool, version int) (Workflow, error) {
	if !user.Can("admin") {
		return Workflow{}, apiError(http.StatusForbidden, "enabled_needs_admin", "自动触发需要管理员设置")
	}
	var cat Catalog
	if enabled {
		var err error
		cat, err = m.catalog(ctx)
		if err != nil {
			return Workflow{}, err
		}
		cat.requireEnabledChannels = true
	}
	var result Workflow
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := lockActor(ctx, tx, user, "admin"); err != nil {
			return err
		}
		cur, err := getWorkflow(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if enabled {
			if version != cur.Version {
				return apiError(http.StatusConflict, "version_conflict", "工作流版本已变化，请重新查看后启用")
			}
			v, err := getVersion(ctx, tx, id, cur.Version)
			if err != nil {
				return err
			}
			if err := m.loadPersonalTemplates(ctx, tx, &cat, *cur.Definition, templateOwner(v.createdByID)); err != nil {
				return err
			}
			if issues := Validate(*cur.Definition, cat); len(issues) > 0 {
				return definitionIssues(issues)
			}
		}
		if enabled && cur.Trigger.Type == TriggerManual {
			return apiError(http.StatusBadRequest, "manual_trigger", "手动触发的工作流不能启用自动触发")
		}
		var nextRunAt *time.Time
		if enabled && cur.Trigger.Type == TriggerSchedule {
			nextRunAt, err = m.nextScheduleTime(cur.Trigger, time.Now())
			if err != nil {
				return fmt.Errorf("compute workflow next run: %w", err)
			}
		}
		_, err = tx.Exec(ctx, `UPDATE workflows SET enabled = $2, enabled_by = $3, enabled_by_id = $4,
			updated_by = $3, updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond'),
			next_run_at = CASE WHEN $2 AND trigger_type = 'schedule' THEN $5::timestamptz END
			WHERE id = $1`, id, enabled, user.Username, userID(user.ID), nextRunAt)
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

// remove cancels unfinished runs and withdraws their pending requests before deleting the
// workflow, versions and runs in the same transaction. Drivers are cancelled after commit.
// Audit "workflow.run.cancel" for each cancelled run and "workflow.delete" for the workflow.
func (m *Module) remove(ctx context.Context, user auth.User, id int64) error {
	m.proposalMu.Lock()
	defer m.proposalMu.Unlock()
	var runIDs []int64
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		cur, err := getWorkflow(ctx, tx, id, true)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id FROM workflow_runs WHERE workflow_id = $1
			AND status IN ('queued', 'running', 'waiting') ORDER BY id FOR UPDATE`, id)
		if err != nil {
			return fmt.Errorf("list workflow runs to cancel: %w", err)
		}
		runIDs, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("list workflow runs to cancel: %w", err)
		}
		for _, runID := range runIDs {
			if err := m.cancelRun(ctx, tx, runID, user.Username, "workflow_deleted"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workflows WHERE id = $1`, id); err != nil {
			return fmt.Errorf("delete workflow: %w", err)
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "workflow.delete", workflowTarget(id), map[string]any{"name": cur.Name, "version": cur.Version})
	})
	if err == nil {
		for _, runID := range runIDs {
			m.cancelDriver(runID)
		}
	}
	return err
}

// runManually starts a run of the current version for user: every input the trigger names must be
// given (input_required), and each supplied value is at most maxInputBytes (input_too_long);
// incident_id, when not 0, is read and put in the payload so references to
// trigger.incident resolve (incident_not_found). Proposals are filed on behalf of user.
func (m *Module) runManually(ctx context.Context, user auth.User, id int64, version int, inputs map[string]string, incidentID int64) (Run, error) {
	if version <= 0 {
		return Run{}, apiError(http.StatusBadRequest, "version_required", "请指定要运行的工作流版本")
	}
	for _, name := range sortedNames(inputs) {
		if len(inputs[name]) > maxInputBytes {
			return Run{}, &requestError{status: http.StatusBadRequest, code: "input_too_long", text: "输入内容过长", params: map[string]any{"name": name}}
		}
	}
	// A run whose notification would go to a disabled channel is refused before it starts: it could
	// restart a service and then have nobody told.
	cat, err := m.catalog(ctx)
	if err != nil {
		return Run{}, err
	}
	cat.requireEnabledChannels = true
	var result Run
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := lockActor(ctx, tx, user, "operator"); err != nil {
			return err
		}
		// As on save, lock before joining the definition: a newer version may commit while we wait.
		var currentVersion int
		err := tx.QueryRow(ctx, `SELECT version FROM workflows WHERE id = $1 FOR UPDATE`, id).Scan(&currentVersion)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return fmt.Errorf("lock workflow for manual run: %w", err)
		}
		if version != currentVersion {
			return apiError(http.StatusConflict, "version_conflict", "工作流版本已变化，请重新查看后再运行")
		}
		w, err := getWorkflow(ctx, tx, id, false)
		if err != nil {
			return err
		}
		var disabled []Issue
		for _, issue := range Validate(*w.Definition, cat) {
			if issue.Code == "disabled_channel" {
				disabled = append(disabled, issue)
			}
		}
		if len(disabled) > 0 {
			return definitionIssues(disabled)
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
			triggeredBy: user.Username, onBehalfOf: user.Username, onBehalfOfID: userID(user.ID), delegationEpoch: user.DelegationEpoch})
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
		epoch, allowed, err := enablerEpoch(ctx, tx, w)
		if err != nil {
			return err
		}
		if !allowed {
			m.log.Warn("skip workflow incident trigger for restricted delegate", "workflow", w.ID, "on_behalf_of", w.EnabledBy)
			continue
		}
		_, _, err = m.createRun(ctx, tx, newRun{workflow: w, def: *w.Definition,
			trigger:   triggerPayload{Type: TriggerIncident, Event: string(change.Kind), Incident: &change.Incident},
			dedupeKey: fmt.Sprintf("incident:%d:%s", change.Incident.ID, change.Kind), onBehalfOf: w.EnabledBy, onBehalfOfID: w.enabledByID, delegationEpoch: epoch})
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
	var value map[string]any
	if err := decodeJSON(raw, &value); err != nil {
		return nil, err
	}
	// Use the same argument shape for storage and version comparison, including legacy definitions.
	steps, _ := value["steps"].([]any)
	for _, rawStep := range steps {
		step, ok := rawStep.(map[string]any)
		if !ok {
			continue
		}
		if step["type"] == StepQuery {
			if config, ok := step["config"].(map[string]any); ok && config["args"] == nil {
				config["args"] = map[string]any{}
			}
		}
	}
	return json.Marshal(value)
}

// behaviorDefinition ignores canvas positions and visual notes without changing the caller's definition.
func behaviorDefinition(def Definition) ([]byte, error) {
	def.Trigger.Position = Position{}
	def.Notes = nil
	def.Steps = append([]Step(nil), def.Steps...)
	for i := range def.Steps {
		def.Steps[i].Position = Position{}
	}
	return normalizedDefinition(def)
}

func userID(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}
