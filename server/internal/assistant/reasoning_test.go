package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"picus/internal/agent"
	"picus/internal/llm"
	"picus/internal/llm/catalog"
	"picus/internal/llm/llmtest"
)

// secretSignature marks the opaque state of the thinking in these tests: it must never leave the server.
const secretSignature = "SIG-must-stay-on-the-server"

func stateful(text string) *llm.Reasoning {
	return &llm.Reasoning{Text: text, State: json.RawMessage(`[{"type":"thinking","thinking":"` + text + `","signature":"` + secretSignature + `"}]`)}
}

func withThinking(step llmtest.Step, r *llm.Reasoning) llmtest.Step {
	step.Response.Reasoning = r
	return step
}

// replayed is the thinking of every assistant message of a request, in order (nil where none).
func replayed(req llm.Request) []*llm.Reasoning {
	var out []*llm.Reasoning
	for _, m := range req.Messages {
		if m.Role == llm.RoleAssistant {
			out = append(out, m.Reasoning)
		}
	}
	return out
}

func sameThinking(a, b *llm.Reasoning) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Text == b.Text && bytes.Equal(a.State, b.State)
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Every reply keeps the thinking of its last model turn, with or without tool calls before it, and
// the later replies send it back with that reply. The state of the thinking leaves the server by no
// way: not the stream, the conversation, a step, the audit log or the log.
func TestRepliesKeepTheirThinkingForLaterTurns(t *testing.T) {
	setup(t)
	var logs lockedBuffer
	previous := testModule.log
	testModule.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	defer func() { testModule.log = previous }()

	first, beforeTool, second := stateful("答一的思考"), stateful("调工具前的思考"), stateful("答二的思考")
	model := llmtest.NewScripted(
		withThinking(llmtest.Text("答一"), first),
		withThinking(llmtest.Tools(llmtest.Call("c1", "query_devices", nil)), beforeTool),
		withThinking(llmtest.Text("答二"), second),
		llmtest.Text("答三"),
	)
	testModels.set(model)
	conv := newConversation(t, "alice")
	var streams []event
	for _, question := range []string{"问一", "问二", "问三"} {
		streams = append(streams, chat(t, "alice", conv.ID, question, nil)...)
	}
	waitIdle(t)

	requests := model.Requests()
	if len(requests) != 4 {
		t.Fatalf("%d requests", len(requests))
	}
	// The second reply starts with the first one's thinking, and within its run sends its own back
	// with the tool call; the third gets the thinking of each earlier reply's last turn only.
	if got := replayed(requests[1]); len(got) != 1 || !sameThinking(got[0], first) {
		t.Fatalf("second reply's history thinking: %+v", got)
	}
	if got := replayed(requests[2]); len(got) != 2 || !sameThinking(got[1], beforeTool) {
		t.Fatalf("second reply's tool turn thinking: %+v", got)
	}
	if got := replayed(requests[3]); len(got) != 2 || !sameThinking(got[0], first) || !sameThinking(got[1], second) {
		t.Fatalf("third reply's history thinking: %+v", got)
	}

	rows, err := testPool.Query(context.Background(), `SELECT reasoning_text, reasoning_state FROM assistant_messages
		WHERE conversation_id = $1 AND role = 'assistant' ORDER BY id`, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	var stored []*llm.Reasoning
	for rows.Next() {
		var text *string
		var state []byte
		if err := rows.Scan(&text, &state); err != nil {
			t.Fatal(err)
		}
		stored = append(stored, agent.ReasoningFrom(text, state))
	}
	if rows.Err() != nil || len(stored) != 3 || !sameThinking(stored[0], first) || !sameThinking(stored[1], second) || stored[2] != nil {
		t.Fatalf("stored thinking: %+v", stored)
	}

	// What goes out: the stream (whose thinking events carry the text only), the conversation, every step.
	thinkingEvents := 0
	for _, e := range streams {
		if bytes.Contains(e.Data, []byte(secretSignature)) {
			t.Fatalf("stream event %s carries the state: %s", e.Name, e.Data)
		}
		if e.Name == "thinking" {
			thinkingEvents++
		}
		if e.Name == "done" && bytes.Contains(e.Data, []byte("答二的思考")) {
			t.Fatalf("done carries the thinking: %s", e.Data)
		}
	}
	if thinkingEvents != 3 {
		t.Fatalf("%d thinking events", thinkingEvents)
	}
	status, raw := api(t, "alice", "GET", fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID), nil)
	if status != http.StatusOK || bytes.Contains(raw, []byte(secretSignature)) || bytes.Contains(raw, []byte("的思考")) || bytes.Contains(raw, []byte("reasoning")) {
		t.Fatalf("conversation: %d %s", status, raw)
	}
	_, msgs := detail(t, "alice", conv.ID)
	models := 0
	for _, msg := range msgs {
		if msg.Steps == nil {
			continue
		}
		for _, step := range *msg.Steps {
			status, raw := api(t, "alice", "GET", "/api/v1/assistant/steps/"+strconv.FormatInt(step.ID, 10), nil)
			if status != http.StatusOK || bytes.Contains(raw, []byte(secretSignature)) || bytes.Contains(raw, []byte("的思考")) {
				t.Fatalf("step %d: %d %s", step.ID, status, raw)
			}
			if step.Kind == agent.StepModel {
				models++
				if !bytes.Contains(raw, []byte(`"usage":{"stop_reason":`)) {
					t.Fatalf("model step without usage: %s", raw)
				}
			}
		}
	}
	if models != 4 {
		t.Fatalf("%d model steps", models)
	}
	var audit string
	if err := testPool.QueryRow(context.Background(), `SELECT coalesce(string_agg(a::text, ' '), '') FROM audit_log a`).Scan(&audit); err != nil {
		t.Fatal(err)
	}
	if audit == "" || strings.Contains(audit, secretSignature) || strings.Contains(audit, "的思考") {
		t.Fatalf("audit log: %s", audit)
	}
	if strings.Contains(logs.String(), secretSignature) {
		t.Fatalf("log: %s", logs.String())
	}
}

// Thinking too large to keep is not stored at all, and the next reply goes without it.
func TestOversizedThinkingIsNotStored(t *testing.T) {
	setup(t)
	// The state makes it too large; the text streams in one small event.
	big := &llm.Reasoning{Text: "想", State: json.RawMessage(`"` + strings.Repeat("x", agent.MaxStoredReasoning) + `"`)}
	model := llmtest.NewScripted(withThinking(llmtest.Text("好"), big), llmtest.Text("再好"))
	testModels.set(model)
	conv := newConversation(t, "alice")
	chat(t, "alice", conv.ID, "一", nil)
	chat(t, "alice", conv.ID, "二", nil)
	var stored bool
	if err := testPool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM assistant_messages
		WHERE conversation_id = $1 AND (reasoning_text IS NOT NULL OR reasoning_state IS NOT NULL))`, conv.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if got := replayed(model.Requests()[1]); stored || len(got) != 1 || got[0] != nil {
		t.Fatalf("oversized thinking: stored %v, sent %+v", stored, got)
	}
}

// The summary request sends the summarized turns with their thinking, as a reply would; once the
// summary stands for them, a reply sends the thinking of the turns after it only.
func TestCompactionSendsThinkingOfItsTurnsAndRepliesOnlyOfTheKeptOnes(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(summaryText("用户目标：查连接池"), llmtest.Text("ok"))
	testModels.set(model)
	testModels.setWindow(testWindow)
	conv := newConversation(t, "alice")
	fillHistory(t, conv.ID, "turn", 10, turnMessage)
	if _, err := testPool.Exec(context.Background(), `UPDATE assistant_messages
		SET reasoning_text = 'R ' || id, reasoning_state = convert_to('[{"id":' || id || '}]', 'UTF8')
		WHERE conversation_id = $1 AND role = 'assistant'`, conv.ID); err != nil {
		t.Fatal(err)
	}
	chat(t, "alice", conv.ID, "now", nil)
	requests := model.Requests()
	if len(requests) != 2 || !isSummaryRequest(requests[0]) {
		t.Fatalf("%d requests", len(requests))
	}
	stored := storedConversation(t, conv.ID)
	if len(stored.Compactions) != 1 {
		t.Fatalf("%d compactions", len(stored.Compactions))
	}
	upto := stored.Compactions[0].UptoMessageID
	ids := func(req llm.Request) (out []int64) {
		for _, r := range replayed(req) {
			if r == nil {
				t.Fatalf("an assistant message without its thinking")
			}
			id, err := strconv.ParseInt(strings.TrimPrefix(r.Text, "R "), 10, 64)
			if err != nil || string(r.State) != fmt.Sprintf(`[{"id":%d}]`, id) {
				t.Fatalf("thinking %q %s", r.Text, r.State)
			}
			out = append(out, id)
		}
		return out
	}
	summarized, kept := ids(requests[0]), ids(requests[1])
	if len(summarized) == 0 || len(kept) == 0 || len(summarized)+len(kept) != 10 {
		t.Fatalf("summarized %v, kept %v", summarized, kept)
	}
	for _, id := range summarized {
		if id > upto {
			t.Fatalf("the summary request sends a later turn's thinking: %d > %d", id, upto)
		}
	}
	for _, id := range kept {
		if id <= upto {
			t.Fatalf("a reply sends the thinking of a summarized turn: %d <= %d", id, upto)
		}
	}
}

// fit keeps the thinking of a reply when it joins two in a row (the first one's, else the second's)
// and counts it in the room of the history.
func TestFitKeepsTheThinkingOfJoinedReplies(t *testing.T) {
	one, two := &llm.Reasoning{Text: "一"}, &llm.Reasoning{Text: "二"}
	turns := []historyTurn{{messages: []llm.Message{
		{Role: llm.RoleUser, Text: "问"},
		{Role: llm.RoleAssistant, Text: "甲", Reasoning: one},
		{Role: llm.RoleAssistant, Text: "乙", Reasoning: two},
	}}}
	out, _ := fit(compaction{}, turns, "再问", "", -1)
	if len(out) != 3 || out[1].Text != "甲\n\n乙" || out[1].Reasoning != one {
		t.Fatalf("joined: %+v", out)
	}
	turns[0].messages[1].Reasoning = nil
	if out, _ := fit(compaction{}, turns, "再问", "", -1); out[1].Reasoning != two {
		t.Fatalf("joined without the first one's thinking: %+v", out[1])
	}
	turns[0].messages[1].Reasoning = one
	// Room for the text of every message but not for the thinking: the replies are left out.
	text := len("问") + len("甲") + len("乙") + len("再问")
	if _, truncated := fit(compaction{}, turns, "再问", "", text); !truncated {
		t.Fatal("the thinking is not counted in the room")
	}
	if _, truncated := fit(compaction{}, turns, "再问", "", text+len("一")+len("二")); truncated {
		t.Fatal("history with its thinking left out though it fits")
	}
}

// A model that takes its thinking back within a turn only (Anthropic: the thinking is signed over
// everything before it, which earlier turns do not go back as) gets a history without thinking, and
// thinking that is not sent is not counted in its size either: what fits under the line with the
// text alone is not compacted for it. A model that does take it back counts it.
func TestHistoryThinkingCountsOnlyWhereItGoesBack(t *testing.T) {
	setup(t)
	prefix := replyPrefix(t)
	line := contextLimits(llm.Model{ContextWindow: testWindow}).line
	// Four earlier turns just under the line by their text; their thinking takes them over it.
	size := ((line-prefix-100)*agent.BytesPerToken - len("now")) / 8
	thinking := strings.Repeat("想", 1000)
	for _, c := range []struct {
		replay   catalog.Replay
		compacts bool
	}{
		{catalog.ReplayTurn, false},
		{catalog.ReplayNever, false},
		{catalog.ReplayUnknown, true},
		{catalog.ReplayWithTools, true},
	} {
		model := llmtest.NewScripted(summaryText("用户目标：查连接池"), llmtest.Text("ok"))
		testModels.set(model)
		testModels.setWindow(testWindow)
		testModels.setReplay(c.replay)
		conv := newConversation(t, "alice")
		for i := 0; i < 8; i++ {
			role := []string{"user", "assistant"}[i%2]
			if _, err := testPool.Exec(context.Background(), `INSERT INTO assistant_messages (conversation_id, role, content, reasoning_text)
				VALUES ($1, $2, $3, CASE WHEN $2 = 'assistant' THEN $4 END)`, conv.ID, role, strings.Repeat("-", size), thinking); err != nil {
				t.Fatal(err)
			}
		}
		chat(t, "alice", conv.ID, "now", nil)
		requests := model.Requests()
		if got := isSummaryRequest(requests[0]); got != c.compacts {
			t.Errorf("%s: compacted %v, want %v", c.replay, got, c.compacts)
		}
		for _, r := range replayed(requests[len(requests)-1]) {
			if (r != nil) != llm.ReplaysAcrossTurns(c.replay) {
				t.Errorf("%s: history thinking %+v", c.replay, r)
			}
		}
	}
}

// The stored thinking of a model turn is given on request, to the owner of the conversation only,
// as text without its opaque state; a turn with nothing stored says so.
func TestThinkingIsGivenOnRequestToTheOwner(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(
		withThinking(llmtest.Tools(llmtest.Call("c1", "query_devices", nil)), stateful("先看主机的思考")),
		llmtest.Text("答"),
	)
	testModels.set(model)
	conv := newConversation(t, "alice")
	chat(t, "alice", conv.ID, "问", nil)
	waitIdle(t)
	_, msgs := detail(t, "alice", conv.ID)
	var models, tools []int64
	for _, msg := range msgs {
		if msg.Steps == nil {
			continue
		}
		for _, step := range *msg.Steps {
			switch step.Kind {
			case agent.StepModel:
				models = append(models, step.ID)
			case agent.StepTool:
				tools = append(tools, step.ID)
			}
		}
	}
	if len(models) != 2 || len(tools) != 1 {
		t.Fatalf("%d model steps, %d tool steps", len(models), len(tools))
	}
	path := func(id int64) string { return "/api/v1/assistant/steps/" + strconv.FormatInt(id, 10) + "/thinking" }
	type thinking struct {
		State string `json:"state"`
		Text  string `json:"text"`
	}
	status, raw := api(t, "alice", "GET", path(models[0]), nil)
	if got := decode[thinking](t, raw); status != http.StatusOK || got.State != "saved" || got.Text != "先看主机的思考" || bytes.Contains(raw, []byte(secretSignature)) {
		t.Fatalf("first turn: %d %s", status, raw)
	}
	if status, raw := api(t, "alice", "GET", path(models[1]), nil); status != http.StatusOK || decode[thinking](t, raw).State != "not_saved" {
		t.Fatalf("turn without thinking: %d %s", status, raw)
	}
	if status, _ := api(t, "bob", "GET", path(models[0]), nil); status != http.StatusNotFound {
		t.Fatalf("bob reads alice's thinking: %d", status)
	}
	if status, _ := api(t, "alice", "GET", path(tools[0]), nil); status != http.StatusNotFound {
		t.Fatalf("a tool step has thinking: %d", status)
	}
}
