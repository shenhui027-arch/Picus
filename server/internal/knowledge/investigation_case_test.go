package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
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
	doc, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: 11, IncidentID: 5, Title: "已确认的调查结论 · checkout-api 错误率过高", Markdown: confirmed})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Type != "case" || doc.Source != SourceConfirmed || doc.ReportID != 11 || doc.IncidentID == nil || *doc.IncidentID != 5 {
		t.Fatalf("saved %+v", doc)
	}
	if _, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: 12, IncidentID: 6, Rejected: true, Title: "被驳回的调查结论 · checkout-api 错误率过高", Markdown: rejected}); err != nil {
		t.Fatal(err)
	}
	// The postmortem case of the incident is not mistaken for an investigation case, nor the other way round.
	if _, ok, _ := e.module.CaseOf(ctx, 5); ok {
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
	if c := out.Cases[0]; c.Kind != "confirmed" || c.ReportID != 11 || len(c.Matched) != 3 {
		t.Fatalf("first: %+v", c)
	}
	if c := out.Cases[1]; c.Kind != "rejected" || c.Lesson != "上次判断「checkout-api 发布引入缺陷」被人否定了，原因是：发布前就有，是下游限流" {
		t.Fatalf("second: %+v", c)
	}

	// A later confirmed report of incident 5 replaces report 11's case.
	if _, err := e.module.SaveInvestigationCase(ctx, user, InvestigationCase{ReportID: 13, IncidentID: 5, Title: "已确认的调查结论 · checkout-api 错误率过高", Markdown: confirmed}); err != nil {
		t.Fatal(err)
	}
	var paths []string
	rows, _ := e.pool.Query(ctx, `SELECT path FROM knowledge_documents WHERE doc_type = 'case' ORDER BY path`)
	for rows.Next() {
		var p string
		_ = rows.Scan(&p)
		paths = append(paths, p)
	}
	if strings.Join(paths, ",") != "cases/investigation-13.md,cases/investigation-rejected-12.md" {
		t.Fatalf("cases: %v", paths)
	}

	for _, id := range []int64{13, 12} {
		if err := e.module.WithdrawInvestigationCase(ctx, user, id); err != nil {
			t.Fatal(err)
		}
	}
	if res := ask(); !strings.Contains(res.Conclusion, "没有找到") {
		t.Fatalf("after withdrawal: %q %s", res.Conclusion, res.Content)
	}
}
