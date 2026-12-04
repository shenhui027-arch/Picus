package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/pages"
)

func TestDeepSeekDSMLPublishesTrend(t *testing.T) {
	replay, err := os.ReadFile("../llm/testdata/deepseek_publish_page.sse")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if !strings.Contains(string(body), `"role":"tool"`) {
			_, _ = w.Write(replay)
			return
		}
		for _, want := range []string{`"tool_calls":[`, `"name":"publish_page"`, `"tool_call_id":"call_dsml_`, `"reasoning_content":"已有趋势数据 m2:E17。"`, `\"page_id\":42`} {
			if !strings.Contains(string(body), want) {
				t.Errorf("tool continuation missing %q in %s", want, body)
			}
		}
		if strings.Contains(string(body), "DSML") {
			t.Errorf("protocol leaked into model history: %s", body)
		}
		_, _ = io.WriteString(w, "data: {\"id\":\"publish-summary\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"报告已生成。\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	model, _, err := llm.NewDirect("deepseek", server.URL, "deepseek-flash", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	publish := PublishPage(func(_ context.Context, _ auth.User, draft pages.Draft, _ []agent.Step) (pages.Receipt, []pages.Issue, error) {
		_, snapshot, _, issues, err := replayDraft(draft, map[string]pages.Source{
			"m2:E17": {Kind: "query_promql", MinRole: "viewer", Result: json.RawMessage(`{"mode":"range","series":[{"labels":{"instance":"api"},"samples":[[1763956800000,7],[1763956860000,9]]}]}`)},
		})
		if err != nil || len(issues) > 0 {
			return pages.Receipt{}, issues, err
		}
		i := slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "trend" })
		if i < 0 {
			t.Errorf("trend chart missing: %+v", snapshot.Blocks)
		} else {
			chart := snapshot.Blocks[i]
			data, _ := json.Marshal(chart.Data)
			if chart.Type != "chart" || chart.State != "ok" || !slices.Equal(chart.Refs, []string{"m2:E17"}) ||
				!strings.Contains(string(data), `"points":[[1763956800000,7],[1763956860000,9]]`) {
				t.Errorf("historical samples were not resolved as a trend: %+v", chart)
			}
		}
		writes++
		return pages.Receipt{PageID: 42, Version: 1, Path: "/reports/42"}, nil, nil
	})
	var live strings.Builder
	engine := agent.NewMemory(slog.New(slog.NewTextHandler(io.Discard, nil)))
	result, err := engine.Run(context.Background(), agent.Request{
		Kind: agent.KindChat, User: auth.User{Role: "viewer"}, Model: model, Tools: []agent.Tool{publish},
		History: []llm.Message{{Role: llm.RoleUser, Text: "把上面的数据做成一页报告，带趋势图"}},
		OnEvent: func(e agent.Event) {
			if e.Type == agent.EventText {
				live.WriteString(e.Delta)
			}
		},
	})
	if err != nil || result.Status != agent.StatusCompleted || result.Text != "报告已生成。" || writes != 1 {
		t.Fatalf("expected one publication and a conclusion, got %d writes, %+v, %v", writes, result, err)
	}
	if strings.Contains(live.String(), "DSML") || strings.Contains(live.String(), "m2:E17") {
		t.Fatalf("protocol leaked into streamed text: %q", live.String())
	}
}

func TestPublishPageCorrectionAndTextFallback(t *testing.T) {
	const fakeCredential = "example-only.123"
	for _, name := range []string{"corrected", "model_fallback", "empty_fallback"} {
		t.Run(name, func(t *testing.T) {
			fallback := name != "corrected"
			writes := 0
			query := agent.Tool{Name: "query_promql", MinRole: "viewer", ReadOnly: true,
				Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
					return agent.ToolResult{Content: `{"mode":"instant","items":[{"value":7,"labels":{"pod":"api"}}]}`, Summary: "api 观测值为 7"}, nil
				}}
			publish := PublishPage(func(_ context.Context, _ auth.User, d pages.Draft, steps []agent.Step) (pages.Receipt, []pages.Issue, error) {
				sources := map[string]pages.Source{}
				for _, step := range steps {
					if step.Citable() && step.Name == query.Name {
						sources[step.Ref] = pages.Source{Kind: step.Name, MinRole: "viewer", Result: json.RawMessage(step.ResultContent())}
					}
				}
				if _, _, _, issues, err := replayDraft(d, sources); err != nil || len(issues) > 0 {
					if len(issues) > 0 {
						issues[0].Hint += " Authorization: Bearer " + fakeCredential
					}
					return pages.Receipt{}, issues, err
				}
				writes++
				return pages.Receipt{PageID: 42, Version: 1, Path: "/reports/42"}, nil, nil
			})
			call := func(raw string) llmtest.Step { return llmtest.Tools(llmtest.Call("", PublishPageName, raw)) }
			bad := `{"template_key":"top-n-ranking","refs":["E9"]}`
			good := strings.Replace(bad, "E9", "E1", 1)
			script := []llmtest.Step{llmtest.Tools(llmtest.Call("", query.Name, nil)), call(bad)}
			if fallback {
				script = append(script, call("["), llmtest.Tools(llmtest.Call("", PublishPageName, bad), llmtest.Call("", PublishPageName, good)))
			} else {
				script = append(script, call(good))
			}
			wantText := "本轮观察到 7。"
			final := llmtest.Text(wantText)
			if name == "empty_fallback" {
				final = llmtest.Step{Response: llm.Response{StopReason: llm.StopMaxTokens}}
				wantText = "本轮可以确认以下观测结果：\n\n- [E1] api 观测值为 7"
			}
			script = append(script, final)
			model := llmtest.NewScripted(script...)
			engine := agent.NewMemory(slog.New(slog.NewTextHandler(io.Discard, nil)))
			rejected := 0
			result, err := engine.Run(context.Background(), agent.Request{
				Kind: agent.KindChat, User: auth.User{Role: "viewer"}, Model: model,
				History: []llm.Message{{Role: llm.RoleUser, Text: "画一张图"}}, Tools: []agent.Tool{query, publish},
				OnEvent: func(e agent.Event) {
					if e.Type == agent.EventStepEnd && e.Step.Name == PublishPageName && e.Step.Status == agent.StepError {
						rejected++
					}
				},
			})
			if err != nil || result.Status != agent.StatusCompleted || result.Text != wantText {
				t.Fatalf("reply did not finish normally: %+v, %v", result, err)
			}
			requests := model.Requests()
			firstError := requests[2].Messages[len(requests[2].Messages)-1]
			if !firstError.IsError || !json.Valid([]byte(firstError.Text)) || !strings.Contains(firstError.Text, "ref_not_found") ||
				strings.Contains(firstError.Text, fakeCredential) {
				t.Fatalf("missing structured feedback: %+v", firstError)
			}
			steps, err := engine.Steps(context.Background(), result.RunID)
			if err != nil {
				t.Fatal(err)
			}
			step := steps[slices.IndexFunc(steps, func(s agent.Step) bool { return s.Name == PublishPageName && s.Status == agent.StepError })]
			var recorded map[string][]pages.Issue
			if json.Unmarshal([]byte(step.Result), &recorded) != nil || len(recorded) != 1 || len(recorded["errors"]) != 1 ||
				recorded["errors"][0].Code != "ref_not_found" || recorded["errors"][0].At == "" || recorded["errors"][0].Hint == "" || step.Summary == "" ||
				strings.Contains(step.Result, fakeCredential) || strings.Contains(step.Summary, fakeCredential) {
				t.Fatalf("step should retain only validation diagnostics: %+v", step)
			}
			last := requests[len(requests)-1]
			if fallback {
				if rejected != 3 || writes != 0 || len(last.Tools) != 0 || !strings.Contains(last.Messages[len(last.Messages)-2].Text, "text_only") {
					t.Fatalf("expected three rejected calls then a tool-free reply: rejected=%d, writes=%d, request=%+v", rejected, writes, last)
				}
			} else if writes != 1 || !strings.Contains(last.Messages[len(last.Messages)-1].Text, `"page_id":42`) {
				t.Fatalf("missing corrected publication: writes=%d, request=%+v", writes, last)
			}
		})
	}
}

func TestPublishServiceErrorRateAndLatency(t *testing.T) {
	const latency = `histogram_quantile(0.99, sum by (le) (rate(traces_spanmetrics_latency_bucket{service="checkout"}[5m])))`
	const errorRate = `sum(rate(traces_spanmetrics_calls_total{service="checkout",status_code="STATUS_CODE_ERROR"}[5m])) / sum(rate(traces_spanmetrics_calls_total{service="checkout"}[5m]))`
	query := agent.Tool{Name: "query_promql", MinRole: "viewer", ReadOnly: true,
		Run: func(_ context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
			var input promqlArgs
			if err := json.Unmarshal(args, &input); err != nil {
				return agent.ToolResult{}, err
			}
			if input.Instant || input.LookbackMinutes == nil || *input.LookbackMinutes != 30 {
				return agent.ToolResult{}, fmt.Errorf("expected a 30-minute range query, got %s", args)
			}
			var first, last float64
			switch input.Query {
			case latency:
				first, last = .125, .25
			case errorRate:
				first, last = .01, .03
			default:
				return agent.ToolResult{}, fmt.Errorf("unexpected PromQL: %s", input.Query)
			}
			return agent.ToolResult{Content: fmt.Sprintf(`{"mode":"range","query":%q,"series_total":1,"series":[{"points":2,"max":%g,"last":%g,"samples":[[1795564800000,%g],[1795566600000,%g]]}]}`, input.Query, last, last, first, last)}, nil
		}}
	var key string
	var snapshot pages.Snapshot
	var submitted pages.Draft
	sources := map[string]pages.Source{}
	publish := PublishPage(func(_ context.Context, _ auth.User, draft pages.Draft, steps []agent.Step) (pages.Receipt, []pages.Issue, error) {
		for _, step := range steps {
			if step.Citable() && step.Name == query.Name {
				sources[step.Ref] = pages.Source{Kind: step.Name, MinRole: query.MinRole, Result: json.RawMessage(step.ResultContent())}
			}
		}
		var issues []pages.Issue
		var err error
		key, snapshot, _, issues, err = replayDraft(draft, sources)
		if err != nil || len(issues) > 0 {
			return pages.Receipt{}, issues, err
		}
		submitted = draft
		return pages.Receipt{PageID: 42, Version: 1, Path: "/reports/42"}, nil, nil
	})
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("", query.Name, map[string]any{"query": latency, "lookback_minutes": 30})),
		llmtest.Tools(llmtest.Call("", query.Name, map[string]any{"query": errorRate, "lookback_minutes": 30})),
		llmtest.Tools(llmtest.Call("", PublishPageName, `{"template_key":"general-analysis","refs":["E1","E2"]}`)),
		llmtest.Text("已生成报告。"),
	)
	engine := agent.NewMemory(slog.New(slog.NewTextHandler(io.Discard, nil)))
	result, err := engine.Run(context.Background(), agent.Request{
		Kind: agent.KindChat, User: auth.User{Role: "viewer"}, Model: model, Tools: []agent.Tool{query, publish},
		History: []llm.Message{{Role: llm.RoleUser, Text: "查 checkout 服务近 30 分钟的错误率和延迟并做成报告"}},
	})
	if err != nil || result.Status != agent.StatusCompleted || result.Text != "已生成报告。" {
		t.Fatalf("report did not publish: %+v, %v", result, err)
	}
	requests := model.Requests()
	last := requests[len(requests)-1].Messages
	if !strings.Contains(last[len(last)-1].Text, `"page_id":42`) {
		t.Fatalf("missing publication receipt: %+v", last[len(last)-1])
	}
	if key != "service-health" {
		t.Fatalf("got %s, want the service health template", key)
	}
	i := slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "signals" })
	if i < 2 {
		t.Fatalf("missing chart or its two metric cards: %+v", snapshot.Blocks)
	}
	chart := snapshot.Blocks[i]
	data := chart.Data.(map[string]any)
	units, _ := data["axis_units"].([]string)
	series, _ := data["series"].([]map[string]any)
	if chart.State != "ok" || !slices.Equal(chart.Refs, []string{"E2", "E1"}) ||
		!slices.Equal(units, []string{"%", "ms"}) || len(series) != 2 || series[1]["axis"] != 1 {
		t.Fatalf("chart did not retain both signals: %+v", chart)
	}
	for idx, want := range []struct {
		title, label, ref, pick, unit string
		value                         float64
	}{
		{"pages.signals.errorRate", "pages.metrics.peak", "E2", "series.max", "%", 3},
		{"pages.signals.quantileLatency", "pages.metrics.latest", "E1", "series.last", "ms", 250},
	} {
		card := snapshot.Blocks[i-2+idx]
		items := card.Data.(map[string]any)["items"].([]pages.ResolvedField)
		if card.TitleKey != want.title || !slices.ContainsFunc(items, func(f pages.ResolvedField) bool {
			return f.LabelKey == want.label && f.Ref == want.ref && f.Pick == want.pick && f.Unit == want.unit && f.Value == want.value
		}) {
			t.Errorf("card %d lost its metric or unit: %+v", idx, card)
		}
	}
	submitted.TemplatePinned = true
	key, snapshot, _, issues, err := replayDraft(submitted, sources)
	if err != nil || len(issues) > 0 || key != pages.GeneralAnalysisKey {
		t.Fatalf("selected template was not preserved: %s, %v, %v", key, issues, err)
	}
	i = slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "metrics" })
	if i < 0 {
		t.Fatal("missing general-analysis KPI block")
	}
	items := snapshot.Blocks[i].Data.(map[string]any)["items"].([]pages.ResolvedField)
	if len(items) != 2 || items[0].LabelKey != "pages.metrics.quantileLatencyCurrent" || items[0].LabelParams["quantile"] != "P99" ||
		items[0].Unit != "ms" || items[0].Value != 250.0 || items[1].LabelKey != "pages.metrics.errorRateCurrent" ||
		items[1].Unit != "%" || items[1].Value != 3.0 {
		t.Errorf("general-analysis KPIs lack a signal, aggregation or unit: %+v", items)
	}
}

func TestReportRangeSamplingKeepsActualCoverage(t *testing.T) {
	start := time.Date(2026, 11, 25, 2, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	for _, tc := range []struct {
		name    string
		first   time.Time
		partial bool
	}{
		{"full range", start, false},
		{"only 45 seconds observed", end.Add(-45 * time.Second), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var points [][2]float64
			for at := tc.first; !at.After(end); at = at.Add(15 * time.Second) {
				points = append(points, [2]float64{float64(at.UnixMilli()), .1 + float64(len(points))/1000})
			}
			response, _ := json.Marshal(map[string]any{"step": 15, "items": []any{map[string]any{"points": points}}})
			fake := newFake(map[string]reply{promRange: ok(string(response))})
			res, _ := mustRun(t, fake, "query_promql", `{"query":"histogram_quantile(0.99, sum by (le) (rate(traces_spanmetrics_latency_bucket[5m])))","lookback_minutes":30,"end":"2026-11-25T02:30:00Z"}`)
			sources := map[string]pages.Source{
				"E1": {Kind: "query_promql", MinRole: "viewer", Result: json.RawMessage(res.Content)},
				"E2": {Kind: "query_traces", MinRole: "viewer", Truncated: true, Result: json.RawMessage(`{"returned":1,"traces":[{"start":"2026-11-25T02:29:15Z","duration_ms":507}]}`)},
			}
			_, snapshot, _, issues, err := replayDraft(pages.Draft{TemplateKey: "error-latency-dual-axis", Refs: []string{"E2", "E1"}, Conclusion: "延迟已观测。"}, sources)
			if err != nil || len(issues) > 0 {
				t.Fatalf("report failed: %v, %v", err, issues)
			}
			index := slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "signals" })
			if index < 0 || snapshot.Blocks[index].Truncated || !slices.Equal(snapshot.Blocks[index].Refs, []string{"E1"}) {
				t.Fatalf("range chart missing or marked truncated: %+v", snapshot.Blocks)
			}
			chart := snapshot.Blocks[index].Data.(map[string]any)
			series := chart["series"].([]map[string]any)[0]
			shown := series["points"].([][2]any)
			if shown[0][0] != float64(start.UnixMilli()) || shown[len(shown)-1][0] != float64(end.UnixMilli()) ||
				(shown[0][1] == nil) != tc.partial || !tc.partial && len(shown) >= len(points) {
				t.Fatalf("wrong domain, missing-data boundary or sampling: %+v", shown)
			}
			var panel struct {
				Coverage struct {
					Observed [2]int64 `json:"observed"`
					Total    int      `json:"total"`
					Partial  int      `json:"partial"`
				} `json:"coverage"`
			}
			wire, err := json.Marshal(chart)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(wire, &panel); err != nil {
				t.Fatal(err)
			}
			if panel.Coverage.Observed != [2]int64{tc.first.UnixMilli(), end.UnixMilli()} ||
				panel.Coverage.Total != 1 || (panel.Coverage.Partial == 1) != tc.partial || len(snapshot.Header.Points) != 0 {
				t.Fatalf("coverage should be summarized on the chart: %+v, %+v", panel.Coverage, snapshot.Header)
			}
		})
	}
}

func replayDraft(draft pages.Draft, sources map[string]pages.Source) (string, pages.Snapshot, []string, []pages.Issue, error) {
	key, doc, dropped, warnings, issues := pages.ExpandDraft(draft, sources, false)
	if len(issues) > 0 {
		return key, pages.Snapshot{}, dropped, issues, nil
	}
	snapshot, err := pages.Resolve(doc, "zh-CN", sources)
	if issue, ok := err.(pages.Issue); ok {
		return key, pages.Snapshot{}, dropped, []pages.Issue{issue}, nil
	}
	snapshot.Warnings = append(warnings, snapshot.Warnings...)
	return key, snapshot, dropped, nil, err
}

func TestPublishPageReplaysRC3Calls(t *testing.T) {
	raw, err := os.ReadFile("testdata/publish_page_rc3.json")
	if err != nil {
		t.Fatal(err)
	}
	var conversations []struct {
		Conversation string
		Calls        []json.RawMessage
		Steps        []struct {
			Ref, Name, Summary string
			Arguments          struct {
				Query, End string
			}
		}
	}
	if err := json.Unmarshal(raw, &conversations); err != nil || len(conversations) != 2 {
		t.Fatalf("invalid rc.3 replay fixture: %v", err)
	}
	services := []string{"cart", "checkout", "currency", "email", "payment", "product-catalog", "shipping"}
	latencies := []float64{.0078, .50688, .002, .0634, .0158, .059, .0627}
	for _, c := range conversations {
		t.Run(c.Conversation, func(t *testing.T) {
			if len(c.Calls) != 3 {
				t.Fatalf("expected three captured calls, got %d", len(c.Calls))
			}
			// The capture has the original publish arguments and source metadata, with empty result
			// bodies. Rebuild representative payloads from the observed summaries and timestamps.
			multi := c.Conversation == "conversation_11"
			errorRef, latencyRef := "E10", "E9"
			wide := `service="checkout"`
			aggregate := "sum"
			if multi {
				errorRef, latencyRef = "E7", "E8"
				wide = `service=~"checkout|payment|email|shipping|cart|currency|product-catalog"`
				aggregate = "sum by (service)"
			}
			selector := wide + `,span_kind="SPAN_KIND_SERVER"`
			traffic := aggregate + "(rate(traces_spanmetrics_calls_total{" + selector + "}[5m]))"
			errors := aggregate + "(rate(traces_spanmetrics_calls_total{" + selector + `,status_code="STATUS_CODE_ERROR"}[5m]))`
			ratio := fmt.Sprintf("((%s or (0 * %s)) / %s) and (%s > 0)", errors, traffic, traffic, traffic)
			sources := map[string]pages.Source{}
			for _, step := range c.Steps {
				query := step.Arguments.Query
				if step.Ref == errorRef {
					query = ratio
				}
				source := pages.Source{Kind: step.Name, MinRole: "viewer", Summary: step.Summary}
				switch step.Ref {
				case errorRef, latencyRef, "E15":
					end, err := time.Parse(time.RFC3339, step.Arguments.End)
					if err != nil {
						t.Fatal(err)
					}
					var series []map[string]any
					for i, service := range services {
						if !multi && service != "checkout" {
							continue
						}
						value := latencies[i]
						switch step.Ref {
						case errorRef:
							value = 0
						case "E15":
							value = .4864
						}
						series = append(series, map[string]any{
							"labels": map[string]string{"service": service}, "last": value,
							"samples": [][2]float64{{float64(end.Add(-30 * time.Second).UnixMilli()), value}, {float64(end.UnixMilli()), value}},
						})
					}
					source.Result, _ = json.Marshal(map[string]any{"query": query, "mode": "range", "series": series, "series_total": len(series)})
				case "E13":
					var items []map[string]any
					for i, service := range services {
						items = append(items, map[string]any{"labels": map[string]string{"service": service}, "value": latencies[i]})
					}
					source.Result, _ = json.Marshal(map[string]any{"query": query, "mode": "instant", "items": items, "total": len(items)})
				case "E11", "E17":
					// E11 is a read_result page. The assistant publisher resolves it to the original PromQL tool.
					source.Kind = "query_promql"
					source.Result = json.RawMessage(`{"mode":"instant","items":[{"labels":{"le":"0.512"},"value":0.00765641}]}`)
				case "E12":
					source.Result = json.RawMessage(`{"total":58,"levels":[{"level":"info","count":58}]}`)
				}
				sources[step.Ref] = source
			}
			var snapshot pages.Snapshot
			publish := PublishPage(func(_ context.Context, _ auth.User, draft pages.Draft, _ []agent.Step) (pages.Receipt, []pages.Issue, error) {
				_, resolved, _, issues, err := replayDraft(draft, sources)
				snapshot = resolved
				return pages.Receipt{PageID: 42, Version: 1}, issues, err
			})
			for i, call := range c.Calls {
				result, err := publish.RunWithSteps(context.Background(), auth.User{Role: "viewer"}, call, nil)
				if err != nil {
					t.Fatal(err)
				}
				if multi && i == 0 {
					var feedback publishFeedback
					example := `{{E7:series.last:service="checkout"}}`
					if !result.Rejected || json.Unmarshal([]byte(result.Content), &feedback) != nil || len(feedback.Errors) != 1 ||
						feedback.Errors[0].At != "header.points[0]" || feedback.Errors[0].Code != "interpolation_invalid" ||
						!strings.Contains(feedback.Errors[0].Hint, example) {
						t.Fatalf("positional series should get a copyable label example: %s", result.Content)
					}
					continue
				}
				if result.Rejected || len(snapshot.Header.Interpolations) < 2 ||
					snapshot.Header.Interpolations[0].Ref != errorRef || snapshot.Header.Interpolations[0].Value != 0 ||
					snapshot.Header.Interpolations[1].Ref != latencyRef || snapshot.Header.Interpolations[1].Value != .50688 ||
					!slices.ContainsFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool {
						return b.Key == "signals" && b.State == "ok" && slices.Equal(b.Refs, []string{errorRef, latencyRef})
					}) {
					t.Fatalf("call %d failed to resolve the captured evidence: %s %+v", i+1, result.Content, snapshot.Header)
				}
			}
		})
	}
}

func TestPublishPageReplaysDeepSeekFailures(t *testing.T) {
	raw, err := os.ReadFile("testdata/publish_page_b3.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(calls) != 8 {
		t.Fatalf("expected eight original calls, got %d", len(calls))
	}

	// Only the arguments and errors were exported. Use representative completed tool results.
	sources := map[string]pages.Source{}
	refLists := make([][]string, len(calls))
	for i, call := range calls {
		var old struct {
			Bindings map[string]string
			Blocks   []struct {
				Ref  string
				Refs []string
			}
		}
		if err := json.Unmarshal([]byte(call), &old); err != nil {
			t.Fatal(err)
		}
		var refs []string
		add := func(ref string) {
			if ref != "" && !slices.Contains(refs, ref) {
				refs = append(refs, ref)
				sources[ref] = pages.Source{Kind: "get_service_overview", MinRole: "viewer", Summary: "已有服务观测"}
			}
		}
		for _, b := range old.Blocks {
			add(b.Ref)
			for _, ref := range b.Refs {
				add(ref)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(old.Bindings)) {
			add(old.Bindings[name])
		}
		refLists[i] = refs
	}
	for _, ref := range []string{"m2:E11", "m2:E12", "m2:E13"} {
		sources[ref] = pages.Source{Kind: "query_promql", MinRole: "viewer", Result: json.RawMessage(`{"mode":"range","series":[{"labels":{"service":"checkout-web"},"last":7,"samples":[[1000,6],[2000,7]]},{"labels":{"service":"order-api"},"last":9,"samples":[[1000,8],[2000,9]]}]}`)}
	}
	for ref, kind := range map[string]string{"m2:E18": "log_stats", "m2:E21": "query_traces", "m2:E28": "log_stats"} {
		sources[ref] = pages.Source{Kind: kind, MinRole: "viewer", Result: json.RawMessage(`{"total":12}`)}
	}
	sources["E3"] = pages.Source{Kind: "query_promql", MinRole: "viewer", Result: json.RawMessage(`{"mode":"instant","items":[{"value":7}]}`)}
	sources["E4"] = pages.Source{Kind: "query_logql", Forbidden: true}
	sources["E5"] = pages.Source{Kind: "query_promql", MinRole: "viewer", State: "empty", Result: json.RawMessage(`{"mode":"range"}`)}
	sources["m2:E27"] = sources["E3"]
	var snapshot pages.Snapshot
	var key string
	publish := PublishPage(func(_ context.Context, _ auth.User, draft pages.Draft, _ []agent.Step) (pages.Receipt, []pages.Issue, error) {
		selected, snap, dropped, issues, err := replayDraft(draft, sources)
		key, snapshot = selected, snap
		return pages.Receipt{PageID: 42, Version: 1, Path: "/reports/42", Dropped: dropped, Warnings: snapshot.Warnings}, issues, err
	})
	call := func(t *testing.T, raw string) agent.ToolResult {
		t.Helper()
		result, err := publish.RunWithSteps(context.Background(), auth.User{Role: "viewer"}, json.RawMessage(raw), nil)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	for i, refs := range refLists {
		t.Run(fmt.Sprintf("original_refs_%d", i+1), func(t *testing.T) {
			for _, template := range []string{"", "trend-comparison"} {
				args := map[string]any{"refs": refs}
				if template != "" {
					args["template_key"] = template
				}
				wire, _ := json.Marshal(args)
				result := call(t, string(wire))
				var receipt pages.Receipt
				if result.Rejected || json.Unmarshal([]byte(result.Content), &receipt) != nil || receipt.PageID != 42 {
					t.Fatalf("reference-only publication failed: %s", result.Content)
				}
				wantRef := "m2:E11"
				if i == 3 {
					wantRef = "m2:E12"
				}
				chartKey := "trend"
				if template == "" {
					chartKey = "main"
				}
				if !slices.ContainsFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool {
					return b.Key == chartKey && b.Type == "chart" && b.State == "ok" && slices.Contains(b.Refs, wantRef)
				}) {
					t.Fatalf("missing template trend from %s: %+v", wantRef, snapshot.Blocks)
				}
			}
		})
	}

	result := call(t, `{"template_key":"service-error-spike","bindings":{"Error-Rate":"E3"}}`)
	var feedback publishFeedback
	if !result.Rejected || json.Unmarshal([]byte(result.Content), &feedback) != nil || len(feedback.Errors) != 1 ||
		feedback.Errors[0].At != "bindings.Error-Rate" || !strings.Contains(feedback.Errors[0].Hint, "query_promql") ||
		len(feedback.Slots["trace"]) != 1 || !json.Valid(feedback.Example) {
		t.Fatalf("missing correction details: %s", result.Content)
	}

	for _, tc := range []struct {
		name, title, conclusion, wantTitle, wantConclusion string
		warningCodes                                       []string
	}{
		{"within limits", strings.Repeat("长", 80), strings.Repeat("结", 240), strings.Repeat("长", 80), strings.Repeat("结", 240), []string{"template_fallback"}},
		{"over limits", "Requests recovered. " + strings.Repeat("long ", 30), "服务已恢复。" + strings.Repeat("结", 241), "Requests recovered.…", "服务已恢复。…", []string{"text_truncated", "text_truncated", "template_fallback"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := call(t, fmt.Sprintf(`{"template_key":"distribution-heatmap","title":%q,"conclusion":%q,"refs":["E3"],"points":["Observed {{E3:value}}"],"tone":"warn"}`, tc.title, tc.conclusion))
			var receipt pages.Receipt
			if result.Rejected || key != pages.GeneralAnalysisKey || json.Unmarshal([]byte(result.Content), &receipt) != nil {
				t.Fatalf("generic fallback failed: %q %s", key, result.Content)
			}
			if snapshot.Header.Title != tc.wantTitle || snapshot.Header.Summary != tc.wantConclusion ||
				!slices.Equal(snapshot.Header.Points, []string{"Observed 7"}) || snapshot.Header.Tone != "warn" {
				t.Fatalf("unexpected normalized header: %+v", snapshot.Header)
			}
			if len(receipt.Warnings) != 0 || len(receipt.Dropped) != 0 {
				t.Fatalf("model-facing receipt contains verification details: %s", result.Content)
			}
			var codes []string
			for _, warning := range snapshot.Warnings {
				codes = append(codes, warning.Code)
			}
			if !slices.Equal(codes, tc.warningCodes) {
				t.Errorf("warning codes %v, want %v", codes, tc.warningCodes)
			}
		})
	}
	for _, tc := range []struct{ raw, code, at string }{
		{`{"template_key":"trend-comparison","blocks":[],"refs":["m2:E11"]}`, "schema_invalid", "blocks"},
		{`{"template_key":"top-n-ranking","bindings":{"items":{"ref":"E3","pick":"vector.topk"}}}`, "schema_invalid", "bindings.items"},
		{`{"refs":["m2:E11","E4"]}`, "ref_forbidden", "refs[1]"},
		{`{"refs":["E3"],"conclusion":"Observed elevated latency (number_unverified)."}`, "schema_invalid", "conclusion"},
		{`{"refs":["E3"],"points":["Observed {{E3:series.max}}"]}`, "interpolation_invalid", "header.points[0]"},
		{`{"refs":["E3"],"tone":"yellow"}`, "schema_invalid", "header.tone"},
		{fmt.Sprintf(`{"refs":["E3"],"conclusion":%q}`, "Measured 2.5 ms "+strings.Repeat("without a boundary ", 20)), "schema_invalid", "conclusion"},
		{fmt.Sprintf(`{"title":%q,"refs":["E3"]}`, strings.Repeat("长标题", 30)+`<tool_call>{}</tool_call>`), "schema_invalid", "title"},
	} {
		result := call(t, tc.raw)
		var feedback publishFeedback
		if !result.Rejected || json.Unmarshal([]byte(result.Content), &feedback) != nil || len(feedback.Errors) == 0 ||
			feedback.Errors[0].Code != tc.code || feedback.Errors[0].At != tc.at {
			t.Fatalf("expected %s at %s: %s", tc.code, tc.at, result.Content)
		}
	}
	if result := call(t, `{"refs":["E5"]}`); !result.Rejected || !result.TextOnly || !strings.Contains(result.Content, "template_data_missing") {
		t.Fatalf("missing data should fall back immediately: %+v", result)
	}
}
