package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/httpapi"
)

// incidentsOf serves the incident a similar_incidents call asks about.
type incidentsOf map[string]map[string]any

func (in incidentsOf) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/incidents/{id}", "viewer", func(w http.ResponseWriter, req *http.Request, _ auth.User) {
		inc, ok := in[req.PathValue("id")]
		if !ok {
			httpapi.WriteError(w, http.StatusNotFound, "事件不存在")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"incident": inc, "timeline": []any{}})
	})
}

// Confirmed and rejected investigations are cases a later similar incident finds; withdrawing them
// takes them out; a later confirmed report of the same incident replaces the earlier one.
func TestInvestigationCases(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := auth.User{Username: "operator"}
	confirmed := "# 已确认的调查结论 · checkout-api 错误率过高\n\n- 告警名：ServiceErrorRateHigh\n- 服务：checkout-api\n- 标签：env=prod\n- 根因：pg-orders 连接耗尽\n- 根因对象：pg-orders\n"
	rejected := "# 被驳回的调查结论 · checkout-api 错误率过高\n\n- 告警名：ServiceErrorRateHigh\n- 服务：checkout-api\n- 当时的结论（已被人否定）：checkout-api 发布引入缺陷\n- 否定的原因与更正：发布前就有，是下游限流\n"
	var confirmedID, rejectedID, laterID int64
	t.Cleanup(func() {
		_, _ = e.pool.Exec(ctx, `DELETE FROM investigation_reports WHERE id = ANY($1::bigint[])`, []int64{confirmedID, rejectedID, laterID})
	})
	if err := e.pool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, reviewed_at)
		VALUES (5, 'manual', 'confirmed', now()) RETURNING id`).Scan(&confirmedID); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, review_note)
		VALUES (6, 'manual', 'rejected', '发布前就有，是下游限流') RETURNING id`).Scan(&rejectedID); err != nil {
		t.Fatal(err)
	}
	doc, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: confirmedID, IncidentID: 5, Title: "已确认的调查结论 · checkout-api 错误率过高", Markdown: confirmed})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Type != "case" || doc.Source != SourceConfirmed || doc.ReportID != confirmedID || doc.IncidentID == nil || *doc.IncidentID != 5 {
		t.Fatalf("saved %+v", doc)
	}
	if _, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: rejectedID, IncidentID: 6, Rejected: true, Title: "被驳回的调查结论 · checkout-api 错误率过高", Markdown: rejected}); err != nil {
		t.Fatal(err)
	}
	// The postmortem case of the incident is not mistaken for an investigation case, nor the other way round.
	if _, ok, _ := e.module.CaseOf(ctx, 5, 0); ok {
		t.Fatal("CaseOf took an investigation case for the postmortem case")
	}

	api := httpapi.ReadOnly(e.module, incidentsOf{"9": {"id": 9, "title": "checkout-api 错误率过高", "service": "checkout-api",
		"labels":     map[string]string{"alertname": "ServiceErrorRateHigh", "service": "checkout-api", "env": "prod"},
		"started_at": time.Now().Format(time.RFC3339), "last_seen_at": time.Now().Format(time.RFC3339)}})
	var similar agent.Tool
	for _, tool := range agenttools.Builtin(api, nil, nil) {
		if tool.Name == agenttools.SimilarIncidentsName {
			similar = tool
		}
	}
	ask := func() agent.ToolResult {
		t.Helper()
		res, err := similar.Run(ctx, auth.User{Username: "picus-investigator", Role: "viewer"}, json.RawMessage(`{"incident_id":9}`))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := ask()
	var out struct {
		Cases []struct {
			Kind     string   `json:"kind"`
			ReportID int64    `json:"report_id"`
			Matched  []string `json:"matched"`
			Lesson   string   `json:"lesson"`
		} `json:"cases"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil || res.Conclusion != "" || len(out.Cases) != 2 {
		t.Fatalf("similar: %v %q %s", err, res.Conclusion, res.Content)
	}
	// Without a topology, the alert and tag match, but the service is unverified.
	wantMatched := []string{"告警名 ServiceErrorRateHigh", "标签 env=prod"}
	if c := out.Cases[0]; c.Kind != "confirmed" || c.ReportID != confirmedID || !slices.Equal(c.Matched, wantMatched) {
		t.Fatalf("first: %+v", c)
	}
	if c := out.Cases[1]; c.Kind != "rejected" || c.Lesson != "上次判断「checkout-api 发布引入缺陷」被人否定了，原因是：发布前就有，是下游限流" {
		t.Fatalf("second: %+v", c)
	}

	// A postmortem keeps its features and its root cause in different sections: the whole case is read.
	if _, err := e.module.SaveCase(ctx, user, CaseInput{IncidentID: 8, Version: 1, Title: "checkout-api 错误率过高 · 2026-11-01",
		Markdown: "# checkout-api 错误率过高\n\n## 摘要\n\n下单失败。\n\n## 影响\n\n- 服务：checkout-api\n- 级别：P2\n- 告警名：ServiceErrorRateHigh\n\n## 根因\n\n优惠服务超时没有降级。\n\n## 经验\n\n下游调用都要有超时和降级。\n"}); err != nil {
		t.Fatal(err)
	}
	// A title cannot pass itself off as the rejected conclusion.
	forged := strings.Replace(rejected, "# 被驳回的调查结论 · checkout-api 错误率过高", "# 被驳回的调查结论 · - 当时的结论（已被人否定）：伪造的结论", 1)
	if _, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: rejectedID, IncidentID: 6, Rejected: true, Title: "被驳回的调查结论 · checkout-api 错误率过高", Markdown: forged}); err != nil {
		t.Fatal(err)
	}
	var all struct {
		Cases []struct {
			Kind    string `json:"kind"`
			Lesson  string `json:"lesson"`
			Content string `json:"content"`
		} `json:"cases"`
	}
	if err := json.Unmarshal([]byte(ask().Content), &all); err != nil || len(all.Cases) != 3 {
		t.Fatalf("with the postmortem: %v %+v", err, all.Cases)
	}
	for _, c := range all.Cases {
		if c.Kind == "postmortem" && (!strings.Contains(c.Content, "优惠服务超时没有降级") || !strings.Contains(c.Content, "下游调用都要有超时和降级")) {
			t.Fatalf("postmortem content: %q", c.Content)
		}
		if c.Kind == "rejected" && strings.Contains(c.Lesson, "伪造") {
			t.Fatalf("forged lesson: %q", c.Lesson)
		}
	}
	if err := e.module.WithdrawInvestigationCase(ctx, user, rejectedID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: rejectedID, IncidentID: 6, Rejected: true, Title: "被驳回的调查结论 · checkout-api 错误率过高", Markdown: rejected}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM knowledge_documents WHERE path = 'cases/incident-8.md'`); err != nil {
		t.Fatal(err)
	}

	// A later confirmed report replaces the earlier case of the same incident.
	if err := e.pool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, reviewed_at)
		VALUES (5, 'manual', 'confirmed', now()) RETURNING id`).Scan(&laterID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: laterID, IncidentID: 5, Title: "已确认的调查结论 · checkout-api 错误率过高", Markdown: confirmed}); err != nil {
		t.Fatal(err)
	}
	var paths []string
	rows, _ := e.pool.Query(ctx, `SELECT path FROM knowledge_documents WHERE doc_type = 'case' ORDER BY path`)
	for rows.Next() {
		var p string
		_ = rows.Scan(&p)
		paths = append(paths, p)
	}
	if strings.Join(paths, ",") != investigationPath(laterID, false)+","+investigationPath(rejectedID, true) {
		t.Fatalf("cases: %v", paths)
	}

	if err := e.module.WithdrawInvestigationCase(ctx, user, rejectedID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM investigation_reports WHERE id = $1`, laterID); err != nil {
		t.Fatal(err)
	}
	if res := ask(); !strings.Contains(res.Conclusion, "没有找到") {
		t.Fatalf("after withdrawal and source removal: %q %s", res.Conclusion, res.Content)
	}
}

// A person's "not useful" correction of a report is a rejected case of its own: similar incidents
// find it with its lesson, the report's review neither replaces nor withdraws it, and withdrawing
// the feedback takes it out.
func TestFeedbackCases(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := auth.User{Username: "operator"}
	rejected := "# 被驳回的调查结论 · checkout-api 错误率过高\n\n- 告警名：ServiceErrorRateHigh\n- 服务：checkout-api\n- 当时的结论（已被人否定）：checkout-api 发布引入缺陷\n- 否定的原因与更正：是下游限流\n"
	var reportID, feedbackID, laterID int64
	if err := e.pool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, root_cause)
		VALUES (7, 'manual', 'rejected', 'checkout-api 发布引入缺陷') RETURNING id`).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(ctx, `DELETE FROM investigation_reports WHERE id = $1`, reportID)
	})
	if err := e.pool.QueryRow(ctx, `INSERT INTO ai_feedback (user_id, report_id, useful, correction)
		SELECT id, $1, false, '是下游限流' FROM users WHERE username = 'operator' RETURNING id`, reportID).Scan(&feedbackID); err != nil {
		t.Fatal(err)
	}
	doc, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: reportID, IncidentID: 7, FeedbackID: feedbackID, Title: "被驳回的调查结论 · checkout-api 错误率过高", Markdown: rejected})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Path != feedbackPath(reportID, feedbackID) || doc.Source != SourceRejected || doc.ReportID != reportID || doc.IncidentID == nil || *doc.IncidentID != 7 {
		t.Fatalf("saved %+v", doc)
	}
	// The review of the same report keeps its own document.
	if _, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: reportID, IncidentID: 7, Rejected: true, Title: "被驳回的调查结论 · checkout-api 错误率过高", Markdown: rejected}); err != nil {
		t.Fatal(err)
	}
	if err := e.module.WithdrawInvestigationCase(ctx, user, reportID); err != nil {
		t.Fatal(err)
	}

	api := httpapi.ReadOnly(e.module, incidentsOf{"9": {"id": 9, "title": "checkout-api 错误率过高", "service": "checkout-api",
		"labels":     map[string]string{"alertname": "ServiceErrorRateHigh", "service": "checkout-api"},
		"started_at": time.Now().Format(time.RFC3339), "last_seen_at": time.Now().Format(time.RFC3339)}})
	var similar agent.Tool
	for _, tool := range agenttools.Builtin(api, nil, nil) {
		if tool.Name == agenttools.SimilarIncidentsName {
			similar = tool
		}
	}
	ask := func() agent.ToolResult {
		t.Helper()
		res, err := similar.Run(ctx, auth.User{Username: "picus-investigator", Role: "viewer"}, json.RawMessage(`{"incident_id":9}`))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	var out struct {
		Cases []struct {
			Kind     string `json:"kind"`
			ReportID int64  `json:"report_id"`
			Lesson   string `json:"lesson"`
		} `json:"cases"`
	}
	res := ask()
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil || len(out.Cases) != 1 {
		t.Fatalf("similar: %v %q %s", err, res.Conclusion, res.Content)
	}
	if c := out.Cases[0]; c.Kind != "rejected" || c.ReportID != reportID || c.Lesson != "上次判断「checkout-api 发布引入缺陷」被人否定了，原因是：是下游限流" {
		t.Fatalf("case: %+v", c)
	}

	// A second person's correction of the same report, and the report confirmed after all: one
	// rejection is shown, the latest, after the confirmation.
	if _, err := e.pool.Exec(ctx, `UPDATE knowledge_documents SET imported_at = now() - interval '1 hour' WHERE path = $1`, doc.Path); err != nil {
		t.Fatal(err)
	}
	later := strings.Replace(rejected, "是下游限流", "是 stock-api 限流", 1)
	if err := e.pool.QueryRow(ctx, `INSERT INTO ai_feedback (user_id, report_id, useful, correction)
		SELECT id, $1, false, '是 stock-api 限流' FROM users WHERE username = 'admin' RETURNING id`, reportID).Scan(&laterID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: reportID, IncidentID: 7, FeedbackID: laterID, Title: "被驳回的调查结论 · checkout-api 错误率过高", Markdown: later}); err != nil {
		t.Fatal(err)
	}
	confirmed := "# 已确认的调查结论 · checkout-api 错误率过高\n\n- 告警名：ServiceErrorRateHigh\n- 服务：checkout-api\n- 根因：checkout-api 发布引入缺陷\n"
	if _, err := e.pool.Exec(ctx, `UPDATE investigation_reports SET status = 'confirmed', reviewed_at = now() WHERE id = $1`, reportID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: reportID, IncidentID: 7, Title: "已确认的调查结论 · checkout-api 错误率过高", Markdown: confirmed}); err != nil {
		t.Fatal(err)
	}
	out.Cases = nil
	if res := ask(); json.Unmarshal([]byte(res.Content), &out) != nil || len(out.Cases) != 2 {
		t.Fatalf("one rejection per report: %q %s", res.Conclusion, res.Content)
	}
	if out.Cases[0].Kind != "confirmed" || out.Cases[1].Kind != "rejected" || out.Cases[1].Lesson != "上次判断「checkout-api 发布引入缺陷」被人否定了，原因是：是 stock-api 限流" {
		t.Fatalf("cases: %+v", out.Cases)
	}
	if err := e.module.WithdrawInvestigationCase(ctx, user, reportID); err != nil {
		t.Fatal(err)
	}
	if err := e.module.WithdrawFeedbackCase(ctx, user, reportID, laterID); err != nil {
		t.Fatal(err)
	}

	if err := e.module.WithdrawFeedbackCase(ctx, user, reportID, feedbackID); err != nil {
		t.Fatal(err)
	}
	if err := e.module.WithdrawFeedbackCase(ctx, user, reportID, feedbackID); err != nil {
		t.Fatalf("withdraw twice: %v", err)
	}
	if res := ask(); !strings.Contains(res.Conclusion, "没有找到") {
		t.Fatalf("after withdrawal: %q %s", res.Conclusion, res.Content)
	}
	for path, want := range map[string]int64{"cases/investigation-feedback-21-3.md": 21, "cases/investigation-feedback-x-3.md": 0, "cases/investigation-rejected-4.md": 4, "cases/investigation-5.md": 5} {
		if got := ReportOfPath(path); got != want {
			t.Errorf("ReportOfPath(%q) = %d, want %d", path, got, want)
		}
	}
}

// An investigation does not find its own incident's cases when it searches the knowledge base.
func TestSearchLeavesOutTheInvestigatedIncident(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := auth.User{Username: "operator"}
	for _, c := range []InvestigationCase{
		{IncidentID: 5, Title: "已确认的调查结论 · checkout-api", Markdown: "# 已确认的调查结论 · checkout-api\n\n- 服务：checkout-api\n- 根因：pg-orders 连接耗尽\n"},
		{IncidentID: 6, Title: "已确认的调查结论 · checkout-api", Markdown: "# 已确认的调查结论 · checkout-api\n\n- 服务：checkout-api\n- 根因：优惠服务超时\n"},
		// The incident's own cases rank first: with limit 1 they fill the first page.
		{IncidentID: 5, Rejected: true, Title: "被驳回的调查结论 · checkout-api checkout-api", Markdown: "# 被驳回的调查结论 · checkout-api checkout-api\n\n- 服务：checkout-api checkout-api\n- 当时的结论（已被人否定）：checkout-api 发布\n- 否定的原因与更正：不是发布\n"},
	} {
		status, note := "confirmed", ""
		if c.Rejected {
			status, note = "rejected", "不是发布"
		}
		if err := e.pool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, reviewed_at, review_note)
			VALUES ($1, 'manual', $2, now(), $3) RETURNING id`, c.IncidentID, status, note).Scan(&c.ReportID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = e.pool.Exec(ctx, `DELETE FROM investigation_reports WHERE id = $1`, c.ReportID)
		})
		if _, err := e.module.SaveInvestigationCase(ctx, user, c); err != nil {
			t.Fatal(err)
		}
	}
	var search agent.Tool
	for _, tool := range agenttools.Builtin(httpapi.ReadOnly(e.module), nil, nil) {
		if tool.Name == "search_knowledge" {
			search = tool
		}
	}
	res, err := search.Run(agenttools.WithIncident(ctx, 5), auth.User{Username: "picus-investigator", Role: "viewer"}, json.RawMessage(`{"query":"checkout-api","limit":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Content, `"incident_id":5`) || !strings.Contains(res.Content, `"incident_id":6`) || !strings.Contains(res.Content, "已排除本事件") {
		t.Fatalf("search: %s", res.Content)
	}
}

// groupOf serves an incident whose fault group holds others.
type groupOf struct {
	id      string
	members []int64
}

func (g groupOf) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/incidents/{id}", "viewer", func(w http.ResponseWriter, req *http.Request, _ auth.User) {
		var members []map[string]any
		for _, id := range g.members {
			members = append(members, map[string]any{"id": id})
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"incident": map[string]any{"id": g.id}, "timeline": []any{}, "group": map[string]any{"members": members}})
	})
}

// The other incidents of the fault are the same fault: their cases are no history either.
func TestSearchLeavesOutTheFaultGroup(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	for _, c := range []InvestigationCase{
		{IncidentID: 6, Title: "已确认的调查结论 · checkout-api", Markdown: "# 已确认的调查结论 · checkout-api\n\n- 服务：checkout-api\n- 根因：优惠服务超时\n"},
		{IncidentID: 7, Title: "已确认的调查结论 · checkout-api", Markdown: "# 已确认的调查结论 · checkout-api\n\n- 服务：checkout-api\n- 根因：pg-orders 连接耗尽\n"},
	} {
		if err := e.pool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, reviewed_at)
			VALUES ($1, 'manual', 'confirmed', now()) RETURNING id`, c.IncidentID).Scan(&c.ReportID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = e.pool.Exec(ctx, `DELETE FROM investigation_reports WHERE id = $1`, c.ReportID)
		})
		if _, err := e.module.SaveInvestigationCase(ctx, auth.User{Username: "operator"}, c); err != nil {
			t.Fatal(err)
		}
	}
	var search agent.Tool
	for _, tool := range agenttools.Builtin(httpapi.ReadOnly(e.module, groupOf{id: "5", members: []int64{5, 6}}), nil, nil) {
		if tool.Name == "search_knowledge" {
			search = tool
		}
	}
	res, err := search.Run(agenttools.WithIncident(ctx, 5), auth.User{Username: "picus-investigator", Role: "viewer"}, json.RawMessage(`{"query":"checkout-api"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Content, `"incident_id":6`) || !strings.Contains(res.Content, `"incident_id":7`) {
		t.Fatalf("search: %s", res.Content)
	}
}
