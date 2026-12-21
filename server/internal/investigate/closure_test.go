package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/knowledge"
	"picus/internal/llm/llmtest"
	"picus/internal/pages"
)

func TestOpeningCorrections(t *testing.T) {
	now := time.Now()
	setup := Setup{Incident: incidents.Incident{ID: 1, StartedAt: now}, Started: now}
	none := NewRequest(setup)
	if strings.Contains(none.History[0].Text, "人工更正") {
		t.Fatal("opening without rejections includes correction data")
	}
	setup.Corrections = []Correction{{ReportID: 2, Title: "网络中断", Note: "优先检查连接池"}}
	req := NewRequest(setup)
	if none.Instructions != req.Instructions || none.PromptHash != req.PromptHash ||
		!strings.HasSuffix(req.Instructions, promptCorrections) {
		t.Fatal("correction data changed the system prompt or its hash")
	}
	for _, want := range []string{"人工更正", "网络中断", "优先检查连接池"} {
		if !strings.Contains(req.History[0].Text, want) {
			t.Fatalf("opening lacks %q: %s", want, req.History[0].Text)
		}
	}
}

func TestInvestigationStopsAfterBudgetOvershoot(t *testing.T) {
	started := time.Date(2026, 11, 25, 6, 9, 0, 0, time.UTC)
	inc := incidents.Incident{ID: 66, Title: "HostDiskSpaceCritical", StartedAt: started.Add(-8 * time.Minute)}
	query := call("query_promql", nil)
	query.Response.Usage.InputTokens = 31000
	model := llmtest.NewScripted(query)
	req := NewRequest(Setup{Incident: inc, Started: started, Tools: fakeTools, Location: time.UTC,
		Limits: agent.Limits{MaxInputTokens: 30000}})
	req.Model = model
	engine := agent.NewMemory(nil)
	res, err := engine.Run(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if turns := len(model.Requests()); turns != 1 || res.StopReason != agent.StopBudget {
		t.Fatalf("got %d turns, want 1, stopped as %q", turns, res.StopReason)
	}
	steps, err := engine.Steps(t.Context(), res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	out := settle(res, steps)
	if out.status != StatusInconclusive || len(out.evidence) != 1 || out.evidence[0].Tool != "query_promql" {
		t.Fatalf("settled after budget overshoot: %+v", out)
	}
}

func TestChangePrefetchUsesTheCurrentEpisode(t *testing.T) {
	first := time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC)
	reopened := first.Add(12 * time.Hour)
	now := reopened.Add(30 * time.Minute)
	setup := Setup{
		Incident: incidents.Incident{ID: 1, StartedAt: first, Object: "host-1", ObjectKind: incidents.ObjectHost},
		Timeline: []incidents.TimelineEntry{{At: reopened, Kind: "system", Code: incidents.TimelineReopened}},
		Started:  now, Location: time.UTC, ChangeLookback: 2 * time.Hour,
		Tools: []agent.Tool{{Name: agenttools.RecentChangesName}},
	}
	for _, tc := range []struct{ kind, object string }{
		{incidents.ObjectHost, "host-1"},
		{incidents.ObjectService, "ledger"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			setup.Incident.ObjectKind, setup.Incident.Object = tc.kind, tc.object
			for _, req := range []agent.Request{NewRequest(setup), algorithmRequest(setup)} {
				if len(req.Prefetch) != 1 || req.Prefetch[0].Name != agenttools.RecentChangesName {
					t.Fatalf("prefetch = %+v", req.Prefetch)
				}
				var got map[string]string
				if err := json.Unmarshal(req.Prefetch[0].Arguments, &got); err != nil ||
					got["start"] != reopened.Add(-2*time.Hour).Format(time.RFC3339) || got["end"] != now.Format(time.RFC3339) ||
					got["object"] != tc.object || got["kind"] != tc.kind {
					t.Fatalf("change lookback = %v, err = %v", got, err)
				}
			}
		})
	}
}

func TestManualInvestigationReadsRejectedGroupReports(t *testing.T) {
	model := llmtest.NewScripted(submit(conclusionInconclusive, ""))
	setup(t, model)
	ctx := t.Context()
	own, peer, outside := fire(t, "P3"), fire(t, "P3"), fire(t, "P3")
	groupID := groupIDOfIncident(t, own)
	if status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/incidents/%d/group/move", peer), map[string]int64{"group_id": groupID}); status != http.StatusOK {
		t.Fatalf("move peer: %d %s", status, body)
	}
	for _, row := range []struct {
		id          int64
		title, note string
	}{
		{own, "网关异常", "检查新版本配置"},
		{peer, "磁盘写满", "核实连接池"},
		{outside, "无关事件", "不应读到此备注"},
	} {
		if _, err := testPool.Exec(ctx, `INSERT INTO investigation_reports
			(incident_id, trigger, status, headline, root_cause, review_note, reviewed_at)
			VALUES ($1, 'manual', 'rejected', $2, '旧结论全文', $3, now())`, row.id, row.title, row.note); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO investigation_reports
		(incident_id, trigger, status, headline, review_note, reviewed_at)
		SELECT $1, 'manual', 'rejected', '过早的报告',
			format('历史备注 %s', n), now() - n * interval '1 day'
		FROM generate_series(1, 5) AS old(n)`, peer); err != nil {
		t.Fatal(err)
	}
	if status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/incident/%d/run", own), map[string]string{}); status != http.StatusCreated {
		t.Fatalf("start: %d %s", status, body)
	}
	settled(t, own)
	requests := model.Requests()
	if len(requests) == 0 {
		t.Fatal("investigation did not call the model")
	}
	first := requests[0].Messages[0].Text
	for _, want := range []string{"人工更正", "网关异常", "检查新版本配置", "磁盘写满", "核实连接池", "历史备注 1", "历史备注 2", "历史备注 3"} {
		if !strings.Contains(first, want) {
			t.Fatalf("opening lacks %q: %s", want, first)
		}
	}
	if strings.Contains(first, "不应读到此备注") || strings.Contains(first, "旧结论全文") ||
		strings.Contains(first, "历史备注 4") || strings.Contains(first, "历史备注 5") {
		t.Fatalf("opening contains out-of-scope details: %s", first)
	}
}

func TestRecordManualCauseCreatesSearchableCaseAndCanBeUndone(t *testing.T) {
	setup(t, nil)
	ctx := t.Context()
	kb := knowledge.New(testPool, nil, config.Defaults(), testModule.log)
	testModule.SetCaseStore(kb)
	t.Cleanup(func() { testModule.SetCaseStore(nil) })
	id := fire(t, "P3")
	var reportID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, object)
		VALUES ($1, 'manual', 'failed', 'original-object') RETURNING id`, id).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/investigations/%d", reportID)
	input := manualCause{RootCause: "连接池上限设为 1", Object: "checkout", Note: "核对了配置历史"}
	if status, _ := api(t, "viewer", "POST", path+"/record-root-cause", input); status != http.StatusForbidden {
		t.Fatalf("viewer can record a root cause: %d", status)
	}
	if status, _ := api(t, "operator", "POST", path+"/record-root-cause", manualCause{RootCause: "  "}); status != http.StatusBadRequest {
		t.Fatalf("blank cause accepted: %d", status)
	}
	status, raw := api(t, "operator", "POST", path+"/record-root-cause", input)
	if status != http.StatusOK {
		t.Fatalf("record root cause: %d %s", status, raw)
	}
	r := decode[Report](t, raw)
	if r.Status != StatusConfirmed || !r.ManualRootCause || r.RootCause != input.RootCause || r.Object != input.Object ||
		r.ReviewNote != input.Note || r.ReviewedByName != "operator 显示名" {
		t.Fatalf("manual report = %+v", r)
	}
	if status, _ := api(t, "operator", "POST", path+"/record-root-cause", input); status != http.StatusConflict {
		t.Fatalf("duplicate submission accepted: %d", status)
	}
	detail, status, err := testModule.readIncident(ctx, investigator, id)
	if err != nil || status != http.StatusOK {
		t.Fatalf("read incident: %d %v", status, err)
	}
	detail.Incident.ID, detail.Group = id+1000000, nil
	kbAPI := httpapi.ReadOnly(kb)
	searchAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/incidents/") {
			httpapi.WriteJSON(w, http.StatusOK, detail)
			return
		}
		kbAPI.ServeHTTP(w, r)
	})
	tools := agenttools.Builtin(searchAPI, nil, nil)
	at := slices.IndexFunc(tools, func(tool agent.Tool) bool { return tool.Name == agenttools.SimilarIncidentsName })
	similar := func() agent.ToolResult {
		result, err := tools[at].Run(ctx, investigator, json.RawMessage(fmt.Sprintf(`{"incident_id":%d}`, detail.Incident.ID)))
		if err != nil {
			t.Fatalf("similar incidents: %v", err)
		}
		return result
	}
	if result := similar(); !strings.Contains(result.Content, input.RootCause) || !strings.Contains(result.Content, `"kind":"confirmed"`) ||
		!strings.Contains(result.Content, fmt.Sprintf(`"report_id":%d,`, reportID)) {
		t.Fatalf("confirmed manual case is missing: %s", result.Content)
	}
	status, raw = api(t, "operator", "POST", path+"/unreview", map[string]string{})
	if status != http.StatusOK {
		t.Fatalf("undo manual root cause: %d %s", status, raw)
	}
	r = decode[Report](t, raw)
	if r.Status != StatusFailed || r.ManualRootCause || r.RootCause != "" || r.Object != "original-object" {
		t.Fatalf("restored report = %+v", r)
	}
	if result := similar(); strings.Contains(result.Content, input.RootCause) {
		t.Fatalf("undone cause still searchable: %s", result.Content)
	}
}

func TestAlgorithmOnlyKeepsCandidateEvidence(t *testing.T) {
	setup(t, nil)
	p := pages.New(testPool, testModule.log, 180, 20)
	testModule.SetPages(p)
	t.Cleanup(func() { testModule.SetPages(nil) })
	const basis = "error rate rose before the alert"
	testModule.toolbox = agent.Toolbox{agent.Static{{
		Name: candidatesTool, MinRole: "viewer", ReadOnly: true, Source: "builtin", Schema: json.RawMessage(`{"type":"object"}`),
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{
				Content:      `{"verdict":"ranked","candidates":[{"id":"C1","object":"pool","supports":[{"text":"` + basis + `"}]}]}`,
				Summary:      "pool ranks first",
				Presentation: json.RawMessage(`{"kind":"rca_evidence","version":1,"candidates":[{"id":"C1","supports":[[{"code":"trace_only"}]]}]}`),
			}, nil
		},
	}}}
	r := settled(t, fire(t, "critical"))
	if r.Mode != "algorithm_only" || r.Status != StatusInconclusive || r.TopObject != "pool" ||
		r.RunID == nil || r.RootCause != "" || r.ToolCalls != 1 || len(r.Evidence) != 1 || r.InputTokens != 0 {
		t.Fatalf("algorithm-only report = %+v", r)
	}
	steps, err := testRunner.Steps(t.Context(), *r.RunID)
	if err != nil || len(steps) != 1 || !strings.Contains(steps[0].Result, basis) {
		t.Fatalf("candidate evidence = %+v, err = %v", steps, err)
	}
	pageAPI := httpapi.ReadOnly(p)
	status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/steps?tool=get_rca_candidates&limit=1", r.ID), nil)
	if status != http.StatusOK || !strings.Contains(string(body), "trace_only") || strings.Contains(steps[0].Result, "trace_only") {
		t.Fatalf("RCA messages must be limited to display: %s", body)
	}
	status, body = api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/evidence/%d", r.ID, steps[0].ID), nil)
	if status != http.StatusOK || !strings.Contains(string(body), "trace_only") {
		t.Fatalf("evidence detail missing presentation: %s", body)
	}
	resp := readInvestigationPage(t, pageAPI, fmt.Sprintf("/api/v1/pages?source=report&source_id=%d", r.ID))
	var gallery struct {
		Items []struct {
			ID   int64  `json:"id"`
			Mode string `json:"mode"`
		} `json:"items"`
	}
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &gallery) != nil ||
		len(gallery.Items) != 1 || gallery.Items[0].Mode != "algorithm_only" {
		t.Fatalf("page summary mode: %d %s", resp.Code, resp.Body)
	}
	resp = readInvestigationPage(t, pageAPI, fmt.Sprintf("/api/v1/pages/%d", gallery.Items[0].ID))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"mode":"algorithm_only"`) || !strings.Contains(resp.Body.String(), "trace_only") {
		t.Fatalf("page detail mode: %d %s", resp.Code, resp.Body)
	}
	// A cached call must point back to A, even with a successful B in between.
	_, err = testPool.Exec(t.Context(), `INSERT INTO agent_steps
 (run_id, seq, kind, name, status, ref, origin, result, started_at) VALUES
 ($1, $2, 'tool', $3, 'ok', 'E998', '', '{}', now()),
 ($1, $4, 'tool', $3, 'ok', 'E999', $5, 'cached', now())`, *r.RunID, steps[0].Seq+1, candidatesTool, steps[0].Seq+2, steps[0].Ref)
	if err != nil {
		t.Fatal(err)
	}
	status, body = api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/steps?tool=get_rca_candidates&limit=1", r.ID), nil)
	if status != http.StatusOK || !strings.Contains(string(body), "trace_only") || !strings.Contains(string(body), basis) {
		t.Fatalf("cached ranking missing source: %s", body)
	}
}

func readInvestigationPage(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, path, nil).WithContext(httpapi.WithUser(t.Context(), investigator)))
	return resp
}

func TestUndoManualCauseDoesNotPublishFailedPage(t *testing.T) {
	setup(t, nil)
	ctx := t.Context()
	p := pages.New(testPool, testModule.log, 180, 20)
	testModule.SetPages(p)
	t.Cleanup(func() { testModule.SetPages(nil) })
	incidentID := fire(t, "P3")
	var reportID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, finished_at)
		VALUES ($1, 'manual', 'failed', now()) RETURNING id`, incidentID).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	rootPath := fmt.Sprintf("/api/v1/investigations/%d", reportID)
	record := func(cause string) {
		t.Helper()
		if status, body := api(t, "operator", "POST", rootPath+"/record-root-cause", manualCause{RootCause: cause}); status != http.StatusOK {
			t.Fatalf("record cause: %d %s", status, body)
		}
	}
	record("First human conclusion")
	var pageID int64
	if err := testPool.QueryRow(ctx, `SELECT id FROM pages WHERE report_id = $1`, reportID).Scan(&pageID); err != nil {
		t.Fatal(err)
	}
	pageAPI := httpapi.ReadOnly(p)
	path := fmt.Sprintf("/api/v1/pages/%d", pageID)
	if resp := readInvestigationPage(t, pageAPI, path); resp.Code != http.StatusOK {
		t.Fatalf("confirmed page: %d %s", resp.Code, resp.Body)
	}
	if status, body := api(t, "operator", "POST", rootPath+"/unreview", map[string]string{}); status != http.StatusOK {
		t.Fatalf("undo cause: %d %s", status, body)
	}
	var version, failedVersions int
	if err := testPool.QueryRow(ctx, `SELECT current_version,
		(SELECT count(*) FROM page_versions WHERE page_id = $1 AND status = 'failed') FROM pages WHERE id = $1`, pageID).
		Scan(&version, &failedVersions); err != nil || version != 1 || failedVersions != 0 {
		t.Fatalf("undo published a page: version %d, failed versions %d, error %v", version, failedVersions, err)
	}
	if resp := readInvestigationPage(t, pageAPI, path); resp.Code != http.StatusNotFound {
		t.Fatalf("undone page is still visible: %d %s", resp.Code, resp.Body)
	}
	record("Second human conclusion")
	if resp := readInvestigationPage(t, pageAPI, path); resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "Second human conclusion") {
		t.Fatalf("recording again did not publish a new conclusion: %d %s", resp.Code, resp.Body)
	}
}
