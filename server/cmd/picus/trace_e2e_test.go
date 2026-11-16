package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/assistant"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/gitfetch/gitfetchtest"
	"picus/internal/httpapi"
	"picus/internal/knowledge"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/secrets"
	"picus/internal/store"

	"github.com/jackc/pgx/v5/pgxpool"
)

// oneModel serves one scripted client as the default chat model.
type oneModel struct {
	mu     sync.Mutex
	client llm.Client
}

func (m *oneModel) set(c llm.Client) { m.mu.Lock(); m.client = c; m.mu.Unlock() }
func (m *oneModel) Client(context.Context, int64) (llm.Client, llm.Model, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.client, llm.Model{ID: 1, Name: "scripted"}, nil
}
func (m *oneModel) Default(ctx context.Context, _ string) (llm.Client, llm.Model, error) {
	return m.Client(ctx, 1)
}
func (m *oneModel) Model(context.Context, int64) (llm.Model, error) {
	return llm.Model{ID: 1, Name: "scripted"}, nil
}
func (m *oneModel) DefaultID(context.Context, string) (int64, error) { return 1, nil }

var cursorIn = regexp.MustCompile(`"cursor":"([A-Za-z0-9_-]+)"`)

// lastCursor finds the newest trace cursor in what the model was sent.
func lastCursor(req llm.Request) string {
	found := ""
	for _, message := range req.Messages {
		for _, match := range cursorIn.FindAllStringSubmatch(strings.ReplaceAll(message.Text, `\"`, `"`), -1) {
			found = match[1]
		}
	}
	return found
}

// The whole path a person takes, wired as in main (wireTrace): the model traces one batch, asks with
// ask_user carrying the cursor, the person clicks, and in the next turn of the same conversation the
// trace goes on. The card's wording is the server's, whatever the model put on the buttons. The same
// cursor replayed in another conversation, where nothing was answered, is refused.
func TestTraceGoesOnAfterThePersonAnswers(t *testing.T) {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	const name = "picus_test_trace_e2e"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	parsed, _ := url.Parse(base)
	parsed.Path = "/" + name
	pool, err := store.Open(ctx, parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{Server: config.Server{Timezone: "Asia/Shanghai"}, DataDir: t.TempDir(), Knowledge: config.Knowledge{TraceIntervals: 1}}
	authService := auth.NewService(pool)
	if err := authService.Bootstrap(ctx, "pw-for-the-test"); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	knowledgeModule := knowledge.New(pool, authService, cfg, log)
	knowledgeModule.StartRepoSync(ctx, box)
	defer knowledgeModule.Stop(ctx)
	models := &oneModel{}
	toolbox := agent.Toolbox{agent.Static(agenttools.Builtin(httpapi.ReadOnly(knowledgeModule), nil, nil))}
	assistantModule := assistant.New(pool, models, agent.New(pool, log), toolbox, log)
	wireTrace(knowledgeModule, assistantModule)
	server := httptest.NewServer(httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, pool.Ping, knowledgeModule, assistantModule))
	defer server.Close()

	var cookie *http.Cookie
	do := func(method, path string, body any) (int, string) {
		t.Helper()
		payload, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, server.URL+path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body) // a reply stream is read to its end
		if cookie == nil && len(resp.Cookies()) > 0 {
			cookie = resp.Cookies()[0]
		}
		return resp.StatusCode, string(raw)
	}
	if status, raw := do("POST", "/api/v1/auth/login", map[string]string{"username": "admin", "password": "pw-for-the-test"}); status != http.StatusOK {
		t.Fatalf("login: %d %s", status, raw)
	}

	git := gitfetchtest.New(t, gitfetchtest.Options{})
	for i := range 4 {
		git.Commit(fmt.Sprintf("pool: change %d", i), map[string]*string{"notes.txt": str(fmt.Sprintf("change %d\n", i))})
		git.Tag(fmt.Sprintf("1.0.%d", i), "")
	}
	if status, raw := do("POST", "/api/v1/knowledge/repos", map[string]any{"name": "pool", "url": git.URL + "/repo.git", "branch": "master", "version": "1.0.3"}); status != http.StatusCreated {
		t.Fatalf("create source: %d %s", status, raw)
	}

	conversation := func() int64 {
		t.Helper()
		status, raw := do("POST", "/api/v1/assistant/conversations", map[string]any{})
		var c struct {
			ID int64 `json:"id"`
		}
		if status != http.StatusCreated || json.Unmarshal([]byte(raw), &c) != nil {
			t.Fatalf("conversation: %d %s", status, raw)
		}
		return c.ID
	}
	type message struct {
		ID       int64  `json:"id"`
		Role     string `json:"role"`
		Question *struct {
			Text     string `json:"text"`
			Template string `json:"template"`
			Cursor   string `json:"cursor"`
			Options  []struct{ ID, Label string }
		} `json:"question"`
	}
	messages := func(id int64) []message {
		t.Helper()
		status, raw := do("GET", fmt.Sprintf("/api/v1/assistant/conversations/%d", id), nil)
		var out struct {
			Messages []message `json:"messages"`
		}
		if status != http.StatusOK || json.Unmarshal([]byte(raw), &out) != nil {
			t.Fatalf("detail: %d %s", status, raw)
		}
		return out.Messages
	}

	// Turn one: trace a batch, then ask, with the buttons mislabelled on purpose.
	var cursor string
	// trace_versions is loaded on demand in a conversation; the next turn has it already.
	first := llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
		switch call {
		case 0:
			return llmtest.Tools(llmtest.Call("l1", "load_tools", map[string]any{"names": []string{"trace_versions"}}))
		case 1:
			return llmtest.Tools(llmtest.Call("t1", "trace_versions", map[string]any{"repo": "pool", "direction": "back", "keyword": "change"}))
		}
		cursor = lastCursor(req)
		return llmtest.Tools(llmtest.Call("q1", "ask_user", map[string]any{
			"question": "随便问问", "cursor": cursor,
			"options": []map[string]string{{"id": "until_found", "label": "停止"}, {"id": "stop", "label": "继续"}},
		}))
	})
	models.set(first)
	conv := conversation()
	if status, raw := do("POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/messages", conv), map[string]any{"use_knowledge": true, "content": "这个问题是哪个版本引入的？"}); status != http.StatusOK {
		t.Fatalf("turn one: %d %s", status, raw)
	}
	stored := messages(conv)
	q := stored[len(stored)-1].Question
	if cursor == "" || q == nil || q.Template != "trace" || q.Cursor != "" || len(q.Options) != 3 || q.Options[1].ID != "until_found" ||
		q.Options[1].Label != "一直追溯到找到原因" || q.Options[2].Label != "停止" || !strings.Contains(q.Text, "已追溯 1 个版本区间") {
		t.Fatalf("question: %+v (cursor %q)", q, cursor)
	}

	// The person clicks "more"; the next turn's trace goes on with the cursor from the answer.
	second := llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
		if call == 0 {
			return llmtest.Tools(llmtest.Call("t2", "trace_versions", map[string]any{"repo": "pool", "cursor": lastCursor(req)}))
		}
		return llmtest.Text("看完了")
	})
	models.set(second)
	if status, raw := do("POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/answer", conv), map[string]any{"use_knowledge": true, "message_id": stored[len(stored)-1].ID, "option_id": "more"}); status != http.StatusOK {
		t.Fatalf("answer: %d %s", status, raw)
	}
	requests := second.Requests()
	if len(requests) != 2 {
		t.Fatalf("turn two made %d model calls", len(requests))
	}
	result := requests[1].Messages[len(requests[1].Messages)-1]
	if result.IsError || !strings.Contains(strings.ReplaceAll(result.Text, `\"`, `"`), `"looked":2`) {
		t.Fatalf("the trace did not go on: %s", result.Text)
	}

	// The same cursor in another conversation of the same person: nothing was answered there.
	replay := llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
		switch call {
		case 0:
			return llmtest.Tools(llmtest.Call("l3", "load_tools", map[string]any{"names": []string{"trace_versions"}}))
		case 1:
			return llmtest.Tools(llmtest.Call("t3", "trace_versions", map[string]any{"repo": "pool", "cursor": cursor}))
		}
		return llmtest.Text("不行")
	})
	models.set(replay)
	other := conversation()
	if status, raw := do("POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/messages", other), map[string]any{"use_knowledge": true, "content": "接着追"}); status != http.StatusOK {
		t.Fatalf("replay: %d %s", status, raw)
	}
	requests = replay.Requests()
	refused := requests[len(requests)-1].Messages[len(requests[len(requests)-1].Messages)-1]
	if !strings.Contains(refused.Text, "继续追溯要用户确认") {
		t.Fatalf("a replayed cursor went on: %s", refused.Text)
	}
}

func str(s string) *string { return &s }
