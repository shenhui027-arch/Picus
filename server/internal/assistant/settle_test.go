package assistant

import (
	"io"
	"log/slog"
	"testing"

	"picus/internal/agent"
	"picus/internal/llm"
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
