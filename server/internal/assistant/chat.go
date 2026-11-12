package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
)

const (
	maxContentLength = 8000
	autoTitleLength  = 30

	// The history sent along is bounded so a long conversation does not crowd out the answer.
	maxHistoryMessages = 20
	maxHistoryBytes    = 24 * 1024
	maxToolNotes       = 10
	maxNoteSummary     = 120

	persistTimeout = 10 * time.Second

	knowledgeTool = "search_knowledge"
)

type sendRequest struct {
	Content      string `json:"content"`
	ModelID      *int64 `json:"model_id"`
	UseKnowledge bool   `json:"use_knowledge"`
}

// writeCoded answers with {"error", "code"} so the console can tell cases apart without parsing text.
func writeCoded(w http.ResponseWriter, status int, message, code string) {
	httpapi.WriteJSON(w, status, map[string]string{"error": message, "code": code})
}

func (m *Module) send(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body sendRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	content := strings.TrimSpace(body.Content)
	if content == "" || utf8.RuneCountInString(content) > maxContentLength {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.content_invalid", fmt.Sprintf("消息不能为空，且不超过 %d 个字", maxContentLength))
		return
	}
	ctx := r.Context()

	client, model, err := m.pickModel(ctx, body.ModelID)
	if errors.Is(err, llm.ErrNoModel) {
		writeCoded(w, http.StatusConflict, "还没有配置可用的模型，请先在「设置 → 模型」里添加并指定对话的默认模型", "assistant.no_model")
		return
	}
	if m.failed(w, r, err) {
		return
	}

	tools, instructions, problems := m.toolbox.Collect(ctx)
	if !body.UseKnowledge {
		kept := tools[:0:0]
		for _, t := range tools {
			if t.Name != knowledgeTool {
				kept = append(kept, t)
			}
		}
		tools = kept
	}

	if !m.replies.acquire(user.ID) {
		msg := "服务器正忙，同时进行的回复已达上限，请稍后再试"
		m.replies.mu.Lock()
		if m.replies.byUser[user.ID] >= maxRepliesPerUser {
			msg = "同时进行的回复太多：每人最多 2 个，请等其中一个结束"
		}
		m.replies.mu.Unlock()
		writeCoded(w, http.StatusTooManyRequests, msg, "assistant.too_many")
		return
	}
	defer m.replies.release(user.ID)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	turn, err := m.begin(ctx, user, id, content, body.ModelID, model.Name)
	if errors.Is(err, errBusy) {
		writeCoded(w, http.StatusConflict, "上一条回复还在生成中", "assistant.busy")
		return
	}
	if m.failed(w, r, err) {
		return
	}
	history, err := m.history(ctx, turn.prior, content)
	if err != nil {
		// The messages are stored already; do not leave the reply "streaming" forever.
		m.abandon(turn, "服务器内部错误")
		httpapi.Fail(m.log, w, r, err)
		return
	}

	stream, err := newStream(w, cancel)
	if err != nil {
		m.abandon(turn, "服务器内部错误")
		httpapi.Fail(m.log, w, r, err)
		return
	}
	stream.send("start", map[string]any{"conversation": turn.conversation, "user_message": turn.user, "assistant_message": turn.assistant})
	stopPing := stream.keepAlive(m.pingEvery)
	for _, problem := range problems {
		m.log.Warn("tool source unavailable", "error", problem)
		// The code lets the console show it in the reader's language; the text stays as the fallback.
		stream.send("notice", map[string]string{"message": "有一组工具暂时不可用，本次回复不会用到它们", "code": "assistant.tools_unavailable"})
	}

	result, runErr := m.runner.Run(ctx, agent.Request{
		Kind:         agent.KindChat,
		User:         user,
		Model:        client,
		ModelName:    model.Name,
		Instructions: instructions,
		History:      history,
		Tools:        tools,
		OnEvent:      func(e agent.Event) { forward(stream, e) },
		OnStart: func(runID int64) {
			linkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
			defer cancel()
			if _, err := m.pool.Exec(linkCtx, `UPDATE assistant_messages SET run_id = $2 WHERE id = $1`, turn.assistant.ID, runID); err != nil {
				m.log.Error("link run to reply", "message", turn.assistant.ID, "run", runID, "error", err)
			}
		},
	})

	reply := m.settle(turn.assistant, result, runErr, ctx.Err() != nil)
	// The browser may be gone and the request context cancelled; the outcome is stored regardless.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	if err := m.save(saveCtx, id, reply); err != nil {
		m.log.Error("store assistant reply", "conversation", id, "message", reply.ID, "error", err)
		reply.Status, reply.Error = statusFailed, "回复已生成，但保存失败"
	}
	// On failure the reply keeps the empty step list it was started with.
	finished := []Message{reply}
	if err := m.attachSteps(saveCtx, finished); err != nil {
		m.log.Error("load steps for reply", "message", reply.ID, "error", err)
	}
	stopPing()
	stream.send("done", map[string]any{"message": finished[0]})
}

func (m *Module) pickModel(ctx context.Context, id *int64) (llm.Client, llm.Model, error) {
	if id != nil {
		return m.models.Client(ctx, *id)
	}
	return m.models.Default(ctx, llm.PurposeChat)
}

// turn is what starting a message stored.
type turn struct {
	conversation Conversation
	user         Message
	assistant    Message
	prior        []Message // the messages before this one
}

// begin stores the user message and the empty assistant message that the stream will fill, in one
// transaction. The conversation row is locked so two sends cannot both see "no reply in progress".
func (m *Module) begin(ctx context.Context, user auth.User, id int64, content string, modelID *int64, modelName string) (turn, error) {
	var t turn
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return t, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	if err := lockOwned(ctx, tx, user.ID, id); err != nil {
		return t, err
	}
	if err := expireStale(ctx, tx, id); err != nil {
		return t, err
	}
	var busy bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_messages WHERE conversation_id = $1 AND status = 'streaming')`, id).Scan(&busy); err != nil {
		return t, err
	}
	if busy {
		return t, errBusy
	}
	if t.prior, err = messages(ctx, tx, id); err != nil {
		return t, err
	}
	if t.user, err = scanMessage(tx.QueryRow(ctx, `INSERT INTO assistant_messages (conversation_id, role, content) VALUES ($1, 'user', $2)
		RETURNING `+messageColumns, id, content)); err != nil {
		return t, err
	}
	if t.assistant, err = scanMessage(tx.QueryRow(ctx, `INSERT INTO assistant_messages (conversation_id, role, status, model_name) VALUES ($1, 'assistant', 'streaming', $2)
		RETURNING `+messageColumns, id, modelName)); err != nil {
		return t, err
	}
	empty := []agent.Step{}
	t.assistant.Steps = &empty
	if t.conversation, err = scanConversation(tx.QueryRow(ctx, `UPDATE assistant_conversations
		SET updated_at = now(), model_id = COALESCE($2, model_id),
		    title = CASE WHEN title = '' THEN $3 ELSE title END
		WHERE id = $1 RETURNING `+conversationColumns, id, modelID, autoTitle(content))); err != nil {
		return t, err
	}
	// The audit row says that a message was sent, never what it said.
	if err := auth.AuditIn(ctx, tx, user.Username, "assistant.message", target(id)); err != nil {
		return t, err
	}
	return t, tx.Commit(ctx)
}

func lockOwned(ctx context.Context, tx pgx.Tx, userID, id int64) error {
	var owned int64
	err := tx.QueryRow(ctx, `SELECT id FROM assistant_conversations WHERE id = $1 AND user_id = $2 FOR UPDATE`, id, userID).Scan(&owned)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	return err
}

// autoTitle is the first line of the message, cut to a short title.
func autoTitle(content string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(content), "\n")
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) <= autoTitleLength {
		return line
	}
	return string([]rune(line)[:autoTitleLength])
}

// abandon marks a reply that never started as failed.
func (m *Module) abandon(t turn, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	reply := t.assistant
	reply.Status, reply.Error = statusFailed, reason
	if err := m.save(ctx, t.conversation.ID, reply); err != nil {
		m.log.Error("mark reply failed", "message", reply.ID, "error", err)
	}
}

func (m *Module) save(ctx context.Context, conversationID int64, reply Message) error {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	if err := finishReply(ctx, tx, conversationID, reply); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// settle turns the outcome of a run into the final assistant message.
func (m *Module) settle(reply Message, result agent.Result, runErr error, cancelled bool) Message {
	if runErr != nil {
		if cancelled {
			reply.Status = statusStopped
			return reply
		}
		m.log.Error("assistant run could not start", "message", reply.ID, "error", runErr)
		reply.Status, reply.Error = statusFailed, "服务器内部错误"
		return reply
	}
	if result.RunID != 0 {
		runID := result.RunID
		reply.RunID = &runID
	}
	reply.Content = result.Text
	switch result.Status {
	case agent.StatusCompleted:
		reply.Status = statusComplete
	case agent.StatusLimit:
		reply.Status = statusLimit
		reply.Notice = limitNotice(result.StopReason)
	case agent.StatusCancelled:
		reply.Status = statusStopped
	default:
		reply.Status = statusFailed
		reply.Error = result.Error
		if reply.Error == "" {
			reply.Error = "模型没有给出回答"
		}
	}
	return reply
}

func limitNotice(reason string) string {
	const tail = "以上内容基于已取得的信息，可能不完整；可以缩小问题范围后再问一次。"
	switch reason {
	case agent.StopMaxSteps:
		return "这次回复用完了允许的推理轮数，" + tail
	case agent.StopMaxToolCalls:
		return "这次回复用完了允许的工具调用次数，" + tail
	case agent.StopMaxDuration:
		return "这次回复超过了允许的总时长，" + tail
	case agent.StopMaxTokens:
		return "模型的回答在长度上限处被截断，" + tail
	default:
		return "这次回复触到了运行上限，" + tail
	}
}

// forward turns an engine event into a stream event.
func forward(s *stream, e agent.Event) {
	switch e.Type {
	case agent.EventText:
		s.send("text", map[string]any{"delta": e.Delta, "parent_step_id": e.ParentStepID})
	case agent.EventStepStart, agent.EventStepEnd:
		step := *e.Step
		step.Result = ""
		s.send(e.Type, map[string]any{"step": step})
	case agent.EventNotice:
		s.send("notice", map[string]string{"message": e.Message})
	}
}

// history turns the earlier messages into model input, ending with the new user message. The
// oldest messages are dropped first when there are too many or too many bytes.
func (m *Module) history(ctx context.Context, prior []Message, content string) ([]llm.Message, error) {
	var kept []Message
	bytes := 0
	for i := len(prior) - 1; i >= 0 && len(kept) < maxHistoryMessages; i-- {
		msg := prior[i]
		if msg.Role == "assistant" && (msg.Status == statusFailed || msg.Status == statusStreaming || strings.TrimSpace(msg.Content) == "") {
			continue
		}
		if bytes+len(msg.Content) > maxHistoryBytes {
			break
		}
		bytes += len(msg.Content)
		kept = append(kept, msg)
	}
	// kept is newest first; flip it and make sure it starts with a user message.
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	for len(kept) > 0 && kept[0].Role != "user" {
		kept = kept[1:]
	}

	var out []llm.Message
	add := func(role, text string) {
		// A skipped reply leaves two user messages in a row; some providers refuse that.
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Text += "\n\n" + text
			return
		}
		out = append(out, llm.Message{Role: role, Text: text})
	}
	for _, msg := range kept {
		if msg.Role != "assistant" {
			add(llm.RoleUser, msg.Content)
			continue
		}
		note, err := m.toolNote(ctx, msg)
		if err != nil {
			return nil, err
		}
		add(llm.RoleAssistant, msg.Content+note)
	}
	add(llm.RoleUser, content)
	return out, nil
}

// toolNote lists the tools an earlier reply used, with their one-line summaries, so a follow-up
// question has the context without the full results.
func (m *Module) toolNote(ctx context.Context, msg Message) (string, error) {
	if msg.RunID == nil {
		return "", nil
	}
	steps, err := m.runner.Summaries(ctx, []int64{*msg.RunID})
	if err != nil {
		return "", fmt.Errorf("load steps of run %d: %w", *msg.RunID, err)
	}
	var notes []string
	for _, s := range steps {
		if (s.Kind != agent.StepTool && s.Kind != agent.StepDelegate) || s.Status != agent.StepOK || len(notes) >= maxToolNotes {
			continue
		}
		note := s.Name
		if summary := strings.TrimSpace(s.Summary); summary != "" {
			if utf8.RuneCountInString(summary) > maxNoteSummary {
				summary = string([]rune(summary)[:maxNoteSummary]) + "…"
			}
			note += "：" + summary
		}
		notes = append(notes, note)
	}
	if len(notes) == 0 {
		return "", nil
	}
	return "\n\n（这一轮调用过的工具：" + strings.Join(notes, "；") + "）", nil
}

// writeTimeout bounds one write to the stream: a browser that stops reading must not hold the run.
const writeTimeout = 10 * time.Second

// stream writes server-sent events. Events come from the goroutine running the agent loop and
// pings from another, so writes are serialised. Once a write fails or times out the browser is
// gone: the rest is dropped and the run is cancelled, as when the browser disconnects.
type stream struct {
	mu     sync.Mutex
	w      http.ResponseWriter
	rc     *http.ResponseController
	broken bool
	cancel context.CancelFunc
}

func newStream(w http.ResponseWriter, cancel context.CancelFunc) (*stream, error) {
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return nil, fmt.Errorf("response does not support streaming: %w", err)
	}
	return &stream{w: w, rc: rc, cancel: cancel}, nil
}

func (s *stream) write(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return
	}
	_ = s.rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := s.w.Write([]byte(text)); err != nil {
		s.broken = true
		s.cancel()
		return
	}
	if err := s.rc.Flush(); err != nil {
		s.broken = true
		s.cancel()
	}
}

func (s *stream) send(event string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	s.write("event: " + event + "\ndata: " + string(payload) + "\n\n")
}

// keepAlive sends a comment line whenever the stream has been quiet for a while. The returned
// function stops it and waits until it is really done, so nothing writes after the handler returns.
func (s *stream) keepAlive(every time.Duration) (stop func()) {
	quit := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ticker.C:
				s.write(": ping\n\n")
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(quit)
			<-done
		})
	}
}
