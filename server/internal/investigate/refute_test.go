package investigate

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"picus/internal/agent"
)

func TestDraftRefutation(t *testing.T) {
	tool := func(ref, name, arguments, result string) agent.Step {
		return agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Ref: ref, Name: name, Arguments: json.RawMessage(arguments), Result: result}
	}
	const queryAPI = `{"query":"error_rate{service=\"api\"}","start":"2026-11-13T10:05:00+08:00","end":"2026-11-13T10:20:00+08:00"}`
	const queryDB = `{"query":"error_rate{service=\"db\"}","start":"2026-11-13T10:05:00+08:00","end":"2026-11-13T10:20:00+08:00"}`
	ranked := tool("E1", "get_rca_candidates", "", `[E1] 工具 get_rca_candidates 的结果：{"verdict":"candidates","window":{"start":"2026-11-13T10:00:00+08:00","end":"2026-11-13T10:30:00+08:00"},"candidates":[{"id":"C1","object":"api"},{"id":"C2","object":"db"}]}`)
	noData := tool("E2", "query_promql", queryAPI, `{"series":[]}`)
	noData.Observation = agent.ObservationNoData
	legacyNoData := tool("E3", "query_promql", queryAPI, noData.Result)
	legacyNoData.Summary = "没有数据"
	ambiguous := tool("E4", "service_anomalies", `{"service":"api","start":"2026-11-13T10:05:00+08:00","end":"2026-11-13T10:20:00+08:00"}`, "api 在多个作用域中出现")
	ambiguous.Observation = agent.ObservationAmbiguousScope
	wrongObject := tool("E5", "query_promql", queryDB, `{"series":[{"latest":0.4}]}`)
	missingOrigin := tool("E6", "query_promql", queryAPI, `{"series":[{"latest":0}]}`)
	missingOrigin.Origin = "E99"
	outside := tool("E7", "query_promql", `{"query":"error_rate{service=\"api\"}","start":"2026-11-12T10:05:00+08:00","end":"2026-11-12T10:20:00+08:00"}`, `{"series":[{"latest":0}]}`)
	partial := tool("E8", "log_overview", `{"service":"api","start":"2026-11-13T10:05:00+08:00","end":"2026-11-13T10:20:00+08:00"}`, `{"coverage":{"status":"partial"}}`)
	partial.Observation = agent.ObservationPartialScan
	observed := tool("E9", "query_promql", queryAPI, `{"series":[{"latest":0}]}`)
	reused := tool("E10", "query_promql", "", "")
	reused.Origin = observed.Ref
	page := tool("E11", "read_result", `{"ref":"E10"}`, `{"series":[{"latest":0}]}`)
	negative := tool("E12", "query_promql", queryAPI, "api 的错误率无异常，查询时间窗内始终为 0。")
	negative.Concluded = true
	steps := []agent.Step{ranked, noData, legacyNoData, ambiguous, wrongObject, missingOrigin, outside, partial, observed, reused, page, negative}
	empty := tool("E13", "get_rca_candidates", "", `{"verdict":"no_anomaly","window":{"start":"2026-11-12T10:00:00+08:00","end":"2026-11-12T10:30:00+08:00"},"candidates":[]}`)

	assertDraft := func(t *testing.T, raw json.RawMessage, steps []agent.Step, want string) {
		t.Helper()
		problems := draftProblems(raw, steps)
		if want == "" {
			if len(problems) != 0 {
				t.Errorf("unexpected problems: %+v", problems)
			}
		} else if len(problems) != 1 || problems[0].Code != want {
			t.Errorf("problems = %+v, want %s", problems, want)
		}
	}
	ruledOut := func(reason string) []map[string]string {
		return []map[string]string{{"candidate": "C1", "reason": reason}}
	}
	cases := []struct {
		name   string
		ref    string
		passes bool
	}{
		{"candidate list", ranked.Ref, false},
		{"no data", noData.Ref, false},
		{"legacy no data", legacyNoData.Ref, false},
		{"ambiguous scope", ambiguous.Ref, false},
		{"wrong object", wrongObject.Ref, false},
		{"missing origin", missingOrigin.Ref, false},
		{"outside the fault window", outside.Ref, false},
		{"partial scan", partial.Ref, false},
		{"same object and overlapping window", observed.Ref, true},
		{"reused observation", reused.Ref, true},
		{"page of a reused observation", page.Ref, true},
		{"complete negative", negative.Ref, true},
	}

	for _, route := range []struct {
		name    string
		code    string
		steps   []agent.Step
		earlier bool
	}{
		{"latest candidates", "ruled_out_uncited", steps, false},
		{"earlier candidates", "earlier_top_root_cause", append(slices.Clone(steps), empty), true},
	} {
		t.Run(route.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					reason := "api 的错误率未见异常 [" + tc.ref + "]"
					report := map[string]any{"root_cause": "db 的错误率升高", "object": "db", "evidence": evidence(1, wrongObject.Ref, "db 的错误率升高")}
					if route.earlier {
						report["refutation"] = reason
					} else {
						report["candidate"] = "C2"
						report["refutation"] = "查过 api"
						report["ruled_out"] = ruledOut(reason)
					}
					want := route.code
					if tc.passes {
						want = ""
					}
					assertDraft(t, args(report), route.steps, want)
				})
			}
		})
	}

	t.Run("no fault", func(t *testing.T) {
		report := noFault(map[string]any{"evidence": evidence(1, observed.Ref, "api 的错误率与基线一致")})
		assertDraft(t, args(report), steps, "top_not_ruled_out_no_fault")
		report["ruled_out"] = ruledOut("api 的错误率与基线一致 [E1]")
		assertDraft(t, args(report), steps, "ruled_out_uncited")
		report["ruled_out"] = ruledOut("api 的错误率与基线一致 [E9]")
		assertDraft(t, args(report), steps, "")
	})
}

func TestRefutationWindowFallbacks(t *testing.T) {
	start := time.Date(2026, 11, 13, 2, 0, 0, 0, time.UTC)
	window := &[2]time.Time{start, start.Add(30 * time.Minute)}
	startedAt := start.Add(time.Hour)
	for _, tc := range []struct {
		name      string
		arguments string
		startedAt time.Time
		want      bool
	}{
		{"start with default end", `{"start":"2026-11-13T10:15:00+08:00"}`, startedAt, true},
		{"start after the fault", `{"start":"2026-11-13T10:45:00+08:00"}`, startedAt, false},
		{"lookback reaches the fault", `{"lookback_minutes":45}`, startedAt, true},
		{"lookback misses the fault", `{"lookback_minutes":15}`, startedAt, false},
		{"default lookback reaches the fault", `{}`, startedAt, true},
		{"default lookback misses the fault", `{}`, startedAt.Add(time.Hour), false},
		{"no recorded call time", `{}`, time.Time{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E1",
				Arguments: json.RawMessage(tc.arguments), Result: `{"series":[{"service":"api","latest":0}]}`, StartedAt: tc.startedAt}
			byRef, _ := citable([]agent.Step{step})
			if got := refutes("[E1]", "api", window, byRef); got != tc.want {
				t.Errorf("refutes = %v, want %v", got, tc.want)
			}
		})
	}
}
