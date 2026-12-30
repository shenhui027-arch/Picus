package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/notify"
	"picus/internal/skills"
)

type definitionIssues []Issue

func (definitionIssues) Error() string { return "invalid workflow definition" }

type requestError struct {
	status int
	code   string
	text   string
	params map[string]any
}

func (e *requestError) Error() string { return e.text }

func apiError(status int, code, text string) error {
	return &requestError{status: status, code: code, text: text}
}

func (m *Module) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var issues definitionIssues
	var refusal *requestError
	switch {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "workflows.not_found", "工作流不存在")
	case errors.Is(err, errRunNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "workflows.run_not_found", "工作流运行不存在")
	case errors.Is(err, errVersionNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "workflows.version_not_found", "工作流版本不存在")
	case errors.As(err, &issues):
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "workflows.invalid", "工作流定义有误", map[string]any{"issues": []Issue(issues)})
	case errors.Is(err, errConcurrency):
		httpapi.WriteErrorCode(w, http.StatusConflict, "workflows.concurrency_limit", "工作流未结束的运行已达上限")
	case errors.As(err, &refusal):
		if len(refusal.params) > 0 {
			httpapi.WriteErrorParams(w, refusal.status, "workflows."+refusal.code, refusal.text, refusal.params)
		} else {
			httpapi.WriteErrorCode(w, refusal.status, "workflows."+refusal.code, refusal.text)
		}
	default:
		httpapi.Fail(m.log, w, r, err)
	}
}

func (m *Module) pathID(w http.ResponseWriter, r *http.Request, key string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(key), 10, 64)
	if err == nil && id > 0 {
		return id, true
	}
	missing := errNotFound
	if key == "run" {
		missing = errRunNotFound
	} else if key == "version" {
		missing = errVersionNotFound
	}
	m.writeError(w, r, missing)
	return 0, false
}

func (m *Module) listHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := listWorkflows(r.Context(), m.pool)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) getHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.pathID(w, r, "id")
	if !ok {
		return
	}
	item, err := getWorkflow(r.Context(), m.pool, id, false)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	item.Definition = item.Definition.forUser(user)
	httpapi.WriteJSON(w, http.StatusOK, item)
}

func (m *Module) createHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	m.saveHTTP(w, r, user, 0)
}

func (m *Module) updateHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.pathID(w, r, "id")
	if ok {
		m.saveHTTP(w, r, user, id)
	}
}

func (m *Module) saveHTTP(w http.ResponseWriter, r *http.Request, user auth.User, id int64) {
	var body struct {
		Name        string     `json:"name"`
		Description string     `json:"description"`
		Definition  Definition `json:"definition"`
		KeepEnabled *bool      `json:"keep_enabled"`
		Version     int        `json:"version"`
		UpdatedAt   *time.Time `json:"updated_at"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	item, err := m.save(r.Context(), user, id, body.Name, body.Description, body.Definition, body.KeepEnabled, body.Version, body.UpdatedAt)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	status := http.StatusOK
	if id == 0 {
		status = http.StatusCreated
	}
	httpapi.WriteJSON(w, status, item)
}

func (m *Module) enabledHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.pathID(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
		Version int  `json:"version"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	item, err := m.setEnabled(r.Context(), user, id, body.Enabled, body.Version)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, item)
}

func (m *Module) removeHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.pathID(w, r, "id")
	if !ok {
		return
	}
	if err := m.remove(r.Context(), user, id); err != nil {
		m.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) versionsHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := m.pathID(w, r, "id")
	if !ok {
		return
	}
	items, err := listVersions(r.Context(), m.pool, id)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) versionHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.pathID(w, r, "id")
	if !ok {
		return
	}
	version, ok := m.pathID(w, r, "version")
	if !ok {
		return
	}
	if version > 1<<31-1 {
		m.writeError(w, r, errVersionNotFound)
		return
	}
	item, err := getVersion(r.Context(), m.pool, id, int(version))
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	item.Definition = item.Definition.forUser(user)
	httpapi.WriteJSON(w, http.StatusOK, item)
}

func (m *Module) runsHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := m.pathID(w, r, "id")
	if !ok {
		return
	}
	limit, offset := 20, 0
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 {
		limit = min(value, 100)
	}
	if value, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && value >= 0 {
		offset = value
	}
	items, total, err := listRuns(r.Context(), m.pool, id, limit, offset)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (m *Module) runHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.pathID(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		Version    int               `json:"version"`
		Inputs     map[string]string `json:"inputs"`
		IncidentID int64             `json:"incident_id"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	item, err := m.runManually(r.Context(), user, id, body.Version, body.Inputs, body.IncidentID)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, item)
}

func (m *Module) runDetailHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.pathID(w, r, "id")
	if !ok {
		return
	}
	runID, ok := m.pathID(w, r, "run")
	if !ok {
		return
	}
	ctx := r.Context()
	item, err := getRun(ctx, m.pool, id, runID)
	if err == nil {
		var version Version
		version, err = getVersion(ctx, m.pool, id, item.Version)
		item.Definition = version.Definition
	}
	if err == nil {
		item.Steps, err = runSteps(ctx, m.pool, runID)
	}
	if err == nil {
		err = m.refreshDeliveryReceipts(ctx, item.Steps)
	}
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	item.Definition = item.Definition.forUser(user)
	hideDetails(item.Steps, user)
	httpapi.WriteJSON(w, http.StatusOK, item)
}

// A send already in flight can finish after cancellation or timeout. Show
// confirmed receipts without rewriting the step decision or its stored output.
func (m *Module) refreshDeliveryReceipts(ctx context.Context, steps []RunStep) error {
	if m.deps.Notifier == nil {
		return nil
	}
	type receipt struct {
		Deliveries []notify.DeliveryState `json:"deliveries"`
	}
	var ids []int64
	pending := make(map[int]receipt)
	unsettled := make(map[int64]*notify.DeliveryState)
	for i, s := range steps {
		if s.Type != StepNotify || s.ReasonCode != "delivery_unknown" {
			continue
		}
		var out receipt
		if json.Unmarshal(s.Output, &out) != nil {
			continue // older or truncated outputs may have no delivery list
		}
		for j := range out.Deliveries {
			d := &out.Deliveries[j]
			// Older timeouts saved the pre-abandon snapshot, before the
			// in-flight marker existed. Never refresh a terminal receipt.
			if d.ID > 0 && (d.Status == "pending" || d.Status == "retrying" ||
				(d.Status == "skipped" && d.ErrorCode == "notify.delivery_unknown")) {
				ids = append(ids, d.ID)
				unsettled[d.ID] = d
				pending[i] = out
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	deliveries, err := m.deps.Notifier.Deliveries(ctx, ids)
	if err != nil {
		return err
	}
	for _, d := range deliveries {
		if old := unsettled[d.ID]; old != nil && (d.Status == "sent" || d.Status == "failed" || d.Status == "skipped") {
			d.Channel, d.Recipient = old.Channel, old.Recipient
			*old = d
		}
	}
	for i, out := range pending {
		raw, cut, err := encodeOutput(out)
		if err != nil {
			return err
		}
		steps[i].Output = raw
		steps[i].OutputTruncated = steps[i].OutputTruncated || len(cut) > 0
	}
	return nil
}

// Keep the version used by the engine intact. As on the approval, only operators
// and admins may inspect an MCP write's arguments and reason.
func (def *Definition) forUser(user auth.User) *Definition {
	if def == nil || user.Can("operator") {
		return def
	}
	view := *def
	view.Steps = slices.Clone(def.Steps)
	for i, step := range view.Steps {
		if step.Type == StepPropose {
			view.Steps[i].Config, _ = viewerProposal(step.Config)
		}
	}
	return &view
}

// Read only the target: oversized inputs can contain truncation markers in
// place of whole argument objects. Missing or unreadable inputs also require
// a restricted receipt since they cannot identify a catalog action.
func viewerProposal(raw json.RawMessage) (json.RawMessage, bool) {
	var target struct {
		Action  string `json:"action"`
		MCPTool string `json:"mcp_tool"`
	}
	if json.Unmarshal(raw, &target) != nil || target.Action == "" {
		return nil, true
	}
	if target.Action != actions.ActionMCPCall && target.MCPTool == "" {
		return raw, false
	}
	view, _ := json.Marshal(ProposeConfig{Action: target.Action, MCPTool: target.MCPTool})
	return view, true
}

func hideDetails(steps []RunStep, user auth.User) {
	if user.Can("admin") {
		return
	}
	canOperate := user.Can("operator")
	for i := range steps {
		step := &steps[i]
		if canOperate && step.Type != StepNotify {
			continue
		}
		var restrictReceipt bool
		if step.Type == StepPropose {
			step.Input, restrictReceipt = viewerProposal(step.Input)
			if code, ok := step.ReasonParams["code"].(string); ok && restrictReceipt {
				// The external tool's refusal can echo its arguments.
				step.ReasonParams = map[string]any{"code": code}
			}
		}
		var output map[string]any
		if decodeJSON(step.Output, &output) != nil {
			if restrictReceipt {
				step.Output = nil
			}
			continue
		}
		changed := false
		if restrictReceipt {
			// Only the approval receipt is public, never a nested call or result.
			for key := range output {
				switch key {
				case "request_id", "existing", "status", "mcp_tool", "decided_by", "decision_note", "exit_code", "error_text":
				default:
					delete(output, key)
					changed = true
				}
			}
		}
		_, hasRequest := output["request_id"]
		if _, hasError := output["error_text"]; hasError && !canOperate && (step.Type == StepPropose || hasRequest) {
			output["error_text"] = ""
			changed = true
		}
		if step.Type == StepNotify {
			deliveries, _ := output["deliveries"].([]any)
			for _, value := range deliveries {
				delivery, _ := value.(map[string]any)
				if _, hasError := delivery["error"]; hasError {
					delivery["error"] = ""
					changed = true
				}
				if params, ok := delivery["error_params"].(map[string]any); ok {
					// Provider responses may include the same private detail as error.
					delete(delivery, "error_params")
					switch reason := params["reason"]; reason {
					case "workflow_cancelled", "workflow_owner_unverified", "step_timeout", "channel_disabled", "target_changed", "recipient_removed":
						delivery["error_params"] = map[string]any{"reason": reason}
					}
					changed = true
				}
			}
		}
		if changed {
			step.Output, _ = json.Marshal(output)
		}
	}
}

func (m *Module) runLookupHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	runID, ok := m.pathID(w, r, "run")
	if !ok {
		return
	}
	item, err := getRun(r.Context(), m.pool, 0, runID)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, item)
}

func (m *Module) cancelRunHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.pathID(w, r, "id")
	if !ok {
		return
	}
	runID, err := strconv.ParseInt(r.PathValue("run"), 10, 64)
	if err != nil || runID <= 0 {
		m.writeError(w, r, apiError(http.StatusConflict, "run_not_cancellable", "运行不存在或已经结束，不能取消"))
		return
	}
	item, err := m.cancelRequestedRun(r.Context(), id, runID, user.Username)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, item)
}

func (m *Module) templatesHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items := templates(r.URL.Query().Get("lang"))
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) enableTemplateHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	for _, template := range briefTemplates(r.URL.Query().Get("lang")) {
		if template.Key != r.PathValue("key") {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), saveTimeout)
		defer cancel()
		enabled := true
		item, created, err := m.saveWorkflow(ctx, user, 0, template.Name, template.Description, template.Definition, &enabled, 0, nil, template.Key)
		if err != nil {
			m.writeError(w, r, err)
			return
		}
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		httpapi.WriteJSON(w, status, item)
		return
	}
	m.writeError(w, r, errNotFound)
}

func (m *Module) catalogHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	type toolRef struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Schema      json.RawMessage `json:"schema"`
	}
	tools := []toolRef{}
	for _, tool := range m.queryTools() {
		if workflowUser.Can(tool.MinRole) {
			tools = append(tools, toolRef{Name: tool.Name, Description: tool.Description, Schema: tool.Schema})
		}
	}
	actionsList := []actioncatalog.Action{}
	if m.deps.Actions != nil {
		actionsList = append(actionsList, m.deps.Actions.Catalog()...)
	}
	ctx, cancel := context.WithTimeout(r.Context(), saveTimeout)
	defer cancel()
	channels := []notify.ChannelRef{}
	if m.deps.Notifier != nil {
		var err error
		channels, err = m.deps.Notifier.Channels(ctx)
		if err != nil {
			m.writeError(w, r, err)
			return
		}
		if channels == nil {
			channels = []notify.ChannelRef{}
		}
	}
	skillGaps := map[string][]skills.Gap{}
	if m.deps.Skills != nil {
		gaps, err := m.deps.Skills.WorkflowGaps(ctx, m.callable)
		if err != nil {
			m.writeError(w, r, err)
			return
		}
		if gaps != nil {
			skillGaps = gaps
		}
	}
	mcpWriteTools := []toolRef{}
	if m.deps.MCPWriteTools != nil {
		writeTools, err := m.deps.MCPWriteTools(ctx, actions.Origin{Kind: actions.OriginWorkflow}, "")
		if err != nil {
			m.writeError(w, r, err)
			return
		}
		for _, tool := range writeTools {
			mcpWriteTools = append(mcpWriteTools, toolRef{Name: tool.Name, Description: tool.Description, Schema: tool.Schema})
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"tools": tools, "actions": actionsList, "mcp_write_tools": mcpWriteTools, "channels": channels, "skill_gaps": skillGaps,
	})
}

func (m *Module) cronPreviewHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var body struct {
		Cron     string `json:"cron"`
		Timezone string `json:"timezone"`
		Count    int    `json:"count"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	count := body.Count
	if count <= 0 {
		count = 5
	}
	if count > 10 {
		count = 10
	}
	loc, tzName, err := resolveLocation(body.Timezone, m.deps.Timezone)
	if err != nil {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{
			"valid":     false,
			"next_runs": []string{},
			"error":     err.Error(),
		})
		return
	}
	sched, err := ParseCron(body.Cron)
	if err != nil {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{
			"valid":     false,
			"timezone":  tzName,
			"next_runs": []string{},
			"error":     err.Error(),
		})
		return
	}
	runs, err := sched.NextN(time.Now(), loc, count)
	if err != nil {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{
			"valid":     false,
			"timezone":  tzName,
			"next_runs": []string{},
			"error":     err.Error(),
		})
		return
	}
	formatted := make([]string, len(runs))
	for i, t := range runs {
		formatted[i] = t.Format(time.RFC3339)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"valid":     true,
		"timezone":  tzName,
		"next_runs": formatted,
	})
}
