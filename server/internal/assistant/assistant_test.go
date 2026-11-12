package assistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/store"
)

// fakeModels hands out whatever model the current test installed.
type fakeModels struct {
	mu      sync.Mutex
	client  llm.Client
	noModel bool
}

func (f *fakeModels) set(client llm.Client) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.client, f.noModel = client, false
}

func (f *fakeModels) pick(id int64, name string) (llm.Client, llm.Model, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noModel || f.client == nil || id == 99 {
		return nil, llm.Model{}, llm.ErrNoModel
	}
	return f.client, llm.Model{ID: id, Name: name}, nil
}

func (f *fakeModels) Client(_ context.Context, id int64) (llm.Client, llm.Model, error) {
	return f.pick(id, "model-x")
}

func (f *fakeModels) Default(_ context.Context, purpose string) (llm.Client, llm.Model, error) {
	if purpose != llm.PurposeChat {
		return nil, llm.Model{}, fmt.Errorf("unexpected purpose %q", purpose)
	}
	return f.pick(1, "default-model")
}

// hookRunner is the real engine unless a test makes Run fail outright.
type hookRunner struct {
	Runner
	mu     sync.Mutex
	runErr error
}

func (h *hookRunner) failWith(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runErr = err
}

func (h *hookRunner) Run(ctx context.Context, req agent.Request) (agent.Result, error) {
	h.mu.Lock()
	err := h.runErr
	h.mu.Unlock()
	if err != nil {
		return agent.Result{}, err
	}
	return h.Runner.Run(ctx, req)
}

var (
	testPool    *pgxpool.Pool
	testServer  *httptest.Server
	testModels  = &fakeModels{}
	testRunner  *hookRunner
	testModule  *Module
	testCookies = map[string]*http.Cookie{}
)

func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // the database tests skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_assistant"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	if testPool, err = store.Open(ctx, parsed.String()); err != nil {
		panic(err)
	}
	defer testPool.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authService := auth.NewService(testPool)
	testRunner = &hookRunner{Runner: agent.New(testPool, log)}
	testModule = New(testPool, testModels, testRunner, agent.Toolbox{agent.Static(fakeTools())}, log)
	handler := httpapi.New(authService, config.Config{SiteTimezone: "Asia/Shanghai"}, "test", fstest.MapFS{}, log, testPool.Ping, testModule)
	testServer = httptest.NewServer(handler)
	defer testServer.Close()

	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	for _, user := range []struct{ name, role string }{{"alice", "viewer"}, {"bob", "viewer"}, {"olivia", "operator"}} {
		if _, err := testPool.Exec(ctx, `INSERT INTO users (username, password_hash, role) VALUES ($1, $2, $3)`,
			user.name, string(hash), user.role); err != nil {
			panic(err)
		}
		recorder := httptest.NewRecorder()
		login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"pw"}`, user.name)))
		login.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(recorder, login)
		testCookies[user.name] = recorder.Result().Cookies()[0]
	}
	return m.Run()
}

func fakeTools() []agent.Tool {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	run := func(content, summary string) func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
		return func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: content, Summary: summary}, nil
		}
	}
	return []agent.Tool{
		{Name: "query_devices", Description: "list hosts", Schema: schema, MinRole: "viewer", Source: "builtin", Run: run(`{"hosts":3}`, "3 台主机")},
		{Name: "search_knowledge", Description: "search docs", Schema: schema, MinRole: "viewer", Source: "builtin", Run: run(`{"hits":1}`, "1 篇文档")},
		{Name: "operator_only", Description: "for operators", Schema: schema, MinRole: "operator", Source: "builtin", Run: run(`{}`, "ok")},
	}
}

func setup(t *testing.T) {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	testRunner.failWith(nil)
	ctx := context.Background()
	for _, statement := range []string{`TRUNCATE assistant_conversations CASCADE`, `TRUNCATE agent_runs CASCADE`, `TRUNCATE audit_log`} {
		if _, err := testPool.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
}

func newRequest(ctx context.Context, who, method, path string, body any) *http.Request {
	var reader io.Reader
	if body != nil {
		payload, _ := json.Marshal(body)
		reader = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, testServer.URL+path, reader)
	if err != nil {
		panic(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(testCookies[who])
	return request
}

func api(t *testing.T, who, method, path string, body any) (int, []byte) {
	t.Helper()
	response, err := http.DefaultClient.Do(newRequest(context.Background(), who, method, path, body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	return response.StatusCode, raw
}

func decode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return value
}

func newConversation(t *testing.T, who string) Conversation {
	t.Helper()
	status, raw := api(t, who, "POST", "/api/v1/assistant/conversations", map[string]any{})
	if status != http.StatusCreated {
		t.Fatalf("create conversation: %d %s", status, raw)
	}
	return decode[Conversation](t, raw)
}

type event struct {
	Name string
	Data json.RawMessage
}

// eventReader parses a server-sent event stream line by line.
type eventReader struct {
	scanner  *bufio.Scanner
	comments int
}

func (r *eventReader) next() (event, bool) {
	var current event
	for r.scanner.Scan() {
		line := r.scanner.Text()
		switch {
		case line == "":
			if current.Name != "" {
				return current, true
			}
		case strings.HasPrefix(line, ":"):
			r.comments++
		case strings.HasPrefix(line, "event: "):
			current.Name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			current.Data = json.RawMessage(strings.TrimPrefix(line, "data: "))
		}
	}
	return event{}, false
}

func (r *eventReader) all() []event {
	var out []event
	for {
		e, ok := r.next()
		if !ok {
			return out
		}
		out = append(out, e)
	}
}

// open starts a message and returns the response with an event reader; the caller closes it.
func open(ctx context.Context, t *testing.T, who string, conv int64, body map[string]any) (*http.Response, *eventReader) {
	t.Helper()
	response, err := http.DefaultClient.Do(newRequest(ctx, who, "POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/messages", conv), body))
	if err != nil {
		t.Fatal(err)
	}
	return response, &eventReader{scanner: bufio.NewScanner(response.Body)}
}

// chat sends a message and reads the whole stream.
func chat(t *testing.T, who string, conv int64, content string, extra map[string]any) []event {
	t.Helper()
	body := map[string]any{"content": content, "use_knowledge": true}
	for k, v := range extra {
		body[k] = v
	}
	response, reader := open(context.Background(), t, who, conv, body)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(response.Body)
		t.Fatalf("send: %d %s", response.StatusCode, raw)
	}
	return reader.all()
}

func donePayload(t *testing.T, events []event) Message {
	t.Helper()
	last := events[len(events)-1]
	if last.Name != "done" {
		t.Fatalf("stream ends with %q, want done", last.Name)
	}
	return decode[struct {
		Message Message `json:"message"`
	}](t, last.Data).Message
}

func detail(t *testing.T, who string, conv int64) (Conversation, []Message) {
	t.Helper()
	status, raw := api(t, who, "GET", fmt.Sprintf("/api/v1/assistant/conversations/%d", conv), nil)
	if status != http.StatusOK {
		t.Fatalf("detail: %d %s", status, raw)
	}
	out := decode[struct {
		Conversation Conversation `json:"conversation"`
		Messages     []Message    `json:"messages"`
	}](t, raw)
	return out.Conversation, out.Messages
}

func toolNames(req llm.Request) []string {
	var names []string
	for _, tool := range req.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func contains(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}

func TestStreamedReplyIsStoredAndReplayed(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("c1", "query_devices", map[string]string{"q": "all"})),
		llmtest.Text("你好，", "共有 3 台主机"),
	)
	testModels.set(model)
	conv := newConversation(t, "alice")

	events := chat(t, "alice", conv.ID, "有多少主机？", nil)
	if events[0].Name != "start" {
		t.Fatalf("first event %q, want start", events[0].Name)
	}
	var streamed strings.Builder
	sawStart, sawEnd := false, false
	for _, e := range events[1 : len(events)-1] {
		switch e.Name {
		case "text":
			streamed.WriteString(decode[struct {
				Delta string `json:"delta"`
			}](t, e.Data).Delta)
		case "step_start":
			sawStart = true
		case "step_end":
			sawEnd = true
		default:
			t.Fatalf("unexpected event %q in the middle of the stream", e.Name)
		}
	}
	reply := donePayload(t, events)
	if reply.Status != statusComplete || reply.Content != "你好，共有 3 台主机" {
		t.Fatalf("reply = %s %q", reply.Status, reply.Content)
	}
	if !strings.Contains(streamed.String(), reply.Content) {
		t.Fatalf("streamed text %q does not add up to %q", streamed.String(), reply.Content)
	}
	if !sawStart || !sawEnd {
		t.Fatalf("tool step events missing: start=%v end=%v", sawStart, sawEnd)
	}
	start := decode[struct {
		Conversation     Conversation `json:"conversation"`
		UserMessage      Message      `json:"user_message"`
		AssistantMessage Message      `json:"assistant_message"`
	}](t, events[0].Data)
	if start.UserMessage.Content != "有多少主机？" || start.AssistantMessage.Status != statusStreaming || start.AssistantMessage.ID != reply.ID {
		t.Fatalf("start payload = %+v", start)
	}

	findTool := func(steps []agent.Step) *agent.Step {
		for i := range steps {
			if steps[i].Kind == agent.StepTool && steps[i].Name == "query_devices" {
				return &steps[i]
			}
		}
		return nil
	}
	if reply.Steps == nil || findTool(*reply.Steps) == nil {
		t.Fatalf("done message has no tool step: %+v", reply.Steps)
	}

	_, stored := detail(t, "alice", conv.ID)
	if len(stored) != 2 || stored[0].Role != "user" || stored[1].Role != "assistant" {
		t.Fatalf("stored messages = %+v", stored)
	}
	if stored[0].Steps != nil {
		t.Fatal("a user message carries steps")
	}
	got := stored[1]
	if got.Content != reply.Content || got.Status != statusComplete || got.RunID == nil || got.ModelName != "default-model" {
		t.Fatalf("replayed message = %+v", got)
	}
	step := findTool(*got.Steps)
	if step == nil || step.Summary != "3 台主机" || !strings.Contains(string(step.Arguments), `"q"`) || !strings.Contains(step.Result, "hosts") {
		t.Fatalf("replayed tool step = %+v", step)
	}
}

func TestNoModelLeavesNothingBehind(t *testing.T) {
	setup(t)
	testModels.set(nil)
	conv := newConversation(t, "alice")
	status, raw := api(t, "alice", "POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/messages", conv.ID), map[string]any{"content": "hi"})
	if status != http.StatusConflict {
		t.Fatalf("status = %d %s", status, raw)
	}
	body := decode[map[string]string](t, raw)
	if body["code"] != "no_model" || !strings.Contains(body["error"], "还没有配置可用的模型") {
		t.Fatalf("body = %v", body)
	}
	if _, messages := detail(t, "alice", conv.ID); len(messages) != 0 {
		t.Fatalf("messages left behind: %+v", messages)
	}
	// An explicit model that does not exist is the same answer.
	testModels.set(llmtest.NewScripted())
	status, raw = api(t, "alice", "POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/messages", conv.ID), map[string]any{"content": "hi", "model_id": 99})
	if status != http.StatusConflict || decode[map[string]string](t, raw)["code"] != "no_model" {
		t.Fatalf("unknown model: %d %s", status, raw)
	}
}

func TestConversationsBelongToTheirUser(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(llmtest.Text("ok")))
	conv := newConversation(t, "alice")
	chat(t, "alice", conv.ID, "secret question", nil)
	path := fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID)

	for name, call := range map[string]func() int{
		"read":   func() int { s, _ := api(t, "bob", "GET", path, nil); return s },
		"rename": func() int { s, _ := api(t, "bob", "PATCH", path, map[string]string{"title": "x"}); return s },
		"delete": func() int { s, _ := api(t, "bob", "DELETE", path, nil); return s },
		"send": func() int {
			s, _ := api(t, "bob", "POST", path+"/messages", map[string]any{"content": "hi"})
			return s
		},
	} {
		if status := call(); status != http.StatusNotFound {
			t.Errorf("bob %s: status %d, want 404", name, status)
		}
	}
	status, raw := api(t, "bob", "GET", "/api/v1/assistant/conversations", nil)
	list := decode[struct {
		Items []Conversation `json:"items"`
		Total int            `json:"total"`
	}](t, raw)
	if status != 200 || len(list.Items) != 0 || list.Total != 0 {
		t.Fatalf("bob's list = %d %s", status, raw)
	}
	// Alice's conversation is untouched.
	c, messages := detail(t, "alice", conv.ID)
	if len(messages) != 2 || c.Title == "x" {
		t.Fatalf("alice's conversation changed: %+v %+v", c, messages)
	}
}

func TestKnowledgeToolFollowsTheSwitch(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(llmtest.Text("a"), llmtest.Text("b"))
	testModels.set(model)
	conv := newConversation(t, "alice")
	chat(t, "alice", conv.ID, "without", map[string]any{"use_knowledge": false})
	chat(t, "alice", conv.ID, "with", map[string]any{"use_knowledge": true})
	requests := model.Requests()
	if names := toolNames(requests[0]); contains(names, "search_knowledge") || !contains(names, "query_devices") {
		t.Fatalf("tools with knowledge off = %v", names)
	}
	if names := toolNames(requests[1]); !contains(names, "search_knowledge") {
		t.Fatalf("tools with knowledge on = %v", names)
	}
}

func TestLaterMessagesCarryTheConversation(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("c1", "query_devices", nil)),
		llmtest.Text("三台主机"),
		llmtest.Text("好的"),
	)
	testModels.set(model)
	conv := newConversation(t, "alice")
	chat(t, "alice", conv.ID, "第一问", nil)
	chat(t, "alice", conv.ID, "第二问", nil)

	messages := model.Requests()[2].Messages
	if len(messages) != 3 {
		t.Fatalf("history = %+v", messages)
	}
	if messages[0].Role != llm.RoleUser || messages[0].Text != "第一问" {
		t.Fatalf("first = %+v", messages[0])
	}
	if messages[1].Role != llm.RoleAssistant || !strings.HasPrefix(messages[1].Text, "三台主机") ||
		!strings.Contains(messages[1].Text, "query_devices：3 台主机") {
		t.Fatalf("assistant turn = %q", messages[1].Text)
	}
	if messages[2].Role != llm.RoleUser || messages[2].Text != "第二问" {
		t.Fatalf("last = %+v", messages[2])
	}
}

func TestHistoryIsBoundedAndSkipsFailedReplies(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(llmtest.Fail(errors.New("boom")), llmtest.Text("ok"))
	testModels.set(model)
	conv := newConversation(t, "alice")
	chat(t, "alice", conv.ID, "first", nil)
	chat(t, "alice", conv.ID, "second", nil)
	// The failed reply is left out, and the two user messages around it become one.
	messages := model.Requests()[1].Messages
	if len(messages) != 1 || messages[0].Role != llm.RoleUser || !strings.Contains(messages[0].Text, "first") || !strings.Contains(messages[0].Text, "second") {
		t.Fatalf("history = %+v", messages)
	}

	m := &Module{}
	var prior []Message
	for i := 0; i < 30; i++ {
		prior = append(prior, Message{Role: "user", Content: fmt.Sprintf("q%d", i), Status: statusComplete}, Message{Role: "assistant", Content: fmt.Sprintf("a%d", i), Status: statusComplete})
	}
	got, err := m.history(context.Background(), prior, "now")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != maxHistoryMessages+1 || got[0].Text != "q20" || got[len(got)-1].Text != "now" {
		t.Fatalf("bounded history has %d messages, first %q", len(got), got[0].Text)
	}
	big := strings.Repeat("x", maxHistoryBytes/2+1)
	got, err = m.history(context.Background(), []Message{
		{Role: "user", Content: "old", Status: statusComplete}, {Role: "assistant", Content: "older", Status: statusComplete},
		{Role: "user", Content: big, Status: statusComplete}, {Role: "assistant", Content: big, Status: statusComplete},
	}, "now")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("history over the byte budget has %d messages, want only the new one", len(got))
	}
}

func TestModelFailureIsRecorded(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(llmtest.Fail(errors.New("upstream down"))))
	conv := newConversation(t, "alice")
	reply := donePayload(t, chat(t, "alice", conv.ID, "hi", nil))
	if reply.Status != statusFailed || reply.Error == "" {
		t.Fatalf("reply = %+v", reply)
	}
	_, stored := detail(t, "alice", conv.ID)
	if stored[1].Status != statusFailed || stored[1].Error == "" {
		t.Fatalf("stored = %+v", stored[1])
	}
}

func TestRunThatCannotStartIsFailedWithoutDetails(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted())
	testRunner.failWith(errors.New("database is on fire"))
	conv := newConversation(t, "alice")
	reply := donePayload(t, chat(t, "alice", conv.ID, "hi", nil))
	if reply.Status != statusFailed || reply.Error != "服务器内部错误" {
		t.Fatalf("reply = %+v", reply)
	}
	_, stored := detail(t, "alice", conv.ID)
	if stored[1].Status != statusFailed || strings.Contains(stored[1].Error, "fire") {
		t.Fatalf("stored = %+v", stored[1])
	}
}

func TestLimitIsExplained(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewFunc(func(int, llm.Request) llmtest.Step {
		return llmtest.Tools(llmtest.Call("", "query_devices", nil))
	}))
	conv := newConversation(t, "alice")
	reply := donePayload(t, chat(t, "alice", conv.ID, "dig forever", nil))
	if reply.Status != statusLimit || reply.Notice == "" {
		t.Fatalf("reply = %+v", reply)
	}
	_, stored := detail(t, "alice", conv.ID)
	if stored[1].Status != statusLimit || stored[1].Notice == "" {
		t.Fatalf("stored = %+v", stored[1])
	}
}

// waitFor polls until the message has left the streaming state.
func waitSettled(t *testing.T, conv int64) Message {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var m Message
		row := testPool.QueryRow(context.Background(), `SELECT `+messageColumns+` FROM assistant_messages
			WHERE conversation_id = $1 AND role = 'assistant' ORDER BY id DESC LIMIT 1`, conv)
		m, err := scanMessage(row)
		if err == nil && m.Status != statusStreaming {
			return m
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("reply never left the streaming state")
	return Message{}
}

func TestDisconnectStopsTheReplyAndKeepsTheText(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(func() llmtest.Step {
		step := llmtest.Hang()
		step.Chunks = []string{"已经写出的部分"}
		return step
	}()))
	conv := newConversation(t, "alice")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	response, reader := open(ctx, t, "alice", conv.ID, map[string]any{"content": "hi"})
	defer response.Body.Close()
	for {
		e, ok := reader.next()
		if !ok {
			t.Fatal("stream ended before any text")
		}
		if e.Name == "text" {
			break
		}
	}
	cancel()
	got := waitSettled(t, conv.ID)
	if got.Status != statusStopped || got.Content != "已经写出的部分" || got.RunID == nil {
		t.Fatalf("stopped reply = %+v", got)
	}
}

func TestOneReplyAtATime(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(llmtest.Hang()))
	conv := newConversation(t, "alice")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	response, reader := open(ctx, t, "alice", conv.ID, map[string]any{"content": "first"})
	defer response.Body.Close()
	if e, ok := reader.next(); !ok || e.Name != "start" {
		t.Fatalf("first event = %+v", e)
	}
	status, raw := api(t, "alice", "POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/messages", conv.ID), map[string]any{"content": "second"})
	if status != http.StatusConflict || decode[map[string]string](t, raw)["code"] != "busy" {
		t.Fatalf("second send: %d %s", status, raw)
	}
	cancel()
	waitSettled(t, conv.ID)
}

func TestReplyLeftStreamingByADeadProcessIsStopped(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(llmtest.Text("fine")))
	conv := newConversation(t, "alice")
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `INSERT INTO assistant_messages (conversation_id, role, content) VALUES ($1, 'user', 'old')`, conv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO assistant_messages (conversation_id, role, status, created_at)
		VALUES ($1, 'assistant', 'streaming', now() - interval '20 minutes')`, conv.ID); err != nil {
		t.Fatal(err)
	}
	_, messages := detail(t, "alice", conv.ID)
	if messages[1].Status != statusStopped {
		t.Fatalf("stale reply shows as %s", messages[1].Status)
	}
	// A recent one still blocks, and a stale one does not block sending.
	if _, err := testPool.Exec(ctx, `UPDATE assistant_messages SET status = 'streaming' WHERE id = $1`, messages[1].ID); err != nil {
		t.Fatal(err)
	}
	if reply := donePayload(t, chat(t, "alice", conv.ID, "again", nil)); reply.Status != statusComplete {
		t.Fatalf("reply = %+v", reply)
	}
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM assistant_messages WHERE id = $1`, messages[1].ID).Scan(&status); err != nil || status != statusStopped {
		t.Fatalf("stale reply stored as %q (%v)", status, err)
	}
}

func TestTitleRenameAndValidation(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(llmtest.Text("a"), llmtest.Text("b")))
	conv := newConversation(t, "alice")
	long := strings.Repeat("字", 40)
	chat(t, "alice", conv.ID, "  "+long+"\n第二行", nil)
	c, _ := detail(t, "alice", conv.ID)
	if c.Title != strings.Repeat("字", 30) {
		t.Fatalf("title = %q", c.Title)
	}
	chat(t, "alice", conv.ID, "another", nil)
	if c, _ = detail(t, "alice", conv.ID); c.Title != strings.Repeat("字", 30) {
		t.Fatalf("title changed to %q", c.Title)
	}

	path := fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID)
	for _, bad := range []string{"", "   ", strings.Repeat("长", 101)} {
		if status, _ := api(t, "alice", "PATCH", path, map[string]string{"title": bad}); status != http.StatusBadRequest {
			t.Errorf("title %q: status %d, want 400", bad, status)
		}
	}
	status, raw := api(t, "alice", "PATCH", path, map[string]string{"title": "  新标题 "})
	if status != 200 || decode[Conversation](t, raw).Title != "新标题" {
		t.Fatalf("rename: %d %s", status, raw)
	}

	messages := path + "/messages"
	for _, content := range []string{"", "   \n", strings.Repeat("长", maxContentLength+1)} {
		if status, _ := api(t, "alice", "POST", messages, map[string]any{"content": content}); status != http.StatusBadRequest {
			t.Errorf("content of %d bytes: status %d, want 400", len(content), status)
		}
	}
}

func TestListIsNewestFirstAndLimited(t *testing.T) {
	setup(t)
	first, second := newConversation(t, "alice"), newConversation(t, "alice")
	api(t, "alice", "PATCH", fmt.Sprintf("/api/v1/assistant/conversations/%d", first.ID), map[string]string{"title": "touched"})
	status, raw := api(t, "alice", "GET", "/api/v1/assistant/conversations?limit=1", nil)
	list := decode[struct {
		Items []Conversation `json:"items"`
		Total int            `json:"total"`
	}](t, raw)
	if status != 200 || len(list.Items) != 1 || list.Items[0].ID != first.ID || list.Total != 2 {
		t.Fatalf("list = %d %s (second is %d)", status, raw, second.ID)
	}
	for _, limit := range []string{"0", "101", "x"} {
		if status, _ := api(t, "alice", "GET", "/api/v1/assistant/conversations?limit="+limit, nil); status != http.StatusBadRequest {
			t.Errorf("limit %s: status %d", limit, status)
		}
	}
}

func TestDeleteRemovesMessagesAndRuns(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(llmtest.Tools(llmtest.Call("c1", "query_devices", nil)), llmtest.Text("done")))
	conv := newConversation(t, "alice")
	reply := donePayload(t, chat(t, "alice", conv.ID, "hi", nil))
	count := func(sql string, args ...any) int {
		var n int
		if err := testPool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(`SELECT count(*) FROM agent_steps WHERE run_id = $1`, *reply.RunID) == 0 {
		t.Fatal("the run left no steps to delete")
	}
	if status, raw := api(t, "alice", "DELETE", fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID), nil); status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", status, raw)
	}
	if n := count(`SELECT count(*) FROM assistant_messages WHERE conversation_id = $1`, conv.ID); n != 0 {
		t.Fatalf("%d messages left", n)
	}
	if n := count(`SELECT count(*) FROM agent_runs WHERE id = $1`, *reply.RunID) + count(`SELECT count(*) FROM agent_steps WHERE run_id = $1`, *reply.RunID); n != 0 {
		t.Fatalf("%d run rows left", n)
	}
	if status, _ := api(t, "alice", "GET", fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID), nil); status != http.StatusNotFound {
		t.Fatalf("deleted conversation answers %d", status)
	}
}

func TestAuditRowsNeverHoldMessageText(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(llmtest.Text("ok")))
	conv := newConversation(t, "alice")
	chat(t, "alice", conv.ID, "my-private-question", nil)
	path := fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID)
	api(t, "alice", "PATCH", path, map[string]string{"title": "renamed"})
	api(t, "alice", "DELETE", path, nil)

	rows, err := testPool.Query(context.Background(), `SELECT actor, action, target FROM audit_log WHERE action LIKE 'assistant.%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var actor, action, target string
		if err := rows.Scan(&actor, &action, &target); err != nil {
			t.Fatal(err)
		}
		if actor != "alice" || !strings.HasSuffix(target, fmt.Sprint(conv.ID)) || strings.Contains(target+action, "private") {
			t.Errorf("audit row = %s %s %s", actor, action, target)
		}
		actions = append(actions, action)
	}
	want := "assistant.conversation.create assistant.message assistant.conversation.rename assistant.conversation.delete"
	if strings.Join(actions, " ") != want {
		t.Fatalf("audit actions = %v", actions)
	}
}

func TestToolListFollowsTheRole(t *testing.T) {
	setup(t)
	names := func(who string) []string {
		status, raw := api(t, who, "GET", "/api/v1/assistant/tools", nil)
		if status != 200 {
			t.Fatalf("tools: %d %s", status, raw)
		}
		out := decode[struct {
			Items []toolInfo `json:"items"`
			Total int        `json:"total"`
		}](t, raw)
		var list []string
		for _, item := range out.Items {
			list = append(list, item.Name)
		}
		if out.Total != len(list) {
			t.Fatalf("total %d for %d items", out.Total, len(list))
		}
		return list
	}
	if viewer := names("alice"); contains(viewer, "operator_only") || !contains(viewer, "query_devices") {
		t.Fatalf("viewer sees %v", viewer)
	}
	if operator := names("olivia"); !contains(operator, "operator_only") {
		t.Fatalf("operator sees %v", operator)
	}
}

func TestUnavailableToolSourceIsAnnouncedWithoutDetails(t *testing.T) {
	setup(t)
	model := llmtest.NewScripted(llmtest.Text("ok"))
	testModels.set(model)
	saved := testModule.toolbox
	testModule.toolbox = append(agent.Toolbox{failingSource{}}, saved...)
	defer func() { testModule.toolbox = saved }()
	conv := newConversation(t, "alice")
	events := chat(t, "alice", conv.ID, "hi", nil)
	var notices []string
	for _, e := range events {
		if e.Name == "notice" {
			notices = append(notices, string(e.Data))
		}
	}
	if len(notices) != 1 || !strings.Contains(notices[0], "暂时不可用") || strings.Contains(notices[0], "10.0.0.9") {
		t.Fatalf("notices = %v", notices)
	}
}

type failingSource struct{}

func (failingSource) Tools(context.Context) ([]agent.Tool, string, error) {
	return nil, "", errors.New("dial 10.0.0.9: refused")
}

func TestIdleStreamGetsPings(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(llmtest.Hang()))
	testModule.pingEvery = 50 * time.Millisecond
	defer func() { testModule.pingEvery = 15 * time.Second }()
	conv := newConversation(t, "alice")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	response, reader := open(ctx, t, "alice", conv.ID, map[string]any{"content": "hi"})
	defer response.Body.Close()
	if e, ok := reader.next(); !ok || e.Name != "start" {
		t.Fatalf("first event = %+v", e)
	}
	if response.Header.Get("Content-Type") != "text/event-stream" || response.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("headers = %v", response.Header)
	}
	go func() { time.Sleep(400 * time.Millisecond); cancel() }()
	reader.all()
	if reader.comments == 0 {
		t.Fatal("no keep-alive comment arrived on an idle stream")
	}
	waitSettled(t, conv.ID)
}

func TestMarkInterruptedFreesTheConversationAtOnce(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(llmtest.Text("fine")))
	conv := newConversation(t, "alice")
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `INSERT INTO assistant_messages (conversation_id, role, content) VALUES ($1, 'user', 'q')`, conv.ID); err != nil {
		t.Fatal(err)
	}
	// Created just now, so it is not stale: only a restart can tell that nothing produces it.
	var replyID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO assistant_messages (conversation_id, role, content, status)
		VALUES ($1, 'assistant', 'half', 'streaming') RETURNING id`, conv.ID).Scan(&replyID); err != nil {
		t.Fatal(err)
	}
	if status, raw := api(t, "alice", "POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/messages", conv.ID), map[string]any{"content": "now"}); status != http.StatusConflict {
		t.Fatalf("fresh streaming reply should block: %d %s", status, raw)
	}

	if err := testModule.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	var status, notice, content string
	if err := testPool.QueryRow(ctx, `SELECT status, notice, content FROM assistant_messages WHERE id = $1`, replyID).Scan(&status, &notice, &content); err != nil {
		t.Fatal(err)
	}
	if status != statusStopped || notice == "" || content != "half" {
		t.Fatalf("interrupted reply: %q notice %q content %q", status, notice, content)
	}
	if reply := donePayload(t, chat(t, "alice", conv.ID, "again", nil)); reply.Status != statusComplete {
		t.Fatalf("reply after restart = %+v", reply)
	}
}
