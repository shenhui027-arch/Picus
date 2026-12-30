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
	start := time.Date(2026, 11, 13, 2, 5, 0, 0, time.UTC)
	covered := &agent.Span{Start: start, End: start.Add(15 * time.Minute)}
	noData := tool("E2", "query_promql", queryAPI, `{"series":[]}`)
	noData.Span = covered
	noData.Observation = agent.ObservationNoData
	apiTargets := serviceTargetsForTest("api")
	noData.Targets = apiTargets
	ambiguous := tool("E4", "service_anomalies", `{"service":"api","start":"2026-11-13T10:05:00+08:00","end":"2026-11-13T10:20:00+08:00"}`, "api 在多个作用域中出现")
	ambiguous.Span = covered
	ambiguous.Observation = agent.ObservationAmbiguousScope
	ambiguous.Targets = apiTargets
	wrongObject := tool("E5", "query_promql", queryDB, `{"series":[{"latest":0.4}]}`)
	wrongObject.Span = covered
	wrongObject.Targets = serviceTargetsForTest("db")
	missingOrigin := tool("E6", "query_promql", queryAPI, `{"series":[{"latest":0}]}`)
	missingOrigin.Origin = "E99"
	missingOrigin.Targets = apiTargets
	outside := tool("E7", "query_promql", `{"query":"error_rate{service=\"api\"}","start":"2026-11-12T10:05:00+08:00","end":"2026-11-12T10:20:00+08:00"}`, `{"series":[{"latest":0}]}`)
	outside.Span = &agent.Span{Start: covered.Start.Add(-24 * time.Hour), End: covered.End.Add(-24 * time.Hour)}
	outside.Targets = apiTargets
	partial := tool("E8", "log_overview", `{"service":"api","start":"2026-11-13T10:05:00+08:00","end":"2026-11-13T10:20:00+08:00"}`, `{"coverage":{"status":"partial"}}`)
	partial.Span = covered
	partial.Observation = agent.ObservationPartialScan
	partial.Targets = apiTargets
	observed := tool("E9", "query_promql", queryAPI, `{"series":[{"latest":0}]}`)
	observed.Span = covered
	observed.Targets = apiTargets
	reused := tool("E10", "query_promql", "", "")
	reused.Origin = observed.Ref
	page := tool("E11", "read_result", `{"ref":"E10"}`, `{"series":[{"latest":0}]}`)
	negative := tool("E12", "query_promql", queryAPI, "api 的错误率无异常，查询时间窗内始终为 0。")
	negative.Span = covered
	negative.Concluded = true
	negative.Targets = apiTargets
	steps := []agent.Step{ranked, noData, ambiguous, wrongObject, missingOrigin, outside, partial, observed, reused, page, negative}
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

func TestRefutationSpan(t *testing.T) {
	start := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	window := &[2]time.Time{start, start.Add(10 * time.Minute)}
	for _, tc := range []struct {
		name      string
		arguments string
		startedAt time.Time
		span      *agent.Span
		want      bool
	}{
		{
			name:      "instant after the fault",
			arguments: `{"query":"up","instant":true}`,
			startedAt: start.Add(45 * time.Minute),
			span:      &agent.Span{Start: start.Add(45 * time.Minute), End: start.Add(45 * time.Minute)},
		},
		{
			name:      "lookback from an end before the fault",
			arguments: `{"query":"up","end":"2026-11-13T09:00:00Z","lookback_minutes":20}`,
			startedAt: start.Add(15 * time.Minute),
			span:      &agent.Span{Start: start.Add(-80 * time.Minute), End: start.Add(-time.Hour)},
		},
		{
			name:      "historical range overlapping the fault",
			arguments: `{"query":"up","end":"2026-11-13T10:15:00Z","lookback_minutes":20}`,
			startedAt: start.Add(2 * time.Hour),
			span:      &agent.Span{Start: start.Add(-5 * time.Minute), End: start.Add(15 * time.Minute)},
			want:      true,
		},
		{
			name:      "unknown span on a legacy step",
			arguments: `{"query":"up","start":"2026-11-13T09:55:00Z","end":"2026-11-13T10:15:00Z"}`,
			startedAt: start.Add(15 * time.Minute),
		},
		{
			name:      "instant inside the fault",
			arguments: `{"query":"up","instant":true,"end":"2026-11-13T10:05:00Z"}`,
			startedAt: start.Add(15 * time.Minute),
			span:      &agent.Span{Start: start.Add(5 * time.Minute), End: start.Add(5 * time.Minute)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E1",
				Arguments: json.RawMessage(tc.arguments), Result: `{"series":[{"service":"api","latest":0}]}`,
				StartedAt: tc.startedAt, Span: tc.span, Targets: serviceTargetsForTest("api")}
			reused := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: source.Name, Ref: "E2", Origin: source.Ref}
			page := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E3", Arguments: json.RawMessage(`{"ref":"E2"}`)}
			byRef, _ := citable([]agent.Step{source, reused, page})
			for _, ref := range []string{source.Ref, reused.Ref, page.Ref} {
				if got := refutes("["+ref+"]", comparison{topObject: "api", topCall: candidateCall{window: window}}, byRef); got != tc.want {
					t.Errorf("refutes %s = %v, want %v", ref, got, tc.want)
				}
			}
		})
	}
}

func TestRefutationTargets(t *testing.T) {
	start := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	ranked := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_rca_candidates", Ref: "E4",
		Result: `{"verdict":"candidates","window":{"start":"2026-11-13T10:00:00Z","end":"2026-11-13T10:10:00Z"},"candidates":[{"id":"C1","object":"db"},{"id":"C2","object":"api"}]}`}
	for _, tc := range []struct {
		name, query string
		targets     []agent.Target
		want        bool
	}{
		{"excluded by the query", `{"query":"up{service=\"api\",service!=\"db\"}"}`, serviceTargetsForTest("api"), false},
		{"observed", `{"query":"up{service=\"db\"}"}`, serviceTargetsForTest("db"), true},
		{"legacy with no targets", `{"query":"up{service=\"db\"}"}`, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E1",
				Arguments: json.RawMessage(tc.query), Result: `{"note":"db"}`, Targets: tc.targets,
				Span: &agent.Span{Start: start, End: start.Add(10 * time.Minute)}}
			reused := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: source.Name, Ref: "E2", Origin: source.Ref}
			page := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E3",
				Arguments: json.RawMessage(`{"ref":"E2"}`), Result: `{"note":"db"}`}
			root := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E5",
				Result: `{"series":[{"latest":1}]}`, Targets: serviceTargetsForTest("api"), Span: source.Span}
			steps := []agent.Step{source, reused, page, ranked, root}
			for _, ref := range []string{source.Ref, reused.Ref, page.Ref} {
				raw := args(map[string]any{"candidate": "C2", "refutation": "查了指标", "evidence": evidence(1, "E5", "api 的错误率升高"),
					"window_start": start.Format(time.RFC3339), "window_end": root.Span.End.Format(time.RFC3339),
					"ruled_out": []map[string]string{{"candidate": "C1", "reason": "未见异常 [" + ref + "]"}}})
				problems := draftProblems(raw, steps)
				if tc.want && len(problems) != 0 || !tc.want && (len(problems) != 1 || problems[0].Code != "ruled_out_uncited") {
					t.Errorf("%s: problems = %+v, want to pass = %v", ref, problems, tc.want)
				}
			}
		})
	}
}
