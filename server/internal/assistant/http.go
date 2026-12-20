package assistant

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
)

const maxTitleLength = 100

func target(id int64) string { return "assistant_conversation:" + strconv.FormatInt(id, 10) }

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return httpapi.PathID(w, r, "id", "assistant.not_found", "会话不存在")
}

// failed answers for err and reports whether there was one.
func (m *Module) failed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assistant.not_found", "会话不存在")
	case errors.Is(err, errQuestionNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assistant.question_not_found", "这条消息没有提问")
	case errors.Is(err, errQuestionExpired):
		httpapi.WriteErrorCode(w, http.StatusConflict, "assistant.question_expired", "这个问题已过期，请直接发消息继续")
	case errors.Is(err, errQuestionClosed):
		httpapi.WriteErrorCode(w, http.StatusConflict, "assistant.question_closed", "这个问题已经回答过或被跳过")
	case errors.Is(err, errOptionInvalid):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.option_invalid", "没有这个选项")
	default:
		httpapi.Fail(m.log, w, r, err)
	}
	return true
}

func (m *Module) list(w http.ResponseWriter, r *http.Request, user auth.User) {
	limit := 20
	if value := r.URL.Query().Get("limit"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 100 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.limit_invalid", "limit 必须在 1 到 100 之间")
			return
		}
		limit = n
	}
	items, total, err := m.SearchConversations(r.Context(), user, "", limit)
	if m.failed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

// create ignores the body: a new conversation has nothing to configure yet.
func (m *Module) create(w http.ResponseWriter, r *http.Request, user auth.User) {
	ctx := r.Context()
	tx, err := m.pool.Begin(ctx)
	if m.failed(w, r, err) {
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	c, err := scanConversation(tx.QueryRow(ctx,
		`INSERT INTO assistant_conversations (user_id) VALUES ($1) RETURNING `+conversationColumns, user.ID))
	if err == nil {
		err = auth.AuditIn(ctx, tx, user.Username, "assistant.conversation.create", target(c.ID))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if m.failed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, c)
}

// Paging of the messages of a conversation.
const (
	defaultMessagePage = 30
	maxMessagePage     = 100
)

// detail answers one page of messages, the newest first by default and older ones with before
// (a message id); the page itself is in time order, and has_more says whether older ones remain.
// The steps of the messages come without their result text: GET /steps/{id} gives one in full.
func (m *Module) detail(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	var before int64
	if query.Has("before") {
		value, err := strconv.ParseInt(query.Get("before"), 10, 64)
		if err != nil || value <= 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.before_invalid", "before 必须是消息 id")
			return
		}
		before = value
	}
	limit := defaultMessagePage
	if query.Has("limit") {
		value, err := strconv.Atoi(query.Get("limit"))
		if err != nil || value < 1 || value > maxMessagePage {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.limit_invalid", "limit 必须在 1 到 100 之间")
			return
		}
		limit = value
	}
	ctx := r.Context()
	c, err := conversation(ctx, m.pool, user.ID, id)
	if m.failed(w, r, err) {
		return
	}
	if err := expireStale(ctx, m.pool, id); m.failed(w, r, err) {
		return
	}
	if err := expireQuestions(ctx, m.pool, id); m.failed(w, r, err) {
		return
	}
	rows, err := m.pool.Query(ctx, `SELECT `+messageColumns+` FROM assistant_messages
		WHERE conversation_id = $1 AND ($2 = 0 OR id < $2) ORDER BY id DESC LIMIT $3`, id, before, limit+1)
	if m.failed(w, r, err) {
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Message, error) {
		return scanMessage(row)
	})
	if m.failed(w, r, err) {
		return
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	if items == nil {
		items = []Message{}
	}
	if err := m.attachSteps(ctx, items); m.failed(w, r, err) {
		return
	}
	use, err := m.conversationUsage(ctx, c)
	if m.failed(w, r, err) {
		return
	}
	for i := range items {
		items[i] = items[i].public()
	}
	response := map[string]any{"conversation": c, "messages": items, "has_more": hasMore, "usage": use}
	if before == 0 {
		// Only with the newest page, like the usage: the summaries are few and cover the older pages.
		compactions, err := m.compactions(ctx, id)
		if m.failed(w, r, err) {
			return
		}
		response["compactions"] = compactions
	}
	httpapi.WriteJSON(w, http.StatusOK, response)
}

// conversationUsage is the usage of a conversation against the window of the model it uses now
// (its own, or the default for chat), with whether its latest reply had to leave turns out.
// The window is read without opening a key; a model lookup error leaves it unknown (0).
func (m *Module) conversationUsage(ctx context.Context, c Conversation) (usage, error) {
	window := 0
	var id int64
	var err error
	if c.ModelID != nil {
		id = *c.ModelID
	} else {
		id, err = m.models.DefaultID(ctx, llm.PurposeChat)
	}
	if err == nil {
		if model, err := m.models.Model(ctx, id); err == nil {
			window = model.ContextWindow
		}
	}
	var truncated bool
	err = m.pool.QueryRow(ctx, `SELECT COALESCE((SELECT truncated_history FROM assistant_messages
		WHERE conversation_id = $1 AND role = 'assistant' ORDER BY id DESC LIMIT 1), false)`, c.ID).Scan(&truncated)
	if err != nil {
		return usage{}, err
	}
	return m.usage(ctx, c.ID, window, truncated)
}

// attachSteps gives every assistant message the steps of its run, without their result text (an
// empty list when it has none). The steps of all the messages are read in one query.
func (m *Module) attachSteps(ctx context.Context, msgs []Message) error {
	var runIDs []int64
	for _, msg := range msgs {
		if msg.Role == "assistant" && msg.RunID != nil {
			runIDs = append(runIDs, *msg.RunID)
		}
	}
	byRun := map[int64][]agent.Step{}
	if len(runIDs) > 0 {
		found, err := m.runner.Summaries(ctx, runIDs)
		if err != nil {
			return fmt.Errorf("load steps of replies: %w", err)
		}
		if err := loadUIPresentations(ctx, m.pool, found); err != nil {
			return err
		}
		for _, step := range found {
			if step.Name == agenttools.PublishPageName && step.Status == agent.StepOK {
				continue
			}
			byRun[step.RunID] = append(byRun[step.RunID], publicStep(step))
		}
	}
	for i := range msgs {
		if msgs[i].Role != "assistant" {
			continue
		}
		steps := []agent.Step{}
		if msgs[i].RunID != nil {
			steps = append(steps, byRun[*msgs[i].RunID]...)
			// A failed final write can leave just the start record. Do not
			// resurrect a spinner in the final message or on history reload.
			if msgs[i].Status != statusStreaming {
				for j := range steps {
					step := &steps[j]
					if step.Kind == agent.StepTool && step.Name == showUITool && step.Status == agent.StepRunning {
						step.Status, step.Error = agent.StepError, "界面未完成保存，无法显示"
						step.Arguments = nil
					}
				}
			}
		}
		msgs[i].Steps = &steps
	}
	return nil
}

// step answers one step with its result, when it belongs to a conversation of this user.
func (m *Module) step(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assistant.step_not_found", "步骤不存在")
		return
	}
	ctx := r.Context()
	step, err := m.runner.Step(ctx, id)
	if errors.Is(err, agent.ErrNoStep) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assistant.step_not_found", "步骤不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	var owned bool
	err = m.pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM assistant_messages m JOIN assistant_conversations c ON c.id = m.conversation_id
		WHERE m.run_id = $1 AND c.user_id = $2)`, step.RunID, user.ID).Scan(&owned)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if !owned {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assistant.step_not_found", "步骤不存在")
		return
	}
	steps := []agent.Step{step}
	if m.failed(w, r, loadUIPresentations(ctx, m.pool, steps)) {
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"step": publicStep(steps[0])})
}

// stepThinking gives the stored thinking text of one model turn of the user's own conversation, on
// request: it is in no list, and its opaque state never leaves the server.
func (m *Module) stepThinking(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assistant.step_not_found", "步骤不存在")
		return
	}
	ctx := r.Context()
	var runID int64
	err = m.pool.QueryRow(ctx, `SELECT s.run_id FROM agent_steps s
		WHERE s.id = $1 AND s.kind = 'model' AND EXISTS (
			SELECT 1 FROM assistant_messages m JOIN assistant_conversations c ON c.id = m.conversation_id
			WHERE m.run_id = s.run_id AND c.user_id = $2)`, id, user.ID).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assistant.step_not_found", "步骤不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	thinking, err := m.runner.RunThinking(ctx, runID, id)
	if errors.Is(err, agent.ErrNoStep) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assistant.step_not_found", "步骤不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, thinking)
}

func (m *Module) rename(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" || utf8.RuneCountInString(title) > maxTitleLength {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assistant.title_invalid", fmt.Sprintf("标题不能为空，且不超过 %d 个字", maxTitleLength))
		return
	}
	ctx := r.Context()
	tx, err := m.pool.Begin(ctx)
	if m.failed(w, r, err) {
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	c, err := scanConversation(tx.QueryRow(ctx, `UPDATE assistant_conversations SET title = $3, updated_at = now()
		WHERE id = $1 AND user_id = $2 RETURNING `+conversationColumns, id, user.ID, title))
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNotFound
	}
	if err == nil {
		err = auth.AuditIn(ctx, tx, user.Username, "assistant.conversation.rename", target(id))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if m.failed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, c)
}

func (m *Module) remove(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := m.pool.Begin(ctx)
	if m.failed(w, r, err) {
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	if m.failed(w, r, m.deleteConversation(ctx, tx, user, id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) deleteConversation(ctx context.Context, tx pgx.Tx, user auth.User, id int64) error {
	// The row lock keeps a concurrent send from adding messages while the runs are collected.
	if err := lockOwned(ctx, tx, user.ID, id); err != nil {
		return err
	}
	// Take the run IDs from the deleted rows so a concurrent link is either returned here or
	// sees that its message disappeared and removes its own run.
	rows, err := tx.Query(ctx, `WITH deleted AS (
		DELETE FROM assistant_messages WHERE conversation_id = $1 RETURNING run_id
	) SELECT run_id FROM deleted WHERE run_id IS NOT NULL`, id)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		if err := m.runner.DeleteRuns(ctx, tx, ids); err != nil {
			return fmt.Errorf("delete runs: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM assistant_conversations WHERE id = $1`, id); err != nil {
		return err
	}
	if err := auth.AuditIn(ctx, tx, user.Username, "assistant.conversation.delete", target(id)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	m.replies.stop(id)
	return nil
}

type toolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	MinRole     string `json:"min_role"`
	Mode        string `json:"mode"`
}

// minRole is the role a tool needs; a tool that names none is open to everyone.
func minRole(t agent.Tool) string {
	if t.MinRole == "" {
		return "viewer"
	}
	return t.MinRole
}

func (m *Module) tools(w http.ResponseWriter, r *http.Request, user auth.User) {
	ctx, query := r.Context(), r.URL.Query()
	var id int64
	if query.Has("conversation_id") {
		var err error
		id, err = strconv.ParseInt(query.Get("conversation_id"), 10, 64)
		if err != nil || id <= 0 {
			m.failed(w, r, errNotFound)
			return
		}
		conv, err := conversation(ctx, m.pool, user.ID, id)
		if m.failed(w, r, err) {
			return
		}
		user = capped(user, conv)
	}
	tools, _, problems := m.toolbox.Collect(ctx)
	tools = m.replyTools(ctx, tools, user, id, "", query.Get("use_knowledge") != "false", &asking{})
	for _, problem := range problems {
		m.log.Warn("tool source unavailable", "error", problem)
	}
	items := []toolInfo{}
	for _, t := range tools {
		role := minRole(t)
		if !user.Can(role) {
			continue
		}
		mode := "read"
		switch {
		case t.FilesApproval:
			mode = "approval"
		case t.Name == askUserTool || t.Name == showUITool:
			mode = "interaction"
		}
		items = append(items, toolInfo{Name: t.Name, Description: t.Description, Source: t.Source, MinRole: role, Mode: mode})
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}
