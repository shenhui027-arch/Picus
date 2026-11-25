package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// A follow-up for a member that joined later starts from the report it follows: it is told that
// report's evidence and window, and the opening looks up only the concurrent alerts.
func TestLightFollowupStartsFromThePreviousReport(t *testing.T) {
	start, end := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 13, 9, 30, 0, 0, time.UTC)
	previous := Report{ID: 7, Status: StatusAwaitingReview, RootCause: "主库磁盘满", WindowStart: &start, WindowEnd: &end,
		Evidence: []Evidence{{Ref: "E3", Tool: "query_promql", Finding: "磁盘使用率 09:05 起到 100%"}}}
	base := &followupBase{Previous: previous}
	text := groupMessage(incidentDetail{}, &previous, "joined_after", time.UTC, base)
	if !strings.Contains(text, "- query_promql：磁盘使用率 09:05 起到 100%") || !strings.Contains(text, "2026-11-13T09:00:00Z") {
		t.Fatalf("message:\n%s", text)
	}
	var tools []agent.Tool
	for _, name := range []string{overviewTool, candidatesTool, concurrentTool} {
		tools = append(tools, agent.Tool{Name: name})
	}
	req := NewRequest(Setup{Incident: incidents.Incident{ID: 9, Service: "db"}, Tools: tools, Started: end, Followup: base})
	if len(req.Prefetch) != 1 || req.Prefetch[0].Name != concurrentTool {
		t.Fatalf("prefetch %+v", req.Prefetch)
	}
	if len(req.Tools) != 2 || req.Tools[0].Name != overviewTool || req.Tools[1].Name != concurrentTool ||
		!req.NoDelegation || req.Limits.MaxInputTokens > 30000 || !strings.Contains(req.Instructions, promptLightFollowup) {
		t.Fatalf("supplement uses the full investigation scope: %+v", req)
	}
	if lightFollowup("primary_changed") {
		t.Fatal("a changed primary is investigated afresh")
	}
}

func TestLightFollowupSharesThreeEvidenceReads(t *testing.T) {
	reads := 0
	read := func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
		reads++
		return agent.ToolResult{}, nil
	}
	tools := followupTools([]agent.Tool{{Name: "query_promql", Run: read}, {Name: "query_logql", Run: read}})
	for i := range 4 {
		_, err := tools[i%2].Run(t.Context(), auth.User{}, nil)
		if (err != nil) != (i == 3) {
			t.Fatalf("read %d: %v", i+1, err)
		}
	}
	if reads != 3 {
		t.Fatalf("performed %d evidence reads", reads)
	}
}

func TestLightFollowupRecordsNewAlertWhenBudgetRunsOut(t *testing.T) {
	started := time.Date(2026, 11, 25, 6, 9, 0, 0, time.UTC)
	primary := incidents.Incident{ID: 66, Title: "HostDiskSpaceCritical", StartedAt: started.Add(-8 * time.Minute)}
	joined := incidents.Incident{ID: 67, Title: "HostDiskSpaceLow", StartedAt: started}
	group := &incidents.Group{PrimaryID: primary.ID, Members: []incidents.GroupMember{{Incident: primary}, {Incident: joined}}}
	base := &followupBase{Previous: Report{ID: 7, RootCause: "小容量卷写满"}, Covered: []int64{primary.ID}, Joined: joined.ID}

	// The first response overshoots the cap. The agent must still get a closing turn.
	query := call("query_promql", nil)
	query.Response.Usage.InputTokens = 31000
	model := llmtest.NewScripted(query, query)
	req := NewRequest(Setup{Incident: primary, Tools: fakeTools, Location: time.UTC, Followup: base})
	req.Model = model
	engine := agent.NewMemory(nil)
	res, err := engine.Run(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	requests := model.Requests()
	if len(requests) != 2 || !strings.Contains(requests[1].Messages[len(requests[1].Messages)-1].Text, "结案轮") ||
		res.StopReason != agent.StopBudget {
		t.Fatalf("got %d turns, stopped as %q", len(requests), res.StopReason)
	}
	steps, err := engine.Steps(t.Context(), res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	out, res, _, _ := settleRun(res, steps, nil)
	base.supplement(&out, res, group, time.UTC)
	if out.status != StatusInconclusive || out.rootCause != "" || out.headline == "" || len(out.gaps) != 1 ||
		len(out.evidence) != 1 || out.evidence[0].Tool != "query_promql" {
		t.Fatalf("supplement: %+v", out)
	}
	for _, text := range []string{"HostDiskSpaceLow", started.Format(time.RFC3339), "已有证据不足以确认", "报告 #7", "同因"} {
		if !strings.Contains(out.gaps[0], text) {
			t.Errorf("supplement %q missing %q", out.gaps[0], text)
		}
	}
}

// A member that joins after a report with evidence is followed up from that report: the follow-up is
// told its findings and does not look the group over again.
func TestLateJoinerFollowUpStartsFromTheReport(t *testing.T) {
	var mu sync.Mutex
	var followup *llm.Request
	cluster := unique("main-db")
	db := func(n int) string { return fmt.Sprintf("db-%d.%s:5432", n, cluster) }
	ref := regexp.MustCompile(`^\[(E\d+)\] 工具 query_promql`)
	model := llmtest.NewFunc(func(_ int, req llm.Request) llmtest.Step {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(req.Messages[0].Text, "补充调查") {
			if followup == nil {
				followup = &req
			}
			return gapsOnly(db(2))
		}
		if last := req.Messages[len(req.Messages)-1]; last.Role == llm.RoleTool {
			if m := ref.FindStringSubmatch(last.Text); m != nil {
				return submit(conclusionInconclusive, "", m[1])
			}
		}
		return call("query_promql", map[string]any{})
	})
	setup(t, model)
	now := time.Now().Add(-time.Minute)
	a := alert(t, "InstanceDown", now, false, "instance", db(1), "replicaset", cluster, "namespace", "data", "severity", "critical")
	if first := settled(t, a); len(first.Evidence) == 0 {
		t.Fatalf("first report has no evidence: %+v", first)
	}
	alert(t, "RoleChanged", now.Add(2*time.Second), false, "instance", db(2), "replicaset", cluster, "namespace", "data")
	if r := settled(t, a); r.Trigger != triggerFollowup {
		t.Fatalf("follow-up: %+v", r)
	}
	mu.Lock()
	defer mu.Unlock()
	if followup == nil || !strings.Contains(followup.Messages[0].Text, "上一份报告的依据") || strings.Contains(followup.Messages[0].Text, "[E1] 工具 log_overview") {
		t.Fatalf("follow-up was not told the report it follows: %+v", followup)
	}
}
