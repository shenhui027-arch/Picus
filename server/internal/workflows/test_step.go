package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/pages"
)

const (
	testStepMaxTimeout   = 60 // seconds for query, condition, page
	testStepMaxAITimeout = 90 // seconds for ai
	maxSchemaPaths       = 80
	maxSchemaDepth       = 8
	maxSampleRunes       = 80
)

// TestUpstreamOutput is one caller-supplied upstream step snapshot for POST /api/v1/workflows/test-step.
type TestUpstreamOutput struct {
	Status string `json:"status"`
	Output any    `json:"output"`
	Error  string `json:"error,omitempty"`
}

// TestStepRequest is the JSON payload for POST /api/v1/workflows/test-step.
type TestStepRequest struct {
	Step            Step                          `json:"step"`
	Trigger         any                           `json:"trigger,omitempty"`
	UpstreamOutputs map[string]TestUpstreamOutput `json:"upstream_outputs,omitempty"`
	Definition      *Definition                   `json:"definition,omitempty"`
}

// SchemaPath describes one addressable field in a step output for live reference autocomplete.
type SchemaPath struct {
	Path   string `json:"path"`
	Type   string `json:"type"`
	Sample string `json:"sample"`
}

// TestStepResponse is returned by POST /api/v1/workflows/test-step.
type TestStepResponse struct {
	Status       string         `json:"status"`
	Input        any            `json:"input"`
	Output       any            `json:"output"`
	DurationMS   int64          `json:"duration_ms"`
	ReasonCode   string         `json:"reason_code,omitempty"`
	ReasonParams map[string]any `json:"reason_params,omitempty"`
	SchemaPaths  []SchemaPath   `json:"schema_paths"`
}

func (m *Module) testStepHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body TestStepRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	resp, err := m.testStep(r.Context(), user, body)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, resp)
}

// testStep executes a single read-only step ephemerally without creating workflow_runs rows or
// triggering side effects. Propose, notify, wait and unknown step types are rejected with 400.
func (m *Module) testStep(ctx context.Context, user auth.User, req TestStepRequest) (TestStepResponse, error) {
	switch req.Step.Type {
	case StepQuery, StepCondition, StepPage, StepAI:
	default:
		return TestStepResponse{}, apiError(http.StatusBadRequest, "test_step_unsupported", "仅支持只读步骤（查询、条件、报告、AI）进行测试运行")
	}

	started := time.Now()
	var config any
	if err := decodeJSON(req.Step.Config, &config); err != nil {
		return finishTestStep(req.Step.ID, nil, failed("bad_input", map[string]any{"field": "config"}), started), nil
	}

	sc := buildTestScope(req.Trigger, req.UpstreamOutputs)
	if req.Step.Type == StepCondition {
		cfg, _ := config.(map[string]any)
		op, _ := cfg["op"].(string)
		sc.strict = op != OpEmpty && op != OpNotEmpty
	}
	resolved, err := resolveConfig(req.Step, config, sc)
	if err != nil {
		return finishTestStep(req.Step.ID, nil, resolveFailureOutcome(err), started), nil
	}
	raw, err := json.Marshal(resolved)
	if err != nil {
		return finishTestStep(req.Step.ID, resolved, failed("bad_input", map[string]any{"field": "config"}), started), nil
	}

	maxSec := testStepMaxTimeout
	if req.Step.Type == StepAI {
		maxSec = testStepMaxAITimeout
	}
	seconds := stepTimeout(req.Step)
	if seconds <= 0 || seconds > maxSec {
		seconds = maxSec
	}
	stepCtx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()

	var result outcome
	switch req.Step.Type {
	case StepCondition:
		cfg, ok := resolved.(map[string]any)
		if !ok {
			result = failed("bad_input", map[string]any{"field": "config"})
		} else {
			op, _ := cfg["op"].(string)
			result = runCondition(cfg["left"], cfg["right"], op)
		}
	case StepQuery:
		var cfg QueryConfig
		if err := decodeConfig(raw, &cfg); err != nil {
			result = badInput(err)
		} else {
			result = m.runQuery(stepCtx, cfg)
		}
	case StepPage:
		var cfg PageConfig
		if err := decodeConfig(raw, &cfg); err != nil {
			result = badInput(err)
		} else {
			result = m.dryRunPage(stepCtx, user, cfg, req.Definition, req.UpstreamOutputs)
		}
	case StepAI:
		var cfg AIConfig
		if err := decodeConfig(raw, &cfg); err != nil {
			result = badInput(err)
		} else {
			// Strictly read-only: never attach publish_page or any write tool in dry-run tests.
			cfg.Page = nil
			result = m.runAI(stepCtx, cfg, time.Duration(seconds)*time.Second)
		}
	}

	if errors.Is(stepCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		result = failed("timeout", nil)
	}
	resp := finishTestStep(req.Step.ID, resolved, result, started)
	if m.log != nil {
		m.log.Info("workflow test-step", "user", user.Username, "step_type", req.Step.Type,
			"step_id", req.Step.ID, "status", resp.Status, "duration_ms", resp.DurationMS)
	}
	return resp, nil
}

func finishTestStep(stepID string, input any, o outcome, started time.Time) TestStepResponse {
	id := strings.TrimSpace(stepID)
	if id == "" || !stepIDPattern.MatchString(id) {
		id = "step"
	}
	normalized := normalizeForSchema(o.output)
	paths := extractSchemaPaths("steps."+id+".output", normalized, maxSchemaPaths)
	resp := TestStepResponse{
		Status:       o.status,
		Input:        input,
		Output:       o.output,
		DurationMS:   time.Since(started).Milliseconds(),
		ReasonCode:   o.reasonCode,
		ReasonParams: o.reasonParams,
		SchemaPaths:  paths,
	}
	if resp.SchemaPaths == nil {
		resp.SchemaPaths = []SchemaPath{}
	}
	return resp
}

func buildTestScope(trigger any, upstream map[string]TestUpstreamOutput) scope {
	trigVal := normalizeForSchema(trigger)
	if trigVal == nil {
		trigVal = map[string]any{}
	}
	ended := make(map[string]any, len(upstream))
	for id, up := range upstream {
		status := up.Status
		if status == "" {
			status = StepSucceeded
		}
		ended[id] = map[string]any{
			"status": status,
			"output": normalizeForSchema(up.Output),
			"error":  up.Error,
		}
	}
	return scope{
		roots: map[string]any{
			"trigger":  trigVal,
			"steps":    ended,
			"run":      map[string]any{"id": int64(0)},
			"workflow": map[string]any{"id": int64(0), "name": "test"},
		},
		cut: map[string][][]string{},
	}
}

// dryRunPage expands, validates, and resolves a page template snapshot without persisting anything.
func (m *Module) dryRunPage(ctx context.Context, user auth.User, cfg PageConfig, def *Definition, upstream map[string]TestUpstreamOutput) outcome {
	problem := func(issues []pages.Issue) outcome {
		return failed("page_invalid", map[string]any{"issues": issues})
	}
	var t pages.PageTemplate
	var ok bool
	if pages.IsPersonalTemplate(cfg.TemplateKey) {
		if m.pool == nil {
			return problem([]pages.Issue{{At: "template_key", Code: "template_not_found", Hint: "请选择可访问的报告模板"}})
		}
		var err error
		t, ok, err = pages.LoadTemplate(ctx, m.pool, user.ID, cfg.TemplateKey)
		if err != nil {
			return failed("internal", nil)
		}
	} else {
		t, ok = pages.Template(cfg.TemplateKey)
	}
	if !ok {
		return problem([]pages.Issue{{At: "template_key", Code: "template_not_found", Hint: "请选择可访问的报告模板"}})
	}

	sources := m.testPageSources(def, upstream)
	doc, _, dropped, issues := pages.ExpandWorkflowTemplate(t, cfg.Bindings, sources)
	if len(issues) > 0 {
		return problem(issues)
	}
	language := m.deps.ReportLanguage
	if !agent.KnownLanguage(language) {
		language = agent.DefaultLanguage
	}
	doc, err := pages.Validate(doc, language)
	if err != nil {
		var issue pages.Issue
		if errors.As(err, &issue) {
			return problem([]pages.Issue{issue})
		}
		return failed("internal", nil)
	}
	snapshot, err := pages.ResolveValidated(doc, sources)
	if err != nil {
		var issue pages.Issue
		if errors.As(err, &issue) {
			return problem([]pages.Issue{issue})
		}
		return failed("internal", nil)
	}
	if dropped == nil {
		dropped = []string{}
	}
	return outcome{
		status: StepSucceeded,
		output: map[string]any{
			"dry_run":          true,
			"template_key":     t.Key,
			"template_version": t.Version,
			"snapshot":         snapshot,
			"dropped":          dropped,
		},
	}
}

func (m *Module) testPageSources(def *Definition, upstream map[string]TestUpstreamOutput) map[string]pages.Source {
	kinds := map[string]string{}
	if def != nil {
		for _, s := range def.Steps {
			var q QueryConfig
			if s.Type == StepQuery && decodeConfig(s.Config, &q) == nil {
				kinds[s.ID] = q.Tool
			}
		}
	}
	sources := map[string]pages.Source{}
	tools := m.queryTools()
	for id, up := range upstream {
		if up.Status != "" && up.Status != StepSucceeded {
			continue
		}
		kind := kinds[id]
		if kind == "" {
			continue
		}
		rawOut, err := json.Marshal(up.Output)
		if err != nil {
			continue
		}
		var out struct {
			Summary string          `json:"summary"`
			Data    json.RawMessage `json:"data"`
		}
		if json.Unmarshal(rawOut, &out) != nil || len(out.Data) == 0 || out.Data[0] != '{' {
			continue
		}
		for _, tool := range tools {
			if tool.Name == kind && workflowUser.Can(tool.MinRole) {
				ref := workflowStepRef + id
				sources[ref] = pages.Source{
					Ref:        ref,
					Kind:       kind,
					MinRole:    tool.MinRole,
					SourceType: "workflow",
					Summary:    out.Summary,
					Result:     out.Data,
				}
				break
			}
		}
	}
	return sources
}

// normalizeForSchema round-trips arbitrary Go structs/maps through JSON with UseNumber so
// extractSchemaPaths and resolveValue see a consistent JSON value tree.
func normalizeForSchema(v any) any {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var decoded any
	if err := decodeJSON(raw, &decoded); err != nil {
		return v
	}
	return decoded
}

// extractSchemaPaths recursively flattens up to limit leaf and container paths of value using
// valid Picus dot-separated reference syntax (e.g. steps.q.output.data.items.0.service).
func extractSchemaPaths(prefix string, value any, limit int) []SchemaPath {
	if value == nil || limit <= 0 {
		return []SchemaPath{}
	}
	out := make([]SchemaPath, 0, min(limit, 16))
	var walk func(path string, v any, depth int, isRoot bool)
	walk = func(path string, v any, depth int, isRoot bool) {
		if len(out) >= limit || depth > maxSchemaDepth {
			return
		}
		switch cur := v.(type) {
		case map[string]any:
			if !isRoot {
				out = append(out, SchemaPath{
					Path:   path,
					Type:   "object",
					Sample: fmt.Sprintf("{%d keys}", len(cur)),
				})
				if len(out) >= limit {
					return
				}
			}
			for _, key := range sortedNames(cur) {
				if len(out) >= limit {
					return
				}
				if !pathSegmentPattern.MatchString(key) {
					continue
				}
				walk(path+"."+key, cur[key], depth+1, false)
			}
		case []any:
			if !isRoot {
				out = append(out, SchemaPath{
					Path:   path,
					Type:   "array",
					Sample: fmt.Sprintf("[%d items]", len(cur)),
				})
				if len(out) >= limit {
					return
				}
			}
			if len(cur) > 0 {
				walk(path+".0", cur[0], depth+1, false)
			}
		case string:
			out = append(out, SchemaPath{Path: path, Type: "string", Sample: truncateSample(cur, maxSampleRunes)})
		case json.Number:
			out = append(out, SchemaPath{Path: path, Type: "number", Sample: truncateSample(string(cur), maxSampleRunes)})
		case float64, float32, int, int64, int32, uint, uint64:
			out = append(out, SchemaPath{Path: path, Type: "number", Sample: truncateSample(fmt.Sprint(cur), maxSampleRunes)})
		case bool:
			out = append(out, SchemaPath{Path: path, Type: "boolean", Sample: strconv.FormatBool(cur)})
		case nil:
			out = append(out, SchemaPath{Path: path, Type: "null", Sample: "null"})
		}
	}
	walk(prefix, value, 0, true)
	return out
}

func truncateSample(s string, maxRunes int) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "…"
}
