package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
	"picus/internal/notify"
	"picus/internal/pages"
)

const (
	copilotTimeout        = 90 * time.Second
	copilotMaxPromptRunes = 4000
	copilotLayoutColGap   = 280.0
	copilotLayoutRowGap   = 140.0
	copilotLayoutMarginX  = 40.0
	copilotLayoutMarginY  = 40.0
)

// CopilotRequest is the JSON body for POST /api/v1/workflows/copilot.
type CopilotRequest struct {
	Prompt            string      `json:"prompt"`
	CurrentDefinition *Definition `json:"current_definition,omitempty"`
	Language          string      `json:"language,omitempty"`
}

// CopilotResponse is the candidate draft returned by POST /api/v1/workflows/copilot.
// It is never saved to the database or automatically enabled.
type CopilotResponse struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Summary     string     `json:"summary"`
	Definition  Definition `json:"definition"`
	Issues      []Issue    `json:"issues"`
}

func (m *Module) copilotHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body CopilotRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	resp, err := m.generateCopilotDraft(r.Context(), user, body)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, resp)
}

func (m *Module) generateCopilotDraft(ctx context.Context, user auth.User, req CopilotRequest) (CopilotResponse, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return CopilotResponse{}, apiError(http.StatusBadRequest, "prompt_required", "请描述需要生成的工作流")
	}
	if utf8.RuneCountInString(prompt) > copilotMaxPromptRunes {
		return CopilotResponse{}, apiError(http.StatusBadRequest, "prompt_too_long", "提示词过长，请控制在 4000 字以内")
	}
	if m.deps.Models == nil {
		return CopilotResponse{}, apiError(http.StatusServiceUnavailable, "model_unavailable", "未配置可用的 AI 模型")
	}

	opCtx, cancel := context.WithTimeout(ctx, copilotTimeout)
	defer cancel()

	client, _, err := m.deps.Models.Default(opCtx, llm.PurposeInvestigation)
	if errors.Is(err, llm.ErrNoModel) {
		client, _, err = m.deps.Models.Default(opCtx, llm.PurposeChat)
	}
	if errors.Is(err, llm.ErrNoModel) {
		return CopilotResponse{}, apiError(http.StatusServiceUnavailable, "model_unavailable", "未配置可用的 AI 模型")
	}
	if err != nil {
		return CopilotResponse{}, fmt.Errorf("load workflow copilot model: %w", err)
	}

	cat, contextDoc, err := m.buildCopilotCatalog(opCtx, user)
	if err != nil {
		return CopilotResponse{}, err
	}

	lang := strings.TrimSpace(req.Language)
	if lang == "" {
		lang = m.deps.ReportLanguage
	}
	if lang == "" {
		lang = "zh-CN"
	}

	systemPrompt := buildCopilotSystemPrompt(contextDoc, lang)
	userMessage := buildCopilotUserPrompt(prompt, req.CurrentDefinition)

	messages := []llm.Message{{Role: llm.RoleUser, Text: userMessage}}
	firstResp, err := client.Chat(opCtx, llm.Request{
		System:   systemPrompt,
		Messages: messages,
	}, nil)
	if err != nil {
		return CopilotResponse{}, apiError(http.StatusBadGateway, "copilot_failed", "AI 生成工作流草稿失败，请稍后重试")
	}

	draft, parseErr := extractCopilotDraft(firstResp.Text)
	if parseErr != nil {
		// One repair attempt when the initial response is not parseable JSON.
		repairMsg := fmt.Sprintf("Your previous output could not be parsed as the required JSON object (%s). Return ONLY a valid raw JSON object with keys name, description, summary, definition.", parseErr.Error())
		repaired, err := m.copilotRepair(opCtx, client, systemPrompt, messages, firstResp.Text, repairMsg)
		if err != nil {
			return CopilotResponse{}, apiError(http.StatusBadGateway, "copilot_invalid_output", "AI 返回的工作流草稿格式无效，请调整描述后重试")
		}
		draft = repaired
	}

	autoLayoutIfNeeded(&draft.Definition)
	issues := Validate(draft.Definition, cat)
	if len(issues) > 0 {
		issuesJSON, _ := json.Marshal(issues)
		repairMsg := fmt.Sprintf("The workflow definition failed validation with these exact issues:\n%s\nFix all validation issues while preserving the user's intent, and return ONLY the complete corrected JSON object {name, description, summary, definition}.", string(issuesJSON))
		if repaired, err := m.copilotRepair(opCtx, client, systemPrompt, messages, firstResp.Text, repairMsg); err == nil {
			autoLayoutIfNeeded(&repaired.Definition)
			draft = repaired
			issues = Validate(draft.Definition, cat)
		}
	}
	if issues == nil {
		issues = []Issue{}
	}
	draft.Issues = issues
	return draft, nil
}

func (m *Module) copilotRepair(ctx context.Context, client llm.Client, system string, history []llm.Message, prevAssistant, repairPrompt string) (CopilotResponse, error) {
	msgs := append(slices.Clone(history),
		llm.Message{Role: llm.RoleAssistant, Text: prevAssistant},
		llm.Message{Role: llm.RoleUser, Text: repairPrompt},
	)
	resp, err := client.Chat(ctx, llm.Request{
		System:   system,
		Messages: msgs,
	}, nil)
	if err != nil {
		return CopilotResponse{}, err
	}
	return extractCopilotDraft(resp.Text)
}

func (m *Module) buildCopilotCatalog(ctx context.Context, user auth.User) (Catalog, string, error) {
	cat, err := m.catalog(ctx)
	if err != nil {
		return cat, "", err
	}
	cat.PersonalTemplates = map[string]pages.PageTemplate{}

	type toolSummary struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Schema      json.RawMessage `json:"schema,omitempty"`
	}
	tools := make([]toolSummary, 0)
	for _, tool := range m.queryTools() {
		if workflowUser.Can(tool.MinRole) {
			tools = append(tools, toolSummary{
				Name:        tool.Name,
				Description: tool.Description,
				Schema:      tool.Schema,
			})
		}
	}

	type slotSummary struct {
		Key      string             `json:"key"`
		Required bool               `json:"required"`
		Sources  []pages.SlotSource `json:"sources"`
	}
	type templateSummary struct {
		Key   string        `json:"key"`
		Title string        `json:"title"`
		Slots []slotSummary `json:"slots"`
	}
	tpls := make([]templateSummary, 0)
	for _, t := range pages.Templates() {
		if t.Hidden {
			continue
		}
		slots := make([]slotSummary, 0, len(t.Slots))
		for _, s := range t.Slots {
			slots = append(slots, slotSummary{Key: s.Key, Required: s.Required, Sources: s.Sources})
		}
		tpls = append(tpls, templateSummary{Key: t.Key, Title: t.Title, Slots: slots})
	}
	if m.deps.Pages != nil && user.ID > 0 {
		if personal, pErr := m.deps.Pages.PersonalTemplates(ctx, user.ID); pErr == nil {
			for _, p := range personal {
				if m.pool != nil {
					if loaded, ok, lErr := pages.LoadTemplate(ctx, m.pool, user.ID, p.Key); lErr == nil && ok {
						emitKey := loaded.Key
						if !pages.IsCustomTemplate(emitKey) {
							if id, cut := strings.CutPrefix(p.Key, "personal:"); cut {
								emitKey = "custom:" + id
							} else {
								emitKey = p.Key
							}
						}
						cat.PersonalTemplates[p.Key] = loaded
						cat.PersonalTemplates[emitKey] = loaded
						slots := make([]slotSummary, 0, len(loaded.Slots))
						for _, s := range loaded.Slots {
							slots = append(slots, slotSummary{Key: s.Key, Required: s.Required, Sources: s.Sources})
						}
						tpls = append(tpls, templateSummary{Key: emitKey, Title: p.Name, Slots: slots})
					}
				}
			}
		}
	}

	channels := []notify.ChannelRef{}
	if m.deps.Notifier != nil {
		if chs, cErr := m.deps.Notifier.Channels(ctx); cErr == nil && chs != nil {
			channels = chs
		}
	}

	type actionSummary struct {
		ID     string                `json:"id"`
		Risk   string                `json:"risk"`
		Params []actioncatalog.Param `json:"params,omitempty"`
	}
	actList := []actionSummary{}
	if m.deps.Actions != nil {
		for _, a := range m.deps.Actions.Catalog() {
			if a.ChangeOnly {
				continue
			}
			actList = append(actList, actionSummary{ID: a.ID, Risk: a.Risk, Params: a.Params})
		}
	}
	mcpTools := []string{}
	if m.deps.MCPWriteTools != nil {
		if list, mErr := m.deps.MCPWriteTools(ctx, actions.Origin{Kind: actions.OriginWorkflow}, ""); mErr == nil {
			for _, t := range list {
				mcpTools = append(mcpTools, t.Name)
			}
		}
	}

	payload := map[string]any{
		"read_only_tools":       tools,
		"report_templates":      tpls,
		"notification_channels": channels,
		"approval_actions":      actList,
		"mcp_write_tools":       mcpTools,
	}
	raw, _ := json.Marshal(payload)
	return cat, string(raw), nil
}

func buildCopilotSystemPrompt(catalogJSON, language string) string {
	return fmt.Sprintf(`You are Picus Workflow Copilot. Generate a valid Picus workflow draft as a single raw JSON object (no markdown fences, no commentary outside JSON).

Response JSON shape:
{
  "name": "short workflow name (<= 80 chars)",
  "description": "brief workflow description",
  "summary": "concise explanation of what the workflow does",
  "definition": {
    "trigger": { ... },
    "steps": [ ... ],
    "edges": [ { "from": "trigger|<step_id>", "to": "<step_id>", "branch": "true|false (ONLY when from is a condition step)" } ],
    "notes": [ { "id": "note-1", "title": "...", "text": "...", "x": 0, "y": 0, "width": 240, "height": 100 } ]
  }
}

Strict schema rules:
1. Trigger types:
   - {"type":"manual","inputs":["param_name"]}
   - {"type":"incident","events":["created"|"reopened"|"resolved"],"severities":["P1".."P4"],"services":[]}
   - {"type":"schedule","interval_minutes":60} OR {"type":"schedule","cron":"0 9 * * 1-5","timezone":"Asia/Shanghai"} (never set both interval_minutes and cron)
2. Step fields: id (matches ^[A-Za-z0-9_-]+$, unique, never "trigger"), type, name, timeout_seconds?, retry? ({"max_attempts":1..3,"backoff_seconds":1..60}, FORBIDDEN on propose and wait), on_error? ("fail"|"continue"), join_mode? ("all"|"any"), position ({"x":0,"y":0}), config.
3. Step types & exact config fields (unknown fields are rejected):
   - query: {"tool":"<name from read_only_tools>","args":{...}}
   - condition: {"left":"{{ steps.q.output.data.n }}","op":"eq|ne|contains|not_contains|gt|lt|empty|not_empty","right":"..."} (omit right for empty/not_empty)
   - page: {"template_key":"<key from report_templates>","bindings":{"<slot>":{"ref":"workflow_step:<ancestor_query_step_id>","pick":"<optional pick>"}}}
   - ai: {"prompt":"...","skill":"optional","page":{"template_key":"optional"}}
   - notify: {"channel_id":<positive id from notification_channels>,"title":"...","text":"..."}
   - propose: {"action":"<name from approval_actions>","device_id":1,"params":{...},"reason":"..."} (or action="mcp.call" with mcp_tool & mcp_arguments)
   - wait: {"seconds":60}
4. Graph & references:
   - DAG with no cycles; every step must be reachable from "trigger".
   - References use dot notation ONLY: {{ trigger.inputs.x }}, {{ trigger.incident.title }}, {{ steps.<ancestor_id>.output.data.items.0.name }}, {{ steps.<ancestor_id>.status }}, {{ steps.<ancestor_id>.error }}.
   - Never invent tool names, template keys, action names, or channel IDs outside the provided catalog. If no notification channels exist, avoid notify steps.
5. Write name, description, summary, step names, and prompts in language: %s.

Available live catalog:
%s`, language, catalogJSON)
}

func buildCopilotUserPrompt(prompt string, current *Definition) string {
	if current == nil {
		return prompt
	}
	raw, err := json.Marshal(current)
	if err != nil {
		return prompt
	}
	return fmt.Sprintf("User request:\n%s\n\nCurrent workflow definition to update/refine:\n%s", prompt, string(raw))
}

// extractCopilotDraft strips optional markdown fences and extracts the outermost JSON object.
func extractCopilotDraft(text string) (CopilotResponse, error) {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "```") {
		if nl := strings.IndexByte(trimmed, '\n'); nl >= 0 {
			trimmed = trimmed[nl+1:]
		}
		if end := strings.LastIndex(trimmed, "```"); end >= 0 {
			trimmed = trimmed[:end]
		}
		trimmed = strings.TrimSpace(trimmed)
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start < 0 || end <= start {
		return CopilotResponse{}, fmt.Errorf("no JSON object found in model output")
	}
	var out CopilotResponse
	if err := json.Unmarshal([]byte(trimmed[start:end+1]), &out); err != nil {
		return CopilotResponse{}, err
	}
	return out, nil
}

// autoLayoutIfNeeded assigns clean left-to-right layered X/Y coordinates when positions are
// missing/zeroed or when any two nodes overlap.
func autoLayoutIfNeeded(def *Definition) {
	if def == nil || len(def.Steps) == 0 {
		return
	}
	if !needsAutoLayout(*def) {
		return
	}
	autoLayoutDefinition(def)
}

func needsAutoLayout(def Definition) bool {
	positions := make([]Position, 0, len(def.Steps)+1)
	positions = append(positions, def.Trigger.Position)
	allZero := def.Trigger.Position.X == 0 && def.Trigger.Position.Y == 0
	for _, s := range def.Steps {
		if s.Position.X != 0 || s.Position.Y != 0 {
			allZero = false
		}
		positions = append(positions, s.Position)
	}
	if allZero {
		return true
	}
	for i := range positions {
		for j := i + 1; j < len(positions); j++ {
			if math.Abs(positions[i].X-positions[j].X) < 160 && math.Abs(positions[i].Y-positions[j].Y) < 60 {
				return true
			}
		}
	}
	return false
}

// autoLayoutDefinition computes topological longest-path layers from trigger and places nodes
// left-to-right with centered vertical alignment per layer.
func autoLayoutDefinition(def *Definition) {
	known := make(map[string]bool, len(def.Steps)+1)
	known[TriggerNode] = true
	for _, s := range def.Steps {
		known[s.ID] = true
	}
	layer := map[string]int{TriggerNode: 0}
	for _, s := range def.Steps {
		layer[s.ID] = -1
	}
	// Longest-path relaxation bounded by len(Steps)+1 iterations so cycles cannot loop forever.
	for range len(def.Steps) + 1 {
		changed := false
		for _, e := range def.Edges {
			if !known[e.From] || !known[e.To] || e.To == TriggerNode {
				continue
			}
			if layer[e.From] >= 0 && layer[e.From]+1 > layer[e.To] {
				layer[e.To] = layer[e.From] + 1
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	maxLayer := 0
	for _, l := range layer {
		if l > maxLayer {
			maxLayer = l
		}
	}
	for _, s := range def.Steps {
		if layer[s.ID] < 0 {
			layer[s.ID] = maxLayer + 1
		}
	}

	// Group step indices by layer, keeping true-branch targets above false-branch targets.
	branchRank := map[string]int{}
	for _, e := range def.Edges {
		if e.Branch == "true" {
			branchRank[e.To] = -1
		} else if e.Branch == "false" && branchRank[e.To] == 0 {
			branchRank[e.To] = 1
		}
	}
	groups := map[int][]int{}
	maxGroupSize := 1
	for i, s := range def.Steps {
		l := layer[s.ID]
		groups[l] = append(groups[l], i)
		if len(groups[l]) > maxGroupSize {
			maxGroupSize = len(groups[l])
		}
	}
	for l := range groups {
		slices.SortStableFunc(groups[l], func(a, b int) int {
			ra, rb := branchRank[def.Steps[a].ID], branchRank[def.Steps[b].ID]
			if ra != rb {
				return ra - rb
			}
			return a - b
		})
	}

	totalHeight := float64(maxGroupSize-1) * copilotLayoutRowGap
	centerY := copilotLayoutMarginY + totalHeight/2
	def.Trigger.Position = Position{X: copilotLayoutMarginX, Y: centerY}
	for l, indices := range groups {
		x := copilotLayoutMarginX + float64(l)*copilotLayoutColGap
		groupHeight := float64(len(indices)-1) * copilotLayoutRowGap
		startY := centerY - groupHeight/2
		for idx, stepIdx := range indices {
			def.Steps[stepIdx].Position = Position{
				X: x,
				Y: startY + float64(idx)*copilotLayoutRowGap,
			}
		}
	}
}
