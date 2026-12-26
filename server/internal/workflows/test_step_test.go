package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/pages"
)

func TestTestStepQueryAndSchemaPaths(t *testing.T) {
	m := &Module{
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		deps: Deps{
			Tools: []agent.Tool{{
				Name:    "list_services",
				MinRole: "viewer",
				Run: func(_ context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
					var args struct {
						Env string `json:"env"`
					}
					_ = json.Unmarshal(raw, &args)
					return agent.ToolResult{
						Summary: "2 services in " + args.Env,
						Content: `{"env":"` + args.Env + `","count":2,"items":[{"service":"checkout","healthy":true,"note":"` + strings.Repeat("x", 120) + `"}]}`,
					}, nil
				},
			}},
		},
	}

	reqBody := TestStepRequest{
		Step: Step{
			ID:     "svc",
			Type:   StepQuery,
			Config: cfg(QueryConfig{Tool: "list_services", Args: map[string]any{"env": "{{ trigger.inputs.env }}"}}),
		},
		Trigger: map[string]any{"type": TriggerManual, "inputs": map[string]any{"env": "prod"}},
	}
	raw, _ := json.Marshal(reqBody)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/test-step", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	m.testStepHTTP(rec, req, operatorUser)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp TestStepResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != StepSucceeded {
		t.Fatalf("status = %q reason=%q params=%v", resp.Status, resp.ReasonCode, resp.ReasonParams)
	}

	// Check schema_paths extraction, valid reference syntax, and sample truncation.
	pathMap := map[string]SchemaPath{}
	for _, p := range resp.SchemaPaths {
		pathMap[p.Path] = p
		if refs, ok := parseRefs("{{ " + p.Path + " }}"); !ok || len(refs) != 1 {
			t.Errorf("emitted schema path %q is not a valid workflow reference", p.Path)
		}
	}
	if sp, ok := pathMap["steps.svc.output.data.items.0.service"]; !ok || sp.Type != "string" || sp.Sample != "checkout" {
		t.Errorf("missing/unexpected service path: %+v (all=%+v)", sp, resp.SchemaPaths)
	}
	if sp, ok := pathMap["steps.svc.output.data.count"]; !ok || sp.Type != "number" || sp.Sample != "2" {
		t.Errorf("missing/unexpected count path: %+v", sp)
	}
	if sp, ok := pathMap["steps.svc.output.data.items.0.note"]; !ok || !strings.HasSuffix(sp.Sample, "…") {
		t.Errorf("expected long sample to be truncated: %+v", sp)
	}
}

func TestTestStepConditionWithUpstreamError(t *testing.T) {
	m := &Module{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	reqBody := TestStepRequest{
		Step: Step{
			ID:     "cond",
			Type:   StepCondition,
			Config: cfg(ConditionConfig{Left: "{{ steps.q.error }}", Op: OpContains, Right: "timeout"}),
		},
		UpstreamOutputs: map[string]TestUpstreamOutput{
			"q": {Status: StepFailed, Error: "tool_error: upstream timeout"},
		},
	}
	resp, err := m.testStep(context.Background(), operatorUser, reqBody)
	if err != nil {
		t.Fatalf("testStep: %v", err)
	}
	if resp.Status != StepSucceeded {
		t.Fatalf("status = %q reason=%q", resp.Status, resp.ReasonCode)
	}
	out, _ := resp.Output.(map[string]any)
	if out["result"] != true {
		t.Fatalf("condition result = %v, want true", out["result"])
	}
}

func TestTestStepPageDryRunDoesNotPersist(t *testing.T) {
	m := &Module{
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		deps: Deps{
			Tools: []agent.Tool{{
				Name:    briefSecurity,
				MinRole: "viewer",
				Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
					return agent.ToolResult{}, nil
				},
			}},
		},
	}
	// Note: m.pool and m.deps.Pages are intentionally nil -> proves zero DB persistence occurs.
	def := Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{
			{ID: "sec", Type: StepQuery, Config: cfg(QueryConfig{Tool: briefSecurity})},
			{ID: "pg", Type: StepPage, Config: cfg(PageConfig{
				TemplateKey: "security-posture",
				Bindings: map[string]pages.TemplateBinding{
					"critical": {Ref: "workflow_step:sec", Pick: "critical"},
					"high":     {Ref: "workflow_step:sec", Pick: "high"},
					"fixed":    {Ref: "workflow_step:sec", Pick: "fixed"},
					"scanned":  {Ref: "workflow_step:sec", Pick: "scanned"},
					"progress": {Ref: "workflow_step:sec", Pick: "categories"},
					"findings": {Ref: "workflow_step:sec", Pick: "rows"},
				},
			})},
		},
		Edges: []Edge{{From: TriggerNode, To: "sec"}, {From: "sec", To: "pg"}},
	}
	resp, err := m.testStep(context.Background(), operatorUser, TestStepRequest{
		Step:       def.Steps[1],
		Definition: &def,
		UpstreamOutputs: map[string]TestUpstreamOutput{
			"sec": {
				Status: StepSucceeded,
				Output: map[string]any{
					"summary": "security ok",
					"data": map[string]any{
						"critical": 1, "high": 2, "fixed": 3, "scanned": 4,
						"categories": []any{map[string]any{"name": "fixed", "value": 3}},
						"rows":       []any{map[string]any{"host": "h1", "rule": "r1", "severity": "high", "status": "open", "title": "t1"}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("testStep page dry-run: %v", err)
	}
	if resp.Status != StepSucceeded {
		t.Fatalf("page dry-run failed: status=%q reason=%q params=%+v", resp.Status, resp.ReasonCode, resp.ReasonParams)
	}
	out, _ := resp.Output.(map[string]any)
	if out["dry_run"] != true || out["template_key"] != "security-posture" || out["snapshot"] == nil {
		t.Fatalf("unexpected page dry-run output: %+v", out)
	}
}

func TestTestStepRejectsUnsafeTypes(t *testing.T) {
	m := &Module{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, stepType := range []string{StepPropose, StepNotify, StepWait, "unknown_type"} {
		t.Run(stepType, func(t *testing.T) {
			raw, _ := json.Marshal(TestStepRequest{
				Step: Step{ID: "s1", Type: stepType, Config: json.RawMessage(`{}`)},
			})
			req := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/test-step", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			m.testStepHTTP(rec, req, operatorUser)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("type %s: status = %d, want 400 (body=%s)", stepType, rec.Code, rec.Body.String())
			}
			var errBody struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
				t.Fatal(err)
			}
			if errBody.Code != "workflows.test_step_unsupported" {
				t.Fatalf("type %s: code = %q, want workflows.test_step_unsupported", stepType, errBody.Code)
			}
		})
	}
}

func TestExtractSchemaPathsCapsAtLimit(t *testing.T) {
	obj := map[string]any{}
	for i := 0; i < 120; i++ {
		obj["k_"+strings.Repeat("a", 1)+string(rune('a'+(i%26)))+string(rune('0'+(i/26)))] = i
	}
	paths := extractSchemaPaths("steps.q.output", obj, maxSchemaPaths)
	if len(paths) != maxSchemaPaths {
		t.Fatalf("len(paths) = %d, want %d", len(paths), maxSchemaPaths)
	}
}

func TestTestStepPageDryRunSupportsCustomTemplate(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	var ownerID, otherID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO users(username, password_hash, role)
		VALUES ('ts-ctpl-owner', 'unused', 'operator') RETURNING id`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO users(username, password_hash, role)
		VALUES ('ts-ctpl-other', 'unused', 'operator') RETURNING id`).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM page_templates WHERE owner_id IN ($1, $2)`, ownerID, otherID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM users WHERE id IN ($1, $2)`, ownerID, otherID)
	})

	spec := pages.CustomTemplateLayout{
		LayoutPreset: "standard",
		Slots: []pages.TemplateSlot{
			{Key: "qps", Label: "QPS", Required: true, Sources: []pages.SlotSource{{Kind: "query_promql", Pick: "series"}}},
		},
		Blocks: []pages.TemplateBlock{
			{Key: "qps_chart", Type: "chart", Kind: "line", Title: "QPS 趋势", Width: "full", Slots: []string{"qps"}},
		},
		Cover: []string{"qps_chart"},
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var personalID, platformID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO page_templates
		(owner_id, name, category, scope, theme, template_key, template_version, bindings, layout_spec)
		VALUES ($1, 'DryRun Personal', 'analysis', 'personal', 'auto', 'general-analysis', 1, '{}', $2) RETURNING id`,
		ownerID, specJSON).Scan(&personalID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO page_templates
		(owner_id, name, category, scope, theme, template_key, template_version, bindings, layout_spec)
		VALUES ($1, 'DryRun Platform', 'analysis', 'platform', 'auto', 'general-analysis', 1, '{}', $2) RETURNING id`,
		ownerID, specJSON).Scan(&platformID); err != nil {
		t.Fatal(err)
	}

	m := &Module{
		pool: testPool,
		log:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		deps: Deps{
			Tools: []agent.Tool{{Name: "query_promql", MinRole: "viewer", ReadOnly: true}},
		},
	}
	runDry := func(u auth.User, tplKey string) TestStepResponse {
		t.Helper()
		def := Definition{
			Trigger: Trigger{Type: TriggerManual},
			Steps: []Step{
				{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "query_promql"})},
				{ID: "pg", Type: StepPage, Config: cfg(PageConfig{
					TemplateKey: tplKey,
					Bindings:    map[string]pages.TemplateBinding{"qps": {Ref: "workflow_step:q", Pick: "series"}},
				})},
			},
			Edges: []Edge{{From: TriggerNode, To: "q"}, {From: "q", To: "pg"}},
		}
		resp, err := m.testStep(ctx, u, TestStepRequest{
			Step:       def.Steps[1],
			Definition: &def,
			UpstreamOutputs: map[string]TestUpstreamOutput{
				"q": {
					Status: StepSucceeded,
					Output: map[string]any{
						"summary": "1 series",
						"data": map[string]any{
							"mode": "range",
							"series": []any{map[string]any{
								"labels":  map[string]any{"service": "checkout"},
								"last":    42,
								"samples": []any{[]any{1763956800000, 40}, []any{1763956860000, 42}},
							}},
						},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("testStep: %v", err)
		}
		return resp
	}

	owner := auth.User{ID: ownerID, Username: "ts-ctpl-owner", Role: "operator"}
	other := auth.User{ID: otherID, Username: "ts-ctpl-other", Role: "operator"}
	personalKey := fmt.Sprintf("custom:%d", personalID)
	platformKey := fmt.Sprintf("custom:%d", platformID)

	// Owner dry-runs personal custom:<id> cleanly.
	resp := runDry(owner, personalKey)
	out, _ := resp.Output.(map[string]any)
	if resp.Status != StepSucceeded || out["dry_run"] != true || out["template_key"] != personalKey || out["snapshot"] == nil {
		t.Fatalf("owner personal custom dry-run failed: status=%q reason=%q params=%+v out=%+v", resp.Status, resp.ReasonCode, resp.ReasonParams, out)
	}

	// Non-owner cannot dry-run another user's private custom:<id>.
	denied := runDry(other, personalKey)
	if denied.Status != StepFailed || denied.ReasonCode != "page_invalid" {
		t.Fatalf("other user should fail on private custom template: %+v", denied)
	}

	// Non-owner CAN dry-run platform custom:<id>.
	shared := runDry(other, platformKey)
	sharedOut, _ := shared.Output.(map[string]any)
	if shared.Status != StepSucceeded || sharedOut["dry_run"] != true || sharedOut["template_key"] != platformKey {
		t.Fatalf("other user platform custom dry-run failed: status=%q reason=%q params=%+v", shared.Status, shared.ReasonCode, shared.ReasonParams)
	}
}
