package agenttools

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/pages"
)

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
