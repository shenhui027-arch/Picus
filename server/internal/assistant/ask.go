package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

// Refusals of Ask the caller can explain to the person; llm.ErrNoModel is passed through as well.
var (
	ErrBusy     = errBusy
	ErrTooMany  = errors.New("too many replies are being generated")
	ErrNotFound = errNotFound
)

// AskRequest is one question asked away from the console (the IM bot).
type AskRequest struct {
	// ConversationID continues a conversation of the user; 0 starts a new one.
	ConversationID int64
	// Content is the question as the person wrote it: stored, and shown in the console.
	Content string
	// Framed, when set, is what the model reads in place of Content: the same question marked as
	// data from outside.
	Framed string
	// Instructions is added to the instructions of the run. It comes from the server.
	Instructions string
	Language     string // "zh-CN" when empty
}

// AskResult is the reply. Status is "complete", "limit", "stopped" or "failed".
type AskResult struct {
	ConversationID int64
	Status         string
	Text           string
	Notice         string // set with "limit"
	Error          string // set with "failed"
}

// Ask answers one question as user and returns when the reply is stored. It is the console's chat
// without the stream: the same model, the same read-only tools filtered by the role of user, the
// same limits. The reply never gets propose_action: nothing is started from outside the console.
func (m *Module) Ask(ctx context.Context, user auth.User, req AskRequest) (AskResult, error) {
	language, ok := languages[req.Language]
	if !ok {
		language = languages["zh-CN"]
	}
	client, model, err := m.pickModel(ctx, nil)
	if err != nil {
		return AskResult{}, err
	}
	tools, instructions, problems := m.toolbox.Collect(ctx)
	for _, problem := range problems {
		m.log.Warn("tool source unavailable", "error", problem)
	}
	if !m.replies.acquire(user.ID) {
		return AskResult{}, ErrTooMany
	}
	defer m.replies.release(user.ID)

	id := req.ConversationID
	if id == 0 {
		if id, err = m.newConversation(ctx, user); err != nil {
			return AskResult{}, err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer m.replies.untrack(m.replies.track(id, cancel))

	turn, err := m.begin(ctx, user, id, req.Content, nil, model.Name)
	if err != nil {
		return AskResult{}, err
	}
	asked := req.Content
	if req.Framed != "" {
		asked = req.Framed
	}
	history, truncated, err := m.history(ctx, turn.prior, asked, model.ContextWindow)
	if err != nil {
		m.abandon(turn, ctx.Err() != nil)
		return AskResult{}, err
	}
	result, runErr := m.runner.Run(ctx, agent.Request{
		Kind:          agent.KindChat,
		User:          user,
		Model:         client,
		ModelName:     model.Name,
		Instructions:  strings.TrimSpace(instructions + "\n\n" + language + "\n\n" + req.Instructions),
		History:       history,
		Tools:         tools,
		ContextWindow: model.ContextWindow,
		OnStart: func(runID int64) {
			linkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
			defer cancel()
			if _, err := m.pool.Exec(linkCtx, `UPDATE assistant_messages SET run_id = $2 WHERE id = $1`, turn.assistant.ID, runID); err != nil {
				m.log.Error("link run to reply", "message", turn.assistant.ID, "run", runID, "error", err)
			}
		},
	})
	reply := m.settle(turn.assistant, result, runErr, ctx.Err() != nil)
	saveCtx, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancelSave()
	if err := m.save(saveCtx, id, reply, truncated); err != nil {
		return AskResult{}, fmt.Errorf("store assistant reply: %w", err)
	}
	return AskResult{ConversationID: id, Status: reply.Status, Text: reply.Content, Notice: reply.Notice, Error: reply.Error}, nil
}

// newConversation creates an empty conversation of user and returns its id.
func (m *Module) newConversation(ctx context.Context, user auth.User) (int64, error) {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	c, err := scanConversation(tx.QueryRow(ctx,
		`INSERT INTO assistant_conversations (user_id) VALUES ($1) RETURNING `+conversationColumns, user.ID))
	if err != nil {
		return 0, err
	}
	if err := auth.AuditIn(ctx, tx, user.Username, "assistant.conversation.create", target(c.ID)); err != nil {
		return 0, err
	}
	return c.ID, tx.Commit(ctx)
}
