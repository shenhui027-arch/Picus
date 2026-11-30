package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

func TestLightFollowupStartsFromTheBaselineReport(t *testing.T) {
	start, end := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 13, 9, 30, 0, 0, time.UTC)
	primary := incidents.Incident{ID: 9, Service: "db"}
	detail := incidentDetail{Incident: primary, Group: &incidents.Group{PrimaryID: primary.ID,
		Members: []incidents.GroupMember{{Incident: primary}, {Incident: incidents.Incident{ID: 10}}, {Incident: incidents.Incident{ID: 11}}}}}
	first := Report{ID: 7, Trigger: "auto", IncidentID: primary.ID, Status: StatusAwaitingReview, RootCause: "主库磁盘满",
		WindowStart: &start, WindowEnd: &end, Evidence: []Evidence{{Ref: "E73", Tool: "query_promql", Finding: "磁盘使用率 09:05 起到 100%"}}}
	second := Report{ID: 8, Trigger: triggerFollowup, IncidentID: primary.ID, Status: StatusInconclusive,
		ReasonParams: map[string]any{"previous": 7.0, "why": "joined_after", paramSeen: []any{9.0, 10.0}}}
	third := Report{ID: 9, Trigger: triggerFollowup, IncidentID: primary.ID,
		ReasonParams: map[string]any{"previous": 8.0, "why": "joined_after", "joined": 11.0}}
	reports := map[int64]Report{first.ID: first, second.ID: second}
	load := func(id int64) (Report, error) { return reports[id], nil }
	message, base := followupContext(third, detail, time.UTC, load)
	for _, want := range []string{"上一份调查报告 #8", "基线报告 #7", first.RootCause, first.Evidence[0].Finding, start.Format(time.RFC3339), end.Format(time.RFC3339)} {
		if !strings.Contains(message, want) {
			t.Errorf("message lacks %q:\n%s", want, message)
		}
	}
	if strings.Contains(message, first.Evidence[0].Ref) || base == nil || base.Baseline.ID != first.ID || !slices.Equal(base.Covered, []int64{9, 10}) {
		t.Fatalf("baseline: %+v, message:\n%s", base, message)
	}
	var tools []agent.Tool
	for _, name := range []string{overviewTool, candidatesTool, concurrentTool} {
		tools = append(tools, agent.Tool{Name: name})
	}
	req := NewRequest(Setup{Incident: primary, Context: message, Tools: tools, Started: end, Followup: base})
	if len(req.Prefetch) != 1 || req.Prefetch[0].Name != concurrentTool {
		t.Fatalf("prefetch %+v", req.Prefetch)
	}
	if len(req.Tools) != 2 || req.Tools[0].Name != overviewTool || req.Tools[1].Name != concurrentTool ||
		!req.NoDelegation || req.Limits.MaxInputTokens > 30000 || !strings.Contains(req.Instructions, promptLightFollowup) {
		t.Fatalf("supplement uses the full investigation scope: %+v", req)
	}
	t.Run("new round", func(t *testing.T) {
		newRound := second
		newRound.Trigger = "auto"
		reports[second.ID] = newRound
		message, base := followupContext(third, detail, time.UTC, load)
		if base == nil || base.Baseline.ID != newRound.ID || strings.Contains(message, first.RootCause) {
			t.Fatalf("new round used the old baseline:\n%s", message)
		}
		reports[second.ID] = second
	})
	t.Run("rejected previous report", func(t *testing.T) {
		rejected := second
		rejected.Status, rejected.RootCause = StatusRejected, "被驳回的根因"
		reports[second.ID] = rejected
		t.Cleanup(func() { reports[second.ID] = second })
		message, base := followupContext(third, detail, time.UTC, load)
		if base != nil || strings.Contains(message, rejected.RootCause) || strings.Contains(message, "上一份调查报告 #8") {
			t.Fatalf("rejected report remained the basis: %+v, %s", base, message)
		}
	})
	t.Run("changed primary after queueing", func(t *testing.T) {
		detail.Group.PrimaryID = 10
		reanchored := second
		reanchored.IncidentID = detail.Group.PrimaryID
		reanchored.ReasonParams = map[string]any{"previous": 7.0, "why": "joined_after", paramInvestigationPrimary: 9.0}
		reports[second.ID] = reanchored
		message, base := followupContext(third, detail, time.UTC, load)
		if base != nil || strings.Contains(message, "基线报告") || strings.Contains(message, first.RootCause) {
			t.Fatalf("changed primary used the old baseline:\n%s", message)
		}
	})
}

func TestUnexplainedFollowupInvestigatesTheMemberAfresh(t *testing.T) {
	joined := incidents.Incident{ID: 11, Title: "ServiceHighLatency"}
	detail := incidentDetail{Incident: joined, Group: &incidents.Group{PrimaryID: 9}}
	previous := Report{ID: 8, IncidentID: 9, Trigger: triggerFollowup, Status: StatusInconclusive}
	current := Report{ID: 9, IncidentID: joined.ID, Trigger: triggerFollowup,
		ReasonParams: map[string]any{"previous": 8.0, "why": whyUnexplained, "joined": 11.0, paramInvestigationPrimary: 9.0}}
	message, base := followupContext(current, detail, time.UTC, func(id int64) (Report, error) {
		if id != previous.ID {
			t.Fatalf("load report #%d, want #%d", id, previous.ID)
		}
		return previous, nil
	})
	if base != nil || lightFollowup(whyUnexplained) || sameFollowupPrimary(current, detail.Group.PrimaryID) {
		t.Fatalf("unexplained follow-up inherited the group's baseline: %+v", base)
	}
	for _, want := range []string{"上次补充调查没能把新加入的事件归到已有结论下，这次把它当作可能独立的故障从头调查", "上一份调查报告 #8"} {
		if !strings.Contains(message, want) {
			t.Errorf("message lacks %q:\n%s", want, message)
		}
	}
	limits := agent.DefaultLimits(agent.KindInvestigation)
	req := NewRequest(Setup{Incident: joined, Context: message, Tools: fakeTools, Limits: limits, Followup: base})
	if req.NoDelegation || req.Role != agent.RoleInvestigation || req.Limits.MaxInputTokens != limits.MaxInputTokens || !strings.Contains(req.History[0].Text, joined.Title) {
		t.Fatalf("request did not use full investigation of the joined member: %+v", req)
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
	base := &followupBase{Baseline: Report{ID: 7, RootCause: "小容量卷写满"}, Covered: []int64{primary.ID}, Joined: joined.ID}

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
	for _, text := range []string{"HostDiskSpaceLow", started.Format(time.RFC3339), "已有证据不足以确认", "报告 #7 所述的根因「小容量卷写满」", "同因"} {
		if !strings.Contains(out.gaps[0], text) {
			t.Errorf("supplement %q missing %q", out.gaps[0], text)
		}
	}
}

func TestConsecutiveFollowupsKeepTheBaseline(t *testing.T) {
	const cause = "CPU 饱和导致请求超时"
	const finding = "故障窗口内 CPU 使用率升至 98%"
	const gap = "新告警报告 CPU 空闲，缺少对应时点的 CPU 观测，无法判断是否同因"
	for _, tc := range []struct {
		name, rule, relation string
	}{
		{"consistent", "CPUThrottling", RelationSymptom},
		{"conflicting", "HighCPUIdle", RelationUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := unique("node")
			now := time.Now().Add(-time.Minute).Truncate(time.Second)
			windowStart, windowEnd := now.Add(-time.Minute), now.Add(time.Minute)
			initial := llmtest.NewScripted(call("query_promql", nil), call(submitName, map[string]any{
				"conclusion": conclusionRootCause, "root_cause": cause, "object": host,
				"window_start": windowStart.Format(time.RFC3339), "window_end": windowEnd.Format(time.RFC3339),
				"evidence": []map[string]string{{"ref": "E1", "finding": finding}},
			}))
			setup(t, initial)
			endEarlierIncidents(t)
			primary := alert(t, "HostTimeout", now, false, "host", host, "severity", "critical")
			first := settled(t, primary)
			if first.RootCause != cause || len(first.Evidence) != 1 {
				t.Fatalf("initial report: %+v", first)
			}
			testModule.noConcurrentPrefetch = false
			arrive := func(rule string, offset time.Duration, relation, reason string, gaps []string) (int64, Report, []llm.Request) {
				ready := make(chan struct{})
				var id int64
				model := llmtest.NewFunc(func(_ int, req llm.Request) llmtest.Step {
					<-ready
					if message := req.Messages[0].Text; !strings.Contains(message, finding) || !strings.Contains(message, rule) {
						return judge(rel(id, RelationUnknown, "缺少基线观察或新增告警"))
					}
					return call(submitName, map[string]any{
						"conclusion": conclusionInconclusive, "headline": "已核对新增告警",
						"gaps": gaps, "related": []any{rel(id, relation, reason)},
					})
				})
				testModels.set(model)
				id = alert(t, rule, now.Add(offset), false, "host", host, "severity", "warning")
				close(ready)
				report := settled(t, primary)
				if report.Trigger != triggerFollowup || report.IncidentID != primary || report.RootCause != "" || len(report.Evidence) != 0 {
					t.Fatalf("supplement for %s: %+v", rule, report)
				}
				return id, report, model.Requests()
			}
			source := fmt.Sprintf("沿用报告 #%d", first.ID)
			// Use the first supplement as the predecessor for this baseline test.
			testModule.SetGrouping(0, 0, 1)
			_, second, _ := arrive("HighLoad", 2*time.Second, RelationSymptom, source+" 的 CPU 饱和观察", []string{})
			testModule.SetGrouping(0, 0, DefaultMaxFollowups)
			reason, gaps := source+" 的 CPU 饱和观察，新增节流告警相符", []string{}
			if tc.relation == RelationUnknown {
				reason, gaps = gap, []string{gap}
			}
			id, third, requests := arrive(tc.rule, 4*time.Second, tc.relation, reason, gaps)
			if third.ID <= second.ID || len(requests) != 1 {
				t.Fatalf("second supplement: %+v, model turns: %d", third, len(requests))
			}
			for _, want := range []string{fmt.Sprintf("上一份调查报告 #%d", second.ID), fmt.Sprintf("基线报告 #%d", first.ID),
				cause, finding, windowStart.In(testModule.loc).Format(time.RFC3339), windowEnd.In(testModule.loc).Format(time.RFC3339)} {
				if !strings.Contains(requests[0].Messages[0].Text, want) {
					t.Errorf("the second supplement was not told %q", want)
				}
			}
			judgment := judgmentsOf(t, third.ID)[id]
			if judgment.Relation != tc.relation || judgment.Reason != reason || len(judgment.Refs) != 0 || !slices.Equal(third.Gaps, gaps) {
				t.Fatalf("judgment: %+v, gaps: %v", judgment, third.Gaps)
			}
		})
	}
}
