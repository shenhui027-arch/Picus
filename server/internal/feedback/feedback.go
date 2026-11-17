// Package feedback keeps what people say of the AI's output: a reply in a conversation or an
// investigation report was useful or not, with an optional correction. It is stored in the
// platform's PostgreSQL (table ai_feedback), one per person and object; giving it again replaces it.
//
// A correction is what people know better, so it is not left in the table: an operator's "not useful"
// on a report with a correction becomes a rejected-conclusion case in the knowledge base, which the
// similar_incidents tool of later investigations finds with its lesson; a "not useful" reply with a
// correction becomes a candidate for the site notes, which an administrator merges or dismisses.
// Taking the feedback back, or changing it, withdraws what it left.
package feedback

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/knowledge"
)

// MaxCorrectionRunes is how long a correction may be, in characters.
const MaxCorrectionRunes = 1000

// Conversations tells whose conversations and replies are whose (assistant.Module).
type Conversations interface {
	OwnsReply(ctx context.Context, user auth.User, messageID int64) (bool, error)
	OwnsConversation(ctx context.Context, user auth.User, conversationID int64) (bool, error)
}

// Reports reads the investigation reports (investigate.Module).
type Reports interface {
	HasReport(ctx context.Context, id int64) (bool, error)
	// CorrectionCase is the rejected-conclusion case a correction of report id makes; false when
	// the report concluded no root cause.
	CorrectionCase(ctx context.Context, id int64, correction, by string) (knowledge.InvestigationCase, bool, error)
}

// CaseStore keeps the cases corrections of reports make (knowledge.Module).
type CaseStore interface {
	SaveInvestigationCase(ctx context.Context, user auth.User, in knowledge.InvestigationCase) (knowledge.Document, error)
	WithdrawFeedbackCase(ctx context.Context, user auth.User, reportID, feedbackID int64) error
}

// NoteCandidates keeps the corrections of replies proposed for the site notes (sitenotes.Module),
// in the transaction that records the feedback.
type NoteCandidates interface {
	ProposeIn(ctx context.Context, tx pgx.Tx, feedbackID int64, user auth.User, content string) error
	WithdrawIn(ctx context.Context, tx pgx.Tx, feedbackID int64) error
}

// Deps are the modules feedback works with.
type Deps struct {
	Conversations Conversations
	Reports       Reports
	Cases         CaseStore
	Notes         NoteCandidates
}

// Feedback is one person's word on one reply or report, as the API returns it.
type Feedback struct {
	ID         int64     `json:"id"`
	MessageID  *int64    `json:"message_id,omitempty"`
	ReportID   *int64    `json:"report_id,omitempty"`
	Useful     bool      `json:"useful"`
	Correction string    `json:"correction"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// learns tells whether the feedback has a correction to keep: not useful, and saying why.
func (f Feedback) learns() bool { return !f.Useful && f.Correction != "" }

// Module serves /api/v1/feedback.
type Module struct {
	pool *pgxpool.Pool
	deps Deps
	log  *slog.Logger
	// giveMu serializes Give's transactions, so two first submissions cannot both see no feedback
	// before them and file the same candidate twice; caseMu serializes keepCase. The deployment is a
	// single process; neither holds a database connection while waiting.
	giveMu, caseMu sync.Mutex
}

func New(pool *pgxpool.Pool, deps Deps, log *slog.Logger) *Module {
	return &Module{pool: pool, deps: deps, log: log}
}

// Register adds the routes. Every signed-in user may give feedback, on the replies of their own
// conversations and on any report.
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/feedback/conversations/{id}", "viewer", m.ofConversation)
	r.Handle("PUT /api/v1/feedback/messages/{id}", "viewer", func(w http.ResponseWriter, req *http.Request, user auth.User) {
		m.give(w, req, user, kindMessage)
	})
	r.Handle("DELETE /api/v1/feedback/messages/{id}", "viewer", func(w http.ResponseWriter, req *http.Request, user auth.User) {
		m.take(w, req, user, kindMessage)
	})
	r.Handle("GET /api/v1/feedback/reports/{id}", "viewer", m.ofReport)
	r.Handle("PUT /api/v1/feedback/reports/{id}", "viewer", func(w http.ResponseWriter, req *http.Request, user auth.User) {
		m.give(w, req, user, kindReport)
	})
	r.Handle("DELETE /api/v1/feedback/reports/{id}", "viewer", func(w http.ResponseWriter, req *http.Request, user auth.User) {
		m.take(w, req, user, kindReport)
	})
}

// kind is what feedback is on: the column that names it, how audit records name it, and the error
// of one that is not there for this user.
type kind struct {
	column, target, code, missing string
}

var (
	kindMessage = kind{column: "message_id", target: "assistant_message:", code: "feedback.reply_not_found", missing: "回答不存在"}
	kindReport  = kind{column: "report_id", target: "investigation:", code: "feedback.report_not_found", missing: "报告不存在"}
)

const columns = `id, message_id, report_id, useful, correction, created_at, updated_at`

func scan(row pgx.Row) (Feedback, error) {
	var f Feedback
	err := row.Scan(&f.ID, &f.MessageID, &f.ReportID, &f.Useful, &f.Correction, &f.CreatedAt, &f.UpdatedAt)
	return f, err
}

var (
	errNotFound = errors.New("no feedback given")
	errGone     = errors.New("feedback target deleted")
)

// visible reports whether user may give feedback on object id of kind k.
func (m *Module) visible(ctx context.Context, user auth.User, k kind, id int64) (bool, error) {
	if k == kindMessage {
		return m.deps.Conversations.OwnsReply(ctx, user, id)
	}
	return m.deps.Reports.HasReport(ctx, id)
}

// objectID reads the path's id and checks that user may give feedback on it; false when it has
// answered.
func (m *Module) objectID(w http.ResponseWriter, r *http.Request, user auth.User, k kind) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, k.code, k.missing)
		return 0, false
	}
	ok, err := m.visible(r.Context(), user, k, id)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return 0, false
	}
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusNotFound, k.code, k.missing)
		return 0, false
	}
	return id, true
}

// ofConversation lists the user's feedback on the replies of one of their conversations.
func (m *Module) ofConversation(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	owned := false
	if err == nil && id > 0 {
		if owned, err = m.deps.Conversations.OwnsConversation(r.Context(), user, id); err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
	}
	if !owned {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "feedback.conversation_not_found", "会话不存在")
		return
	}
	rows, err := m.pool.Query(r.Context(), `SELECT `+prefixed("f.")+` FROM ai_feedback f JOIN assistant_messages msg ON msg.id = f.message_id
		WHERE msg.conversation_id = $1 AND f.user_id = $2 ORDER BY f.message_id`, id, user.ID)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Feedback, error) { return scan(row) })
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func prefixed(alias string) string {
	parts := strings.Split(columns, ", ")
	for i, p := range parts {
		parts[i] = alias + p
	}
	return strings.Join(parts, ", ")
}

// ofReport is the user's feedback on a report; null when they gave none.
func (m *Module) ofReport(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := m.objectID(w, r, user, kindReport)
	if !ok {
		return
	}
	f, err := scan(m.pool.QueryRow(r.Context(), `SELECT `+columns+` FROM ai_feedback WHERE report_id = $1 AND user_id = $2`, id, user.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"feedback": nil})
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"feedback": f})
}

func (m *Module) give(w http.ResponseWriter, r *http.Request, user auth.User, k kind) {
	id, ok := m.objectID(w, r, user, k)
	if !ok {
		return
	}
	var body struct {
		Useful     *bool  `json:"useful"`
		Correction string `json:"correction"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if body.Useful == nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "feedback.invalid", "要说明有用还是没用")
		return
	}
	correction := strings.TrimSpace(strings.ReplaceAll(body.Correction, "\r\n", "\n"))
	if !utf8.ValidString(correction) || strings.ContainsRune(correction, 0) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "feedback.invalid", "更正不是有效的文本")
		return
	}
	if n := utf8.RuneCountInString(correction); n > MaxCorrectionRunes {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "feedback.correction_too_long",
			fmt.Sprintf("更正最多 %d 字，现在是 %d 字", MaxCorrectionRunes, n), map[string]any{"max": MaxCorrectionRunes, "size": n})
		return
	}
	f, err := m.Give(r.Context(), user, k == kindReport, id, *body.Useful, correction)
	if errors.Is(err, errGone) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, k.code, k.missing)
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, f)
}

func (m *Module) take(w http.ResponseWriter, r *http.Request, user auth.User, k kind) {
	id, ok := m.objectID(w, r, user, k)
	if !ok {
		return
	}
	err := m.Take(r.Context(), user, k == kindReport, id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "feedback.not_found", "还没有给过反馈")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func kindOf(report bool) kind {
	if report {
		return kindReport
	}
	return kindMessage
}

// Give records user's feedback on a report (report) or a reply, replacing what they gave before,
// and keeps or withdraws what its correction leaves. The caller has checked that user may.
func (m *Module) Give(ctx context.Context, user auth.User, report bool, id int64, useful bool, correction string) (Feedback, error) {
	f, err := m.save(ctx, user, report, id, useful, correction)
	if err != nil {
		return Feedback{}, err
	}
	if report {
		// Done every time, unchanged or not, so that giving it again repairs a case that failed to be kept.
		m.keepCase(ctx, user, f.ID, id)
	}
	return f, nil
}

// save stores the feedback, and what it proposes for the site notes, in one transaction, under giveMu.
func (m *Module) save(ctx context.Context, user auth.User, report bool, id int64, useful bool, correction string) (Feedback, error) {
	m.giveMu.Lock()
	defer m.giveMu.Unlock()
	k := kindOf(report)
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return Feedback{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	before, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM ai_feedback WHERE `+k.column+` = $1 AND user_id = $2 FOR UPDATE`, id, user.ID))
	existed := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Feedback{}, err
	}
	// Two first submissions at once: the second waits on the unique key and then replaces the first.
	f, err := scan(tx.QueryRow(ctx, `INSERT INTO ai_feedback (user_id, `+k.column+`, useful, correction) VALUES ($1, $2, $3, $4)
		ON CONFLICT (`+k.column+`, user_id) DO UPDATE SET useful = EXCLUDED.useful, correction = EXCLUDED.correction, updated_at = now()
		RETURNING `+columns, user.ID, id, useful, correction))
	if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "23503" { // foreign_key_violation
		return Feedback{}, errGone // deleted since it was checked: a retried reply, a deleted conversation
	}
	if err != nil {
		return Feedback{}, fmt.Errorf("save feedback: %w", err)
	}
	changed := !existed || before.learns() != f.learns() || before.Correction != f.Correction
	if !report && changed && m.deps.Notes != nil {
		if err := m.deps.Notes.WithdrawIn(ctx, tx, f.ID); err != nil {
			return Feedback{}, err
		}
		if f.learns() {
			if err := m.deps.Notes.ProposeIn(ctx, tx, f.ID, user, f.Correction); err != nil {
				return Feedback{}, err
			}
		}
	}
	if err := auth.AuditDetailIn(ctx, tx, user.Username, "feedback.give", k.target+strconv.FormatInt(id, 10),
		map[string]any{"useful": useful, "correction_chars": utf8.RuneCountInString(correction)}); err != nil {
		return Feedback{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Feedback{}, err
	}
	return f, nil
}

// Take deletes user's feedback on a report or a reply, and withdraws what it left: the report's
// case, or the reply's site note candidate nobody has handled yet. errNotFound when there is none.
func (m *Module) Take(ctx context.Context, user auth.User, report bool, id int64) error {
	k := kindOf(report)
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	var feedbackID int64
	err = tx.QueryRow(ctx, `SELECT id FROM ai_feedback WHERE `+k.column+` = $1 AND user_id = $2 FOR UPDATE`, id, user.ID).Scan(&feedbackID)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if !report && m.deps.Notes != nil {
		if err := m.deps.Notes.WithdrawIn(ctx, tx, feedbackID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM ai_feedback WHERE id = $1`, feedbackID); err != nil {
		return fmt.Errorf("delete feedback: %w", err)
	}
	if err := auth.AuditIn(ctx, tx, user.Username, "feedback.withdraw", k.target+strconv.FormatInt(id, 10)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if report {
		m.keepCase(ctx, user, feedbackID, id)
	}
	return nil
}

// keepCase makes the knowledge base hold what feedback on a report says now: the case of its
// correction, or nothing. It runs after the feedback was committed, one at a time for each
// feedback, from the feedback as it is when its turn comes: two changes in quick succession leave
// what the later says. What it cannot do is logged, and the feedback stands either way.
//
// Only an operator's correction becomes a case, as only operators review reports and add to the
// knowledge base; anyone else's stays with the feedback.
func (m *Module) keepCase(ctx context.Context, user auth.User, feedbackID, reportID int64) {
	if m.deps.Cases == nil || m.deps.Reports == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	m.caseMu.Lock()
	defer m.caseMu.Unlock()
	var f Feedback
	err := m.pool.QueryRow(ctx, `SELECT useful, correction FROM ai_feedback WHERE id = $1`, feedbackID).Scan(&f.Useful, &f.Correction)
	gone := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !gone {
		m.log.Warn("read feedback for its case", "report", reportID, "feedback", feedbackID, "error", err)
		return
	}
	if !gone && f.learns() && user.Can("operator") {
		who := user.DisplayName
		if who == "" {
			who = user.Username
		}
		c, ok, err := m.deps.Reports.CorrectionCase(ctx, reportID, f.Correction, who)
		if err != nil {
			// Not known what the case would be: the one there stays rather than being lost.
			m.log.Warn("build feedback case", "report", reportID, "feedback", feedbackID, "error", err)
			return
		}
		if ok {
			c.FeedbackID = feedbackID
			if _, err := m.deps.Cases.SaveInvestigationCase(ctx, user, c); err != nil {
				m.log.Warn("save feedback case", "report", reportID, "feedback", feedbackID, "error", err)
			}
			return
		}
	}
	if err := m.deps.Cases.WithdrawFeedbackCase(ctx, user, reportID, feedbackID); err != nil {
		m.log.Warn("withdraw feedback case", "report", reportID, "feedback", feedbackID, "error", err)
	}
}
