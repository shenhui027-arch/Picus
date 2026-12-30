package assistant

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// requestTurns is how fillHistory's turns from..to-1 go to the model.
func requestTurns(label string, from, to int) []llm.Message {
	var out []llm.Message
	for i := from; i < to; i++ {
		for _, role := range []string{llm.RoleUser, llm.RoleAssistant} {
			out = append(out, llm.Message{Role: role, Text: fmt.Sprintf("%s %02d %s %s", label, i, role, strings.Repeat("-", turnMessage))})
		}
	}
	return out
}

// Over the line the older turns are summarized with the reply's own prefix and no thinking; the
// reply gets the summary first, marked as data and joined to the first kept user message, then the
// latest turns verbatim, and the following reply starts with the same messages. Every stored message stays, and the usage counts the summary.
func TestLongConversationIsCompacted(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(summaryText("用户目标：查连接池"), llmtest.Text("ok"), llmtest.Text("again"))
	testModels.set(model)
	testModels.setWindow(testWindow)
	conv := newConversation(t, "alice")
	fillHistory(t, conv.ID, "turn", 10, turnMessage)
	events := chat(t, "alice", conv.ID, "now", map[string]any{"reasoning": "high"})
	compacting := false
	for _, e := range events {
		compacting = compacting || e.Name == "notice" && strings.Contains(string(e.Data), "assistant.compacting")
	}

	requests := model.Requests()
	summary, reply := requests[0], requests[1]
	if !compacting || !isSummaryRequest(summary) || isSummaryRequest(reply) {
		t.Fatalf("requests: compacting notice %v, %d requests", compacting, len(requests))
	}
	if summary.System != reply.System || !reflect.DeepEqual(summary.Tools, reply.Tools) || summary.Reasoning != "" || reply.Reasoning != "high" || summary.MaxTokens != 0 {
		t.Fatalf("summary request differs from the reply's prefix: reasoning %q, cap %d", summary.Reasoning, summary.MaxTokens)
	}
	// The summarized turns are the reply's own messages up to the cut, then the instruction.
	if !reflect.DeepEqual(summary.Messages[:len(summary.Messages)-1], requestTurns("turn", 0, 7)) {
		t.Fatalf("summarized messages: %d", len(summary.Messages))
	}
	sent := reply.Messages
	if !strings.HasPrefix(sent[0].Text, "【较早对话的摘要】") || !strings.Contains(sent[0].Text, "<conversation_summary>\n用户目标：查连接池") ||
		strings.Contains(sent[0].Text, "turn 00") || !strings.Contains(sent[0].Text, "</conversation_summary>\n\nturn 07 user") || typed(sent[len(sent)-1].Text) != "now" {
		t.Fatalf("reply history: %d messages, first %q", len(sent), sent[0].Text)
	}
	message, streamedUsage := streamed(t, events)
	if message.Status != statusComplete || streamedUsage.TruncatedHistory || streamedUsage.Compaction == nil {
		t.Fatalf("reply %+v usage %+v", message, streamedUsage)
	}

	chat(t, "alice", conv.ID, "again", nil)
	next := model.Requests()[2].Messages
	if len(model.Requests()) != 3 || !reflect.DeepEqual(next[:len(sent)-1], sent[:len(sent)-1]) || typed(next[len(sent)-1].Text) != "now" {
		t.Fatalf("the next reply does not start like the last: %d requests", len(model.Requests()))
	}

	stored := storedConversation(t, conv.ID)
	if len(stored.Compactions) != 1 || stored.Compactions[0].Summary != "用户目标：查连接池" || len(stored.Messages) != 24 {
		t.Fatalf("detail: %d compactions, %d messages", len(stored.Compactions), len(stored.Messages))
	}
	c, u := stored.Compactions[0], stored.Usage
	if u.Compaction == nil || u.Compaction.Count != 1 || u.Compaction.UptoMessageID != c.UptoMessageID || u.Compaction.SpentInputTokens != 900 ||
		u.Compaction.SpentOutputTokens != 90 || u.Compaction.TokensBefore <= contextLimits(llm.Model{ContextWindow: testWindow}).line ||
		u.Compaction.SummaryTokens != len("用户目标：查连接池")/agent.BytesPerToken || u.InputTokens < 900 || u.TruncatedHistory {
		t.Fatalf("usage %+v %+v", u, u.Compaction)
	}
	// The summary covers the turns up to and including turn 06.
	var upto Message
	for _, m := range stored.Messages {
		if m.Content == fmt.Sprintf("turn 06 assistant %s", strings.Repeat("-", turnMessage)) {
			upto = m
		}
	}
	if c.UptoMessageID != upto.ID {
		t.Fatalf("summary up to %d, want %d", c.UptoMessageID, upto.ID)
	}
}

// Whatever way the summary fails, nothing is stored, the reply goes on with the oldest turns left
// out and says so, and the next reply tries again.
func TestFailedSummaryFallsBackToLeavingTurnsOut(t *testing.T) {
	for name, failure := range map[string]llmtest.Step{
		"error":     llmtest.Fail(errors.New("upstream down")),
		"empty":     llmtest.Text(""),
		"tool call": llmtest.Tools(llmtest.Call("c1", "query_devices", nil)),
		"cut off":   {Chunks: []string{"用户目标：查"}, Response: llm.Response{StopReason: llm.StopMaxTokens, Usage: llm.Usage{InputTokens: 500, OutputTokens: 40}}},
	} {
		t.Run(name, func(t *testing.T) {
			setup(t)
			model := llmtest.NewScripted(failure, llmtest.Text("ok"), summaryText("摘要"), llmtest.Text("again"))
			testModels.set(model)
			testModels.setWindow(testWindow)
			conv := newConversation(t, "alice")
			fillHistory(t, conv.ID, "turn", 10, turnMessage)
			message, u := streamed(t, chat(t, "alice", conv.ID, "now", nil))
			sent := model.Requests()[1].Messages
			if message.Status != statusComplete || !u.TruncatedHistory || u.Compaction != nil ||
				strings.Contains(sent[0].Text, "turn 00") || strings.Contains(sent[0].Text, "摘要") || typed(sent[len(sent)-1].Text) != "now" {
				t.Fatalf("after the failure: reply %s, usage %+v, first %q", message.Status, u, sent[0].Text)
			}
			if stored := storedConversation(t, conv.ID); len(stored.Compactions) != 0 {
				t.Fatalf("a failed summary was stored: %+v", stored.Compactions)
			}
			// No waiting: the next reply asks for a summary again.
			_, u = streamed(t, chat(t, "alice", conv.ID, "again", nil))
			if requests := model.Requests(); len(requests) != 4 || !isSummaryRequest(requests[2]) || u.TruncatedHistory || u.Compaction == nil {
				t.Fatalf("no second attempt: %d requests, usage %+v", len(requests), u)
			}
		})
	}
}

// A later compaction updates the earlier summary, which it is given first, and the sources consulted
// are carried over.
func TestCompactionUpdatesThePreviousSummary(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("c1", "query_devices", map[string]string{"name": "db-01"})), llmtest.Text("一台主机"),
		summaryText("摘要一"), llmtest.Text("ok"),
		llmtest.Tools(llmtest.Call("c2", "search_knowledge", map[string]string{"query": "x", "service": "payments"})), llmtest.Text("找到了"),
		summaryText("摘要二"), llmtest.Text("ok"),
	)
	testModels.set(model)
	testModels.setWindow(testWindow)
	conv := newConversation(t, "alice")
	chat(t, "alice", conv.ID, "first", nil)
	fillHistory(t, conv.ID, "a", 10, turnMessage)
	chat(t, "alice", conv.ID, "now", nil)
	chat(t, "alice", conv.ID, "lookup", nil)
	fillHistory(t, conv.ID, "b", 10, turnMessage)
	chat(t, "alice", conv.ID, "again", nil)

	requests := model.Requests()
	if len(requests) != 8 {
		t.Fatalf("%d requests", len(requests))
	}
	first, second, reply := requests[2], requests[6], requests[7]
	instruction := func(req llm.Request) string { return req.Messages[len(req.Messages)-1].Text }
	if !isSummaryRequest(first) || strings.Contains(instruction(first), "上一份摘要") {
		t.Fatal("the first summary is asked as an update")
	}
	if !isSummaryRequest(second) || !strings.Contains(instruction(second), "上一份摘要") ||
		!strings.Contains(second.Messages[0].Text, "<conversation_summary>\n摘要一") || !strings.Contains(second.Messages[0].Text, "db-01") {
		t.Fatalf("second summary request starts with %q", second.Messages[0].Text)
	}
	if !strings.Contains(reply.Messages[0].Text, "摘要二") || strings.Contains(reply.Messages[0].Text, "摘要一") ||
		!strings.Contains(reply.Messages[0].Text, "db-01") || !strings.Contains(reply.Messages[0].Text, "payments") {
		t.Fatalf("reply starts with %q", reply.Messages[0].Text)
	}
	if stored := storedConversation(t, conv.ID); len(stored.Compactions) != 2 || stored.Usage.Compaction.Count != 2 || stored.Usage.Compaction.SpentInputTokens != 1800 {
		t.Fatalf("stored %d compactions, usage %+v", len(stored.Compactions), stored.Usage.Compaction)
	}
}

// Compacting by hand keeps the latest turn; it is refused with nothing older, while a reply is
// written, and answered 502 when the model fails.
func TestCompactByHand(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(llmtest.Fail(errors.New("upstream down")), summaryText("摘要"))
	testModels.set(model)
	conv := newConversation(t, "alice")
	path := fmt.Sprintf("/api/v1/assistant/conversations/%d/compact", conv.ID)
	refused := func(who string, want int, code string) {
		t.Helper()
		status, body := api(t, who, "POST", path, map[string]any{})
		if status != want || !strings.Contains(string(body), code) {
			t.Fatalf("%s: %d %s, want %d %s", who, status, body, want, code)
		}
	}
	refused("alice", http.StatusConflict, "assistant.nothing_to_compact")
	fillHistory(t, conv.ID, "turn", 1, 10)
	refused("alice", http.StatusConflict, "assistant.nothing_to_compact")
	fillHistory(t, conv.ID, "more", 3, 10)
	if status, _ := api(t, "bob", "POST", path, map[string]any{}); status != http.StatusNotFound {
		t.Fatalf("bob compacts alice's conversation: %d", status)
	}

	var streaming int64
	if err := testPool.QueryRow(context.Background(), `INSERT INTO assistant_messages (conversation_id, role, status) VALUES ($1, 'assistant', 'streaming') RETURNING id`, conv.ID).Scan(&streaming); err != nil {
		t.Fatal(err)
	}
	refused("alice", http.StatusConflict, "assistant.busy")
	if _, err := testPool.Exec(context.Background(), `DELETE FROM assistant_messages WHERE id = $1`, streaming); err != nil {
		t.Fatal(err)
	}

	refused("alice", http.StatusBadGateway, "assistant.compact_failed")
	status, body := api(t, "alice", "POST", path, map[string]any{"language": "en"})
	c := decode[compaction](t, body)
	req := model.Requests()[1]
	text := ""
	for _, m := range req.Messages[:len(req.Messages)-1] {
		text += m.Text
	}
	if status != http.StatusOK || c.Summary != "摘要" || !isSummaryRequest(req) || !strings.Contains(req.System, agent.AnswerLanguage("en")) ||
		!strings.Contains(text, "more 01") || strings.Contains(text, "more 02") {
		t.Fatalf("compact: %d %s", status, body)
	}
	if stored := storedConversation(t, conv.ID); len(stored.Compactions) != 1 || stored.Compactions[0].ID != c.ID {
		t.Fatalf("stored %+v", stored.Compactions)
	}
}

func TestCompactionDistinguishesMissingFromZeroOutput(t *testing.T) {
	setup(t)
	for _, missing := range []bool{true, false} {
		answer := summaryText("摘要")
		answer.Response.Usage = llm.Usage{InputTokens: 900, OutputMissing: missing}
		testModels.set(llmtest.NewScripted(answer))
		conv := newConversation(t, "alice")
		fillHistory(t, conv.ID, "turn", 3, 10)
		if status, body := api(t, "alice", "POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/compact", conv.ID), map[string]any{}); status != http.StatusOK {
			t.Fatalf("compact: %d %s", status, body)
		}
		var in, out int
		var complete bool
		if err := testPool.QueryRow(t.Context(), `SELECT input_tokens, output_tokens, usage_complete
			FROM assistant_compactions WHERE conversation_id = $1`, conv.ID).Scan(&in, &out, &complete); err != nil {
			t.Fatal(err)
		}
		if in != 900 || out != 0 || complete == missing {
			t.Fatalf("missing output %t: got input=%d output=%d complete=%t", missing, in, out, complete)
		}
	}
}

// Deleting a conversation deletes its summaries.
func TestDeletingAConversationDeletesItsSummaries(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(summaryText("摘要")))
	conv := newConversation(t, "alice")
	fillHistory(t, conv.ID, "turn", 3, 10)
	if status, body := api(t, "alice", "POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/compact", conv.ID), map[string]any{}); status != http.StatusOK {
		t.Fatalf("compact: %d %s", status, body)
	}
	if status, _ := api(t, "alice", "DELETE", fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID), nil); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	var left int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM assistant_compactions WHERE conversation_id = $1`, conv.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d summaries left (%v)", left, err)
	}
}

// While a compaction by hand runs, a message and a second compaction are refused as waiting for it;
// stopping the conversation cancels it, which is answered as such, and nothing is stored.
func TestCompactByHandCanBeStopped(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(llmtest.Hang())
	testModels.set(model)
	conv := newConversation(t, "alice")
	fillHistory(t, conv.ID, "turn", 3, 10)
	base := fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID)
	type result struct {
		status int
		body   []byte
		err    error
	}
	done := make(chan result, 1)
	go func() {
		response, err := http.DefaultClient.Do(newRequest(context.Background(), "alice", "POST", base+"/compact", map[string]any{}))
		if err != nil {
			done <- result{err: err}
			return
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		done <- result{response.StatusCode, body, err}
	}()
	for deadline := time.Now().Add(10 * time.Second); model.Calls() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the summary was never asked for")
		}
	}

	for path, payload := range map[string]any{"/messages": map[string]any{"content": "hi"}, "/compact": map[string]any{}} {
		if status, body := api(t, "alice", "POST", base+path, payload); status != http.StatusConflict ||
			!strings.Contains(string(body), "assistant.compacting_busy") {
			t.Fatalf("%s while compacting: %d %s", path, status, body)
		}
	}
	if status, body := api(t, "alice", "POST", base+"/stop", nil); status != http.StatusNoContent {
		t.Fatalf("stop: %d %s", status, body)
	}
	select {
	case r := <-done:
		if r.err != nil || r.status != http.StatusConflict || !strings.Contains(string(r.body), "assistant.compact_canceled") {
			t.Fatalf("stopped compaction: %d %s (%v)", r.status, r.body, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the compaction did not end when stopped")
	}
	waitIdle(t)
	if stored := storedConversation(t, conv.ID); len(stored.Compactions) != 0 || len(stored.Messages) != 6 {
		t.Fatalf("after the stop: %d compactions, %d messages", len(stored.Compactions), len(stored.Messages))
	}
}

// A reply that failed because its request was too long for the model is retried with the older
// turns compacted, though the estimate is under the line: the estimate was wrong once already.
func TestRetryAfterOverflowCompacts(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(llmtest.Text("ok"), summaryText("用户目标：查连接池"), llmtest.Text("ok"))
	testModels.set(model)
	testModels.setWindow(testWindow)
	conv := newConversation(t, "alice")
	fillHistory(t, conv.ID, "turn", 4, turnMessage)
	// Under the line: the first reply is sent without a summary.
	chat(t, "alice", conv.ID, "now", nil)
	if requests := model.Requests(); len(requests) != 1 || isSummaryRequest(requests[0]) {
		t.Fatalf("%d requests before the retry", len(requests))
	}
	// Say the provider found it too long after all.
	if _, err := testPool.Exec(context.Background(), `UPDATE assistant_messages SET status = 'failed', error_code = $2
		WHERE id = (SELECT max(id) FROM assistant_messages WHERE conversation_id = $1)`, conv.ID, agent.ErrorContextTooLong); err != nil {
		t.Fatal(err)
	}
	message, u := streamed(t, streamPost(t, "alice", conv.ID, "retry", map[string]any{}))
	requests := model.Requests()
	if len(requests) != 3 || !isSummaryRequest(requests[1]) || message.Status != statusComplete || u.Compaction == nil {
		t.Fatalf("retry: %d requests, reply %s, usage %+v", len(requests), message.Status, u)
	}
}
