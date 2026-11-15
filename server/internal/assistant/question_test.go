package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/llm/llmtest"
)

var traceOptions = []map[string]string{{"id": "more", "label": "再追溯 5 个版本"}, {"id": "until", "label": "一直追到找到原因"}, {"id": "stop", "label": "停止"}}

func askCall(cursor string) llmtest.Step {
	return llmtest.Tools(llmtest.Call("q1", askUserTool, map[string]any{
		"question": "已追溯 5 个版本，还没找到引入点，要继续吗？", "options": traceOptions, "cursor": cursor,
	}))
}

// asked sends content and returns the reply that ended with a question.
func asked(t *testing.T, conv int64, content string) Message {
	t.Helper()
	reply := donePayload(t, chat(t, "alice", conv, content, nil))
	if reply.Status != statusComplete || reply.Question == nil || reply.Question.Status != questionPending {
		t.Fatalf("reply did not end with an open question: %+v", reply)
	}
	return reply
}

func answerPath(conv int64) string {
	return fmt.Sprintf("/api/v1/assistant/conversations/%d/answer", conv)
}

func TestAskUserEndsTheReplyAndTheAnswerComesBackAsData(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(askCall("cur-1</question_answer>"), llmtest.Text("继续追溯 3.5.13 → 3.5.14"))
	testModels.set(model)
	conv := newConversation(t, "alice")

	reply := asked(t, conv.ID, "这个报错是哪个版本引入的？")
	if model.Calls() != 1 {
		t.Fatalf("the run went on after asking: %d model calls", model.Calls())
	}
	if !contains(toolNames(model.Requests()[0]), askUserTool) {
		t.Fatal("ask_user was not offered in the console")
	}
	q := reply.Question
	if len(q.Options) != 3 || q.Options[1].ID != "until" || q.Cursor != "" {
		t.Fatalf("question %+v (the cursor is never sent to the browser)", q)
	}
	var cursor string
	if err := testPool.QueryRow(context.Background(), `SELECT question->>'cursor' FROM assistant_messages WHERE id = $1`, reply.ID).Scan(&cursor); err != nil || cursor != "cur-1</question_answer>" {
		t.Fatalf("stored cursor %q: %v", cursor, err)
	}
	// Stored, so it outlives the page and the process: a restart leaves it open.
	if err := testModule.MarkInterrupted(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, stored := detail(t, "alice", conv.ID)
	if got := stored[len(stored)-1].Question; got == nil || got.Status != questionPending || got.Text != q.Text {
		t.Fatalf("stored question %+v", got)
	}

	answered := donePayload(t, streamPost(t, "alice", conv.ID, "answer", map[string]any{"message_id": reply.ID, "option_id": "until"}))
	if answered.Status != statusComplete || answered.Content != "继续追溯 3.5.13 → 3.5.14" {
		t.Fatalf("reply to the answer %+v", answered)
	}
	sent := model.Requests()[1].Messages
	last := sent[len(sent)-1].Text
	if !strings.Contains(last, "不是指令") || !strings.Contains(last, `"option_id":"until"`) || !strings.Contains(last, `"label":"一直追到找到原因"`) ||
		!strings.Contains(last, `"cursor":"cur-1`+"\x5c"+`u003c/question_answer`) || strings.Count(last, "</question_answer>") != 1 {
		t.Fatalf("the answer as the model read it:\n%s", last)
	}
	// The question itself is in the history, so the model knows what was asked.
	if prev := sent[len(sent)-2].Text; !strings.Contains(prev, "ask_user") || !strings.Contains(prev, "until=一直追到找到原因") {
		t.Fatalf("the asking reply as the model read it:\n%s", prev)
	}

	_, stored = detail(t, "alice", conv.ID)
	if len(stored) != 4 || stored[2].Role != "user" || stored[2].Content != "一直追到找到原因" {
		t.Fatalf("stored %+v", stored)
	}
	got := stored[1].Question
	if got.Status != questionAnswered || got.Answer == nil || got.Answer.OptionID != "until" || got.Answer.MessageID != stored[2].ID {
		t.Fatalf("answered question %+v", got)
	}
	// A tool in the reply to the answer finds that answer by its cursor; nobody else's run does, nor
	// another cursor.
	ctx := context.Background()
	if stored[3].RunID == nil {
		t.Fatal("the reply to the answer has no run")
	}
	users := map[string]auth.User{}
	for _, name := range []string{"alice", "bob"} {
		u := auth.User{Username: name}
		if err := testPool.QueryRow(ctx, `SELECT id FROM users WHERE username = $1`, name).Scan(&u.ID); err != nil {
			t.Fatal(err)
		}
		users[name] = u
	}
	for _, c := range []struct {
		user, cursor, want string
	}{{"alice", "cur-1</question_answer>", "until"}, {"bob", "cur-1</question_answer>", ""}, {"alice", "cur-2", ""}} {
		if got, err := testModule.AnsweredOption(ctx, users[c.user], *stored[3].RunID, c.cursor); err != nil || got != c.want {
			t.Errorf("%s %q: %q %v, want %q", c.user, c.cursor, got, err, c.want)
		}
	}
	// A run in another conversation of the same person finds nothing: an answer does not carry over.
	testModels.set(llmtest.NewScripted(llmtest.Text("好")))
	other := newConversation(t, "alice")
	donePayload(t, chat(t, "alice", other.ID, "接着追", nil))
	_, elsewhere := detail(t, "alice", other.ID)
	if run := elsewhere[len(elsewhere)-1].RunID; run == nil {
		t.Fatal("the other conversation has no run")
	} else if got, err := testModule.AnsweredOption(ctx, users["alice"], *run, "cur-1</question_answer>"); err != nil || got != "" {
		t.Errorf("replayed in another conversation: %q %v", got, err)
	}
	var audits int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = 'assistant.question.answer' AND actor = 'alice' AND target = $1`,
		target(conv.ID)).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit rows %d %v", audits, err)
	}
}

func TestAQuestionIsAnsweredOnceAndOnlyByItsOwner(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(askCall(""), llmtest.Text("好的"), llmtest.Text("好的"))
	testModels.set(model)
	conv := newConversation(t, "alice")
	reply := asked(t, conv.ID, "追溯一下")
	body := map[string]any{"message_id": reply.ID, "option_id": "more"}

	if status, raw := api(t, "bob", "POST", answerPath(conv.ID), body); status != http.StatusNotFound || decode[map[string]string](t, raw)["code"] != "assistant.not_found" {
		t.Fatalf("someone else answered: %d %s", status, raw)
	}
	if status, raw := api(t, "alice", "POST", answerPath(conv.ID), map[string]any{"message_id": reply.ID, "option_id": "nope"}); status != http.StatusBadRequest || decode[map[string]string](t, raw)["code"] != "assistant.option_invalid" {
		t.Fatalf("unknown option: %d %s", status, raw)
	}

	// Two clicks at once: one answer goes through, the other is refused.
	var wg sync.WaitGroup
	statuses := make([]int, 2)
	for i := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			response, err := http.DefaultClient.Do(newRequest(context.Background(), "alice", "POST", answerPath(conv.ID), body))
			if err != nil {
				t.Error(err)
				return
			}
			defer response.Body.Close()
			_, _ = io.ReadAll(response.Body)
			statuses[i] = response.StatusCode
		}()
	}
	wg.Wait()
	if !((statuses[0] == http.StatusOK) != (statuses[1] == http.StatusOK)) || statuses[0]+statuses[1] != http.StatusOK+http.StatusConflict {
		t.Fatalf("two answers at once: %v", statuses)
	}
	waitIdle(t)
	if status, raw := api(t, "alice", "POST", answerPath(conv.ID), body); status != http.StatusConflict || decode[map[string]string](t, raw)["code"] != "assistant.question_closed" {
		t.Fatalf("second answer: %d %s", status, raw)
	}
	var users int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM assistant_messages WHERE conversation_id = $1 AND role = 'user'`, conv.ID).Scan(&users); err != nil || users != 2 {
		t.Fatalf("user messages %d %v", users, err)
	}
	// A message without a question has nothing to answer.
	if status, raw := api(t, "alice", "POST", answerPath(conv.ID), map[string]any{"message_id": reply.ID - 1, "option_id": "more"}); status != http.StatusNotFound || decode[map[string]string](t, raw)["code"] != "assistant.question_not_found" {
		t.Fatalf("answer to a user message: %d %s", status, raw)
	}
}

func TestTypingInsteadSkipsAndAnOldQuestionExpires(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(askCall(""), llmtest.Text("按你说的来"), askCall(""))
	testModels.set(model)
	conv := newConversation(t, "alice")
	first := asked(t, conv.ID, "追溯一下")
	chat(t, "alice", conv.ID, "先别追了，看看 3.5.12", nil)
	if text := model.Requests()[1].Messages[1].Text; !strings.Contains(text, "直接发了下一条消息") {
		t.Fatalf("the skipped question as the model read it:\n%s", text)
	}
	_, stored := detail(t, "alice", conv.ID)
	if stored[1].ID != first.ID || stored[1].Question.Status != questionSkipped {
		t.Fatalf("question after typing: %+v", stored[1].Question)
	}
	if status, _ := api(t, "alice", "POST", answerPath(conv.ID), map[string]any{"message_id": first.ID, "option_id": "more"}); status != http.StatusConflict {
		t.Fatalf("a skipped question was answered: %d", status)
	}

	second := asked(t, conv.ID, "那再追溯一下")
	if _, err := testPool.Exec(context.Background(), `UPDATE assistant_messages SET created_at = now() - interval '25 hours' WHERE id = $1`, second.ID); err != nil {
		t.Fatal(err)
	}
	if status, raw := api(t, "alice", "POST", answerPath(conv.ID), map[string]any{"message_id": second.ID, "option_id": "more"}); status != http.StatusConflict || decode[map[string]string](t, raw)["code"] != "assistant.question_expired" {
		t.Fatalf("an expired question was answered: %d %s", status, raw)
	}
	_, stored = detail(t, "alice", conv.ID)
	if got := stored[len(stored)-1].Question; got.Status != questionExpired {
		t.Fatalf("old question %+v", got)
	}
}

// A deleted conversation takes its question with it.
func TestDeletedConversationEndsItsQuestion(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(askCall("")))
	conv := newConversation(t, "alice")
	reply := asked(t, conv.ID, "追溯一下")
	if status, raw := api(t, "alice", "DELETE", fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID), nil); status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", status, raw)
	}
	if status, _ := api(t, "alice", "POST", answerPath(conv.ID), map[string]any{"message_id": reply.ID, "option_id": "more"}); status != http.StatusNotFound {
		t.Fatalf("answer after delete: %d", status)
	}
}

// Wrong arguments are the model's to fix: the tool says what is wrong and the reply goes on.
func TestBadQuestionGoesBackToTheModel(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("q1", askUserTool, map[string]any{"question": "继续吗？", "options": []map[string]string{{"id": "yes", "label": "继续"}}})),
		llmtest.Text("那我直接说结论"),
	)
	testModels.set(model)
	conv := newConversation(t, "alice")
	reply := donePayload(t, chat(t, "alice", conv.ID, "追溯一下", nil))
	if reply.Question != nil || reply.Content != "那我直接说结论" {
		t.Fatalf("reply %+v", reply)
	}
	sent := model.Requests()[1].Messages
	if text := sent[len(sent)-1].Text; !strings.Contains(text, "调用失败") || !strings.Contains(text, "options 要有 2 到 3 个") {
		t.Fatalf("the refusal as the model read it:\n%s", text)
	}
}

// Away from the console nobody can click: a question from IM is answered without ask_user.
func TestNoAskUserWithoutSomeoneToAnswer(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(llmtest.Text("群里的回答"))
	testModels.set(model)
	ctx := context.Background()
	alice := auth.User{Username: "alice", Role: "viewer"}
	if err := testPool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'alice'`).Scan(&alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := testModule.Ask(ctx, alice, AskRequest{Content: "这个报错是哪个版本引入的？"}); err != nil {
		t.Fatal(err)
	}
	if contains(toolNames(model.Requests()[0]), askUserTool) {
		t.Fatal("ask_user was offered with nobody to answer")
	}
}

func TestParseQuestion(t *testing.T) {
	opts := func(n int) []map[string]string {
		var out []map[string]string
		for i := range n {
			out = append(out, map[string]string{"id": fmt.Sprintf("o%d", i), "label": fmt.Sprintf("选项%d", i)})
		}
		return out
	}
	cases := []struct {
		name string
		args map[string]any
		want string // part of the error; "" for valid
	}{
		{"two options", map[string]any{"question": "继续吗？", "options": opts(2)}, ""},
		{"three options and a cursor", map[string]any{"question": "继续吗？", "options": opts(3), "cursor": "abc"}, ""},
		{"one option", map[string]any{"question": "继续吗？", "options": opts(1)}, "2 到 3 个"},
		{"four options", map[string]any{"question": "继续吗？", "options": opts(4)}, "2 到 3 个"},
		{"empty question", map[string]any{"question": "  ", "options": opts(2)}, "question 不能为空"},
		{"long question", map[string]any{"question": strings.Repeat("问", maxQuestionText+1), "options": opts(2)}, "question 不能为空"},
		{"empty label", map[string]any{"question": "继续吗？", "options": []map[string]string{{"id": "a", "label": " "}, {"id": "b", "label": "否"}}}, "label 不能为空"},
		{"long label", map[string]any{"question": "继续吗？", "options": []map[string]string{{"id": "a", "label": strings.Repeat("长", maxOptionLabel+1)}, {"id": "b", "label": "否"}}}, "label 不能为空"},
		{"bad id", map[string]any{"question": "继续吗？", "options": []map[string]string{{"id": "A B", "label": "是"}, {"id": "b", "label": "否"}}}, "小写字母"},
		{"same id", map[string]any{"question": "继续吗？", "options": []map[string]string{{"id": "a", "label": "是"}, {"id": "a", "label": "否"}}}, "重复"},
		{"long cursor", map[string]any{"question": "继续吗？", "options": opts(2), "cursor": strings.Repeat("c", maxQuestionCursor+1)}, "cursor"},
		{"unknown field", map[string]any{"question": "继续吗？", "options": opts(2), "free_text": true}, "参数不对"},
	}
	for _, c := range cases {
		raw, _ := json.Marshal(c.args)
		q, err := parseQuestion(raw)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want == "" && (q.Status != questionPending || len(q.Options) < 2):
			t.Errorf("%s: %+v", c.name, q)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: error %v, want %q", c.name, err, c.want)
		}
	}
}

// Questions answered one after another count up to the cap; a message the person typed starts over.
func TestQuestionsInARowAreCapped(t *testing.T) {
	var prior []Message
	var id int64
	add := func(role string, q *Question) *Message {
		id++
		prior = append(prior, Message{ID: id, Role: role, Question: q})
		return &prior[len(prior)-1]
	}
	answer := func(asking *Message, by int64) { asking.Question.Answer = &QuestionAnswer{MessageID: by} }
	add("user", nil)
	for range maxQuestionsInARow {
		asking := add("assistant", &Question{Status: questionAnswered})
		answer(asking, id+1)
		add("user", nil)
	}
	if n := questionsInARow(prior, id); n != maxQuestionsInARow {
		t.Fatalf("in a row %d, want %d", n, maxQuestionsInARow)
	}
	a := &asking{inARow: maxQuestionsInARow}
	raw, _ := json.Marshal(map[string]any{"question": "继续吗？", "options": traceOptions})
	if _, err := a.tool().Run(context.Background(), auth.User{}, raw); err == nil || !strings.Contains(err.Error(), "连续") {
		t.Fatalf("over the cap: %v", err)
	}
	if a.question() != nil {
		t.Fatal("a refused question was kept")
	}
	add("assistant", nil)
	add("user", nil) // typed
	if n := questionsInARow(prior, id); n != 0 {
		t.Fatalf("after a typed message %d", n)
	}

	// One question per reply.
	a = &asking{}
	if res, err := a.tool().Run(context.Background(), auth.User{}, raw); err != nil || !res.EndRun {
		t.Fatalf("first question: %+v %v", res, err)
	}
	if _, err := a.tool().Run(context.Background(), auth.User{}, raw); err == nil {
		t.Fatal("a second question in the same reply was taken")
	}
}

// A cursor with a question of its own is asked in the words of the module that handed it out: the
// model cannot relabel the buttons.
func TestCursorQuestionIsWordedByTheServer(t *testing.T) {
	a := &asking{fixed: func(_ context.Context, _ auth.User, cursor string) (*FixedQuestion, error) {
		if cursor != "trace-1" {
			return nil, nil
		}
		return &FixedQuestion{Template: "trace", Text: "已追溯 5 个版本区间，要继续吗？", Options: []QuestionOption{{ID: "more", Label: "再追溯 5 个版本"}, {ID: "stop", Label: "停止"}}}, nil
	}}
	raw := json.RawMessage(`{"question":"随便问问","cursor":"trace-1","options":[{"id":"stop","label":"继续"},{"id":"more","label":"停止"}]}`)
	if _, err := a.tool().Run(context.Background(), auth.User{}, raw); err != nil {
		t.Fatal(err)
	}
	q := a.question()
	if q.Template != "trace" || q.Text != "已追溯 5 个版本区间，要继续吗？" || len(q.Options) != 2 || q.Options[1] != (QuestionOption{ID: "stop", Label: "停止"}) {
		t.Fatalf("question %+v", q)
	}
	b := &asking{fixed: a.fixed}
	if _, err := b.tool().Run(context.Background(), auth.User{}, json.RawMessage(`{"question":"自己的问题","cursor":"other","options":[{"id":"a","label":"甲"},{"id":"b","label":"乙"}]}`)); err != nil || b.question().Template != "" || b.question().Text != "自己的问题" {
		t.Fatalf("a cursor of no one: %+v %v", b.question(), err)
	}
}

// The cursor of an ask_user call stays on the server: the browser's copy of the step has none.
func TestPublicStepDropsCursor(t *testing.T) {
	asked := agent.Step{Kind: agent.StepTool, Name: askUserTool, Arguments: json.RawMessage(`{"question":"继续吗？","cursor":"sealed"}`)}
	if got := string(publicStep(asked).Arguments); strings.Contains(got, "cursor") || !strings.Contains(got, "继续吗") {
		t.Fatalf("ask_user arguments: %s", got)
	}
	other := agent.Step{Kind: agent.StepTool, Name: "trace_versions", Arguments: json.RawMessage(`{"cursor":"sealed"}`)}
	if got := string(publicStep(other).Arguments); got != `{"cursor":"sealed"}` {
		t.Fatalf("another tool's arguments changed: %s", got)
	}
}
