package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/pages"
)

func TestReportExcerptDropsProtocol(t *testing.T) {
	wire, err := os.ReadFile("../llm/testdata/deepseek_publish_page.sse")
	if err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	for _, line := range strings.Split(string(wire), "\n") {
		data, ok := strings.CutPrefix(strings.TrimSpace(line), "data: ")
		if !ok || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct{ Delta struct{ Content string } }
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			t.Fatal(err)
		}
		for _, choice := range chunk.Choices {
			body.WriteString(choice.Delta.Content)
		}
	}
	if !strings.Contains(body.String(), "m2:E17") {
		t.Fatal("fixture did not contain the leaked draft")
	}
	for _, dirty := range []string{
		body.String(), `走势见下方 {"blocks":[{"type":"chart"}]}`, "```json\n[1,2]\n```", `[1,2]`,
		strings.Repeat("正常话术。", 250) + body.String(),
	} {
		if got := literalPageText(dirty, 200); got != "" {
			t.Fatalf("converted protocol text: %q", got)
		}
	}
	if got := literalPageText("  峰值低于阈值，见 [仪表盘](/explore)  ", 200); got != "峰值低于阈值，见 仪表盘" {
		t.Fatalf("lost clean prose: %q", got)
	}
}

func TestReportSelectionProposalsStayOutOfPublications(t *testing.T) {
	t.Run("only preceding prose becomes an excerpt", func(t *testing.T) {
		const prose = "峰值已回落，见 [仪表盘](/explore)。"
		const fence = "\r\n\t```picus-edit  \r\n"
		const edits = `{"id":7,"version":3,"edits":[{"key":"trend","kind":"area"},{"key":"slow","title":"CANDIDATE_ONLY"}]}`
		for _, tail := range []string{edits + "\r\n```", edits, "CANDIDATE_ONLY", ""} {
			if got := literalPageText(prose+fence+tail, 200); got != "峰值已回落，见 仪表盘。" {
				t.Errorf("report conversion failed to separate prose from the edit proposal")
			}
		}
		if literalPageText(fence+"CANDIDATE_ONLY", 16) != "" ||
			literalPageText(`{"tool":"not prose"}`+fence+edits, 200) != "" {
			t.Fatal("an empty or protocol-only excerpt became report text")
		}
	})
	t.Run("neither create nor update can bypass review", func(t *testing.T) {
		var selected turn
		for _, key := range []string{"trend", "slow"} {
			ref := uiSelection{Kind: "report", Report: &pages.BlockLocator{ID: 7, Version: 3, Key: key}}
			selected.user.references = append(selected.user.references, selectionEvidence{Ref: ref})
		}
		// No pool: both decisions must happen before any transaction or publication.
		tool := (&Module{}).pageTool(selected, nil, "zh-CN", "")
		for _, draft := range []string{`{"refs":["E1"]}`, `{"page_id":7,"refs":["E1"]}`} {
			out, err := tool.RunWithSteps(t.Context(), auth.User{ID: 1, Role: "admin"}, json.RawMessage(draft), nil)
			var feedback struct{ Errors []pages.Issue }
			if err != nil || !out.Rejected || json.Unmarshal([]byte(out.RejectedResult), &feedback) != nil ||
				len(feedback.Errors) != 1 || feedback.Errors[0].At != "$" || feedback.Errors[0].Code != "schema_invalid" {
				t.Fatal("report follow-up allowed publication or was rejected for another reason")
			}
		}
	})
}

func TestPagePublicationStreamsFailedStepsAndSuccessReceipt(t *testing.T) {
	w := httptest.NewRecorder()
	s := newStream(context.Background(), w)
	step := agent.Step{ID: 1, Kind: agent.StepTool, Name: agenttools.PublishPageName, Status: agent.StepRunning}
	forward(s, agent.Event{Type: agent.EventStepStart, Step: &step})
	step.Status, step.Error = agent.StepError, "工具提交未通过校验"
	step.Result = `{"ok":false,"errors":[{"at":"header.title","code":"schema_invalid"}]}`
	forward(s, agent.Event{Type: agent.EventStepEnd, Step: &step})
	step.ID, step.Ref, step.Status, step.Error = 2, "E2", agent.StepOK, ""
	step.Result = `{"page_id":42,"version":1,"path":"/reports/42"}`
	forward(s, agent.Event{Type: agent.EventStepEnd, Step: &step})
	wire := w.Body.String()
	for _, want := range []string{"event: step_start", `"status":"error"`, `"status":"ok"`, "event: page", `"page_id":42`} {
		if !strings.Contains(wire, want) {
			t.Fatalf("missing %q in %s", want, wire)
		}
	}
	if strings.Count(wire, "event: step_end") != 2 || strings.Contains(wire, "header.title") {
		t.Fatalf("unexpected stream events: %s", wire)
	}
}

func TestConversationPageReferences(t *testing.T) {
	setup(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := agent.New(testPool, log)
	tool := agent.Tool{Name: "query_promql", MinRole: "operator", Source: "builtin", Resident: chatting, ReadOnly: true,
		Schema: json.RawMessage(`{"type":"object"}`),
		Run: func(_ context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
			value := 7
			if strings.Contains(string(args), `"window":"1h"`) {
				value = 9
			}
			return agent.ToolResult{
				Content: fmt.Sprintf(`{"mode":"instant","items":[{"labels":{"pod":"api"},"value":%d}]}`, value),
				Summary: "1 series",
			}, nil
		}}
	service := pages.New(testPool, log, 180, 20)
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	service.SetLocation(zone)
	module := New(testPool, testModels, engine, agent.Toolbox{agent.Static{tool}}, log)
	module.UsePages(service)
	handler := httpapi.New(auth.NewService(testPool), config.Config{Server: config.Server{Timezone: "Asia/Shanghai"}}, "test", fstest.MapFS{}, log, testPool.Ping, module, service)
	previousServer := testServer
	testServer = httptest.NewServer(handler)
	t.Cleanup(func() { testServer.Close(); testServer = previousServer })
	conv := newConversation(t, "olivia")
	path := fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID)
	testModels.set(llmtest.NewScripted(llmtest.Tools(llmtest.Call("", tool.Name, `{"instant":true}`)), llmtest.Text("Pod 查询已完成。")))
	first := donePayload(t, chat(t, "olivia", conv.ID, "查询 Pod", nil))
	if first.RunID == nil {
		t.Fatal("no source run")
	}
	ref := fmt.Sprintf("m%d:E1", first.ID)
	draft := fmt.Sprintf(`{"template_key":"top-n-ranking","title":"Pod 用量","refs":[%q]}`, ref)
	verifyPublish := func() pages.Receipt {
		t.Helper()
		model := llmtest.NewScripted(
			llmtest.Tools(llmtest.Call("", agent.LoadToolsName, map[string]any{"names": []string{agenttools.PublishPageName}})),
			llmtest.Tools(llmtest.Call("", agenttools.PublishPageName, draft)), llmtest.Text("已生成用量页。"),
		)
		testModels.set(model)
		events := chat(t, "olivia", conv.ID, "生成报告", map[string]any{"reply_to_message_id": first.ID, "template_key": "top-n-ranking"})
		message := donePayload(t, events)
		if message.Status != statusComplete || len(message.Pages) != 1 {
			t.Fatalf("publication was not attached: %+v", message)
		}
		pageEvent := false
		for _, event := range events {
			pageEvent = pageEvent || event.Name == "page"
		}
		if !pageEvent {
			t.Fatal("missing page event")
		}
		history := model.Requests()[0].Messages
		note := history[len(history)-1].Text
		if !strings.Contains(note, "<selected_page_template>") || !strings.Contains(note, `"template_key":"top-n-ranking"`) ||
			!strings.Contains(note, "<page_history_refs>") || !strings.Contains(note, ref) ||
			!strings.Contains(note, "vector.topk") || strings.Contains(note, `"value":7`) {
			t.Fatalf("incorrect history reference section: %s", note)
		}
		return message.Pages[0]
	}
	original := verifyPublish()
	if _, err := testPool.Exec(ctx, `INSERT INTO assistant_compactions (conversation_id, upto_message_id, summary, language)
		VALUES ($1,$2,'较早对话已压缩','zh-CN')`, conv.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	receipt := verifyPublish()
	if receipt.PageID == original.PageID || receipt.Version != 1 {
		t.Fatalf("independent publication reused an existing page: %+v", receipt)
	}
	var owner auth.User
	if err := testPool.QueryRow(ctx, `SELECT id, username, role FROM users WHERE username = 'olivia'`).Scan(&owner.ID, &owner.Username, &owner.Role); err != nil {
		t.Fatal(err)
	}
	read := pageRefs{db: testPool, user: owner, conversation: conv.ID, tools: pageReadTools([]agent.Tool{tool})}
	assertCode := func(reader pageRefs, ref, want string) {
		t.Helper()
		_, err := reader.lookup(ctx, ref)
		if issue, ok := err.(pages.Issue); !ok || issue.Code != want {
			t.Fatalf("lookup %s: got %v, want %s", ref, err, want)
		}
	}
	other := newConversation(t, "olivia")
	read.conversation = other.ID
	assertCode(read, ref, "ref_not_found")
	read.conversation = conv.ID
	read.user.Role = "viewer"
	assertCode(read, ref, "ref_forbidden")
	read.user = owner
	status, raw := api(t, "bob", "POST", path+"/report", map[string]any{"template_key": "service-error-spike"})
	if status != http.StatusNotFound {
		t.Fatalf("foreign conversion: %d %s", status, raw)
	}
	status, raw = api(t, "olivia", "POST", path+"/report", map[string]any{"template_key": "service-error-spike", "message_id": first.ID})
	if status != http.StatusCreated || decode[pages.Receipt](t, raw).Version != 1 {
		t.Fatalf("convert one turn: %d %s", status, raw)
	}
	t.Run("revise previously published page", func(t *testing.T) {
		converted := decode[pages.Receipt](t, raw)
		model := llmtest.NewScripted(
			llmtest.Tools(llmtest.Call("", tool.Name, `{"window":"1h"}`)),
			llmtest.Tools(llmtest.Call("", agenttools.PublishPageName, fmt.Sprintf(`{"page_id":%d,"refs":["E1"]}`, converted.PageID))),
			llmtest.Tools(llmtest.Call("", agenttools.PublishPageName, fmt.Sprintf(`{"page_id":%d,"template_key":"top-n-ranking","refs":["E1"]}`, receipt.PageID))),
			llmtest.Text("已更新到最近 1 小时。"),
		)
		testModels.set(model)
		msg := donePayload(t, chat(t, "olivia", conv.ID, "把时间范围改成最近 1 小时重新发布", nil))
		if len(msg.Pages) != 1 || msg.Pages[0].PageID != receipt.PageID || msg.Pages[0].Version != 2 {
			t.Fatalf("expected exactly one new version of page %d: %+v", receipt.PageID, msg.Pages)
		}
		requests := model.Requests()
		if len(requests) < 3 || !slices.ContainsFunc(requests[2].Messages, func(msg llm.Message) bool {
			return strings.Contains(msg.Text, `"code":"page_not_found"`)
		}) {
			t.Fatal("revision of a page created outside publish_page was not rejected")
		}
		status, body := api(t, "olivia", "GET", fmt.Sprintf("/api/v1/pages/%d/versions/2", receipt.PageID), nil)
		if status != http.StatusOK || !strings.Contains(string(body), `"value":9`) {
			t.Fatalf("new version did not use the new evidence: %d %s", status, body)
		}
		detail := decode[struct{ Snapshot pages.Snapshot }](t, body)
		block := detail.Snapshot.Blocks[0]
		target := pages.BlockLocator{ID: receipt.PageID, Version: 2, Key: block.Key}
		response := llmtest.NewScripted(llmtest.Text("Pod 用量达到峰值。"))
		testModels.set(response)
		donePayload(t, chat(t, "olivia", conv.ID, "核对说明", map[string]any{"selections": []uiSelection{{Kind: "report", Report: &target}}}))
		if !slices.ContainsFunc(response.Requests()[0].Messages, func(m llm.Message) bool {
			return strings.Contains(m.Text, `"kind":"report"`) && strings.Contains(m.Text, `"published_at"`)
		}) {
			t.Fatal("missing pinned report data")
		}
		base := fmt.Sprintf("/api/v1/pages/%d", receipt.PageID)
		edit := map[string]any{"version": 2, "key": block.Key, "text": "Pod 用量达到峰值。"}
		for _, tc := range []struct {
			user string
			want int
		}{{"bob", 404}, {"olivia", 200}, {"olivia", 409}} {
			status, raw := api(t, tc.user, "POST", base+"/takeaway", edit)
			if status != tc.want {
				t.Fatalf("caption %s: %d %s", tc.user, status, raw)
			}
		}
		for version := 2; version <= 3; version++ {
			status, raw := api(t, "olivia", "GET", fmt.Sprintf("%s/versions/%d", base, version), nil)
			if status != 200 || !strings.Contains(string(raw), `"value":9`) || strings.Contains(string(raw), "Pod 用量达到峰值。") != (version == 3) {
				t.Fatalf("version %d lost isolation or evidence", version)
			}
		}
		batch := map[string]any{"version": 3, "edits": []any{map[string]any{"key": block.Key, "width": "half", "title": "资源用量"}}}
		for _, tc := range []struct {
			user, suffix string
			want         int
		}{
			{"bob", "/preview", 404}, {"olivia", "/preview", 200}, {"olivia", "/preview", 200},
			{"olivia", "", 200}, {"olivia", "", 409},
		} {
			status, body := api(t, tc.user, "POST", base+"/revisions"+tc.suffix, batch)
			if status != tc.want || (status == 200 && tc.suffix == "/preview" && !strings.Contains(string(body), "资源用量")) {
				t.Fatalf("review %s %s: %d %s", tc.user, tc.suffix, status, body)
			}
		}
		for version := 3; version <= 4; version++ {
			status, body := api(t, "olivia", "GET", fmt.Sprintf("%s/versions/%d", base, version), nil)
			if status != 200 || strings.Contains(string(body), "资源用量") != (version == 4) || !strings.Contains(string(body), `"value":9`) {
				t.Fatalf("pinned report changed: v%d %d %s", version, status, body)
			}
		}
	})
	if _, err := testPool.Exec(ctx, `DELETE FROM agent_steps WHERE run_id = $1`, *first.RunID); err != nil {
		t.Fatal(err)
	}
	assertCode(read, ref, "ref_expired")
	status, raw = api(t, "olivia", "GET", fmt.Sprintf("/api/v1/pages/%d/versions/%d", receipt.PageID, receipt.Version), nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"value":7`) || !strings.Contains(string(raw), `"timezone":"Asia/Shanghai"`) {
		t.Fatalf("frozen snapshot was lost: %d %s", status, raw)
	}
	if _, err := testPool.Exec(ctx, `DELETE FROM assistant_messages WHERE id = $1`, first.ID); err != nil {
		t.Fatal(err)
	}
	assertCode(read, ref, "ref_not_found")
}

func TestPageEvidenceStateUsesStructuredResults(t *testing.T) {
	for _, tc := range []struct {
		name, observation, result, want string
	}{
		{"query_promql", "", `{"mode":"range","series_total":1}`, "ok"},
		{"query_promql", "", `{"mode":"instant","total":0}`, "empty"},
		{"query_logql", "", `{"returned":2,"level_counts":{"info":2}}`, "ok"},
		{"query_logql", "", `{"returned":2,"level_counts":{"error":1}}`, "abnormal"},
		{"log_stats", "", `{"partial":true,"total":0}`, "unknown"},
		{"log_stats", "", `{"coverage":{"complete":false},"levels":[{"level":"CrIT","count":1}]}`, "abnormal"},
		{"log_stats", "", `{"coverage":{"complete":false},"total":9}`, "unknown"},
		{"query_traces", "", `{"returned":1,"traces_with_error":0}`, "ok"},
		{"query_traces", "", `{"returned":1,"traces_with_error":1}`, "abnormal"},
		{"log_samples", agent.ObservationPartialScan, `{"returned":0}`, "unknown"},
		{"query_promql", agent.ObservationNoData, `{"series_total":1}`, "empty"},
	} {
		for _, summary := range []string{"No anomaly", "）无异常：没有数据"} {
			step := agent.Step{Name: tc.name, Status: agent.StepOK, Summary: summary, Result: summary, Concluded: true, Observation: tc.observation}
			if got := pageEvidenceState(step, json.RawMessage(tc.result)); got != tc.want {
				t.Errorf("%s %s: got %s, want %s", tc.name, tc.result, got, tc.want)
			}
		}
	}
	if got := pageEvidenceState(agent.Step{Status: agent.StepError}, nil); got != "error" {
		t.Fatalf("failed query state = %s", got)
	}
}

func TestPageHistoryNoteFitsBudget(t *testing.T) {
	template, _ := pages.Template("service-error-spike")
	note := pageTemplateNote(template)
	for _, want := range []string{`"template_key":"service-health"`, `"slots":`, `"skills":["service-error-rate","service-latency"]`, `"notes":`} {
		if !strings.Contains(note, want) || strings.Contains(note, `"kind":"platform"`) {
			t.Fatalf("selected template guidance = %s", note)
		}
	}
	tool := (&Module{}).pageTool(turn{}, nil, "en", template.Key)
	result, err := tool.RunWithSteps(context.Background(), auth.User{}, json.RawMessage(`{"template_key":"trend-comparison"}`), nil)
	if err != nil || !result.Rejected || !strings.Contains(result.Content, template.Key) || strings.Contains(tool.Description, template.Notes) {
		t.Fatalf("selected template changed fixed tool text or did not constrain publication: %+v, %v", result, err)
	}
	refs := []historyPageRef{
		{Ref: "m50:E1", Tool: "query_promql", Summary: "preferred", Picks: []string{"series"}},
		{Ref: "m51:E2", Tool: "query_promql", Summary: "more recent", Picks: []string{"value"}},
	}
	first := (pageHistoryContext{refs: refs[:1]}).note(4096)
	history := pageHistoryContext{refs: refs}
	if note := history.note(len(first)); note != first || !strings.Contains(note, refs[0].Ref) {
		t.Fatalf("budget did not keep the preferred reference: %s", note)
	}
	if note := history.note(len(first) - 1); note != "" {
		t.Fatalf("reference over budget: %s", note)
	}
	if strings.Contains(first, "<page_revision_targets>") {
		t.Fatalf("unexpected revision list before publication: %s", first)
	}
	history.revisions = []string{"page_id=42 v2 回复消息 m50 模板 trend-comparison"}
	revisions := (pageHistoryContext{revisions: history.revisions}).note(4096)
	if note := history.note(len(revisions) + len(first)); revisions == "" || note != revisions+first || !strings.Contains(note, "page_id=42") {
		t.Fatalf("revisions and references did not share the budget: %s", note)
	}
}

type referenceRow func(...any) error

func (r referenceRow) Scan(dest ...any) error { return r(dest...) }

type referenceDB struct {
	db
	row pgx.Row
}

func (d referenceDB) QueryRow(context.Context, string, ...any) pgx.Row { return d.row }

func TestPageReferenceErrorsBeforePayloadRead(t *testing.T) {
	ctx := context.Background()
	id := int64(12)
	indexed := referenceRow(func(dest ...any) error {
		*dest[0].(**int64) = &id
		*dest[1].(*int64) = 3
		return nil
	})
	base := agent.Step{ID: 3, RunID: id, Ref: "E1", Name: "query_promql", Status: agent.StepOK, Kind: agent.StepTool}
	for _, tc := range []struct {
		name, code string
		row        pgx.Row
		step       *agent.Step
	}{
		{"foreign or deleted message", "ref_not_found", referenceRow(func(...any) error { return pgx.ErrNoRows }), nil},
		{"step deleted", "ref_expired", indexed, nil},
		{"downgraded viewer", "ref_forbidden", indexed, &base},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := map[string]agent.Step{}
			if tc.step != nil {
				steps["E1"] = *tc.step
			}
			reader := pageRefs{db: referenceDB{row: tc.row}, user: auth.User{ID: 1, Role: "viewer"}, conversation: 7,
				saved: map[int64]map[string]agent.Step{id: steps},
				tools: map[string]agent.Tool{"query_promql": {MinRole: "operator"}}}
			if _, err := reader.lookup(ctx, "m42:E1"); err == nil || err.(pages.Issue).Code != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
	base.Result = `{"mode":"instant","items":[{"value":7}]}`
	reader := pageRefs{user: auth.User{ID: 1, Role: "operator"}, conversation: 7,
		tools:   map[string]agent.Tool{"query_promql": {MinRole: "operator"}},
		current: map[string]agent.Step{"E1": base, "E2": {Ref: "E2", Origin: "E1"}}}
	source, err := reader.lookup(ctx, "E2")
	if err != nil || source.Ref != "E2" || source.Kind != "query_promql" || string(source.Result) != base.Result {
		t.Fatalf("original result was not resolved: %+v, %v", source, err)
	}
}

func TestInferPageBindingsWildcardRequiresUniqueSource(t *testing.T) {
	template := pages.PageTemplate{Slots: []pages.TemplateSlot{{Key: "summary", Sources: []pages.SlotSource{{Kind: "*"}}}}}
	refs := []historyPageRef{{Ref: "E1", Tool: "query_promql"}, {Ref: "E2", Tool: "query_logql"}}
	if bindings := inferPageBindings(template, refs[:1], true); bindings["summary"].Ref != "E1" {
		t.Fatalf("missing unique wildcard binding: %+v", bindings)
	}
	if bindings := inferPageBindings(template, refs, true); len(bindings) != 0 {
		t.Fatalf("ambiguous wildcard should stay unbound: %+v", bindings)
	}
}

func TestConvertPageWithCustomTemplate(t *testing.T) {
	setup(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := agent.New(testPool, log)
	tool := agent.Tool{
		Name: "query_promql", MinRole: "operator", Source: "builtin", Resident: chatting, ReadOnly: true,
		Schema: json.RawMessage(`{"type":"object"}`),
		Run: func(_ context.Context, _ auth.User, _ json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{
				Content: `{"mode":"instant","items":[{"labels":{"pod":"api"},"value":7}]}`,
				Summary: "1 item",
			}, nil
		},
	}
	service := pages.New(testPool, log, 180, 20)
	module := New(testPool, testModels, engine, agent.Toolbox{agent.Static{tool}}, log)
	module.UsePages(service)
	handler := httpapi.New(auth.NewService(testPool), config.Config{Server: config.Server{Timezone: "Asia/Shanghai"}}, "test", fstest.MapFS{}, log, testPool.Ping, module, service)
	previousServer := testServer
	testServer = httptest.NewServer(handler)
	t.Cleanup(func() { testServer.Close(); testServer = previousServer })

	var oliviaID, bobID int64
	if err := testPool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'olivia'`).Scan(&oliviaID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'bob'`).Scan(&bobID); err != nil {
		t.Fatal(err)
	}

	spec := pages.CustomTemplateLayout{
		LayoutPreset: "standard",
		Slots: []pages.TemplateSlot{
			{Key: "top_pods", Label: "Top Pods", Required: true, Sources: []pages.SlotSource{{Kind: "query_promql", Pick: "vector.topk"}}},
		},
		Blocks: []pages.TemplateBlock{
			{Key: "pod_rank", Type: "ranking", Title: "Pod 排行", Width: "full", Slots: []string{"top_pods"}},
		},
		Cover: []string{"pod_rank"},
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}

	var oliviaTplID, bobPrivateTplID, platformTplID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO page_templates
		(owner_id, name, category, scope, theme, template_key, template_version, bindings, layout_spec)
		VALUES ($1, 'Olivia Custom', 'analysis', 'personal', 'auto', 'general-analysis', 1, '{}', $2) RETURNING id`,
		oliviaID, specJSON).Scan(&oliviaTplID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO page_templates
		(owner_id, name, category, scope, theme, template_key, template_version, bindings, layout_spec)
		VALUES ($1, 'Bob Private Custom', 'analysis', 'personal', 'auto', 'general-analysis', 1, '{}', $2) RETURNING id`,
		bobID, specJSON).Scan(&bobPrivateTplID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO page_templates
		(owner_id, name, category, scope, theme, template_key, template_version, bindings, layout_spec)
		VALUES ($1, 'Platform Custom', 'analysis', 'platform', 'auto', 'general-analysis', 1, '{}', $2) RETURNING id`,
		bobID, specJSON).Scan(&platformTplID); err != nil {
		t.Fatal(err)
	}

	conv := newConversation(t, "olivia")
	path := fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID)
	testModels.set(llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("", tool.Name, `{"instant":true}`)),
		llmtest.Text("这是助手回复的正文，不应作为 excerpt 附着到自定义模板中。"),
	))
	first := donePayload(t, chat(t, "olivia", conv.ID, "查询 Pod", nil))

	// Converting with olivia's custom:<id> infers bindings automatically and omits extra excerpts.
	oliviaKey := fmt.Sprintf("custom:%d", oliviaTplID)
	status, raw := api(t, "olivia", "POST", path+"/report", map[string]any{
		"template_key": oliviaKey,
		"message_id":   first.ID,
	})
	if status != http.StatusCreated {
		t.Fatalf("convert with personal custom template: %d %s", status, raw)
	}
	receipt := decode[pages.Receipt](t, raw)
	status, body := api(t, "olivia", "GET", fmt.Sprintf("/api/v1/pages/%d/versions/%d", receipt.PageID, receipt.Version), nil)
	if status != http.StatusOK {
		t.Fatalf("fetch converted custom page: %d %s", status, body)
	}
	detail := decode[struct {
		TemplateKey string         `json:"template_key"`
		Snapshot    pages.Snapshot `json:"snapshot"`
	}](t, body)
	if detail.TemplateKey != oliviaKey || len(detail.Snapshot.Blocks) != 1 || detail.Snapshot.Blocks[0].Key != "pod_rank" {
		t.Fatalf("expected only custom template block pod_rank without excerpts, got template=%q blocks=%+v", detail.TemplateKey, detail.Snapshot.Blocks)
	}

	// Studio edits do not change the preset version. Only the edited layout gets a new receipt.
	if _, err := testPool.Exec(ctx, `UPDATE page_templates SET theme = 'compact', updated_at = clock_timestamp() WHERE id = $1`, oliviaTplID); err != nil {
		t.Fatal(err)
	}
	var edited pages.Receipt
	for attempt := 0; attempt < 2; attempt++ {
		status, raw := api(t, "olivia", "POST", path+"/report", map[string]any{"template_key": oliviaKey, "message_id": first.ID})
		if status != http.StatusCreated {
			t.Fatalf("convert after Studio edit: %d %s", status, raw)
		}
		got := decode[pages.Receipt](t, raw)
		if got.PageID == receipt.PageID || attempt > 0 && (edited.PageID != got.PageID || edited.Version != got.Version) {
			t.Fatalf("incorrect deduplication after edit: old=%+v edited=%+v got=%+v", receipt, edited, got)
		}
		edited = got
	}
	for _, check := range []struct {
		page pages.Receipt
		want string
	}{{receipt, "auto"}, {edited, "compact"}} {
		status, raw := api(t, "olivia", "GET", fmt.Sprintf("/api/v1/pages/%d/versions/%d", check.page.PageID, check.page.Version), nil)
		if status != http.StatusOK || decode[struct{ Snapshot pages.Snapshot }](t, raw).Snapshot.Theme != check.want {
			t.Fatalf("expected frozen theme %q, got %d %s", check.want, status, raw)
		}
	}

	// Private custom:<id> owned by bob must be rejected for olivia.
	status, raw = api(t, "olivia", "POST", path+"/report", map[string]any{
		"template_key": fmt.Sprintf("custom:%d", bobPrivateTplID),
		"message_id":   first.ID,
	})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), "template_not_found") {
		t.Fatalf("expected 400 template_not_found for foreign private custom template: %d %s", status, raw)
	}

	// Platform custom:<id> owned by bob is usable by olivia.
	platformKey := fmt.Sprintf("custom:%d", platformTplID)
	status, raw = api(t, "olivia", "POST", path+"/report", map[string]any{
		"template_key": platformKey,
		"message_id":   first.ID,
	})
	if status != http.StatusCreated {
		t.Fatalf("convert with platform custom template: %d %s", status, raw)
	}
}

func TestConvertPageCustomTemplateWhatIfOverridesAndBlankStudio(t *testing.T) {
	setup(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := agent.New(testPool, log)
	promTool := agent.Tool{
		Name: "query_promql", MinRole: "operator", Source: "builtin", Resident: chatting, ReadOnly: true,
		Schema: json.RawMessage(`{"type":"object"}`),
		Run: func(_ context.Context, _ auth.User, _ json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{
				Content: `{"mode":"instant","items":[{"labels":{"pod":"api"},"value":7}]}`,
				Summary: "1 item",
			}, nil
		},
	}
	service := pages.New(testPool, log, 180, 20)
	module := New(testPool, testModels, engine, agent.Toolbox{agent.Static{promTool}}, log)
	module.UsePages(service)
	handler := httpapi.New(auth.NewService(testPool), config.Config{Server: config.Server{Timezone: "Asia/Shanghai"}}, "test", fstest.MapFS{}, log, testPool.Ping, module, service)
	previousServer := testServer
	testServer = httptest.NewServer(handler)
	t.Cleanup(func() { testServer.Close(); testServer = previousServer })

	var oliviaID int64
	if err := testPool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'olivia'`).Scan(&oliviaID); err != nil {
		t.Fatal(err)
	}

	slottedSpec, err := json.Marshal(pages.CustomTemplateLayout{
		LayoutPreset: "standard",
		Slots: []pages.TemplateSlot{
			{Key: "top_pods", Label: "Top Pods", Required: true, Sources: []pages.SlotSource{{Kind: "query_promql", Pick: "vector.topk"}}},
			{Key: "scenario", Label: "Scenario", Sources: []pages.SlotSource{{Kind: "show_ui", Pick: "frozen"}}},
		},
		Blocks: []pages.TemplateBlock{
			{Key: "pod_rank", Type: "ranking", Title: "Pod 排行", Width: "full", Slots: []string{"top_pods"}},
			{Key: "sim", Type: "what_if", Title: "扩容推演", Width: "half", Slots: []string{"scenario"}},
		},
		Cover: []string{"pod_rank"},
	})
	if err != nil {
		t.Fatal(err)
	}
	blankSpec, err := json.Marshal(pages.CustomTemplateLayout{
		LayoutPreset: "two-column",
		Blocks: []pages.TemplateBlock{
			{Key: "summary", Type: "callout", Title: "结论摘要", Width: "full"},
			{Key: "notes", Type: "text", Title: "说明", Width: "half"},
			{Key: "sim", Type: "what_if", Title: "推演", Width: "half"},
		},
		Cover: []string{"summary"},
	})
	if err != nil {
		t.Fatal(err)
	}

	var slottedID, blankID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO page_templates
		(owner_id, name, category, scope, theme, template_key, template_version, bindings, layout_spec)
		VALUES ($1, 'Slotted WhatIf Custom', 'analysis', 'personal', 'editorial', 'general-analysis', 1, '{}', $2) RETURNING id`,
		oliviaID, slottedSpec).Scan(&slottedID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO page_templates
		(owner_id, name, category, scope, theme, template_key, template_version, bindings, layout_spec)
		VALUES ($1, 'Blank Studio Custom', 'analysis', 'personal', 'executive', 'general-analysis', 1, '{}', $2) RETURNING id`,
		oliviaID, blankSpec).Scan(&blankID); err != nil {
		t.Fatal(err)
	}
	slottedKey := fmt.Sprintf("custom:%d", slottedID)
	blankKey := fmt.Sprintf("custom:%d", blankID)

	conv := newConversation(t, "olivia")
	path := fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID)
	const showUIArgs = `{"components":[
		{"id":"root","component":"Column","children":["sim","cmp","canvas"]},
		{"id":"sim","component":"WhatIf","title":"扩容推演","controls":[
			{"key":"qps","label":"峰值 QPS","min":100,"max":5000,"step":100,"value":1200,"unit":"req/s"},
			{"key":"replicas","label":"副本数","min":1,"max":16,"step":1,"value":4}
		],"metrics":[
			{"label":"单副本负载","expr":"qps / replicas","unit":"req/s"}
		]},
		{"id":"cmp","component":"CompareCard","title":"变更对比","leftLabel":"前","rightLabel":"后","items":[{"label":"P99","left":100,"right":80,"unit":"ms"}]},
		{"id":"canvas","component":"VisualCanvas","title":"扩容链路图","html":"<svg viewBox=\"0 0 120 40\"><rect x=\"4\" y=\"4\" width=\"112\" height=\"32\"/></svg>","caption":"只读示意图"}
	]}`
	testModels.set(llmtest.NewScripted(
		llmtest.Tools(
			llmtest.Call("", promTool.Name, `{"instant":true}`),
			llmtest.Call("", showUITool, showUIArgs),
		),
		llmtest.Text("扩容至 8 副本可将单副本负载降至 150 req/s。"),
	))
	msgWithUI := donePayload(t, chat(t, "olivia", conv.ID, "评估扩容方案", nil))
	if msgWithUI.RunID == nil {
		t.Fatal("missing run id")
	}
	var uiStepID int64
	if err := testPool.QueryRow(ctx, `SELECT id FROM agent_steps WHERE run_id = $1 AND name = $2 ORDER BY id DESC LIMIT 1`,
		*msgWithUI.RunID, showUITool).Scan(&uiStepID); err != nil {
		t.Fatalf("find show_ui step: %v", err)
	}

	// (a) custom:<id> + what_if_mode: "adjusted" + what_if_overrides succeeds (201) and preserves user_adjusted assumption.
	status, raw := api(t, "olivia", "POST", path+"/report", map[string]any{
		"template_key": slottedKey,
		"message_id":   msgWithUI.ID,
		"what_if_mode": "adjusted",
		"what_if_overrides": []WhatIfOverride{{
			StepID:      uiStepID,
			ComponentID: "sim",
			Values:      map[string]float64{"replicas": 8},
		}},
	})
	if status != http.StatusCreated {
		t.Fatalf("custom:<id> with what_if_overrides failed: %d %s", status, raw)
	}
	receipt := decode[pages.Receipt](t, raw)
	status, body := api(t, "olivia", "GET", fmt.Sprintf("/api/v1/pages/%d/versions/%d", receipt.PageID, receipt.Version), nil)
	if status != http.StatusOK {
		t.Fatalf("fetch custom what_if page: %d %s", status, body)
	}
	detail := decode[struct {
		TemplateKey string         `json:"template_key"`
		Snapshot    pages.Snapshot `json:"snapshot"`
	}](t, body)
	if detail.TemplateKey != slottedKey {
		t.Fatalf("template_key = %q, want %q", detail.TemplateKey, slottedKey)
	}
	var foundWhatIf, foundCompare, foundCanvas, foundRank bool
	for _, b := range detail.Snapshot.Blocks {
		switch b.Type {
		case "ranking":
			foundRank = true
		case "compare_card":
			foundCompare = true
		case "visual_canvas":
			foundCanvas = true
		case "what_if":
			if foundWhatIf || b.Key != "sim" || b.Width != "half" {
				t.Fatalf("expected one frozen scenario in its Studio slot, got %q, width %q", b.Key, b.Width)
			}
			foundWhatIf = true
			data, _ := b.Data.(map[string]any)
			if data["assumption_source"] != whatIfAssumptionAdjusted {
				t.Fatalf("expected user_adjusted assumption_source, got %+v", data["assumption_source"])
			}
			adj, _ := data["adjusted"].(map[string]any)
			metrics, _ := adj["metrics"].([]any)
			if len(metrics) == 0 || metrics[0].(map[string]any)["value"] != 150.0 {
				t.Fatalf("expected adjusted metric 150 req/s, got %+v", adj)
			}
		}
	}
	if !foundRank || !foundWhatIf || !foundCompare || !foundCanvas {
		t.Fatalf("expected ranking + what_if + compare_card + visual_canvas blocks on custom template, got %+v", detail.Snapshot.Blocks)
	}

	// (b1) Blank Studio template (slots: []) converts tool+UI conversation cleanly without 422.
	status, raw = api(t, "olivia", "POST", path+"/report", map[string]any{
		"template_key": blankKey,
		"message_id":   msgWithUI.ID,
		"what_if_mode": "adjusted",
		"what_if_overrides": []WhatIfOverride{{
			StepID:      uiStepID,
			ComponentID: "sim",
			Values:      map[string]float64{"replicas": 8},
		}},
	})
	if status != http.StatusCreated {
		t.Fatalf("blank Studio template conversion with UI failed: %d %s", status, raw)
	}

	// (b2) Blank Studio template (slots: []) also converts a plain prose-only conversation without 422.
	testModels.set(llmtest.NewScripted(llmtest.Text("服务当前运行正常，暂无异常告警。")))
	proseMsg := donePayload(t, chat(t, "olivia", conv.ID, "总结一下当前状态", nil))
	status, raw = api(t, "olivia", "POST", path+"/report", map[string]any{
		"template_key": blankKey,
		"message_id":   proseMsg.ID,
	})
	if status != http.StatusCreated {
		t.Fatalf("blank Studio template conversion of prose-only reply failed: %d %s", status, raw)
	}
	proseReceipt := decode[pages.Receipt](t, raw)
	status, body = api(t, "olivia", "GET", fmt.Sprintf("/api/v1/pages/%d/versions/%d", proseReceipt.PageID, proseReceipt.Version), nil)
	if status != http.StatusOK {
		t.Fatalf("fetch blank Studio prose page: %d %s", status, body)
	}
	proseDetail := decode[struct {
		TemplateKey string         `json:"template_key"`
		Snapshot    pages.Snapshot `json:"snapshot"`
	}](t, body)
	if proseDetail.TemplateKey != blankKey || len(proseDetail.Snapshot.Blocks) == 0 {
		t.Fatalf("expected blocks on blank Studio prose report, got template=%q blocks=%+v", proseDetail.TemplateKey, proseDetail.Snapshot.Blocks)
	}
}
