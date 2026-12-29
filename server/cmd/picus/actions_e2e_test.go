package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/assistant"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/testdb"
)

var testDatabase = testdb.NewTemplate("cmd_picus")

func TestMain(m *testing.M) { os.Exit(testDatabase.Run(m)) }

// oneHost is a single online device, 3, whose Edge answers every action with result.
type oneHost struct{ result edgeproto.ActionResult }

func (h oneHost) Devices(context.Context) ([]devices.Device, error) {
	return []devices.Device{{ID: 3, Name: "app-01", Status: "online"}}, nil
}

func (h oneHost) Call(_ context.Context, deviceID int64, method string, _ any) (json.RawMessage, error) {
	if deviceID != 3 || method != edgeproto.MethodActionRun {
		return nil, fmt.Errorf("unexpected call %d %s", deviceID, method)
	}
	return json.Marshal(h.result)
}

type noIncidents struct{}

func (noIncidents) Incident(context.Context, int64) (incidents.Incident, error) {
	return incidents.Incident{}, incidents.ErrNotFound
}

func (noIncidents) OnHost(context.Context, string, time.Time) ([]incidents.Incident, error) {
	return nil, nil
}

// actionsWorld is a server wired as in main for conversations that propose actions: the assistant
// with propose_action and get_action_status (conversationActionTools), results told back to the
// conversation (wireActionResults), the approvals API, and a job queue that runs approved requests.
type actionsWorld struct {
	t       *testing.T
	pool    *pgxpool.Pool
	auth    *auth.Service
	actions *actions.Module
	models  *oneModel
	server  *httptest.Server
	cookie  *http.Cookie
}

func newActionsWorld(t *testing.T, result edgeproto.ActionResult) *actionsWorld {
	t.Helper()
	ctx := context.Background()
	pool := testDatabase.Pool(t)

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authService := auth.NewService(pool)
	if err := authService.Bootstrap(ctx, "pw-for-the-test"); err != nil {
		t.Fatal(err)
	}
	queue := jobs.New(pool, log)
	actionsModule := actions.New(pool, queue, oneHost{result: result}, noIncidents{}, log)
	models := newOneModel(t, pool)
	assistantModule := assistant.New(pool, models, agent.New(pool, log), agent.Toolbox{}, log)
	assistantModule.SetActionProposals(func(_ context.Context, conversationID int64, user auth.User, _ string) []agent.Tool {
		return conversationActionTools(actionsModule, actions.Origin{Kind: actions.OriginConversation, ID: conversationID,
			OnBehalfOf: user.Username, OnBehalfOfID: user.ID, DelegationEpoch: user.DelegationEpoch})
	})
	wireActionResults(actionsModule, assistantModule, log)
	if err := queue.Start(context.WithoutCancel(ctx)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = queue.Stop(stopCtx)
	})
	cfg := config.Config{Server: config.Server{Timezone: "Asia/Shanghai"}}
	server := httptest.NewServer(httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, pool.Ping, assistantModule, actionsModule))
	t.Cleanup(server.Close)

	w := &actionsWorld{t: t, pool: pool, auth: authService, actions: actionsModule, models: models, server: server}
	if status, raw := w.do("POST", "/api/v1/auth/login", map[string]string{"username": "admin", "password": "pw-for-the-test"}); status != http.StatusOK {
		t.Fatalf("login: %d %s", status, raw)
	}
	return w
}

func (w *actionsWorld) do(method, path string, body any) (int, string) {
	w.t.Helper()
	var reader io.Reader
	if body != nil {
		payload, _ := json.Marshal(body)
		reader = bytes.NewReader(payload)
	}
	req, _ := http.NewRequest(method, w.server.URL+path, reader)
	req.Header.Set("Content-Type", "application/json")
	if w.cookie != nil {
		req.AddCookie(w.cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body) // a reply stream is read to its end
	if w.cookie == nil && len(resp.Cookies()) > 0 {
		w.cookie = resp.Cookies()[0]
	}
	return resp.StatusCode, string(raw)
}

func (w *actionsWorld) conversation() int64 {
	w.t.Helper()
	status, raw := w.do("POST", "/api/v1/assistant/conversations", map[string]any{})
	var c struct {
		ID int64 `json:"id"`
	}
	if status != http.StatusCreated || json.Unmarshal([]byte(raw), &c) != nil {
		w.t.Fatalf("conversation: %d %s", status, raw)
	}
	return c.ID
}

// say sends a message as admin and answers it with model; the reply is complete when it returns.
func (w *actionsWorld) say(conv int64, content string, model *llmtest.Scripted) {
	w.t.Helper()
	w.models.set(model)
	if status, raw := w.do("POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/messages", conv), map[string]any{"content": content}); status != http.StatusOK {
		w.t.Fatalf("message: %d %s", status, raw)
	}
}

// toolReply is the result the model got for the call with id in req.
func toolReply(t *testing.T, req llm.Request, id string) llm.Message {
	t.Helper()
	for _, m := range req.Messages {
		if m.Role == llm.RoleTool && m.ToolCallID == id {
			return m
		}
	}
	t.Fatalf("no result for %s in %+v", id, req.Messages)
	return llm.Message{}
}

func toolSpec(req llm.Request, name string) (llm.ToolSpec, bool) {
	for _, spec := range req.Tools {
		if spec.Name == name {
			return spec, true
		}
	}
	return llm.ToolSpec{}, false
}

// proposeThenSay loads propose_action, calls it with args, then answers in text.
func proposeThenSay(args map[string]any) *llmtest.Scripted {
	return llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("l1", "load_tools", map[string]any{"names": []string{"propose_action"}})),
		llmtest.Tools(llmtest.Call("p1", "propose_action", args)),
		llmtest.Text("已提出待审批的清理动作。"),
	)
}

var cleanupArgs = map[string]any{"action": "files.cleanup", "device_id": 3, "reason": "用户要求清理 /data/archive 下 7 天前的旧文件：目录快满了",
	"params": map[string]string{"dir": "/data/archive", "older_than_days": "7"}}

// A person asks, in the first message, to clean up a directory. With the tool at hand the model is
// told (the rules, the brief, the description) that this is how it acts and that a clear request is
// filed, not asked back; the scripted model only shows the path works, not that a real one follows
// it. Alone on the platform, the person is told that nobody can approve what was filed, and the
// approvals page lists it as waiting for someone else.
func TestAConversationProposesWhatItIsAskedForAndSaysWhoCanApprove(t *testing.T) {
	w := newActionsWorld(t, edgeproto.ActionResult{})
	conv := w.conversation()
	model := proposeThenSay(cleanupArgs)
	w.say(conv, "app-01 上 /data/archive 快满了，帮我清理 7 天前的旧文件", model)

	requests := model.Requests()
	if len(requests) != 3 {
		t.Fatalf("%d model calls", len(requests))
	}
	system := requests[0].System
	for _, want := range []string{"优先用它提出，不要只给手工命令", "不要说自己只能查询", "只在缺少必需参数时才问", "- propose_action：用户要求处置"} {
		if !strings.Contains(system, want) {
			t.Errorf("the system prompt lacks %q", want)
		}
	}
	if strings.Contains(system, "你只能读取数据") {
		t.Error("the system prompt still says the model can only read")
	}
	spec, ok := toolSpec(requests[1], "propose_action")
	if !ok || !strings.Contains(spec.Description, "不要说自己没有这个能力") || !strings.Contains(spec.Description, "不要先用 ask_user 反问") {
		t.Fatalf("propose_action once loaded: %v %q", ok, spec.Description)
	}
	if ask, ok := toolSpec(requests[0], "ask_user"); !ok || !strings.Contains(ask.Description, "不要用它确认") {
		t.Errorf("ask_user: %v %q", ok, ask.Description)
	}
	filed := toolReply(t, requests[2], "p1")
	if filed.IsError || !strings.Contains(filed.Text, `"approver_available":false`) || !strings.Contains(filed.Text, "当前没有可用的审批人") {
		t.Fatalf("the model was not told nobody can approve: %s", filed.Text)
	}

	status, raw := w.do("GET", "/api/v1/approvals", nil)
	var todo struct {
		Total        int `json:"total"`
		WaitingCount int `json:"waiting_count"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(raw), &todo) != nil || todo.Total != 0 || todo.WaitingCount != 1 {
		t.Fatalf("approvals: %d %s", status, raw)
	}
	status, raw = w.do("GET", "/api/v1/approvals?scope=waiting", nil)
	var waiting struct {
		Items []actions.Request `json:"items"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(raw), &waiting) != nil || len(waiting.Items) != 1 || !waiting.Items[0].NoApprover ||
		waiting.Items[0].Action != "files.cleanup" || waiting.Items[0].Params["dir"] != "/data/archive" {
		t.Fatalf("waiting: %d %s", status, raw)
	}
}

// A reason past the limit does not lose the proposal: the request is filed with the reason shortened
// and the whole of it kept, and the call is a success the model is told about.
func TestALongReasonStillFilesTheProposal(t *testing.T) {
	w := newActionsWorld(t, edgeproto.ActionResult{})
	conv := w.conversation()
	long := strings.Repeat("过去一小时磁盘使用率从 80% 升到 95%，增长来自归档目录。", 30)
	args := map[string]any{"action": "files.cleanup", "device_id": 3, "reason": long,
		"params": map[string]string{"dir": "/data/archive", "older_than_days": "7"}}
	model := proposeThenSay(args)
	w.say(conv, "清理 app-01 上 /data/archive 里 7 天前的文件", model)

	filed := toolReply(t, model.Requests()[2], "p1")
	if filed.IsError || !strings.Contains(filed.Text, `"reason_shortened":true`) || !strings.Contains(filed.Text, `"request_id":1`) {
		t.Fatalf("the long reason: %s", filed.Text)
	}
	req, err := w.actions.Request(context.Background(), 1)
	if n := len([]rune(req.Reason)); err != nil || n > actions.MaxReason || n < actions.MaxReason-2 || !strings.HasSuffix(req.Reason, "…") || req.ReasonFull != long {
		t.Fatalf("request %d characters, full %d: %v", len([]rune(req.Reason)), len([]rune(req.ReasonFull)), err)
	}
}

// An action that fails on the host is told back to the conversation; asked how it went, the model
// reads the failure, its reason and the exit code with get_action_status.
func TestAFailedActionIsToldAndCanBeLookedUp(t *testing.T) {
	w := newActionsWorld(t, edgeproto.ActionResult{ExitCode: 1, Output: "$ find /data/archive -mtime +7 -delete\nfind: cannot delete '/data/archive/locked': Permission denied\n"})
	ctx := context.Background()
	users, err := w.auth.Users(ctx)
	if err != nil || len(users) != 1 {
		t.Fatalf("users %+v %v", users, err)
	}
	const initial = "temporary-for-the-test"
	olivia, err := w.auth.CreateUser(ctx, users[0].User, "olivia", "Olivia", "operator", initial)
	if err != nil {
		t.Fatal(err)
	}
	conv := w.conversation()
	w.say(conv, "app-01 上 /data/archive 快满了，帮我清理 7 天前的旧文件", proposeThenSay(cleanupArgs))
	// A new operator cannot approve until the first-login password change.
	token, approver, err := w.auth.Login(ctx, olivia.Username, initial, "")
	if err != nil || !approver.MustChangePassword {
		t.Fatalf("first login: must change password=%t, err=%v", approver.MustChangePassword, err)
	}
	var refusal *actions.Error
	if _, err := w.actions.Decide(ctx, 1, approver, true, ""); !errors.As(err, &refusal) || refusal.Status != http.StatusForbidden || refusal.Code != "forbidden" {
		t.Fatalf("approval before first password change: %v", err)
	}
	if request, err := w.actions.Request(ctx, 1); err != nil || request.Status != actions.StatusPending || request.DecidedAt != nil {
		t.Fatalf("refused decision changed the request: status=%s, err=%v", request.Status, err)
	}
	if err := w.auth.ChangePassword(ctx, approver, token, initial, "chosen-for-the-test"); err != nil {
		t.Fatal(err)
	}
	approver, err = w.auth.UserByToken(ctx, token)
	if err != nil || approver.MustChangePassword {
		t.Fatalf("after first password change: must change password=%t, err=%v", approver.MustChangePassword, err)
	}
	if _, err := w.actions.Decide(ctx, 1, approver, true, ""); err != nil {
		t.Fatal(err)
	}
	// The queue runs it; the result reaches the conversation as a notice.
	var notice string
	for deadline := time.Now().Add(30 * time.Second); notice == "" && time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		status, raw := w.do("GET", fmt.Sprintf("/api/v1/assistant/conversations/%d", conv), nil)
		var detail struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if status != http.StatusOK || json.Unmarshal([]byte(raw), &detail) != nil {
			t.Fatalf("detail: %d %s", status, raw)
		}
		for _, m := range detail.Messages {
			if strings.HasPrefix(m.Content, actions.NoticePrefix) {
				notice = m.Content
			}
		}
	}
	for _, want := range []string{"动作 #1", "执行失败", "命令以非零退出码结束", "退出码 1", "审批人：Olivia", actions.OutputHint} {
		if !strings.Contains(notice, want) {
			t.Fatalf("the notice lacks %q: %q", want, notice)
		}
	}
	// Output stays out of the conversation's history; get_action_status reads it below.
	if strings.Contains(notice, "Permission denied") {
		t.Fatalf("the notice carries the output: %q", notice)
	}

	ask := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("l2", "load_tools", map[string]any{"names": []string{"get_action_status"}})),
		llmtest.Tools(llmtest.Call("s1", "get_action_status", map[string]any{"action_id": 1})),
		llmtest.Text("清理失败了：退出码 1，有文件没有权限删除。"),
	)
	w.say(conv, "执行得怎么样", ask)
	requests := ask.Requests()
	if len(requests) != 3 {
		t.Fatalf("%d model calls", len(requests))
	}
	var history strings.Builder
	for _, m := range requests[0].Messages {
		history.WriteString(m.Text)
	}
	if !strings.Contains(history.String(), notice) {
		t.Fatalf("the notice did not reach the model: %s", history.String())
	}
	status := toolReply(t, requests[2], "s1")
	for _, want := range []string{`"status":"failed"`, `"exit_code":1`, "命令以非零退出码结束", `"error_code":"exit_nonzero"`, "Permission denied"} {
		if status.IsError || !strings.Contains(status.Text, want) {
			t.Fatalf("get_action_status lacks %q: %s", want, status.Text)
		}
	}
}
