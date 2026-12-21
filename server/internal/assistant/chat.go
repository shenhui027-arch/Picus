package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
	"picus/internal/pages"
	"picus/internal/redact"
	"picus/internal/textutil"
)

const (
	maxContentLength  = 8000
	reportTitleLength = 80

	maxToolNotes   = 10
	maxNoteSummary = 120

	persistTimeout = 10 * time.Second
)

// replyOptions are what sending a message and retrying a reply have in common.
type replyOptions struct {
	ModelID      *int64 `json:"model_id"`
	UseKnowledge bool   `json:"use_knowledge"`
	Reasoning    string `json:"reasoning"`
	Language     string `json:"language"`
	ReplyTo      int64  `json:"reply_to_message_id,omitempty"`
	TemplateKey  string `json:"template_key,omitempty"`
	// Context is the page object the asker is looking at.
	Context *pageContext `json:"context"`
}

// check validates the options and fills the default language; it answers 400 when they are wrong.
func (o *replyOptions) check(w http.ResponseWriter, fallback string) bool {
	switch o.Reasoning {
	case "", llm.ReasoningLow, llm.ReasoningMedium, llm.ReasoningHigh, llm.ReasoningXHigh, llm.ReasoningMax:
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.reasoning_invalid", "reasoning 只能是空、low、medium、high、xhigh 或 max")
		return false
	}
	if o.Language == "" {
		o.Language = fallback
	}
	if !agent.KnownLanguage(o.Language) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.language_invalid", "language 只能是 zh-CN、zh-TW 或 en")
		return false
	}
	if o.Context != nil {
		if msg, ok := o.Context.normalize(); !ok {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.context_invalid", msg)
			return false
		}
	}
	return true
}

type sendRequest struct {
	Selections []uiSelection `json:"selections,omitempty"`
	Selection  *uiSelection  `json:"selection,omitempty"`
	Content    string        `json:"content"`
	replyOptions
}

func (m *Module) send(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body sendRequest
	if !httpapi.ReadJSON(w, r, &body) || !body.check(w, m.language) {
		return
	}
	body.Content = strings.TrimSpace(body.Content)
	if body.Content == "" || utf8.RuneCountInString(body.Content) > maxContentLength {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.content_invalid", fmt.Sprintf("消息不能为空，且不超过 %d 个字", maxContentLength))
		return
	}
	m.respond(w, r, user, id, body.replyOptions, func(ctx context.Context, modelName string) (turn, error) {
		return m.begin(ctx, user, id, modelName, body)
	})
}

// retry generates the last reply again when it failed, was stopped or hit a limit: the old reply
// and its run are replaced by a new one, answering the same user message.
func (m *Module) retry(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body replyOptions
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	// Retrying answers the original message, including its stored context.
	body.Context = nil
	if !body.check(w, m.language) {
		return
	}
	m.respond(w, r, user, id, body, func(ctx context.Context, modelName string) (turn, error) {
		return m.beginRetry(ctx, user, id, body.ModelID, modelName)
	})
}

type answerRequest struct {
	MessageID int64  `json:"message_id"`
	OptionID  string `json:"option_id"`
	replyOptions
}

// answer takes the person's choice on the open question of a reply as their next message, and
// streams the reply to it like send. Only the owner of the conversation can answer, and only once.
func (m *Module) answer(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body answerRequest
	if !httpapi.ReadJSON(w, r, &body) || !body.check(w, m.language) {
		return
	}
	if body.MessageID <= 0 || body.OptionID == "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.answer_invalid", "message_id 和 option_id 都要填")
		return
	}
	m.respond(w, r, user, id, body.replyOptions, func(ctx context.Context, modelName string) (turn, error) {
		return m.beginAnswer(ctx, user, id, body.MessageID, body.OptionID, body.ModelID, modelName)
	})
}

// stop cancels the reply being generated in a conversation of this user, if there is one.
func (m *Module) stop(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := conversation(r.Context(), m.pool, user.ID, id); m.failed(w, r, err) {
		return
	}
	if target := r.URL.Query().Get("message_id"); target != "" {
		message, err := strconv.ParseInt(target, 10, 64)
		if err != nil || message <= 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.invalid_request", "回复编号无效")
			return
		}
		m.replies.stopMessage(id, message)
	} else {
		// Older consoles stop by conversation only.
		m.replies.stop(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// steer adds what the user says while a reply is being written: the run takes it after its current
// tool calls, before it asks the model again. 409 when no reply is being written, or it is past that.
func (m *Module) steer(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	content := strings.TrimSpace(body.Content)
	if content == "" || utf8.RuneCountInString(content) > agent.MaxSteerRunes {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.content_invalid", fmt.Sprintf("补充的内容不能为空，且不超过 %d 个字", agent.MaxSteerRunes))
		return
	}
	if _, err := conversation(r.Context(), m.pool, user.ID, id); m.failed(w, r, err) {
		return
	}
	if !m.replies.canSteer(id) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "assistant.not_running", "这个对话现在没有正在生成的回复，请直接发送新消息")
		return
	}
	if err := auth.AuditIn(r.Context(), m.pool, user.Username, "assistant.steer", target(id)); err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if !m.replies.steer(id, redactString(content)) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "assistant.not_running", "这个对话现在没有正在生成的回复，请直接发送新消息")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// capped returns user with the role lowered to the conversation's cap, if it has one.
func capped(user auth.User, c Conversation) auth.User {
	if c.RoleCap != "" && user.Can(c.RoleCap) {
		user.Role = c.RoleCap
	}
	return user
}

func filterKnowledgeTools(tools []agent.Tool, useKnowledge bool) []agent.Tool {
	if useKnowledge {
		return tools
	}
	// Filter by what a tool reads, including code search and version history.
	kept := tools[:0:0]
	for _, t := range tools {
		if t.Capability != agent.CapabilityKnowledge {
			kept = append(kept, t)
		}
	}
	return kept
}

// respond picks the model, stores the start of a reply through begin and streams the run that
// produces it. Sending a message and retrying a reply differ only in begin.
func (m *Module) respond(w http.ResponseWriter, r *http.Request, user auth.User, id int64, opts replyOptions,
	begin func(ctx context.Context, modelName string) (turn, error)) {
	ctx := r.Context()
	var pageHistory pageHistoryContext
	var selected *pages.PageTemplate
	templateKey := pages.MigrateTemplateKey(strings.TrimSpace(opts.TemplateKey))
	if templateKey != "" {
		if m.pages == nil {
			writePageIssues(w, http.StatusBadRequest, []pages.Issue{{At: "template_key", Code: "template_not_found"}})
			return
		}
		t, ok, err := pages.LoadTemplate(ctx, m.pool, user.ID, templateKey)
		if m.failed(w, r, err) {
			return
		}
		if !ok || !t.AssistantEligible {
			writePageIssues(w, http.StatusBadRequest, []pages.Issue{{At: "template_key", Code: "template_not_found"}})
			return
		}
		t.Key = templateKey
		selected = &t
	}
	client, model, err := m.pickModel(ctx, opts.ModelID)
	if errors.Is(err, llm.ErrNoModel) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "assistant.no_model", "还没有配置可用的模型，请先在「设置 → 模型」里添加并指定对话的默认模型")
		return
	}
	if m.failed(w, r, err) {
		return
	}

	tools, instructions, problems := m.toolbox.Collect(ctx)
	if !m.replies.acquire(user.ID) {
		msg := "服务器正忙，同时进行的回复已达上限，请稍后再试"
		m.replies.mu.Lock()
		if m.replies.byUser[user.ID] >= maxRepliesPerUser {
			msg = "同时进行的回复太多：每人最多 2 个，请等其中一个结束"
		}
		m.replies.mu.Unlock()
		httpapi.WriteErrorCode(w, http.StatusTooManyRequests, "assistant.too_many", msg)
		return
	}
	if ctx.Err() != nil {
		m.replies.release(user.ID)
		return
	}
	ctx, active := m.replies.trackConsole(ctx, id, user.ID)
	defer m.replies.finish(active)

	turn, err := begin(ctx, model.Name)
	if errors.Is(err, errSelectionInvalid) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.selection_invalid", "选区无效或原回复已不可用，请重新选择。")
		return
	}
	if errors.Is(err, errSelectionTooLarge) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.selection_too_large", "引用内容过多，请减少引用数量、选中行或缩短时间范围。")
		return
	}
	if errors.Is(err, errCompacting) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "assistant.compacting_busy", "正在压缩对话，请稍候")
		return
	}
	if errors.Is(err, errBusy) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "assistant.busy", "上一条回复还在生成中")
		return
	}
	if errors.Is(err, errNotRetryable) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "assistant.not_retryable", "只有失败、已停止或触到上限的最后一条回复可以重试")
		return
	}
	if m.failed(w, r, err) {
		return
	}
	m.replies.bind(active, turn.assistant.ID)
	asker := capped(user, turn.conversation)
	// Only here, in the console, is someone there to answer.
	ask := &asking{inARow: questionsInARow(turn.prior, turn.user.ID), fixed: m.cursorQuestions}
	tools = m.replyTools(ctx, tools, asker, id, turn.content, opts.UseKnowledge, ask)
	if m.pages != nil {
		p := pageRefs{db: m.pool, user: asker, conversation: id, before: turn.assistant.ID, tools: pageReadTools(tools)}
		pageHistory.refs, err = p.history(ctx, opts.ReplyTo)
		if err != nil {
			m.log.Warn("list available page references", "conversation", id, "error", err)
		}
		pageHistory.revisions, err = p.revisions(ctx)
		if err != nil {
			m.log.Warn("list revisable pages", "conversation", id, "error", err)
		}
		if templates, err := m.pages.PersonalTemplates(ctx, asker.ID); err == nil {
			pageHistory.personalTemplates = slices.DeleteFunc(templates, func(p pages.PersonalTemplate) bool { return !p.AssistantEligible() })
		}
		tools = append(tools, m.pageTool(turn, tools, opts.Language, templateKey))
	}
	content := turn.content
	if q := answeredBy(turn.prior)[turn.user.ID]; q != nil {
		content = q.framedAnswer()
	}
	pagePrefix := m.pageSelectionPrefix(ctx, asker, turn.user, opts.Context)
	if selected != nil {
		content += pageTemplateNote(*selected)
	}

	stream := newStream(r.Context(), w)
	steering := m.replies.openSteering(active)
	stream.send("start", map[string]any{"conversation": turn.conversation, "user_message": turn.user, "assistant_message": turn.assistant})
	stopPing := stream.keepAlive(m.pingEvery)
	for _, problem := range problems {
		m.log.Warn("tool source unavailable", "error", problem)
		// The code lets the console show it in the reader's language; the text stays as the fallback.
		stream.send("notice", map[string]string{"message": "有一组工具暂时不可用，本次回复不会用到它们", "code": "assistant.tools_unavailable"})
	}

	in := runInput{client: client, model: model, tools: tools, language: opts.Language,
		instructions: m.instructionsFor(ctx, instructions, opts.Language), reasoning: opts.Reasoning,
		onEvent: func(e agent.Event) { forward(stream, e) }, asking: ask, steering: steering, pageHistory: pageHistory, pagePrefix: pagePrefix}
	onCompact := func() {
		stream.send("notice", map[string]string{"message": "正在压缩较早的对话", "code": "assistant.compacting"})
	}
	var reply Message
	if err := m.prepareHistory(ctx, asker, turn, content, &in, onCompact); err != nil {
		m.log.Error("prepare assistant history", "conversation", id, "error", err)
		// The stream is open already: the failure is stored and ends it like any other.
		reply = m.abandon(turn, ctx.Err() != nil)
	} else if reply, err = m.run(ctx, asker, turn, content, &in, onCompact); err != nil {
		m.log.Error("store assistant reply", "conversation", id, "message", reply.ID, "error", err)
		reply.Status, reply.Error = statusFailed, "回复已生成，但保存失败"
		reply.ErrorCode, reply.ErrorParams = errorCodeSaveFailed, nil
	}
	if late := steering.Close(); len(late) > 0 {
		// Added after the run last asked the model: the user sends it as a message of its own.
		notes := strings.Join(late, "；")
		stream.send("notice", map[string]any{"message": "补充的内容没来得及用上，可以作为新消息发送：" + notes, "code": "assistant.steer_unused", "params": map[string]string{"notes": notes}})
	}
	// The browser may be gone and the request context cancelled; what follows is read regardless.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	// On failure the reply keeps the empty step list it was started with.
	finished := []Message{reply}
	if m.pages != nil {
		if err := m.pool.QueryRow(saveCtx, `SELECT page_receipts FROM assistant_messages WHERE id = $1`, reply.ID).Scan(&finished[0].Pages); err != nil {
			m.log.Error("load published pages for reply", "message", reply.ID, "error", err)
		}
	}
	if err := m.attachSteps(saveCtx, finished); err != nil {
		m.log.Error("load steps for reply", "message", reply.ID, "error", err)
	}
	use, err := m.usage(saveCtx, id, model.ContextWindow, in.truncated)
	if err != nil {
		m.log.Error("sum usage of conversation", "conversation", id, "error", err)
	}
	stopPing()
	stream.send("done", map[string]any{"message": finished[0].public(), "usage": use})
}

// replyTools adds to the toolbox's tools what a console reply in conversation id is given: the
// knowledge tools only when switched on, the approval tools for operators (built for content), and
// ask_user and show_ui.
func (m *Module) replyTools(ctx context.Context, tools []agent.Tool, asker auth.User, id int64, content string, useKnowledge bool, ask *asking) []agent.Tool {
	tools = filterKnowledgeTools(tools, useKnowledge)
	if m.proposals != nil && asker.Can("operator") {
		// Onto a copy: the toolbox may hand out its own slice.
		tools = append(tools[:len(tools):len(tools)], m.proposals(ctx, id, asker, content)...)
	}
	return append(tools[:len(tools):len(tools)], ask.tool(), (&showing{module: m}).tool())
}

// runInput is what a started turn is answered with.
type runInput struct {
	client       llm.Client
	model        llm.Model
	instructions string
	language     string // of the reply, and of a summary written for it
	history      []llm.Message
	pageHistory  pageHistoryContext
	pagePrefix   string // framed data for the current user message
	truncated    bool   // older turns were left out of history
	tools        []agent.Tool
	loaded       []string // tools loaded earlier in the conversation
	reasoning    string
	onEvent      func(agent.Event) // nil when nobody watches the reply being written
	asking       *asking           // the ask_user tool of the reply; nil when nobody can answer
	steering     *agent.Steering   // what the user adds while the reply is written; nil when nobody can
}

// agentRequest is the run that answers in, as user.
func (m *Module) agentRequest(user auth.User, in runInput) agent.Request {
	history := slices.Clone(in.history)
	for i := range history {
		if history[i].Role == llm.RoleUser {
			history[i].Text = redactString(history[i].Text)
		}
	}
	return agent.Request{
		Kind:          agent.KindChat,
		User:          user,
		Model:         in.client,
		ModelID:       in.model.ID,
		ModelName:     in.model.Name,
		Instructions:  in.instructions,
		History:       history,
		Tools:         in.tools,
		Role:          agent.RoleAssistant,
		Loaded:        in.loaded,
		Reasoning:     in.reasoning,
		ContextWindow: in.model.ContextWindow,
		OnEvent:       in.onEvent,
		Steering:      in.steering,
	}
}

func redactString(s string) string {
	out, _ := redact.String(s)
	return out
}

// run answers a started turn and retries once with less history after a first-turn overflow.
// The reply is stored even when ctx is cancelled; err says that storing it failed.
func (m *Module) run(ctx context.Context, user auth.User, t turn, content string, in *runInput, onCompact func()) (Message, error) {
	req := m.agentRequest(user, *in)
	var publication replyPublication
	req.OnEvent = func(event agent.Event) {
		if event.Type == agent.EventStepEnd {
			publication.observe(*event.Step)
		}
		if in.onEvent != nil {
			in.onEvent(event)
		}
	}
	req.OnStart = func(runID int64) {
		linkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
		defer cancel()
		tag, err := m.pool.Exec(linkCtx, `UPDATE assistant_messages SET run_id = $2 WHERE id = $1`, t.assistant.ID, runID)
		if err != nil {
			m.log.Error("link run to reply", "message", t.assistant.ID, "run", runID, "error", err)
		} else if tag.RowsAffected() == 0 {
			// The conversation was deleted between starting the run and linking its reply.
			if err := m.runner.DeleteRuns(linkCtx, m.pool, []int64{runID}); err != nil {
				m.log.Error("delete unlinked run", "run", runID, "error", err)
			}
		}
	}
	result, runErr := m.runner.Run(ctx, req)
	var retired agent.Result
	if runErr == nil && result.Steps == 1 && result.ErrorReason.Code == agent.ErrorContextTooLong && ctx.Err() == nil {
		retry := *in
		t.overflowed = true
		if err := m.prepareHistory(ctx, user, t, content, &retry, onCompact); err != nil {
			m.log.Error("prepare assistant history after overflow", "conversation", t.conversation.ID, "error", err)
		} else if ctx.Err() == nil && agent.EstimateTokens("", nil, retry.history) < agent.EstimateTokens("", nil, in.history) {
			if in.onEvent != nil {
				in.onEvent(agent.Event{Type: agent.EventRetry, Message: "请求超过模型的上下文窗口，已缩短对话历史并重试",
					Retry: &agent.Retry{Attempt: 1, Max: 1, Discard: true, Kind: "context_history"}})
			}
			req.History, req.Loaded = retry.history, retry.loaded
			retried, err := m.runner.Run(ctx, req)
			if err != nil {
				m.log.Error("retry assistant run after overflow", "conversation", t.conversation.ID, "error", err)
			} else {
				retired, result = result, retried
				*in = retry
			}
		}
		if ctx.Err() != nil && retired.RunID == 0 {
			result.Status = agent.StatusCancelled
		}
	}
	reply := m.settle(t.assistant, result, runErr, ctx.Err() != nil)
	if in.asking != nil && reply.Status == statusComplete {
		reply.Question = in.asking.question()
	}
	publication.settle(&reply)
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	return reply, m.save(saveCtx, t.conversation.ID, reply, in.truncated, retired)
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
	prior        []Message // earlier messages and platform notices kept when retrying
	content      string    // the user message to answer
	// overflowed: the reply being retried failed because the request was longer than the context
	// of the model, after the run had compressed what it could. The conversation is then compacted
	// before it is sent again, whatever its estimated size (see prepareHistory).
	overflowed bool
}

// begin stores the user message and the empty assistant message that the stream will fill.
func (m *Module) begin(ctx context.Context, user auth.User, id int64, modelName string, body sendRequest) (turn, error) {
	return m.startTurn(ctx, user, id, body.ModelID, modelName, "assistant.message", func(tx pgx.Tx, t *turn) error {
		var err error
		if t.prior, err = messages(ctx, tx, id); err != nil {
			return err
		}
		attached, err := body.attachment(t.prior, func(messageID int64) ([]uiPanel, error) {
			return readUIDisplays(ctx, tx, id, messageID, true)
		})
		if err != nil {
			return err
		}
		if err := skipQuestions(ctx, tx, id, t.prior); err != nil {
			return err
		}
		t.content = body.Content
		t.user, err = scanMessage(tx.QueryRow(ctx, `INSERT INTO assistant_messages (conversation_id, role, content, page_context) VALUES ($1, 'user', $2, $3)
			RETURNING `+messageColumns, id, body.Content, attached))
		return err
	})
}

// beginRetry removes the last non-notice reply, and its run, when it failed, was stopped or hit a limit, and
// stores the empty assistant message that answers the same user message again.
func (m *Module) beginRetry(ctx context.Context, user auth.User, id int64, modelID *int64, modelName string) (turn, error) {
	return m.startTurn(ctx, user, id, modelID, modelName, "assistant.message.retry", func(tx pgx.Tx, t *turn) error {
		all, err := messages(ctx, tx, id)
		if err != nil {
			return err
		}
		lastIndex := len(all) - 1
		for lastIndex >= 0 && isNotice(all[lastIndex]) {
			lastIndex--
		}
		userIndex := lastIndex - 1
		for userIndex >= 0 && isNotice(all[userIndex]) {
			userIndex--
		}
		if userIndex < 0 || all[lastIndex].Role != "assistant" || all[userIndex].Role != "user" {
			return errNotRetryable
		}
		last := all[lastIndex]
		if last.Status != statusFailed && last.Status != statusStopped && last.Status != statusLimit {
			return errNotRetryable
		}
		if last.RunID != nil {
			used, err := m.runner.Usage(ctx, []int64{*last.RunID})
			if err != nil {
				return fmt.Errorf("load run usage: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE assistant_conversations
				SET retired_input_tokens = retired_input_tokens + $2, retired_output_tokens = retired_output_tokens + $3
				WHERE id = $1`, id, used.InputTokens, used.OutputTokens); err != nil {
				return fmt.Errorf("retire run usage: %w", err)
			}
			if err := m.runner.DeleteRuns(ctx, tx, []int64{*last.RunID}); err != nil {
				return fmt.Errorf("delete run: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM assistant_messages WHERE id = $1`, last.ID); err != nil {
			return err
		}
		t.user, t.content = all[userIndex], all[userIndex].Content
		t.overflowed = last.ErrorCode == agent.ErrorContextTooLong
		t.prior = append(all[:userIndex:userIndex], all[userIndex+1:lastIndex]...)
		t.prior = append(t.prior, all[lastIndex+1:]...)
		return nil
	})
}

// startTurn runs add, which sets the user message of the turn, and stores the empty assistant
// message the stream will fill, in one transaction. The conversation row is locked so two sends
// cannot both see "no reply in progress".
func (m *Module) startTurn(ctx context.Context, user auth.User, id int64, modelID *int64, modelName, action string,
	add func(tx pgx.Tx, t *turn) error) (turn, error) {
	var t turn
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return t, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	if err := lockOwned(ctx, tx, user.ID, id); err != nil {
		return t, err
	}
	if m.replies.compacting(id) {
		return t, errCompacting
	}
	if err := expireStale(ctx, tx, id); err != nil {
		return t, err
	}
	if err := expireQuestions(ctx, tx, id); err != nil {
		return t, err
	}
	var busy bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_messages WHERE conversation_id = $1 AND status = 'streaming')`, id).Scan(&busy); err != nil {
		return t, err
	}
	if busy {
		return t, errBusy
	}
	if err := add(tx, &t); err != nil {
		return t, err
	}
	if err := resolveReportSelections(t.user.references, func(id, version int64) (pages.BlockLookup, error) {
		return pages.ReadBlockLookup(ctx, tx, user, id, version)
	}); err != nil {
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
		WHERE id = $1 RETURNING `+conversationColumns, id, modelID, autoTitle(t.content))); err != nil {
		return t, err
	}
	// The audit row says that a message was sent, never what it said.
	if err := auth.AuditIn(ctx, tx, user.Username, action, target(id)); err != nil {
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

// autoTitle uses the first line of the message and fits the report header.
func autoTitle(content string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(content), "\n")
	return clipReportTitle(strings.TrimSpace(line))
}

func clipReportTitle(title string) string {
	if utf8.RuneCountInString(title) > reportTitleLength {
		return textutil.ClipRunes(title, reportTitleLength-1)
	}
	return title
}

// abandon marks a reply that never started as stopped or failed, and returns it as stored.
func (m *Module) abandon(t turn, stopped bool) Message {
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	reply := t.assistant
	if stopped {
		reply.Status, reply.Error = statusStopped, ""
		reply.ErrorCode, reply.ErrorParams = "", nil
	} else {
		reply.Status, reply.Error = statusFailed, "服务器内部错误"
		reply.ErrorCode, reply.ErrorParams = errorCodeInternal, nil
	}
	if err := m.save(ctx, t.conversation.ID, reply, false, agent.Result{}); err != nil {
		m.log.Error("mark reply ended", "message", reply.ID, "error", err)
	}
	return reply
}

// save stores the outcome of a reply; truncated says whether older turns were left out of its history.
func (m *Module) save(ctx context.Context, conversationID int64, reply Message, truncated bool, retired agent.Result) error {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	if err := finishReply(ctx, tx, conversationID, reply, truncated); err != nil {
		return err
	}
	if retired.RunID != 0 {
		if _, err := tx.Exec(ctx, `UPDATE assistant_messages SET run_id = $2
			WHERE id = $1 AND run_id IS DISTINCT FROM $2`, reply.ID, reply.RunID); err != nil {
			return fmt.Errorf("link retried run to reply: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE assistant_conversations
			SET retired_input_tokens = retired_input_tokens + $2, retired_output_tokens = retired_output_tokens + $3
			WHERE id = $1`, conversationID, retired.Usage.InputTokens, retired.Usage.OutputTokens); err != nil {
			return fmt.Errorf("retire run usage: %w", err)
		}
		if err := m.runner.DeleteRuns(ctx, tx, []int64{retired.RunID}); err != nil {
			return fmt.Errorf("delete run: %w", err)
		}
	}
	if m.pages != nil {
		if err := indexPageRefs(ctx, tx, reply.ID, reply.RunID); err != nil {
			return fmt.Errorf("index page references: %w", err)
		}
	}
	return tx.Commit(ctx)
}

const (
	errorCodeInternal   = "internal"
	errorCodeSaveFailed = "save_failed"
	errorCodeNoAnswer   = "no_answer"

	noticeCodeLimitMaxDuration = "limit_max_duration"
	noticeCodeLimitMaxTokens   = "limit_max_tokens"
	noticeCodeLimitOther       = "limit_other"
)

// settle turns the outcome of a run into the final assistant message.
func (m *Module) settle(reply Message, result agent.Result, runErr error, cancelled bool) Message {
	reply.Error, reply.ErrorCode, reply.ErrorParams = "", "", nil
	if runErr != nil {
		if cancelled {
			reply.Status = statusStopped
			return reply
		}
		m.log.Error("assistant run could not start", "message", reply.ID, "error", runErr)
		reply.Status, reply.Error = statusFailed, "服务器内部错误"
		reply.ErrorCode = errorCodeInternal
		return reply
	}
	if result.RunID != 0 {
		runID := result.RunID
		reply.RunID = &runID
	}
	reply.Content, reply.Reasoning = result.Text, result.Reasoning
	switch result.Status {
	case agent.StatusCompleted:
		reply.Status = statusComplete
	case agent.StatusLimit:
		reply.Status = statusLimit
		reply.NoticeCode, reply.Notice = limitNotice(result.StopReason)
	case agent.StatusCancelled:
		reply.Status = statusStopped
	default:
		reply.Status = statusFailed
		reply.Error, reply.ErrorCode, reply.ErrorParams = result.Error, result.ErrorReason.Code, result.ErrorReason.Params
		if reply.Error == "" {
			reply.Error = "模型没有给出回答"
			reply.ErrorCode, reply.ErrorParams = errorCodeNoAnswer, nil
		}
	}
	return reply
}

func limitNotice(reason string) (string, string) {
	const tail = "以上内容基于已取得的信息，可能不完整；可以缩小问题范围后再问一次。"
	switch reason {
	case agent.StopMaxDuration:
		return noticeCodeLimitMaxDuration, "这次回复超过了允许的总时长，" + tail
	case agent.StopMaxTokens:
		return noticeCodeLimitMaxTokens, "模型的回答在长度上限处被截断，" + tail
	default:
		return noticeCodeLimitOther, "这次回复触到了运行上限，" + tail
	}
}

// forward turns an engine event into a stream event.
func forward(s *stream, e agent.Event) {
	switch e.Type {
	case agent.EventText:
		s.send("text", map[string]any{"delta": e.Delta, "parent_step_id": e.ParentStepID})
	case agent.EventThinking:
		s.send("thinking", map[string]any{"delta": e.Delta, "parent_step_id": e.ParentStepID})
	case agent.EventStepStart, agent.EventStepEnd:
		step := publicStep(*e.Step)
		step.Result, step.FullResult = "", "" // fetched with the step when its row is opened
		s.send(e.Type, map[string]any{"step": step})
		if receipt, ok := pageReceipt(*e.Step); ok {
			s.send("page", receipt)
		}
	case agent.EventNotice:
		s.send("notice", map[string]string{"message": e.Message})
	case agent.EventRetry:
		s.send("retry", map[string]any{"message": e.Message, "retry": e.Retry, "parent_step_id": e.ParentStepID})
	}
}

// usage is the token use of a conversation as the console shows it.
type usage struct {
	InputTokens   int `json:"input_tokens"`  // the whole conversation
	OutputTokens  int `json:"output_tokens"` // the whole conversation
	ContextTokens int `json:"context_tokens"`
	ContextWindow int `json:"context_window"` // of the model in use; 0 when not known
	// Parts is the context split by part, in estimated tokens; nil when the provider reported no usage.
	Parts            *agent.ContextParts `json:"parts"`
	TruncatedHistory bool                `json:"truncated_history"`
	// Compaction is how far the conversation has been summarized; nil when it never was. The tokens
	// of the summaries are in the totals above as well.
	Compaction *usageCompaction `json:"compaction"`
}

// usage sums the runs of the conversation, including tokens of runs replaced by retries even when
// no runs remain. The context is that of the latest finished run with one, and its parts are the
// byte sizes scaled to its token count.
func (m *Module) usage(ctx context.Context, conversationID int64, window int, truncated bool) (usage, error) {
	u := usage{ContextWindow: window, TruncatedHistory: truncated}
	if err := m.pool.QueryRow(ctx, `SELECT retired_input_tokens, retired_output_tokens
		FROM assistant_conversations WHERE id = $1`, conversationID).Scan(&u.InputTokens, &u.OutputTokens); err != nil {
		return u, err
	}
	compacted, err := m.compactionUsage(ctx, conversationID)
	if err != nil {
		return u, err
	}
	if u.Compaction = compacted; compacted != nil {
		u.InputTokens += compacted.SpentInputTokens
		u.OutputTokens += compacted.SpentOutputTokens
	}
	ids, err := runIDs(ctx, m.pool, conversationID)
	if err != nil || len(ids) == 0 {
		return u, err
	}
	sum, err := m.runner.Usage(ctx, ids)
	if err != nil {
		return u, err
	}
	u.InputTokens += sum.InputTokens
	u.OutputTokens += sum.OutputTokens
	u.ContextTokens = sum.ContextTokens
	p := sum.ContextParts
	history := p.History + p.Prefetch + p.Thinking
	if total := p.System + p.Tools + history + p.ToolResults; sum.ContextTokens > 0 && total > 0 {
		scale := func(bytes int) int { return bytes * sum.ContextTokens / total }
		u.Parts = &agent.ContextParts{System: scale(p.System), Tools: scale(p.Tools), History: scale(history), ToolResults: scale(p.ToolResults)}
	}
	return u, nil
}

// toolNote lists the tools an earlier reply used, with their one-line summaries, so a follow-up
// question has the context without the full results, and what the user added while it ran: those
// words shaped the reply and are part of the conversation.
//
// The note goes with the assistant message of that reply, on purpose, the user's added words too:
// they are history that explains the reply, not a new question, and replayed as messages of their
// own they would make two user messages in a row (the question, then the words added while it was
// answered), which providers reject or merge.
func toolNote(steps []agent.Step) string {
	var notes, steers []string
	for _, s := range steps {
		if s.Kind == agent.StepSteer && s.ParentStepID == nil {
			if text := strings.TrimSpace(s.Text); text != "" {
				steers = append(steers, text)
			}
			continue
		}
		if (s.Kind != agent.StepTool && s.Kind != agent.StepDelegate) || s.Status != agent.StepOK || s.Name == agent.LoadToolsName || s.Name == agent.SearchToolsName || len(notes) >= maxToolNotes {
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
	var out string
	if len(steers) > 0 {
		out += "\n\n（这一轮进行中用户补充过：" + strings.Join(steers, "；") + "）"
	}
	if len(notes) > 0 {
		out += "\n\n（这一轮调用过的工具：" + strings.Join(notes, "；") + "）"
	}
	return out
}

// writeTimeout bounds one write to the stream: a browser that stops reading must not hold the run.
const writeTimeout = 10 * time.Second

// stream writes server-sent events from the agent loop and the keepalive goroutine.
// A broken connection drops subsequent events while the reply continues to its stored outcome.
type stream struct {
	mu     sync.Mutex
	ctx    context.Context
	w      http.ResponseWriter
	rc     *http.ResponseController
	broken bool
}

func newStream(ctx context.Context, w http.ResponseWriter) *stream {
	rc := http.NewResponseController(w)
	s := &stream{ctx: ctx, w: w, rc: rc}
	if ctx.Err() != nil {
		return s
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	w.WriteHeader(http.StatusOK)
	s.broken = rc.Flush() != nil
	return s
}

func (s *stream) write(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken || s.ctx.Err() != nil {
		return
	}
	_ = s.rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := s.w.Write([]byte(text)); err != nil {
		s.broken = true
		return
	}
	s.broken = s.rc.Flush() != nil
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
