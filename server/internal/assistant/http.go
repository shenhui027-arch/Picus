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
	"picus/internal/auth"
	"picus/internal/httpapi"
)

const maxTitleLength = 100

func target(id int64) string { return "assistant_conversation:" + strconv.FormatInt(id, 10) }

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteError(w, http.StatusNotFound, "会话不存在")
		return 0, false
	}
	return id, true
}

// failed answers for err and reports whether there was one.
func (m *Module) failed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errNotFound):
		httpapi.WriteError(w, http.StatusNotFound, "会话不存在")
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
			httpapi.WriteError(w, http.StatusBadRequest, "limit 必须在 1 到 100 之间")
			return
		}
		limit = n
	}
	items, total, err := conversations(r.Context(), m.pool, user.ID, limit)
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

func (m *Module) detail(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	c, err := conversation(ctx, m.pool, user.ID, id)
	if m.failed(w, r, err) {
		return
	}
	if err := expireStale(ctx, m.pool, id); m.failed(w, r, err) {
		return
	}
	items, err := messages(ctx, m.pool, id)
	if m.failed(w, r, err) {
		return
	}
	if items == nil {
		items = []Message{}
	}
	for i := range items {
		if err := m.attachSteps(ctx, &items[i]); m.failed(w, r, err) {
			return
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"conversation": c, "messages": items})
}

// attachSteps gives an assistant message the steps of its run (an empty list when it has none).
func (m *Module) attachSteps(ctx context.Context, msg *Message) error {
	if msg.Role != "assistant" {
		return nil
	}
	steps := []agent.Step{}
	if msg.RunID != nil {
		found, err := m.runner.Steps(ctx, *msg.RunID)
		if err != nil {
			return fmt.Errorf("load steps of run %d: %w", *msg.RunID, err)
		}
		if found != nil {
			steps = found
		}
	}
	msg.Steps = &steps
	return nil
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
		httpapi.WriteError(w, http.StatusBadRequest, fmt.Sprintf("标题不能为空，且不超过 %d 个字", maxTitleLength))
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
	err = m.deleteIn(ctx, tx, user, id)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if m.failed(w, r, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) deleteIn(ctx context.Context, tx pgx.Tx, user auth.User, id int64) error {
	// The row lock keeps a concurrent send from adding messages while the runs are collected.
	var owned int64
	if err := tx.QueryRow(ctx, `SELECT id FROM assistant_conversations WHERE id = $1 AND user_id = $2 FOR UPDATE`, id, user.ID).Scan(&owned); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		return err
	}
	rows, err := tx.Query(ctx, `SELECT run_id FROM assistant_messages WHERE conversation_id = $1 AND run_id IS NOT NULL`, id)
	if err != nil {
		return err
	}
	var runIDs []int64
	for rows.Next() {
		var runID int64
		if err := rows.Scan(&runID); err != nil {
			rows.Close()
			return err
		}
		runIDs = append(runIDs, runID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(runIDs) > 0 {
		if err := m.runner.DeleteRuns(ctx, tx, runIDs); err != nil {
			return fmt.Errorf("delete runs: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM assistant_messages WHERE conversation_id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM assistant_conversations WHERE id = $1`, id); err != nil {
		return err
	}
	return auth.AuditIn(ctx, tx, user.Username, "assistant.conversation.delete", target(id))
}

type toolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	MinRole     string `json:"min_role"`
}

// minRole is the role a tool needs; a tool that names none is open to everyone.
func minRole(t agent.Tool) string {
	if t.MinRole == "" {
		return "viewer"
	}
	return t.MinRole
}

func (m *Module) tools(w http.ResponseWriter, r *http.Request, user auth.User) {
	tools, _, problems := m.toolbox.Collect(r.Context())
	for _, problem := range problems {
		m.log.Warn("tool source unavailable", "error", problem)
	}
	items := []toolInfo{}
	for _, t := range tools {
		if user.Can(minRole(t)) {
			items = append(items, toolInfo{Name: t.Name, Description: t.Description, Source: t.Source, MinRole: minRole(t)})
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}
