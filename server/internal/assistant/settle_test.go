package assistant

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/pages"
)

// The console words a reply's error and notice from their codes; the Chinese text is the fallback.
func TestSettleCodes(t *testing.T) {
	m := &Module{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	failed := m.settle(Message{}, agent.Result{Status: agent.StatusFailed, Error: "密钥被拒绝（401）",
		ErrorReason: llm.Reason{Code: "llm.key_rejected", Params: map[string]any{"status": 401}}}, nil, false)
	if failed.Status != statusFailed || failed.ErrorCode != "llm.key_rejected" || failed.ErrorParams["status"] != 401 || failed.Error == "" {
		t.Fatalf("model failure: %+v", failed)
	}
	silent := m.settle(Message{}, agent.Result{Status: agent.StatusFailed}, nil, false)
	if silent.ErrorCode != errorCodeNoAnswer || silent.Error == "" {
		t.Fatalf("no answer: %+v", silent)
	}
	limit := m.settle(Message{ErrorCode: "stale"}, agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, nil, false)
	if limit.Status != statusLimit || limit.NoticeCode != noticeCodeLimitMaxDuration || limit.Notice == "" || limit.ErrorCode != "" {
		t.Fatalf("limit: %+v", limit)
	}
}

func TestReplyPublicationDistinguishesEmptyReplyFromTextFallback(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rejections int
		wantStatus string
		wantCode   string
	}{
		{"stops before fallback", 2, statusFailed, "assistant.publish_failed"},
		{"uses fallback text", 3, statusComplete, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			m := &Module{log: log}
			engine := agent.NewMemory(log)
			publish := agenttools.PublishPage(func(context.Context, auth.User, pages.Draft, []agent.Step) (pages.Receipt, []pages.Issue, error) {
				return pages.Receipt{}, []pages.Issue{{At: "refs", Code: "ref_not_found"}}, nil
			})
			var script []llmtest.Step
			for range tc.rejections {
				script = append(script, llmtest.Tools(llmtest.Call("", publish.Name, `{"refs":["E9"]}`)))
			}
			script = append(script, llmtest.Text(" "))
			var publication replyPublication
			result, err := engine.Run(context.Background(), agent.Request{
				Kind: agent.KindChat, User: auth.User{Role: "viewer"}, Model: llmtest.NewScripted(script...),
				History: []llm.Message{{Role: llm.RoleUser, Text: "生成报告"}}, Tools: []agent.Tool{publish},
				OnEvent: func(event agent.Event) {
					if event.Type == agent.EventStepEnd {
						publication.observe(*event.Step)
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			reply := m.settle(Message{}, result, nil, false)
			publication.settle(&reply)
			if publication.rejected != tc.rejections || reply.Status != tc.wantStatus || reply.ErrorCode != tc.wantCode ||
				(strings.TrimSpace(reply.Content) != "") != (tc.wantStatus == statusComplete) {
				t.Fatalf("unexpected reply (after %d rejections): %+v", publication.rejected, reply)
			}
		})
	}
}
