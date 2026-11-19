package feedback

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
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
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/assistant"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/knowledge"
	"picus/internal/sitenotes"
	"picus/internal/store"
)

// The knowledge module parses what it stores in a child process running this binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == knowledge.ParseWorkerCommand {
		os.Exit(knowledge.RunParseWorker(os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

// reports reads reports the way investigate.Module does, with the incident features fixed here
// instead of read through the incidents API.
type reports struct {
	pool     *pgxpool.Pool
	incident incidents.Incident
	failing  bool // the incident cannot be read
}

func (r *reports) HasReport(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM investigation_reports WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

func (r *reports) CorrectionCase(ctx context.Context, id int64, correction, by string) (knowledge.InvestigationCase, bool, error) {
	if r.failing {
		return knowledge.InvestigationCase{}, false, errors.New("incident unreadable")
	}
	rep := investigate.Report{ID: id, Status: investigate.StatusRejected, ReviewNote: correction, ReviewedByName: by}
	if err := r.pool.QueryRow(ctx, `SELECT incident_id, root_cause, object FROM investigation_reports WHERE id = $1`, id).
		Scan(&rep.IncidentID, &rep.RootCause, &rep.Object); err != nil {
		return knowledge.InvestigationCase{}, false, err
	}
	if rep.RootCause == "" {
		return knowledge.InvestigationCase{}, false, nil
	}
	title, markdown := investigate.CaseMarkdown(rep, r.incident, time.UTC)
	return knowledge.InvestigationCase{ReportID: id, IncidentID: rep.IncidentID, Rejected: true, Title: title, Markdown: markdown}, true, nil
}

// incidentsOf serves the incident a similar_incidents call asks about.
type incidentsOf map[string]map[string]any

func (in incidentsOf) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/incidents/{id}", "viewer", func(w http.ResponseWriter, req *http.Request, _ auth.User) {
		inc, ok := in[req.PathValue("id")]
		if !ok {
			httpapi.WriteError(w, http.StatusNotFound, "事件不存在")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"incident": inc, "timeline": []any{}})
	})
}

type env struct {
	t        *testing.T
	pool     *pgxpool.Pool
	handler  http.Handler
	cookies  map[string]*http.Cookie
	users    map[string]int64
	notes    *sitenotes.Module
	similar  agent.Tool
	reports  *reports
	incident incidents.Incident
}

func newEnv(t *testing.T) *env {
	t.Helper()
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	// A database of its own, made afresh for each test: the counts below start at zero.
	server, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	const name = "picus_test_feedback"
	for _, statement := range []string{"DROP DATABASE IF EXISTS " + name + " WITH (FORCE)", "CREATE DATABASE " + name} {
		if _, err := server.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	server.Close()
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	pool, err := store.Open(ctx, parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	password := hex.EncodeToString(buf)
	authService := auth.NewService(pool)
	if err := authService.Bootstrap(ctx, password); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for user, role := range map[string]string{"owner": "viewer", "viewer": "viewer", "operator": "operator"} {
		if _, err := pool.Exec(ctx, `INSERT INTO users (username, display_name, password_hash, role) VALUES ($1, $1 || ' 名', $2, $3)`, user, string(hash), role); err != nil {
			t.Fatal(err)
		}
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{Server: config.Server{SiteName: "测试站点", Timezone: "UTC"}, DataDir: t.TempDir()}
	e := &env{t: t, pool: pool, cookies: map[string]*http.Cookie{}, users: map[string]int64{}}
	e.incident = incidents.Incident{Title: "orders-worker 队列积压", Service: "orders-worker",
		Labels: map[string]string{"alertname": "QueueBacklogHigh", "service": "orders-worker"}, StartedAt: time.Now()}
	e.reports = &reports{pool: pool, incident: e.incident}
	knowledgeModule := knowledge.New(pool, authService, cfg, log)
	e.notes = sitenotes.New(pool, log)
	conversations := assistant.New(pool, nil, nil, nil, log)
	module := New(pool, Deps{
		Conversations: conversations,
		Reports:       e.reports,
		Cases:         knowledgeModule,
		Notes:         e.notes,
	}, log)
	e.handler = httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, pool.Ping, module, e.notes, conversations)

	api := httpapi.ReadOnly(knowledgeModule, incidentsOf{"9999": {"id": 9999, "title": "orders-worker 队列积压", "service": "orders-worker",
		"labels":     map[string]string{"alertname": "QueueBacklogHigh", "service": "orders-worker"},
		"started_at": time.Now().Format(time.RFC3339), "last_seen_at": time.Now().Format(time.RFC3339)}})
	for _, tool := range agenttools.Builtin(api, nil, nil) {
		if tool.Name == agenttools.SimilarIncidentsName {
			e.similar = tool
		}
	}

	for _, user := range []string{"admin", "owner", "viewer", "operator"} {
		var id int64
		if err := pool.QueryRow(ctx, `SELECT id FROM users WHERE username = $1`, user).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.users[user] = id
		body, _ := json.Marshal(map[string]string{"username": user, "password": password})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login %s: %d %s", user, rec.Code, rec.Body)
		}
		e.cookies[user] = rec.Result().Cookies()[0]
	}
	return e
}

// do sends a request as user ("" for no session) and returns the status and body.
func (e *env) do(user, method, path string, body any) (int, string) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		req.AddCookie(e.cookies[user])
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// conversation makes a conversation of user with a question and a reply, and returns their ids.
func (e *env) conversation(user string) (conversation, question, reply int64) {
	e.t.Helper()
	ctx := context.Background()
	if err := e.pool.QueryRow(ctx, `INSERT INTO assistant_conversations (user_id) VALUES ($1) RETURNING id`, e.users[user]).Scan(&conversation); err != nil {
		e.t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO assistant_messages (conversation_id, role, content) VALUES ($1, 'user', '队列为什么积压') RETURNING id`, conversation).Scan(&question); err != nil {
		e.t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO assistant_messages (conversation_id, role, content, model_name) VALUES ($1, 'assistant', '可能是磁盘满了', 'm') RETURNING id`, conversation).Scan(&reply); err != nil {
		e.t.Fatal(err)
	}
	return conversation, question, reply
}

func decode[T any](t *testing.T, body string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("not JSON: %v: %s", err, body)
	}
	return v
}

// Feedback on a reply: only the conversation's owner gives it, once (giving it again replaces it);
// a correction becomes a site note candidate an administrator merges or dismisses, and taking the
// feedback back withdraws the candidate nobody has handled.
func TestReplyFeedback(t *testing.T) {
	e := newEnv(t)
	conv, question, reply := e.conversation("owner")
	adminConv, _, adminReply := e.conversation("admin")
	path := fmt.Sprintf("/api/v1/feedback/messages/%d", reply)
	pending := func() int { return e.count(`SELECT count(*) FROM site_note_candidates WHERE status = 'pending'`) }

	if status, _ := e.do("", http.MethodPut, path, map[string]any{"useful": true}); status != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", status)
	}
	if status, body := e.do("owner", http.MethodPut, path, map[string]any{"useful": true}); status != http.StatusOK || !decode[Feedback](t, body).Useful {
		t.Fatalf("useful: %d %s", status, body)
	}
	// Someone else's conversation does not exist for them, an administrator's view included.
	for _, c := range []struct{ user, method, path string }{
		{"admin", http.MethodPut, path},
		{"admin", http.MethodDelete, path},
		{"admin", http.MethodGet, fmt.Sprintf("/api/v1/feedback/conversations/%d", conv)},
		{"owner", http.MethodPut, fmt.Sprintf("/api/v1/feedback/messages/%d", adminReply)},
		{"owner", http.MethodGet, fmt.Sprintf("/api/v1/feedback/conversations/%d", adminConv)},
		{"owner", http.MethodPut, fmt.Sprintf("/api/v1/feedback/messages/%d", question)}, // a person's message is no reply
		{"owner", http.MethodPut, "/api/v1/feedback/messages/987654"},
	} {
		if status, body := e.do(c.user, c.method, c.path, map[string]any{"useful": false}); status != http.StatusNotFound {
			t.Fatalf("%s %s %s: %d %s", c.user, c.method, c.path, status, body)
		}
	}
	if status, body := e.do("owner", http.MethodPut, path, map[string]any{"useful": false, "correction": strings.Repeat("长", MaxCorrectionRunes+1)}); status != http.StatusBadRequest || !strings.Contains(body, "feedback.correction_too_long") {
		t.Fatalf("too long: %d %s", status, body)
	}
	if status, _ := e.do("owner", http.MethodPut, path, map[string]any{"correction": "x"}); status != http.StatusBadRequest {
		t.Fatalf("no rating: %d", status)
	}

	// Not useful, with a correction: it replaces the earlier feedback and proposes a site note.
	correction := "orders-worker 积压时先看下游 stock-api 的限流，不是磁盘"
	status, body := e.do("owner", http.MethodPut, path, map[string]any{"useful": false, "correction": " " + correction + "\r\n"})
	if f := decode[Feedback](t, body); status != http.StatusOK || f.Useful || f.Correction != correction || f.MessageID == nil || *f.MessageID != reply {
		t.Fatalf("not useful: %d %s", status, body)
	}
	if n := e.count(`SELECT count(*) FROM ai_feedback`); n != 1 {
		t.Fatalf("feedback rows: %d", n)
	}
	status, body = e.do("owner", http.MethodGet, fmt.Sprintf("/api/v1/feedback/conversations/%d", conv), nil)
	if items := decode[struct{ Items []Feedback }](t, body).Items; status != http.StatusOK || len(items) != 1 || items[0].Correction != correction {
		t.Fatalf("list: %d %s", status, body)
	}
	// The candidates come from private conversations: only administrators see them.
	for _, user := range []string{"viewer", "operator", "owner"} {
		if status, _ := e.do(user, http.MethodGet, "/api/v1/site-notes/candidates", nil); status != http.StatusForbidden {
			t.Fatalf("%s lists candidates: %d", user, status)
		}
	}
	status, body = e.do("admin", http.MethodGet, "/api/v1/site-notes/candidates", nil)
	list := decode[struct {
		Items []sitenotes.Candidate
		Total int
	}](t, body)
	if c := list.Items; status != http.StatusOK || list.Total != 1 || len(c) != 1 || c[0].Content != correction || c[0].CreatedBy != "owner" || c[0].CreatedByName != "owner 名" {
		t.Fatalf("candidates: %d %s", status, body)
	}
	// The same feedback again proposes nothing more.
	e.do("owner", http.MethodPut, path, map[string]any{"useful": false, "correction": correction})
	if n := pending(); n != 1 {
		t.Fatalf("pending after the same again: %d", n)
	}
	// Taking it back withdraws the candidate; there is nothing to take back twice.
	if status, body := e.do("owner", http.MethodDelete, path, nil); status != http.StatusNoContent {
		t.Fatalf("take back: %d %s", status, body)
	}
	if n := pending(); n != 0 || e.count(`SELECT count(*) FROM ai_feedback`) != 0 {
		t.Fatalf("after take back: %d pending", n)
	}
	if status, body := e.do("owner", http.MethodDelete, path, nil); status != http.StatusNotFound || !strings.Contains(body, "feedback.not_found") {
		t.Fatalf("take back twice: %d %s", status, body)
	}
	// Changing it to useful withdraws the candidate too.
	e.do("owner", http.MethodPut, path, map[string]any{"useful": false, "correction": correction})
	e.do("owner", http.MethodPut, path, map[string]any{"useful": true})
	if n := pending(); n != 0 {
		t.Fatalf("pending after useful: %d", n)
	}

	// An administrator merges a candidate: it goes at the end of the notes, and stays merged when its
	// feedback is taken back.
	ctx := context.Background()
	if _, err := e.notes.Save(ctx, auth.User{Username: "admin"}, "夜间批处理会让 db-main 的 CPU 到 90%"); err != nil {
		t.Fatal(err)
	}
	e.do("owner", http.MethodPut, path, map[string]any{"useful": false, "correction": correction})
	id := decode[struct{ Items []sitenotes.Candidate }](t, func() string { _, b := e.do("admin", http.MethodGet, "/api/v1/site-notes/candidates", nil); return b }()).Items[0].ID
	merge := fmt.Sprintf("/api/v1/site-notes/candidates/%d/merge", id)
	if status, _ := e.do("operator", http.MethodPost, merge, nil); status != http.StatusForbidden {
		t.Fatalf("operator merge: %d", status)
	}
	status, body = e.do("admin", http.MethodPost, merge, nil)
	if n := decode[sitenotes.Notes](t, body); status != http.StatusOK || n.Content != "夜间批处理会让 db-main 的 CPU 到 90%\n- "+correction {
		t.Fatalf("merge: %d %s", status, body)
	}
	if status, body := e.do("admin", http.MethodPost, merge, nil); status != http.StatusConflict || !strings.Contains(body, "investigate.candidate_handled") {
		t.Fatalf("merge twice: %d %s", status, body)
	}
	e.do("owner", http.MethodDelete, path, nil)
	if n := e.count(`SELECT count(*) FROM site_note_candidates WHERE id = $1 AND status = 'merged' AND handled_by = 'admin' AND feedback_id IS NULL`, id); n != 1 {
		t.Fatal("the merged candidate went with its feedback")
	}

	// A merge that would make the notes too long changes nothing; the candidate can still be dismissed.
	if _, err := e.notes.Save(ctx, auth.User{Username: "admin"}, strings.Repeat("a", sitenotes.MaxBytes-10)); err != nil {
		t.Fatal(err)
	}
	e.do("owner", http.MethodPut, path, map[string]any{"useful": false, "correction": correction})
	id = decode[struct{ Items []sitenotes.Candidate }](t, func() string { _, b := e.do("admin", http.MethodGet, "/api/v1/site-notes/candidates", nil); return b }()).Items[0].ID
	status, body = e.do("admin", http.MethodPost, fmt.Sprintf("/api/v1/site-notes/candidates/%d/merge", id), nil)
	if status != http.StatusBadRequest || !strings.Contains(body, "investigate.candidate_too_long") {
		t.Fatalf("too long: %d %s", status, body)
	}
	if n, _ := e.notes.Load(ctx); len(n.Content) != sitenotes.MaxBytes-10 || pending() != 1 {
		t.Fatalf("too long changed something: %d bytes, %d pending", len(n.Content), pending())
	}
	if status, _ := e.do("admin", http.MethodPost, fmt.Sprintf("/api/v1/site-notes/candidates/%d/dismiss", id), nil); status != http.StatusNoContent || pending() != 0 {
		t.Fatalf("dismiss: %d", status)
	}
	if status, _ := e.do("admin", http.MethodPost, "/api/v1/site-notes/candidates/987654/dismiss", nil); status != http.StatusNotFound {
		t.Fatalf("dismiss missing: %d", status)
	}

	for action, want := range map[string]int{"feedback.give": 7, "feedback.withdraw": 2, "site_notes.candidate.merge": 1, "site_notes.candidate.dismiss": 1} {
		if n := e.count(`SELECT count(*) FROM audit_log WHERE action = $1`, action); n != want {
			t.Errorf("audit %s: %d, want %d", action, n, want)
		}
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'feedback.give' AND actor = 'owner' AND target = $1`, fmt.Sprintf("assistant_message:%d", reply)); n != 7 {
		t.Errorf("audit target: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'site_notes.update' AND detail ? 'candidate'`); n != 1 {
		t.Errorf("audit of the merge's notes update: %d", n)
	}

	// A correction of several lines is merged as one item on one line.
	if _, err := e.notes.Save(ctx, auth.User{Username: "admin"}, ""); err != nil {
		t.Fatal(err)
	}
	e.do("owner", http.MethodDelete, path, nil)
	e.do("owner", http.MethodPut, path, map[string]any{"useful": false, "correction": "第一行\n## 不是标题\n- 也不是另一条"})
	id = decode[struct{ Items []sitenotes.Candidate }](t, func() string { _, b := e.do("admin", http.MethodGet, "/api/v1/site-notes/candidates", nil); return b }()).Items[0].ID
	status, body = e.do("admin", http.MethodPost, fmt.Sprintf("/api/v1/site-notes/candidates/%d/merge", id), nil)
	if n := decode[sitenotes.Notes](t, body); status != http.StatusOK || n.Content != "- 第一行 ## 不是标题 - 也不是另一条" {
		t.Fatalf("merge of several lines: %d %s", status, body)
	}
}

// A platform notice and a reply still being written take no feedback.
func TestReplyFeedbackTargets(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv, _, _ := e.conversation("owner")
	for _, sql := range []string{
		`INSERT INTO assistant_messages (conversation_id, role, content, notice) VALUES ($1, 'assistant', '', '已切换模型') RETURNING id`,
		`INSERT INTO assistant_messages (conversation_id, role, content, model_name, status) VALUES ($1, 'assistant', '正在写', 'm', 'streaming') RETURNING id`,
	} {
		var id int64
		if err := e.pool.QueryRow(ctx, sql, conv).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if status, body := e.do("owner", http.MethodPut, fmt.Sprintf("/api/v1/feedback/messages/%d", id), map[string]any{"useful": true}); status != http.StatusNotFound {
			t.Fatalf("%s: %d %s", sql, status, body)
		}
	}
}

// A reply that goes away, retried or with its conversation, takes the candidates nobody handled
// with it; a handled one stays.
func TestCandidatesGoWithTheirReply(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	give := func(reply int64, correction string) {
		t.Helper()
		if status, body := e.do("owner", http.MethodPut, fmt.Sprintf("/api/v1/feedback/messages/%d", reply), map[string]any{"useful": false, "correction": correction}); status != http.StatusOK {
			t.Fatalf("give: %d %s", status, body)
		}
	}
	pendingOf := func(content string) int {
		return e.count(`SELECT count(*) FROM site_note_candidates WHERE status = 'pending' AND content = $1`, content)
	}

	// A retry deletes the reply it replaces (assistant's retry runs this same statement in its transaction).
	_, _, retried := e.conversation("owner")
	give(retried, "重试前的更正")
	if _, err := e.pool.Exec(ctx, `DELETE FROM assistant_messages WHERE id = $1`, retried); err != nil {
		t.Fatal(err)
	}
	if n := pendingOf("重试前的更正"); n != 0 {
		t.Fatalf("after the retry: %d pending", n)
	}

	// Deleting the conversation, through its own route.
	conv, _, reply := e.conversation("owner")
	_, _, handled := e.conversation("owner")
	give(reply, "会话里的更正")
	give(handled, "已经忽略的更正")
	if _, err := e.pool.Exec(ctx, `UPDATE site_note_candidates SET status = 'dismissed', handled_by = 'admin', handled_at = now() WHERE content = '已经忽略的更正'`); err != nil {
		t.Fatal(err)
	}
	if status, body := e.do("owner", http.MethodDelete, fmt.Sprintf("/api/v1/assistant/conversations/%d", conv), nil); status != http.StatusNoContent {
		t.Fatalf("delete conversation: %d %s", status, body)
	}
	if n := pendingOf("会话里的更正"); n != 0 {
		t.Fatalf("after the conversation was deleted: %d pending", n)
	}
	if status, body := e.do("owner", http.MethodDelete, fmt.Sprintf("/api/v1/assistant/conversations/%d", e.conversationOf(handled)), nil); status != http.StatusNoContent {
		t.Fatalf("delete conversation: %d %s", status, body)
	}
	if n := e.count(`SELECT count(*) FROM site_note_candidates WHERE content = '已经忽略的更正' AND status = 'dismissed' AND feedback_id IS NULL`); n != 1 {
		t.Fatal("a handled candidate went with its reply")
	}
}

func (e *env) conversationOf(message int64) int64 {
	e.t.Helper()
	var id int64
	if err := e.pool.QueryRow(context.Background(), `SELECT conversation_id FROM assistant_messages WHERE id = $1`, message).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// Feedback on a report: every viewer gives it; an operator's "not useful" with a correction is a
// rejected case similar incidents find with its lesson, until it is changed or taken back; a
// viewer's stays with the feedback. A report that concluded no root cause keeps the correction only.
func TestReportFeedback(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var incidentID, report, inconclusive int64
	if err := e.pool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, severity, status, service, labels, started_at, last_seen_at)
		VALUES ('g', 'orders-worker 队列积压', 'P2', 'firing', 'orders-worker', '{"alertname":"QueueBacklogHigh","service":"orders-worker"}', now(), now()) RETURNING id`).Scan(&incidentID); err != nil {
		t.Fatal(err)
	}
	e.incident.ID = incidentID
	for _, row := range []struct {
		into              *int64
		status, rootCause string
	}{{&report, "awaiting_review", "orders-worker 磁盘写满"}, {&inconclusive, "inconclusive", ""}} {
		if err := e.pool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, root_cause, object) VALUES ($1, 'manual', $2, $3, 'orders-worker') RETURNING id`,
			incidentID, row.status, row.rootCause).Scan(row.into); err != nil {
			t.Fatal(err)
		}
	}
	path := fmt.Sprintf("/api/v1/feedback/reports/%d", report)
	type similar struct {
		Cases []struct {
			Kind     string `json:"kind"`
			ReportID int64  `json:"report_id"`
			Lesson   string `json:"lesson"`
		} `json:"cases"`
	}
	ask := func() (similar, string) {
		t.Helper()
		res, err := e.similar.Run(ctx, auth.User{Username: "picus-investigator", Role: "viewer"}, json.RawMessage(`{"incident_id":9999}`))
		if err != nil {
			t.Fatal(err)
		}
		var out similar
		if res.Conclusion == "" {
			if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out, res.Conclusion
	}
	cases := func() []string {
		t.Helper()
		rows, err := e.pool.Query(ctx, `SELECT path || ' ' || source FROM knowledge_documents WHERE doc_type = 'case' ORDER BY path`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			out = append(out, s)
		}
		return out
	}

	if status, body := e.do("operator", http.MethodGet, path, nil); status != http.StatusOK || !strings.Contains(body, `"feedback":null`) {
		t.Fatalf("none yet: %d %s", status, body)
	}
	// A viewer's correction is kept with the feedback, not written to the knowledge base.
	status, body := e.do("viewer", http.MethodPut, path, map[string]any{"useful": false, "correction": "不是磁盘"})
	if status != http.StatusOK || decode[Feedback](t, body).Correction != "不是磁盘" || len(cases()) != 0 {
		t.Fatalf("viewer: %d %s %v", status, body, cases())
	}
	status, body = e.do("operator", http.MethodPut, path, map[string]any{"useful": false, "correction": "磁盘还有一半空间，是下游 stock-api 限流"})
	f := decode[Feedback](t, body)
	if status != http.StatusOK || f.ReportID == nil || *f.ReportID != report {
		t.Fatalf("not useful: %d %s", status, body)
	}
	want := fmt.Sprintf("cases/investigation-feedback-%d-%d.md %s", report, f.ID, knowledge.SourceRejected)
	if got := cases(); len(got) != 1 || got[0] != want {
		t.Fatalf("cases: %v, want %s", got, want)
	}
	out, conclusion := ask()
	if len(out.Cases) != 1 || out.Cases[0].Kind != "rejected" || out.Cases[0].ReportID != report ||
		out.Cases[0].Lesson != "上次判断「orders-worker 磁盘写满」被人否定了，原因是：磁盘还有一半空间，是下游 stock-api 限流" {
		t.Fatalf("similar: %q %+v", conclusion, out)
	}
	if status, body := e.do("operator", http.MethodGet, path, nil); status != http.StatusOK || decode[struct{ Feedback Feedback }](t, body).Feedback.ID != f.ID {
		t.Fatalf("get: %d %s", status, body)
	}
	// Another person's feedback on the same report is their own, with its own case.
	e.do("admin", http.MethodPut, path, map[string]any{"useful": false, "correction": "是 stock-api 限流"})
	if got := cases(); len(got) != 2 {
		t.Fatalf("two people's cases: %v", got)
	}
	e.do("admin", http.MethodDelete, path, nil)

	// When the case cannot be written (the incident unreadable), the one there stays.
	e.reports.failing = true
	e.do("operator", http.MethodPut, path, map[string]any{"useful": false, "correction": "改过的更正"})
	e.reports.failing = false
	if got := cases(); len(got) != 1 || got[0] != want {
		t.Fatalf("after a failed rewrite: %v", got)
	}

	// Changed to useful, the case goes; back to not useful, it returns; taken back, it goes for good.
	e.do("operator", http.MethodPut, path, map[string]any{"useful": true})
	if got := cases(); len(got) != 0 {
		t.Fatalf("after useful: %v", got)
	}
	e.do("operator", http.MethodPut, path, map[string]any{"useful": false, "correction": "是下游 stock-api 限流"})
	if got := cases(); len(got) != 1 || got[0] != want {
		t.Fatalf("after not useful again: %v", got)
	}
	if status, _ := e.do("operator", http.MethodDelete, path, nil); status != http.StatusNoContent {
		t.Fatalf("take back: %d", status)
	}
	if got := cases(); len(got) != 0 {
		t.Fatalf("after take back: %v", got)
	}
	if _, conclusion := ask(); !strings.Contains(conclusion, "没有找到") {
		t.Fatalf("similar after take back: %q", conclusion)
	}

	// No root cause: the correction is kept, nothing goes to the knowledge base.
	status, body = e.do("operator", http.MethodPut, fmt.Sprintf("/api/v1/feedback/reports/%d", inconclusive), map[string]any{"useful": false, "correction": "其实是限流"})
	if status != http.StatusOK || decode[Feedback](t, body).Correction != "其实是限流" || len(cases()) != 0 {
		t.Fatalf("inconclusive: %d %s %v", status, body, cases())
	}
	if status, _ := e.do("operator", http.MethodPut, "/api/v1/feedback/reports/987654", map[string]any{"useful": true}); status != http.StatusNotFound {
		t.Fatalf("missing report: %d", status)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'feedback.withdraw' AND actor = 'operator' AND target = $1`, fmt.Sprintf("investigation:%d", report)); n != 1 {
		t.Fatalf("audit: %d", n)
	}
	// Feedback on reports proposes no site notes.
	if n := e.count(`SELECT count(*) FROM site_note_candidates`); n != 0 {
		t.Fatalf("candidates: %d", n)
	}
}
