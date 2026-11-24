package agenttools

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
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
		snapshot, err := pages.Resolve(draft.Document, "zh-CN", map[string]pages.Source{
			"m2:E17": {Kind: "query_promql", MinRole: "viewer", Result: json.RawMessage(`{"mode":"range","series":[{"labels":{"instance":"api"},"samples":[[1763956800000,7],[1763956860000,9]]}]}`)},
		})
		if err != nil {
			return pages.Receipt{}, nil, err
		}
		data, _ := json.Marshal(snapshot.Blocks[0].Data)
		if snapshot.Blocks[0].State != "ok" || !strings.Contains(string(data), `"points":[[1763956800000,7],[1763956860000,9]]`) {
			t.Errorf("historical samples were not resolved as a trend: %s", data)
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
				if _, err := pages.Resolve(d.Document, "zh-CN", sources); err != nil {
					return pages.Receipt{}, []pages.Issue{err.(pages.Issue)}, nil
				}
				writes++
				return pages.Receipt{PageID: 42, Version: 1, Path: "/reports/42"}, nil, nil
			})
			call := func(raw string) llmtest.Step { return llmtest.Tools(llmtest.Call("", PublishPageName, raw)) }
			bad := `{"header":{"title":"用量"},"blocks":[{"type":"chart","kind":"bar","ref":"E9","pick":"vector.topk"}]}`
			good := strings.Replace(bad, "E9", "E1", 1)
			script := []llmtest.Step{llmtest.Tools(llmtest.Call("", query.Name, nil)), call(bad)}
			if fallback {
				script = append(script, call("["), call(bad), llmtest.Tools(llmtest.Call("", PublishPageName, bad), llmtest.Call("", PublishPageName, good)))
			} else {
				script = append(script, call(good))
			}
			script = append(script, llmtest.Text("本轮观察到 7。"))
			model := llmtest.NewScripted(script...)
			engine := agent.NewMemory(slog.New(slog.NewTextHandler(io.Discard, nil)))
			result, err := engine.Run(context.Background(), agent.Request{
				Kind: agent.KindChat, User: auth.User{Role: "viewer"}, Model: model,
				History: []llm.Message{{Role: llm.RoleUser, Text: "画一张图"}}, Tools: []agent.Tool{query, publish},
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
				if writes != 0 || len(last.Tools) != 0 || !strings.Contains(last.Messages[len(last.Messages)-2].Text, "text_only") {
					t.Fatalf("fallback left a write or tools: writes=%d, request=%+v", writes, last)
				}
			} else if writes != 1 || !strings.Contains(last.Messages[len(last.Messages)-1].Text, `"page_id":42`) {
				t.Fatalf("missing corrected publication: writes=%d, request=%+v", writes, last)
			}
		})
	}
}
