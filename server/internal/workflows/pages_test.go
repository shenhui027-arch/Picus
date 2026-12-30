package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/pages"
)

func TestBriefActivityIncludesManagedApprovalsOnlyForAdmin(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	var deviceID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO devices (name) VALUES ('brief-managed-approval') RETURNING id`).Scan(&deviceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), `DELETE FROM devices WHERE id = $1`, deviceID); err != nil {
			t.Error(err)
		}
	})
	if _, err := testPool.Exec(ctx, `WITH target AS (
		INSERT INTO managed_targets (kind, device_id, created_by, updated_by) VALUES ('alertmanager', $1, 'alice', 'alice') RETURNING id)
		INSERT INTO managed_deliveries (target_id, sha256, size, status, "trigger", requested_by)
		SELECT id, 'digest', 20, 'pending', 'manual', 'alice' FROM target`, deviceID); err != nil {
		t.Fatal(err)
	}
	tools := BriefReadTools(testPool, "UTC")
	activity := tools[slices.IndexFunc(tools, func(tool agent.Tool) bool { return tool.Name == briefActivity })]
	count := func(role string) int {
		t.Helper()
		result, err := activity.Run(ctx, auth.User{Role: role}, json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		var data struct {
			Approvals int `json:"approvals"`
		}
		if err := json.Unmarshal([]byte(result.Content), &data); err != nil {
			t.Fatal(err)
		}
		return data.Approvals
	}
	if viewer, operator, admin := count("viewer"), count("operator"), count("admin"); viewer != operator || admin != operator+1 {
		t.Fatalf("pending approval counts: viewer %d, operator %d, admin %d", viewer, operator, admin)
	}
}

func briefTestTools(t *testing.T, alerts *int) []agent.Tool {
	t.Helper()
	const window = `"window":{"start":"2026-10-26T16:00:00Z","end":"2026-11-25T16:00:00Z"}`
	var trend []string
	for day := 1; day <= 30; day++ {
		for _, severity := range []string{"P1", "P2", "P3", "P4"} {
			value := 0
			if day == 30 && severity == "P2" {
				value = 1
			}
			trend = append(trend, fmt.Sprintf(`{"label":"D%02d","series":%q,"value":%d,"unit":"count"}`, day, severity, value))
		}
	}
	return []agent.Tool{
		{Name: briefActivity, MinRole: "viewer", ReadOnly: true, Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: fmt.Sprintf(`{"alerts":%d,"active_incidents":2,"approvals":3,"categories":[{"label":"11-24","value":2,"unit":"count"}]}`, *alerts)}, nil
		}},
		{Name: "get_service_overview", MinRole: "viewer", ReadOnly: true, Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{"services":[{"name":"checkout","status":"degraded","error_rate":0.03,"p99_seconds":0.5}]}`}, nil
		}},
		{Name: "query_promql", MinRole: "viewer", ReadOnly: true, Run: func(_ context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
			var q struct {
				Query   string `json:"query"`
				Instant bool   `json:"instant"`
			}
			if err := json.Unmarshal(args, &q); err != nil {
				return agent.ToolResult{}, err
			}
			if _, err := parser.ParseExpr(q.Query); err != nil {
				t.Errorf("invalid preset PromQL: %v", err)
				return agent.ToolResult{}, err
			}
			if q.Instant {
				return agent.ToolResult{Content: fmt.Sprintf(`{"mode":"instant","query":%q,"items":[{"labels":{"instance":"edge-1","__name__":"picus_waterline_pct"},"value":70}]}`, q.Query)}, nil
			}
			return agent.ToolResult{Content: fmt.Sprintf(`{"mode":"range","query":%q,"series":[{"labels":{"instance":"edge-1","__name__":"picus_waterline_pct"},"last":70,"samples":[[1763956800000,60],[1763956860000,70]]}]}`, q.Query)}, nil
		}},
		{Name: briefSecurity, MinRole: "viewer", ReadOnly: true, Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{"critical":1,"high":1,"fixed":2,"scanned":4,"categories":[{"label":"open","value":2},{"label":"fixed","value":2}],"rows":[{"host":"edge-1","severity":"critical","status":"open","title":"Configuration finding"}]}`}, nil
		}},
		{Name: briefMonth, MinRole: "viewer", ReadOnly: true, Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{` + window + `,"incidents":1,"previous_incidents":0,
				"recover_minutes":8,"previous_recover_minutes":null,"detect_minutes":null,"previous_detect_minutes":null,
				"adoption_pct":null,"previous_adoption_pct":null,"compression_ratio":2.5,"previous_compression_ratio":1.5,
				"categories":[` + strings.Join(trend, ",") + `],
				"rows":[{"title":"Error rate increased","severity":"P2","service":"checkout","duration_minutes":8,
					"root_cause":null,"postmortem":"draft","status":"resolved"}],"total":1}`}, nil
		}},
		{Name: briefMonthServices, MinRole: "viewer", ReadOnly: true, Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{` + window + `,"categories":[{"label":"checkout","value":1,"unit":"count"}]}`}, nil
		}},
		{Name: briefMonthRules, MinRole: "viewer", ReadOnly: true, Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{` + window + `,"categories":[{"label":"HighErrorRate","value":1,"unit":"count"}]}`}, nil
		}},
		{Name: briefMonthActions, MinRole: "viewer", ReadOnly: true, Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{` + window + `,"rows":[{"text":"Add canary checks","owner":"","status":"open","incident":"Error rate increased"}],"total":1}`}, nil
		}},
	}
}

func TestBriefPresetsResolveFromTheirQuerySteps(t *testing.T) {
	alerts := 4
	tools := append(briefTestTools(t, &alerts), agent.Tool{
		Name: briefHostDisk, MinRole: "viewer", ReadOnly: true,
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{"categories":[{"label":"edge-1 · /data","value":70,"unit":"%"}]}`}, nil
		},
	})
	m := &Module{deps: Deps{Tools: tools}}
	for _, preset := range briefTemplates("en") {
		t.Run(preset.Key, func(t *testing.T) {
			def := preset.Definition
			if issues := Validate(def, m.definitionCatalog()); len(issues) != 0 {
				t.Fatal(issues)
			}
			var steps []RunStep
			for _, step := range def.Steps[:len(def.Steps)-1] {
				var cfg QueryConfig
				if err := decodeConfig(step.Config, &cfg); err != nil || cfg.Args == nil {
					t.Fatalf("query %s must have an argument object: %s (%v)", step.ID, step.Config, err)
				}
				result := m.runQuery(context.Background(), cfg)
				if result.status != StepSucceeded {
					t.Fatalf("%s: %+v", step.ID, result)
				}
				steps = append(steps, RunStep{StepID: step.ID, Type: StepQuery, Status: result.status, Output: exampleConfig(result.output)})
			}
			node := def.Steps[len(def.Steps)-1]
			var cfg PageConfig
			if err := decodeConfig(node.Config, &cfg); err != nil {
				t.Fatal(err)
			}
			sources := m.pageSources(Run{ID: 12, WorkflowID: 8}, def, node.ID, steps)
			tpl, _ := pages.Template(cfg.TemplateKey)
			doc, _, dropped, issues := pages.ExpandWorkflowTemplate(tpl, cfg.Bindings, sources)
			if len(issues) != 0 || len(dropped) != 0 {
				t.Fatalf("issues=%v dropped=%v", issues, dropped)
			}
			snapshot, err := pages.Resolve(doc, "en", sources)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range snapshot.Blocks {
				if b.State != "ok" {
					t.Errorf("panel %s: state %s", b.Key, b.State)
				}
			}
			if len(snapshot.Blocks) < 3 {
				t.Fatalf("incomplete brief: %+v", snapshot.Blocks)
			}
			if preset.Key == "monthly-ops-review" {
				i := slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "compression" })
				if i < 0 || snapshot.Blocks[i].TitleKey != "pages.panels.alertCompression" {
					t.Fatal("missing alert compression ratio in monthly report")
				}
				pairs := snapshot.Blocks[i].Data.(map[string]any)["pairs"].([]map[string]any)
				if len(pairs) != 2 || pairs[0]["field"].(pages.ResolvedField).Value != 2.5 || pairs[1]["field"].(pages.ResolvedField).Value != 1.5 {
					t.Fatalf("compression ratios: %+v", pairs)
				}
				delete(cfg.Bindings, "compression")
				delete(cfg.Bindings, "previous_compression")
				_, legacy, _, issues := pages.ExpandWorkflowTemplate(tpl, cfg.Bindings, sources)
				if len(issues) != 0 || legacy["compression"].Pick != "compression_ratio" || legacy["previous_compression"].Pick != "previous_compression_ratio" {
					t.Fatalf("compression bindings for a saved workflow: %v, issues=%v", legacy, issues)
				}
			}
			if preset.Key == "capacity-forecast" {
				if tpl.Version != 2 {
					t.Fatalf("capacity template version = %d, want 2", tpl.Version)
				}
				for _, want := range []struct{ key, kind string }{{"waterline", "gauge"}, {"trend", "area"}} {
					if !slices.ContainsFunc(doc.Blocks, func(b pages.Block) bool { return b.Key == want.key && b.Kind == want.kind }) {
						t.Errorf("missing %s chart %q", want.kind, want.key)
					}
				}
				ref := cfg.Bindings["waterline"].Ref
				observed := sources[ref]
				empty := observed
				empty.Result = json.RawMessage(`{"mode":"range","series_total":0,"series":[]}`)
				sources[ref] = empty
				_, _, dropped, issues := pages.ExpandWorkflowTemplate(tpl, cfg.Bindings, sources)
				sources[ref] = observed
				if len(issues) != 0 || !slices.Equal(dropped, []string{"waterline", "trend"}) {
					t.Fatalf("empty peak query: issues=%v dropped=%v", issues, dropped)
				}
			}
			slot := tpl.Slots[0].Key
			binding := cfg.Bindings[slot]
			delete(cfg.Bindings, slot)
			node.Config = exampleConfig(cfg)
			def.Steps[len(def.Steps)-1] = node
			problems := Validate(def, m.definitionCatalog())
			if len(problems) != 1 || problems[0].Field != "bindings."+slot || problems[0].Code != "template_slot_required" {
				t.Fatalf("missing slot: %v", problems)
			}
			cfg.Bindings[slot] = binding
			delete(sources, binding.Ref)
			_, _, _, issues = pages.ExpandWorkflowTemplate(tpl, cfg.Bindings, sources)
			for _, issue := range issues {
				if issue.At == "bindings."+slot && issue.Code == "ref_not_found" {
					return
				}
			}
			t.Fatalf("missing upstream output: %v", issues)
		})
	}
}

func TestWorkflowAIPageSchema(t *testing.T) {
	m := &Module{deps: Deps{Pages: pages.New(nil, nil, 180, 20)}}
	var receipt atomic.Pointer[pages.Receipt]
	tool := m.workflowPageTool(context.Background(), Run{}, "ai", AIPageConfig{TemplateKey: "trend-comparison"}, nil, &receipt)
	for _, tc := range []struct{ input, code string }{
		{`{"template_key":"trend-comparison","bindings":{},"blocks":[]}`, "schema_invalid"},
		{`{"template_key":"general-analysis","bindings":{}}`, "template_not_found"},
		{`{"template_key":"custom:42","bindings":{}}`, "template_not_found"},
		{`{"template_key":"trend-comparison","bindings":{"series":"m99:E1"}}`, "ref_not_found"},
	} {
		result, err := tool.RunWithSteps(context.Background(), workflowUser, json.RawMessage(tc.input), nil)
		if err != nil || !result.Rejected || !strings.Contains(result.Content, tc.code) || receipt.Load() != nil {
			t.Fatalf("%s: %+v, %v", tc.input, result, err)
		}
	}

	// Unpinned AI publish_page must block both personal:<id> and custom:<id>.
	unpinned := m.workflowPageTool(context.Background(), Run{}, "ai", AIPageConfig{}, nil, &receipt)
	for _, key := range []string{"personal:42", "custom:42"} {
		input := fmt.Sprintf(`{"template_key":%q,"bindings":{}}`, key)
		result, err := unpinned.RunWithSteps(context.Background(), workflowUser, json.RawMessage(input), nil)
		if err != nil || !result.Rejected || !strings.Contains(result.Content, "template_not_found") || receipt.Load() != nil {
			t.Fatalf("unpinned %s: %+v, %v", key, result, err)
		}
	}
}

func TestWorkflowValidationLoadsCustomTemplates(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	var ownerID, otherID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO users(username, password_hash, role)
		VALUES ('wf-ctpl-owner', 'unused', 'operator') RETURNING id`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO users(username, password_hash, role)
		VALUES ('wf-ctpl-other', 'unused', 'operator') RETURNING id`).Scan(&otherID); err != nil {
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
			{Key: "qps_chart", Type: "chart", Kind: "line", Title: "QPS", Width: "full", Slots: []string{"qps"}},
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
		VALUES ($1, 'Personal Custom', 'analysis', 'personal', 'auto', 'general-analysis', 1, '{}', $2) RETURNING id`,
		ownerID, specJSON).Scan(&personalID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO page_templates
		(owner_id, name, category, scope, theme, template_key, template_version, bindings, layout_spec)
		VALUES ($1, 'Platform Custom', 'analysis', 'platform', 'auto', 'general-analysis', 1, '{}', $2) RETURNING id`,
		ownerID, specJSON).Scan(&platformID); err != nil {
		t.Fatal(err)
	}
	personalKey := fmt.Sprintf("custom:%d", personalID)
	platformKey := fmt.Sprintf("custom:%d", platformID)

	m := &Module{
		pool: testPool,
		deps: Deps{
			Tools: []agent.Tool{{Name: "query_promql", MinRole: "viewer", ReadOnly: true}},
		},
	}
	makeDef := func(tplKey string) Definition {
		return Definition{
			Trigger: Trigger{Type: TriggerManual},
			Steps: []Step{
				{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "query_promql", Args: map[string]any{"query": "up"}})},
				{ID: "pg", Type: StepPage, Config: cfg(PageConfig{
					TemplateKey: tplKey,
					Bindings:    map[string]pages.TemplateBinding{"qps": {Ref: "workflow_step:q", Pick: "series"}},
				})},
				{ID: "ai", Type: StepAI, Config: cfg(AIConfig{
					Prompt: "summarize",
					Page:   &AIPageConfig{TemplateKey: tplKey},
				})},
			},
			Edges: []Edge{{From: TriggerNode, To: "q"}, {From: "q", To: "pg"}, {From: "q", To: "ai"}},
		}
	}

	// Owner can validate a workflow using their personal custom:<id>.
	cat := m.definitionCatalog()
	personalDef := makeDef(personalKey)
	if err := m.loadPersonalTemplates(ctx, testPool, &cat, personalDef, ownerID); err != nil {
		t.Fatal(err)
	}
	if issues := Validate(personalDef, cat); len(issues) != 0 {
		t.Fatalf("owner personal custom template validation failed: %+v", issues)
	}

	// Another user must NOT see the owner's private personal custom:<id>.
	cat = m.definitionCatalog()
	if err := m.loadPersonalTemplates(ctx, testPool, &cat, personalDef, otherID); err != nil {
		t.Fatal(err)
	}
	issues := Validate(personalDef, cat)
	if len(issues) != 2 || issues[0].Code != "template_not_found" || issues[1].Code != "template_not_found" {
		t.Fatalf("other user should get template_not_found for page and ai steps, got: %+v", issues)
	}

	// Platform custom:<id> is visible to other users AND to platform-level ownerID=0.
	platformDef := makeDef(platformKey)
	for _, uid := range []int64{otherID, 0} {
		cat = m.definitionCatalog()
		if err := m.loadPersonalTemplates(ctx, testPool, &cat, platformDef, uid); err != nil {
			t.Fatal(err)
		}
		if issues := Validate(platformDef, cat); len(issues) != 0 {
			t.Fatalf("uid=%d platform custom template validation failed: %+v", uid, issues)
		}
	}
}

func TestDailyBriefPresetHasDistinctWorkflowName(t *testing.T) {
	for lang, legacyName := range map[string]string{"zh-CN": "每日健康简报", "zh-TW": "每日健康簡報", "en": "Daily health brief"} {
		preset := briefTemplates(lang)[0]
		page := preset.Definition.Steps[len(preset.Definition.Steps)-1]
		if preset.Key != "daily-health-brief" || preset.Name == legacyName || page.Name != legacyName {
			t.Errorf("%s: preset %q (%s), page step %q", lang, preset.Name, preset.Key, page.Name)
		}
	}
}

func TestBriefPresetEnableIsIdempotentAcrossLocales(t *testing.T) {
	ctx := context.Background()
	alerts := 0
	e := newEnvWith(t, func(e *env, d *Deps) {
		d.Tools = briefTestTools(t, &alerts)
		d.Pages = pages.New(testPool, e.log, 180, 20)
	})
	preset := briefTemplates("zh-CN")[0]
	custom, err := e.m.save(ctx, adminUser, 0, preset.Name, preset.Description, preset.Definition, nil, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := func(lang string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/templates/"+preset.Key+"/enable?lang="+lang, nil)
		req.SetPathValue("key", preset.Key)
		response := httptest.NewRecorder()
		e.m.enableTemplateHTTP(response, req, adminUser)
		return response
	}
	responses := make(chan *httptest.ResponseRecorder, 2)
	for _, lang := range []string{"zh-CN", "en"} {
		go func() { responses <- request(lang) }()
	}
	first, second := <-responses, <-responses
	if first.Code == http.StatusOK {
		first, second = second, first
	}
	if first.Code != http.StatusCreated || second.Code != http.StatusOK {
		t.Fatalf("enable responses: %d %s, %d %s", first.Code, first.Body, second.Code, second.Body)
	}
	var created, existing Workflow
	if json.Unmarshal(first.Body.Bytes(), &created) != nil || json.Unmarshal(second.Body.Bytes(), &existing) != nil ||
		created.ID == 0 || created.ID == custom.ID || existing.ID != created.ID || !existing.Enabled || existing.PresetKey != preset.Key {
		t.Fatalf("enable workflow: created %+v, existing %+v, custom %d", created, existing, custom.ID)
	}
	if _, err := e.m.save(ctx, adminUser, created.ID, "renamed", created.Description, *created.Definition, nil, created.Version, &created.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.setEnabled(ctx, adminUser, created.ID, false, created.Version); err != nil {
		t.Fatal(err)
	}
	response := request("zh-TW")
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &existing) != nil ||
		existing.ID != created.ID || existing.Name != "renamed" || existing.PresetKey != preset.Key || existing.Enabled || existing.NextRunAt != nil {
		t.Fatalf("look up renamed, disabled preset: %d %s", response.Code, response.Body)
	}
	items, err := listWorkflows(ctx, testPool)
	if err != nil || len(items) != 2 {
		t.Fatalf("want one custom workflow and one preset, got %+v: %v", items, err)
	}
}

func TestBriefPresetPublicationAndRetry(t *testing.T) {
	ctx := context.Background()
	alerts := 4
	e := newEnvWith(t, func(e *env, d *Deps) {
		d.Tools = briefTestTools(t, &alerts)
		d.Pages = pages.New(testPool, e.log, 180, 20)
	})
	if _, err := testPool.Exec(ctx, `INSERT INTO devices (name, metrics, last_seen_at) VALUES
		('brief-disk-small', jsonb_build_object('at', now(), 'disk_percent', 22, 'disk_mountpoint', '/'), now()),
		('brief-disk-large', jsonb_build_object('at', now(), 'disk_percent', 78.5, 'disk_mountpoint', '/data'), now()),
		('brief-disk-offline', jsonb_build_object('at', now(), 'disk_percent', 99), now() - interval '1 day'),
		('brief-disk-stale', jsonb_build_object('at', now() - interval '1 day', 'disk_percent', 98), now()),
		('brief-disk-undated', '{"disk_percent":97}', now()),
		('brief-disk-missing', jsonb_build_object('at', now(), 'disk_percent', null), now())`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(ctx, `DELETE FROM devices WHERE name LIKE 'brief-disk-%'`); err != nil {
			t.Error(err)
		}
	})
	for _, preset := range briefTemplates("en") {
		t.Run(preset.Key, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/templates/"+preset.Key+"/enable?lang=en", nil)
			req.SetPathValue("key", preset.Key)
			response := httptest.NewRecorder()
			e.m.enableTemplateHTTP(response, req, adminUser)
			var w Workflow
			if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &w) != nil || !w.Enabled || w.NextRunAt == nil {
				t.Fatalf("enable: %d %s", response.Code, response.Body)
			}
			run := e.runManually(w)
			e.start(run.ID, RunSucceeded)
			var got pages.Receipt
			readReceipt := func() pages.Receipt {
				t.Helper()
				var r pages.Receipt
				err := testPool.QueryRow(ctx, `SELECT output FROM workflow_run_steps
					WHERE run_id = $1 AND step_id = 'page' AND status = 'succeeded'`, run.ID).Scan(&r)
				if err != nil || r.PageID == 0 || r.Version != 1 {
					t.Fatalf("receipt: %+v, %v", r, err)
				}
				return r
			}
			got = readReceipt()
			if preset.Key != "daily-health-brief" {
				return
			}
			var diskValue string
			if err := testPool.QueryRow(ctx, `SELECT resolved::jsonb #>> '{blocks,2,data,categories,0,label}'
				|| '=' || (resolved::jsonb #>> '{blocks,2,data,categories,0,value}')
				FROM page_versions WHERE page_id = $1 AND version = 1`, got.PageID).Scan(&diskValue); err != nil || diskValue != "brief-disk-large · /data=78.5" {
				t.Fatalf("expected highest online Edge disk in published report, got %q (%v)", diskValue, err)
			}
			// Replay the same node on the same run with a changed upstream observation.
			alerts++
			if _, err := testPool.Exec(ctx, `UPDATE workflow_runs SET status = 'running', finished_at = NULL WHERE id = $1`, run.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := testPool.Exec(ctx, `UPDATE workflow_run_steps
				SET status = CASE WHEN step_id = 'page' THEN 'running' ELSE status END,
				    output = CASE WHEN step_id = 'activity' THEN jsonb_set(output, '{data,alerts}', to_jsonb($2::int)) ELSE output END
				WHERE run_id = $1`, run.ID, alerts); err != nil {
				t.Fatal(err)
			}
			steps, err := runSteps(ctx, testPool, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			def := *w.Definition
			result := e.m.execute(ctx, run, def, def.Steps[len(def.Steps)-1], steps)
			if !result.saved || result.err != nil {
				t.Fatalf("retry: %+v", result)
			}
			var count, audit, value int
			err = testPool.QueryRow(ctx, `SELECT (SELECT count(*) FROM pages WHERE kind = 'brief' AND source_id = $1),
				(SELECT count(*) FROM audit_log WHERE action = 'pages.publish' AND target = $3),
				(v.resolved::jsonb #>> '{blocks,0,data,items,0,value}')::int
				FROM page_versions v WHERE v.page_id = $2 AND v.version = 1`,
				run.ID, got.PageID, fmt.Sprintf("page:%d", got.PageID)).Scan(&count, &audit, &value)
			if replay := readReceipt(); err != nil || replay.PageID != got.PageID || count != 1 || audit != 1 || value != alerts {
				t.Fatalf("receipt=%+v copies=%d audit=%d alerts=%d error=%v", replay, count, audit, value, err)
			}
		})
	}
}

// A page whose data comes from a step that failed says which step, not that a reference is missing.
func TestPageAfterAFailedStepNamesTheStep(t *testing.T) {
	ctx := context.Background()
	alerts := 1
	e := newEnvWith(t, func(e *env, d *Deps) {
		d.Tools = briefTestTools(t, &alerts)
		d.Pages = pages.New(testPool, e.log, 180, 20)
	})
	const key = "daily-health-brief"
	req := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/templates/"+key+"/enable?lang=en", nil)
	req.SetPathValue("key", key)
	response := httptest.NewRecorder()
	e.m.enableTemplateHTTP(response, req, adminUser)
	var w Workflow
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &w) != nil {
		t.Fatalf("enable: %d %s", response.Code, response.Body)
	}
	run := e.runManually(w)
	e.start(run.ID, RunSucceeded)
	// The services query failed this time: no output, and the page runs again on what is left.
	if _, err := testPool.Exec(ctx, `UPDATE workflow_run_steps
		SET status = CASE step_id WHEN 'services' THEN 'failed' WHEN 'page' THEN 'running' ELSE status END,
		    output = CASE WHEN step_id = 'services' THEN NULL ELSE output END
		WHERE run_id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE workflow_runs SET status = 'running', finished_at = NULL WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	steps, err := runSteps(ctx, testPool, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	def := *w.Definition
	result := e.m.execute(ctx, run, def, def.Steps[len(def.Steps)-1], steps)
	if result.reasonCode != "upstream_failed" || result.reasonParams["step"] != "services" || result.reasonParams["binding"] == "" {
		t.Fatalf("page after a failed step: %+v", result)
	}
}
