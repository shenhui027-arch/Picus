package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/llm"
	"picus/internal/pages"
)

var (
	errNotFound = errors.New("conversation not found")
	errBusy     = errors.New("a reply is still being generated")
	// errNotRetryable: the last message is not a reply that failed, was stopped or hit a limit.
	errNotRetryable = errors.New("the last reply cannot be retried")
)

// staleAfter is how long a message may stay "streaming". A reply that is still that way after this
// belongs to a process that died; it is shown as stopped.
const staleAfter = 15 * time.Minute

// Message statuses.
const (
	statusComplete  = "complete"
	statusStreaming = "streaming"
	statusStopped   = "stopped"
	statusFailed    = "failed"
	statusLimit     = "limit"
)

// db is what a pool and a transaction have in common.
type db interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Conversation is one chat of one user.
type Conversation struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	ModelID   *int64    `json:"model_id"`
	RoleCap   string    `json:"role_cap"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Message is one turn. Steps is set on assistant messages only, so a user message has no key.
type Message struct {
	ID          int64           `json:"id"`
	Role        string          `json:"role"`
	Content     string          `json:"content"`
	Status      string          `json:"status"`
	Error       string          `json:"error"`
	Notice      string          `json:"notice"`
	NoticeCode  string          `json:"notice_code,omitempty"`
	ErrorCode   string          `json:"error_code,omitempty"`
	ErrorParams map[string]any  `json:"error_params,omitempty"`
	ModelName   string          `json:"model_name"`
	RunID       *int64          `json:"run_id"`
	CreatedAt   time.Time       `json:"created_at"`
	Steps       *[]agent.Step   `json:"steps,omitempty"`
	Pages       []pages.Receipt `json:"pages,omitempty"`
	Context     *pageContext    `json:"context,omitempty"`
	Selection   *uiSelection    `json:"selection,omitempty"`
	Selections  []uiSelection   `json:"selections,omitempty"`
	// The frozen selection is model context only. Never return it with the message.
	selectedData json.RawMessage
	references   []selectionEvidence
	// Question is set on a reply that ended by asking the person (ask_user).
	Question *Question `json:"question,omitempty"`
	// Reasoning is the thinking of a reply's last model turn, which goes back with the reply on later
	// turns where the model's profile says so. Loaded for the history only (messages); it never
	// leaves the server: no JSON, no logs.
	Reasoning *llm.Reasoning `json:"-"`
}

func isNotice(m Message) bool {
	return m.Role == "assistant" && m.RunID == nil && m.ModelName == ""
}

const conversationColumns = `id, title, model_id, role_cap, created_at, updated_at`
const messageColumns = `id, role, content, status, error, notice, model_name, run_id, created_at, question, notice_code, error_code, error_params, page_receipts, page_context`

func scanConversation(row pgx.Row) (Conversation, error) {
	var c Conversation
	err := row.Scan(&c.ID, &c.Title, &c.ModelID, &c.RoleCap, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

// scanMessage reads the messageColumns of a row, then into extra any columns selected after them.
func scanMessage(row pgx.Row, extra ...any) (Message, error) {
	var m Message
	var stored *storedContext
	err := row.Scan(append([]any{&m.ID, &m.Role, &m.Content, &m.Status, &m.Error, &m.Notice, &m.ModelName, &m.RunID, &m.CreatedAt, &m.Question,
		&m.NoticeCode, &m.ErrorCode, &m.ErrorParams, &m.Pages, &stored}, extra...)...)
	if stored != nil {
		if stored.Kind != "" {
			m.Context = &stored.pageContext
		}
		m.Selection, m.selectedData = stored.Selection, stored.Data
		m.references = stored.References
		for _, item := range stored.References {
			m.Selections = append(m.Selections, item.Ref)
		}
	}
	return m, err
}

// conversation loads a conversation of this user; anyone else's looks like a missing one.
func conversation(ctx context.Context, q db, userID, id int64) (Conversation, error) {
	c, err := scanConversation(q.QueryRow(ctx,
		`SELECT `+conversationColumns+` FROM assistant_conversations WHERE id = $1 AND user_id = $2`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, errNotFound
	}
	return c, err
}

// SearchConversations 在调用者自己的会话中检索标题，limit 为 0 时只统计总数。
func (m *Module) SearchConversations(ctx context.Context, user auth.User, keyword string, limit int) ([]Conversation, int, error) {
	const where = ` FROM assistant_conversations WHERE user_id = $1
		AND ($2::text = '' OR id::text = $2 OR strpos(lower(title), lower($2)) > 0)`
	var total int
	if err := m.pool.QueryRow(ctx, `SELECT count(*)`+where, user.ID, keyword).Scan(&total); err != nil {
		return nil, 0, err
	}
	if limit == 0 {
		return nil, total, nil
	}
	rows, err := m.pool.Query(ctx, `SELECT `+conversationColumns+where+` ORDER BY updated_at DESC, id DESC LIMIT $3`, user.ID, keyword, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []Conversation{}
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, c)
	}
	return items, total, rows.Err()
}

// messages loads the whole conversation as a reply's history is made of it: with the thinking of
// the replies, which nothing shown to people loads.
func messages(ctx context.Context, q db, conversationID int64) ([]Message, error) {
	rows, err := q.Query(ctx, `SELECT `+messageColumns+`, reasoning_text, reasoning_state
		FROM assistant_messages WHERE conversation_id = $1 ORDER BY id`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Message
	for rows.Next() {
		var text *string
		var state []byte
		m, err := scanMessage(rows, &text, &state)
		if err != nil {
			return nil, err
		}
		m.Reasoning = agent.ReasoningFrom(text, state)
		items = append(items, m)
	}
	return items, rows.Err()
}

// runIDs lists the runs behind the replies of a conversation.
func runIDs(ctx context.Context, q db, conversationID int64) ([]int64, error) {
	rows, err := q.Query(ctx, `SELECT run_id FROM assistant_messages WHERE conversation_id = $1 AND run_id IS NOT NULL`, conversationID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// expireStale marks replies that have been "streaming" for too long as stopped.
func expireStale(ctx context.Context, q db, conversationID int64) error {
	_, err := q.Exec(ctx, `UPDATE assistant_messages
		SET status = 'stopped', notice = '这条回复被中断了（服务重启或生成超时），已有的内容仅供参考', notice_code = ''
		WHERE conversation_id = $1 AND status = 'streaming' AND created_at < now() - make_interval(secs => $2)`,
		conversationID, staleAfter.Seconds())
	return err
}

// MarkInterrupted closes the replies that were still streaming when the server last stopped:
// nothing is producing them any more, and left as they are they would keep their conversations
// busy until they go stale. Call it once at startup.
func (m *Module) MarkInterrupted(ctx context.Context) error {
	_, err := m.pool.Exec(ctx, `UPDATE assistant_messages
		SET status = 'stopped', notice = '这条回复被中断了（服务重启），已有的内容仅供参考', notice_code = ''
		WHERE status = 'streaming'`)
	return err
}

// finishReply stores the outcome of a reply and bumps the conversation. The run_id is not written
// here: OnStart links the run as soon as it exists.
func finishReply(ctx context.Context, q db, conversationID int64, m Message, truncated bool) error {
	// Take the conversation lock before changing messages, in the same order as deletion.
	if _, err := q.Exec(ctx, `UPDATE assistant_conversations SET updated_at = now() WHERE id = $1`, conversationID); err != nil {
		return err
	}
	reasoningText, reasoningState := agent.ReasoningParams(m.Reasoning)
	_, err := q.Exec(ctx, `UPDATE assistant_messages
		SET content = $2, status = $3, error = $4, notice = $5, model_name = $6, truncated_history = $7, question = $8,
		    notice_code = $9, error_code = $10, error_params = $11, reasoning_text = $12, reasoning_state = $13 WHERE id = $1`,
		m.ID, m.Content, m.Status, m.Error, m.Notice, m.ModelName, truncated, m.Question, m.NoticeCode, m.ErrorCode, m.ErrorParams,
		reasoningText, reasoningState)
	return err
}

// PostNotice appends a complete platform-written assistant message and bumps the conversation.
// The next turn carries it in history like any other reply.
// A notice has role assistant, no run_id and an empty model_name; retries recognize it by these fields.
func (m *Module) PostNotice(ctx context.Context, conversationID int64, content string) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE assistant_conversations SET updated_at = now() WHERE id = $1`, conversationID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		if _, err := tx.Exec(ctx, `INSERT INTO assistant_messages (conversation_id, role, content, status, model_name)
			VALUES ($1, 'assistant', $2, 'complete', '')`, conversationID, content); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, "system", "assistant.notice", target(conversationID))
	})
}
