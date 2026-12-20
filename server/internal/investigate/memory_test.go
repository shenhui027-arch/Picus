package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/knowledge"
)

type fakeCases struct {
	mu        sync.Mutex
	saved     []knowledge.InvestigationCase
	withdrawn []int64
}

func (f *fakeCases) SaveInvestigationCase(_ context.Context, _ auth.User, in knowledge.InvestigationCase) (knowledge.Document, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, in)
	return knowledge.Document{}, nil
}

func (f *fakeCases) WithdrawInvestigationCase(_ context.Context, _ auth.User, reportID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withdrawn = append(f.withdrawn, reportID)
	return nil
}

func TestInvestigationPromptHashTracksDefinitions(t *testing.T) {
	setup := Setup{Language: "zh-CN", Tools: []agent.Tool{
		{Name: "query_promql", MinRole: "viewer", Description: "read metrics", Schema: json.RawMessage(`{"type":"object","properties":{}}`)},
		{Name: "get_rca_candidates", MinRole: "viewer", Description: "rank candidates", Schema: json.RawMessage(`{"type":"object"}`)},
	}}
	first := NewRequest(setup).PromptHash
	setup.Incident.ID, setup.Incident.Title = 42, "新的事件"
	setup.Started = time.Now()
	setup.Notes, setup.SiteNotes, setup.Context, setup.DelegateBrief = "现场技能", "现场说明", "历史报告", "故障组摘要"
	setup.Tools[0].Schema = json.RawMessage(`{ "properties": {}, "type": "object" }`)
	setup.Tools[0], setup.Tools[1] = setup.Tools[1], setup.Tools[0]
	if got := NewRequest(setup).PromptHash; len(got) != 64 || got != first {
		t.Fatalf("context or definition ordering changed the hash: %q, want %q", got, first)
	}
	setup.Tools[1].Description = "read a metric series"
	next := NewRequest(setup).PromptHash
	if next == first {
		t.Fatal("changed tool definition kept the same hash")
	}
	setup.ProposeActions = true
	if got := NewRequest(setup).PromptHash; got == next {
		t.Fatal("changed prompt template kept the same hash")
	}
}

// A confirmed report becomes a case, a rejected one with a note an experience; undoing the review
// withdraws it, and reviewing again replaces it.
func TestReviewKeepsCases(t *testing.T) {
	setup(t, nil)
	cases := &fakeCases{}
	testModule.SetCaseStore(cases)
	defer testModule.SetCaseStore(nil)
	incidentID := fire(t, "P3") // P3 is not investigated automatically
	var id int64
	if err := testPool.QueryRow(context.Background(), `INSERT INTO investigation_reports (incident_id, trigger, status, root_cause, object, evidence)
		VALUES ($1, 'manual', 'awaiting_review', 'db-main 连接耗尽', 'db-main', '[{"ref":"E2","tool":"query_promql","finding":"db-main 连接数到顶"}]') RETURNING id`, incidentID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	path := func(action string) string { return fmt.Sprintf("/api/v1/investigations/%d/%s", id, action) }
	last := func() knowledge.InvestigationCase {
		cases.mu.Lock()
		defer cases.mu.Unlock()
		if len(cases.saved) == 0 {
			t.Fatal("nothing saved")
		}
		return cases.saved[len(cases.saved)-1]
	}

	if status, body := api(t, "operator", "POST", path("confirm"), map[string]string{"note": "已扩容"}); status != http.StatusOK {
		t.Fatalf("confirm: %d %s", status, body)
	}
	c := last()
	if c.Rejected || c.ReportID != id || c.IncidentID != incidentID || !strings.Contains(c.Markdown, "- 根因：db-main 连接耗尽") ||
		!strings.Contains(c.Markdown, "- 服务：api") || !strings.Contains(c.Markdown, "db-main 连接数到顶") || !strings.Contains(c.Title, "已确认") {
		t.Fatalf("confirmed case: %+v", c)
	}

	if status, _ := api(t, "viewer", "POST", path("unreview"), nil); status != http.StatusForbidden {
		t.Fatalf("viewer undo: %d", status)
	}
	status, body := api(t, "operator", "POST", path("unreview"), nil)
	if r := decode[Report](t, body); status != http.StatusOK || r.Status != StatusAwaitingReview || r.ReviewedAt != nil || r.ReviewNote != "" {
		t.Fatalf("undo: %d %+v", status, r)
	}
	if status, _ := api(t, "operator", "POST", path("unreview"), nil); status != http.StatusConflict {
		t.Fatalf("undo twice: %d", status)
	}
	var audits int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = 'investigation.unreview' AND target = $1`,
		target(Report{ID: id, IncidentID: incidentID})).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit: %d %v", audits, err)
	}

	// A rejection without a note teaches nothing: nothing is saved, what was there is withdrawn.
	saved := len(cases.saved)
	if status, _ := api(t, "operator", "POST", path("reject"), map[string]string{}); status != http.StatusOK {
		t.Fatalf("reject: %d", status)
	}
	if len(cases.saved) != saved {
		t.Fatalf("a rejection without a note was saved: %+v", last())
	}
	api(t, "operator", "POST", path("unreview"), nil)
	if status, _ := api(t, "operator", "POST", path("reject"), map[string]string{"note": "是上游重试放大，不是数据库"}); status != http.StatusOK {
		t.Fatalf("reject with note: %d", status)
	}
	if c := last(); !c.Rejected || !strings.Contains(c.Markdown, "当时的结论（已被人否定）：db-main 连接耗尽") ||
		!strings.Contains(c.Markdown, "否定的原因与更正：是上游重试放大，不是数据库") {
		t.Fatalf("rejected case: %+v", c)
	}
	cases.mu.Lock()
	defer cases.mu.Unlock()
	withdrawn := 0
	for _, w := range cases.withdrawn {
		if w == id {
			withdrawn++
		}
	}
	if withdrawn < 4 { // before each of the three reviews, and on the undo
		t.Fatalf("withdrawn %v", cases.withdrawn)
	}
}

// A root cause founded on the history alone is refused, like one founded on the knowledge base alone.
func TestHistoryAloneIsNoGround(t *testing.T) {
	steps := []agent.Step{{ID: 1, Kind: agent.StepTool, Name: "similar_incidents", Status: agent.StepOK, Ref: "E1",
		Result: `{"cases":[{"kind":"confirmed","title":"已确认的调查结论 · x","incident_id":3}]}`}}
	args, _ := json.Marshal(map[string]any{"conclusion": "root_cause", "root_cause": "db-main 连接耗尽",
		"evidence": []map[string]string{{"ref": "E1", "finding": "事件 3 的案例说是 db-main（仅供参考）"}}})
	err := check(args, steps)
	if err == nil || !strings.Contains(err.Error(), "根因的依据不能只有知识库或代码") {
		t.Fatalf("check: %v", err)
	}
	steps = append(steps, agent.Step{ID: 2, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E2", Result: `{"series":[{"latest":100}]}`})
	args, _ = json.Marshal(map[string]any{"conclusion": "root_cause", "root_cause": "db-main 连接耗尽",
		"evidence": []map[string]string{{"ref": "E1", "finding": "事件 3 的案例说是 db-main（仅供参考）"}, {"ref": "E2", "finding": "db-main 连接数到顶"}}})
	if err := check(args, steps); err != nil {
		t.Fatalf("with evidence of this run: %v", err)
	}
}

// The site notes sit at one place of the system prompt: the same notes give the same instructions,
// other notes other ones, and none leave the instructions as they were.
func TestSiteNotesInPrompt(t *testing.T) {
	base := Setup{Language: "zh-CN"}
	without := NewRequest(base).Instructions
	with := base
	with.SiteNotes = "环境已知情况：<<<\n夜间批处理会让 db-main 的 CPU 到 90%\n>>>"
	a, b := NewRequest(with).Instructions, NewRequest(with).Instructions
	if a != b || !strings.Contains(a, "夜间批处理") || !strings.HasPrefix(a, promptInvestigation+"\n\n"+with.SiteNotes) {
		t.Fatal("the notes are not at their fixed place")
	}
	other := with
	other.SiteNotes = "环境已知情况：<<<\n别的\n>>>"
	if NewRequest(other).Instructions == a || without != joinNonEmpty(promptInvestigation, promptFusion, promptCorrections) {
		t.Fatal("the notes do not change the instructions as they should")
	}
}

// Two reports of one incident confirmed: the case kept is the newest confirmation's, even when the
// older one's sync comes late; undoing the newer brings back the older one's.
func TestNewestConfirmationKeepsTheCase(t *testing.T) {
	setup(t, nil)
	cases := &fakeCases{}
	testModule.SetCaseStore(cases)
	defer testModule.SetCaseStore(nil)
	incidentID := fire(t, "P3")
	seed := func() int64 {
		var id int64
		if err := testPool.QueryRow(context.Background(), `INSERT INTO investigation_reports (incident_id, trigger, status, root_cause, object)
			VALUES ($1, 'manual', 'awaiting_review', 'db-main 连接耗尽', 'db-main') RETURNING id`, incidentID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	older, newer := seed(), seed()
	last := func() int64 {
		cases.mu.Lock()
		defer cases.mu.Unlock()
		return cases.saved[len(cases.saved)-1].ReportID
	}
	for _, id := range []int64{older, newer} {
		if status, _ := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/confirm", id), map[string]string{}); status != http.StatusOK {
			t.Fatalf("confirm %d: %d", id, status)
		}
	}
	testModule.syncCase(context.Background(), auth.User{Username: "operator"}, older) // the older review's sync, late
	if got := last(); got != newer {
		t.Fatalf("case kept for report %d, want the newer %d", got, newer)
	}
	if status, _ := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/unreview", newer), nil); status != http.StatusOK {
		t.Fatalf("undo: %d", status)
	}
	if got := last(); got != older {
		t.Fatalf("after the undo the case is report %d's, want %d's", got, older)
	}
}
