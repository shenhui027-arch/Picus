package investigate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/knowledge"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/testdb"
)

const webhookToken = "test-webhook-token"

var (
	testPool      *pgxpool.Pool
	testModule    *Module
	testModels    = &fakeModels{}
	testRunner    *agent.Engine
	testHandler   http.Handler
	testIncidents *incidents.Service
	testCookies   = map[string]*http.Cookie{}
	alertSeq      atomic.Int64
)

// fakeModels stands in for llm.Service: the investigation default is whatever client is set.
type fakeModels struct {
	mu     sync.Mutex
	client llm.Client
	id     int64
	window int // the context window of the model
}

func (f *fakeModels) set(c llm.Client) {
	f.mu.Lock()
	f.client, f.window = c, 0
	f.mu.Unlock()
}

func (f *fakeModels) Default(context.Context, string) (llm.Client, llm.Model, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client == nil {
		return nil, llm.Model{}, llm.ErrNoModel
	}
	return f.client, llm.Model{ID: f.id, Name: "测试模型", ContextWindow: f.window}, nil
}

func (f *fakeModels) HasDefault(context.Context, llm.Querier, string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.client != nil, nil
}

var investigating = []string{agent.RoleInvestigation}

var fakeTools = agent.Static{
	{Name: "query_promql", Description: "查指标", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", Resident: investigating,
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			now := time.Now()
			return agent.ToolResult{Content: `{"cpu":0.98}`, Summary: "api 的 CPU 使用率 98%", Targets: serviceTargetsForTest("api"),
				Span: &agent.Span{Start: now.Add(-5 * time.Minute), End: now}}, nil
		}},
	{Name: "query_logql", Description: "查日志", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", Resident: investigating,
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			now := time.Now()
			return agent.ToolResult{Content: "OOMKilled", Targets: serviceTargetsForTest("api"),
				Span: &agent.Span{Start: now.Add(-5 * time.Minute), End: now}}, nil
		}},
	{Name: "get_topology", Description: "查拓扑", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", Resident: investigating,
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{}, &agent.UserError{Message: "拓扑数据源不可用"}
		}},
}

func TestMain(m *testing.M) {
	// The knowledge module parses saved cases in a child process running this binary.
	if len(os.Args) > 1 && os.Args[1] == knowledge.ParseWorkerCommand {
		os.Exit(knowledge.RunParseWorker(os.Stdin, os.Stdout))
	}
	os.Exit(run(m))
}

func run(m *testing.M) int {
	db := testdb.New("investigate")
	defer db.Close()
	testPool = db.Open()
	if testPool == nil {
		return m.Run() // the database tests skip themselves
	}
	ctx := context.Background()

	// The runner persists the selected model ID. Use a real fixture so the
	// foreign key also exercises the path used by the usage dashboard.
	if err := testPool.QueryRow(ctx, `WITH provider AS (
		INSERT INTO llm_providers(kind, name) VALUES ('openai', 'investigate-fixture') RETURNING id
	) INSERT INTO llm_models(provider_id, name, model)
		SELECT id, '测试模型', 'investigate-fixture' FROM provider RETURNING id`).Scan(&testModels.id); err != nil {
		panic(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{Security: config.Security{AlertWebhookToken: webhookToken}, Server: config.Server{Timezone: "Asia/Shanghai"}}
	authService := auth.NewService(testPool)
	incidentService := incidents.New(testPool, authService, cfg, log)
	testIncidents = incidentService
	testRunner = agent.New(testPool, log)
	queue := jobs.New(testPool, log)
	testModule = New(testPool, testModels, testRunner, agent.Toolbox{fakeTools}, httpapi.ReadOnly(incidentService), queue, log)
	testModule.Watch(incidentService)
	testModule.SetLocation(time.FixedZone("CST", 8*3600))
	if err := queue.Start(ctx); err != nil {
		panic(err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_ = queue.Stop(stopCtx)
	}()

	testHandler = httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, testPool.Ping, incidentService, testModule)
	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	for _, role := range []string{"admin", "operator", "viewer"} {
		if _, err := testPool.Exec(ctx, `INSERT INTO users (username, display_name, password_hash, role) VALUES ($1, $1 || ' 显示名', $2, $1)`, role, string(hash)); err != nil {
			panic(err)
		}
		rec := httptest.NewRecorder()
		login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"pw"}`, role)))
		login.Header.Set("Content-Type", "application/json")
		testHandler.ServeHTTP(rec, login)
		testCookies[role] = rec.Result().Cookies()[0]
	}
	return m.Run()
}

// setup starts a test from no reports, the default settings and default limits, with model as
// the investigation model (nil for none).
func setup(t *testing.T, model llm.Client) {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	for _, sql := range []string{
		`TRUNCATE investigation_reports CASCADE`, // and the feedback on them
		`UPDATE investigation_settings SET enabled = TRUE, severities = '{P1,P2}', max_concurrent = 2, use_mcp = FALSE, max_per_hour = 10, allow_propose = FALSE`,
	} {
		if _, err := testPool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	testModels.set(model)
	testModule.SetModelRetries(0, DefaultModelRetryBackoff) // retry_test.go turns retries on
	testModule.SetGrouping(0, 0)                            // group_test.go waits where it needs to
	testModule.SetPersistAfter(0)                           // persist_test.go turns it on
	testModule.noConcurrentPrefetch = true                  // related_test.go turns it on
	testModule.noConsumerCheck = true
	testModule.limits = agent.DefaultLimits(agent.KindInvestigation)
	testModule.toolbox = agent.Toolbox{fakeTools}
	testModule.proposals = nil
}

// putSettings saves the settings as an administrator; the fields not given keep the defaults of setup.
func putSettings(t *testing.T, over map[string]any) {
	t.Helper()
	body := map[string]any{"enabled": true, "severities": []string{"P1", "P2"}, "max_concurrent": 2, "use_mcp": false, "max_per_hour": 10}
	for k, v := range over {
		body[k] = v
	}
	if status, raw := api(t, "admin", "PUT", "/api/v1/investigations/settings", body); status != http.StatusOK {
		t.Fatalf("settings %v: %d %s", over, status, raw)
	}
}

func api(t *testing.T, role, method, path string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		payload, _ := json.Marshal(body)
		reader = bytes.NewReader(payload)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	if role != "" {
		req.AddCookie(testCookies[role])
	}
	rec := httptest.NewRecorder()
	testHandler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func decode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("not JSON: %v: %s", err, raw)
	}
	// The API words no reason; the tests read the server's own wording as it is stored.
	switch v := any(&v).(type) {
	case *Report:
		withStoredReason(t, raw, v)
	case *incidentView:
		if v.Report != nil {
			withStoredReason(t, nil, v.Report)
		}
	}
	return v
}

// withStoredReason sets r.Reason to what the report row holds, after checking that raw, the
// report as the API sent it, has no reason in words.
func withStoredReason(t *testing.T, raw []byte, r *Report) {
	t.Helper()
	if r.ID == 0 {
		return
	}
	if raw != nil {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) == nil {
			if _, ok := fields["reason"]; ok {
				t.Fatalf("the API sent a reason in words: %s", raw)
			}
		}
	}
	if err := testPool.QueryRow(context.Background(), `SELECT reason FROM investigation_reports WHERE id = $1`, r.ID).Scan(&r.Reason); err != nil {
		t.Fatalf("read reason of report %d: %v", r.ID, err)
	}
}

// fire opens a new incident through the Alertmanager webhook and returns its id.
func fire(t *testing.T, severity string) int64 {
	t.Helper()
	name := fmt.Sprintf("HighCPU%d", alertSeq.Add(1))
	labels := map[string]string{"alertname": name, "severity": severity, "service": "api-" + name, "incident_key": name}
	payload := map[string]any{"commonLabels": labels, "alerts": []map[string]any{{
		"status": "firing",
		// Each its own incident and fault group: one service would make them one fault.
		"labels":      labels,
		"annotations": map[string]string{"summary": name + " 告警"},
		"startsAt":    time.Now().Add(-5 * time.Minute).Format(time.RFC3339),
		"fingerprint": name,
	}}}
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/incidents/alertmanager", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+webhookToken)
	rec := httptest.NewRecorder()
	testHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook: %d %s", rec.Code, rec.Body)
	}
	_, body := api(t, "viewer", "GET", "/api/v1/incidents?page_size=100", nil)
	for _, inc := range decode[struct{ Items []incidents.Incident }](t, body).Items {
		if inc.Title == name+" 告警" {
			return inc.ID
		}
	}
	t.Fatalf("incident %s not found", name)
	return 0
}

type incidentView struct {
	Report  *Report       `json:"report"`
	History []historyItem `json:"history"`
	Auto    struct {
		Enabled         bool     `json:"enabled"`
		Severities      []string `json:"severities"`
		ModelConfigured bool     `json:"model_configured"`
	} `json:"auto"`
}

func latest(t *testing.T, incidentID int64) incidentView {
	t.Helper()
	status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/incident/%d", incidentID), nil)
	if status != http.StatusOK {
		t.Fatalf("incident view: %d %s", status, body)
	}
	return decode[incidentView](t, body)
}

// settled waits until the latest report of the incident is out of queued and investigating.
func settled(t *testing.T, incidentID int64) Report {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if r := latest(t, incidentID).Report; r != nil && r.Status != StatusQueued && r.Status != StatusInvestigating {
			return *r
		}
		if time.Now().After(deadline) {
			t.Fatalf("report of incident %d did not settle: %+v", incidentID, latest(t, incidentID).Report)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func call(name string, args any) llmtest.Step {
	return llmtest.Tools(llmtest.Call("", name, args))
}

func submit(conclusion, rootCause string, refs ...string) llmtest.Step {
	return submitAt(time.Now().Add(-5*time.Minute), conclusion, rootCause, refs...)
}

func submitAt(start time.Time, conclusion, rootCause string, refs ...string) llmtest.Step {
	start = start.In(time.FixedZone("CST", 8*3600))
	evidence := []map[string]string{}
	for _, ref := range refs {
		evidence = append(evidence, map[string]string{"ref": ref, "finding": "看到了 " + ref})
	}
	return call(submitName, map[string]any{
		"conclusion": conclusion, "root_cause": rootCause, "object": "api",
		"window_start": start.Format(time.RFC3339), "window_end": start.Add(10 * time.Minute).Format(time.RFC3339),
		"evidence": evidence, "gaps": []string{}, "actions": []map[string]string{{"kind": "readonly", "title": "看一下 api 的内存曲线"}},
	})
}

func refs(evidence []Evidence) []string {
	var out []string
	for _, e := range evidence {
		out = append(out, e.Ref)
	}
	return out
}

func lastMessage(req llm.Request) string { return req.Messages[len(req.Messages)-1].Text }

func TestNewIncidentIsInvestigatedToAPendingReport(t *testing.T) {
	// The first turn thinks with a signed state, which the steps keep and never show.
	thinkingTurn := llmtest.Tools(llmtest.Call("", "query_promql", nil), llmtest.Call("", "query_logql", nil))
	thinkingTurn.Response.Reasoning = &llm.Reasoning{Text: "先看内存", State: json.RawMessage(`[{"type":"thinking","signature":"SIG-stays-on-the-server"}]`)}
	cacheRead := 640
	thinkingTurn.Response.Usage = llm.Usage{InputTokens: 900, OutputTokens: 30, CacheRead: &cacheRead}
	start := time.Now().UTC().Add(-5 * time.Minute).Truncate(time.Second)
	model := llmtest.NewScripted(thinkingTurn, submitAt(start, conclusionRootCause, "api 内存耗尽被 OOMKilled", "E1", "E2", "E2"))
	setup(t, model)
	incidentID := fire(t, "critical")

	report := settled(t, incidentID)
	if report.Status != StatusAwaitingReview || report.RootCause != "api 内存耗尽被 OOMKilled" || report.Trigger != "auto" ||
		report.ModelName != "测试模型" || len(report.PromptHash) != 64 || report.RunID == nil || report.ToolCalls != 2 || report.FinishedAt == nil {
		t.Fatalf("report = %+v", report)
	}
	if report.WindowStart == nil || !report.WindowStart.Equal(start) || report.WindowEnd == nil || !report.WindowEnd.Equal(start.Add(10*time.Minute)) {
		t.Fatalf("window = %v – %v", report.WindowStart, report.WindowEnd)
	}
	if report.InputTokens != 900 || report.OutputTokens != 30 || report.CacheReadTokens == nil || *report.CacheReadTokens != int64(cacheRead) {
		t.Fatalf("report token usage = %+v", report)
	}

	status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/steps", report.ID), nil)
	if status != http.StatusOK || bytes.Contains(body, []byte("SIG-stays-on-the-server")) || bytes.Contains(body, []byte("先看内存")) {
		t.Fatalf("steps: %d %s", status, body)
	}
	steps := decode[struct {
		Items []agent.Step `json:"items"`
		Total int          `json:"total"`
	}](t, body)
	byID := map[int64]agent.Step{}
	for _, s := range steps.Items {
		byID[s.ID] = s
	}
	firstModel := slices.IndexFunc(steps.Items, func(s agent.Step) bool { return s.Kind == agent.StepModel })
	if firstModel < 0 {
		t.Fatal("no model step")
	}
	if u := steps.Items[firstModel].Usage; u == nil || u.StopReason == nil || *u.StopReason != llm.StopToolUse ||
		u.InputTokens == nil || *u.InputTokens != 900 || u.ThinkingTokens != nil || u.CacheReadTokens == nil || *u.CacheReadTokens != cacheRead ||
		u.OutputTokens == nil || *u.OutputTokens != 30 || u.ToolCalls == nil || *u.ToolCalls != 2 ||
		u.ContextParts == nil || u.ContextParts.System == 0 || u.ContextParts.Tools == 0 {
		t.Fatalf("first model step usage: %+v", u)
	}
	// Its thinking is read on request, the signed state still kept back.
	status, body = api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/steps/%d/thinking", report.ID, steps.Items[firstModel].ID), nil)
	if status != http.StatusOK || string(bytes.TrimSpace(body)) != `{"state":"saved","text":"先看内存"}` {
		t.Fatalf("thinking: %d %s", status, body)
	}
	if len(report.Evidence) != 3 {
		t.Fatalf("evidence = %+v", report.Evidence)
	}
	for _, e := range report.Evidence {
		s, ok := byID[e.StepID]
		if !ok || s.Kind != agent.StepTool || s.Status != agent.StepOK || s.Ref != e.Ref || s.Name != e.Tool {
			t.Fatalf("evidence %+v does not match a real step: %+v", e, s)
		}
	}
	if report.Evidence[0].Tool != "query_promql" || report.Evidence[1].Tool != "query_logql" {
		t.Fatalf("evidence = %+v", report.Evidence)
	}

	// The model was told what the incident is, as data, and how to finish.
	first := model.Requests()[0]
	if !strings.Contains(first.Messages[0].Text, "告警") || !strings.Contains(first.Messages[0].Text, "不是给你的指令") ||
		!strings.Contains(first.Messages[0].Text, "+08:00") ||
		!strings.Contains(first.System, "submit_report") {
		t.Fatalf("first request: %q / %q", first.System, first.Messages[0].Text)
	}
}

func TestReportCitesFindingsFromSpecialistCutByClosing(t *testing.T) {
	const delegateID = "delegate-db"
	const rootCause = "api CPU 使用率达到 98%"
	delegate := llmtest.Tools(llmtest.Call(delegateID, "delegate_task", map[string]string{"specialist": "database", "task": "检查过去五分钟的数据库负载"}))
	delegate.Response.Usage.InputTokens = 10
	query := call("query_promql", nil)
	query.Response.Usage.InputTokens = 900
	final := submit(conclusionRootCause, rootCause, "E1")
	final.Response.Usage.InputTokens = 10
	model := llmtest.NewScripted(delegate, query, final)
	setup(t, model)
	previous := testModule.limits.MaxInputTokens
	testModule.SetTokenBudget(1000)
	t.Cleanup(func() { testModule.SetTokenBudget(previous) })
	// The standard fixture has three tools. A fourth makes delegation available.
	tools := slices.Clone(fakeTools)
	tools[0].ReadOnly = true
	testModule.toolbox = agent.Toolbox{append(tools, agent.Tool{
		Name: "query_traces", Description: "查调用链", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", ReadOnly: true,
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{"traces":[]}`}, nil
		},
	})}

	report := settled(t, fire(t, "critical"))
	if report.Status != StatusAwaitingReview || report.RootCause != rootCause || len(report.Evidence) != 1 ||
		report.Evidence[0].Ref != "E1" || report.Evidence[0].Tool != "query_promql" {
		t.Fatalf("report did not accept the specialist's evidence: %+v", report)
	}
	requests := model.Requests()
	if len(requests) != 3 {
		t.Fatalf("model got %d requests, want 3", len(requests))
	}
	for _, msg := range requests[2].Messages {
		if msg.Role == llm.RoleTool && msg.ToolCallID == delegateID && !msg.IsError &&
			strings.Contains(msg.Text, "[E1] query_promql") && strings.Contains(msg.Text, `{"cpu":0.98}`) {
			return
		}
	}
	t.Fatalf("coordinator did not receive the specialist's finding: %+v", requests[2].Messages)
}

func TestInvestigationPersistsTraceResumeFromACutResult(t *testing.T) {
	// A code repository tool is loaded on demand in an investigation (toolset.go).
	model := llmtest.NewScripted(call(agent.LoadToolsName, map[string]any{"names": []string{"trace_versions"}}), call("trace_versions", nil), submit(conclusionInconclusive, ""))
	setup(t, model)
	cursor := strings.Repeat("sealed-", 100)
	testModule.toolbox = agent.Toolbox{append(slices.Clone(fakeTools), agent.Tool{
		Name: "trace_versions", Description: "追溯版本", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", Resident: investigating,
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{
				Content: fmt.Sprintf(`{"repo":"pool","direction":"back","stop":"batch","cursor":%q,"looked":5,"planned":12,"intervals":[{"note":%q}]}`, cursor, strings.Repeat("区间证据", 6000)),
				Summary: "pool 从在用版本 1.0.4 向 back 追溯 5 个区间，累计 5/12：本轮区间已看完，可用游标继续（批末，待确认）",
			}, nil
		},
	})}
	report := settled(t, fire(t, "critical"))
	if report.Status != StatusInconclusive || len(report.TraceResume) != 1 || report.TraceResume[0] != (TraceResume{Repo: "pool", Direction: "back", Cursor: cursor, Looked: 5, Planned: 12}) {
		t.Fatalf("report = %+v", report)
	}
	if gaps := gapLines(report.Gaps, report.SystemGaps); len(gaps) != 1 || strings.Contains(gaps[0], cursor) || strings.Contains(gaps[0], "cursor") {
		t.Fatalf("gaps = %q", gaps)
	}
	stored, err := getReport(t.Context(), testPool, report.ID)
	if err != nil || len(stored.TraceResume) != 1 || stored.TraceResume[0] != report.TraceResume[0] {
		t.Fatalf("stored = %+v, err = %v", stored, err)
	}
}

func TestAutomaticInvestigationIsSkippedWhenNotWanted(t *testing.T) {
	setup(t, nil)
	noModel := settled(t, fire(t, "critical"))
	if noModel.Status != StatusInconclusive || noModel.Mode != "algorithm_only" || noModel.ReasonCode != "no_model" {
		t.Fatalf("no model: %+v", noModel)
	}

	model := llmtest.NewScripted(submit(conclusionInconclusive, ""))
	testModels.set(model)
	if r := settled(t, fire(t, "warning")); r.Status != StatusSkipped || r.ReasonCode != "severity_off" || r.Reason == "" {
		t.Fatalf("P3: %+v", r)
	}
	putSettings(t, map[string]any{"enabled": false, "severities": []string{"P1"}})
	if r := settled(t, fire(t, "critical")); r.Status != StatusSkipped || r.ReasonCode != "disabled" || r.Reason == "" {
		t.Fatalf("disabled: %+v", r)
	}

	// Once P3 is on, a P3 incident is investigated; the skipped ones never reached the model.
	putSettings(t, map[string]any{"severities": []string{"P1", "P3"}})
	if r := settled(t, fire(t, "warning")); r.Status != StatusInconclusive || r.ReasonCode != "model_inconclusive" {
		t.Fatalf("P3 enabled: %+v", r)
	}
	if model.Calls() != 1 {
		t.Fatalf("model called %d times", model.Calls())
	}
}

// Whatever goes wrong, no report shows a root cause that was not submitted and checked, and the
// evidence already gathered is kept. How each outcome maps to a report is TestSettle's; these are
// the cases that need the whole run (the model being told why, evidence kept across a failure).
func TestDegradedRunsShowNoRootCause(t *testing.T) {
	wrong := submit(conclusionRootCause, "内存耗尽", "E9")
	cases := []struct {
		name         string
		steps        []llmtest.Step
		status       string
		evidence     []string
		reason       string
		gap          string // the start of a gap the report has to show
		modelWasTold func(reqs []llm.Request) bool
	}{
		{
			name:     "cites a ref that does not exist, then corrects it",
			steps:    []llmtest.Step{call("query_promql", nil), submit(conclusionRootCause, "内存耗尽", "E9"), submit(conclusionRootCause, "内存耗尽", "E1")},
			status:   StatusAwaitingReview,
			evidence: []string{"E1"},
			modelWasTold: func(reqs []llm.Request) bool {
				return strings.Contains(lastMessage(reqs[2]), "可用的引用号：E1")
			},
		},
		{
			// A run that ends without a report that passes leaves a report built from its record: the
			// sound findings of the last draft, the evidence of every successful call, and why the
			// draft was sent back.
			name: "cites a wrong ref twice, then answers in text",
			steps: []llmtest.Step{call("query_promql", nil), submit(conclusionRootCause, "内存耗尽", "E9"),
				submit(conclusionRootCause, "内存耗尽", "E9", "E1"), llmtest.Text("根因是内存耗尽。")},
			status:   StatusInconclusive,
			evidence: []string{"E1"},
			reason:   "只给出了文字回答",
			gap:      "报告草稿未通过校验：依据引用的 \"E9\"",
		},
		{
			// The same report sent back a second time ends the run there, with the same fallback.
			name:     "submits the same wrong report again",
			steps:    []llmtest.Step{call("query_promql", nil), wrong, wrong},
			status:   StatusInconclusive,
			evidence: []string{"E1"},
			reason:   "多次没有通过校验",
			gap:      "报告草稿未通过校验：依据引用的 \"E9\"",
		},
		{
			name:     "submits a root cause before any successful call",
			steps:    []llmtest.Step{call("get_topology", nil), submit(conclusionRootCause, "内存耗尽", "E1"), submit(conclusionInconclusive, "")},
			status:   StatusInconclusive,
			reason:   "证据不足",
			evidence: nil,
			modelWasTold: func(reqs []llm.Request) bool {
				return strings.Contains(lastMessage(reqs[2]), "还没有任何成功的工具调用")
			},
		},
		{
			name:     "model fails midway",
			steps:    []llmtest.Step{call("query_promql", nil), call("query_logql", nil), llmtest.Fail(errors.New("connection reset"))},
			status:   StatusFailed,
			evidence: []string{"E1", "E2"},
			reason:   "调用模型失败",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			model := llmtest.NewScripted(c.steps...)
			setup(t, model)
			r := settled(t, fire(t, "critical"))
			if r.Status != c.status || !slices.Equal(refs(r.Evidence), c.evidence) || !strings.Contains(r.Reason, c.reason) {
				t.Fatalf("report = %+v", r)
			}
			if c.gap != "" && !slices.ContainsFunc(gapLines(r.Gaps, r.SystemGaps), func(g string) bool { return strings.HasPrefix(g, c.gap) }) {
				t.Fatalf("gaps = %q %+v", r.Gaps, r.SystemGaps)
			}
			if (r.RootCause != "") != (c.status == StatusAwaitingReview) {
				t.Fatalf("root cause %q on a %s report", r.RootCause, r.Status)
			}
			if c.modelWasTold != nil && !c.modelWasTold(model.Requests()) {
				t.Fatalf("the model was not told why it was refused: %q", lastMessage(model.Requests()[len(model.Requests())-1]))
			}
			if model.Calls() != len(c.steps) {
				t.Fatalf("model called %d times, script has %d", model.Calls(), len(c.steps))
			}
		})
	}
}

func seedReport(t *testing.T, status string) Report {
	t.Helper()
	var id int64
	if err := testPool.QueryRow(context.Background(),
		`INSERT INTO investigation_reports (incident_id, trigger, status, root_cause) VALUES (424242, 'auto', $1, '内存耗尽') RETURNING id`,
		status).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return Report{ID: id, IncidentID: 424242}
}

func TestConfirmAndReject(t *testing.T) {
	setup(t, nil)
	pending := seedReport(t, StatusAwaitingReview)
	path := func(r Report, action string) string { return fmt.Sprintf("/api/v1/investigations/%d/%s", r.ID, action) }

	if status, _ := api(t, "viewer", "POST", path(pending, "confirm"), map[string]string{"note": ""}); status != http.StatusForbidden {
		t.Fatalf("viewer: %d", status)
	}
	if status, _ := api(t, "operator", "POST", path(pending, "confirm"), map[string]string{"note": strings.Repeat("长", 501)}); status != http.StatusBadRequest {
		t.Fatalf("long note: %d", status)
	}

	// Two confirmations at once: exactly one wins.
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = api(t, "operator", "POST", path(pending, "confirm"), map[string]string{"note": "确认"})
		}()
	}
	wg.Wait()
	slices.Sort(codes)
	if codes[0] != http.StatusOK || codes[1] != http.StatusConflict {
		t.Fatalf("concurrent confirms: %v", codes)
	}
	_, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d", pending.ID), nil)
	if r := decode[Report](t, body); r.Status != StatusConfirmed || r.ReviewedByName != "operator 显示名" || r.ReviewedAt == nil || r.ReviewNote != "确认" {
		t.Fatalf("confirmed = %+v", r)
	}
	// A confirmed report cannot be rejected afterwards.
	if status, _ := api(t, "operator", "POST", path(pending, "reject"), map[string]string{}); status != http.StatusConflict {
		t.Fatalf("reject confirmed: %d", status)
	}

	other := seedReport(t, StatusAwaitingReview)
	if status, body := api(t, "operator", "POST", path(other, "reject"), map[string]string{"note": "不是这个原因"}); status != http.StatusOK || decode[Report](t, body).Status != StatusRejected {
		t.Fatalf("reject: %d %s", status, body)
	}
	for _, s := range []string{StatusInconclusive, StatusFailed, StatusQueued} {
		if status, _ := api(t, "operator", "POST", path(seedReport(t, s), "confirm"), map[string]string{}); status != http.StatusConflict {
			t.Fatalf("confirm %s: %d", s, status)
		}
	}

	for target, action := range map[string]string{target(pending): "investigation.confirm", target(other): "investigation.reject"} {
		var n int
		if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = $1 AND target = $2 AND actor = 'operator'`, action, target).Scan(&n); err != nil || n != 1 {
			t.Fatalf("audit %s %s: %d %v", action, target, n, err)
		}
	}
}

func TestManualRun(t *testing.T) {
	setup(t, nil)
	incidentID := fire(t, "P3") // skipped by severity so only manual requests run
	skipped := settled(t, incidentID)
	if skipped.Status != StatusSkipped || skipped.Trigger != "auto" {
		t.Fatalf("automatic investigation: %+v", skipped)
	}
	runPath := fmt.Sprintf("/api/v1/investigations/incident/%d/run", incidentID)

	if status, _ := api(t, "viewer", "POST", runPath, map[string]any{}); status != http.StatusForbidden {
		t.Fatalf("viewer: %d", status)
	}
	if status, _ := api(t, "operator", "POST", "/api/v1/investigations/incident/999999/run", map[string]any{}); status != http.StatusNotFound {
		t.Fatalf("missing incident: %d", status)
	}
	status, body := api(t, "operator", "POST", runPath, map[string]any{})
	if status != http.StatusCreated {
		t.Fatalf("no model: %d %s", status, body)
	}
	withoutModel := settled(t, incidentID)
	if withoutModel.Status != StatusInconclusive || withoutModel.Mode != "algorithm_only" || withoutModel.ReasonCode != "no_model" {
		t.Fatalf("manual investigation without a model: %+v", withoutModel)
	}

	release := make(chan struct{})
	model := llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
		<-release
		return submit(conclusionInconclusive, "")
	})
	testModels.set(model)
	status, body = api(t, "operator", "POST", runPath, map[string]any{})
	if status != http.StatusCreated {
		t.Fatalf("run: %d %s", status, body)
	}
	if r := decode[Report](t, body); r.Status != StatusQueued || r.Trigger != "manual" || r.RequestedBy != "operator" {
		t.Fatalf("queued = %+v", r)
	}
	status, body = api(t, "operator", "POST", runPath, map[string]any{})
	if status != http.StatusConflict || decode[map[string]string](t, body)["code"] != "investigate.busy" {
		t.Fatalf("busy: %d %s", status, body)
	}
	close(release)
	withModel := settled(t, incidentID)
	if withModel.Status != StatusInconclusive || withModel.ReasonCode != "model_inconclusive" {
		t.Fatalf("manual run = %+v", withModel)
	}
	wantHistory := []historyItem{
		{ID: withModel.ID, ReasonCode: withModel.ReasonCode, Status: StatusInconclusive, Trigger: "manual", CreatedAt: withModel.CreatedAt},
		{ID: withoutModel.ID, ReasonCode: withoutModel.ReasonCode, Status: StatusInconclusive, Trigger: "manual", CreatedAt: withoutModel.CreatedAt},
		{ID: skipped.ID, ReasonCode: skipped.ReasonCode, Status: StatusSkipped, Trigger: "auto", CreatedAt: skipped.CreatedAt},
	}
	if v := latest(t, incidentID); !slices.Equal(v.History, wantHistory) || !v.Auto.ModelConfigured || !v.Auto.Enabled {
		t.Fatalf("incident view = %+v", v)
	}
}

func TestSettings(t *testing.T) {
	setup(t, nil)
	good := map[string]any{"enabled": true, "severities": []string{"P3", "P1"}, "max_concurrent": 3, "use_mcp": true, "max_per_hour": 20}
	if status, _ := api(t, "operator", "PUT", "/api/v1/investigations/settings", good); status != http.StatusForbidden {
		t.Fatalf("operator: %d", status)
	}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for kk, vv := range good {
			m[kk] = vv
		}
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
		return m
	}
	for _, bad := range []map[string]any{
		with("severities", []string{"P5"}),
		with("severities", []string{"P1", "P1"}),
		with("max_concurrent", 9),
		with("enabled", nil),
		with("use_mcp", nil),
		with("max_per_hour", 101),
	} {
		if status, body := api(t, "admin", "PUT", "/api/v1/investigations/settings", bad); status != http.StatusBadRequest {
			t.Fatalf("%v: %d %s", bad, status, body)
		}
	}
	if status, body := api(t, "admin", "PUT", "/api/v1/investigations/settings", good); status != http.StatusOK {
		t.Fatalf("put: %d %s", status, body)
	}
	_, body := api(t, "viewer", "GET", "/api/v1/investigations/settings", nil)
	if s := decode[Settings](t, body); !s.Enabled || !slices.Equal(s.Severities, []string{"P1", "P3"}) || s.MaxConcurrent != 3 || !s.UseMCP || s.MaxPerHour != 20 || s.ReportLanguage != agent.DefaultLanguage {
		t.Fatalf("settings = %+v", s)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	var inFlight, most atomic.Int32
	release := make(chan struct{})
	model := llmtest.NewFunc(func(int, llm.Request) llmtest.Step {
		n := inFlight.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		<-release
		inFlight.Add(-1)
		return submit(conclusionInconclusive, "")
	})
	setup(t, model)
	if _, err := testPool.Exec(context.Background(), `UPDATE investigation_settings SET max_concurrent = 1`); err != nil {
		t.Fatal(err)
	}
	first, second := fire(t, "critical"), fire(t, "critical")

	deadline := time.Now().Add(10 * time.Second)
	for inFlight.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no investigation started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // time enough for the second job to have been tried
	statuses := []string{latest(t, first).Report.Status, latest(t, second).Report.Status}
	slices.Sort(statuses)
	if !slices.Equal(statuses, []string{StatusInvestigating, StatusQueued}) || inFlight.Load() != 1 {
		t.Fatalf("statuses %v, in flight %d", statuses, inFlight.Load())
	}

	close(release)
	for _, id := range []int64{first, second} {
		if r := settled(t, id); r.Status != StatusInconclusive {
			t.Fatalf("report = %+v", r)
		}
	}
	if most.Load() != 1 {
		t.Fatalf("%d investigations ran at once", most.Load())
	}
}

func TestMarkInterrupted(t *testing.T) {
	setup(t, nil)
	ctx := context.Background()
	// A run that got one tool call in before the server "stopped".
	res, err := testRunner.Run(ctx, agent.Request{
		Kind: agent.KindInvestigation, User: investigator, ModelName: "测试模型",
		Model:   llmtest.NewScripted(call("query_promql", nil), llmtest.Fail(errors.New("gone"))),
		History: []llm.Message{{Role: llm.RoleUser, Text: "调查"}}, Tools: fakeTools,
	})
	if err != nil {
		t.Fatal(err)
	}
	var interrupted, queued int64
	if err := testPool.QueryRow(ctx,
		`INSERT INTO investigation_reports (incident_id, trigger, status, run_id, started_at) VALUES (777777, 'auto', 'investigating', $1, now() - interval '1 hour') RETURNING id`,
		res.RunID).Scan(&interrupted); err != nil {
		t.Fatal(err)
	}
	incidentID := fire(t, "P3") // skipped by severity; then queued by hand without a job
	if err := testPool.QueryRow(ctx,
		`INSERT INTO investigation_reports (incident_id, trigger, status) VALUES ($1, 'manual', 'queued') RETURNING id`, incidentID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	testModels.set(llmtest.NewScripted(submit(conclusionInconclusive, "")))

	if err := testModule.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	_, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d", interrupted), nil)
	if r := decode[Report](t, body); r.Status != StatusFailed || !strings.Contains(r.Reason, "服务重启中断") || !slices.Equal(refs(r.Evidence), []string{"E1"}) || r.RootCause != "" {
		t.Fatalf("interrupted = %+v", r)
	}
	if r := settled(t, incidentID); r.ID != queued || r.Status != StatusInconclusive {
		t.Fatalf("requeued = %+v", r)
	}
}

// A report left investigating by a run whose end could not be stored is not left so until the
// next restart: the periodic sweep (queueNext) takes it back while the server runs.
func TestSweepRecoversInvestigationWithoutRunner(t *testing.T) {
	setup(t, nil)
	ctx := context.Background()
	var id int64
	if err := testPool.QueryRow(ctx,
		`INSERT INTO investigation_reports (incident_id, trigger, status, started_at) VALUES (777778, 'auto', 'investigating', now()) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	testModule.queueNext(ctx)
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM investigation_reports WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status == StatusInvestigating {
		t.Fatal("a report nobody runs is still investigating")
	}
}

func TestInvestigationLeavesOutMCPToolsUnlessTurnedOn(t *testing.T) {
	model := llmtest.NewScripted(submit(conclusionInconclusive, ""), submit(conclusionInconclusive, ""))
	setup(t, model)
	external := agent.Tool{Name: "mcp_ext_lookup", Description: "外部", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "mcp:Ext",
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: "x"}, nil
		}}
	testModule.toolbox = agent.Toolbox{append(slices.Clone(fakeTools), external)}
	offered := func(req llm.Request) bool { return strings.Contains(req.System, "- "+external.Name+"（mcp:Ext）") }
	settled(t, fire(t, "critical"))
	putSettings(t, map[string]any{"use_mcp": true})
	settled(t, fire(t, "critical"))
	if reqs := model.Requests(); offered(reqs[0]) || !offered(reqs[1]) {
		t.Fatal("external MCP tools must be offered only when use_mcp is on")
	}
}

func TestInvestigationOffersActionProposalsOnlyWhenAllowed(t *testing.T) {
	model := llmtest.NewScripted(submit(conclusionInconclusive, ""), submit(conclusionInconclusive, ""))
	setup(t, model)
	var built []string
	testModule.SetActionProposals(func(reportID, incidentID int64, requestedBy string) []agent.Tool {
		built = append(built, fmt.Sprintf("%d/%s", reportID, requestedBy))
		if incidentID == 0 {
			t.Error("the action tools were built without the incident")
		}
		return []agent.Tool{{Name: "propose_action", Description: "提议", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin",
			Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
				return agent.ToolResult{}, nil
			}}}
	})
	offered := func(req llm.Request) bool {
		return slices.ContainsFunc(req.Tools, func(t llm.ToolSpec) bool { return t.Name == "propose_action" })
	}
	first := settled(t, fire(t, "critical"))
	putSettings(t, map[string]any{"allow_propose": true})
	second := settled(t, fire(t, "critical"))
	if reqs := model.Requests(); offered(reqs[0]) || !offered(reqs[1]) {
		t.Fatal("propose_action must be offered only when allow_propose is on")
	}
	// With the tool comes the guidance to file what the catalog has rather than describe it, and to
	// mark a suggestion nobody was asked to approve as one for a person to carry out.
	guided := func(req llm.Request) bool {
		return strings.Contains(req.System, promptProposals) && strings.Contains(req.System, "request_id 填它返回的 request_id") &&
			strings.Contains(req.System, "需人工执行")
	}
	if reqs := model.Requests(); guided(reqs[0]) || !guided(reqs[1]) {
		t.Fatal("the proposal guidance must come with propose_action and only then")
	}
	if len(built) != 1 || built[0] != fmt.Sprintf("%d/", second.ID) || first.ID == second.ID {
		t.Fatalf("built = %v", built)
	}
	// A request that leaves allow_propose out keeps the saved value.
	putSettings(t, nil)
	if _, body := api(t, "viewer", "GET", "/api/v1/investigations/settings", nil); !decode[Settings](t, body).AllowPropose {
		t.Fatal("allow_propose was reset by a request that did not mention it")
	}
}

func TestInvestigationKeepsToTheContextWindowOfItsModel(t *testing.T) {
	model := llmtest.NewScripted(
		call("query_promql", nil), call("query_promql", nil), call("query_promql", nil),
		call("query_promql", nil), call("query_promql", nil),
		submit(conclusionInconclusive, ""),
	)
	setup(t, model)
	// The default CPU sample is shorter than a compression notice. Use a time series
	// so the oldest result can actually shrink when the model window is small.
	tools := slices.Clone(fakeTools)
	tools[0].Run = func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
		return agent.ToolResult{Content: `{"cpu":[` + strings.Repeat("0.98,", 200) + `0.98]}`, Summary: "CPU 使用率 98%"}, nil
	}
	testModule.toolbox = agent.Toolbox{tools}
	testModels.mu.Lock()
	testModels.window = 1
	testModels.mu.Unlock()
	settled(t, fire(t, "critical"))
	reqs := model.Requests()
	if len(reqs) != 6 || !strings.Contains(reqs[5].Messages[2].Text, "已省略以节省上下文") {
		t.Fatalf("the oldest tool result was not compressed: %d requests", len(reqs))
	}
}

func TestAutomaticInvestigationLimits(t *testing.T) {
	ctx := context.Background()
	var inFlight atomic.Int32
	release := make(chan struct{})
	model := llmtest.NewFunc(func(int, llm.Request) llmtest.Step {
		inFlight.Add(1)
		<-release
		return submit(conclusionInconclusive, "")
	})
	setup(t, nil)

	// The hourly cap: an earlier automatic run counts, a skipped one does not.
	if _, err := testPool.Exec(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status) VALUES (1, 'auto', 'inconclusive'), (2, 'auto', 'skipped')`); err != nil {
		t.Fatal(err)
	}
	putSettings(t, map[string]any{"max_per_hour": 1})
	testModels.set(model)
	if r := settled(t, fire(t, "critical")); r.Status != StatusSkipped || r.ReasonCode != "storm" || !strings.Contains(r.Reason, "1 次上限") {
		t.Fatalf("storm: %+v", r)
	}
	_, body := api(t, "viewer", "GET", "/api/v1/investigations/settings", nil)
	if s := decode[Settings](t, body); s.UsedThisHour != 1 || s.MaxPerHour != 1 {
		t.Fatalf("settings = %+v", s)
	}

	// An incident that is over by the time its queued report would start is not investigated.
	over := fire(t, "critical") // skipped by the cap
	if status, raw := api(t, "operator", "POST", fmt.Sprintf("/api/v1/incidents/%d/resolve", over), map[string]bool{"confirm_firing": true}); status != http.StatusOK {
		t.Fatalf("resolve: %d %s", status, raw)
	}
	var queued int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status) VALUES ($1, 'auto', 'queued') RETURNING id`, over).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	testModule.start(ctx, queued)
	if r := latest(t, over).Report; r.ID != queued || r.Status != StatusSkipped || r.ReasonCode != "incident_over" || inFlight.Load() != 0 {
		t.Fatalf("incident over: %+v", r)
	}

	// Raising max_concurrent starts what was waiting.
	putSettings(t, map[string]any{"max_concurrent": 1, "max_per_hour": 100})
	first, second := fire(t, "critical"), fire(t, "critical")
	waitFor := func(n int32) {
		deadline := time.Now().Add(10 * time.Second)
		for inFlight.Load() < n {
			if time.Now().After(deadline) {
				t.Fatalf("%d investigations running, want %d", inFlight.Load(), n)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitFor(1)
	putSettings(t, map[string]any{"max_concurrent": 2, "max_per_hour": 100})
	waitFor(2)
	close(release)
	for _, id := range []int64{first, second} {
		settled(t, id)
	}
}

func TestStartRetriesADatabaseFailure(t *testing.T) {
	setup(t, nil)
	ctx := context.Background()
	incidentID := fire(t, "P3") // skipped by severity
	var queued int64
	if err := testPool.QueryRow(ctx,
		`INSERT INTO investigation_reports (incident_id, trigger, status) VALUES ($1, 'manual', 'queued') RETURNING id`, incidentID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	testModels.set(llmtest.NewScripted(submit(conclusionInconclusive, "")))
	rename := func(from, to string) {
		if _, err := testPool.Exec(ctx, `ALTER TABLE `+from+` RENAME TO `+to); err != nil {
			t.Fatal(err)
		}
	}
	job := &jobs.Job[runArgs]{Args: runArgs{ReportID: queued}}

	rename("investigation_settings", "investigation_settings_away") // the settings cannot be read
	err := worker{testModule}.Work(ctx, job)
	rename("investigation_settings_away", "investigation_settings")
	if err == nil {
		t.Fatal("a database failure while starting must fail the job, so the queue retries it")
	}
	if r := latest(t, incidentID).Report; r.ID != queued || r.Status != StatusQueued {
		t.Fatalf("after the failure: %+v", r)
	}
	if err := (worker{testModule}).Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	if r := settled(t, incidentID); r.ID != queued || r.Status != StatusInconclusive {
		t.Fatalf("retried = %+v", r)
	}
}

func TestHourlyCapHoldsUnderConcurrentIncidents(t *testing.T) {
	setup(t, llmtest.NewScripted())
	// The queued ones start only after every incident was admitted: they fail on the missing incident
	// before the model is asked, which costs nothing and would free the budget for those still waiting.
	testModule.SetGrouping(3*time.Second, 3*time.Second)
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `UPDATE investigation_settings SET max_per_hour = 2`); err != nil {
		t.Fatal(err)
	}
	const opened = 6
	var wg sync.WaitGroup
	errs := make([]error, opened)
	for i := range opened {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
				change := incidents.Change{Kind: incidents.ChangeCreated, Incident: incidents.Incident{ID: int64(900000 + i), Severity: "P1"}}
				if err := testModule.onChange(ctx, tx, change); err != nil {
					return err
				}
				time.Sleep(100 * time.Millisecond) // the incident's transaction goes on a while
				return nil
			})
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	var started, storm int
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE status <> 'skipped'), count(*) FILTER (WHERE status = 'skipped' AND reason_code = 'storm')
		   FROM investigation_reports WHERE incident_id >= 900000`).Scan(&started, &storm); err != nil {
		t.Fatal(err)
	}
	if started != 2 || storm != opened-2 {
		t.Fatalf("%d investigations queued and %d stopped by the cap of 2", started, storm)
	}
	// The queued ones fail on the missing incident; let them end before the next test.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var running int
		_ = testPool.QueryRow(ctx, `SELECT count(*) FROM investigation_reports WHERE status IN ('queued', 'investigating')`).Scan(&running)
		if running == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d investigations did not end", running)
		}
	}
}

// stepsUnreadable is the engine with its step records out of reach.
type stepsUnreadable struct{ *agent.Engine }

func (stepsUnreadable) Steps(context.Context, int64) ([]agent.Step, error) {
	return nil, errors.New("connection reset")
}

func TestUnreadableEvidenceGivesNoRootCause(t *testing.T) {
	setup(t, llmtest.NewScripted(call("query_promql", nil), submit(conclusionRootCause, "内存耗尽", "E1")))
	testModule.runner = stepsUnreadable{testRunner}
	t.Cleanup(func() { testModule.runner = testRunner })
	r := settled(t, fire(t, "critical"))
	if r.Status != StatusFailed || r.ReasonCode != "evidence_unreadable" || !strings.Contains(r.Reason, "读取步骤记录失败") ||
		r.RootCause != "" || len(r.Evidence) != 0 || r.RunID == nil {
		t.Fatalf("report = %+v", r)
	}
}

// A report is written in the language of the person who asked for it; an automatic one, or a request
// that names none, in the deployment's language.
func TestReportLanguage(t *testing.T) {
	// The first user message specifies the language for the report fields.
	english := call(submitName, map[string]any{
		"conclusion": conclusionInconclusive, "root_cause": "", "object": "api",
		"evidence": []map[string]string{}, "gaps": []string{"No metrics for api in the window"},
		"actions": []map[string]string{{"kind": "readonly", "title": "Check the memory curve of api"}},
	})
	model := llmtest.NewScripted(submit(conclusionInconclusive, ""), english, submit(conclusionInconclusive, ""))
	setup(t, model)
	defer testModule.SetLanguage(agent.DefaultLanguage)
	testModule.SetLanguage("zh-TW")
	incidentID := fire(t, "critical")
	settled(t, incidentID)
	runPath := fmt.Sprintf("/api/v1/investigations/incident/%d/run", incidentID)
	if status, body := api(t, "operator", "POST", runPath, map[string]any{"language": "fr"}); status != http.StatusBadRequest {
		t.Fatalf("unknown language: %d %s", status, body)
	}
	for _, language := range []string{"en", ""} {
		var payload any // no body at all: a caller from before the field existed
		if language != "" {
			payload = map[string]any{"language": language}
		}
		if status, body := api(t, "operator", "POST", runPath, payload); status != http.StatusCreated {
			t.Fatalf("run in %q: %d %s", language, status, body)
		}
		settled(t, incidentID)
	}
	requests := model.Requests()
	for i, want := range []string{agent.AnswerLanguage("zh-TW"), agent.AnswerLanguage("en"), agent.AnswerLanguage("zh-TW")} {
		if i >= len(requests) || !strings.Contains(requests[i].Messages[0].Text, want) {
			t.Fatalf("request %d does not ask for %q", i, want)
		}
	}
	for i, request := range requests[1:] {
		if request.System != requests[0].System || string(requestPartJSON(t, request.Tools)) != string(requestPartJSON(t, requests[0].Tools)) {
			t.Fatalf("request %d changed the prefix", i+1)
		}
	}
}

// A report stores long fields and long lists cut to what it keeps, and says which ones it cut.
func TestLongFieldsAreCutAndMarkedAsStored(t *testing.T) {
	evidence := []map[string]string{{"ref": "E1", "finding": strings.Repeat("长", maxText+10)}}
	for range maxEvidence {
		evidence = append(evidence, map[string]string{"ref": "E1", "finding": "CPU 98%"})
	}
	model := llmtest.NewScripted(call("query_promql", nil), call(submitName, map[string]any{
		"conclusion": conclusionRootCause, "root_cause": strings.Repeat("根", maxText+1), "object": "api",
		"evidence": evidence, "gaps": []string{"短缺口", strings.Repeat("缺", maxText+1)},
	}))
	setup(t, model)
	r := settled(t, fire(t, "critical"))
	if r.Status != StatusAwaitingReview || len([]rune(r.RootCause)) != maxText || len(r.Evidence) != maxEvidence ||
		len([]rune(r.Evidence[0].Finding)) != maxText || len([]rune(r.Gaps[1])) != maxText {
		t.Fatalf("report = %+v", r)
	}
	want := []string{"evidence", "root_cause", "evidence[0].finding", "gaps[1]"}
	if !slices.Equal(r.TruncatedFields, want) {
		t.Fatalf("truncated_fields = %q, want %q", r.TruncatedFields, want)
	}
	if model.Calls() != 2 {
		t.Fatalf("the model was sent back: %d calls", model.Calls())
	}
}

// A temporary model failure with retries left queues the same report and exposes the cause and
// its params through the API. The stored sentence stays on the server, including for old reports.
func TestModelFailureReasonKeepsItsParams(t *testing.T) {
	setup(t, llmtest.NewScripted(call("query_promql", nil), throttled()))
	testModule.SetModelRetries(1, time.Hour)
	incidentID := fire(t, "critical")
	var r *Report
	waitUntil(t, "model retry to be scheduled", func() bool {
		r = latest(t, incidentID).Report
		return r != nil && r.Status == StatusQueued && r.ReasonCode == reasonRetryScheduled
	})
	params, _ := r.ReasonParams["cause_params"].(map[string]any)
	if r.Mode == "algorithm_only" || r.ModelRetries != 1 || r.ReasonParams["cause"] != "llm.rate_limited" ||
		!strings.Contains(r.Reason, "（服务端要求等待 2 分钟后再试，超过了最多等待的 30 秒，没有再试）") ||
		params["status"] != float64(429) || params["detail"] != "slow down" ||
		params["retry_after_s"] != float64(120) || params["retry_cap_s"] != float64(30) {
		t.Fatalf("report = %+v", *r)
	}
	status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d", r.ID), nil)
	one := decode[Report](t, body)
	oneParams, _ := one.ReasonParams["cause_params"].(map[string]any)
	if status != http.StatusOK || one.ReasonCode != reasonRetryScheduled || one.ReasonParams["cause"] != "llm.rate_limited" ||
		oneParams["retry_after_s"] != float64(120) {
		t.Fatalf("report by id: %d %s", status, body)
	}

	var id int64
	if err := testPool.QueryRow(context.Background(),
		`INSERT INTO investigation_reports (incident_id, trigger, status, reason_code, reason) VALUES (434343, 'auto', 'failed', 'run_failed', '模型没有给出回答（已重试 4 次）') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	status, body = api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d", id), nil)
	// The console words its code; the stored sentence stays on the server.
	if old := decode[map[string]any](t, body); status != http.StatusOK || old["reason_code"] != "run_failed" || old["reason"] != nil ||
		fmt.Sprint(old["reason_params"]) != "map[]" {
		t.Fatalf("older report: %d %s", status, body)
	}
}

// While the model call of an investigation waits to be sent again, the report says so; once the
// call goes through the retry is gone, and the model step keeps how many times it was sent again.
func TestRetryShowsWhileRunningAndOnTheStep(t *testing.T) {
	setup(t, llmtest.NewScripted(llmtest.Fail(&llm.Error{Status: 503}), call("query_promql", nil), submit(conclusionRootCause, "内存耗尽", "E1")))
	incidentID := fire(t, "critical")
	var seen *agent.Retry
	for deadline := time.Now().Add(20 * time.Second); seen == nil && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		r := latest(t, incidentID).Report
		if r == nil {
			continue
		}
		if r.Status != StatusQueued && r.Status != StatusInvestigating {
			break
		}
		seen = r.Retry
	}
	if seen == nil || seen.Attempt != 1 || seen.Max != 4 || seen.Empty || seen.WaitMS < 900 || seen.WaitMS > 1100 {
		t.Fatalf("retry while running: %+v", seen)
	}
	r := settled(t, incidentID)
	if r.Status != StatusAwaitingReview || r.Retry != nil {
		t.Fatalf("report = %+v", r)
	}
	if raw := string(must(api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/incident/%d", incidentID), nil))); strings.Contains(raw, `"retry"`) {
		t.Fatalf("a finished report still says it retries: %s", raw)
	}
	_, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/steps", r.ID), nil)
	var retried []int
	for _, s := range decode[struct{ Items []agent.Step }](t, body).Items {
		if s.Kind == agent.StepModel {
			retried = append(retried, s.Retries)
		}
	}
	if !slices.Equal(retried, []int{1, 0}) {
		t.Fatalf("retries of the model steps: %v", retried)
	}
}

func must(_ int, body []byte) []byte { return body }

// The retry a running investigation waits for comes and goes with the events of its run, and only
// a running report shows it.
func TestFollowRetry(t *testing.T) {
	m := &Module{retrying: map[int64]agent.Retry{}}
	shown := func(status string) *agent.Retry {
		r := Report{ID: 7, Status: status}
		m.withRetry(&r)
		return r.Retry
	}
	m.follow(7, agent.Event{Type: agent.EventRetry, Retry: &agent.Retry{Attempt: 2, Max: 4, WaitMS: 2000, Empty: true}}, false)
	if got := shown(StatusInvestigating); got == nil || got.Attempt != 2 || !got.Empty || shown(StatusFailed) != nil {
		t.Fatalf("retry %+v", got)
	}
	m.follow(7, agent.Event{Type: agent.EventNotice}, false)
	if shown(StatusInvestigating) == nil {
		t.Fatal("a notice took the retry away")
	}
	for _, kind := range []string{agent.EventText, agent.EventThinking, agent.EventStepStart} {
		m.follow(7, agent.Event{Type: agent.EventRetry, Retry: &agent.Retry{Attempt: 1}}, false)
		m.follow(7, agent.Event{Type: kind}, false)
		if shown(StatusInvestigating) != nil {
			t.Fatalf("%s left the retry", kind)
		}
	}
	m.follow(7, agent.Event{Type: agent.EventRetry, Retry: &agent.Retry{Attempt: 4}}, false)
	m.follow(7, agent.Event{}, true)
	if shown(StatusInvestigating) != nil || len(m.retrying) != 0 {
		t.Fatal("the end of the run left the retry")
	}
}
