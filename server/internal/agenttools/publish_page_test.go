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
	for _, fallback := range []bool{false, true} {
		name := "corrected"
		if fallback {
			name = "fallback"
		}
		t.Run(name, func(t *testing.T) {
			writes := 0
			query := agent.Tool{Name: "query_promql", MinRole: "viewer", ReadOnly: true,
				Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
					return agent.ToolResult{Content: `{"mode":"instant","items":[{"value":7,"labels":{"pod":"api"}}]}`}, nil
				}}
			publish := PublishPage(func(_ context.Context, _ auth.User, d pages.Draft, steps []agent.Step) (pages.Receipt, []pages.Issue, error) {
				sources := map[string]pages.Source{}
				for _, step := range steps {
					if step.Citable() && step.Name == query.Name {
						sources[step.Ref] = pages.Source{Kind: step.Name, MinRole: "viewer", Result: json.RawMessage(step.ResultContent())}
					}
				}
				if _, _, _, issues, err := replayDraft(d, sources); err != nil || len(issues) > 0 {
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
			script = append(script, llmtest.Text("本轮观察到 7。"))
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
			if err != nil || result.Status != agent.StatusCompleted || result.Text != "本轮观察到 7。" {
				t.Fatalf("reply did not finish normally: %+v, %v", result, err)
			}
			requests := model.Requests()
			firstError := requests[2].Messages[len(requests[2].Messages)-1]
			if !firstError.IsError || !json.Valid([]byte(firstError.Text)) || !strings.Contains(firstError.Text, "ref_not_found") {
				t.Fatalf("missing structured feedback: %+v", firstError)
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
		name, title, wantTitle string
		conclusionRunes        int
		warningCodes           []string
	}{
		{"within limits", strings.Repeat("长", 80), strings.Repeat("长", 80), 240, []string{"template_fallback"}},
		{"over limits", strings.Repeat("长", 81), strings.Repeat("长", 80), 241, []string{"text_truncated", "text_truncated", "template_fallback"}},
		{"unbreakable title", "[" + strings.Repeat("长", 81) + "](/reports/2)", "", 240, []string{"text_truncated", "template_fallback"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := call(t, fmt.Sprintf(`{"template_key":"distribution-heatmap","title":%q,"conclusion":%q,"refs":["E3"]}`, tc.title, strings.Repeat("结", tc.conclusionRunes)))
			var receipt pages.Receipt
			if result.Rejected || key != pages.GeneralAnalysisKey || json.Unmarshal([]byte(result.Content), &receipt) != nil {
				t.Fatalf("generic fallback failed: %q %s", key, result.Content)
			}
			if snapshot.Header.Title != tc.wantTitle || snapshot.Header.Summary != strings.Repeat("结", 240) {
				t.Fatalf("unexpected normalized header: %+v", snapshot.Header)
			}
			if tc.wantTitle == "" && snapshot.Header.TitleKey != "templates.titles.general-analysis" {
				t.Fatalf("missing fallback title key: %+v", snapshot.Header)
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
		{`{"template_key":"top-n-ranking","bindings":{"items":{"ref":"E3","pick":"vector.topk"}}}`, "schema_invalid", "bindings"},
		{`{"refs":["m2:E11","E4"]}`, "ref_forbidden", "refs[1]"},
		{`{"refs":["E3"],"conclusion":"Observed elevated latency (number_unverified)."}`, "schema_invalid", "conclusion"},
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
