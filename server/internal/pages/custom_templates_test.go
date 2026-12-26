package pages

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

func TestValidateCustomLayoutSpec(t *testing.T) {
	valid := &CustomTemplateLayout{
		LayoutPreset: "executive",
		Slots: []TemplateSlot{
			{Key: "error_rate", Label: "错误率", Required: true, Sources: []SlotSource{{Kind: "query_promql", Pick: "series"}}},
			{Key: "latency", Label: "延迟", Sources: []SlotSource{{Kind: "query_promql", Pick: "series"}}},
		},
		Blocks: []TemplateBlock{
			{Key: "summary", Type: "callout", Title: "结论摘要", Width: "full", Slots: []string{"error_rate"}},
			{Key: "trend", Type: "chart", Kind: "line", Title: "错误率趋势", Width: "two-thirds", Palette: "signals", Unit: "%", Slots: []string{"error_rate"}},
			{Key: "sim", Type: "what_if", Title: "容量推演", Width: "one-third"},
			{Key: "cmp", Type: "compare_card", Title: "版本对比", Width: "half"},
			{Key: "canvas", Type: "visual_canvas", Title: "架构画布", Width: "half"},
		},
		Sections: []TemplateSection{
			{Number: "1", Title: "核心趋势", BlockKeys: []string{"summary", "trend"}},
			{Number: "2", Title: "推演与对比", BlockKeys: []string{"sim", "cmp", "canvas"}},
		},
		Cover: []string{"trend", "cmp"},
	}
	if err := normalizeAndValidateLayout(valid); err != nil {
		t.Fatalf("valid custom layout rejected: %v", err)
	}

	// Every declared block can appear on the cover, up to the published page limit.
	blocks := make([]TemplateBlock, pageBlockLimit)
	cover := make([]string, pageBlockLimit)
	for i := range blocks {
		key := "b" + strconv.Itoa(i+1)
		blocks[i] = TemplateBlock{Key: key, Type: "evidence", Width: "half"}
		cover[i] = key
	}
	if err := normalizeAndValidateLayout(&CustomTemplateLayout{Blocks: blocks, Cover: cover}); err != nil {
		t.Fatalf("a full page with matching cover keys should be valid: %v", err)
	}

	// All built-in presets (including service-health with 9 cover keys) must validate cleanly when cloned.
	for _, preset := range Templates() {
		if err := normalizeAndValidateLayout(layoutFromPageTemplate(preset)); err != nil {
			t.Fatalf("built-in preset %q failed custom layout validation: %v", preset.Key, err)
		}
	}

	invalidCases := []struct {
		name string
		spec *CustomTemplateLayout
	}{
		{"nil spec", nil},
		{"empty blocks", &CustomTemplateLayout{Blocks: []TemplateBlock{}}},
		{"too many blocks", &CustomTemplateLayout{Blocks: append(slices.Clone(blocks), TemplateBlock{Key: "extra", Type: "evidence"})}},
		{"too many text blocks", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text"}, {Key: "b", Type: "text"}, {Key: "c", Type: "text"}}}},
		{"duplicate block key", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text"}, {Key: "a", Type: "text"}}}},
		{"unknown block type", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "script_runner"}}}},
		{"invalid width", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text", Width: "quarter"}}}},
		{"raw html in title", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text", Title: "<script>alert(1)</script>"}}}},
		{"protocol json in title", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text", Title: `{"tool":"x"}`}}}},
		{"chart kind on non-chart", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "table", Kind: "bar"}}}},
		{"invalid chart kind", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "chart", Kind: "radar"}}}},
		{"undeclared slot", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "chart", Slots: []string{"missing"}}}}},
		{"unknown cover block", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text"}}, Cover: []string{"missing"}}},
		{"too many cover blocks", &CustomTemplateLayout{Blocks: blocks, Cover: append(slices.Clone(cover), "b1")}},
		{"duplicate cover block", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text"}}, Cover: []string{"a", "a"}}},
		{"section unknown block", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text"}}, Sections: []TemplateSection{{Number: "1", Title: "S1", BlockKeys: []string{"missing"}}}}},
		{"section duplicate block", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text"}}, Sections: []TemplateSection{{Number: "1", Title: "S1", BlockKeys: []string{"a"}}, {Number: "2", Title: "S2", BlockKeys: []string{"a"}}}}},
		{"section html title", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text"}}, Sections: []TemplateSection{{Number: "1", Title: "<b>bad</b>", BlockKeys: []string{"a"}}}}},
		{"slot html label", &CustomTemplateLayout{Blocks: []TemplateBlock{{Key: "a", Type: "text"}}, Slots: []TemplateSlot{{Key: "s1", Label: "<img src=x>"}}}},
		{"invalid layout preset", &CustomTemplateLayout{LayoutPreset: "unknown", Blocks: []TemplateBlock{{Key: "a", Type: "text"}}}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := normalizeAndValidateLayout(tc.spec); err == nil {
				t.Errorf("expected error for %s", tc.name)
			}
		})
	}
}

type customTemplateLookup struct {
	ownerID         int64
	scope           string
	name            string
	category        string
	theme           string
	templateKey     string
	templateVersion int
	bindings        map[string]SlotSource
	layoutSpec      []byte
}

func (c customTemplateLookup) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	return personalRow(func(values ...any) error {
		var reqID int64
		var reqOwner int64
		if len(args) == 1 {
			reqID = args[0].(int64)
			if c.scope != "platform" || reqID != 99 {
				return pgx.ErrNoRows
			}
		} else {
			reqOwner = args[0].(int64)
			reqID = args[1].(int64)
			if reqID != 99 || (c.scope != "platform" && reqOwner != c.ownerID) {
				return pgx.ErrNoRows
			}
		}
		*values[0].(*string) = c.templateKey
		*values[1].(*int) = c.templateVersion
		*values[2].(*map[string]SlotSource) = c.bindings
		*values[3].(*string) = c.name
		*values[4].(*string) = c.category
		*values[5].(*string) = c.theme
		*values[6].(*[]byte) = c.layoutSpec
		return nil
	})
}

func TestLoadCustomTemplateLayoutAndLegacyFallback(t *testing.T) {
	spec := CustomTemplateLayout{
		LayoutPreset: "two-column",
		Slots: []TemplateSlot{
			{Key: "qps", Label: "QPS", Required: true, Sources: []SlotSource{prom("series")}},
		},
		Blocks: []TemplateBlock{
			{Key: "qps_chart", Type: "chart", Kind: "line", Title: "QPS 趋势", Width: "two-thirds", Slots: []string{"qps"}},
			{Key: "sim", Type: "what_if", Title: "容量推演", Width: "one-third"},
		},
		Sections: []TemplateSection{{Number: "1", Title: "概览", BlockKeys: []string{"qps_chart", "sim"}}},
		Cover:    []string{"qps_chart"},
	}
	specBytes, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	db := customTemplateLookup{
		ownerID: 12, scope: "platform", name: "容量专题模板", category: "analysis", theme: "executive",
		templateKey: "general-analysis", templateVersion: 1, bindings: map[string]SlotSource{}, layoutSpec: specBytes,
	}

	// Any user (and platform-level ownerID=0) can load platform custom:<id>.
	for _, uid := range []int64{0, 12, 88} {
		tpl, ok, err := LoadTemplate(context.Background(), db, uid, "custom:99")
		if err != nil || !ok || tpl.Key != "custom:99" || tpl.Title != "容量专题模板" ||
			tpl.Theme != "executive" || tpl.LayoutPreset != "two-column" || !tpl.AssistantEligible ||
			len(tpl.Blocks) != 2 || len(tpl.Sections) != 1 || !slices.Equal(tpl.Cover, []string{"qps_chart"}) {
			t.Fatalf("LoadTemplate(uid=%d, custom:99) = (%+v, %t, %v)", uid, tpl, ok, err)
		}
	}

	// Personal custom template is invisible to other users.
	db.scope = "personal"
	if _, ok, err := LoadTemplate(context.Background(), db, 88, "custom:99"); ok || err != nil {
		t.Fatalf("other user loaded personal custom template: ok=%t err=%v", ok, err)
	}

	// Legacy template with nil layout_spec falls back to preset + locked bindings for both custom: and personal:.
	legacyDB := customTemplateLookup{
		ownerID: 12, scope: "personal", name: "旧个人模板", category: "analysis", theme: "editorial",
		templateKey: "service-error-spike", templateVersion: 1,
		bindings:   map[string]SlotSource{"error_groups": prom("vector.topk")},
		layoutSpec: nil,
	}
	for _, key := range []string{"personal:99", "custom:99"} {
		tpl, ok, err := LoadTemplate(context.Background(), legacyDB, 12, key)
		slot, found := templateSlot(tpl, "error_groups")
		if err != nil || !ok || tpl.Key != "service-health" || tpl.Theme != "editorial" ||
			!found || !slices.Equal(slot.Sources, []SlotSource{prom("vector.topk")}) {
			t.Fatalf("LoadTemplate(%q) legacy fallback failed: %+v ok=%t err=%v", key, tpl, ok, err)
		}
	}
}

func TestIsSavedTemplate(t *testing.T) {
	for _, tc := range []struct {
		key  string
		want bool
	}{
		{"personal:1", true},
		{"personal:42", true},
		{"custom:1", true},
		{"custom:99", true},
		{"personal:0", false},
		{"personal:-1", false},
		{"custom:0", false},
		{"custom:-5", false},
		{"custom:abc", false},
		{"service-health", false},
		{"", false},
	} {
		if got := IsSavedTemplate(tc.key); got != tc.want {
			t.Errorf("IsSavedTemplate(%q) = %t, want %t", tc.key, got, tc.want)
		}
	}
}

func TestCustomTemplatePermissionsFlags(t *testing.T) {
	viewer := auth.User{ID: 1, Role: "viewer"}
	op1 := auth.User{ID: 2, Role: "operator"}
	op2 := auth.User{ID: 3, Role: "operator"}
	admin := auth.User{ID: 4, Role: "admin"}

	personal := CustomTemplate{ID: 10, OwnerID: op1.ID, Scope: "personal", TemplateKey: "general-analysis", TemplateVersion: 1}
	personal.finalize(op1)
	if !personal.CanEdit || !personal.CanDelete || personal.Key != "custom:10" {
		t.Fatalf("owner should edit/delete personal template: %+v", personal)
	}
	personal.finalize(op2)
	if personal.CanEdit || personal.CanDelete {
		t.Fatalf("non-owner should not edit/delete personal template: %+v", personal)
	}

	platformTpl := CustomTemplate{ID: 11, OwnerID: admin.ID, Scope: "platform", TemplateKey: "general-analysis", TemplateVersion: 1}
	for _, u := range []auth.User{viewer, op1} {
		platformTpl.finalize(u)
		if platformTpl.CanEdit || platformTpl.CanDelete {
			t.Fatalf("non-admin %s should not edit/delete platform template", u.Role)
		}
	}
	platformTpl.finalize(admin)
	if !platformTpl.CanEdit || !platformTpl.CanDelete {
		t.Fatalf("admin should edit/delete platform template")
	}
}

func TestCustomTemplateCRUDAndForkLifecycle(t *testing.T) {
	ctx := context.Background()
	pool := testDatabase.Pool(t)
	s := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), 180, 5)

	viewer := auth.User{Username: "tpl-viewer", Role: "viewer"}
	op1 := auth.User{Username: "tpl-op1", Role: "operator"}
	op2 := auth.User{Username: "tpl-op2", Role: "operator"}
	admin := auth.User{Username: "tpl-admin", Role: "admin"}
	for _, u := range []*auth.User{&viewer, &op1, &op2, &admin} {
		if err := pool.QueryRow(ctx, `INSERT INTO users(username, password_hash, role)
			VALUES ($1, 'unused', $2) RETURNING id`, u.Username, u.Role).Scan(&u.ID); err != nil {
			t.Fatal(err)
		}
	}

	call := func(want int, method, target, idVal, body string, user auth.User,
		handler func(http.ResponseWriter, *http.Request, auth.User)) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		if idVal != "" {
			r.SetPathValue("id", idVal)
		}
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler(w, r, user)
		if w.Code != want {
			t.Fatalf("%s %s (%s) = %d, want %d: %s", method, target, user.Username, w.Code, want, w.Body)
		}
		return w
	}

	// Operator cannot create platform template.
	call(403, "POST", "/api/v1/pages/templates/custom", "",
		`{"name":"Shared","scope":"platform","layout_spec":{"blocks":[{"key":"b1","type":"text","width":"full"}]}}`,
		op1, s.createCustomTemplate)

	// Operator creates personal template from scratch.
	w := call(201, "POST", "/api/v1/pages/templates/custom", "",
		`{"name":"我的排障模板","description":"日常排障","category":"analysis","scope":"personal","theme":"editorial","layout_spec":{"layout_preset":"two-column","blocks":[{"key":"summary","type":"callout","title":"结论","width":"full"},{"key":"sim","type":"what_if","title":"推演","width":"half"}],"sections":[{"number":"1","title":"概览","block_keys":["summary","sim"]}],"cover":["summary"]}}`,
		op1, s.createCustomTemplate)
	var mine CustomTemplate
	if err := json.Unmarshal(w.Body.Bytes(), &mine); err != nil || !mine.CanEdit || mine.Scope != "personal" || mine.Theme != "editorial" {
		t.Fatalf("unexpected created personal template: %s (%v)", w.Body, err)
	}

	// Admin creates platform template cloned from preset service-health.
	w = call(201, "POST", "/api/v1/pages/templates/custom", "",
		`{"name":"团队服务健康标准版","scope":"platform","base_template_key":"service-health","theme":"executive"}`,
		admin, s.createCustomTemplate)
	var shared CustomTemplate
	if err := json.Unmarshal(w.Body.Bytes(), &shared); err != nil || shared.Scope != "platform" || shared.LayoutSpec == nil || len(shared.LayoutSpec.Blocks) == 0 {
		t.Fatalf("unexpected created platform template: %s (%v)", w.Body, err)
	}

	// Listing visibility & flags.
	listFor := func(u auth.User, query string) []CustomTemplate {
		w := call(200, "GET", "/api/v1/pages/templates/custom"+query, "", "", u, s.listCustomTemplates)
		var out struct {
			Items []CustomTemplate `json:"items"`
			Total int              `json:"total"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Total != len(out.Items) {
			t.Fatalf("list failed: %s (%v)", w.Body, err)
		}
		return out.Items
	}
	if items := listFor(op1, ""); len(items) != 2 {
		t.Fatalf("op1 expected 2 templates (personal + platform), got %d", len(items))
	}
	if items := listFor(op2, ""); len(items) != 1 || items[0].ID != shared.ID || items[0].CanEdit {
		t.Fatalf("op2 should see only read-only platform template: %+v", items)
	}
	if items := listFor(viewer, "?entrypoint=assistant"); len(items) != 1 || items[0].ID != shared.ID {
		t.Fatalf("viewer assistant list unexpected: %+v", items)
	}

	// Update permissions and mutation.
	mineID := strconv.FormatInt(mine.ID, 10)
	sharedID := strconv.FormatInt(shared.ID, 10)
	call(404, "PUT", "/api/v1/pages/templates/custom/"+mineID, mineID, `{"name":"hijack"}`, op2, s.updateCustomTemplate)
	call(403, "PUT", "/api/v1/pages/templates/custom/"+sharedID, sharedID, `{"name":"hijack"}`, op1, s.updateCustomTemplate)
	update := func(status int, body string) *httptest.ResponseRecorder {
		t.Helper()
		return call(status, "PUT", "/api/v1/pages/templates/custom/"+mineID, mineID, body, op1, s.updateCustomTemplate)
	}
	for _, body := range []string{`{"name":"no version"}`, `{"expected_updated_at":null}`, `{"expected_updated_at":"0001-01-01T00:00:00Z"}`} {
		update(400, body)
	}
	// Two tabs opened the same template. Even if the clock moves back, only the first edit can commit.
	if _, err := pool.Exec(ctx, `UPDATE page_templates SET updated_at = clock_timestamp() + interval '1 hour' WHERE id = $1`, mine.ID); err != nil {
		t.Fatal(err)
	}
	w = call(200, "GET", "/api/v1/pages/templates/custom/"+mineID, mineID, "", op1, s.getCustomTemplate)
	var base CustomTemplate
	if err := json.Unmarshal(w.Body.Bytes(), &base); err != nil || base.UpdatedAt.IsZero() {
		t.Fatalf("missing edit version: %s (%v)", w.Body, err)
	}
	version := base.UpdatedAt.Format(time.RFC3339Nano)
	update(403, `{"expected_updated_at":"`+version+`","scope":"platform"}`)
	w = update(200, `{"expected_updated_at":"`+version+`","description":"值班排障"}`)
	if err := json.Unmarshal(w.Body.Bytes(), &mine); err != nil || !mine.UpdatedAt.After(base.UpdatedAt) || mine.Description != "值班排障" {
		t.Fatalf("first edit failed: %s (%v)", w.Body, err)
	}
	for _, stale := range []string{`"name":"改名","description":"日常排障"`, `"description":"同时改说明"`} {
		w = update(409, `{"expected_updated_at":"`+version+`",`+stale+`}`)
		var conflict struct {
			Code   string                          `json:"code"`
			Params struct{ Latest CustomTemplate } `json:"params"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &conflict); err != nil || conflict.Code != "pages.template_conflict" ||
			conflict.Params.Latest.Description != mine.Description || !conflict.Params.Latest.UpdatedAt.Equal(mine.UpdatedAt) {
			t.Fatalf("missing latest template on conflict: %s (%v)", w.Body, err)
		}
	}
	w = update(200, `{"expected_updated_at":"`+mine.UpdatedAt.Format(time.RFC3339Nano)+`","name":"我的排障模板 v2","theme":"compact"}`)
	if err := json.Unmarshal(w.Body.Bytes(), &mine); err != nil || mine.Name != "我的排障模板 v2" || mine.Theme != "compact" || mine.Description != "值班排障" {
		t.Fatalf("update failed: %s (%v)", w.Body, err)
	}
	var updates int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'pages.template.update' AND target = $1`, mine.Key).Scan(&updates); err != nil || updates != 2 {
		t.Fatalf("expected only two committed updates, got %d (%v)", updates, err)
	}

	// A valid prefix must not turn an oversized request into a successful fork.
	call(400, "POST", "/api/v1/pages/templates/custom/"+sharedID+"/fork", sharedID,
		"{}"+strings.Repeat(" ", MaxCustomTemplateBytes), op2, s.forkCustomTemplate)

	// Fork platform template AND preset template into personal editable templates.
	w = call(201, "POST", "/api/v1/pages/templates/custom/"+sharedID+"/fork", sharedID, `{"name":"基于团队版自定"}`, op2, s.forkCustomTemplate)
	var forked CustomTemplate
	if err := json.Unmarshal(w.Body.Bytes(), &forked); err != nil || forked.Scope != "personal" || forked.OwnerID != op2.ID || !forked.CanEdit {
		t.Fatalf("fork platform template failed: %s (%v)", w.Body, err)
	}
	w = call(201, "POST", "/api/v1/pages/templates/custom/service-health/fork", "service-health", `{}`, op2, s.forkCustomTemplate)
	var forkedPreset CustomTemplate
	if err := json.Unmarshal(w.Body.Bytes(), &forkedPreset); err != nil || forkedPreset.Scope != "personal" || forkedPreset.LayoutSpec == nil {
		t.Fatalf("fork preset failed: %s (%v)", w.Body, err)
	}

	// The legacy personal listing used by the assistant must respect Studio slot restrictions.
	call(201, "POST", "/api/v1/pages/templates/custom", "",
		`{"name":"Platform data only","scope":"personal","layout_spec":{"slots":[{"key":"cpu","label":"CPU","required":true,"sources":[{"kind":"platform","pick":"value"}]}],"blocks":[{"key":"overview","type":"text","slots":["cpu"]}]}}`, op1, s.createCustomTemplate)
	w = call(200, "GET", "/api/v1/pages/templates/personal?entrypoint=assistant", "", "", op1, s.listPersonalTemplates)
	var eligible struct{ Items []PersonalTemplate }
	if err := json.Unmarshal(w.Body.Bytes(), &eligible); err != nil || len(eligible.Items) != 2 ||
		slices.ContainsFunc(eligible.Items, func(p PersonalTemplate) bool { return p.Name == "Platform data only" }) {
		t.Fatalf("unexpected assistant template listing: %s (%v)", w.Body, err)
	}

	// Delete permissions + audit log.
	call(403, "DELETE", "/api/v1/pages/templates/custom/"+sharedID, sharedID, "", op1, s.deleteCustomTemplate)
	call(404, "DELETE", "/api/v1/pages/templates/custom/"+mineID, mineID, "", op2, s.deleteCustomTemplate)
	call(204, "DELETE", "/api/v1/pages/templates/custom/"+mineID, mineID, "", op1, s.deleteCustomTemplate)
	call(204, "DELETE", "/api/v1/pages/templates/custom/"+sharedID, sharedID, "", admin, s.deleteCustomTemplate)

	var deleteAudits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'pages.template.delete' AND target IN ($1, $2)`,
		mine.Key, shared.Key).Scan(&deleteAudits); err != nil || deleteAudits != 2 {
		t.Fatalf("expected 2 delete audit entries, got %d (%v)", deleteAudits, err)
	}
}

func TestStudioMetricLabelsSurvivePublication(t *testing.T) {
	spec := &CustomTemplateLayout{
		Slots: []TemplateSlot{
			required("kpi", "请求数", prom("value")),
			required("kpi_2", "超时数", prom("value")),
		},
		Blocks: []TemplateBlock{{Key: "kpi", Type: "stats", Title: "请求概览", Width: "half", Slots: []string{"kpi", "kpi_2"}}},
	}
	if err := normalizeAndValidateLayout(spec); err != nil {
		t.Fatal(err)
	}
	tpl, _ := customTemplateToPageTemplate(11, "运营指标", "analysis", "auto", GeneralAnalysisKey, 1, nil, spec)
	sources := map[string]Source{
		"E1": {Ref: "E1", Kind: "query_promql", State: "ok", MinRole: "viewer", Result: json.RawMessage(`{"mode":"instant","items":[{"value":81}]}`)},
		"E2": {Ref: "E2", Kind: "query_promql", State: "ok", MinRole: "viewer", Result: json.RawMessage(`{"mode":"instant","items":[{"value":0}]}`)},
	}
	bindings := map[string]TemplateBinding{"kpi": {Ref: "E1", Pick: "value"}, "kpi_2": {Ref: "E2", Pick: "value"}}
	check := func(doc Document, dropped []string, issues []Issue) {
		t.Helper()
		if len(issues) != 0 || len(dropped) != 0 || len(doc.Blocks) != 1 || len(doc.Blocks[0].Items) != 2 {
			t.Fatalf("invalid KPI layout: %+v, dropped=%v issues=%v", doc.Blocks, dropped, issues)
		}
		for i, item := range doc.Blocks[0].Items {
			slot := spec.Slots[i]
			if item.Label != slot.Label || item.LabelKey != "" || item.Ref != bindings[slot.Key].Ref {
				t.Fatalf("metric lost its name or changed source: %+v", item)
			}
		}
		if _, err := Validate(doc, "zh-CN"); err != nil {
			t.Fatal(err)
		}
	}
	_, doc, _, dropped, _, issues := ExpandTemplateDraft(tpl, Draft{TemplateKey: tpl.Key, Bindings: bindings}, sources, false)
	check(doc, dropped, issues)
	doc, _, dropped, issues = ExpandWorkflowTemplate(tpl, bindings, sources)
	check(doc, dropped, issues)

	base, _ := Template("service-health")
	spec = layoutFromPageTemplate(base)
	saved, ok := customTemplateToPageTemplate(12, "副本", base.Category, base.Theme, base.Key, base.Version, nil, spec)
	slot, found := templateSlot(saved, "p95")
	if !ok || !found || slot.LabelKey != "pages.slots.p95" {
		t.Fatalf("preset lost its translated metric label: %+v", slot)
	}
}

func TestStudioChecklistPublication(t *testing.T) {
	spec := &CustomTemplateLayout{}
	sources := map[string]Source{}
	bindings := map[string]TemplateBinding{}
	for i, state := range []string{"normal", "abnormal", "ok", ""} {
		key, ref := "check"+strconv.Itoa(i), "E"+strconv.Itoa(i+1)
		spec.Slots = append(spec.Slots, optional(key, "检查", SlotSource{Kind: "*"}))
		spec.Blocks = append(spec.Blocks, TemplateBlock{Key: key, Type: "checklist", Slots: []string{key}})
		sources[ref] = Source{Kind: "log_stats", MinRole: "viewer", State: state, Summary: "日志检查", Result: json.RawMessage(`{"total":1}`)}
		bindings[key] = TemplateBinding{Ref: ref}
	}
	if err := normalizeAndValidateLayout(spec); err != nil {
		t.Fatal(err)
	}
	tpl, _ := customTemplateToPageTemplate(11, "核查清单", "analysis", "auto", GeneralAnalysisKey, 1, nil, spec)
	check := func(doc Document, dropped []string, issues []Issue) {
		t.Helper()
		if len(issues) != 0 || len(dropped) != 0 || len(doc.Blocks) != len(bindings) {
			t.Fatalf("checklist lost: blocks=%v dropped=%v issues=%v", doc.Blocks, dropped, issues)
		}
		for i, result := range []string{"pass", "fail", "unknown", "unknown"} {
			block := doc.Blocks[i]
			if block.Type != "checklist" || len(block.Items) != 1 || block.Items[0].Text != "日志检查" ||
				block.Items[0].Result != result || !slices.Equal(block.Items[0].Refs, []string{bindings[block.Key].Ref}) {
				t.Fatalf("wrong observation for %s: %+v", block.Key, block.Items)
			}
		}
		if _, err := Resolve(doc, "zh-CN", sources); err != nil {
			t.Fatal(err)
		}
	}
	_, doc, _, dropped, _, issues := ExpandTemplateDraft(tpl, Draft{TemplateKey: tpl.Key, Bindings: bindings}, sources, false)
	check(doc, dropped, issues)
	doc, _, dropped, issues = ExpandWorkflowTemplate(tpl, bindings, sources)
	check(doc, dropped, issues)
}

func TestStudioBlockBudget(t *testing.T) {
	spec := &CustomTemplateLayout{
		Slots:  []TemplateSlot{optional("trend", "趋势", prom("series")), optional("more", "补充", SlotSource{Kind: "*"})},
		Blocks: []TemplateBlock{{Key: "trend", Type: "chart", Kind: "line", Slots: []string{"trend"}}},
	}
	sources := map[string]Source{"E1": testSource("query_promql", `{"mode":"range","series":[{"samples":[[1763956800000,7],[1763956860000,8]]}]}`)}
	bindings := map[string]TemplateBinding{"trend": {Ref: "E1"}}
	for i := 1; i < pageBlockLimit; i++ {
		key := "panel-" + strconv.Itoa(i)
		if i == 1 {
			key = "chart-evidence"
		}
		spec.Blocks = append(spec.Blocks, TemplateBlock{Key: key, Type: "evidence", Slots: []string{"trend"}})
		if i < pageBlockLimit-2 {
			continue
		}
		if err := normalizeAndValidateLayout(spec); err != nil {
			t.Fatal(err)
		}
		tpl, _ := customTemplateToPageTemplate(12, "趋势", "analysis", "auto", GeneralAnalysisKey, 1, nil, spec)
		_, doc, _, dropped, _, issues := ExpandTemplateDraft(tpl, Draft{TemplateKey: tpl.Key, Bindings: bindings}, sources, false)
		if len(issues) != 0 || len(dropped) != 0 || len(doc.Blocks) != pageBlockLimit {
			t.Fatalf("layout with %d panels: %+v, dropped=%v issues=%v", len(spec.Blocks), doc.Blocks, dropped, issues)
		}
		if snap, err := Resolve(doc, "zh-CN", sources); err != nil || len(snap.Blocks) != pageBlockLimit {
			t.Fatalf("invalid full page: %v, blocks=%d", err, len(snap.Blocks))
		}
	}
	// Keep old layouts readable. A missing optional panel still permits publication.
	spec.Blocks = append(spec.Blocks, TemplateBlock{Key: "extra", Type: "evidence", Slots: []string{"more"}})
	tpl, _ := customTemplateToPageTemplate(12, "趋势", "analysis", "auto", GeneralAnalysisKey, 1, nil, spec)
	doc, _, dropped, issues := ExpandWorkflowTemplate(tpl, bindings, sources)
	if len(issues) != 0 || len(doc.Blocks) != pageBlockLimit || !slices.Equal(dropped, []string{"extra"}) {
		t.Fatalf("legacy layout was truncated or rejected: %v %v", dropped, issues)
	}
	bindings["more"] = TemplateBinding{Ref: "E1"}
	_, _, _, _, _, issues = ExpandTemplateDraft(tpl, Draft{TemplateKey: tpl.Key, Bindings: bindings}, sources, false)
	if len(issues) != 1 || issues[0].At != "blocks" {
		t.Fatalf("expected assistant overflow error, got %v", issues)
	}
	if _, _, _, issues := ExpandWorkflowTemplate(tpl, bindings, sources); len(issues) != 1 || issues[0].At != "blocks" {
		t.Fatalf("expected workflow overflow error, got %v", issues)
	}
}

func TestStudioBindingChoices(t *testing.T) {
	spec := &CustomTemplateLayout{
		Slots: []TemplateSlot{
			optional("evidence", "日志", SlotSource{Kind: "*"}, SlotSource{"query_logql", "lines"}),
			optional("bars", "服务", SlotSource{"log_stats", "categories"}, SlotSource{"log_stats", "services"}),
		},
		Blocks: []TemplateBlock{
			{Key: "evidence", Type: "evidence", Slots: []string{"evidence"}},
			{Key: "bars", Type: "chart", Kind: "bar", Slots: []string{"bars"}},
		},
	}
	tpl, _ := customTemplateToPageTemplate(18, "日志", "analysis", "auto", GeneralAnalysisKey, 1, nil, spec)
	sources := map[string]Source{
		"E1": testSource("query_logql", `{"lines":[{"line":"api"}]}`),
		"E2": testSource("log_stats", `{"services":[{"service":"api","count":5}],"timeline":{"points":[{"time":"2026-11-24T08:00:00Z","counts":{"error":2,"info":3}}]}}`),
	}
	bindings := map[string]TemplateBinding{"evidence": {Ref: "E1"}, "bars": {Ref: "E2"}}
	_, doc, resolved, dropped, _, issues := ExpandTemplateDraft(tpl, Draft{TemplateKey: tpl.Key, Bindings: bindings}, sources, false)
	if len(issues) != 0 || len(dropped) != 0 || resolved["evidence"].Pick != "lines" || resolved["bars"].Pick != "services" {
		t.Fatalf("ambiguous Studio choices: %+v dropped=%v issues=%v", resolved, dropped, issues)
	}
	if _, err := Resolve(doc, "zh-CN", sources); err != nil {
		t.Fatal(err)
	}
	bindings["bars"] = TemplateBinding{Ref: "E2", Pick: "categories"}
	_, resolved, _, issues = ExpandWorkflowTemplate(tpl, bindings, sources)
	if len(issues) != 0 || resolved["bars"].Pick != "categories" {
		t.Fatalf("explicit choice was overwritten: %+v, issues=%v", resolved, issues)
	}
}

func TestMixedStudioLayoutDropsIncompleteBlocks(t *testing.T) {
	spec := &CustomTemplateLayout{
		Slots: []TemplateSlot{required("metric", "CPU", SlotSource{Kind: "*"})},
		Blocks: []TemplateBlock{
			{Key: "empty", Type: "text"},
			{Key: "unpaired", Type: "comparison", Slots: []string{"metric"}},
			{Key: "no_refs", Type: "evidence"},
			{Key: "note", Type: "text", Title: "CPU", TitleKey: "blocks.defaultTitle.text", Slots: []string{"metric"}},
		},
	}
	if err := normalizeAndValidateLayout(spec); err != nil {
		t.Fatal(err)
	}
	tpl, _ := customTemplateToPageTemplate(11, "CPU", "analysis", "auto", GeneralAnalysisKey, 1, nil, spec)
	sources := map[string]Source{"E1": {Ref: "E1", Kind: "query_promql", State: "ok", MinRole: "viewer", Summary: "Observed"}}
	bindings := map[string]TemplateBinding{"metric": {Ref: "E1"}}
	check := func(doc Document, dropped []string, issues []Issue) {
		t.Helper()
		if len(issues) > 0 || !slices.Equal(dropped, []string{"empty", "unpaired", "no_refs"}) ||
			len(doc.Blocks) != 1 || doc.Blocks[0].Title != "CPU" || doc.Blocks[0].TitleKey != "" || doc.Blocks[0].Body != "Observed" {
			t.Fatalf("unexpected mixed layout: doc=%+v dropped=%v issues=%+v", doc, dropped, issues)
		}
	}
	_, doc, _, dropped, _, issues := ExpandTemplateDraft(tpl, Draft{TemplateKey: tpl.Key, Bindings: bindings}, sources, true)
	check(doc, dropped, issues)
	doc, _, dropped, issues = ExpandWorkflowTemplate(tpl, bindings, sources)
	check(doc, dropped, issues)
}

func TestBlankStudioCustomTemplateObservationLayout(t *testing.T) {
	slotted, ok := customTemplateToPageTemplate(10, "Slotted", "analysis", "editorial", GeneralAnalysisKey, 1, nil, &CustomTemplateLayout{
		LayoutPreset: "standard",
		Slots:        []TemplateSlot{{Key: "qps", Label: "QPS", Sources: []SlotSource{prom("series")}}},
		Blocks:       []TemplateBlock{{Key: "trend", Type: "chart", Kind: "line", Width: "full", Slots: []string{"qps"}}},
	})
	if !ok || slotted.ObservationLayout {
		t.Fatalf("slotted custom template should not use ObservationLayout: ok=%t tpl=%+v", ok, slotted)
	}

	blankSpec := &CustomTemplateLayout{
		LayoutPreset: "two-column",
		Blocks: []TemplateBlock{
			{Key: "summary", Type: "callout", Title: "结论摘要", Width: "full"},
			{Key: "notes", Type: "text", Title: "关键观测说明", Width: "half"},
			{Key: "sim", Type: "what_if", Title: "容量推演", Width: "half"},
		},
		Cover: []string{"summary"},
	}
	blank, ok := customTemplateToPageTemplate(20, "空白画布模板", "analysis", "executive", GeneralAnalysisKey, 1, nil, blankSpec)
	if !ok || !blank.ObservationLayout || blank.Key != "custom:20" {
		t.Fatalf("blank Studio template must set ObservationLayout=true: ok=%t tpl=%+v", ok, blank)
	}

	sources := map[string]Source{
		"E1": {
			Ref:     "E1",
			Kind:    "query_promql",
			MinRole: "viewer",
			State:   "ok",
			Summary: "核心接口运行平稳",
			Result:  json.RawMessage(`{"mode":"instant","items":[{"labels":{"pod":"api"},"value":7}]}`),
		},
	}

	// Live chat publish_page (conversion=false) must succeed without 422 template_data_missing.
	key, doc, _, _, _, issues := ExpandTemplateDraft(blank, Draft{
		TemplateKey: blank.Key,
		Title:       "自定义模板报告",
		Conclusion:  "整体健康无告警",
		Refs:        []string{"E1"},
	}, sources, false)
	if len(issues) > 0 || key != "custom:20" || len(doc.Blocks) == 0 || doc.Theme != "executive" || doc.LayoutPreset != "two-column" {
		t.Fatalf("ExpandTemplateDraft blank Studio template failed: key=%q doc=%+v issues=%+v", key, doc, issues)
	}
	validated, err := Validate(doc, "zh-CN")
	if err != nil {
		t.Fatalf("Validate blank Studio doc failed: %v", err)
	}
	if _, err := ResolveValidated(validated, sources, Draft{TemplateKey: blank.Key}); err != nil {
		t.Fatalf("ResolveValidated blank Studio doc failed: %v", err)
	}

	// Blank Studio template with only a chart/what_if block (no callout/text/evidence) falls back cleanly to evidence.
	chartOnly, ok := customTemplateToPageTemplate(21, "纯图表空白模板", "analysis", "compact", GeneralAnalysisKey, 1, nil, &CustomTemplateLayout{
		LayoutPreset: "compact",
		Blocks: []TemplateBlock{
			{Key: "trend", Type: "chart", Kind: "line", Title: "趋势", Width: "full"},
			{Key: "sim", Type: "what_if", Title: "推演", Width: "full"},
		},
	})
	if !ok || !chartOnly.ObservationLayout {
		t.Fatalf("chart-only blank Studio template must set ObservationLayout=true")
	}
	_, doc2, _, _, _, issues2 := ExpandTemplateDraft(chartOnly, Draft{
		TemplateKey: chartOnly.Key,
		Title:       "纯图表空白模板测试",
		Refs:        []string{"E1"},
	}, sources, false)
	if len(issues2) > 0 || len(doc2.Blocks) != 1 || doc2.Blocks[0].Type != "evidence" {
		t.Fatalf("expected fallback evidence block for chart-only blank Studio template, got blocks=%+v issues=%+v", doc2.Blocks, issues2)
	}

	// Workflow ExpandWorkflowTemplate on blank Studio template with upstream source also succeeds cleanly.
	wfSources := map[string]Source{
		"workflow_step:q1": {
			Ref:     "workflow_step:q1",
			Kind:    "query_promql",
			MinRole: "viewer",
			State:   "ok",
			Summary: "上游查询已完成",
			Result:  json.RawMessage(`{"mode":"instant","items":[{"labels":{"pod":"api"},"value":7}]}`),
		},
	}
	wfDoc, _, _, wfIssues := ExpandWorkflowTemplate(chartOnly, map[string]TemplateBinding{}, wfSources)
	if len(wfIssues) > 0 || len(wfDoc.Blocks) == 0 {
		t.Fatalf("ExpandWorkflowTemplate blank Studio template failed: blocks=%+v issues=%+v", wfDoc.Blocks, wfIssues)
	}
}
